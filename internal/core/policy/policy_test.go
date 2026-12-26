package policy_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/policy"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/store"
	"github.com/hangarbay/levo/internal/testkit"
)

type fixture struct {
	p     *policy.Policy
	st    *store.Store
	path  string
	bus   *eventbus.Bus
	clock *testkit.FakeClock
	ev    <-chan domain.RunEvent
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	clock := testkit.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	path := testkit.TempSQLitePath(t)
	st, err := store.OpenWithClock(path, clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	bus := eventbus.New()
	ev, _ := bus.Subscribe("audit", eventbus.Options{Audit: true})
	return &fixture{p: policy.New(st, bus, clock), st: st, path: path, bus: bus, clock: clock, ev: ev}
}

func (f *fixture) nextEvent(t *testing.T) domain.RunEvent {
	t.Helper()
	select {
	case e := <-f.ev:
		return e
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
		return domain.RunEvent{}
	}
}

func (f *fixture) drainEvents() []domain.RunEvent {
	var out []domain.RunEvent
	for {
		select {
		case e := <-f.ev:
			out = append(out, e)
		default:
			return out
		}
	}
}

func obs(screen, ax string, at int64) domain.Observation {
	return domain.Observation{CapturedAt: at, ScreenDigest: screen, AXDigest: ax}
}

func ptr[T any](v T) *T { return &v }

func readAction(app string) domain.Action {
	return domain.Action{ActionID: "s-read", Kind: domain.KindClick, Class: domain.ClassRead, Target: domain.ActionTarget{App: app}, Arguments: map[string]string{}}
}

func editAction(app, content string) domain.Action {
	return domain.Action{ActionID: "s-edit", Kind: domain.KindType, Class: domain.ClassEdit,
		Target: domain.ActionTarget{App: app, ElementID: ptr("cell-C4")}, ProposedContent: &content, Arguments: map[string]string{}}
}

func sendAction(recipients, subject, body, attachments string) domain.Action {
	return domain.Action{ActionID: "s-send", Kind: domain.KindClick, Class: domain.ClassSend,
		Target:          domain.ActionTarget{App: "Mail"},
		Arguments:       map[string]string{"recipients": recipients, "subject": subject, "attachments": attachments},
		ProposedContent: &body}
}

func sysAction(text string) domain.Action {
	return domain.Action{ActionID: "s-sys", Kind: domain.KindClick, Class: domain.ClassSystemChange,
		Target: domain.ActionTarget{App: "System Settings"}, ProposedContent: &text, Arguments: map[string]string{}}
}

func TestPolicy_DecisionsAreIntentAware(t *testing.T) {
	f := newFixture(t)
	task := domain.TaskId("task-1")
	body := "Hi Finance, Q3 is reconciled."
	intent := domain.TaskIntent{
		Goal: "reconcile Q3 and email finance",
		Sends: []domain.SendRequest{{
			Recipients: []string{"finance@company.com"}, Subject: ptr("Q3 expenses reconciled"),
			ContentDigest: policy.DigestText(body), Attachments: []string{"expenses_q3.numbers"},
		}},
		RequestedChanges: []string{"turn off do not disturb"},
	}
	// Preauthorize edits in Numbers for this task.
	if _, err := f.p.GrantPreauthorization(task, []domain.ActionKind{domain.KindType}, []string{"Numbers"}); err != nil {
		t.Fatalf("GrantPreauthorization: %v", err)
	}
	f.drainEvents()

	cases := []struct {
		name    string
		action  domain.Action
		verdict domain.PolicyVerdict
		basis   domain.AuthorizationBasis
	}{
		{"read is default allowed", readAction("Finder"), domain.VerdictApprove, domain.BasisDefaultAllowed},
		{"preauthorized edit in Numbers", editAction("Numbers", "4820"), domain.VerdictApprove, domain.BasisPreauthorized},
		{"edit outside preauthorized apps", editAction("Mail", "hello"), domain.VerdictAskUser, domain.BasisActionTimeReview},
		{"exact requested send", sendAction("finance@company.com", "Q3 expenses reconciled", body, "expenses_q3.numbers"), domain.VerdictApprove, domain.BasisExactRequested},
		{"send with extra recipient", sendAction("finance@company.com, ap@company.com", "Q3 expenses reconciled", body, "expenses_q3.numbers"), domain.VerdictAskUser, domain.BasisActionTimeReview},
		{"send with different subject", sendAction("finance@company.com", "Re: Q3", body, "expenses_q3.numbers"), domain.VerdictAskUser, domain.BasisActionTimeReview},
		{"send with different body", sendAction("finance@company.com", "Q3 expenses reconciled", "Hi Finance, Q3 is reconciled!", "expenses_q3.numbers"), domain.VerdictAskUser, domain.BasisActionTimeReview},
		{"send with different attachment", sendAction("finance@company.com", "Q3 expenses reconciled", body, "other.numbers"), domain.VerdictAskUser, domain.BasisActionTimeReview},
		{"requested settings change reviewed at action time", sysAction("Turn off Do Not Disturb"), domain.VerdictAskUser, domain.BasisActionTimeReview},
		{"unrequested system change blocked", sysAction("Restart the print service"), domain.VerdictDeny, domain.BasisBlocked},
		{"security-sensitive change blocked even when requested", sysAction("Disable firewall"), domain.VerdictDeny, domain.BasisBlocked},
		{"password change blocked", sysAction("Change password for Apple ID"), domain.VerdictDeny, domain.BasisBlocked},
		{"permission grant blocked", sysAction("Grant screen recording permission to Levo"), domain.VerdictDeny, domain.BasisBlocked},
	}
	for _, tc := range cases {
		got := f.p.Decide(task, tc.action, intent)
		if got.Verdict != tc.verdict || got.Basis != tc.basis {
			t.Errorf("%s: got %s/%s (%s), want %s/%s", tc.name, got.Verdict, got.Basis, got.Reason, tc.verdict, tc.basis)
		}
		if got.Reason == "" {
			t.Errorf("%s: reason must name the rule", tc.name)
		}
	}

	// Preauthorization must not approve a Send even if the kind is listed,
	// and security-sensitive classification wins over any preauthorization.
	if _, err := f.p.GrantPreauthorization(task, []domain.ActionKind{domain.KindClick}, []string{"Mail"}); err != nil {
		t.Fatal(err)
	}
	if got := f.p.Decide(task, sendAction("random@x.com", "hi", "body", ""), intent); got.Verdict != domain.VerdictAskUser {
		t.Fatalf("preauth with click kind must not approve a send: %+v", got)
	}
	sec := sysAction("Disable firewall")
	if got := f.p.Decide(task, sec, domain.TaskIntent{RequestedChanges: []string{"disable firewall"}}); got.Verdict != domain.VerdictDeny {
		t.Fatalf("security-sensitive action must stay denied: %+v", got)
	}
}

func TestPolicy_OverridesOnlyTightenAndFloorsStayLocked(t *testing.T) {
	f := newFixture(t)
	task := domain.TaskId("task-1")
	// Tighter override on Finder: read becomes AskUser.
	if err := f.p.SetAppOverride(task, "Finder", domain.VerdictAskUser); err != nil {
		t.Fatal(err)
	}
	if got := f.p.Decide(task, readAction("Finder"), domain.TaskIntent{}); got.Verdict != domain.VerdictAskUser || got.Basis != domain.BasisActionTimeReview {
		t.Fatalf("tightened override: %+v, want AskUser/ActionTimeReview", got)
	}
	// Weakening attempts are ignored: Approve override cannot loosen a send,
	// an unrequested system change, or a security-sensitive action.
	if err := f.p.SetAppOverride(task, "Mail", domain.VerdictApprove); err != nil {
		t.Fatal(err)
	}
	if got := f.p.Decide(task, sendAction("a@b.c", "s", "b", ""), domain.TaskIntent{}); got.Verdict != domain.VerdictAskUser {
		t.Fatalf("Approve override weakened a send: %+v", got)
	}
	if err := f.p.SetAppOverride(task, "System Settings", domain.VerdictApprove); err != nil {
		t.Fatal(err)
	}
	if got := f.p.Decide(task, sysAction("Disable firewall"), domain.TaskIntent{}); got.Verdict != domain.VerdictDeny {
		t.Fatalf("Approve override weakened a security-sensitive action: %+v", got)
	}
	if got := f.p.Decide(task, sysAction("Restart the print service"), domain.TaskIntent{}); got.Verdict != domain.VerdictDeny {
		t.Fatalf("Approve override weakened an unrequested system change: %+v", got)
	}
	rules := f.p.EffectiveRules(task)
	if !rules.FloorsLocked || len(rules.Rules) != 3 {
		t.Fatalf("EffectiveRules = %+v", rules)
	}
	if err := f.p.SetAppOverride(task, "X", "bogus"); !errors.Is(err, policy.ErrInvalidRules) {
		t.Fatalf("invalid override err = %v", err)
	}
	if _, err := f.p.GrantPreauthorization("", nil, nil); !errors.Is(err, policy.ErrInvalidRules) {
		t.Fatalf("invalid preauth err = %v", err)
	}
}

func TestPolicy_PreauthorizationEvent(t *testing.T) {
	f := newFixture(t)
	if _, err := f.p.GrantPreauthorization("task-1", []domain.ActionKind{domain.KindType}, []string{"Numbers", "Excel"}); err != nil {
		t.Fatal(err)
	}
	e := f.nextEvent(t)
	if e.Type != domain.EventPreauthorizationGranted || e.Payload["task_id"] != "task-1" || e.Payload["apps"] != "Numbers,Excel" {
		t.Fatalf("event = %+v", e)
	}
}

func TestPolicy_TokenIsOpaqueAndBound(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	runID := domain.RunId("run-abc")
	action := editAction("Numbers", "4820")
	o := obs("screen-1", "ax-1", 10)
	h1, err := f.p.Issue(ctx, runID, action, o)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	h2, err := f.p.Issue(ctx, runID, action, o)
	if err != nil {
		t.Fatal(err)
	}
	if h1 == h2 {
		t.Fatal("handles must be unique")
	}
	if len(h1) != 43 { // 256 bits base64url without padding
		t.Fatalf("handle length = %d, want 43", len(h1))
	}
	for _, leak := range []string{"run-abc", "Numbers", "cell-C4", "s-edit"} {
		if strings.Contains(string(h1), leak) {
			t.Fatalf("handle embeds semantics %q: %s", leak, h1)
		}
	}
	e := f.nextEvent(t)
	if e.Type != domain.EventApprovalGranted || e.Payload["target_app"] != "Numbers" {
		t.Fatalf("event = %+v", e)
	}
	for _, v := range e.Payload {
		if strings.Contains(v, string(h1)) {
			t.Fatal("events must not carry the raw token handle")
		}
	}
	// Matching fresh observation passes Check; mismatching one is drift.
	if _, err := f.p.Check(ctx, h1, o); err != nil {
		t.Fatalf("Check(match): %v", err)
	}
	if _, err := f.p.Check(ctx, h1, obs("screen-2", "ax-1", 11)); !errors.Is(err, policy.ErrTargetDrift) {
		t.Fatalf("Check(drift) err = %v, want ErrTargetDrift", err)
	}
	if st, _ := f.p.TokenState(ctx, h1); st != domain.ApprovalPending {
		t.Fatalf("Check must not change state; state = %s", st)
	}
	// Unknown handle is unusable.
	if _, err := f.p.Check(ctx, "unknown-handle", o); !errors.Is(err, policy.ErrTokenUnusable) {
		t.Fatalf("unknown handle err = %v", err)
	}
	_ = h2
}

func TestPolicy_ConsumeOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	o := obs("s", "a", 1)
	h, err := f.p.Issue(ctx, "run-1", editAction("Numbers", "x"), o)
	if err != nil {
		t.Fatal(err)
	}
	f.drainEvents()
	tok, err := f.p.Consume(ctx, h, o)
	if err != nil || tok.State != domain.ApprovalConsumed {
		t.Fatalf("first Consume = %+v, %v", tok, err)
	}
	if e := f.nextEvent(t); e.Type != domain.EventTokenConsumed || e.Payload["run_id"] != "run-1" {
		t.Fatalf("event = %+v, want TokenConsumed", e)
	}
	if _, err := f.p.Consume(ctx, h, o); !errors.Is(err, policy.ErrTokenAlreadyConsumed) {
		t.Fatalf("second Consume err = %v, want ErrTokenAlreadyConsumed", err)
	}
	if _, err := f.p.Check(ctx, h, o); !errors.Is(err, policy.ErrTokenAlreadyConsumed) {
		t.Fatalf("Check after consume err = %v, want ErrTokenAlreadyConsumed", err)
	}
}

