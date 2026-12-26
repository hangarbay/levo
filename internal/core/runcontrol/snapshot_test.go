package runcontrol_test

import (
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/testkit"
)

// TestController_Snapshot covers the surface-facing snapshot: state, budget,
// usage, and elapsed time render the budget line.
func TestController_Snapshot(t *testing.T) {
	clock := testkit.NewFakeClock(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	c := runcontrol.New(clock)
	id := domain.RunId("run-snap")
	budget := domain.RunBudget{MaxSteps: 5, WallClockSeconds: 600, CostMilli: 100, MaxRetries: 1}
	if _, err := c.Start(id, budget); err != nil {
		t.Fatal(err)
	}
	if _, err := c.OnStep(id, domain.Usage{CostMilli: 12}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(30 * time.Second)
	snap, err := c.Snapshot(id)
	if err != nil {
		t.Fatal(err)
	}
	if snap.State != domain.RunStateRunning || snap.Steps != 1 || snap.Usage.CostMilli != 12 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.ElapsedSeconds != 30 || snap.ExceededLimit != "" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.Budget != budget {
		t.Fatalf("budget = %+v, want %+v", snap.Budget, budget)
	}
	if _, err := c.OnStep(id, domain.Usage{CostMilli: 200}); err != nil {
		t.Fatal(err)
	}
	snap, err = c.Snapshot(id)
	if err != nil {
		t.Fatal(err)
	}
	if snap.State != domain.RunStateBudgetPaused || snap.ExceededLimit != runcontrol.LimitCostMilli {
		t.Fatalf("snapshot after over-budget = %+v", snap)
	}
	if snap.Reason == nil || *snap.Reason != domain.PauseBudgetHit {
		t.Fatalf("reason = %+v", snap.Reason)
	}
	if _, err := c.Snapshot("ghost"); err == nil {
		t.Fatal("unknown run accepted")
	}
}
