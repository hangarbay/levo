package policy_test

import (
	"context"
	"testing"

	"github.com/hangarbay/levo/internal/core/policy"
)

// TestPolicy_TokenExpiry covers the surface-facing expiry accessor: a pending
// token reports issue time + validity; unknown handles error.
func TestPolicy_TokenExpiry(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	h, err := f.p.Issue(ctx, "run-1", editAction("Numbers", "x"), obs("s", "a", f.clock.Unix()))
	if err != nil {
		t.Fatal(err)
	}
	exp, err := f.p.TokenExpiry(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	if exp != f.clock.Unix()+policy.TokenValiditySeconds {
		t.Fatalf("expiry = %d, want %d", exp, f.clock.Unix()+policy.TokenValiditySeconds)
	}
	if _, err := f.p.TokenExpiry(ctx, "ghost-handle"); err == nil {
		t.Fatal("unknown handle accepted")
	}
}
