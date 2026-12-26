// Package app wires the Levo runtime: store, event bus, run control, policy,
// executor, provider gateway with the local adapter, agent loop, audit log,
// consent ledger, voice channel, and the session orchestrator.
package app

import (
	"context"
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
	adapter, err := local.New(local.Config{ProviderID: provider, ModelID: model, BaseURL: cfg.ModelURL, Now: unix})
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
	}, nil
}

type dispatch struct{ orch *orchestrator.Orchestrator }

func (d dispatch) Start(ctx context.Context, cmd domain.RunCommand) (domain.RunId, error) {
	return d.orch.Start(ctx, cmd)
}

func (d dispatch) Steer(ctx context.Context, cmd domain.RunCommand) error {
	return d.orch.Steer(ctx, cmd)
}
