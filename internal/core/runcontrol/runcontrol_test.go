package runcontrol_test

import (
	"errors"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/testkit"
)

const runA domain.RunId = "run-a"

func newCtl() (*runcontrol.Controller, *testkit.FakeClock) {
	start := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	clock := testkit.NewFakeClock(start)
	return runcontrol.New(clock), clock
}

func defaultBudget() domain.RunBudget {
	return domain.RunBudget{MaxSteps: 2, WallClockSeconds: 60, CostMilli: 100, MaxRetries: 1}
}

func mustStart(t *testing.T, c *runcontrol.Controller, b domain.RunBudget) {
	t.Helper()
	if _, err := c.Start(runA, b); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

func TestRunControl_BudgetHitNamesMaxStepsAndStaysPausedWithoutAdjustment(t *testing.T) {
	c, _ := newCtl()
	mustStart(t, c, defaultBudget())
	for i := 0; i < 2; i++ {
		if st, err := c.OnStep(runA, domain.Usage{}); err != nil || st != domain.RunStateRunning {
			t.Fatalf("step %d: state=%s err=%v", i+1, st, err)
		}
	}
	st, err := c.OnStep(runA, domain.Usage{})
	if err != nil || st != domain.RunStateBudgetPaused {
		t.Fatalf("third step: state=%s err=%v, want BudgetPaused", st, err)
	}
	if limit, _ := c.ExceededLimit(runA); limit != runcontrol.LimitMaxSteps {
		t.Fatalf("exceeded = %q, want %q", limit, runcontrol.LimitMaxSteps)
	}
	// Resume without adjustment: stays paused, explicit error.
	if st, err := c.Resume(runA, nil); !errors.Is(err, runcontrol.ErrAdjustmentRequired) || st != domain.RunStateBudgetPaused {
		t.Fatalf("Resume(nil) = %s, %v; want BudgetPaused, ErrAdjustmentRequired", st, err)
	}
	// Adjusting a different limit does not help.
	other := int64(120)
	if st, err := c.Resume(runA, &domain.BudgetAdjustment{WallClockSeconds: &other}); !errors.Is(err, runcontrol.ErrAdjustmentRequired) || st != domain.RunStateBudgetPaused {
		t.Fatalf("Resume(wrong limit) = %s, %v", st, err)
	}
	// Adjusting max_steps below the steps already taken does not help.
	tooSmall := 2
	if st, err := c.Resume(runA, &domain.BudgetAdjustment{Steps: &tooSmall}); !errors.Is(err, runcontrol.ErrAdjustmentRequired) || st != domain.RunStateBudgetPaused {
		t.Fatalf("Resume(too small) = %s, %v", st, err)
	}
	// Extending the specific limit that was hit resumes.
	enough := 5
	st, err = c.Resume(runA, &domain.BudgetAdjustment{Steps: &enough})
	if err != nil || st != domain.RunStateRunning {
		t.Fatalf("Resume(steps=5) = %s, %v; want Running", st, err)
	}
	b, _ := c.Budget(runA)
	if b.MaxSteps != 5 {
		t.Fatalf("MaxSteps = %d, want 5", b.MaxSteps)
	}
	// No automatic resume on pause: injecting another step past the new limit
	// pauses again.
	for i := 0; i < 2; i++ {
		if _, err := c.OnStep(runA, domain.Usage{}); err != nil {
			t.Fatalf("step after resume: %v", err)
		}
	}
	if st, _ := c.OnStep(runA, domain.Usage{}); st != domain.RunStateBudgetPaused {
		t.Fatalf("state after exceeding new budget = %s, want BudgetPaused", st)
	}
}

func TestRunControl_WallClockCostAndRetryLimits(t *testing.T) {
	t.Run("wall clock", func(t *testing.T) {
		c, clock := newCtl()
		mustStart(t, c, domain.RunBudget{MaxSteps: 10, WallClockSeconds: 30, CostMilli: 1000})
		clock.Advance(31 * time.Second)
		st, _ := c.OnStep(runA, domain.Usage{})
		if st != domain.RunStateBudgetPaused {
			t.Fatalf("state = %s, want BudgetPaused", st)
		}
		if limit, _ := c.ExceededLimit(runA); limit != runcontrol.LimitWallClockSeconds {
			t.Fatalf("exceeded = %q", limit)
		}
		ext := int64(60)
		if st, err := c.Resume(runA, &domain.BudgetAdjustment{WallClockSeconds: &ext}); err != nil || st != domain.RunStateRunning {
			t.Fatalf("Resume(wall=60) = %s, %v", st, err)
		}
	})
	t.Run("cost", func(t *testing.T) {
		c, _ := newCtl()
		mustStart(t, c, domain.RunBudget{MaxSteps: 10, WallClockSeconds: 60, CostMilli: 50})
		st, _ := c.OnStep(runA, domain.Usage{CostMilli: 51})
		if st != domain.RunStateBudgetPaused {
			t.Fatalf("state = %s, want BudgetPaused", st)
		}
		if limit, _ := c.ExceededLimit(runA); limit != runcontrol.LimitCostMilli {
			t.Fatalf("exceeded = %q", limit)
		}
		below := int64(50)
		if _, err := c.Resume(runA, &domain.BudgetAdjustment{CostMilli: &below}); !errors.Is(err, runcontrol.ErrAdjustmentRequired) {
			t.Fatalf("Resume(below cost) err = %v, want ErrAdjustmentRequired", err)
		}
		above := int64(100)
		if st, err := c.Resume(runA, &domain.BudgetAdjustment{CostMilli: &above}); err != nil || st != domain.RunStateRunning {
			t.Fatalf("Resume(cost=100) = %s, %v", st, err)
		}
	})
	t.Run("retries", func(t *testing.T) {
		c, _ := newCtl()
		mustStart(t, c, defaultBudget())
		if st, _ := c.OnRetry(runA); st != domain.RunStateRunning {
			t.Fatalf("after 1 retry state = %s, want Running (max 1)", st)
		}
		st, _ := c.OnRetry(runA)
		if st != domain.RunStateBudgetPaused {
			t.Fatalf("after 2 retries state = %s, want BudgetPaused", st)
		}
		if limit, _ := c.ExceededLimit(runA); limit != runcontrol.LimitMaxRetries {
			t.Fatalf("exceeded = %q", limit)
		}
	})
}

func TestRunControl_ReviewTimeoutNeverResumesByItself(t *testing.T) {
	c, clock := newCtl()
	mustStart(t, c, defaultBudget())
	if st, err := c.OnPause(runA, domain.PauseAwaitingReview); err != nil || st != domain.RunStateAwaitingReview {
		t.Fatalf("OnPause = %s, %v", st, err)
	}
	// Time passes (a review timeout happens in the surface). Nothing in
	// run-control resumes the run on its own.
	clock.Advance(10 * time.Minute)
	if st, _ := c.State(runA); st != domain.RunStateAwaitingReview {
		t.Fatalf("after timeout state = %s, want AwaitingReview", st)
	}
	reason, _ := c.PauseReason(runA)
	if reason == nil || *reason != domain.PauseAwaitingReview {
		t.Fatalf("pause reason = %v, want AwaitingReview", reason)
	}
	// Only an explicit Resume call (the user's decision) moves it.
	if st, err := c.Resume(runA, nil); err != nil || st != domain.RunStateRunning {
		t.Fatalf("explicit Resume = %s, %v; want Running", st, err)
	}
}

func TestRunControl_BackPressurePauseResumesOnExplicitDecision(t *testing.T) {
	c, _ := newCtl()
	mustStart(t, c, defaultBudget())
	st, err := c.OnPause(runA, domain.PauseBackPressure)
	if err != nil || st != domain.RunStateNeedsReview {
		t.Fatalf("OnPause(BackPressure) = %s, %v; want NeedsReview", st, err)
	}
	reason, _ := c.PauseReason(runA)
	if reason == nil || *reason != domain.PauseBackPressure {
		t.Fatalf("pause reason = %v, want BackPressure", reason)
	}
	// No budget adjustment is involved: explicit resume succeeds with nil.
	if st, err := c.Resume(runA, nil); err != nil || st != domain.RunStateRunning {
		t.Fatalf("Resume = %s, %v; want Running", st, err)
	}
}

func TestRunControl_NeedsReviewAndClosedRuns(t *testing.T) {
	c, _ := newCtl()
	mustStart(t, c, defaultBudget())
	if st, _ := c.OnPause(runA, domain.PauseNeedsReview); st != domain.RunStateNeedsReview {
		t.Fatalf("OnPause(NeedsReview) = %s", st)
	}
	if st, err := c.Resume(runA, nil); err != nil || st != domain.RunStateRunning {
		t.Fatalf("Resume from NeedsReview = %s, %v", st, err)
	}
	if st, err := c.Cancel(runA); err != nil || st != domain.RunStateCancelled {
		t.Fatalf("Cancel = %s, %v", st, err)
	}
	if _, err := c.Resume(runA, nil); !errors.Is(err, runcontrol.ErrRunClosed) {
		t.Fatalf("Resume closed err = %v, want ErrRunClosed", err)
	}
	if _, err := c.OnStep(runA, domain.Usage{}); !errors.Is(err, runcontrol.ErrNotRunning) {
		t.Fatalf("OnStep closed err = %v, want ErrNotRunning", err)
	}
	if _, err := c.OnPause(runA, domain.PauseNeedsReview); !errors.Is(err, runcontrol.ErrRunClosed) {
		t.Fatalf("OnPause closed err = %v, want ErrRunClosed", err)
	}
}

func TestRunControl_Errors(t *testing.T) {
	c, _ := newCtl()
	if _, err := c.OnStep("nope", domain.Usage{}); !errors.Is(err, runcontrol.ErrUnknownRun) {
		t.Fatalf("unknown run err = %v", err)
	}
	if _, err := c.Start(runA, domain.RunBudget{}); !errors.Is(err, runcontrol.ErrInvalidBudget) {
		t.Fatalf("invalid budget err = %v", err)
	}
	mustStart(t, c, defaultBudget())
	if _, err := c.Start(runA, defaultBudget()); !errors.Is(err, runcontrol.ErrRunExists) {
		t.Fatalf("duplicate start err = %v", err)
	}
	if _, err := c.Resume(runA, nil); !errors.Is(err, runcontrol.ErrNotPaused) {
		t.Fatalf("resume running err = %v", err)
	}
}
