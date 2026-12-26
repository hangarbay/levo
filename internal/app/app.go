// Package app wires the Levo runtime: store, event bus, run control, policy,
// executor, provider gateway with the local adapter, agent loop, audit log,
// consent ledger, voice channel, and the session orchestrator.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/hangarbay/levo/internal/core/agentloop"
	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/executor"
	"github.com/hangarbay/levo/internal/core/orchestrator"
	"github.com/hangarbay/levo/internal/core/policy"
	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/core/tasks"
	"github.com/hangarbay/levo/internal/core/voice"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/adapters/apitoken"
	"github.com/hangarbay/levo/internal/model/adapters/local"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/model/gateway"
	"github.com/hangarbay/levo/internal/model/registry"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/storage/audit"
	"github.com/hangarbay/levo/internal/storage/consent"
	memstore "github.com/hangarbay/levo/internal/storage/memory"
	"github.com/hangarbay/levo/internal/storage/store"
	"github.com/hangarbay/levo/internal/storage/vault"
)

// Config configures the runtime.
type Config struct {
	StorePath  string
	Driver     driver.Driver
	ProviderID domain.ProviderId
	ModelID    domain.ModelId
	ModelURL   string
	Now        func() time.Time
	// Vault stores provider credentials. Tests inject an in-memory vault; nil
	// uses the platform vault (macOS keychain, Windows DPAPI, Linux libsecret).
	Vault vault.Vault
}

// App holds the wired runtime.
type App struct {
	Store        *store.Store
	Bus          *eventbus.Bus
	Control      *runcontrol.Controller
	Policy       *policy.Policy
	Executor     *executor.Executor
	Driver       driver.Driver
	Consent      *consent.Store
	Gateway      *gateway.Gateway
	Runner       *agentloop.Runner
	Orchestrator *orchestrator.Orchestrator
	Audit        *audit.Log
	Voice        *voice.Channel
	Tasks        *tasks.Queue
	Memory       *memstore.Store
	Now          func() int64
	// ModelUnavailable is the startup probe failure, or nil. The gateway
	// re-probes before every dispatch, so the runtime recovers by itself.
	ModelUnavailable error

	modelAdapter  spi.Adapter
	modelProvider domain.ProviderId
	modelModel    domain.ModelId
	modelURL      string
	modelKind     ProviderKind
	modelAuthMode domain.AuthMode
	broker        *credbroker.Broker
	modelHandle   domain.CredentialHandle
	modelVaultID  string
	hasCredential bool
}

// ProviderKind selects the provider-specific setup and wire format.
type ProviderKind string

const (
	ProviderLocal            ProviderKind = "local"
	ProviderOpenAI           ProviderKind = "openai"
	ProviderAnthropic        ProviderKind = "anthropic"
	ProviderOpenAICompatible ProviderKind = "openai-compatible"
)

// ModelSelection is a model configuration request. APIKey is accepted once,
// stored through the credential broker and platform vault, and never returned,
// logged, or persisted in settings.
type ModelSelection struct {
	ProviderKind ProviderKind      `json:"provider_kind,omitempty"`
	ProviderID   domain.ProviderId `json:"provider_id,omitempty"`
	ModelID      domain.ModelId    `json:"model_id,omitempty"`
	BaseURL      string            `json:"base_url,omitempty"`
	APIKey       string            `json:"api_key,omitempty"`
}

// modelConfig is the persisted model runtime configuration. Credentials are
// not here: only opaque handle/vault references. Local runtimes need no
// secrets and use loopback-only endpoints.
type modelConfig struct {
	ProviderKind    ProviderKind    `json:"provider_kind,omitempty"`
	ProviderID      string          `json:"provider_id,omitempty"`
	ModelID         string          `json:"model_id,omitempty"`
	BaseURL         string          `json:"base_url,omitempty"`
	AuthMode        domain.AuthMode `json:"auth_mode,omitempty"`
	CredentialID    string          `json:"credential_id,omitempty"`
	CredentialVault string          `json:"credential_vault,omitempty"`
}

const modelConfigKey = "model.config"

// ModelStatus is the current local model runtime state for setup UIs. It
// never contains credentials.
type ModelStatus struct {
	ProviderKind    ProviderKind      `json:"provider_kind"`
	ProviderID      domain.ProviderId `json:"provider_id"`
	ModelID         domain.ModelId    `json:"model_id"`
	BaseURL         string            `json:"base_url"`
	AuthMode        domain.AuthMode   `json:"auth_mode"`
	HasCredential   bool              `json:"has_credential"`
	ConsentRequired bool              `json:"consent_required"`
	Reachable       bool              `json:"reachable"`
	Error           string            `json:"error,omitempty"`
}

