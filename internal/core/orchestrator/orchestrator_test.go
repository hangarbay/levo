package orchestrator_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/orchestrator"
	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/store"
	"github.com/hangarbay/levo/internal/testkit"
)

type fakeLoop struct {
	mu   sync.Mutex
	cmds []domain.RunCommand
}

func (f *fakeLoop) Deliver(_ context.Context, _ domain.RunId, cmd domain.RunCommand) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, cmd)
	return nil
}

func (f *fakeLoop) kinds() []domain.RunCommandKind {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.RunCommandKind, len(f.cmds))
	for i, c := range f.cmds {
		out[i] = c.Kind
	}
	return out
}

type fakeConsent struct {
	granted map[domain.ProviderId]bool
	err     error
}

func (f *fakeConsent) HasConsent(_ context.Context, _ domain.TaskId, p domain.ProviderId) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.granted[p], nil
}

type fixture struct {
	o       *orchestrator.Orchestrator
	ctl     *runcontrol.Controller
	bus     *eventbus.Bus
	store   *store.Store
	loop    *fakeLoop
	clock   *testkit.FakeClock
	consent *fakeConsent
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	clock := testkit.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	st, err := store.OpenWithClock(testkit.TempSQLitePath(t), clock)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	bus := eventbus.New()
	ctl := runcontrol.New(clock)
	consent := &fakeConsent{granted: map[domain.ProviderId]bool{}}
	o := orchestrator.New(st, bus, ctl, consent, clock)
	loop := &fakeLoop{}
	o.SetLoop(loop)
	return &fixture{o: o, ctl: ctl, bus: bus, store: st, loop: loop, clock: clock, consent: consent}
}

func zoneLocal() *domain.PrivacyZone { return &domain.PrivacyZone{Mode: domain.PrivacyLocalOnly} }
func zoneCloud(ps ...domain.ProviderId) *domain.PrivacyZone {
	return &domain.PrivacyZone{Mode: domain.PrivacyCloudOptIn, AllowedProviders: ps}
}

func startCmd(zone *domain.PrivacyZone) domain.RunCommand {
	goal := "reconcile Q3 expenses"
	budget := domain.RunBudget{MaxSteps: 3, WallClockSeconds: 60, CostMilli: 100, MaxRetries: 1}
	return domain.RunCommand{Kind: domain.CommandStart, Goal: &goal, PrivacyZone: zone, Budget: &budget}
}

func rid(id domain.RunId) *domain.RunId { return &id }
func note(s string) *string             { return &s }

func TestOrchestrator_StartLocalRunPersistsBeforeLoopAndEmitsEvent(t *testing.T) {
	f := newFixture(t)
	audit, _ := f.bus.Subscribe("audit", eventbus.Options{Audit: true})

	runID, err := f.o.Start(context.Background(), startCmd(zoneLocal()))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if runID == "" {
		t.Fatal("empty run id")
	}
	st, _ := f.o.State(runID)
	if st != domain.RunStateRunning {
		t.Fatalf("state = %s, want Running", st)
	}
	// Initial checkpoint was persisted.
	cp, err := f.store.LoadLastCheckpoint(context.Background(), runID)
	if err != nil || cp == nil || cp.StepID != "initial" {
		t.Fatalf("initial checkpoint = %+v, %v", cp, err)
	}
	// TaskStarted emitted.
	e := <-audit
	if e.Type != domain.EventTaskStarted || e.Payload["goal"] != "reconcile Q3 expenses" || e.Payload["zone"] != string(domain.PrivacyLocalOnly) {
		t.Fatalf("event = %+v", e)
	}
	// Loop received the start command.
	if kinds := f.loop.kinds(); len(kinds) != 1 || kinds[0] != domain.CommandStart {
		t.Fatalf("loop kinds = %v, want [Start]", kinds)
	}
	taskID, _ := f.o.TaskID(runID)
	if taskID == "" {
		t.Fatal("empty task id")
	}
}

