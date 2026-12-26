package chatgpt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/model/spi"
)

// TokenSource supplies a valid ChatGPT OAuth token, refreshing it when needed.
type TokenSource interface {
	Token(ctx context.Context) (*Token, error)
}

// Manager resolves the token bundle from the credential broker and refreshes
// it ahead of expiry, rotating the stored secret through the broker.
type Manager struct {
	broker *credbroker.Broker
	handle domain.CredentialHandle
	now    func() int64
	mu     sync.Mutex
}

func NewManager(broker *credbroker.Broker, handle domain.CredentialHandle) *Manager {
	return &Manager{broker: broker, handle: handle, now: func() int64 { return time.Now().Unix() }}
}

func (m *Manager) Token(ctx context.Context) (*Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	secret, err := m.broker.Resolve(ctx, m.handle)
	if err != nil {
		return nil, spi.Wrap(m.handle.ProviderID, spi.ErrAuthRejected, "ChatGPT credential unavailable")
	}
	var tok Token
	if err := json.Unmarshal([]byte(secret), &tok); err != nil || tok.AccessToken == "" {
		return nil, spi.Wrap(m.handle.ProviderID, spi.ErrAuthRejected, "ChatGPT credential is invalid")
	}
	if tok.RefreshToken != "" && tok.ExpiresAt <= m.now()+60 {
		refreshed, err := RefreshToken(ctx, tok.RefreshToken)
		if err != nil {
			return nil, spi.Wrap(m.handle.ProviderID, spi.ErrAuthRejected, "ChatGPT token refresh failed")
		}
		raw, err := json.Marshal(refreshed)
		if err != nil {
			return nil, spi.Wrap(m.handle.ProviderID, spi.ErrAuthRejected, "ChatGPT token encode failed")
		}
		if err := m.broker.Rotate(m.handle, string(raw)); err != nil {
			return nil, spi.Wrap(m.handle.ProviderID, spi.ErrAuthRejected, "ChatGPT token persistence failed")
		}
		tok = *refreshed
	}
	return &tok, nil
}

// Config configures the ChatGPT subscription adapter.
type Config struct {
	ProviderID   domain.ProviderId
	ModelID      domain.ModelId
	BaseURL      string
	Capabilities []domain.Capability
	ContextLimit int
	Tokens       TokenSource
	Client       *http.Client
	Now          func() int64
}

// Adapter uses the official ChatGPT Codex backend with a subscription token.
type Adapter struct {
	cfg    Config
	client *http.Client
	now    func() int64
}

func New(cfg Config) (*Adapter, error) {
	if cfg.ProviderID == "" || cfg.ModelID == "" || cfg.Tokens == nil {
		return nil, errors.New("chatgpt: provider, model, and token source are required")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = CodexBaseURL
	}
	if len(cfg.Capabilities) == 0 {
		cfg.Capabilities = []domain.Capability{domain.CapTextGeneration, domain.CapToolCalls, domain.CapVision}
	}
	if cfg.ContextLimit == 0 {
		cfg.ContextLimit = 128000
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 120 * time.Second}
	}
	if cfg.Now == nil {
		cfg.Now = func() int64 { return time.Now().Unix() }
	}
	return &Adapter{cfg: cfg, client: cfg.Client, now: cfg.Now}, nil
}

func (a *Adapter) Record() domain.ProviderRecord {
	return domain.ProviderRecord{
		ProviderID:   a.cfg.ProviderID,
		ModelID:      a.cfg.ModelID,
		Capabilities: append([]domain.Capability(nil), a.cfg.Capabilities...),
		AuthMode:     domain.AuthSubscriptionSession,
		ContextLimit: a.cfg.ContextLimit,
		LatencyClass: "cloud",
	}
}

func (a *Adapter) headers(ctx context.Context) (map[string]string, error) {
	tok, err := a.cfg.Tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	h := map[string]string{
		"Authorization": "Bearer " + tok.AccessToken,
		"originator":    "levo",
		"Accept":        "application/json",
	}
	if tok.AccountID != "" {
		h["chatgpt-account-id"] = tok.AccountID
	}
	return h, nil
}

// Probe checks the official Codex model catalog with synthetic data only.
func (a *Adapter) Probe(ctx context.Context) (domain.ProbeResult, error) {
	res := domain.ProbeResult{ProviderID: a.cfg.ProviderID, ProbedAt: a.now(), Synthetic: true, Capabilities: append([]domain.Capability(nil), a.cfg.Capabilities...)}
	headers, err := a.headers(ctx)
	if err != nil {
		return res, err
	}
	url := strings.TrimRight(a.cfg.BaseURL, "/") + "/models?client_version=999.0.0"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return res, spi.Wrap(a.cfg.ProviderID, spi.ErrProviderUnavailable, "build probe")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return res, spi.Wrap(a.cfg.ProviderID, spi.ErrProviderUnavailable, "probe failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode == http.StatusOK {
		res.Reachable = true
		res.AuthValid = true
		return res, nil
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		res.Reachable = true
		return res, spi.MapStatus(a.cfg.ProviderID, resp.StatusCode)
	}
	return res, spi.MapStatus(a.cfg.ProviderID, resp.StatusCode)
}

type responsesContentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

type responsesInputMessage struct {
	Type    string                 `json:"type"`
	Role    string                 `json:"role"`
	Content []responsesContentPart `json:"content"`
}

type responsesRequest struct {
	Model             string                  `json:"model"`
	Stream            bool                    `json:"stream"`
	Input             []responsesInputMessage `json:"input"`
	ToolChoice        string                  `json:"tool_choice"`
	ParallelToolCalls bool                    `json:"parallel_tool_calls"`
	Store             bool                    `json:"store"`
	Include           []string                `json:"include"`
}

