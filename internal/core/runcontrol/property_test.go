package runcontrol_test

import (
	"errors"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/testkit"
)

type runModel struct {
	state    domain.RunState
	exceeded string
	steps    int
	retries  int
	cost     int64
}

// TestController_StateMachineProperty randomizes step/pause/resume/cancel
// sequences against a mirror model and checks the run-control invariants on
// every step: illegal transitions are refused without changing state, budget
// pauses name the specific exceeded limit, resume requires an adjustment
// covering exactly that limit, and closed runs are terminal.
func TestController_StateMachineProperty(t *testing.T) {
	const steps = 300
	for seed := int64(1); seed <= 3; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			base := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
			clock := testkit.NewFakeClock(base)
			c := runcontrol.New(clock)

			id := domain.RunId("run-1")
			budget := domain.RunBudget{
				MaxSteps:         int(1 + seed),
				WallClockSeconds: 120 + int64(seed)*60,
				CostMilli:        60,
				MaxRetries:       1,
			}
			var m runModel
			m.state = domain.RunStateRunning

			// evaluate mirrors the contract: steps, then wall clock, then cost.
			evaluate := func() {
				switch {
				case m.steps > budget.MaxSteps:
					m.state, m.exceeded = domain.RunStateBudgetPaused, runcontrol.LimitMaxSteps
				case clock.Now().Sub(base).Seconds() > float64(budget.WallClockSeconds):
					m.state, m.exceeded = domain.RunStateBudgetPaused, runcontrol.LimitWallClockSeconds
				case budget.CostMilli > 0 && m.cost > budget.CostMilli:
					m.state, m.exceeded = domain.RunStateBudgetPaused, runcontrol.LimitCostMilli
				}
			}
			closed := func() bool {
				return m.state == domain.RunStateEnded || m.state == domain.RunStateCancelled
			}
			check := func(where string) {
				st, err := c.State(id)
				if err != nil {
					t.Fatalf("%s: State: %v", where, err)
				}
				if st != m.state {
					t.Fatalf("%s: state %s, want %s", where, st, m.state)
				}
				limit, err := c.ExceededLimit(id)
				if err != nil {
					t.Fatalf("%s: ExceededLimit: %v", where, err)
				}
				if limit != m.exceeded {
					t.Fatalf("%s: exceeded limit %q, want %q", where, limit, m.exceeded)
				}
			}

			if st, err := c.Start(id, budget); err != nil || st != domain.RunStateRunning {
				t.Fatalf("Start = %s, %v", st, err)
			}
			rng := rand.New(rand.NewSource(seed))
			for i := 0; i < steps; i++ {
				op := rng.Intn(8)
				switch op {
				case 0: // advance time
					clock.Advance(time.Duration(30+rng.Intn(120)) * time.Second)
				case 1: // OnStep
					u := domain.Usage{CostMilli: int64(rng.Intn(25))}
					st, err := c.OnStep(id, u)
					if closed() || m.state != domain.RunStateRunning {
						if !errors.Is(err, runcontrol.ErrNotRunning) {
							t.Fatalf("step %d: OnStep in %s err = %v, want ErrNotRunning", i, m.state, err)
						}
						_ = st
					} else {
						if err != nil {
							t.Fatalf("step %d: OnStep: %v", i, err)
						}
						m.steps++
						m.cost += u.CostMilli
						evaluate()
					}
				case 2: // OnRetry
					st, err := c.OnRetry(id)
					if closed() || m.state != domain.RunStateRunning {
						if !errors.Is(err, runcontrol.ErrNotRunning) {
							t.Fatalf("step %d: OnRetry in %s err = %v, want ErrNotRunning", i, m.state, err)
						}
						_ = st
					} else {
						if err != nil {
							t.Fatalf("step %d: OnRetry: %v", i, err)
						}
						m.retries++
						if m.retries > budget.MaxRetries {
							m.state, m.exceeded = domain.RunStateBudgetPaused, runcontrol.LimitMaxRetries
						} else {
							evaluate()
						}
					}
				case 3: // OnPause with a known or unknown reason
					reason := domain.PauseReason("Bogus")
					switch rng.Intn(4) {
					case 0:
						reason = domain.PauseAwaitingReview
					case 1:
						reason = domain.PauseBudgetHit
					case 2:
						reason = domain.PauseNeedsReview
					}
					st, err := c.OnPause(id, reason)
					if closed() {
						if !errors.Is(err, runcontrol.ErrRunClosed) {
							t.Fatalf("step %d: OnPause closed err = %v, want ErrRunClosed", i, err)
						}
						break
					}
					if reason == "Bogus" {
						if err == nil {
							t.Fatalf("step %d: unknown pause reason accepted", i)
						}
						break
					}
					if err != nil {
						t.Fatalf("step %d: OnPause: %v", i, err)
					}
					switch reason {
					case domain.PauseAwaitingReview:
						m.state = domain.RunStateAwaitingReview
					case domain.PauseBudgetHit:
						m.state = domain.RunStateBudgetPaused
						if m.exceeded == "" {
							m.exceeded = "manual"
						}
					default:
						m.state = domain.RunStateNeedsReview
					}
					if st != m.state {
						t.Fatalf("step %d: OnPause = %s, want %s", i, st, m.state)
					}
				case 4, 5: // Resume, sometimes with an adjustment
					var adj *domain.BudgetAdjustment
					if m.state == domain.RunStateBudgetPaused && m.exceeded != "manual" && rng.Intn(2) == 0 {
						adj = &domain.BudgetAdjustment{}
						elapsed := int64(clock.Now().Sub(base).Seconds())
						switch m.exceeded {
						case runcontrol.LimitMaxSteps:
							s := budget.MaxSteps
							if rng.Intn(2) == 0 {
								s = m.steps
							}
							adj.Steps = &s
						case runcontrol.LimitWallClockSeconds:
							s := budget.WallClockSeconds
							if rng.Intn(2) == 0 {
								s = elapsed
							}
							adj.WallClockSeconds = &s
						case runcontrol.LimitCostMilli:
							s := budget.CostMilli
							if rng.Intn(2) == 0 {
								s = m.cost
							}
							adj.CostMilli = &s
						case runcontrol.LimitMaxRetries:
							s := budget.MaxRetries
							if rng.Intn(2) == 0 {
								s = m.retries
							}
							adj.MaxRetries = &s
						}
					}
					st, err := c.Resume(id, adj)
					if closed() {
						if !errors.Is(err, runcontrol.ErrRunClosed) {
							t.Fatalf("step %d: Resume closed err = %v, want ErrRunClosed", i, err)
						}
						break
					}
					switch m.state {
					case domain.RunStateRunning:
						if !errors.Is(err, runcontrol.ErrNotPaused) {
							t.Fatalf("step %d: Resume Running err = %v, want ErrNotPaused", i, err)
						}
					case domain.RunStateBudgetPaused:
						coversIt := adj != nil && m.exceeded != "manual" &&
							covers(m.exceeded, adj, m, budget, clock.Now().Sub(base))
						if !coversIt {
							if !errors.Is(err, runcontrol.ErrAdjustmentRequired) {
								t.Fatalf("step %d: Resume BudgetPaused(%s, adj=%v) err = %v, want ErrAdjustmentRequired", i, m.exceeded, adj, err)
							}
						} else {
							if err != nil {
								t.Fatalf("step %d: Resume with covering adjustment: %v", i, err)
							}
							m.state, m.exceeded = domain.RunStateRunning, ""
						}
					default: // AwaitingReview, NeedsReview
						if err != nil {
							t.Fatalf("step %d: Resume %s: %v", i, m.state, err)
						}
						m.state, m.exceeded = domain.RunStateRunning, ""
					}
					if st != m.state {
						t.Fatalf("step %d: Resume = %s, want %s", i, st, m.state)
					}
				case 6: // Cancel
					st, err := c.Cancel(id)
					if closed() {
						if !errors.Is(err, runcontrol.ErrRunClosed) {
							t.Fatalf("step %d: Cancel closed err = %v", i, err)
						}
					} else {
						if err != nil {
							t.Fatalf("step %d: Cancel: %v", i, err)
						}
						m.state, m.exceeded = domain.RunStateCancelled, ""
					}
					if st != m.state {
						t.Fatalf("step %d: Cancel = %s, want %s", i, st, m.state)
					}
				default: // End
					st, err := c.End(id)
					if closed() {
						if !errors.Is(err, runcontrol.ErrRunClosed) {
							t.Fatalf("step %d: End closed err = %v", i, err)
						}
					} else {
						if err != nil {
							t.Fatalf("step %d: End: %v", i, err)
						}
						m.state, m.exceeded = domain.RunStateEnded, ""
					}
					if st != m.state {
						t.Fatalf("step %d: End = %s, want %s", i, st, m.state)
					}
				}
				check(fmt.Sprintf("step %d after op %d", i, op))
			}
		})
	}
}

// covers mirrors the contract's adjustment rule for the exceeded limit.
func covers(exceeded string, adj *domain.BudgetAdjustment, m runModel, b domain.RunBudget, elapsed time.Duration) bool {
	switch exceeded {
	case runcontrol.LimitMaxSteps:
		return adj.Steps != nil && *adj.Steps >= m.steps && *adj.Steps > b.MaxSteps
	case runcontrol.LimitWallClockSeconds:
		return adj.WallClockSeconds != nil && *adj.WallClockSeconds >= int64(elapsed.Seconds()) && *adj.WallClockSeconds > b.WallClockSeconds
	case runcontrol.LimitCostMilli:
		return adj.CostMilli != nil && *adj.CostMilli >= m.cost && *adj.CostMilli > b.CostMilli
	case runcontrol.LimitMaxRetries:
		return adj.MaxRetries != nil && *adj.MaxRetries >= m.retries && *adj.MaxRetries > b.MaxRetries
	}
	return false
}
