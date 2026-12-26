//go:build integration

// Package integration holds one end-to-end gate per implementation phase.
// Run with: go test -race -tags=integration ./integration/...
package integration_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/store"
	"github.com/hangarbay/levo/internal/testkit"
)

type harness struct {
	clock *testkit.FakeClock
	st    *store.Store
	bus   *eventbus.Bus
	ctl   *runcontrol.Controller
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	clock := testkit.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	st, err := store.OpenWithClock(testkit.TempSQLitePath(t), clock)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &harness{clock: clock, st: st, bus: eventbus.New(), ctl: runcontrol.New(clock)}
}

type recordingLoop struct {
	mu   sync.Mutex
	cmds []domain.RunCommand
	ids  []domain.RunId
}

func (l *recordingLoop) Deliver(_ context.Context, runID domain.RunId, cmd domain.RunCommand) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cmds = append(l.cmds, cmd)
	l.ids = append(l.ids, runID)
	return nil
}

func (l *recordingLoop) kinds() []domain.RunCommandKind {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]domain.RunCommandKind, len(l.cmds))
	for i, c := range l.cmds {
		out[i] = c.Kind
	}
	return out
}

func startCommand(goal string, zone domain.PrivacyZone, task *domain.TaskId) domain.RunCommand {
	budget := domain.RunBudget{MaxSteps: 3, WallClockSeconds: 60, CostMilli: 100, MaxRetries: 1}
	return domain.RunCommand{Kind: domain.CommandStart, TaskID: task, Goal: &goal, PrivacyZone: &zone, Budget: &budget}
}

func localZone() domain.PrivacyZone {
	return domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}
}

func cloudZone(providers ...domain.ProviderId) domain.PrivacyZone {
	return domain.PrivacyZone{Mode: domain.PrivacyCloudOptIn, AllowedProviders: providers}
}

func ptr[T any](v T) *T { return &v }