type clock struct{ now func() time.Time }

func (c clock) Now() time.Time { return c.now().UTC() }

// New builds and wires the runtime. The model URL must be a loopback
// OpenAI-compatible endpoint.
func New(ctx context.Context, cfg Config) (*App, error) {
	if cfg.Driver == nil {
		return nil, errors.New("app: driver is required")
	}
	if cfg.ModelURL == "" {
		return nil, errors.New("app: model URL is required")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	unix := func() int64 { return now().UTC().Unix() }
	ck := clock{now: now}

	st, err := store.OpenWithClock(cfg.StorePath, ck)
	if err != nil {
		return nil, err
	}
	bus := eventbus.New()
	ctl := runcontrol.New(ck)
	pol := policy.New(st, bus, ck)
	ex := executor.New(pol, cfg.Driver, st)
	consents := consent.New(bus, unix)
	reg := registry.New()
	gw := gateway.New(reg, consents, bus, nil, ck)

	provider := cfg.ProviderID
	if provider == "" {
		provider = "ollama"
	}
	model := cfg.ModelID
	if model == "" {
		model = "llama3"
	}
	modelURL := cfg.ModelURL
	kind := ProviderLocal
	if provider == "openai" {
		kind = ProviderOpenAI
	} else if provider == "anthropic" {
		kind = ProviderAnthropic
	}
	var savedRef *modelConfig
	if raw, ok, err := st.LoadSetting(ctx, modelConfigKey); err == nil && ok {
		var saved modelConfig
		if json.Unmarshal([]byte(raw), &saved) == nil {
			savedRef = &saved
			if saved.ProviderKind != "" {
				kind = saved.ProviderKind
			} else if saved.ProviderID == "openai" {
				kind = ProviderOpenAI
			} else if saved.ProviderID == "anthropic" {
				kind = ProviderAnthropic
			}
			if saved.ProviderID != "" {
				provider = domain.ProviderId(saved.ProviderID)
			}
			if saved.ModelID != "" {
				model = domain.ModelId(saved.ModelID)
			}
			if saved.BaseURL != "" {
				modelURL = saved.BaseURL
			}
		}
	}
	v := cfg.Vault
	if v == nil {
		v = vault.NewPlatformVault()
	}
	broker := credbroker.New(v)
	var adapter spi.Adapter
	var probeErr error
	hasCredential := false
	switch kind {
	case ProviderLocal:
		adapter, err = local.New(local.Config{ProviderID: provider, ModelID: model, BaseURL: modelURL, Now: unix})
		if err != nil {
			_ = st.Close()
			return nil, err
		}
		probeErr = gw.Register(ctx, adapter)
	default:
		handle, restoreErr := broker.Restore(provider, domain.AuthAPIKey, savedRefCredentialID(savedRef), savedRefVaultID(savedRef))
		if restoreErr != nil {
			probeErr = restoreErr
			break
		}
		hasCredential = true
		adapter, err = apitoken.New(cloudAdapterConfig(kind, provider, model, modelURL), broker, handle)
		if err != nil {
			_ = st.Close()
			return nil, err
		}
		probeErr = gw.Register(ctx, adapter)
	}
	if probeErr != nil && !errors.Is(probeErr, spi.ErrProviderUnavailable) && !errors.Is(probeErr, credbroker.ErrUnknownHandle) && !errors.Is(probeErr, vault.ErrNotFound) {
		_ = st.Close()
		return nil, probeErr
	}

	runner := agentloop.New(agentloop.Deps{
		Driver: cfg.Driver, Gateway: gw, Policy: pol, Executor: ex, Control: ctl, Bus: bus, Consents: consents, Clock: unix,
	})
	orch := orchestrator.New(st, bus, ctl, consents, ck)
	orch.SetLoop(runner)

	alog := audit.New(unix)
	if err := alog.Attach(ctx, bus, "audit"); err != nil {
		return nil, err
	}
	voiceCh := voice.New(dispatch{orch: orch}, func(goal string) domain.RunCommand {
		zone := domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}
		budget := domain.RunBudget{MaxSteps: 20, WallClockSeconds: 600, CostMilli: 1000, MaxRetries: 2}
		return domain.RunCommand{Goal: &goal, PrivacyZone: &zone, Budget: &budget}
	})
	return &App{
		Store: st, Bus: bus, Control: ctl, Policy: pol, Executor: ex, Driver: cfg.Driver,
		Consent: consents, Gateway: gw, Runner: runner, Orchestrator: orch, Audit: alog, Voice: voiceCh,
		Tasks: tasks.New(), Memory: memstore.New(unix), Now: unix,
		ModelUnavailable: probeErr,
		modelAdapter:     adapter, modelProvider: provider, modelModel: model, modelURL: modelURL,
		modelKind: kind, modelAuthMode: authModeFor(kind), broker: broker,
		hasCredential: hasCredential,
	}, nil
}