func TestPolicy_ExpiryBoundary(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	o := obs("s", "a", 1)
	hA, _ := f.p.Issue(ctx, "run-1", editAction("Numbers", "a"), o)
	f.drainEvents()
	// Still valid exactly at expires_at (expiry requires now > expires_at).
	f.clock.Advance(time.Duration(policy.TokenValiditySeconds) * time.Second)
	if _, err := f.p.Check(ctx, hA, o); err != nil {
		t.Fatalf("Check at exactly expires_at: %v (must still be valid)", err)
	}
	// One second later the token is expired, the state is Expired, and the
	// expiry event is emitted.
	f.clock.Advance(time.Second)
	if _, err := f.p.Check(ctx, hA, o); !errors.Is(err, policy.ErrTokenExpired) {
		t.Fatalf("Check past expiry err = %v, want ErrTokenExpired", err)
	}
	if st, _ := f.p.TokenState(ctx, hA); st != domain.ApprovalExpired {
		t.Fatalf("state = %s, want Expired", st)
	}
	if e := f.nextEvent(t); e.Type != domain.EventApprovalExpired {
		t.Fatalf("event = %+v, want ApprovalExpired", e)
	}
	// Consume on an expired token also refuses (covers Consume without Check).
	hB, _ := f.p.Issue(ctx, "run-1", editAction("Numbers", "b"), o)
	f.drainEvents()
	f.clock.Advance(time.Duration(policy.TokenValiditySeconds+1) * time.Second)
	if _, err := f.p.Consume(ctx, hB, o); !errors.Is(err, policy.ErrTokenExpired) {
		t.Fatalf("Consume past expiry err = %v, want ErrTokenExpired", err)
	}
	if _, err := f.p.Consume(ctx, hB, o); !errors.Is(err, policy.ErrTokenExpired) {
		t.Fatalf("second Consume expired err = %v, want ErrTokenExpired", err)
	}
}

