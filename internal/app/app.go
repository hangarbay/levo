// Package app wires the Levo runtime: store, event bus, run control, policy,
// executor, provider gateway with the local adapter, agent loop, audit log,
// consent ledger, voice channel, and the session orchestrator.
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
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
	"github.com/hangarbay/levo/internal/model/adapters/chatgpt"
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
	// OpenBrowser opens an authorization URL in the system browser. Optional;
	// tests leave it nil.
	OpenBrowser func(string)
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
	modelMu       sync.Mutex
	openBrowser   func(string)

	loginMu       sync.Mutex
	chatgptLogins map[string]*chatGPTLogin
}

type chatGPTLogin struct {
	flow    *chatgpt.Flow
	authURL string
	status  ChatGPTLoginStatus
}

// ChatGPTLoginStatus is the polled state of an in-progress ChatGPT sign-in.
type ChatGPTLoginStatus struct {
	Status  string `json:"status"` // pending | completed | failed
	AuthURL string `json:"auth_url,omitempty"`
	Error   string `json:"error,omitempty"`
}

// ProviderKind selects the provider-specific setup and wire format.
type ProviderKind string

const (
	ProviderLocal            ProviderKind = "local"
	ProviderOpenAI           ProviderKind = "openai"
	ProviderAnthropic        ProviderKind = "anthropic"
	ProviderOpenAICompatible ProviderKind = "openai-compatible"
	ProviderChatGPT          ProviderKind = "chatgpt"
)

// ModelSelection is a model configuration request. APIKey is accepted once,
// stored through the credential broker and platform vault, and never returned,
// logged, or persisted in settings.
type ModelSelection struct {
	ProviderKind   ProviderKind      `json:"provider_kind,omitempty"`
	ProviderID     domain.ProviderId `json:"provider_id,omitempty"`
	ModelID        domain.ModelId    `json:"model_id,omitempty"`
	BaseURL        string            `json:"base_url,omitempty"`
	APIKey         string            `json:"api_key,omitempty"`
	SupportsVision *bool             `json:"supports_vision,omitempty"`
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
	SupportsVision  bool            `json:"supports_vision,omitempty"`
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
	SupportsScreen  bool              `json:"supports_screen"`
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
	} else if provider == "chatgpt" {
		kind = ProviderChatGPT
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
			} else if saved.ProviderID == "chatgpt" {
				kind = ProviderChatGPT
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
		localCaps := []domain.Capability{domain.CapTextGeneration, domain.CapToolCalls}
		if savedRef != nil && savedRef.SupportsVision {
			localCaps = append(localCaps, domain.CapVision)
		}
		adapter, err = local.New(local.Config{ProviderID: provider, ModelID: model, BaseURL: modelURL, Now: unix, Capabilities: localCaps})
		if err != nil {
			_ = st.Close()
			return nil, err
		}
		probeErr = gw.Register(ctx, adapter)
	default:
		authMode := authModeFor(kind)
		handle, restoreErr := broker.Restore(provider, authMode, savedRefCredentialID(savedRef), savedRefVaultID(savedRef))
		if restoreErr != nil {
			probeErr = restoreErr
			break
		}
		hasCredential = true
		if kind == ProviderChatGPT {
			adapter, err = chatgpt.New(chatgpt.Config{
				ProviderID: provider, ModelID: model, BaseURL: modelURL,
				Tokens: chatgpt.NewManager(broker, handle),
			})
		} else {
			adapter, err = apitoken.New(cloudAdapterConfig(kind, provider, model, modelURL), broker, handle)
		}
		if err != nil {
			_ = st.Close()
			return nil, err
		}
		probeErr = gw.Register(ctx, adapter)
	}

	app := &App{
		Store: st, Bus: bus, Control: ctl, Policy: pol, Executor: ex, Driver: cfg.Driver,
		Consent: consents, Gateway: gw, Orchestrator: nil, Audit: nil, Voice: nil,
		Tasks: tasks.New(), Memory: memstore.New(unix), Now: unix,
		ModelUnavailable: probeErr,
		modelAdapter:     adapter, modelProvider: provider, modelModel: model, modelURL: modelURL,
		modelKind: kind, modelAuthMode: authModeFor(kind), broker: broker,
		hasCredential: hasCredential, openBrowser: cfg.OpenBrowser,
		chatgptLogins: map[string]*chatGPTLogin{},
	}
	runner := agentloop.New(agentloop.Deps{
		Driver: cfg.Driver, Gateway: gw, Policy: pol, Executor: ex, Control: ctl, Bus: bus, Consents: consents, Clock: unix,
		Capabilities: app.ModelCapabilities,
	})
	orch := orchestrator.New(st, bus, ctl, consents, ck)
	orch.SetLoop(runner)
	app.Runner = runner
	app.Orchestrator = orch
	alog := audit.New(unix)
	if err := alog.Attach(ctx, bus, "audit"); err != nil {
		return nil, err
	}
	app.Audit = alog
	voiceCh := voice.New(dispatch{orch: orch}, func(goal string) domain.RunCommand {
		zone := domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}
		budget := domain.RunBudget{MaxSteps: 20, WallClockSeconds: 600, CostMilli: 1000, MaxRetries: 2}
		return domain.RunCommand{Goal: &goal, PrivacyZone: &zone, Budget: &budget}
	})
	app.Voice = voiceCh
	return app, nil
}

