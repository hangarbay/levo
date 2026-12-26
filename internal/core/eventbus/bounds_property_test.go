package eventbus_test

import (
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"testing"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/domain"
)

// TestBus_BoundsProperty randomizes subscribe/publish/drain/detach sequences
// and checks the contract invariants on every step: pending never exceeds the
// bound, BackPressure is all-or-nothing (no subscriber gets an event that
// others missed), delivery is ordered and duplicate-free, and the audit
// subscriber cannot be detached while a run is active.
func TestBus_BoundsProperty(t *testing.T) {
	const steps = 400
	for seed := int64(1); seed <= 3; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			bus := eventbus.New()

			type sub struct {
				id    string
				audit bool
				cap   int
				ch    <-chan domain.RunEvent
				want  []int // sequence ids still expected on the channel
				live  bool
			}
			var subs []*sub
			activeRuns := 0
			nextEvt := 0
			nextSub := 0

			byID := func(id string) *sub {
				for _, s := range subs {
					if s.id == id {
						return s
					}
				}
				return nil
			}
			// take reads one event; detach notices are skipped. It returns
			// false only when the channel is currently empty.
			take := func(s *sub) bool {
				for {
					select {
					case got, ok := <-s.ch:
						if !ok {
							t.Fatalf("subscriber %s channel closed unexpectedly", s.id)
						}
						if got.Type == domain.EventSubscriberDetached {
							continue
						}
						if len(s.want) == 0 {
							t.Fatalf("subscriber %s got unsolicited event %+v", s.id, got)
						}
						if got.Payload["seq"] != strconv.Itoa(s.want[0]) {
							t.Fatalf("subscriber %s got seq %q, want %d", s.id, got.Payload["seq"], s.want[0])
						}
						s.want = s.want[1:]
						return true
					default:
						return false
					}
				}
			}

			for step := 0; step < steps; step++ {
				switch op := rng.Intn(10); {
				case op < 3: // publish
					nextEvt++
					id := nextEvt
					evt := domain.RunEvent{Type: domain.EventTaskStarted, Payload: map[string]string{"seq": strconv.Itoa(id)}}
					err := bus.Publish(evt)
					if err == nil {
						// All-or-nothing: every live subscriber will see it.
						for _, s := range subs {
							if s.live {
								s.want = append(s.want, id)
							}
						}
					} else {
						var bp *eventbus.BackPressureError
						if !errors.As(err, &bp) {
							t.Fatalf("step %d: publish err = %v, want BackPressure", step, err)
						}
						named := byID(bp.Subscriber)
						if named == nil || !named.live || bus.Pending(named.id) != named.cap {
							t.Fatalf("step %d: back-pressure names %q but it is not full", step, bp.Subscriber)
						}
					}
				case op < 5: // drain a live subscriber
					var live []*sub
					for _, s := range subs {
						if s.live {
							live = append(live, s)
						}
					}
					if len(live) > 0 {
						s := live[rng.Intn(len(live))]
						for i := 0; i < 1+rng.Intn(3) && take(s); i++ {
						}
					}
				case op == 5: // subscribe
					nextSub++
					id := fmt.Sprintf("sub-%d", nextSub)
					capacity := 1 + rng.Intn(8)
					if rng.Intn(4) == 0 {
						capacity = 0 // default bound
					}
					audit := rng.Intn(5) == 0
					ch, err := bus.Subscribe(id, eventbus.Options{Capacity: capacity, Audit: audit})
					if err != nil {
						t.Fatalf("step %d: subscribe: %v", step, err)
					}
					c := capacity
					if c <= 0 {
						c = eventbus.BacklogLimit
					}
					subs = append(subs, &sub{id: id, audit: audit, cap: c, ch: ch, live: true})
				case op == 6: // detach a live subscriber
					var live []*sub
					for _, s := range subs {
						if s.live {
							live = append(live, s)
						}
					}
					if len(live) > 0 {
						s := live[rng.Intn(len(live))]
						err := bus.Detach(s.id, "test")
						if s.audit && activeRuns > 0 {
							if !errors.Is(err, eventbus.ErrAuditProtected) {
								t.Fatalf("step %d: audit detach during run err = %v, want ErrAuditProtected", step, err)
							}
							continue
						}
						if err != nil {
							var bp *eventbus.BackPressureError
							if !errors.As(err, &bp) {
								t.Fatalf("step %d: detach: %v", step, err)
							}
						}
						s.live = false
					}
				case op == 7: // run start/end toggles
					if activeRuns == 0 || rng.Intn(2) == 0 {
						bus.RunStarted()
						activeRuns++
					} else {
						bus.RunEnded()
						activeRuns--
					}
				case op == 8: // duplicate subscribe on a live id is refused
					var live []*sub
					for _, s := range subs {
						if s.live {
							live = append(live, s)
						}
					}
					if len(live) > 0 {
						s := live[rng.Intn(len(live))]
						if _, err := bus.Subscribe(s.id, eventbus.Options{}); !errors.Is(err, eventbus.ErrDuplicateSubscriber) {
							t.Fatalf("step %d: duplicate subscribe err = %v", step, err)
						}
					}
				default: // unknown detach is refused
					if err := bus.Detach("ghost", "x"); !errors.Is(err, eventbus.ErrUnknownSubscriber) {
						t.Fatalf("step %d: unknown detach err = %v", step, err)
					}
				}

				// Pending must never exceed the bound.
				for _, s := range subs {
					if !s.live {
						continue
					}
					p := bus.Pending(s.id)
					if p < 0 || p > s.cap {
						t.Fatalf("step %d: subscriber %s pending = %d, bound %d", step, s.id, p, s.cap)
					}
				}
			}

			// Drain everything left; each live subscriber must see its exact
			// ordered sequence and then no more real events.
			for _, s := range subs {
				if !s.live {
					continue
				}
				for take(s) {
				}
				if len(s.want) != 0 {
					t.Fatalf("subscriber %s still expects %v", s.id, s.want)
				}
			}
		})
	}
}
