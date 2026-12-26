package spi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/hangarbay/levo/internal/domain"
)

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Stream   bool          `json:"stream"`
}

// ChatImage is one authorized screen frame attached to a chat completion.
type ChatImage struct {
	MIME string
	Data []byte
}

type chatMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type chatContentPart struct {
	Type     string        `json:"type"`
	Text     string        `json:"text,omitempty"`
	ImageURL *chatImageURL `json:"image_url,omitempty"`
}

type chatImageURL struct {
	URL string `json:"url"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

// ChatUsage is token usage reported by an OpenAI-compatible endpoint.
type ChatUsage struct {
	TokensIn  int64
	TokensOut int64
}

// MapStatus maps an HTTP status to the shared error taxonomy.
func MapStatus(provider domain.ProviderId, status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return Wrap(provider, ErrAuthRejected, fmt.Sprintf("status %d", status))
	case status == http.StatusTooManyRequests:
		return Wrap(provider, ErrRateLimited, fmt.Sprintf("status %d", status))
	default:
		return Wrap(provider, ErrProviderUnavailable, fmt.Sprintf("status %d", status))
	}
}

// OpenAICompatibleComplete performs one non-streaming chat completion against
// an OpenAI-compatible /chat/completions endpoint. headers must not contain
// anything that should be logged; nothing from headers appears in errors.
func OpenAICompatibleComplete(ctx context.Context, client *http.Client, baseURL, model, input string, headers map[string]string, provider domain.ProviderId) (string, ChatUsage, error) {
	return OpenAICompatibleCompleteWithImage(ctx, client, baseURL, model, input, nil, headers, provider)
}

// OpenAICompatibleCompleteWithImage is OpenAICompatibleComplete with an
// optional authorized image attachment.
func OpenAICompatibleCompleteWithImage(ctx context.Context, client *http.Client, baseURL, model, input string, image *ChatImage, headers map[string]string, provider domain.ProviderId) (string, ChatUsage, error) {
	var content any = input
	if image != nil && len(image.Data) > 0 {
		mime := image.MIME
		if mime == "" {
			mime = "image/png"
		}
		content = []chatContentPart{
			{Type: "text", Text: input},
			{Type: "image_url", ImageURL: &chatImageURL{URL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(image.Data)}},
		}
	}
	body, err := json.Marshal(chatRequest{
		Model:    model,
		Messages: []chatMessage{{Role: "user", Content: content}},
	})
	if err != nil {
		return "", ChatUsage{}, Wrap(provider, ErrBadResponse, "encode request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, stringsTrimRight(baseURL)+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", ChatUsage{}, Wrap(provider, ErrProviderUnavailable, "build request")
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", ChatUsage{}, Wrap(provider, ErrProviderUnavailable, "request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return "", ChatUsage{}, MapStatus(provider, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", ChatUsage{}, Wrap(provider, ErrProviderUnavailable, "read response")
	}
	var parsed chatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
		return "", ChatUsage{}, Wrap(provider, ErrBadResponse, "unexpected response shape")
	}
	return parsed.Choices[0].Message.Content, ChatUsage{
		TokensIn: parsed.Usage.PromptTokens, TokensOut: parsed.Usage.CompletionTokens,
	}, nil
}

// OpenAICompatibleProbe checks GET /v1/models and maps auth failures.
func OpenAICompatibleProbe(ctx context.Context, client *http.Client, baseURL string, headers map[string]string, provider domain.ProviderId) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, stringsTrimRight(baseURL)+"/v1/models", nil)
	if err != nil {
		return Wrap(provider, ErrProviderUnavailable, "build probe")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return Wrap(provider, ErrProviderUnavailable, "probe failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	return MapStatus(provider, resp.StatusCode)
}

func stringsTrimRight(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

// ToModelResponse wraps model text into the normalized response. Extracting
// typed actions from model text is the agent loop's job (Phase 4).
func ToModelResponse(content string, usage ChatUsage) domain.ModelResponse {
	thought := content
	return domain.ModelResponse{
		ProposedActions: nil,
		Thought:         &thought,
		Usage:           domain.Usage{TokensIn: usage.TokensIn, TokensOut: usage.TokensOut, CostMilli: 0},
	}
}
