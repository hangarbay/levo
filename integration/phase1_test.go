//go:build integration

package integration_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/orchestrator"
	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
)

// TestPhase1_RunLifecycleGate is the Phase 1 integration gate: task-style run
// lifecycle over the real store, event bus, run control and orchestrator.
func TestPhase1_RunLifecycleGate(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	audit, err := h.bus.Subscribe("audit", eventbus.Options{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	loop := &recordingLoop{}
	orch := orchestrator.New(h.st, h.bus, h.ctl, nil, h.clock)
	orch.SetLoop(loop)

	// 1. Start a local run.
	runID, err := orch.Start(ctx, startCommand("reconcile Q3 expenses", localZone(), nil))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if st, _ := orch.State(runID); st != domain.RunStateRunning {
		t.Fatalf("state = %s, want Running", st)
	}
	if cp, _ := h.st.LoadLastCheckpoint(ctx, runID); cp == nil || cp.StepID != "initial" {
		t.Fatalf("initial checkpoint = %+v", cp)
	}
	expectEvent(t, audit, domain.EventTaskStarted)
	expectLoop(t, loop, []domain.RunCommandKind{domain.CommandStart})

	// 2. Seed approval tokens, then steer: every pending token is invalidated,
	// consumed tokens stay consumed (steer counts as new user input).
	seedToken(t, h, runID, "pending-1", domain.ApprovalPending)
	seedToken(t, h, runID, "pending-2", domain.ApprovalPending)
	seedToken(t, h, runID, "consumed-1", domain.ApprovalConsumed)
	if err := orch.Steer(ctx, domain.RunCommand{Kind: domain.CommandSteer, RunID: &runID, Note: ptr("use the other folder")}); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if n, _ := h.st.CountTokens(ctx, runID, domain.ApprovalInvalidated); n != 2 {
		t.Fatalf("invalidated tokens = %d, want 2", n)
	}
	if n, _ := h.st.CountTokens(ctx, runID, domain.ApprovalConsumed); n != 1 {
		t.Fatalf("consumed tokens = %d, want 1 (untouched)", n)
	}
	expectLoop(t, loop, []domain.RunCommandKind{domain.CommandStart, domain.CommandSteer})

	// 3. Pause and resume explicitly.
	if err := orch.Pause(ctx, domain.RunCommand{Kind: domain.CommandPause, RunID: &runID}); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	expectEvent(t, audit, domain.EventPaused)
	if err := orch.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: &runID}); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	expectEvent(t, audit, domain.EventResumed)

	// 4. Budget: steps 1..3 are fine, step 4 pauses with max_steps. Resuming
	// needs the specific-limit adjustment; without it the run stays paused.
	for i := 0; i < 3; i++ {
		if st, err := h.ctl.OnStep(runID, domain.Usage{}); err != nil || st != domain.RunStateRunning {
			t.Fatalf("step %d: %s, %v", i+1, st, err)
		}
	}
	if st, _ := h.ctl.OnStep(runID, domain.Usage{}); st != domain.RunStateBudgetPaused {
		t.Fatalf("state after exceeding budget = %s, want BudgetPaused", st)
	}
	if limit, _ := h.ctl.ExceededLimit(runID); limit != runcontrol.LimitMaxSteps {
		t.Fatalf("exceeded = %q, want max_steps", limit)
	}
	if err := orch.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: &runID}); !errors.Is(err, runcontrol.ErrAdjustmentRequired) {
		t.Fatalf("Resume without adjustment err = %v, want ErrAdjustmentRequired", err)
	}
	if st, _ := orch.State(runID); st != domain.RunStateBudgetPaused {
		t.Fatalf("state after refused resume = %s, want BudgetPaused", st)
	}
	if err := orch.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: &runID, Adjustment: &domain.BudgetAdjustment{Steps: ptr(6)}}); err != nil {
		t.Fatalf("Resume with adjustment: %v", err)
	}
	expectEvent(t, audit, domain.EventResumed)
	if b, _ := h.ctl.Budget(runID); b.MaxSteps != 6 {
		t.Fatalf("MaxSteps = %d, want 6", b.MaxSteps)
	}

	// 5. No automatic resume: time passing and provider-style inactivity change
	// nothing.
	h.clock.Advance(30 * time.Minute)
	if st, _ := orch.State(runID); st != domain.RunStateRunning {
		t.Fatalf("state after idle time = %s, want Running", st)
	}

	// 6. Cancel ends the run, emits RunEnded, increments nothing further, and
	// releases the audit subscriber protection.
	if err := orch.Cancel(ctx, domain.RunCommand{Kind: domain.CommandCancel, RunID: &runID}); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	expectEvent(t, audit, domain.EventRunEnded)
	if st, _ := orch.State(runID); st != domain.RunStateCancelled {
		t.Fatalf("state = %s, want Cancelled", st)
	}
	expectLoop(t, loop, []domain.RunCommandKind{
		domain.CommandStart, domain.CommandSteer, domain.CommandResume, domain.CommandResume, domain.CommandCancel,
	})
	if err := h.bus.Detach("audit", "test finished"); err != nil {
		t.Fatalf("audit subscription must be detachable after RunEnded: %v", err)
	}
	// Closed run rejects further lifecycle commands.
	if err := orch.Steer(ctx, domain.RunCommand{Kind: domain.CommandSteer, RunID: &runID, Note: ptr("x")}); !errors.Is(err, orchestrator.ErrInvalidState) {
		t.Fatalf("Steer on cancelled run err = %v, want ErrInvalidState", err)
	}
}

func seedToken(t *testing.T, h *harness, runID domain.RunId, handle string, state domain.ApprovalState) {
	t.Helper()
	err := h.st.SaveTokenState(context.Background(), domain.ApprovalToken{
		TokenID: domain.TokenHandle(handle), RunID: runID, StepID: "s1",
		ActionDigest: "d", ObservedStateDigest: "o", State: state,
	})
	if err != nil {
		t.Fatalf("seed token: %v", err)
	}
}

func expectEvent(t *testing.T, ch <-chan domain.RunEvent, want domain.RunEventType) {
	t.Helper()
	select {
	case e := <-ch:
		if e.Type != want {
			t.Fatalf("event = %s, want %s", e.Type, want)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for %s", want)
	}
}

func expectLoop(t *testing.T, loop *recordingLoop, want []domain.RunCommandKind) {
	t.Helper()
	if got := loop.kinds(); !reflect.DeepEqual(got, want) {
		t.Fatalf("loop commands = %v, want %v", got, want)
	}
}
