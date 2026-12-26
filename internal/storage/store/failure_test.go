package store_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/store"
	"github.com/hangarbay/levo/internal/testkit"
)

// TestStore_CorruptFileFailsClosed proves a damaged database file is rejected
// at Open instead of yielding a half-working store.
func TestStore_CorruptFileFailsClosed(t *testing.T) {
	path := testkit.TempSQLitePath(t)
	if err := os.WriteFile(path, []byte("this is not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Open(path); err == nil {
		t.Fatal("Open accepted a corrupt database file")
	}
}

// TestStore_UnwritableLocationFailsClosed proves store creation fails with an
// error when the directory cannot be written (e.g. permission denied), and
// never returns a store that silently drops writes.
func TestStore_UnwritableLocationFailsClosed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := store.Open(filepath.Join(dir, "levo.db")); err == nil {
		t.Fatal("Open succeeded in a read-only directory")
	}
}

// TestStore_BusyWaitsAndSucceeds simulates another process holding the write
// lock: the store waits (busy_timeout) and then commits, and the write is
// durable once the lock is released.
func TestStore_BusyWaitsAndSucceeds(t *testing.T) {
	path := testkit.TempSQLitePath(t)
	ctx := context.Background()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// A separate connection stands in for another process holding a write
	// transaction on the same database.
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("BEGIN IMMEDIATE: %v", err)
	}
	released := make(chan struct{})
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		close(released)
	}()

	cp := domain.Checkpoint{RunID: "run-busy", StepID: "s1", Outcome: ptr(domain.OutcomeExecuted)}
	start := time.Now()
	if err := st.SaveCheckpoint(ctx, cp); err != nil {
		t.Fatalf("SaveCheckpoint while busy: %v", err)
	}
	if time.Since(start) < 50*time.Millisecond {
		t.Fatal("SaveCheckpoint returned before the competing writer released the lock")
	}
	<-released

	got, err := st.LoadLastCheckpoint(ctx, "run-busy")
	if err != nil || got == nil || got.StepID != "s1" {
		t.Fatalf("LoadLastCheckpoint = %+v, %v", got, err)
	}
}

// TestStore_ClosedFailsClosed proves operations on a closed store return
// errors rather than appearing to succeed.
func TestStore_ClosedFailsClosed(t *testing.T) {
	st, err := store.Open(testkit.TempSQLitePath(t))
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	cp := domain.Checkpoint{RunID: "run-closed", StepID: "s1", Outcome: ptr(domain.OutcomeExecuted)}
	if err := st.SaveCheckpoint(context.Background(), cp); err == nil {
		t.Fatal("SaveCheckpoint succeeded on a closed store")
	}
}
