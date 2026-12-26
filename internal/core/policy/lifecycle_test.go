package policy_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/policy"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/store"
	"github.com/hangarbay/levo/internal/testkit"
)

// TestPolicy_TokenLifecycleProperty is the randomized lifecycle check:
// a scripted sequence of issue/expiry/consume/renew transitions must keep the
// token state machine consistent (single use, no resurrection, expiry sticky).
func TestPolicy_TokenLifecycleProperty(t *testing.T) {
	const iterations = 300
	for seed := int64(1); seed <= 3; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			ctx := context.Background()
			clock := testkit.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
			st, err := store.OpenWithClock(testkit.TempSQLitePath(t), clock)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			p := policy.New(st, nil, clock)
			rng := rand.New(rand.NewSource(seed))
			o := domain.Observation{CapturedAt: clock.Unix(), ScreenDigest: "s", AXDigest: "a"}
			curObs := o
			action := domain.Action{ActionID: "s1", Kind: domain.KindType, Class: domain.ClassEdit,
				Target: domain.ActionTarget{App: "Numbers"}, ProposedContent: ptr("x")}

			h, err := p.Issue(ctx, "run-1", action, o)
			if err != nil {
				t.Fatal(err)
			}
			expect := domain.ApprovalPending
			for i := 0; i < iterations; i++ {
				switch rng.Intn(6) {
				case 0: // advance time
					clock.Advance(time.Duration(30+rng.Intn(200)) * time.Second)
				case 1: // check
					st, err := p.TokenState(ctx, h)
					if err != nil {
						t.Fatalf("step %d: %v", i, err)
					}
					if st != expect && !(expect == domain.ApprovalPending && st == domain.ApprovalExpired) {
						t.Fatalf("step %d: state %s, want %s", i, st, expect)
					}
				case 2: // consume with the observation the current handle is bound to
					_, cerr := p.Consume(ctx, h, curObs)
					if expect == domain.ApprovalPending {
						if errors.Is(cerr, policy.ErrTokenExpired) {
							expect = domain.ApprovalExpired
						} else if cerr != nil {
							t.Fatalf("step %d: consume while valid: %v", i, cerr)
						} else {
							expect = domain.ApprovalConsumed
						}
					} else if cerr == nil {
						t.Fatalf("step %d: consume succeeded in state %s", i, expect)
					}
				case 3: // invalidate
					if expect == domain.ApprovalPending {
						if err := p.Invalidate(ctx, h, "test"); err != nil {
							t.Fatalf("step %d: %v", i, err)
						}
						expect = domain.ApprovalInvalidated
					}
				case 4: // renew via Approve (only meaningful while not consumed)
					if expect == domain.ApprovalPending || expect == domain.ApprovalExpired || expect == domain.ApprovalInvalidated {
						fresh := domain.Observation{CapturedAt: clock.Unix(), ScreenDigest: "sf", AXDigest: "af"}
						nt, rerr := p.Renew(ctx, h, action, fresh, domain.ReviewDecision{Kind: domain.ReviewApprove, TokenID: h})
						if rerr != nil && !errors.Is(rerr, policy.ErrStaleObservation) {
							t.Fatalf("step %d: renew: %v", i, rerr)
						}
						if rerr == nil {
							if nt == nil || nt.TokenID == h {
								t.Fatalf("step %d: renew must issue a new handle", i)
							}
							h = nt.TokenID
							curObs = fresh
							expect = domain.ApprovalPending
						}
					}
				case 5: // handoff (idempotent)
					if err := p.Handoff(ctx, h, "test"); err != nil {
						t.Fatalf("step %d: handoff: %v", i, err)
					}
					if expect == domain.ApprovalPending {
						expect = domain.ApprovalInvalidated
					}
				}
				// Invariant: once Consumed, always Consumed; once Invalidated,
				// never Pending again.
				st, _ := p.TokenState(ctx, h)
				if (expect == domain.ApprovalConsumed && st != domain.ApprovalConsumed) ||
					(expect == domain.ApprovalExpired && st != domain.ApprovalExpired) ||
					(expect == domain.ApprovalInvalidated && st == domain.ApprovalPending) {
					t.Fatalf("step %d: state %s disagrees with expected %s", i, st, expect)
				}
			}
		})
	}
}
