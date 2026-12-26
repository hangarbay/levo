//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/agentloop"
	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/executor"
	"github.com/hangarbay/levo/internal/core/interruption"
	"github.com/hangarbay/levo/internal/core/orchestrator"
	"github.com/hangarbay/levo/internal/core/policy"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/adapters/local"
	"github.com/hangarbay/levo/internal/model/gateway"
	"github.com/hangarbay/levo/internal/model/registry"
	"github.com/hangarbay/levo/internal/storage/audit"
	"github.com/hangarbay/levo/internal/storage/consent"
	pmem "github.com/hangarbay/levo/internal/storage/memory"
	"github.com/hangarbay/levo/internal/surfaces/cli"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

type modelServer struct {
	mu        sync.Mutex
	responses []string
	requests  int
	srv       *httptest.Server
}

func newModelServer(t *testing.T, responses ...string) *modelServer {
	t.Helper()
	m := &modelServer{responses: responses}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		m.mu.Lock()
		content := ""
		if len(m.responses) > 0 {
			content = m.responses[0]
			m.responses = m.responses[1:]
		}
		m.requests++
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": content}}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
		})
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *modelServer) URL() string { return m.srv.URL }

type agentFixture struct {
	h      *harness
	audit  *audit.Log
	drv    *fakedriver.Driver
	policy *policy.Policy
	runner *agentloop.Runner
	orch   *orchestrator.Orchestrator
}

