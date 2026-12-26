package executor_test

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
	"github.com/hangarbay/levo/internal/storage/store"
	"github.com/hangarbay/levo/internal/testkit"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

type fx struct {
	p     *policy.Policy
	st    *store.Store
	drv   *fakedriver.Driver
	ex    *executor.Executor
	clock *testkit.FakeClock
	bus   *eventbus.Bus
}

func newFx(t *testing.T) *fx {
	t.Helper()
	clock := testkit.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	st, err := store.OpenWithClock(testkit.TempSQLitePath(t), clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	bus := eventbus.New()
	p := policy.New(st, bus, clock)
	drv := fakedriver.New()
	return &fx{p: p, st: st, drv: drv, ex: executor.New(p, drv, st), clock: clock, bus: bus}
}

func dObs(screen, ax string, at int64) driver.Observation {
	return driver.Observation{Digest: domain.Observation{CapturedAt: at, ScreenDigest: screen, AXDigest: ax}}
}

func typeAction(content string) domain.Action {
	el := "cell-C4"
	return domain.Action{
		ActionID: "s-type", Kind: domain.KindType, Class: domain.ClassEdit,
		Target: domain.ActionTarget{App: "Numbers", ElementID: &el}, Arguments: map[string]string{"text": content},
		ProposedContent: &content,
	}
}

func (f *fx) issue(t *testing.T, action domain.Action, o driver.Observation) domain.TokenHandle {
	t.Helper()
	h, err := f.p.Issue(context.Background(), "run-1", action, o.Digest)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	return h
}

func TestExecutor_ExecutesOnceAndVerifiesPostcondition(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	action := typeAction("4820")
	before := dObs("screen-1", "ax-1", 100)
	h := f.issue(t, action, before)
	f.drv.PushObservation(dObs("screen-2", "ax-1", 101)) // postcondition observation

	outcome, err := f.ex.Execute(ctx, executor.Request{RunID: "run-1", Action: action, Handle: h, Fresh: before.Digest})
	if err != nil || outcome != domain.OutcomeExecuted {
		t.Fatalf("Execute = %s, %v; want Executed", outcome, err)
	}
	if got := f.drv.Injected(); len(got) != 1 || got[0].ActionID != action.ActionID || got[0].Arguments["text"] != "4820" {
		t.Fatalf("injected = %+v", got)
	}
	if st, _ := f.p.TokenState(ctx, h); st != domain.ApprovalConsumed {
		t.Fatalf("token state = %s, want Consumed", st)
	}
	cp, err := f.st.LoadLastCheckpoint(ctx, "run-1")
	if err != nil || cp == nil || cp.Outcome == nil || *cp.Outcome != domain.OutcomeExecuted {
		t.Fatalf("outcome checkpoint = %+v, %v", cp, err)
	}
	if cp.Observation == nil || cp.Observation.ScreenDigest != "screen-2" {
		t.Fatalf("checkpoint should hold the postcondition observation: %+v", cp.Observation)
	}
	if executor.Ambiguous(cp) {
		t.Fatal("a checkpoint with an outcome is not ambiguous")
	}
	// Same handle cannot execute twice.
	outcome, err = f.ex.Execute(ctx, executor.Request{RunID: "run-1", Action: action, Handle: h, Fresh: before.Digest})
	if err == nil {
		t.Fatal("second Execute must fail")
	}
	if !errors.Is(err, policy.ErrTokenUnusable) && !errors.Is(err, policy.ErrTokenAlreadyConsumed) {
		t.Fatalf("second Execute err = %v", err)
	}
	if outcome == domain.OutcomeExecuted || f.drv.InjectCalls() != 1 {
		t.Fatalf("second Execute dispatched again: outcome=%s calls=%d", outcome, f.drv.InjectCalls())
	}
}

func TestExecutor_UnsupportedKindRefusedBeforeConsuming(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	action := typeAction("x")
	before := dObs("s", "a", 1)
	h := f.issue(t, action, before)
	f.drv.SetSupported(domain.KindClick) // Type no longer supported

	outcome, err := f.ex.Execute(ctx, executor.Request{RunID: "run-1", Action: action, Handle: h, Fresh: before.Digest})
	if !errors.Is(err, executor.ErrUnsupportedAction) || outcome != domain.OutcomeSkipped {
		t.Fatalf("Execute = %s, %v; want Skipped/ErrUnsupportedAction", outcome, err)
	}
	if f.drv.InjectCalls() != 0 {
		t.Fatal("unsupported action reached the driver")
	}
	// The token was not consumed and can still be used once support exists.
	if st, _ := f.p.TokenState(ctx, h); st != domain.ApprovalPending {
		t.Fatalf("token state = %s, want Pending", st)
	}
}

func TestExecutor_DriftFailsClosedBeforeDispatch(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	action := typeAction("x")
	before := dObs("screen-1", "ax-1", 100)
	h := f.issue(t, action, before)
	drifted := dObs("screen-1", "ax-2", 101)

	outcome, err := f.ex.Execute(ctx, executor.Request{RunID: "run-1", Action: action, Handle: h, Fresh: drifted.Digest})
	if !errors.Is(err, policy.ErrTargetDrift) || outcome == domain.OutcomeExecuted {
		t.Fatalf("Execute = %s, %v; want TargetDrift and no execution", outcome, err)
	}
	if f.drv.InjectCalls() != 0 {
		t.Fatal("drifted action was dispatched")
	}
	if st, _ := f.p.TokenState(ctx, h); st != domain.ApprovalInvalidated {
		t.Fatalf("token state = %s, want Invalidated", st)
	}
	if cp, _ := f.st.LoadLastCheckpoint(ctx, "run-1"); cp != nil {
		t.Fatalf("no checkpoint expected for a refused action, got %+v", cp)
	}
}

func TestExecutor_ExpiredTokenNotDispatched(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	action := typeAction("x")
	before := dObs("s", "a", 1)
	h := f.issue(t, action, before)
	f.clock.Advance(time.Duration(policy.TokenValiditySeconds+1) * time.Second)

	outcome, err := f.ex.Execute(ctx, executor.Request{RunID: "run-1", Action: action, Handle: h, Fresh: before.Digest})
	if !errors.Is(err, policy.ErrTokenExpired) || outcome == domain.OutcomeExecuted {
		t.Fatalf("Execute = %s, %v; want TokenExpired", outcome, err)
	}
	if f.drv.InjectCalls() != 0 {
		t.Fatal("expired token dispatched an action")
	}
}

func TestExecutor_TargetGoneIsFailureAndNeverRetried(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	action := typeAction("x")
	before := dObs("s", "a", 1)
	h := f.issue(t, action, before)
	f.drv.SetInjectError(domain.KindType, driver.ErrTargetGone)

	outcome, err := f.ex.Execute(ctx, executor.Request{RunID: "run-1", Action: action, Handle: h, Fresh: before.Digest})
	if !errors.Is(err, driver.ErrTargetGone) || outcome != domain.OutcomeFailed {
		t.Fatalf("Execute = %s, %v; want Failed/TargetGone", outcome, err)
	}
	if f.drv.InjectCalls() != 1 {
		t.Fatalf("Inject calls = %d, want exactly 1 (no retry)", f.drv.InjectCalls())
	}
	cp, _ := f.st.LoadLastCheckpoint(ctx, "run-1")
	if cp == nil || cp.Outcome == nil || *cp.Outcome != domain.OutcomeFailed {
		t.Fatalf("checkpoint = %+v, want Failed outcome", cp)
	}
	if executor.Ambiguous(cp) {
		t.Fatal("failed outcome must not be ambiguous")
	}
}

func TestExecutor_PostconditionFailurePauses(t *testing.T) {
	t.Run("postcondition returns false", func(t *testing.T) {
		f := newFx(t)
		ctx := context.Background()
		action := typeAction("x")
		before := dObs("screen-1", "ax-1", 100)
		h := f.issue(t, action, before)
		f.drv.PushObservation(dObs("screen-1", "ax-1", 101)) // screen never changed

		outcome, err := f.ex.Execute(ctx, executor.Request{
			RunID: "run-1", Action: action, Handle: h, Fresh: before.Digest,
			Postcondition: func(before, after domain.Observation) bool { return before.ScreenDigest != after.ScreenDigest },
		})
		if !errors.Is(err, executor.ErrPostconditionUnverified) || outcome != domain.OutcomePausedForReview {
			t.Fatalf("Execute = %s, %v; want PausedForReview/ErrPostconditionUnverified", outcome, err)
		}
		if f.drv.InjectCalls() != 1 {
			t.Fatal("action must have been dispatched once")
		}
		cp, _ := f.st.LoadLastCheckpoint(ctx, "run-1")
		if cp == nil || cp.Outcome == nil || *cp.Outcome != domain.OutcomePausedForReview {
			t.Fatalf("checkpoint = %+v, want PausedForReview", cp)
		}
	})
	t.Run("observation unavailable", func(t *testing.T) {
		f := newFx(t)
		ctx := context.Background()
		action := typeAction("x")
		before := dObs("s", "a", 1)
		h := f.issue(t, action, before)
		f.drv.PushObservationError(driver.ErrCaptureUnavailable)

		outcome, err := f.ex.Execute(ctx, executor.Request{RunID: "run-1", Action: action, Handle: h, Fresh: before.Digest})
		if !errors.Is(err, executor.ErrPostconditionUnverified) || outcome != domain.OutcomePausedForReview {
			t.Fatalf("Execute = %s, %v; want PausedForReview/ErrPostconditionUnverified", outcome, err)
		}
	})
}

func TestExecutor_CrashBetweenConsumeAndDispatchIsNotReplayed(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	action := typeAction("x")
	before := dObs("s", "a", 1)
	h := f.issue(t, action, before)
	// Simulate a process that consumed the token durably, then crashed before
	// dispatch: the token is already Consumed in the store.
	if _, err := f.p.Consume(ctx, h, before.Digest); err != nil {
		t.Fatalf("simulated consume: %v", err)
	}
	// A fresh executor on a fresh policy instance (empty cache) must not
	// dispatch: the token gate refuses.
	ctx2 := context.Background()
	p2 := policy.New(f.st, nil, f.clock)
	ex2 := executor.New(p2, f.drv, f.st)
	outcome, err := ex2.Execute(ctx2, executor.Request{RunID: "run-1", Action: action, Handle: h, Fresh: before.Digest})
	if err == nil || outcome == domain.OutcomeExecuted {
		t.Fatalf("Execute after crash = %s, %v; must not execute", outcome, err)
	}
	if f.drv.InjectCalls() != 0 {
		t.Fatal("action was replayed after an ambiguous crash")
	}
}

func TestExecutor_AmbiguousCheckpoint(t *testing.T) {
	action := typeAction("x")
	if !executor.Ambiguous(&domain.Checkpoint{StepID: "s", Action: &action}) {
		t.Fatal("intent checkpoint without outcome must be ambiguous")
	}
	out := domain.OutcomeExecuted
	if executor.Ambiguous(&domain.Checkpoint{StepID: "s", Action: &action, Outcome: &out}) {
		t.Fatal("checkpoint with outcome is not ambiguous")
	}
	if executor.Ambiguous(nil) || executor.Ambiguous(&domain.Checkpoint{StepID: "initial"}) {
		t.Fatal("nil or initial checkpoint is not ambiguous")
	}
}
