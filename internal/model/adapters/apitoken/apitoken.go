// Package apitoken implements ascii/model/api-token-adapter.ascii: cloud
// providers authenticated with an API key obtained from the credential broker.
// Only a redacted EgressExtract can be sent; the raw Input is never used.
package apitoken

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/spi"
)

// Config configures an API-token adapter (OpenAI-compatible wire format).
type Config struct {
	ProviderID   domain.ProviderId
	ModelID      domain.ModelId
	BaseURL      string
	Capabilities []domain.Capability
	ContextLimit int
	// AuthHeader defaults to "Authorization"; AuthPrefix defaults to "Bearer ".
	// For Anthropic-style keys use AuthHeader "x-api-key" and AuthPrefix "".
	AuthHeader   string
	AuthPrefix   string
	ExtraHeaders map[string]string
	// Now returns Unix seconds; nil uses time.Now.
	Now func() int64
}

// Credentials resolves a credential handle to its secret (satisfied by
// model.credential-broker).
type Credentials interface {
	Resolve(ctx context.Context, handle domain.CredentialHandle) (string, error)
}

// Adapter is a cloud provider adapter authenticated by API key.
type Adapter struct {
	cfg    Config
	client *http.Client
	creds  Credentials
	handle domain.CredentialHandle
	now    func() int64
}

// New validates the config and returns an adapter bound to handle.
func New(cfg Config, creds Credentials, handle domain.CredentialHandle) (*Adapter, error) {
	if cfg.ProviderID == "" || cfg.ModelID == "" || cfg.BaseURL == "" || creds == nil {
		return nil, errors.New("apitoken: provider, model, base URL, and credentials are required")
	}
	if handle.ProviderID != cfg.ProviderID || handle.HandleID == "" {
		return nil, errors.New("apitoken: credential handle does not match provider")
	}
	if cfg.AuthHeader == "" {
		cfg.AuthHeader = "Authorization"
		if cfg.AuthPrefix == "" {
			cfg.AuthPrefix = "Bearer "
		}
	}
	if len(cfg.Capabilities) == 0 {
		cfg.Capabilities = []domain.Capability{domain.CapTextGeneration, domain.CapToolCalls}
	}
	if cfg.ContextLimit == 0 {
		cfg.ContextLimit = 128000
	}
	now := cfg.Now
	if now == nil {
		now = func() int64 { return time.Now().Unix() }
	}
	return &Adapter{
		cfg:    cfg,
		creds:  creds,
		handle: handle,
		now:    now,
		client: &http.Client{Timeout: 120 * time.Second},
	}, nil
}

// Record declares the provider with auth mode ApiKey.
func (a *Adapter) Record() domain.ProviderRecord {
	return domain.ProviderRecord{
		ProviderID:   a.cfg.ProviderID,
		ModelID:      a.cfg.ModelID,
		Capabilities: append([]domain.Capability(nil), a.cfg.Capabilities...),
		AuthMode:     domain.AuthAPIKey,
		ContextLimit: a.cfg.ContextLimit,
		LatencyClass: "cloud",
	}
}

// authHeaders resolves the key at call time and builds provider headers. The
// secret only ever goes into the request header, never into URLs or errors.
func (a *Adapter) authHeaders(ctx context.Context) (map[string]string, error) {
	secret, err := a.creds.Resolve(ctx, a.handle)
	if err != nil {
		return nil, spi.Wrap(a.cfg.ProviderID, spi.ErrAuthRejected, "credential unavailable")
	}
	h := map[string]string{}
	for k, v := range a.cfg.ExtraHeaders {
		h[k] = v
	}
	h[a.cfg.AuthHeader] = a.cfg.AuthPrefix + secret
	return h, nil
}

// Probe checks reachability and auth with synthetic data only.
func (a *Adapter) Probe(ctx context.Context) (domain.ProbeResult, error) {
	res := domain.ProbeResult{ProviderID: a.cfg.ProviderID, ProbedAt: a.now(), Synthetic: true, Capabilities: append([]domain.Capability(nil), a.cfg.Capabilities...)}
	headers, err := a.authHeaders(ctx)
	if err != nil {
		return res, err
	}
	if err := spi.OpenAICompatibleProbe(ctx, a.client, a.cfg.BaseURL, headers, a.cfg.ProviderID); err != nil {
		if errors.Is(err, spi.ErrAuthRejected) {
			res.Reachable = true
		}
		return res, err
	}
	res.Reachable = true
	res.AuthValid = true
	return res, nil
}

// Complete sends only req.Extract.Text to the provider. A missing extract is
// refused with ErrRedactionRequired.
func (a *Adapter) Complete(ctx context.Context, req spi.Request) (domain.ModelResponse, error) {
	if req.Extract == nil {
		return domain.ModelResponse{}, spi.Wrap(a.cfg.ProviderID, spi.ErrRedactionRequired, "cloud call without redacted extract")
	}
	headers, err := a.authHeaders(ctx)
	if err != nil {
		return domain.ModelResponse{}, err
	}
	var image *spi.ChatImage
	if req.Extract.Image != nil && len(req.Extract.Image.Data) > 0 {
		image = &spi.ChatImage{MIME: req.Extract.Image.MIME, Data: req.Extract.Image.Data}
	}
	content, usage, err := spi.OpenAICompatibleCompleteWithImage(ctx, a.client, a.cfg.BaseURL, string(a.cfg.ModelID), req.Extract.Text, image, headers, a.cfg.ProviderID)
	if err != nil {
		return domain.ModelResponse{}, err
	}
	return spi.ToModelResponse(content, usage), nil
}