func TestOrchestrator_StartValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Wrong kind.
	cmd := startCmd(zoneLocal())
	cmd.Kind = domain.CommandSteer
	if _, err := f.o.Start(ctx, cmd); !errors.Is(err, orchestrator.ErrInvalidCommand) {
		t.Fatalf("wrong kind err = %v", err)
	}
	// Missing goal.
	cmd = startCmd(zoneLocal())
	cmd.Goal = nil
	if _, err := f.o.Start(ctx, cmd); !errors.Is(err, orchestrator.ErrInvalidCommand) {
		t.Fatalf("missing goal err = %v", err)
	}
	// Missing privacy zone.
	cmd = startCmd(nil)
	if _, err := f.o.Start(ctx, cmd); !errors.Is(err, orchestrator.ErrInvalidCommand) {
		t.Fatalf("missing zone err = %v", err)
	}
	// Missing budget: orchestrator never invents one.
	cmd = startCmd(zoneLocal())
	cmd.Budget = nil
	if _, err := f.o.Start(ctx, cmd); !errors.Is(err, orchestrator.ErrInvalidCommand) {
		t.Fatalf("missing budget err = %v", err)
	}
	// Invalid budget (zero steps).
	cmd = startCmd(zoneLocal())
	cmd.Budget = &domain.RunBudget{}
	if _, err := f.o.Start(ctx, cmd); !errors.Is(err, orchestrator.ErrInvalidCommand) {
		t.Fatalf("invalid budget err = %v", err)
	}
}

func TestOrchestrator_CloudOptInRequiresPerTaskConsent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// No consent → refused, no run started, no loop command.
	if _, err := f.o.Start(ctx, startCmd(zoneCloud("openai"))); !errors.Is(err, orchestrator.ErrConsentRequired) {
		t.Fatalf("Start without consent err = %v, want ErrConsentRequired", err)
	}
	if len(f.loop.kinds()) != 0 {
		t.Fatalf("loop should not receive commands, got %v", f.loop.kinds())
	}
	// CloudOptIn with no providers is consent-required too.
	if _, err := f.o.Start(ctx, startCmd(zoneCloud())); !errors.Is(err, orchestrator.ErrConsentRequired) {
		t.Fatalf("Start with empty providers err = %v, want ErrConsentRequired", err)
	}
	// Consent granted → starts.
	f.consent.granted["openai"] = true
	if _, err := f.o.Start(ctx, startCmd(zoneCloud("openai"))); err != nil {
		t.Fatalf("Start with consent: %v", err)
	}
}

