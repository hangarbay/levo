package gateway_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/adapters/apitoken"
	"github.com/hangarbay/levo/internal/model/adapters/local"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/model/gateway"
	"github.com/hangarbay/levo/internal/model/registry"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/storage/consent"
	"github.com/hangarbay/levo/internal/storage/vault"
	"github.com/hangarbay/levo/internal/testkit"
)

type fakeProvider struct {
	mu         sync.Mutex
	modelsFail atomic.Bool
	chatFail   atomic.Bool
	models     atomic.Int64
	chats      atomic.Int64
	lastBody   string
	lastAuth   string
}

func (f *fakeProvider) start(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		f.models.Add(1)
		if f.modelsFail.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		f.mu.Lock()
		f.lastAuth = r.Header.Get("Authorization")
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		f.chats.Add(1)
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.lastBody = string(body)
		f.lastAuth = r.Header.Get("Authorization")
		f.mu.Unlock()
		if f.chatFail.Load() {
			http.Error(w, "failure", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"answer"}}],"usage":{"prompt_tokens":9,"completion_tokens":4}}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeProvider) body() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastBody
}

type usageSink struct {
	mu      sync.Mutex
	records []gateway.UsageRecord
}

func (u *usageSink) Record(r gateway.UsageRecord) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.records = append(u.records, r)
}

func (u *usageSink) all() []gateway.UsageRecord {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]gateway.UsageRecord(nil), u.records...)
}

type fixture struct {
	gw       *gateway.Gateway
	reg      *registry.Registry
	consents *consent.Store
	bus      *eventbus.Bus
	usage    *usageSink
	clock    *testkit.FakeClock
	broker   *credbroker.Broker
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	clock := testkit.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	bus := eventbus.New()
	reg := registry.New()
	consents := consent.New(bus, clock.Unix)
	usage := &usageSink{}
	gw := gateway.New(reg, consents, bus, usage, clock)
	return &fixture{gw: gw, reg: reg, consents: consents, bus: bus, usage: usage, clock: clock, broker: credbroker.New(vault.NewMemoryVault())}
}

func (f *fixture) localAdapter(t *testing.T, srv *httptest.Server) *local.Adapter {
	t.Helper()
	a, err := local.New(local.Config{ProviderID: "ollama", ModelID: "llama3", BaseURL: srv.URL, Now: f.clock.Unix})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (f *fixture) cloudAdapter(t *testing.T, srv *httptest.Server) *apitoken.Adapter {
	t.Helper()
	handle, err := f.broker.Store("openai", domain.AuthAPIKey, "sk-cloud-key")
	if err != nil {
		t.Fatal(err)
	}
	a, err := apitoken.New(apitoken.Config{ProviderID: "openai", ModelID: "gpt-x", BaseURL: srv.URL, Now: f.clock.Unix}, f.broker, handle)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func localCall(step string) gateway.Call {
	return gateway.Call{
		TaskID: "task-1",
		Request: spi.Request{
			Model: domain.ModelRequest{RunID: "run-1", StepID: domain.StepId(step), PrivacyZone: domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}},
			Input: "local observation text",
		},
	}
}

func cloudZone() domain.PrivacyZone {
	return domain.PrivacyZone{Mode: domain.PrivacyCloudOptIn, AllowedProviders: []domain.ProviderId{"openai"}}
}

func TestGateway_LocalOnlySucceedsAndRecordsUsage(t *testing.T) {
	f := newFixture(t)
	localSrv := (&fakeProvider{}).start(t)
	cloud := &fakeProvider{}
	cloudSrv := cloud.start(t)
	if err := f.gw.Register(context.Background(), f.localAdapter(t, localSrv)); err != nil {
		t.Fatal(err)
	}
	_ = f.gw.Register(context.Background(), f.cloudAdapter(t, cloudSrv))
	// Even with a consent present, a LocalOnly call must use the local adapter.
	_ = f.consents.Grant(domain.Consent{TaskID: "task-1", ProviderID: "openai", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}})

	resp, err := f.gw.Complete(context.Background(), localCall("s1"))
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Thought == nil || *resp.Thought != "answer" || resp.Usage.TokensIn != 9 || resp.Usage.TokensOut != 4 {
		t.Fatalf("response = %+v", resp)
	}
	if cloud.chats.Load() != 0 {
		t.Fatal("LocalOnly call reached the cloud provider")
	}
	recs := f.usage.all()
	if len(recs) != 1 || !recs[0].OK || recs[0].AuthMode != domain.AuthLocalSocket || recs[0].ProviderID != "ollama" || recs[0].TokensIn != 9 || recs[0].StepID != "s1" {
		t.Fatalf("usage = %+v", recs)
	}
}

