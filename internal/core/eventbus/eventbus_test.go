package eventbus_test

import (
	"errors"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/domain"
)

func evt(t domain.RunEventType) domain.RunEvent { return domain.RunEvent{Type: t} }

func recv(t *testing.T, ch <-chan domain.RunEvent) domain.RunEvent {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatal("channel closed unexpectedly")
		}
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event")
	}
	return domain.RunEvent{}
}

func TestEventBus_OrderAndExactlyOnceFanOut(t *testing.T) {
	b := eventbus.New()
	a, err := b.Subscribe("ui", eventbus.Options{})
	if err != nil {
		t.Fatal(err)
	}
	audit, err := b.Subscribe("audit", eventbus.Options{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	types := []domain.RunEventType{
		domain.EventTaskStarted, domain.EventStepStarted, domain.EventApprovalRequested,
		domain.EventApprovalGranted, domain.EventActionExecuted, domain.EventRunEnded,
	}
	for _, typ := range types {
		if err := b.Publish(evt(typ)); err != nil {
			t.Fatalf("Publish(%s): %v", typ, err)
		}
	}
	for i, typ := range types {
		if got := recv(t, a).Type; got != typ {
			t.Fatalf("ui event %d = %s, want %s", i, got, typ)
		}
		if got := recv(t, audit).Type; got != typ {
			t.Fatalf("audit event %d = %s, want %s", i, got, typ)
		}
	}
	// No duplicates: both channels are empty now.
	if n := b.Pending("ui"); n != 0 {
		t.Fatalf("ui pending = %d, want 0", n)
	}
	if n := b.Pending("audit"); n != 0 {
		t.Fatalf("audit pending = %d, want 0", n)
	}
}

func TestEventBus_BackpressureAtBound(t *testing.T) {
	b := eventbus.New()
	slow, _ := b.Subscribe("slow", eventbus.Options{Capacity: 4})
	fast, _ := b.Subscribe("fast", eventbus.Options{Capacity: 8})

	for i := 0; i < 4; i++ {
		if err := b.Publish(evt(domain.EventStepStarted)); err != nil {
			t.Fatalf("publish %d: %v", i, err)
		}
	}
	// slow is at its bound: the fifth publish is refused and nothing is
	// enqueued for anyone (fast must not receive a partial event).
	err := b.Publish(evt(domain.EventActionExecuted))
	var bp *eventbus.BackPressureError
	if !errors.As(err, &bp) || bp.Subscriber != "slow" || bp.Limit != 4 {
		t.Fatalf("Publish err = %v, want BackPressure naming slow/4", err)
	}
	if n := b.Pending("fast"); n != 4 {
		t.Fatalf("fast pending = %d, want 4 (no partial delivery)", n)
	}
	// Draining slow lets publishing resume with no loss or duplication.
	recv(t, slow)
	if err := b.Publish(evt(domain.EventActionExecuted)); err != nil {
		t.Fatalf("publish after drain: %v", err)
	}
	got := []domain.RunEventType{}
	for i := 0; i < 5; i++ {
		got = append(got, recv(t, fast).Type)
	}
	want := []domain.RunEventType{
		domain.EventStepStarted, domain.EventStepStarted, domain.EventStepStarted,
		domain.EventStepStarted, domain.EventActionExecuted,
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("fast[%d] = %s, want %s", i, got[i], want[i])
		}
	}
	if n := b.Pending("fast"); n != 0 {
		t.Fatalf("fast pending after drain = %d, want 0", n)
	}
}

func TestEventBus_DefaultBoundIs1024(t *testing.T) {
	if eventbus.BacklogLimit != 1024 {
		t.Fatalf("BacklogLimit = %d, want 1024", eventbus.BacklogLimit)
	}
	b := eventbus.New()
	ch, _ := b.Subscribe("s", eventbus.Options{})
	for i := 0; i < eventbus.BacklogLimit; i++ {
		if err := b.Publish(evt(domain.EventStepStarted)); err != nil {
			t.Fatalf("publish %d: %v", i, err)
		}
	}
	var bp *eventbus.BackPressureError
	if err := b.Publish(evt(domain.EventStepStarted)); !errors.As(err, &bp) || bp.Subscriber != "s" {
		t.Fatalf("publish past bound err = %v, want BackPressure", err)
	}
	if n := len(ch); n != eventbus.BacklogLimit {
		t.Fatalf("buffered = %d, want %d", n, eventbus.BacklogLimit)
	}
}

func TestEventBus_DetachIsExplicitAndNotifiesRemaining(t *testing.T) {
	b := eventbus.New()
	a, _ := b.Subscribe("a", eventbus.Options{})
	c, _ := b.Subscribe("c", eventbus.Options{})

	if err := b.Detach("a", "window closed"); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	notice := recv(t, c)
	if notice.Type != domain.EventSubscriberDetached || notice.Payload["subscriber"] != "a" || notice.Payload["reason"] != "window closed" {
		t.Fatalf("notice = %+v", notice)
	}
	// "a" channel is closed after draining.
	if _, ok := <-a; ok {
		t.Fatal("detached subscriber channel should be closed")
	}
	// Unknown subscriber is an explicit error.
	if err := b.Detach("a", "again"); !errors.Is(err, eventbus.ErrUnknownSubscriber) {
		t.Fatalf("second Detach err = %v, want ErrUnknownSubscriber", err)
	}
	if _, err := b.Subscribe("a", eventbus.Options{}); err != nil {
		t.Fatalf("re-subscribe after detach: %v", err)
	}
	// Duplicate ids are rejected.
	if _, err := b.Subscribe("a", eventbus.Options{}); !errors.Is(err, eventbus.ErrDuplicateSubscriber) {
		t.Fatalf("duplicate subscribe err = %v", err)
	}
}

func TestEventBus_DetachCompletesCurrentDelivery(t *testing.T) {
	b := eventbus.New()
	ch, _ := b.Subscribe("ui", eventbus.Options{})
	if err := b.Publish(evt(domain.EventStepStarted)); err != nil {
		t.Fatal(err)
	}
	if err := b.Detach("ui", "user closed tab"); err != nil {
		t.Fatal(err)
	}
	// The queued event is still delivered before the channel closes.
	if e := recv(t, ch); e.Type != domain.EventStepStarted {
		t.Fatalf("drained event = %s, want StepStarted", e.Type)
	}
	if _, ok := <-ch; ok {
		t.Fatal("channel should be closed after queued events drain")
	}
}

func TestEventBus_AuditProtectedWhileRunActive(t *testing.T) {
	b := eventbus.New()
	audit, _ := b.Subscribe("audit", eventbus.Options{Audit: true})
	_, _ = b.Subscribe("ui", eventbus.Options{})
	b.RunStarted()

	err := b.Detach("audit", "test")
	if !errors.Is(err, eventbus.ErrAuditProtected) {
		t.Fatalf("detach audit during run err = %v, want ErrAuditProtected", err)
	}
	// A non-audit subscriber can still be detached during a run.
	if err := b.Detach("ui", "tab closed"); err != nil {
		t.Fatalf("detach ui: %v", err)
	}
	if e := recv(t, audit); e.Type != domain.EventSubscriberDetached || e.Payload["subscriber"] != "ui" {
		t.Fatalf("audit notice = %+v", e)
	}
	// Once the run ends, audit can be detached.
	b.RunEnded()
	if err := b.Detach("audit", "shutdown"); err != nil {
		t.Fatalf("detach audit after run end: %v", err)
	}
}

func TestEventBus_SlowSubscriberSurvives(t *testing.T) {
	// Back-pressure must never implicitly detach a slow subscriber.
	b := eventbus.New()
	slow, _ := b.Subscribe("slow", eventbus.Options{Capacity: 1})
	_ = b.Publish(evt(domain.EventStepStarted))
	for i := 0; i < 3; i++ {
		var bp *eventbus.BackPressureError
		if err := b.Publish(evt(domain.EventStepStarted)); !errors.As(err, &bp) {
			t.Fatalf("publish %d err = %v, want BackPressure", i, err)
		}
	}
	if b.Pending("slow") != 1 {
		t.Fatalf("slow pending = %d, want 1", b.Pending("slow"))
	}
	if e := recv(t, slow); e.Type != domain.EventStepStarted {
		t.Fatalf("slow event = %s", e.Type)
	}
}