func TestOrchestrator_SteerInvalidatesTokensAndNeedsRunning(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	runID, err := f.o.Start(ctx, startCmd(zoneLocal()))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"h1", "h2"} {
		if err := f.store.SaveTokenState(ctx, domain.ApprovalToken{
			TokenID: domain.TokenHandle(h), RunID: runID, StepID: "s1", ActionDigest: "d",
			ObservedStateDigest: "o", State: domain.ApprovalPending,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Add a consumed token that must not be touched.
	if err := f.store.SaveTokenState(ctx, domain.ApprovalToken{
		TokenID: "h3", RunID: runID, StepID: "s1", ActionDigest: "d",
		ObservedStateDigest: "o", State: domain.ApprovalConsumed,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.o.Steer(ctx, domain.RunCommand{Kind: domain.CommandSteer, RunID: rid(runID), Note: note("use the other folder")}); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if n, _ := f.store.CountTokens(ctx, runID, domain.ApprovalInvalidated); n != 2 {
		t.Fatalf("invalidated = %d, want 2", n)
	}
	if n, _ := f.store.CountTokens(ctx, runID, domain.ApprovalConsumed); n != 1 {
		t.Fatalf("consumed = %d, want 1 (untouched)", n)
	}
	if kinds := f.loop.kinds(); len(kinds) != 2 || kinds[1] != domain.CommandSteer {
		t.Fatalf("loop kinds = %v", kinds)
	}
	// Steer is only accepted for a Running run.
	if err := f.o.Pause(ctx, domain.RunCommand{Kind: domain.CommandPause, RunID: rid(runID)}); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if err := f.o.Steer(ctx, domain.RunCommand{Kind: domain.CommandSteer, RunID: rid(runID), Note: note("x")}); !errors.Is(err, orchestrator.ErrInvalidState) {
		t.Fatalf("Steer while paused err = %v, want ErrInvalidState", err)
	}
}

func TestOrchestrator_ReviewOnlyWhileAwaitingReview(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	runID, _ := f.o.Start(ctx, startCmd(zoneLocal()))
	dec := domain.ReviewDecision{TokenID: "opaque-handle", Kind: domain.ReviewApprove}
	cmd := domain.RunCommand{Kind: domain.CommandReview, RunID: rid(runID), Review: &dec}
	// Running run rejects Review.
	if err := f.o.Review(ctx, cmd); !errors.Is(err, orchestrator.ErrInvalidState) {
		t.Fatalf("Review while Running err = %v, want ErrInvalidState", err)
	}
	// Pause into AwaitingReview, then Review is delivered.
	if _, err := f.ctl.OnPause(runID, domain.PauseAwaitingReview); err != nil {
		t.Fatal(err)
	}
	if err := f.o.Review(ctx, cmd); err != nil {
		t.Fatalf("Review while AwaitingReview: %v", err)
	}
	if kinds := f.loop.kinds(); kinds[len(kinds)-1] != domain.CommandReview {
		t.Fatalf("loop kinds = %v, want trailing Review", kinds)
	}
	// Missing review payload is invalid.
	if err := f.o.Review(ctx, domain.RunCommand{Kind: domain.CommandReview, RunID: rid(runID)}); !errors.Is(err, orchestrator.ErrInvalidCommand) {
		t.Fatalf("missing review err = %v, want ErrInvalidCommand", err)
	}
}

func TestOrchestrator_ReviewTimeoutIsAPauseNotAnApproval(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	runID, _ := f.o.Start(ctx, startCmd(zoneLocal()))
	if _, err := f.ctl.OnPause(runID, domain.PauseAwaitingReview); err != nil {
		t.Fatal(err)
	}
	// Time passes; nothing in the orchestrator resumes the run or delivers
	// anything to the loop on timeout.
	f.clock.Advance(15 * time.Minute)
	if st, _ := f.o.State(runID); st != domain.RunStateAwaitingReview {
		t.Fatalf("state after time passes = %s, want AwaitingReview", st)
	}
	for _, k := range f.loop.kinds() {
		if k == domain.CommandReview {
			t.Fatal("no Review decision should have been delivered")
		}
	}
	// Only an explicit Resume moves the run.
	if err := f.o.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: rid(runID)}); err != nil {
		t.Fatalf("explicit Resume: %v", err)
	}
	if st, _ := f.o.State(runID); st != domain.RunStateRunning {
		t.Fatalf("state after explicit resume = %s, want Running", st)
	}
}

func TestOrchestrator_CancelInvalidatesTokensEndsRunAndEmitsEvent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	audit, _ := f.bus.Subscribe("audit", eventbus.Options{Audit: true})
	runID, _ := f.o.Start(ctx, startCmd(zoneLocal()))
	<-audit // TaskStarted
	if err := f.store.SaveTokenState(ctx, domain.ApprovalToken{TokenID: "pending", RunID: runID, StepID: "s", ActionDigest: "d", ObservedStateDigest: "o", State: domain.ApprovalPending}); err != nil {
		t.Fatal(err)
	}
	if err := f.o.Cancel(ctx, domain.RunCommand{Kind: domain.CommandCancel, RunID: rid(runID)}); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if st, _ := f.o.State(runID); st != domain.RunStateCancelled {
		t.Fatalf("state = %s, want Cancelled", st)
	}
	if n, _ := f.store.CountTokens(ctx, runID, domain.ApprovalInvalidated); n != 1 {
		t.Fatalf("invalidated = %d, want 1", n)
	}
	e := <-audit
	if e.Type != domain.EventRunEnded || e.Payload["reason"] != "cancelled" {
		t.Fatalf("event = %+v", e)
	}
	// After RunEnded the audit subscriber is no longer protected.
	if err := f.bus.Detach("audit", "test"); err != nil {
		t.Fatalf("detach audit after cancel: %v", err)
	}
	// Closed run rejects further lifecycle commands.
	if err := f.o.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: rid(runID)}); !errors.Is(err, runcontrol.ErrRunClosed) {
		t.Fatalf("Resume cancelled err = %v", err)
	}
}

