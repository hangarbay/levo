package store_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/store"
	"github.com/hangarbay/levo/internal/testkit"
)

func openStore(t *testing.T, clock *testkit.FakeClock) (*store.Store, string) {
	t.Helper()
	path := testkit.TempSQLitePath(t)
	st, err := store.OpenWithClock(path, clock)
	if err != nil {
		t.Fatalf("OpenWithClock: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, path
}

func clockAt() *testkit.FakeClock {
	return testkit.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
}

func TestStore_SchemaVersionAndReopen(t *testing.T) {
	clock := clockAt()
	st, path := openStore(t, clock)
	v, err := st.SchemaVersion(context.Background())
	if err != nil || v == 0 {
		t.Fatalf("SchemaVersion = %d, %v", v, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := store.OpenWithClock(path, clock)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st2.Close()
	v2, err := st2.SchemaVersion(context.Background())
	if err != nil || v2 != v {
		t.Fatalf("reopen SchemaVersion = %d, %v; want %d", v2, err, v)
	}
}

func TestStore_CheckpointRoundTripAndLastWins(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t, clockAt())
	if cp, err := st.LoadLastCheckpoint(ctx, "run-1"); err != nil || cp != nil {
		t.Fatalf("empty load = %+v, %v; want nil, nil", cp, err)
	}
	obs := domain.Observation{CapturedAt: 100, ScreenDigest: "screen-1", AXDigest: "ax-1"}
	content := "hello"
	act := domain.Action{
		ActionID: "s1", Kind: domain.KindType, Class: domain.ClassEdit,
		Target: domain.ActionTarget{App: "Numbers"}, Arguments: map[string]string{"text": "42"},
		ProposedContent: &content, Risk: domain.RiskLow,
	}
	first := domain.Checkpoint{RunID: "run-1", StepID: "step-1", Observation: &obs}
	second := domain.Checkpoint{RunID: "run-1", StepID: "step-2", Action: &act, Outcome: ptr(domain.OutcomeExecuted)}
	if err := st.SaveCheckpoint(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCheckpoint(ctx, second); err != nil {
		t.Fatal(err)
	}
	got, err := st.LoadLastCheckpoint(ctx, "run-1")
	if err != nil || got == nil {
		t.Fatalf("LoadLastCheckpoint = %+v, %v", got, err)
	}
	if got.StepID != "step-2" || got.Action == nil || got.Action.Kind != domain.KindType || got.Outcome == nil || *got.Outcome != domain.OutcomeExecuted {
		t.Fatalf("last checkpoint = %+v", got)
	}
	if got.Action.ProposedContent == nil || *got.Action.ProposedContent != "hello" {
		t.Fatalf("action content lost: %+v", got.Action)
	}
	// Other runs are isolated.
	if other, _ := st.LoadLastCheckpoint(ctx, "run-2"); other != nil {
		t.Fatalf("other run checkpoint = %+v, want nil", other)
	}
	// Empty run id is rejected.
	if err := st.SaveCheckpoint(ctx, domain.Checkpoint{StepID: "x"}); err != store.ErrInvalidCheckpoint {
		t.Fatalf("empty run id err = %v, want ErrInvalidCheckpoint", err)
	}
}

func TestStore_TokenStateRoundTripAndHandleNeverStored(t *testing.T) {
	ctx := context.Background()
	clock := clockAt()
	st, path := openStore(t, clock)
	handle := domain.TokenHandle("raw-secret-handle-value-1234567890")
	tok := domain.ApprovalToken{
		TokenID: handle, RunID: "run-1", StepID: "step-1", ActionDigest: "act-digest",
		Target:              domain.ActionTarget{App: "Mail", DisplayID: ptrStr("D2")},
		ObservedStateDigest: "obs-digest", ExpiresAt: 12345, State: domain.ApprovalPending,
	}
	if err := st.SaveTokenState(ctx, tok); err != nil {
		t.Fatal(err)
	}
	// Update to Consumed (upsert).
	tok.State = domain.ApprovalConsumed
	if err := st.SaveTokenState(ctx, tok); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadTokenState(ctx, handle)
	if err != nil || loaded == nil {
		t.Fatalf("LoadTokenState = %+v, %v", loaded, err)
	}
	if loaded.State != domain.ApprovalConsumed || loaded.RunID != "run-1" || loaded.ActionDigest != "act-digest" ||
		loaded.ObservedStateDigest != "obs-digest" || loaded.ExpiresAt != 12345 || loaded.Target.App != "Mail" || loaded.Target.DisplayID == nil || *loaded.Target.DisplayID != "D2" {
		t.Fatalf("loaded token = %+v", loaded)
	}
	if loaded.TokenID != "" {
		t.Fatalf("loaded TokenID = %q, want empty (handle is a lookup key)", loaded.TokenID)
	}
	// Unknown handle → (nil, nil).
	if none, err := st.LoadTokenState(ctx, "unknown"); err != nil || none != nil {
		t.Fatalf("unknown handle = %+v, %v; want nil, nil", none, err)
	}
	// Invalid state rejected.
	bad := tok
	bad.State = "Bogus"
	if err := st.SaveTokenState(ctx, bad); err != store.ErrInvalidTokenState {
		t.Fatalf("invalid state err = %v", err)
	}
	// Handle raw bytes are absent from every file of the database.
	_ = st.Close()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if b, err := os.ReadFile(path + suffix); err == nil {
			if bytes.Contains(b, []byte(handle)) {
				t.Fatalf("raw token handle present in %s%s", filepath.Base(path), suffix)
			}
		}
	}
}

func TestStore_CheckpointTokenRefIsHashedAndResolvable(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t, clockAt())
	handle := domain.TokenHandle("another-raw-handle-abcdef")
	tok := domain.ApprovalToken{TokenID: handle, RunID: "run-9", StepID: "s1", ActionDigest: "d", ObservedStateDigest: "o", State: domain.ApprovalPending}
	if err := st.SaveTokenState(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCheckpoint(ctx, domain.Checkpoint{RunID: "run-9", StepID: "s1", TokenID: &handle}); err != nil {
		t.Fatal(err)
	}
	cp, err := st.LoadLastCheckpoint(ctx, "run-9")
	if err != nil || cp == nil || cp.TokenID == nil {
		t.Fatalf("checkpoint = %+v, %v", cp, err)
	}
	if *cp.TokenID == handle {
		t.Fatal("checkpoint leaked the raw handle")
	}
	if want := domain.TokenHandle(store.HashHandle(handle)); *cp.TokenID != want {
		t.Fatalf("checkpoint token ref = %q, want hash %q", *cp.TokenID, want)
	}
	resolved, err := st.LoadTokenStateByRef(ctx, *cp.TokenID)
	if err != nil || resolved == nil || resolved.ActionDigest != "d" {
		t.Fatalf("LoadTokenStateByRef = %+v, %v", resolved, err)
	}
}

func TestStore_InvalidateUnconsumedTokens(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t, clockAt())
	mk := func(h string, state domain.ApprovalState) domain.ApprovalToken {
		return domain.ApprovalToken{TokenID: domain.TokenHandle(h), RunID: "run-1", StepID: "s", ActionDigest: "d", ObservedStateDigest: "o", State: state}
	}
	for _, tok := range []domain.ApprovalToken{
		mk("h1", domain.ApprovalPending), mk("h2", domain.ApprovalPending),
		mk("h3", domain.ApprovalConsumed), mk("h4", domain.ApprovalInvalidated),
	} {
		if err := st.SaveTokenState(ctx, tok); err != nil {
			t.Fatal(err)
		}
	}
	other := mk("h5", domain.ApprovalPending)
	other.RunID = "run-2"
	if err := st.SaveTokenState(ctx, other); err != nil {
		t.Fatal(err)
	}
	n, err := st.InvalidateUnconsumedTokens(ctx, "run-1")
	if err != nil || n != 2 {
		t.Fatalf("InvalidateUnconsumedTokens = %d, %v; want 2", n, err)
	}
	for _, tc := range []struct {
		h    string
		want domain.ApprovalState
	}{
		{"h1", domain.ApprovalInvalidated}, {"h2", domain.ApprovalInvalidated},
		{"h3", domain.ApprovalConsumed}, {"h4", domain.ApprovalInvalidated},
	} {
		got, _ := st.LoadTokenState(ctx, domain.TokenHandle(tc.h))
		if got == nil || got.State != tc.want {
			t.Fatalf("token %s state = %+v, want %s", tc.h, got, tc.want)
		}
	}
	// Tokens of other runs are untouched.
	if got, _ := st.LoadTokenState(ctx, "h5"); got == nil || got.State != domain.ApprovalPending {
		t.Fatalf("other run token = %+v, want Pending", got)
	}
	if n, _ := st.CountTokens(ctx, "run-1", domain.ApprovalInvalidated); n != 3 {
		t.Fatalf("invalidated count = %d, want 3", n)
	}
}

func TestStore_ClosedStoreRejects(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t, clockAt())
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCheckpoint(ctx, domain.Checkpoint{RunID: "r", StepID: "s"}); err != store.ErrClosed {
		t.Fatalf("closed SaveCheckpoint err = %v", err)
	}
	if _, err := st.LoadLastCheckpoint(ctx, "r"); err != store.ErrClosed {
		t.Fatalf("closed LoadLastCheckpoint err = %v", err)
	}
}

func ptr(o domain.StepOutcome) *domain.StepOutcome { return &o }
func ptrStr(s string) *string                      { return &s }