func TestGateway_LocalOnlyNeverFallsBackToCloud(t *testing.T) {
	f := newFixture(t)
	cloud := &fakeProvider{}
	cloudSrv := cloud.start(t)
	if err := f.gw.Register(context.Background(), f.cloudAdapter(t, cloudSrv)); err != nil {
		t.Fatal(err)
	}
	events, _ := f.bus.Subscribe("ui", eventbus.Options{})
	_, err := f.gw.Complete(context.Background(), localCall("s1"))
	if !errors.Is(err, gateway.ErrNoEligibleProvider) {
		t.Fatalf("Complete err = %v, want ErrNoEligibleProvider", err)
	}
	if cloud.chats.Load() != 0 {
		t.Fatal("cloud adapter was called in a LocalOnly zone")
	}
	if len(events) != 0 {
		t.Fatalf("unexpected events: %d", len(events))
	}
}

func TestGateway_CloudRequiresPerTaskConsent(t *testing.T) {
	f := newFixture(t)
	cloud := &fakeProvider{}
	cloudSrv := cloud.start(t)
	if err := f.gw.Register(context.Background(), f.cloudAdapter(t, cloudSrv)); err != nil {
		t.Fatal(err)
	}
	events, _ := f.bus.Subscribe("events", eventbus.Options{})

	call := gateway.Call{TaskID: "task-1", Request: spi.Request{
		Model:   domain.ModelRequest{RunID: "run-1", StepID: "s1", PrivacyZone: cloudZone()},
		Input:   "raw text",
		Extract: &domain.EgressExtract{Text: "redacted text"},
	}}
	_, err := f.gw.Complete(context.Background(), call)
	if !errors.Is(err, gateway.ErrConsentRequired) {
		t.Fatalf("Complete err = %v, want ErrConsentRequired", err)
	}
	if cloud.chats.Load() != 0 {
		t.Fatal("cloud adapter called without consent")
	}
	e := <-events
	if e.Type != domain.EventConsentRequested || e.Payload["provider_0"] != "openai" || e.Payload["task_id"] != "task-1" {
		t.Fatalf("event = %+v, want ConsentRequested for openai", e)
	}
	// Consent for another task does not help.
	if err := f.consents.Grant(domain.Consent{TaskID: "task-2", ProviderID: "openai", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.Complete(context.Background(), call); !errors.Is(err, gateway.ErrConsentRequired) {
		t.Fatalf("consent for another task must not satisfy call: %v", err)
	}
}

func TestGateway_CloudSendsRedactedExtractOnly(t *testing.T) {
	f := newFixture(t)
	cloud := &fakeProvider{}
	cloudSrv := cloud.start(t)
	if err := f.gw.Register(context.Background(), f.cloudAdapter(t, cloudSrv)); err != nil {
		t.Fatal(err)
	}
	if err := f.consents.Grant(domain.Consent{TaskID: "task-1", ProviderID: "openai", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}); err != nil {
		t.Fatal(err)
	}
	call := gateway.Call{TaskID: "task-1", Request: spi.Request{
		Model:   domain.ModelRequest{RunID: "run-1", StepID: "s1", PrivacyZone: cloudZone()},
		Input:   "RAW SECRET hunter2",
		Extract: &domain.EgressExtract{Text: "redacted body only", Redactions: []string{"password-field in AX path /p"}},
	}}
	resp, err := f.gw.Complete(context.Background(), call)
	if err != nil || resp.Thought == nil || *resp.Thought != "answer" {
		t.Fatalf("Complete = %+v, %v", resp, err)
	}
	if body := cloud.body(); strings.Contains(body, "RAW SECRET") || strings.Contains(body, "hunter2") || !strings.Contains(body, "redacted body only") {
		t.Fatalf("provider request body = %s", body)
	}
	recs := f.usage.all()
	if len(recs) != 1 || !recs[0].OK || recs[0].AuthMode != domain.AuthAPIKey {
		t.Fatalf("usage = %+v", recs)
	}

	// A missing extract is refused before any provider call.
	before := cloud.chats.Load()
	call.Request.Extract = nil
	if _, err := f.gw.Complete(context.Background(), call); !errors.Is(err, spi.ErrRedactionRequired) {
		t.Fatalf("Complete(nil extract) err = %v, want ErrRedactionRequired", err)
	}
	if cloud.chats.Load() != before {
		t.Fatal("provider called without a redacted extract")
	}
}

func TestGateway_StaleProbeReprobesAndFailsClosed(t *testing.T) {
	f := newFixture(t)
	cloud := &fakeProvider{}
	cloudSrv := cloud.start(t)
	adapter := f.cloudAdapter(t, cloudSrv)
	if err := f.gw.Register(context.Background(), adapter); err != nil {
		t.Fatal(err)
	}
	if err := f.consents.Grant(domain.Consent{TaskID: "task-1", ProviderID: "openai", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}); err != nil {
		t.Fatal(err)
	}
	call := gateway.Call{TaskID: "task-1", Request: spi.Request{
		Model:   domain.ModelRequest{RunID: "run-1", StepID: "s1", PrivacyZone: cloudZone()},
		Extract: &domain.EgressExtract{Text: "redacted"},
	}}
	// Advance past the 5 minute TTL and make the probe fail: the gateway must
	// re-probe and fail closed.
	f.clock.Advance(301 * time.Second)
	cloud.modelsFail.Store(true)
	probesBefore := cloud.models.Load()
	if _, err := f.gw.Complete(context.Background(), call); !errors.Is(err, spi.ErrProviderUnavailable) {
		t.Fatalf("Complete with stale+failing probe err = %v, want ErrProviderUnavailable", err)
	}
	if cloud.models.Load() <= probesBefore {
		t.Fatal("gateway did not re-probe a stale probe")
	}
	if cloud.chats.Load() != 0 {
		t.Fatal("provider was called despite failed probe")
	}
	// Provider recovers: re-probe succeeds, the registry is refreshed and the
	// call proceeds without any manual invalidation.
	cloud.modelsFail.Store(false)
	if _, err := f.gw.Complete(context.Background(), call); err != nil {
		t.Fatalf("Complete after provider recovery: %v", err)
	}
	if cloud.chats.Load() != 1 {
		t.Fatalf("chat calls = %d, want 1", cloud.chats.Load())
	}
}

func TestGateway_CapabilityUnsupported(t *testing.T) {
	f := newFixture(t)
	localSrv := (&fakeProvider{}).start(t)
	a, err := local.New(local.Config{ProviderID: "ollama", ModelID: "llama3", BaseURL: localSrv.URL, Capabilities: []domain.Capability{domain.CapTextGeneration}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.Register(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	call := localCall("s1")
	call.Request.Model.RequiredCapabilities = []domain.Capability{domain.CapVision}
	if _, err := f.gw.Complete(context.Background(), call); !errors.Is(err, spi.ErrCapabilityUnsupported) {
		t.Fatalf("Complete err = %v, want ErrCapabilityUnsupported", err)
	}
}

func TestGateway_ProviderFailureEmitsEventAndUsage(t *testing.T) {
	f := newFixture(t)
	failSrv := &fakeProvider{}
	failSrv.chatFail.Store(true)
	srv := failSrv.start(t)
	a, err := local.New(local.Config{ProviderID: "ollama2", ModelID: "m", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	// Registration probes GET /v1/models, which succeeds; only chat fails.
	if err := f.gw.Register(context.Background(), a); err != nil {
		t.Fatalf("Register: %v", err)
	}
	events, _ := f.bus.Subscribe("events", eventbus.Options{})
	if _, err := f.gw.Complete(context.Background(), localCall("s9")); !errors.Is(err, spi.ErrProviderUnavailable) {
		t.Fatalf("Complete err = %v, want ErrProviderUnavailable", err)
	}
	e := <-events
	if e.Type != domain.EventProviderFailed || e.Payload["provider_id"] != "ollama2" {
		t.Fatalf("event = %+v, want ProviderFailed for ollama2", e)
	}
	recs := f.usage.all()
	if len(recs) != 1 || recs[0].OK || recs[0].ErrorKind == "" || recs[0].ProviderID != "ollama2" {
		t.Fatalf("usage = %+v, want a failed record", recs)
	}
}
