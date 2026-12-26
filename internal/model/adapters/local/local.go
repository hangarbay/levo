// Package local implements ascii/model/local-runtime-adapter.ascii: an
// OpenAI-compatible adapter that can only talk to loopback endpoints.
package local

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/spi"
)

// Config configures a local runtime adapter.
type Config struct {
	ProviderID   domain.ProviderId
	ModelID      domain.ModelId
	BaseURL      string // e.g. http://127.0.0.1:11434
	Capabilities []domain.Capability
	ContextLimit int
	// Timeout for provider calls; zero uses 120s.
	Timeout time.Duration
	// Now returns Unix seconds; nil uses time.Now.
	Now func() int64
}

// Adapter talks to a local OpenAI-compatible runtime (Ollama, llama.cpp,
// vLLM, LM Studio).
type Adapter struct {
	cfg    Config
	client *http.Client
	now    func() int64
}

// timeoutOrDefault returns cfg.Timeout or the 120s default.
func (c Config) timeoutOrDefault() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 120 * time.Second
}

// IsLoopbackURL reports whether raw URL points at a loopback host.
func IsLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Hostname() == "localhost" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}

// New validates that BaseURL is loopback and builds a client that refuses to
// dial anything else (network guard).
func New(cfg Config) (*Adapter, error) {
	if !IsLoopbackURL(cfg.BaseURL) {
		return nil, spi.Wrap(cfg.ProviderID, spi.ErrNonLoopback, cfg.BaseURL)
	}
	if cfg.ProviderID == "" || cfg.ModelID == "" {
		return nil, errors.New("local: provider id and model id are required")
	}
	if len(cfg.Capabilities) == 0 {
		cfg.Capabilities = []domain.Capability{domain.CapTextGeneration, domain.CapToolCalls}
	}
	if cfg.ContextLimit == 0 {
		cfg.ContextLimit = 8192
	}
	now := cfg.Now
	if now == nil {
		now = func() int64 { return time.Now().Unix() }
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		Proxy: nil, // never proxy local traffic
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("local: bad address")
			}
			ip := net.ParseIP(host)
			if host == "localhost" {
				ip = net.ParseIP("127.0.0.1")
			}
			if ip == nil || !ip.IsLoopback() {
				return nil, fmt.Errorf("local: non-loopback dial refused")
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}
	return &Adapter{
		cfg: cfg,
		client: &http.Client{
			Transport: transport,
			Timeout:   cfg.timeoutOrDefault(),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now: now,
	}, nil
}

// Record declares the provider to the capability registry.
func (a *Adapter) Record() domain.ProviderRecord {
	return domain.ProviderRecord{
		ProviderID:   a.cfg.ProviderID,
		ModelID:      a.cfg.ModelID,
		Capabilities: append([]domain.Capability(nil), a.cfg.Capabilities...),
		AuthMode:     domain.AuthLocalSocket,
		ContextLimit: a.cfg.ContextLimit,
		LatencyClass: "local",
	}
}

// Probe calls GET /v1/models with synthetic data only.
func (a *Adapter) Probe(ctx context.Context) (domain.ProbeResult, error) {
	now := a.now()
	res := domain.ProbeResult{ProviderID: a.cfg.ProviderID, ProbedAt: now, Synthetic: true, Capabilities: append([]domain.Capability(nil), a.cfg.Capabilities...)}
	err := spi.OpenAICompatibleProbe(ctx, a.client, a.cfg.BaseURL, nil, a.cfg.ProviderID)
	if err != nil {
		// Unreachable or auth error: report reachable when the failure was an
		// HTTP status, otherwise unreachable.
		return res, err
	}
	res.Reachable = true
	res.AuthValid = true
	return res, nil
}

// Complete performs a local chat completion. It uses req.Input as given: a
// LocalSocket provider is never cloud-bound.
func (a *Adapter) Complete(ctx context.Context, req spi.Request) (domain.ModelResponse, error) {
	var image *spi.ChatImage
	if req.Image != nil && len(req.Image.Data) > 0 {
		image = &spi.ChatImage{MIME: req.Image.MIME, Data: req.Image.Data}
	}
	content, usage, err := spi.OpenAICompatibleCompleteWithImage(ctx, a.client, a.cfg.BaseURL, string(a.cfg.ModelID), req.Input, image, nil, a.cfg.ProviderID)
	if err != nil {
		return domain.ModelResponse{}, err
	}
	return spi.ToModelResponse(content, usage), nil
}