// ModelStatus probes the configured model runtime with synthetic data. It
// never returns credential material. Callers should bound the context: an
// unreachable endpoint fails fast.
func (a *App) ModelStatus(ctx context.Context) ModelStatus {
	st := ModelStatus{
		ProviderKind: a.modelKind, ProviderID: a.modelProvider, ModelID: a.modelModel,
		BaseURL: a.modelURL, AuthMode: a.modelAuthMode,
		HasCredential: a.hasCredential, ConsentRequired: a.modelAuthMode != domain.AuthLocalSocket,
	}
	if a.modelAdapter == nil {
		st.Error = "model credential is unavailable; re-enter the API key"
		return st
	}
	if _, err := a.modelAdapter.Probe(ctx); err != nil {
		st.Error = err.Error()
		return st
	}
	st.Reachable = true
	return st
}

// ActiveProviderID is the provider the setup wizard configured. Cloud starts
// use it as the only consent candidate.
func (a *App) ActiveProviderID() domain.ProviderId { return a.modelProvider }

// ActiveModelIsCloud reports whether the configured provider requires
// per-task egress consent.
func (a *App) ActiveModelIsCloud() bool { return a.modelAuthMode != domain.AuthLocalSocket }

// ConfigureModel replaces the configured provider and probes it. A failed
// probe is returned in the status (not as an error) so the wizard can save an
// endpoint or credential that is not valid/running yet; only invalid
// configuration returns an error. API keys go straight to the credential
// broker and platform vault and are never retained by the app.
func (a *App) ConfigureModel(ctx context.Context, sel ModelSelection) (ModelStatus, error) {
	if sel.ProviderKind == "" {
		switch sel.ProviderID {
		case "openai":
			sel.ProviderKind = ProviderOpenAI
		case "anthropic":
			sel.ProviderKind = ProviderAnthropic
		default:
			sel.ProviderKind = ProviderLocal
		}
	}
	if sel.ProviderID == "" {
		switch sel.ProviderKind {
		case ProviderOpenAI:
			sel.ProviderID = "openai"
		case ProviderAnthropic:
			sel.ProviderID = "anthropic"
		case ProviderOpenAICompatible:
			sel.ProviderID = "openai-compatible"
		default:
			sel.ProviderID = "ollama"
		}
	}
	if sel.ModelID == "" {
		return ModelStatus{}, errors.New("model_id is required")
	}
	oldProvider, oldKind, oldHasCredential := a.modelProvider, a.modelKind, a.hasCredential
	var adapter spi.Adapter
	var handle domain.CredentialHandle
	var vaultID string
	var probeErr error
	switch sel.ProviderKind {
	case ProviderLocal:
		localAdapter, err := local.New(local.Config{
			ProviderID: sel.ProviderID, ModelID: sel.ModelID, BaseURL: sel.BaseURL, Now: a.Now,
		})
		if err != nil {
			return ModelStatus{}, err
		}
		adapter, handle, vaultID = localAdapter, domain.CredentialHandle{}, ""
		if oldProvider != "" && oldProvider != sel.ProviderID {
			a.Gateway.Unregister(oldProvider)
		}
		probeErr = a.Gateway.Register(ctx, adapter)
	case ProviderOpenAI, ProviderAnthropic, ProviderOpenAICompatible:
		baseURL, err := cloudBaseURL(sel.ProviderKind, sel.BaseURL)
		if err != nil {
			return ModelStatus{}, err
		}
		sel.BaseURL = baseURL
		switch {
		case sel.APIKey != "":
			h, vid, err := a.broker.StoreRestorable(sel.ProviderID, domain.AuthAPIKey, sel.APIKey)
			if err != nil {
				return ModelStatus{}, err
			}
			handle, vaultID = h, vid
		case a.hasCredential && a.modelProvider == sel.ProviderID && a.modelHandle.HandleID != "":
			handle, vaultID = a.modelHandle, a.modelVaultID
		default:
			return ModelStatus{}, errors.New("api_key is required for cloud providers")
		}
		cloudAdapter, err := apitoken.New(cloudAdapterConfig(sel.ProviderKind, sel.ProviderID, sel.ModelID, sel.BaseURL), a.broker, handle)
		if err != nil {
			return ModelStatus{}, err
		}
		adapter = cloudAdapter
		if oldProvider != "" && oldProvider != sel.ProviderID {
			a.Gateway.Unregister(oldProvider)
		}
		probeErr = a.Gateway.Register(ctx, adapter)
	default:
		return ModelStatus{}, fmt.Errorf("unsupported provider kind %q", sel.ProviderKind)
	}
	raw, err := json.Marshal(modelConfig{
		ProviderKind: sel.ProviderKind, ProviderID: string(sel.ProviderID), ModelID: string(sel.ModelID),
		BaseURL: sel.BaseURL, AuthMode: authModeFor(sel.ProviderKind),
		CredentialID: handle.HandleID, CredentialVault: vaultID,
	})
	if err != nil {
		return ModelStatus{}, err
	}
	if err := a.Store.SaveSetting(context.Background(), modelConfigKey, string(raw)); err != nil {
		return ModelStatus{}, err
	}
	// The old configuration is no longer the active model; forget its stored
	// credential when the provider changes.
	if oldKind != sel.ProviderKind && oldHasCredential && oldProvider != sel.ProviderID {
		_ = a.broker.Forget(oldProvider)
	}
	a.modelAdapter = adapter
	a.modelProvider = sel.ProviderID
	a.modelModel = sel.ModelID
	a.modelURL = sel.BaseURL
	a.modelKind = sel.ProviderKind
	a.modelAuthMode = authModeFor(sel.ProviderKind)
	a.modelHandle = handle
	a.modelVaultID = vaultID
	a.hasCredential = sel.ProviderKind != ProviderLocal
	a.ModelUnavailable = probeErr
	st := ModelStatus{
		ProviderKind: sel.ProviderKind, ProviderID: sel.ProviderID, ModelID: sel.ModelID, BaseURL: sel.BaseURL,
		AuthMode: authModeFor(sel.ProviderKind), HasCredential: sel.ProviderKind != ProviderLocal,
		ConsentRequired: sel.ProviderKind != ProviderLocal, Reachable: probeErr == nil,
	}
	if probeErr != nil {
		st.Error = probeErr.Error()
	}
	return st, nil
}