func newAgentFixture(t *testing.T, responses ...string) *agentFixture {
	t.Helper()
	h := newHarness(t)
	ctx := context.Background()
	alog := audit.New(h.clock.Unix)
	if err := alog.Attach(ctx, h.bus, "audit"); err != nil {
		t.Fatal(err)
	}
	model := newModelServer(t, responses...)
	adapter, err := local.New(local.Config{ProviderID: "ollama", ModelID: "llama3", BaseURL: model.URL(), Now: h.clock.Unix})
	if err != nil {
		t.Fatal(err)
	}
	consents := consent.New(h.bus, h.clock.Unix)
	gw := gateway.New(registry.New(), consents, h.bus, nil, h.clock)
	if err := gw.Register(ctx, adapter); err != nil {
		t.Fatalf("register local adapter: %v", err)
	}
	drv := fakedriver.New()
	pol := policy.New(h.st, h.bus, h.clock)
	ex := executor.New(pol, drv, h.st)
	runner := agentloop.New(agentloop.Deps{
		Driver: drv, Gateway: gw, Policy: pol, Executor: ex, Control: h.ctl, Bus: h.bus, Consents: consents, Clock: h.clock.Unix,
	})
	orch := orchestrator.New(h.st, h.bus, h.ctl, consents, h.clock)
	orch.SetLoop(runner)
	return &agentFixture{h: h, audit: alog, drv: drv, policy: pol, runner: runner, orch: orch}
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

const (
	editPlan  = `{"actions":[{"action_id":"type-c4","kind":"Type","class":"Edit","app":"Numbers","element_id":"cell-C4","arguments":{"text":"4820"},"content":"4820"}]}`
	emptyPlan = `{"actions":[]}`
)

func (p *agentFixture) queueEditFlow() {
	// step 1 observe (proposal), review re-observe (must match), executor
	// postcondition observation, step 2 observe.
	p.drv.PushObservation(drvObs("screen-1", "ax-1", p.h.clock.Unix()))
	p.drv.PushObservation(drvObs("screen-1", "ax-1", p.h.clock.Unix()))
	p.drv.PushObservation(drvObs("screen-2", "ax-1", p.h.clock.Unix()))
	p.drv.PushObservation(drvObs("screen-2", "ax-1", p.h.clock.Unix()))
}

func (p *agentFixture) taskID(id string) *domain.TaskId { t := domain.TaskId(id); return &t }

func eventbusOptions() eventbus.Options { return eventbus.Options{Audit: true} }

// TestCLIInteractiveApproval covers the agent loop with the CLI: CLI drives a
// real run through the agent loop, local adapter, gateway, policy, executor,
// fake OS driver, audit log and orchestrator, with a human approving a review.
func TestCLIInteractiveApproval(t *testing.T) {
	f := newAgentFixture(t, editPlan, emptyPlan)
	f.queueEditFlow()
	var out bytes.Buffer
	app := &cli.App{In: strings.NewReader("approve\n"), Out: &out, Loop: f.runner, Orch: f.orch, Ctl: f.h.ctl, Interactive: true}
	runID, err := app.Run(context.Background(), startCommand("put 4820 into the expense sheet", localZone(), f.taskID("task-q3")))
	if err != nil {
		t.Fatalf("App.Run: %v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"=== review required ===", "arguments:", "text=4820", "content:", "completed"} {
		if !strings.Contains(text, want) {
			t.Fatalf("CLI output missing %q:\n%s", want, text)
		}
	}
	// The action was executed exactly once with the approved content.
	injected := f.drv.Injected()
	if len(injected) != 1 || injected[0].Kind != domain.KindType || injected[0].Arguments["text"] != "4820" {
		t.Fatalf("injected = %+v", injected)
	}
	if st, _ := f.h.ctl.State(runID); st != domain.RunStateEnded {
		t.Fatalf("run state = %s, want Ended", st)
	}
	// Audit log received the safety trail through the bus.
	deadline := time.Now().Add(2 * time.Second)
	for {
		types := map[domain.RunEventType]bool{}
		for _, e := range f.audit.EntriesFor("task-q3") {
			types[e.Event.Type] = true
		}
		if types[domain.EventTaskStarted] && types[domain.EventApprovalRequested] && types[domain.EventTokenConsumed] && types[domain.EventRunEnded] {
			break
		}
		if time.Now().After(deadline) {
			var got []string
			for _, e := range f.audit.Entries() {
				got = append(got, string(e.Event.Type)+"/task="+string(e.TaskID)+"/run="+string(e.RunID))
			}
			t.Fatalf("audit trail incomplete; entries: %v", got)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestCLINonInteractiveFailsClosed(t *testing.T) {
	f := newAgentFixture(t, editPlan)
	f.drv.PushObservation(drvObs("screen-1", "ax-1", f.h.clock.Unix()))
	f.drv.PushObservation(drvObs("screen-1", "ax-1", f.h.clock.Unix()))
	var out bytes.Buffer
	app := &cli.App{In: strings.NewReader("approve\n"), Out: &out, Loop: f.runner, Orch: f.orch, Ctl: f.h.ctl, Interactive: false}
	runID, err := app.Run(context.Background(), startCommand("edit the sheet", localZone(), f.taskID("task-ni")))
	if err != nil {
		t.Fatalf("App.Run: %v", err)
	}
	if !strings.Contains(out.String(), "review required (non-interactive run fails closed)") {
		t.Fatalf("output = %s", out.String())
	}
	if len(f.drv.Injected()) != 0 {
		t.Fatal("non-interactive run executed a sensitive action without approval")
	}
	if st, _ := f.h.ctl.State(runID); st != domain.RunStateAwaitingReview {
		t.Fatalf("state = %s, want AwaitingReview", st)
	}
}

func TestDriftAtReviewFailsClosed(t *testing.T) {
	f := newAgentFixture(t, editPlan)
	ctx := context.Background()
	runID, err := f.orch.Start(ctx, startCommand("edit the sheet", localZone(), f.taskID("task-drift")))
	if err != nil {
		t.Fatal(err)
	}
	// Step 1 proposes the edit and pauses for review: observes screen-1.
	f.drv.PushObservation(drvObs("screen-1", "ax-1", f.h.clock.Unix()))
	res, err := f.runner.RunStep(ctx, runID)
	if err != nil || !res.PausedForReview {
		t.Fatalf("RunStep = %+v, %v; want paused for review", res, err)
	}
	// The user kept working: the fresh observation at approval differs.
	f.drv.PushObservation(drvObs("screen-1", "ax-CHANGED", f.h.clock.Unix()))
	if _, err := f.runner.Review(ctx, runID, domain.ReviewDecision{Kind: domain.ReviewApprove}); !errors.Is(err, policy.ErrTargetDrift) {
		t.Fatalf("Review after drift err = %v, want ErrTargetDrift", err)
	}
	if len(f.drv.Injected()) != 0 {
		t.Fatal("drifted action was executed")
	}
	if st, _ := f.h.ctl.State(runID); st != domain.RunStateNeedsReview {
		t.Fatalf("state = %s, want NeedsReview", st)
	}
}

func TestInterruptionAuditMemoryGate(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	auditCh, _ := h.bus.Subscribe("audit-int", eventbusOptions())
	pol := policy.New(h.st, h.bus, h.clock)
	tok := domain.TokenHandle("pending-token-int")
	if err := h.st.SaveTokenState(ctx, domain.ApprovalToken{
		TokenID: tok, RunID: "run-int", StepID: "s1", ActionDigest: "d", ObservedStateDigest: "o", State: domain.ApprovalPending,
	}); err != nil {
		t.Fatal(err)
	}
	// Seed the policy cache with the pending token via a real Issue so the
	// in-memory and store views agree.
	issueHandle, err := pol.Issue(ctx, "run-int", domain.Action{ActionID: "s1", Kind: domain.KindClick, Class: domain.ClassRead, Target: domain.ActionTarget{App: "Finder"}}, domain.Observation{CapturedAt: h.clock.Unix(), ScreenDigest: "s", AXDigest: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ctl.Start("run-int", domain.RunBudget{MaxSteps: 5, WallClockSeconds: 60, CostMilli: 100}); err != nil {
		t.Fatal(err)
	}
	svc := interruption.New(h.ctl, pol, h.bus, h.clock.Unix)

	// Held input pauses with NeedsReview, invalidates pending tokens, and
	// suppresses injection; release stays paused by default.
	if st, err := svc.Interrupt(ctx, "run-int", domain.InterruptInputHeld); err != nil || st != domain.RunStateNeedsReview {
		t.Fatalf("InputHeld -> %s, %v; want NeedsReview", st, err)
	}
	if state, _ := pol.TokenState(ctx, issueHandle); state != domain.ApprovalInvalidated {
		t.Fatalf("token state after hold = %s, want Invalidated", state)
	}
	if svc.InjectionAllowed("run-int") {
		t.Fatal("injection must be suppressed while input is held")
	}
	if st, _ := svc.Interrupt(ctx, "run-int", domain.InterruptInputRelease); st != domain.RunStateNeedsReview {
		t.Fatalf("release default -> %s, want still NeedsReview", st)
	}
	if _, err := h.ctl.Resume("run-int", nil); err != nil {
		t.Fatal(err)
	}
	svc.SetResumeOnRelease("run-int", true)
	if _, err := svc.Interrupt(ctx, "run-int", domain.InterruptInputHeld); err != nil {
		t.Fatal(err)
	}
	if st, err := svc.Interrupt(ctx, "run-int", domain.InterruptInputRelease); err != nil || st != domain.RunStateRunning {
		t.Fatalf("opt-in release -> %s, %v; want Running", st, err)
	}
	_ = auditCh

	// Audit log: text always on, screenshot optional, delete-at-task-end wins.
	alog := audit.New(h.clock.Unix)
	alog.Record(domain.RunEvent{Type: domain.EventTaskStarted, At: h.clock.Unix(), Payload: map[string]string{"run_id": "run-int", "task_id": "task-int"}})
	alog.Record(domain.RunEvent{Type: domain.EventTokenConsumed, At: h.clock.Unix(), Payload: map[string]string{"run_id": "run-int", "task_id": "task-int"}})
	keep := domain.RetentionPolicy{StoreScreenshots: true, TTLSeconds: 3600}
	alog.RecordScreenshot("task-int", "run-int", []byte("redacted-png"), keep)
	if len(alog.EntriesFor("task-int")) != 2 || alog.ScreenshotCountFor("task-int") != 1 {
		t.Fatalf("audit records missing: entries=%d shots=%d", len(alog.EntriesFor("task-int")), alog.ScreenshotCountFor("task-int"))
	}
	del := domain.RetentionPolicy{StoreScreenshots: true, TTLSeconds: 3600, DeleteAtTaskEnd: true}
	if removed := alog.ApplyRetention("task-int", del, true); removed != 3 {
		t.Fatalf("delete-at-task-end removed %d, want 3 (2 text + 1 screenshot)", removed)
	}
	if len(alog.EntriesFor("task-int")) != 0 || alog.ScreenshotCountFor("task-int") != 0 {
		t.Fatal("audit records survived delete-at-task-end")
	}

	// Persistent memory: Task scope is isolated per task, User scope requires
	// approval, crosses tasks, and survives task end.
	pm := pmem.New(h.clock.Unix)
	taskQ3 := domain.TaskId("task-q3")
	taskOther := domain.TaskId("task-other")
	if err := pm.Write(taskQ3, domain.MemoryEntry{Key: "invoice_total", Scope: domain.MemoryTask, TaskID: &taskQ3, Value: "4820"}, false); err != nil {
		t.Fatalf("task write: %v", err)
	}
	if v, ok := pm.Read(taskQ3, domain.MemoryTask, "invoice_total"); !ok || v != "4820" {
		t.Fatalf("continuity read = %q, %v", v, ok)
	}
	if _, ok := pm.Read(taskOther, domain.MemoryTask, "invoice_total"); ok {
		t.Fatal("Task-scope note leaked to another task")
	}
	userPref := domain.MemoryEntry{Key: "spreadsheet_style", Scope: domain.MemoryUser, Value: "EUR"}
	if err := pm.Write(taskQ3, userPref, false); !errors.Is(err, pmem.ErrWriteApprovalRequired) {
		t.Fatalf("user write without approval err = %v, want ErrWriteApprovalRequired", err)
	}
	if err := pm.Write(taskQ3, userPref, true); err != nil {
		t.Fatalf("user write with approval: %v", err)
	}
	if v, ok := pm.Read(taskOther, domain.MemoryUser, "spreadsheet_style"); !ok || v != "EUR" {
		t.Fatalf("user preference continuity = %q, %v", v, ok)
	}
	if n := pm.ExpireTask(taskQ3); n != 1 {
		t.Fatalf("ExpireTask removed %d, want 1 task-scope entry", n)
	}
	if _, ok := pm.Read(taskOther, domain.MemoryUser, "spreadsheet_style"); !ok {
		t.Fatal("user preference must persist after the origin task ends")
	}
}
