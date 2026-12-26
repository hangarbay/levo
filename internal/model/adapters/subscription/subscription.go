// Package subscription implements ascii/model/subscription-session-adapter.ascii.
// Only officially supported surfaces are used. In this phase a subscription is
// callable only when the plan exposes a plan-included API endpoint
// (SurfacePlanAPI); OAuth-app and CLI sign-in surfaces need provider-specific
// clients and are reported as UnsupportedPlan, never scraped or simulated.
package subscription

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/spi"
)

// SurfaceKind is the officially supported automation surface for a plan.
type SurfaceKind string

const (
	SurfaceOAuthApp  SurfaceKind = "oauth-app"
	SurfaceCLISignIn SurfaceKind = "cli-sign-in"
	SurfacePlanAPI   SurfaceKind = "plan-api"
)

// Config configures a subscription-session adapter.
type Config struct {
	ProviderID   domain.ProviderId
	ModelID      domain.ModelId
	BaseURL      string // plan-included API endpoint; empty unless SurfacePlanAPI
	Surface      SurfaceKind
	Capabilities []domain.Capability
	ContextLimit int
	Now          func() int64
}

// Credentials resolves a credential handle to its secret (an OAuth refresh or
// access token obtained from the official sign-in flow).
type Credentials interface {
	Resolve(ctx context.Context, handle domain.CredentialHandle) (string, error)
}

// Adapter is a subscription-session adapter.
type Adapter struct {
	cfg    Config
	client *http.Client
	creds  Credentials
	handle domain.CredentialHandle
	now    func() int64
}

// New validates config and returns an adapter bound to handle.
func New(cfg Config, creds Credentials, handle domain.CredentialHandle) (*Adapter, error) {
	if cfg.ProviderID == "" || cfg.ModelID == "" || creds == nil {
		return nil, errors.New("subscription: provider, model, and credentials are required")
	}
	if handle.ProviderID != cfg.ProviderID || handle.HandleID == "" {
		return nil, errors.New("subscription: credential handle does not match provider")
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
	return &Adapter{cfg: cfg, creds: creds, handle: handle, now: now, client: &http.Client{Timeout: 120 * time.Second}}, nil
}

// Record declares the provider with auth mode SubscriptionSession.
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

// Eligible reports whether the plan exposes a callable official surface.
func (a *Adapter) Eligible() bool {
	return a.cfg.Surface == SurfacePlanAPI && a.cfg.BaseURL != ""
}

func (a *Adapter) bearer(ctx context.Context) (map[string]string, error) {
	token, err := a.creds.Resolve(ctx, a.handle)
	if err != nil {
		return nil, spi.Wrap(a.cfg.ProviderID, spi.ErrAuthRejected, "credential unavailable")
	}
	return map[string]string{"Authorization": "Bearer " + token}, nil
}

// Probe runs the eligibility probe. A plan without a supported automation
// surface reports ErrUnsupportedPlan and is hidden by the registry rather than
// scraped.
func (a *Adapter) Probe(ctx context.Context) (domain.ProbeResult, error) {
	res := domain.ProbeResult{ProviderID: a.cfg.ProviderID, ProbedAt: a.now(), Synthetic: true, Capabilities: append([]domain.Capability(nil), a.cfg.Capabilities...)}
	if !a.Eligible() {
		return res, spi.Wrap(a.cfg.ProviderID, spi.ErrUnsupportedPlan, string(a.cfg.Surface))
	}
	headers, err := a.bearer(ctx)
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

// Complete sends only req.Extract.Text to the plan API.
func (a *Adapter) Complete(ctx context.Context, req spi.Request) (domain.ModelResponse, error) {
	if !a.Eligible() {
		return domain.ModelResponse{}, spi.Wrap(a.cfg.ProviderID, spi.ErrUnsupportedPlan, string(a.cfg.Surface))
	}
	if req.Extract == nil {
		return domain.ModelResponse{}, spi.Wrap(a.cfg.ProviderID, spi.ErrRedactionRequired, "cloud call without redacted extract")
	}
	headers, err := a.bearer(ctx)
	if err != nil {
		return domain.ModelResponse{}, err
	}
	content, usage, err := spi.OpenAICompatibleComplete(ctx, a.client, a.cfg.BaseURL, string(a.cfg.ModelID), req.Extract.Text, headers, a.cfg.ProviderID)
	if err != nil {
		return domain.ModelResponse{}, err
	}
	return spi.ToModelResponse(content, usage), nil
}