func TestOrchestrator_StartBackPressureQueuesStartCommandBehindTaskStarted(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ui, _ := f.bus.Subscribe("ui", eventbus.Options{Capacity: 1})
	// Fill the single slot so Start's TaskStarted hits back-pressure.
	if err := f.bus.Publish(domain.RunEvent{Type: domain.EventStepStarted}); err != nil {
		t.Fatal(err)
	}

	cmd := startCmd(zoneLocal())
	runID, err := f.o.Start(ctx, cmd)
	var bp *eventbus.BackPressureError
	if !errors.As(err, &bp) {
		t.Fatalf("Start err = %v, want BackPressure", err)
	}
	if runID == "" {
		t.Fatal("run id lost when Start hit back-pressure")
	}
	// The loop must not see anything before TaskStarted is delivered, and the
	// saved Start command must be waiting behind the pending event.
	if kinds := f.loop.kinds(); len(kinds) != 0 {
		t.Fatalf("loop received %v before TaskStarted was delivered", kinds)
	}
	if f.o.PendingEvents() != 1 || f.o.PendingCommands() != 1 {
		t.Fatalf("pending events=%d commands=%d, want 1 and 1", f.o.PendingEvents(), f.o.PendingCommands())
	}
	if st, _ := f.o.State(runID); st != domain.RunStateNeedsReview {
		t.Fatalf("state = %s, want NeedsReview (BackPressure pause)", st)
	}
	if reason, _ := f.ctl.PauseReason(runID); reason == nil || *reason != domain.PauseBackPressure {
		t.Fatalf("pause reason = %v, want BackPressure", reason)
	}

	// Resume before draining is refused and never hands Resume to a loop that
	// has not seen Start.
	if err := f.o.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: rid(runID)}); !errors.Is(err, orchestrator.ErrEventsPending) {
		t.Fatalf("Resume before drain err = %v, want ErrEventsPending", err)
	}
	if kinds := f.loop.kinds(); len(kinds) != 0 {
		t.Fatalf("loop received %v while Start was still pending", kinds)
	}

	// Drain the filler; Flush delivers TaskStarted and then the saved Start
	// command, with the original goal, exactly once.
	<-ui
	if err := f.o.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if f.o.PendingEvents() != 0 || f.o.PendingCommands() != 0 {
		t.Fatalf("pending after flush: events=%d commands=%d, want 0/0", f.o.PendingEvents(), f.o.PendingCommands())
	}
	if kinds := f.loop.kinds(); !reflect.DeepEqual(kinds, []domain.RunCommandKind{domain.CommandStart}) {
		t.Fatalf("loop kinds after flush = %v, want [Start]", kinds)
	}
	f.loop.mu.Lock()
	saved := f.loop.cmds[0]
	f.loop.mu.Unlock()
	if saved.Goal == nil || *saved.Goal != "reconcile Q3 expenses" {
		t.Fatalf("saved Start goal = %v, want the original goal", saved.Goal)
	}
	if e := <-ui; e.Type != domain.EventTaskStarted {
		t.Fatalf("event = %s, want TaskStarted", e.Type)
	}
	// A second Flush must not deliver Start again.
	if err := f.o.Flush(ctx); err != nil {
		t.Fatalf("second Flush: %v", err)
	}
	if kinds := f.loop.kinds(); len(kinds) != 1 {
		t.Fatalf("Start delivered more than once: %v", kinds)
	}

	// Now Resume succeeds; the loop sees Start then Resume, in that order.
	if err := f.o.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: rid(runID)}); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := f.loop.kinds(); !reflect.DeepEqual(got, []domain.RunCommandKind{domain.CommandStart, domain.CommandResume}) {
		t.Fatalf("loop kinds = %v, want [Start Resume]", got)
	}
	if st, _ := f.o.State(runID); st != domain.RunStateRunning {
		t.Fatalf("state = %s, want Running", st)
	}
	if e := <-ui; e.Type != domain.EventResumed {
		t.Fatalf("event = %s, want Resumed", e.Type)
	}
}