func authModeFor(kind ProviderKind) domain.AuthMode {
	if kind == ProviderLocal {
		return domain.AuthLocalSocket
	}
	return domain.AuthAPIKey
}

func savedRefCredentialID(c *modelConfig) string {
	if c == nil {
		return ""
	}
	return c.CredentialID
}

func savedRefVaultID(c *modelConfig) string {
	if c == nil {
		return ""
	}
	return c.CredentialVault
}

func cloudAdapterConfig(kind ProviderKind, provider domain.ProviderId, model domain.ModelId, baseURL string) apitoken.Config {
	cfg := apitoken.Config{ProviderID: provider, ModelID: model, BaseURL: baseURL}
	switch kind {
	case ProviderAnthropic:
		cfg.AuthHeader = "x-api-key"
		cfg.ExtraHeaders = map[string]string{"anthropic-version": "2023-06-01"}
	}
	return cfg
}

func cloudBaseURL(kind ProviderKind, supplied string) (string, error) {
	if supplied == "" {
		switch kind {
		case ProviderOpenAI:
			supplied = "https://api.openai.com"
		case ProviderAnthropic:
			supplied = "https://api.anthropic.com"
		default:
			return "", errors.New("base_url is required")
		}
	}
	u, err := url.Parse(supplied)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", errors.New("cloud providers require an https base URL")
	}
	return strings.TrimRight(supplied, "/"), nil
}

type dispatch struct{ orch *orchestrator.Orchestrator }

func (d dispatch) Start(ctx context.Context, cmd domain.RunCommand) (domain.RunId, error) {
	return d.orch.Start(ctx, cmd)
}

func (d dispatch) Steer(ctx context.Context, cmd domain.RunCommand) error {
	return d.orch.Steer(ctx, cmd)
}
