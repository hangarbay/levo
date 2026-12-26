package interruption_test

import (
	"context"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/interruption"
	"github.com/hangarbay/levo/internal/core/policy"
	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/testkit"
)

func setup(t *testing.T) (*interruption.Service, *runcontrol.Controller, *policy.Policy, *testkit.FakeClock, <-chan domain.RunEvent) {
	t.Helper()
	clock := testkit.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	bus := eventbus.New()
	p := policy.New(nil, bus, clock)
	ctl := runcontrol.New(clock)
	if _, err := ctl.Start("run-1", domain.RunBudget{MaxSteps: 5, WallClockSeconds: 60, CostMilli: 100}); err != nil {
		t.Fatal(err)
	}
	ev, _ := bus.Subscribe("audit", eventbus.Options{Audit: true})
	svc := interruption.New(ctl, p, bus, clock.Unix)
	return svc, ctl, p, clock, ev
}

func issue(t *testing.T, p *policy.Policy, clock *testkit.FakeClock) domain.TokenHandle {
	t.Helper()
	o := domain.Observation{CapturedAt: clock.Unix(), ScreenDigest: "s", AXDigest: "a"}
	h, err := p.Issue(context.Background(), "run-1", domain.Action{ActionID: "s1", Kind: domain.KindClick, Class: domain.ClassRead, Target: domain.ActionTarget{App: "Finder"}}, o)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestInterruption_EscTakeoverPauseAndInvalidateTokens(t *testing.T) {
	ctx := context.Background()
	svc, ctl, p, clock, ev := setup(t)
	h := issue(t, p, clock)
	<-ev // ApprovalGranted
	st, err := svc.Interrupt(ctx, "run-1", domain.InterruptEsc)
	if err != nil || st != domain.RunStateAwaitingReview {
		t.Fatalf("Esc -> %s, %v; want AwaitingReview", st, err)
	}
	if tok, _ := p.TokenState(ctx, h); tok != domain.ApprovalInvalidated {
		t.Fatalf("token state after Esc = %s, want Invalidated", tok)
	}
	if svc.InjectionAllowed("run-1") {
		t.Fatal("injection must be suppressed while paused")
	}
	// Nothing resumes by itself; explicit resume returns to Running.
	if _, err := ctl.Resume("run-1", nil); err != nil {
		t.Fatal(err)
	}
	// Takeover: pause + HandoffStarted.
	if _, err := svc.Interrupt(ctx, "run-1", domain.InterruptTakeover); err != nil {
		t.Fatal(err)
	}
	sawHandoff := false
	for len(ev) > 0 {
		if e := <-ev; e.Type == domain.EventHandoffStarted {
			sawHandoff = true
		}
	}
	if !sawHandoff {
		t.Fatal("takeover must emit HandoffStarted")
	}
}

func TestInterruption_HeldInputReleaseStaysPausedByDefault(t *testing.T) {
	ctx := context.Background()
	svc, ctl, p, clock, ev := setup(t)
	h := issue(t, p, clock)
	<-ev
	st, err := svc.Interrupt(ctx, "run-1", domain.InterruptInputHeld)
	if err != nil || st != domain.RunStateNeedsReview {
		t.Fatalf("InputHeld -> %s, %v; want NeedsReview", st, err)
	}
	if svc.InjectionAllowed("run-1") {
		t.Fatal("injection must be suppressed while input is held")
	}
	if tok, _ := p.TokenState(ctx, h); tok != domain.ApprovalInvalidated {
		t.Fatalf("token state after hold = %s, want Invalidated", tok)
	}
	// Release without opt-in: stays paused, injection still suppressed.
	st, err = svc.Interrupt(ctx, "run-1", domain.InterruptInputRelease)
	if err != nil || st != domain.RunStateNeedsReview {
		t.Fatalf("InputReleased default -> %s, %v; want still NeedsReview", st, err)
	}
	if svc.InjectionAllowed("run-1") {
		t.Fatal("injection must stay suppressed while paused after release")
	}
	// Explicit resume then opt-in resume-on-release continues the run.
	if _, err := ctl.Resume("run-1", nil); err != nil {
		t.Fatal(err)
	}
	svc.SetResumeOnRelease("run-1", true)
	if _, err := svc.Interrupt(ctx, "run-1", domain.InterruptInputHeld); err != nil {
		t.Fatal(err)
	}
	st, err = svc.Interrupt(ctx, "run-1", domain.InterruptInputRelease)
	if err != nil || st != domain.RunStateRunning {
		t.Fatalf("InputReleased with opt-in -> %s, %v; want Running", st, err)
	}
	if !svc.InjectionAllowed("run-1") {
		t.Fatal("injection should be allowed after opt-in release and resume")
	}
}