func TestOrchestrator_BackPressurePausesRunAndExplicitResumeWorks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// A tiny audit backlog makes back-pressure easy to trigger.
	audit, _ := f.bus.Subscribe("audit", eventbus.Options{Audit: true, Capacity: 1})

	runID, err := f.o.Start(ctx, startCmd(zoneLocal()))
	if err != nil {
		t.Fatal(err)
	}
	// The audit buffer (capacity 1) is now full with TaskStarted.
	// Pause emits Paused, which hits back-pressure: the run must pause with
	// reason BackPressure rather than dropping the event, and Pause reports it.
	var bp *eventbus.BackPressureError
	if err := f.o.Pause(ctx, domain.RunCommand{Kind: domain.CommandPause, RunID: rid(runID)}); !errors.As(err, &bp) {
		t.Fatalf("Pause err = %v, want BackPressure", err)
	}
	reason, _ := f.ctl.PauseReason(runID)
	if reason == nil || *reason != domain.PauseBackPressure {
		t.Fatalf("pause reason = %v, want BackPressure", reason)
	}
	if st, _ := f.o.State(runID); st != domain.RunStateNeedsReview {
		t.Fatalf("state = %s, want NeedsReview", st)
	}
	if n := f.o.PendingEvents(); n != 1 {
		t.Fatalf("pending events = %d, want 1 (Paused preserved)", n)
	}
	// Resume refuses while the Paused event is still pending, and the run
	// stays paused.
	if err := f.o.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: rid(runID)}); !errors.Is(err, orchestrator.ErrEventsPending) {
		t.Fatalf("Resume with pending events err = %v, want ErrEventsPending", err)
	}
	if st, _ := f.o.State(runID); st != domain.RunStateNeedsReview {
		t.Fatalf("state after refused resume = %s, want NeedsReview", st)
	}
	// Drain the audit subscriber: TaskStarted first, then flush delivers Paused.
	if e := <-audit; e.Type != domain.EventTaskStarted {
		t.Fatalf("first audit event = %s, want TaskStarted", e.Type)
	}
	if err := f.o.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if n := f.o.PendingEvents(); n != 0 {
		t.Fatalf("pending after flush = %d, want 0", n)
	}
	if e := <-audit; e.Type != domain.EventPaused {
		t.Fatalf("second audit event = %s, want Paused", e.Type)
	}
	// Now an explicit Resume succeeds and emits Resumed.
	if err := f.o.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: rid(runID)}); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if st, _ := f.o.State(runID); st != domain.RunStateRunning {
		t.Fatalf("state after resume = %s, want Running", st)
	}
	if e := <-audit; e.Type != domain.EventResumed {
		t.Fatalf("third audit event = %s, want Resumed", e.Type)
	}
	// Audit subscriber still cannot be detached during the run.
	if err := f.bus.Detach("audit", "test"); !errors.Is(err, eventbus.ErrAuditProtected) {
		t.Fatalf("detach audit during run err = %v, want ErrAuditProtected", err)
	}
}

func TestOrchestrator_CancelBackPressurePreservesRunEndedAndAuditProtection(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	audit, _ := f.bus.Subscribe("audit", eventbus.Options{Audit: true, Capacity: 1})

	runID, err := f.o.Start(ctx, startCmd(zoneLocal()))
	if err != nil {
		t.Fatal(err)
	}
	// Audit buffer holds TaskStarted (full). Cancel must not lose RunEnded.
	var bp *eventbus.BackPressureError
	if err := f.o.Cancel(ctx, domain.RunCommand{Kind: domain.CommandCancel, RunID: rid(runID)}); !errors.As(err, &bp) {
		t.Fatalf("Cancel err = %v, want BackPressure", err)
	}
	if st, _ := f.o.State(runID); st != domain.RunStateCancelled {
		t.Fatalf("state = %s, want Cancelled", st)
	}
	if n := f.o.PendingEvents(); n != 1 {
		t.Fatalf("pending events = %d, want 1 (RunEnded preserved)", n)
	}
	// The run still counts as active on the bus until RunEnded is delivered,
	// so the audit subscriber is not yet detachable.
	if err := f.bus.Detach("audit", "too early"); !errors.Is(err, eventbus.ErrAuditProtected) {
		t.Fatalf("detach audit before RunEnded delivered err = %v, want ErrAuditProtected", err)
	}
	// Drain the queued TaskStarted, then Flush delivers RunEnded and releases
	// the run count.
	if e := <-audit; e.Type != domain.EventTaskStarted {
		t.Fatalf("first audit event = %s, want TaskStarted", e.Type)
	}
	if err := f.o.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if n := f.o.PendingEvents(); n != 0 {
		t.Fatalf("pending after flush = %d, want 0", n)
	}
	e := <-audit
	if e.Type != domain.EventRunEnded || e.Payload["reason"] != "cancelled" {
		t.Fatalf("terminal event = %+v, want RunEnded", e)
	}
	// Only now is the audit subscriber detachable.
	if err := f.bus.Detach("audit", "after run ended"); err != nil {
		t.Fatalf("detach audit after RunEnded delivered: %v", err)
	}
}