// ModelStatus probes the configured model runtime with synthetic data. It
// never returns credential material. Callers should bound the context: an
// unreachable endpoint fails fast.
func (a *App) ModelStatus(ctx context.Context) ModelStatus {
	a.modelMu.Lock()
	defer a.modelMu.Unlock()
	st := ModelStatus{
		ProviderKind: a.modelKind, ProviderID: a.modelProvider, ModelID: a.modelModel,
		BaseURL: a.modelURL, AuthMode: a.modelAuthMode,
		HasCredential: a.hasCredential, ConsentRequired: a.modelAuthMode != domain.AuthLocalSocket,
		SupportsScreen: a.supportsScreenFramesLocked(),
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
func (a *App) ActiveProviderID() domain.ProviderId {
	a.modelMu.Lock()
	defer a.modelMu.Unlock()
	return a.modelProvider
}

// ModelCapabilities reports the configured model's declared capabilities for
// optional capabilities such as Vision.
func (a *App) ModelCapabilities() []domain.Capability {
	a.modelMu.Lock()
	defer a.modelMu.Unlock()
	if a.modelAdapter == nil {
		return nil
	}
	return append([]domain.Capability(nil), a.modelAdapter.Record().Capabilities...)
}

// SupportsScreenFrames reports whether the configured provider declares
// Vision and can accept an authorized screen frame.
func (a *App) SupportsScreenFrames() bool {
	a.modelMu.Lock()
	defer a.modelMu.Unlock()
	return a.supportsScreenFramesLocked()
}

func (a *App) supportsScreenFramesLocked() bool {
	if a.modelAdapter == nil {
		return false
	}
	for _, c := range a.modelAdapter.Record().Capabilities {
		if c == domain.CapVision {
			return true
		}
	}
	return false
}

// ActiveModelIsCloud reports whether the configured provider requires
// per-task egress consent.
func (a *App) ActiveModelIsCloud() bool {
	a.modelMu.Lock()
	defer a.modelMu.Unlock()
	return a.modelAuthMode != domain.AuthLocalSocket
}

// ConfigureModel replaces the configured provider and probes it. A failed
// probe is returned in the status (not as an error) so the wizard can save an
// endpoint or credential that is not valid/running yet; only invalid
// configuration returns an error. API keys go straight to the credential
// broker and platform vault and are never retained by the app.
func (a *App) ConfigureModel(ctx context.Context, sel ModelSelection) (ModelStatus, error) {
	a.modelMu.Lock()
	defer a.modelMu.Unlock()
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
	vision := true
	if sel.ProviderKind == ProviderLocal {
		vision = sel.SupportsVision != nil && *sel.SupportsVision
	} else if sel.SupportsVision != nil {
		vision = *sel.SupportsVision
	}
	switch sel.ProviderKind {
	case ProviderLocal:
		localCaps := []domain.Capability{domain.CapTextGeneration, domain.CapToolCalls}
		if vision {
			localCaps = append(localCaps, domain.CapVision)
		}
		localAdapter, err := local.New(local.Config{
			ProviderID: sel.ProviderID, ModelID: sel.ModelID, BaseURL: sel.BaseURL, Now: a.Now, Capabilities: localCaps,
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
		cloudCfg := cloudAdapterConfig(sel.ProviderKind, sel.ProviderID, sel.ModelID, sel.BaseURL)
		if !vision {
			cloudCfg.Capabilities = []domain.Capability{domain.CapTextGeneration, domain.CapToolCalls}
		}
		cloudAdapter, err := apitoken.New(cloudCfg, a.broker, handle)
		if err != nil {
			return ModelStatus{}, err
		}
		adapter = cloudAdapter
		if oldProvider != "" && oldProvider != sel.ProviderID {
			a.Gateway.Unregister(oldProvider)
		}
		probeErr = a.Gateway.Register(ctx, adapter)
	case ProviderChatGPT:
		return ModelStatus{}, errors.New("use the ChatGPT sign-in flow for this provider")
	default:
		return ModelStatus{}, fmt.Errorf("unsupported provider kind %q", sel.ProviderKind)
	}
	raw, err := json.Marshal(modelConfig{
		ProviderKind: sel.ProviderKind, ProviderID: string(sel.ProviderID), ModelID: string(sel.ModelID),
		BaseURL: sel.BaseURL, AuthMode: authModeFor(sel.ProviderKind),
		CredentialID: handle.HandleID, CredentialVault: vaultID, SupportsVision: vision,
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
	switch kind {
	case ProviderLocal:
		return domain.AuthLocalSocket
	case ProviderChatGPT:
		return domain.AuthSubscriptionSession
	default:
		return domain.AuthAPIKey
	}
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
	cfg := apitoken.Config{
		ProviderID: provider, ModelID: model, BaseURL: baseURL,
		// Cloud providers in this preset group support vision attachments; the
		// screen frame is sent only with explicit ScreenFrames consent.
		Capabilities: []domain.Capability{domain.CapTextGeneration, domain.CapToolCalls, domain.CapVision},
	}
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

// StartChatGPTLogin starts the official ChatGPT OAuth PKCE flow. The browser
// receives OpenAI's authorization page; the returned login id is polled with
// ChatGPTLoginStatus. On success the token bundle goes to the vault and the
// ChatGPT adapter becomes the configured model.
func (a *App) StartChatGPTLogin(ctx context.Context, providerID domain.ProviderId, modelID domain.ModelId) (string, string, error) {
	if providerID == "" {
		providerID = "chatgpt"
	}
	if modelID == "" {
		modelID = "gpt-5.1-codex"
	}
	flow, err := chatgpt.StartFlow()
	if err != nil {
		return "", "", err
	}
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		flow.Close()
		return "", "", err
	}
	id := hex.EncodeToString(idBytes[:])
	login := &chatGPTLogin{
		flow: flow, authURL: flow.URL(),
		status: ChatGPTLoginStatus{Status: "pending", AuthURL: flow.URL()},
	}
	a.loginMu.Lock()
	if a.chatgptLogins == nil {
		a.chatgptLogins = map[string]*chatGPTLogin{}
	}
	a.chatgptLogins[id] = login
	a.loginMu.Unlock()
	if a.openBrowser != nil {
		go a.openBrowser(flow.URL())
	}
	go a.completeChatGPTLogin(id, providerID, modelID)
	return id, flow.URL(), nil
}

func (a *App) completeChatGPTLogin(id string, providerID domain.ProviderId, modelID domain.ModelId) {
	a.loginMu.Lock()
	login := a.chatgptLogins[id]
	a.loginMu.Unlock()
	if login == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	tok, err := login.flow.Wait(ctx)
	login.flow.Close()
	if err != nil {
		a.setChatGPTLogin(id, ChatGPTLoginStatus{Status: "failed", AuthURL: login.authURL, Error: err.Error()})
		return
	}
	raw, err := json.Marshal(tok)
	if err != nil {
		a.setChatGPTLogin(id, ChatGPTLoginStatus{Status: "failed", AuthURL: login.authURL, Error: "token encode failed"})
		return
	}
	handle, vaultID, err := a.broker.StoreRestorable(providerID, domain.AuthSubscriptionSession, string(raw))
	if err != nil {
		a.setChatGPTLogin(id, ChatGPTLoginStatus{Status: "failed", AuthURL: login.authURL, Error: "could not store ChatGPT credential"})
		return
	}
	adapter, err := chatgpt.New(chatgpt.Config{ProviderID: providerID, ModelID: modelID, Tokens: chatgpt.NewManager(a.broker, handle)})
	if err != nil {
		a.setChatGPTLogin(id, ChatGPTLoginStatus{Status: "failed", AuthURL: login.authURL, Error: err.Error()})
		return
	}
	probeErr := a.Gateway.Register(ctx, adapter)
	cfgRaw, err := json.Marshal(modelConfig{
		ProviderKind: ProviderChatGPT, ProviderID: string(providerID), ModelID: string(modelID),
		BaseURL: chatgpt.CodexBaseURL, AuthMode: domain.AuthSubscriptionSession,
		CredentialID: handle.HandleID, CredentialVault: vaultID,
	})
	if err == nil {
		err = a.Store.SaveSetting(context.Background(), modelConfigKey, string(cfgRaw))
	}
	if err != nil {
		a.setChatGPTLogin(id, ChatGPTLoginStatus{Status: "failed", AuthURL: login.authURL, Error: "could not save model configuration"})
		return
	}
	a.modelMu.Lock()
	oldProvider := a.modelProvider
	oldKind := a.modelKind
	oldHas := a.hasCredential
	a.modelAdapter = adapter
	a.modelProvider = providerID
	a.modelModel = modelID
	a.modelURL = chatgpt.CodexBaseURL
	a.modelKind = ProviderChatGPT
	a.modelAuthMode = domain.AuthSubscriptionSession
	a.modelHandle = handle
	a.modelVaultID = vaultID
	a.hasCredential = true
	a.ModelUnavailable = probeErr
	unregister := oldProvider != "" && oldProvider != providerID
	a.modelMu.Unlock()
	if unregister {
		a.Gateway.Unregister(oldProvider)
	} else if oldKind != ProviderChatGPT && oldHas && oldProvider != providerID {
		_ = a.broker.Forget(oldProvider)
	}
	a.setChatGPTLogin(id, ChatGPTLoginStatus{Status: "completed", AuthURL: login.authURL})
}

func (a *App) setChatGPTLogin(id string, status ChatGPTLoginStatus) {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()
	if login, ok := a.chatgptLogins[id]; ok && login != nil {
		login.status = status
	}
}

// CancelChatGPTLogin aborts an in-progress sign-in and closes its callback
// listener.
func (a *App) CancelChatGPTLogin(id string) bool {
	a.loginMu.Lock()
	login, ok := a.chatgptLogins[id]
	if ok {
		delete(a.chatgptLogins, id)
	}
	a.loginMu.Unlock()
	if ok && login != nil && login.flow != nil {
		login.flow.Close()
	}
	return ok
}

// ChatGPTLoginStatus returns the current state of a sign-in attempt.
func (a *App) ChatGPTLoginStatus(id string) (ChatGPTLoginStatus, bool) {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()
	login, ok := a.chatgptLogins[id]
	if !ok || login == nil {
		return ChatGPTLoginStatus{}, false
	}
	return login.status, true
}

type dispatch struct{ orch *orchestrator.Orchestrator }

func (d dispatch) Start(ctx context.Context, cmd domain.RunCommand) (domain.RunId, error) {
	return d.orch.Start(ctx, cmd)
}

func (d dispatch) Steer(ctx context.Context, cmd domain.RunCommand) error {
	return d.orch.Steer(ctx, cmd)
}
