//go:build integration

package integration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/executor"
	"github.com/hangarbay/levo/internal/core/policy"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/platform/overlay"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

func drvObs(screen, ax string, at int64) driver.Observation {
	return driver.Observation{Digest: domain.Observation{CapturedAt: at, ScreenDigest: screen, AXDigest: ax}}
}

func typeAction(content string) domain.Action {
	el := "cell-C4"
	return domain.Action{
		ActionID: "s-type", Kind: domain.KindType, Class: domain.ClassEdit,
		Target:    domain.ActionTarget{App: "Numbers", ElementID: &el},
		Arguments: map[string]string{"text": content}, ProposedContent: &content,
	}
}

func sendAction(body string) domain.Action {
	return domain.Action{
		ActionID: "s-send", Kind: domain.KindClick, Class: domain.ClassSend,
		Target:          domain.ActionTarget{App: "Mail"},
		Arguments:       map[string]string{"recipients": "finance@company.com", "subject": "Q3 reconciled", "attachments": "expenses_q3.numbers"},
		ProposedContent: &body,
	}
}

// TestPhase3_PolicyExecutorGate is the Phase 3 integration gate: intent-aware
// decisions, approval token lifecycle races, executor dispatch + postcondition
// + checkpoints, renewal, handoff, and crash ambiguity.
func TestPhase3_PolicyExecutorGate(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	audit, err := h.bus.Subscribe("audit", eventbus.Options{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	drv := fakedriver.New()
	p := policy.New(h.st, h.bus, h.clock)
	ex := executor.New(p, drv, h.st)

	runID := domain.RunId("run-q3")
	taskID := domain.TaskId("task-q3")

	// 1. Intent-aware decisions: preauthorized edit, exact send, unrequested send,
	// security-sensitive block.
	body := "Hi Finance, Q3 is reconciled."
	intent := domain.TaskIntent{
		Goal: "reconcile Q3 and email finance",
		Sends: []domain.SendRequest{{
			Recipients: []string{"finance@company.com"}, Subject: ptr("Q3 reconciled"),
			ContentDigest: policy.DigestText(body), Attachments: []string{"expenses_q3.numbers"},
		}},
	}
	if _, err := p.GrantPreauthorization(taskID, []domain.ActionKind{domain.KindType}, []string{"Numbers"}); err != nil {
		t.Fatal(err)
	}
	expectEvent(t, audit, domain.EventPreauthorizationGranted)
	edit := typeAction("4820")
	if d := p.Decide(taskID, edit, intent); d.Verdict != domain.VerdictApprove || d.Basis != domain.BasisPreauthorized {
		t.Fatalf("preauthorized edit decision = %+v", d)
	}
	if d := p.Decide(taskID, sendAction(body), intent); d.Verdict != domain.VerdictApprove || d.Basis != domain.BasisExactRequested {
		t.Fatalf("exact send decision = %+v", d)
	}
	other := sendAction(body)
	other.Arguments["recipients"] = "finance@company.com, ap@company.com"
	if d := p.Decide(taskID, other, intent); d.Verdict != domain.VerdictAskUser || d.Basis != domain.BasisActionTimeReview {
		t.Fatalf("unrequested-recipient send decision = %+v", d)
	}
	firewall := domain.Action{ActionID: "s-sys", Kind: domain.KindClick, Class: domain.ClassSystemChange,
		Target: domain.ActionTarget{App: "System Settings"}, ProposedContent: ptr("Disable firewall")}
	if d := p.Decide(taskID, firewall, domain.TaskIntent{RequestedChanges: []string{"disable firewall"}}); d.Verdict != domain.VerdictDeny || d.Basis != domain.BasisBlocked {
		t.Fatalf("security-sensitive decision = %+v", d)
	}

	// 2. Happy path: issue bound token, re-observe, execute once, postcondition
	// observed, checkpoint written, handle consumed.
	before := drvObs("screen-1", "ax-1", 100)
	hA, err := p.Issue(ctx, runID, edit, before.Digest)
	if err != nil {
		t.Fatal(err)
	}
	expectEvent(t, audit, domain.EventApprovalGranted)
	drv.PushObservation(drvObs("screen-2", "ax-1", 101))
	outcome, err := ex.Execute(ctx, executor.Request{RunID: runID, Action: edit, Handle: hA, Fresh: before.Digest})
	if err != nil || outcome != domain.OutcomeExecuted {
		t.Fatalf("Execute = %s, %v; want Executed", outcome, err)
	}
	expectEvent(t, audit, domain.EventTokenConsumed)
	if got := drv.Injected(); len(got) != 1 || got[0].ActionID != edit.ActionID {
		t.Fatalf("injected = %+v", got)
	}
	if st, _ := p.TokenState(ctx, hA); st != domain.ApprovalConsumed {
		t.Fatalf("token state = %s, want Consumed", st)
	}
	cp, _ := h.st.LoadLastCheckpoint(ctx, runID)
	if cp == nil || cp.Outcome == nil || *cp.Outcome != domain.OutcomeExecuted || executor.Ambiguous(cp) {
		t.Fatalf("outcome checkpoint = %+v", cp)
	}
	// Replaying the same handle is refused and injects nothing.
	if _, err := ex.Execute(ctx, executor.Request{RunID: runID, Action: edit, Handle: hA, Fresh: before.Digest}); err == nil {
		t.Fatal("second Execute with same handle must fail")
	}
	if drv.InjectCalls() != 1 {
		t.Fatalf("Inject calls = %d, want 1", drv.InjectCalls())
	}

	// 3. Drift between approval and execution fails closed.
	hB, _ := p.Issue(ctx, runID, edit, before.Digest)
	expectEvent(t, audit, domain.EventApprovalGranted)
	outcome, err = ex.Execute(ctx, executor.Request{RunID: runID, Action: edit, Handle: hB, Fresh: drvObs("screen-1", "ax-2", 102).Digest})
	if !errors.Is(err, policy.ErrTargetDrift) {
		t.Fatalf("Execute(drift) err = %v, want ErrTargetDrift", err)
	}
	if outcome == domain.OutcomeExecuted || drv.InjectCalls() != 1 {
		t.Fatalf("drifted action was dispatched: outcome=%s calls=%d", outcome, drv.InjectCalls())
	}
	if st, _ := p.TokenState(ctx, hB); st != domain.ApprovalInvalidated {
		t.Fatalf("drifted token state = %s, want Invalidated", st)
	}
	expectEvent(t, audit, domain.EventApprovalDenied)

	// 4. Renewal: expiry stays paused, stale observation refused, renew
	// re-presents, fresh approval issues a NEW handle bound to current state.
	send := sendAction(body)
	o1 := drvObs("screen-3", "ax-3", h.clock.Unix())
	hC, _ := p.Issue(ctx, runID, send, o1.Digest)
	expectEvent(t, audit, domain.EventApprovalGranted)
	h.clock.Advance(time.Duration(policy.TokenValiditySeconds+5) * time.Second)
	if _, err := p.Consume(ctx, hC, o1.Digest); !errors.Is(err, policy.ErrTokenExpired) {
		t.Fatalf("Consume(expired) err = %v, want ErrTokenExpired", err)
	}
	expectEvent(t, audit, domain.EventApprovalExpired)
	pauseAt := h.clock.Unix()
	p.NotePause(runID, pauseAt)
	// Observation captured before the pause: refused, no new token.
	if _, err := p.Renew(ctx, hC, send, drvObs("screen-3", "ax-3", pauseAt-1).Digest, domain.ReviewDecision{Kind: domain.ReviewApprove}); !errors.Is(err, policy.ErrStaleObservation) {
		t.Fatalf("Renew(stale) err = %v, want ErrStaleObservation", err)
	}
	// First step: Renew re-presents and issues nothing.
	fresh := drvObs("screen-4", "ax-4", pauseAt+1)
	newTok, err := p.Renew(ctx, hC, send, fresh.Digest, domain.ReviewDecision{Kind: domain.ReviewRenew})
	if err != nil || newTok != nil {
		t.Fatalf("Renew(Renew) = %+v, %v; want nil, nil", newTok, err)
	}
	// The old handle is invalidated (ApprovalDenied reason renewed), then the
	// current content is re-presented (ApprovalRequested).
	expectEvent(t, audit, domain.EventApprovalDenied)
	expectEvent(t, audit, domain.EventApprovalRequested)
	// Second step: fresh Approve issues a new handle.
	hD, err := p.Renew(ctx, hC, send, fresh.Digest, domain.ReviewDecision{Kind: domain.ReviewApprove})
	if err != nil || hD == nil || hD.TokenID == hC {
		t.Fatalf("Renew(Approve) = %+v, %v; want a new handle", hD, err)
	}
	expectEvent(t, audit, domain.EventApprovalGranted)
	if _, err := ex.Execute(ctx, executor.Request{RunID: runID, Action: send, Handle: hC, Fresh: fresh.Digest}); err == nil {
		t.Fatal("old handle must be unusable after renewal")
	}
	drv.PushObservation(drvObs("screen-5", "ax-4", pauseAt+2))
	outcome, err = ex.Execute(ctx, executor.Request{RunID: runID, Action: send, Handle: hD.TokenID, Fresh: fresh.Digest})
	if err != nil || outcome != domain.OutcomeExecuted {
		t.Fatalf("Execute(renewed) = %s, %v; want Executed", outcome, err)
	}
	expectEvent(t, audit, domain.EventTokenConsumed)

	// 5. Handoff: token invalidated, agent yields, nothing injected.
	hE, _ := p.Issue(ctx, runID, edit, fresh.Digest)
	expectEvent(t, audit, domain.EventApprovalGranted)
	calls := drv.InjectCalls()
	if err := p.Handoff(ctx, hE, "user took over"); err != nil {
		t.Fatalf("Handoff: %v", err)
	}
	expectEvent(t, audit, domain.EventHandoffStarted)
	if _, err := ex.Execute(ctx, executor.Request{RunID: runID, Action: edit, Handle: hE, Fresh: fresh.Digest}); err == nil {
		t.Fatal("handed-off token must not execute")
	}
	if drv.InjectCalls() != calls {
		t.Fatal("handoff dispatched an action")
	}

	// 6. Crash between consume and dispatch: a fresh policy/executor on the
	// same store refuses to replay and the intent checkpoint stays ambiguous.
	hF, _ := p.Issue(ctx, runID, edit, fresh.Digest)
	expectEvent(t, audit, domain.EventApprovalGranted)
	if _, err := p.Consume(ctx, hF, fresh.Digest); err != nil {
		t.Fatalf("simulated consume: %v", err)
	}
	expectEvent(t, audit, domain.EventTokenConsumed)
	// Intent checkpoint with no outcome (crash before dispatch finished).
	cpIntent := domain.Checkpoint{RunID: runID, StepID: edit.ActionID, Action: &edit, TokenID: &hF}
	if err := h.st.SaveCheckpoint(ctx, cpIntent); err != nil {
		t.Fatal(err)
	}
	p2 := policy.New(h.st, nil, h.clock)
	ex2 := executor.New(p2, drv, h.st)
	if _, err := ex2.Execute(ctx, executor.Request{RunID: runID, Action: edit, Handle: hF, Fresh: fresh.Digest}); err == nil {
		t.Fatal("executor replayed an action after a crash")
	}
	last, _ := h.st.LoadLastCheckpoint(ctx, runID)
	if !executor.Ambiguous(last) {
		t.Fatalf("last checkpoint after crash = %+v, want ambiguous intent checkpoint", last)
	}
	if drv.InjectCalls() != calls {
		t.Fatal("crash recovery dispatched an action")
	}

	// 7. Unsupported action kinds are refused before consuming the token.
	drv.SetSupported(domain.KindClick)
	hG, _ := p.Issue(ctx, runID, edit, fresh.Digest)
	expectEvent(t, audit, domain.EventApprovalGranted)
	if _, err := ex.Execute(ctx, executor.Request{RunID: runID, Action: edit, Handle: hG, Fresh: fresh.Digest}); !errors.Is(err, executor.ErrUnsupportedAction) {
		t.Fatalf("unsupported action err = %v, want ErrUnsupportedAction", err)
	}
	if st, _ := p.TokenState(ctx, hG); st != domain.ApprovalPending {
		t.Fatalf("token state after unsupported action = %s, want Pending (not consumed)", st)
	}
}

type overlayRecorder struct {
	rendered int
	cleared  int
}

func (o *overlayRecorder) Render(context.Context, domain.TaskId, domain.Annotation) error {
	o.rendered++
	return nil
}

func (o *overlayRecorder) Clear(context.Context, domain.TaskId) error {
	o.cleared++
	return nil
}

// TestPhase3_OverlayGate covers the overlay + ink part of Phase 3: ephemeral
// annotations, user ink as a pending steer note, and no execution from ink.
func TestPhase3_OverlayGate(t *testing.T) {
	ctx := context.Background()
	rec := &overlayRecorder{}
	svc := overlay.New(rec)
	el := "cell-C4"
	if err := svc.Annotate(ctx, "task-q3", domain.Annotation{AnnotationID: "ann-1", Kind: domain.AnnotationHighlight, Target: &domain.ActionTarget{App: "Numbers", ElementID: &el}}); err != nil {
		t.Fatalf("Annotate: %v", err)
	}
	if rec.rendered != 1 || len(svc.Active("task-q3")) != 1 {
		t.Fatalf("annotation not active: rendered=%d active=%d", rec.rendered, len(svc.Active("task-q3")))
	}
	if err := svc.Clear(ctx, "task-q3"); err != nil || rec.cleared != 1 || len(svc.Active("task-q3")) != 0 {
		t.Fatalf("Clear: %v cleared=%d active=%d", err, rec.cleared, len(svc.Active("task-q3")))
	}
	// User ink waits for confirmation and never becomes a command by itself.
	ink := domain.Annotation{AnnotationID: "ink-1", Kind: domain.AnnotationInk, CreatedBy: domain.AuthorUser}
	p, err := svc.IngestInk(ctx, "task-q3", ink)
	if err != nil || p.NoteID != "ink-1" {
		t.Fatalf("IngestInk = %+v, %v", p, err)
	}
	if len(svc.Pending("task-q3")) != 1 {
		t.Fatal("ink note must be pending, not executed")
	}
	cmd, err := svc.ConfirmInk("task-q3", "ink-1")
	if err != nil || cmd.Kind != domain.CommandSteer {
		t.Fatalf("ConfirmInk = %+v, %v; want a Steer command", cmd, err)
	}
}
