//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ctxengine "github.com/hangarbay/levo/internal/core/context"
	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/orchestrator"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/adapters/apitoken"
	"github.com/hangarbay/levo/internal/model/adapters/local"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/model/gateway"
	"github.com/hangarbay/levo/internal/model/registry"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/storage/consent"
	"github.com/hangarbay/levo/internal/storage/vault"
)

type providerServer struct {
	modelsFail atomic.Bool
	chatFail   atomic.Bool
	models     atomic.Int64
	chats      atomic.Int64
	mu         sync.Mutex
	lastBody   string
}

func (p *providerServer) start(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		p.models.Add(1)
		if p.modelsFail.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		p.chats.Add(1)
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.lastBody = string(body)
		p.mu.Unlock()
		if p.chatFail.Load() {
			http.Error(w, "failure", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "answer"}}},
			"usage":   map[string]int{"prompt_tokens": 6, "completion_tokens": 2},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func (p *providerServer) body() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastBody
}

type usageLog struct {
	mu      sync.Mutex
	records []gateway.UsageRecord
}

func (u *usageLog) Record(r gateway.UsageRecord) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.records = append(u.records, r)
}

func (u *usageLog) all() []gateway.UsageRecord {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]gateway.UsageRecord(nil), u.records...)
}

// TestPhase2_EgressBoundaryGate is the Phase 2 integration gate: per-task
// consent, redacting context engine, provider registry/gateway, real
// adapters over loopback HTTP servers, and the no-silent-escalation rule.
func TestPhase2_EgressBoundaryGate(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	audit, err := h.bus.Subscribe("audit", eventbus.Options{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	consents := consent.New(h.bus, h.clock.Unix)
	usage := &usageLog{}

	localSrv := &providerServer{}
	cloudSrv := &providerServer{}
	localURL := localSrv.start(t).URL
	cloudURL := cloudSrv.start(t).URL

	broker := credbroker.New(vault.NewMemoryVault())
	handle, err := broker.Store("openai", domain.AuthAPIKey, "sk-integration-key")
	if err != nil {
		t.Fatal(err)
	}
	localAdapter, err := local.New(local.Config{ProviderID: "ollama", ModelID: "llama3", BaseURL: localURL, Now: h.clock.Unix})
	if err != nil {
		t.Fatal(err)
	}
	cloudAdapter, err := apitoken.New(apitoken.Config{ProviderID: "openai", ModelID: "gpt-x", BaseURL: cloudURL, Now: h.clock.Unix}, broker, handle)
	if err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	gw := gateway.New(reg, consents, h.bus, usage, h.clock)
	if err := gw.Register(ctx, localAdapter); err != nil {
		t.Fatalf("register local: %v", err)
	}
	if err := gw.Register(ctx, cloudAdapter); err != nil {
		t.Fatalf("register cloud: %v", err)
	}

	// 1. Orchestrator + real consent store: a CloudOptIn run cannot start
	// without per-task consent, and consent granted for the task unlocks it.
	orch := orchestrator.New(h.st, h.bus, h.ctl, consents, h.clock)
	taskID := domain.TaskId("task-q3")
	cloudStart := startCommand("reconcile and email finance", cloudZone("openai"), &taskID)
	if _, err := orch.Start(ctx, cloudStart); !errors.Is(err, orchestrator.ErrConsentRequired) {
		t.Fatalf("Start CloudOptIn without consent err = %v, want ErrConsentRequired", err)
	}
	if err := consents.Grant(domain.Consent{TaskID: taskID, ProviderID: "openai", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	expectEvent(t, audit, domain.EventConsentGranted)
	runID, err := orch.Start(ctx, cloudStart)
	if err != nil {
		t.Fatalf("Start with consent: %v", err)
	}
	expectEvent(t, audit, domain.EventTaskStarted)

	// 2. Context engine: raw password on screen must not enter a cloud-bound
	// context; with consent, only a scrubbed extract exists.
	capture := ctxengine.Capture{
		Digest: domain.Observation{CapturedAt: h.clock.Unix(), ScreenDigest: "screen-1", AXDigest: "ax-1"},
		AX: []ctxengine.AXField{
			{Path: "/window/account/password", Role: "secure text field", Value: "hunter2-very-secret"},
			{Path: "/window/email", Role: "text field", Value: "finance@company.com"},
		},
		OCRText: "Q3 expenses reconciled",
	}
	localPack := ctxengine.BuildContext(ctxengine.BuildInput{RunID: runID, Goal: "reconcile", Capture: capture, Zone: localZone()})
	if localPack.Pack.EgressExtract != nil {
		t.Fatal("LocalOnly context must not build an egress extract")
	}
	cloudPack := ctxengine.BuildContext(ctxengine.BuildInput{
		RunID: runID, Goal: "reconcile", Capture: capture, Zone: cloudZone("openai"), Consents: consents.Active(taskID),
	})
	if cloudPack.Pack.EgressExtract == nil {
		t.Fatal("expected a redacted extract with zone + consent")
	}
	if strings.Contains(cloudPack.Pack.EgressExtract.Text, "hunter2") {
		t.Fatalf("extract leaks password: %s", cloudPack.Pack.EgressExtract.Text)
	}
	if !strings.Contains(cloudPack.Pack.EgressExtract.Text, "finance@company.com") {
		t.Fatal("non-sensitive content missing from extract")
	}

	// 3. LocalOnly call uses the local adapter and never touches the cloud.
	localResp, err := gw.Complete(ctx, gateway.Call{TaskID: taskID, Request: spi.Request{
		Model: domain.ModelRequest{RunID: runID, StepID: "s1", PrivacyZone: localZone()},
		Input: "local observation",
	}})
	if err != nil || localResp.Thought == nil || *localResp.Thought != "answer" {
		t.Fatalf("local Complete = %+v, %v", localResp, err)
	}
	if localSrv.chats.Load() != 1 || cloudSrv.chats.Load() != 0 {
		t.Fatalf("chats local=%d cloud=%d, want 1/0", localSrv.chats.Load(), cloudSrv.chats.Load())
	}

	// 4. Cloud call with consent sends only the redacted extract; raw input
	// (even if accidentally passed) never reaches the provider.
	cloudCall := gateway.Call{TaskID: taskID, Request: spi.Request{
		Model:   domain.ModelRequest{RunID: runID, StepID: "s2", PrivacyZone: cloudZone("openai")},
		Input:   "RAW SECRET hunter2-very-secret",
		Extract: &domain.EgressExtract{Text: cloudPack.Pack.EgressExtract.Text, Redactions: cloudPack.Pack.EgressExtract.Redactions},
	}}
	if _, err := gw.Complete(ctx, cloudCall); err != nil {
		t.Fatalf("cloud Complete: %v", err)
	}
	if cloudSrv.chats.Load() != 1 {
		t.Fatalf("cloud chats = %d, want 1", cloudSrv.chats.Load())
	}
	if body := cloudSrv.body(); strings.Contains(body, "RAW SECRET") || strings.Contains(body, "hunter2") || !strings.Contains(body, "finance@company.com") {
		t.Fatalf("cloud request body = %s", body)
	}

	// 5. Another task has no consent: no silent escalation, no provider call,
	// and a ConsentRequested event for the surface.
	before := cloudSrv.chats.Load()
	if _, err := gw.Complete(ctx, gateway.Call{TaskID: "task-other", Request: cloudCall.Request}); !errors.Is(err, gateway.ErrConsentRequired) {
		t.Fatalf("cloud call without consent err = %v, want ErrConsentRequired", err)
	}
	if cloudSrv.chats.Load() != before {
		t.Fatal("provider called without consent")
	}
	expectEvent(t, audit, domain.EventConsentRequested)

	// 6. Revoking takes effect immediately: the next call is refused again.
	if err := consents.Revoke(taskID, "openai"); err != nil {
		t.Fatal(err)
	}
	expectEvent(t, audit, domain.EventConsentRevoked)
	if _, err := gw.Complete(ctx, cloudCall); !errors.Is(err, gateway.ErrConsentRequired) {
		t.Fatalf("cloud call after revoke err = %v, want ErrConsentRequired", err)
	}
	expectEvent(t, audit, domain.EventConsentRequested)

	// 7. Probe staleness (5 minute TTL): past the TTL the gateway re-probes;
	// a failing probe excludes the provider (fail closed), a recovered probe
	// lets the call proceed.
	if err := consents.Grant(domain.Consent{TaskID: taskID, ProviderID: "openai", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}); err != nil {
		t.Fatal(err)
	}
	expectEvent(t, audit, domain.EventConsentGranted)
	h.clock.Advance(301 * time.Second)
	cloudSrv.modelsFail.Store(true)
	probesBefore := cloudSrv.models.Load()
	before = cloudSrv.chats.Load()
	if _, err := gw.Complete(ctx, cloudCall); !errors.Is(err, spi.ErrProviderUnavailable) {
		t.Fatalf("stale+failing probe err = %v, want ErrProviderUnavailable", err)
	}
	if cloudSrv.models.Load() <= probesBefore {
		t.Fatal("gateway did not re-probe a stale provider")
	}
	if cloudSrv.chats.Load() != before {
		t.Fatal("provider called despite failed probe")
	}
	cloudSrv.modelsFail.Store(false)
	if _, err := gw.Complete(ctx, cloudCall); err != nil {
		t.Fatalf("Complete after provider recovery: %v", err)
	}
	if cloudSrv.chats.Load() != before+1 {
		t.Fatalf("cloud chats after recovery = %d, want %d", cloudSrv.chats.Load(), before+1)
	}

	// 8. Usage records cover every call, including auth mode.
	recs := usage.all()
	if len(recs) < 3 {
		t.Fatalf("usage records = %d, want at least 3 successful calls recorded", len(recs))
	}
	sawLocal, sawCloud := false, false
	for _, r := range recs {
		if r.AuthMode == domain.AuthLocalSocket && r.OK {
			sawLocal = true
		}
		if r.AuthMode == domain.AuthAPIKey && r.OK {
			sawCloud = true
		}
	}
	if !sawLocal || !sawCloud {
		t.Fatalf("usage missing auth modes: local=%v cloud=%v (%+v)", sawLocal, sawCloud, recs)
	}

	// 9. Task end expires consent: nothing carries over.
	if n := consents.ExpireTask(taskID); n != 1 {
		t.Fatalf("ExpireTask removed %d, want 1", n)
	}
	if _, ok := consents.ActiveFor(taskID, "openai", domain.ScopeRedactedContext); ok {
		t.Fatal("consent survived task end")
	}
}