func TestOrchestrator_PendingEventsFlushInOrderAcrossTransitions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	audit, _ := f.bus.Subscribe("audit", eventbus.Options{Audit: true, Capacity: 1})

	runID, err := f.o.Start(ctx, startCmd(zoneLocal()))
	if err != nil {
		t.Fatal(err)
	}
	// TaskStarted fills the buffer. Pause and then Cancel both back-pressure:
	// Paused and RunEnded are preserved in order.
	var bp *eventbus.BackPressureError
	if err := f.o.Pause(ctx, domain.RunCommand{Kind: domain.CommandPause, RunID: rid(runID)}); !errors.As(err, &bp) {
		t.Fatalf("Pause err = %v, want BackPressure", err)
	}
	if err := f.o.Cancel(ctx, domain.RunCommand{Kind: domain.CommandCancel, RunID: rid(runID)}); !errors.As(err, &bp) {
		t.Fatalf("Cancel err = %v, want BackPressure", err)
	}
	if n := f.o.PendingEvents(); n != 2 {
		t.Fatalf("pending events = %d, want 2 (Paused, RunEnded)", n)
	}
	if st, _ := f.o.State(runID); st != domain.RunStateCancelled {
		t.Fatalf("state = %s, want Cancelled", st)
	}
	// Drain TaskStarted; Flush delivers Paused, then stops on RunEnded because
	// the single slot is full again.
	if e := <-audit; e.Type != domain.EventTaskStarted {
		t.Fatalf("event 1 = %s, want TaskStarted", e.Type)
	}
	if err := f.o.Flush(ctx); !errors.As(err, &bp) {
		t.Fatalf("first Flush err = %v, want BackPressure (RunEnded still pending)", err)
	}
	if n := f.o.PendingEvents(); n != 1 {
		t.Fatalf("pending after first flush = %d, want 1", n)
	}
	if e := <-audit; e.Type != domain.EventPaused {
		t.Fatalf("event 2 = %s, want Paused", e.Type)
	}
	// Still protected: RunEnded has not been delivered yet.
	if err := f.bus.Detach("audit", "too early"); !errors.Is(err, eventbus.ErrAuditProtected) {
		t.Fatalf("detach audit err = %v, want ErrAuditProtected", err)
	}
	// Drain Paused, flush again: RunEnded is delivered last.
	if err := f.o.Flush(ctx); err != nil {
		t.Fatalf("second Flush: %v", err)
	}
	if e := <-audit; e.Type != domain.EventRunEnded {
		t.Fatalf("event 3 = %s, want RunEnded", e.Type)
	}
	if n := f.o.PendingEvents(); n != 0 {
		t.Fatalf("pending after second flush = %d, want 0", n)
	}
	if err := f.bus.Detach("audit", "done"); err != nil {
		t.Fatalf("detach audit after RunEnded: %v", err)
	}
}

func TestOrchestrator_BudgetPauseNeedsAdjustmentToResume(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	runID, _ := f.o.Start(ctx, startCmd(zoneLocal())) // max_steps 3
	for i := 0; i < 3; i++ {
		if _, err := f.ctl.OnStep(runID, domain.Usage{}); err != nil {
			t.Fatal(err)
		}
	}
	if st, _ := f.ctl.OnStep(runID, domain.Usage{}); st != domain.RunStateBudgetPaused {
		t.Fatalf("state = %s, want BudgetPaused", st)
	}
	// Resume without adjustment: rejected, stays paused.
	if err := f.o.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: rid(runID)}); !errors.Is(err, runcontrol.ErrAdjustmentRequired) {
		t.Fatalf("Resume without adjustment err = %v, want ErrAdjustmentRequired", err)
	}
	if st, _ := f.o.State(runID); st != domain.RunStateBudgetPaused {
		t.Fatalf("state = %s, want BudgetPaused", st)
	}
	steps := 5
	if err := f.o.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: rid(runID), Adjustment: &domain.BudgetAdjustment{Steps: &steps}}); err != nil {
		t.Fatalf("Resume with steps adjustment: %v", err)
	}
	if st, _ := f.o.State(runID); st != domain.RunStateRunning {
		t.Fatalf("state = %s, want Running", st)
	}
}

func TestOrchestrator_UnknownRun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	unknown := rid("run-nope")
	if err := f.o.Steer(ctx, domain.RunCommand{Kind: domain.CommandSteer, RunID: unknown, Note: note("x")}); !errors.Is(err, runcontrol.ErrUnknownRun) {
		t.Fatalf("Steer unknown err = %v", err)
	}
	if err := f.o.Cancel(ctx, domain.RunCommand{Kind: domain.CommandCancel, RunID: unknown}); !errors.Is(err, runcontrol.ErrUnknownRun) {
		t.Fatalf("Cancel unknown err = %v", err)
	}
}