func TestPolicy_DriftInvalidatesOnConsume(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	o := obs("s", "a", 1)
	h, _ := f.p.Issue(ctx, "run-1", editAction("Numbers", "x"), o)
	f.drainEvents()
	if _, err := f.p.Consume(ctx, h, obs("s-changed", "a", 2)); !errors.Is(err, policy.ErrTargetDrift) {
		t.Fatalf("Consume(drift) err = %v, want ErrTargetDrift", err)
	}
	if st, _ := f.p.TokenState(ctx, h); st != domain.ApprovalInvalidated {
		t.Fatalf("state after drift = %s, want Invalidated", st)
	}
	if e := f.nextEvent(t); e.Type != domain.EventApprovalDenied || e.Payload["reason"] != "target_drift" {
		t.Fatalf("event = %+v, want ApprovalDenied reason target_drift", e)
	}
	if _, err := f.p.Consume(ctx, h, o); !errors.Is(err, policy.ErrTokenUnusable) {
		t.Fatalf("Consume after invalidation err = %v, want ErrTokenUnusable", err)
	}
}

func TestPolicy_RenewRequiresFreshObservationAndNewHandle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	runID := domain.RunId("run-1")
	action := sendAction("finance@company.com", "Q3", "body", "")
	first := obs("s1", "a1", 100)
	pauseAt := f.clock.Unix() + 1
	f.clock.Advance(time.Duration(policy.TokenValiditySeconds+5) * time.Second)
	h, _ := f.p.Issue(ctx, runID, action, first)
	f.drainEvents()
	f.p.NotePause(runID, pauseAt)

	// An observation captured before the pause began is refused and leaves the
	// old token alone (no silent extension).
	stale := obs("s1", "a1", pauseAt-1)
	if _, err := f.p.Renew(ctx, h, action, stale, domain.ReviewDecision{Kind: domain.ReviewApprove}); !errors.Is(err, policy.ErrStaleObservation) {
		t.Fatalf("Renew(stale) err = %v, want ErrStaleObservation", err)
	}
	if st, _ := f.p.TokenState(ctx, h); st != domain.ApprovalPending {
		t.Fatalf("stale renew must not change the token; state = %s", st)
	}

	fresh := obs("s2", "a2", pauseAt+1)
	// Renew decision: re-presents, issues nothing, old token invalidated.
	newTok, err := f.p.Renew(ctx, h, action, fresh, domain.ReviewDecision{Kind: domain.ReviewRenew})
	if err != nil || newTok != nil {
		t.Fatalf("Renew(Renew) = %+v, %v; want nil, nil", newTok, err)
	}
	if st, _ := f.p.TokenState(ctx, h); st != domain.ApprovalInvalidated {
		t.Fatalf("old token state after renew = %s, want Invalidated", st)
	}
	events := f.drainEvents()
	sawRequested := false
	for _, e := range events {
		if e.Type == domain.EventApprovalRequested {
			sawRequested = true
		}
	}
	if !sawRequested {
		t.Fatalf("expected ApprovalRequested on re-present, got %+v", events)
	}
	// The old handle can never be consumed again.
	if _, err := f.p.Consume(ctx, h, fresh); !errors.Is(err, policy.ErrTokenUnusable) {
		t.Fatalf("Consume(old handle) err = %v, want ErrTokenUnusable", err)
	}

	// Fresh approval: a NEW handle bound to the current action and fresh
	// observation, with a full new validity window.
	f.clock.Advance(10 * time.Second)
	newTok, err = f.p.Renew(ctx, h, action, fresh, domain.ReviewDecision{Kind: domain.ReviewApprove, TokenID: h})
	if err != nil || newTok == nil {
		t.Fatalf("Renew(Approve) = %+v, %v", newTok, err)
	}
	if newTok.TokenID == h || newTok.TokenID == "" {
		t.Fatal("renewal must issue a brand-new handle")
	}
	if newTok.State != domain.ApprovalPending || newTok.ObservedStateDigest != policy.ObservationDigest(fresh) || newTok.ActionDigest != policy.ActionDigest(action) {
		t.Fatalf("new token not bound to current action/observation: %+v", newTok)
	}
	if newTok.ExpiresAt != f.clock.Unix()+policy.TokenValiditySeconds {
		t.Fatalf("new token expiry = %d, want now+validity (%d)", newTok.ExpiresAt, f.clock.Unix()+policy.TokenValiditySeconds)
	}
	if _, err := f.p.Consume(ctx, newTok.TokenID, fresh); err != nil {
		t.Fatalf("Consume(new handle): %v", err)
	}

	// Deny issues nothing and invalidates.
	h2, _ := f.p.Issue(ctx, runID, action, obs("s3", "a3", pauseAt+10))
	f.drainEvents()
	got, err := f.p.Renew(ctx, h2, action, obs("s4", "a4", pauseAt+11), domain.ReviewDecision{Kind: domain.ReviewDeny})
	if err != nil || got != nil {
		t.Fatalf("Renew(Deny) = %+v, %v; want nil, nil", got, err)
	}
	if st, _ := f.p.TokenState(ctx, h2); st != domain.ApprovalInvalidated {
		t.Fatalf("state after deny = %s, want Invalidated", st)
	}
}