type responsesStreamEvent struct {
	Type  string `json:"type"`
	Delta string `json:"delta,omitempty"`
	Item  *struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"item,omitempty"`
	Response *struct {
		Usage struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	} `json:"response,omitempty"`
	Error *struct {
		Message string `json:"message,omitempty"`
		Code    string `json:"code,omitempty"`
	} `json:"error,omitempty"`
}

// Complete sends only the redacted extract to the official Codex Responses
// endpoint. A missing extract is refused before any network call.
func (a *Adapter) Complete(ctx context.Context, req spi.Request) (domain.ModelResponse, error) {
	if req.Extract == nil {
		return domain.ModelResponse{}, spi.Wrap(a.cfg.ProviderID, spi.ErrRedactionRequired, "cloud call without redacted extract")
	}
	headers, err := a.headers(ctx)
	if err != nil {
		return domain.ModelResponse{}, err
	}
	content := []responsesContentPart{{Type: "input_text", Text: req.Extract.Text}}
	if req.Extract.Image != nil && len(req.Extract.Image.Data) > 0 {
		mime := req.Extract.Image.MIME
		if mime == "" {
			mime = "image/png"
		}
		content = append(content, responsesContentPart{
			Type:     "input_image",
			ImageURL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(req.Extract.Image.Data),
		})
	}
	input := []responsesInputMessage{{Type: "message", Role: "user", Content: content}}
	body, err := json.Marshal(responsesRequest{
		Model:             string(a.cfg.ModelID),
		Stream:            true,
		Input:             input,
		ToolChoice:        "auto",
		ParallelToolCalls: false,
		Store:             false,
		Include:           []string{},
	})
	if err != nil {
		return domain.ModelResponse{}, spi.Wrap(a.cfg.ProviderID, spi.ErrBadResponse, "encode request")
	}
	url := strings.TrimRight(a.cfg.BaseURL, "/") + "/responses"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return domain.ModelResponse{}, spi.Wrap(a.cfg.ProviderID, spi.ErrProviderUnavailable, "build request")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}
	resp, err := a.client.Do(httpReq)
	if err != nil {
		return domain.ModelResponse{}, spi.Wrap(a.cfg.ProviderID, spi.ErrProviderUnavailable, "request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return domain.ModelResponse{}, spi.MapStatus(a.cfg.ProviderID, resp.StatusCode)
	}
	text, usage, err := readResponsesSSE(resp.Body)
	if err != nil {
		return domain.ModelResponse{}, err
	}
	if text == "" {
		return domain.ModelResponse{}, spi.Wrap(a.cfg.ProviderID, spi.ErrBadResponse, "empty response")
	}
	return spi.ToModelResponse(text, spi.ChatUsage{TokensIn: usage.input, TokensOut: usage.output}), nil
}

type codexUsage struct{ input, output int64 }

// readResponsesSSE parses the Codex Responses event stream. The backend only
// serves streaming Responses; a complete event is required before returning.
func readResponsesSSE(body io.Reader) (string, codexUsage, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 8<<20)
	var (
		text    strings.Builder
		doneTxt strings.Builder
		usage   codexUsage
		event   strings.Builder
		data    strings.Builder
	)
	flush := func() (bool, error) {
		if event.Len() == 0 && data.Len() == 0 {
			return false, nil
		}
		var ev responsesStreamEvent
		if data.Len() > 0 {
			if err := json.Unmarshal([]byte(data.String()), &ev); err != nil {
				return true, spi.Wrap("chatgpt", spi.ErrBadResponse, "unexpected SSE payload")
			}
		} else {
			ev.Type = event.String()
		}
		event.Reset()
		data.Reset()
		switch ev.Type {
		case "response.output_text.delta":
			text.WriteString(ev.Delta)
		case "response.output_item.done":
			if ev.Item != nil {
				for _, part := range ev.Item.Content {
					if part.Type == "output_text" {
						doneTxt.WriteString(part.Text)
					}
				}
			}
		case "response.completed", "response.incomplete":
			if ev.Response != nil {
				usage = codexUsage{input: ev.Response.Usage.InputTokens, output: ev.Response.Usage.OutputTokens}
			}
			return true, nil
		case "response.failed":
			message := "response failed"
			if ev.Error != nil && ev.Error.Message != "" {
				message = ev.Error.Message
			}
			return true, spi.Wrap("chatgpt", spi.ErrBadResponse, message)
		case "error":
			message := "stream error"
			if ev.Error != nil && ev.Error.Message != "" {
				message = ev.Error.Message
			}
			return true, spi.Wrap("chatgpt", spi.ErrBadResponse, message)
		default:
			// Reasoning, item-added, and heartbeat events are not output.
		}
		return false, nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			out, err := flush()
			if err != nil {
				return "", usage, err
			}
			if out {
				return text.String(), usage, nil
			}
		case strings.HasPrefix(line, "event:"):
			event.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "event:")))
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteString("\n")
			}
			data.WriteString(strings.TrimPrefix(line, "data:"))
		}
	}
	completed, err := flush()
	if err != nil {
		return "", usage, err
	}
	if err := scanner.Err(); err != nil {
		return "", usage, spi.Wrap("chatgpt", spi.ErrProviderUnavailable, "read stream")
	}
	out := text.String()
	if !completed {
		out = doneTxt.String()
	}
	if out == "" {
		return "", usage, spi.Wrap("chatgpt", spi.ErrBadResponse, "stream closed before response.completed")
	}
	return out, usage, nil
}
