package testkit_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/testkit"
)

func TestFakeClock(t *testing.T) {
	start := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	c := testkit.NewFakeClock(start)
	if c.Unix() != start.Unix() {
		t.Fatalf("Unix() = %d, want %d", c.Unix(), start.Unix())
	}
	c.Advance(90 * time.Second)
	if got, want := c.Unix(), start.Unix()+90; got != want {
		t.Fatalf("after Advance Unix() = %d, want %d", got, want)
	}
}

func TestFakeObservationSource(t *testing.T) {
	src := testkit.NewFakeObservationSource()
	first := domain.Observation{CapturedAt: 1, ScreenDigest: "s1", AXDigest: "a1"}
	src.Push(first)
	src.PushError(errors.New("capture failed"))

	got, err := src.Observe(context.Background(), nil)
	if err != nil || got != first {
		t.Fatalf("first Observe = %+v, %v; want %+v, nil", got, err, first)
	}
	if _, err := src.Observe(context.Background(), nil); err == nil || err.Error() != "capture failed" {
		t.Fatalf("second Observe err = %v, want capture failed", err)
	}
	if _, err := src.Observe(context.Background(), nil); !errors.Is(err, testkit.ErrNoScriptedObservation) {
		t.Fatalf("empty queue err = %v, want ErrNoScriptedObservation", err)
	}
	if src.Calls() != 3 {
		t.Fatalf("Calls() = %d, want 3", src.Calls())
	}
}

func TestScriptedAdapter(t *testing.T) {
	a := testkit.NewScriptedAdapter(
		testkit.ScriptedResponse{Text: "first"},
		testkit.ScriptedResponse{Err: errors.New("provider down")},
	)
	ctx := context.Background()
	if got, err := a.Complete(ctx, "req-1"); err != nil || got != "first" {
		t.Fatalf("first Complete = %q, %v", got, err)
	}
	if _, err := a.Complete(ctx, "req-2"); err == nil || err.Error() != "provider down" {
		t.Fatalf("second Complete err = %v, want provider down", err)
	}
	if _, err := a.Complete(ctx, "req-3"); !errors.Is(err, testkit.ErrNoScriptedResponse) {
		t.Fatalf("empty queue err = %v, want ErrNoScriptedResponse", err)
	}
	if got := a.Requests(); len(got) != 3 || got[0] != "req-1" {
		t.Fatalf("Requests() = %v", got)
	}
	if a.Remaining() != 0 {
		t.Fatalf("Remaining() = %d, want 0", a.Remaining())
	}
}

func TestTempSQLitePath(t *testing.T) {
	p := testkit.TempSQLitePath(t)
	if p == "" {
		t.Fatal("empty path")
	}
	// The helper reserves a path in a fresh temp dir; the file itself is
	// created later by the store.
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("expected reserved-only path, stat err = %v", err)
	}
}