func TestPolicy_HandoffAndInvalidateAll(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	o := obs("s", "a", 1)
	h, _ := f.p.Issue(ctx, "run-1", editAction("Numbers", "x"), o)
	f.drainEvents()
	if err := f.p.Handoff(ctx, h, "user took over"); err != nil {
		t.Fatalf("Handoff: %v", err)
	}
	if st, _ := f.p.TokenState(ctx, h); st != domain.ApprovalInvalidated {
		t.Fatalf("state after handoff = %s, want Invalidated", st)
	}
	if e := f.nextEvent(t); e.Type != domain.EventHandoffStarted || e.Payload["reason"] != "user took over" {
		t.Fatalf("event = %+v, want HandoffStarted", e)
	}
	if _, err := f.p.Consume(ctx, h, o); !errors.Is(err, policy.ErrTokenUnusable) {
		t.Fatalf("Consume after handoff err = %v, want ErrTokenUnusable", err)
	}

	// InvalidateAll covers only the target run's pending tokens.
	a1, _ := f.p.Issue(ctx, "run-A", editAction("Numbers", "1"), o)
	a2, _ := f.p.Issue(ctx, "run-A", editAction("Numbers", "2"), o)
	b1, _ := f.p.Issue(ctx, "run-B", editAction("Numbers", "3"), o)
	f.drainEvents()
	if err := f.p.InvalidateAll(ctx, "run-A", "steer"); err != nil {
		t.Fatalf("InvalidateAll: %v", err)
	}
	for _, hh := range []domain.TokenHandle{a1, a2} {
		if st, _ := f.p.TokenState(ctx, hh); st != domain.ApprovalInvalidated {
			t.Fatalf("run-A token state = %s, want Invalidated", st)
		}
	}
	if st, _ := f.p.TokenState(ctx, b1); st != domain.ApprovalPending {
		t.Fatalf("run-B token state = %s, want Pending", st)
	}
	e := f.nextEvent(t)
	if e.Type != domain.EventApprovalDenied || e.Payload["reason"] != "steer" || e.Payload["invalidated"] != "2" {
		t.Fatalf("event = %+v", e)
	}
}

