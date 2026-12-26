// Package eventbus implements the contract in ascii/core/event-bus.ascii:
// ordered, exactly-once in-process fan-out with a per-subscriber backlog bound
// (1024 events by default), synchronous back-pressure, and explicit detach.
package eventbus

import (
	"errors"
	"fmt"
	"sync"

	"github.com/hangarbay/levo/internal/domain"
)

// BacklogLimit is SUBSCRIBER_BACKLOG_LIMIT from the contract: the default and
// maximum pending-event count for a subscriber before publish returns
// BackPressure.
const BacklogLimit = 1024

var (
	// ErrUnknownSubscriber is returned when detaching an id that is not subscribed.
	ErrUnknownSubscriber = errors.New("eventbus: unknown subscriber")
	// ErrDuplicateSubscriber is returned when subscribing with an id already in use.
	ErrDuplicateSubscriber = errors.New("eventbus: duplicate subscriber id")
	// ErrAuditProtected is returned when detaching the audit subscriber while
	// any run is active.
	ErrAuditProtected = errors.New("eventbus: audit subscriber cannot be detached while a run is active")
)

// BackPressureError is returned by Publish when at least one subscriber has
// reached its backlog bound. Nothing is enqueued for anyone in that case.
type BackPressureError struct {
	Subscriber string
	Limit      int
}

func (e *BackPressureError) Error() string {
	return fmt.Sprintf("eventbus: back-pressure: subscriber %q has %d pending events", e.Subscriber, e.Limit)
}

// Options configures a subscription.
type Options struct {
	// Capacity overrides the subscriber backlog bound. Zero means
	// BacklogLimit. Values above BacklogLimit are clamped to BacklogLimit.
	Capacity int
	// Audit marks the subscriber as an audit consumer, which cannot be
	// detached while any run is active.
	Audit bool
}

type subscriber struct {
	id    string
	audit bool
	ch    chan domain.RunEvent
}

// Bus is an in-process ordered event bus. It is safe for concurrent use.
type Bus struct {
	mu         sync.Mutex
	subs       map[string]*subscriber
	order      []string
	activeRuns int
}

// New returns an empty bus.
func New() *Bus {
	return &Bus{subs: make(map[string]*subscriber)}
}

// Subscribe registers a subscriber and returns its receive-only channel. The
// channel is closed on Detach after any queued events are drained.
func (b *Bus) Subscribe(id string, opts Options) (<-chan domain.RunEvent, error) {
	if id == "" {
		return nil, errors.New("eventbus: empty subscriber id")
	}
	cap := opts.Capacity
	if cap <= 0 || cap > BacklogLimit {
		cap = BacklogLimit
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.subs[id]; exists {
		return nil, ErrDuplicateSubscriber
	}
	s := &subscriber{id: id, audit: opts.Audit, ch: make(chan domain.RunEvent, cap)}
	b.subs[id] = s
	b.order = append(b.order, id)
	return s.ch, nil
}

// Publish delivers evt to every live subscriber exactly once, in subscribe
// order. It is all-or-nothing: if any subscriber is at its backlog bound,
// Publish enqueues nothing and returns *BackPressureError naming that
// subscriber. Events are never dropped, reordered, or duplicated.
func (b *Bus) Publish(evt domain.RunEvent) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range b.order {
		s := b.subs[id]
		if len(s.ch) >= cap(s.ch) {
			return &BackPressureError{Subscriber: id, Limit: cap(s.ch)}
		}
	}
	for _, id := range b.order {
		b.subs[id].ch <- evt
	}
	return nil
}

// RunStarted marks a run as active; the audit subscriber becomes protected
// from Detach until a matching RunEnded.
func (b *Bus) RunStarted() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.activeRuns++
}

// RunEnded clears one active run.
func (b *Bus) RunEnded() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.activeRuns > 0 {
		b.activeRuns--
	}
}

// Detach removes a subscriber explicitly. Events already queued for it stay
// readable (the channel closes after they drain). A final SubscriberDetached
// notice is delivered to the remaining subscribers. Slowness alone never
// detaches a subscriber; the audit subscriber cannot be detached while a run
// is active.
func (b *Bus) Detach(id, reason string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.subs[id]
	if !ok {
		return ErrUnknownSubscriber
	}
	if s.audit && b.activeRuns > 0 {
		return ErrAuditProtected
	}
	delete(b.subs, id)
	for i, oid := range b.order {
		if oid == id {
			b.order = append(b.order[:i], b.order[i+1:]...)
			break
		}
	}
	close(s.ch)

	notice := domain.RunEvent{
		Type:    domain.EventSubscriberDetached,
		Payload: map[string]string{"subscriber": id, "reason": reason},
	}
	for _, oid := range b.order {
		if os := b.subs[oid]; len(os.ch) >= cap(os.ch) {
			return &BackPressureError{Subscriber: oid, Limit: cap(os.ch)}
		}
	}
	for _, oid := range b.order {
		b.subs[oid].ch <- notice
	}
	return nil
}

// Pending reports the current backlog for a subscriber, or -1 if it is not
// subscribed.
func (b *Bus) Pending(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.subs[id]
	if !ok {
		return -1
	}
	return len(s.ch)
}
