// Package app wires the Levo runtime: store, event bus, run control, policy,
// executor, provider gateway with the local adapter, agent loop, audit log,
// consent ledger, voice channel, and the session orchestrator.
package app

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/hangarbay/levo/internal/model/adapters/local"
	"github.com/hangarbay/levo/internal/model/gateway"
	"github.com/hangarbay/levo/internal/model/registry"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/storage/audit"
	"github.com/hangarbay/levo/internal/storage/consent"
	memstore "github.com/hangarbay/levo/internal/storage/memory"
	"github.com/hangarbay/levo/internal/storage/store"
)

// Config configures the runtime.
type Config struct {
	StorePath  string
	Driver     driver.Driver
	ProviderID domain.ProviderId
	ModelID    domain.ModelId
	ModelURL   string
	Now        func() time.Time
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

	modelAdapter  *local.Adapter
	modelProvider domain.ProviderId
	modelModel    domain.ModelId
	modelURL      string
}

// modelConfig is the persisted model runtime configuration. Local runtimes
// need no secrets: the endpoint is loopback-only.
type modelConfig struct {
	ProviderID string `json:"provider_id,omitempty"`
	ModelID    string `json:"model_id,omitempty"`
	BaseURL    string `json:"base_url,omitempty"`
}

const modelConfigKey = "model.config"

// ModelStatus is the current local model runtime state for setup UIs. It
// never contains credentials.
type ModelStatus struct {
	ProviderID domain.ProviderId `json:"provider_id"`
	ModelID    domain.ModelId    `json:"model_id"`
	BaseURL    string            `json:"base_url"`
	Reachable  bool              `json:"reachable"`
	Error      string            `json:"error,omitempty"`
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
	if raw, ok, err := st.LoadSetting(ctx, modelConfigKey); err == nil && ok {
		var saved modelConfig
		if json.Unmarshal([]byte(raw), &saved) == nil {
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
	adapter, err := local.New(local.Config{ProviderID: provider, ModelID: model, BaseURL: modelURL, Now: unix})
	if err != nil {
		return nil, err
	}
	probeErr := gw.Register(ctx, adapter)
	if probeErr != nil && !errors.Is(probeErr, spi.ErrProviderUnavailable) {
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
	}, nil
}

// ModelStatus probes the configured local model runtime with synthetic data.
// Callers should bound the context: an unreachable endpoint fails fast.
func (a *App) ModelStatus(ctx context.Context) ModelStatus {
	st := ModelStatus{ProviderID: a.modelProvider, ModelID: a.modelModel, BaseURL: a.modelURL}
	if a.modelAdapter == nil {
		st.Error = "no model configured"
		return st
	}
	if _, err := a.modelAdapter.Probe(ctx); err != nil {
		st.Error = err.Error()
		return st
	}
	st.Reachable = true
	return st
}

// ConfigureModel replaces the local model runtime configuration and probes it.
// The configuration persists in the local store. A failed probe is reported in
// the returned status (not as an error) so the setup wizard can save an
// endpoint that is not started yet; only invalid configuration returns an error.
func (a *App) ConfigureModel(ctx context.Context, provider domain.ProviderId, model domain.ModelId, baseURL string) (ModelStatus, error) {
	if provider == "" {
		provider = "ollama"
	}
	adapter, err := local.New(local.Config{ProviderID: provider, ModelID: model, BaseURL: baseURL, Now: a.Now})
	if err != nil {
		return ModelStatus{}, err
	}
	raw, err := json.Marshal(modelConfig{ProviderID: string(provider), ModelID: string(model), BaseURL: baseURL})
	if err != nil {
		return ModelStatus{}, err
	}
	if err := a.Store.SaveSetting(context.Background(), modelConfigKey, string(raw)); err != nil {
		return ModelStatus{}, err
	}
	probeErr := a.Gateway.Register(ctx, adapter)
	a.modelAdapter = adapter
	a.modelProvider = provider
	a.modelModel = model
	a.modelURL = baseURL
	a.ModelUnavailable = probeErr
	st := ModelStatus{ProviderID: provider, ModelID: model, BaseURL: baseURL, Reachable: probeErr == nil}
	if probeErr != nil {
		st.Error = probeErr.Error()
	}
	return st, nil
}

type dispatch struct{ orch *orchestrator.Orchestrator }

func (d dispatch) Start(ctx context.Context, cmd domain.RunCommand) (domain.RunId, error) {
	return d.orch.Start(ctx, cmd)
}

func (d dispatch) Steer(ctx context.Context, cmd domain.RunCommand) error {
	return d.orch.Steer(ctx, cmd)
}