func TestPolicy_ConcurrentConsumeExactlyOneWins(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	o := obs("s", "a", 1)
	h, _ := f.p.Issue(ctx, "run-1", editAction("Numbers", "x"), o)
	f.drainEvents()
	const n = 8
	var wins atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.p.Consume(ctx, h, o)
			if err == nil {
				wins.Add(1)
				return
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	if wins.Load() != 1 {
		t.Fatalf("wins = %d, want exactly 1", wins.Load())
	}
	for err := range errs {
		if !errors.Is(err, policy.ErrTokenAlreadyConsumed) && !errors.Is(err, policy.ErrTokenUnusable) {
			t.Fatalf("loser err = %v, want ErrTokenAlreadyConsumed/ErrTokenUnusable", err)
		}
	}
	if st, _ := f.p.TokenState(ctx, h); st != domain.ApprovalConsumed {
		t.Fatalf("state = %s, want Consumed", st)
	}
}

func TestPolicy_RestartLoadsTokenFromStore(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	o := obs("s", "a", 1)
	h, err := f.p.Issue(ctx, "run-1", editAction("Numbers", "x"), o)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a process restart: new store handle on the same file and a new
	// policy with an empty in-memory cache.
	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := store.OpenWithClock(f.path, f.clock)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	p2 := policy.New(st2, nil, f.clock)
	tok, err := p2.Consume(ctx, h, o)
	if err != nil || tok.State != domain.ApprovalConsumed {
		t.Fatalf("Consume after restart = %+v, %v", tok, err)
	}
	if _, err := p2.Consume(ctx, h, o); !errors.Is(err, policy.ErrTokenAlreadyConsumed) {
		t.Fatalf("second Consume after restart err = %v, want ErrTokenAlreadyConsumed", err)
	}
}
