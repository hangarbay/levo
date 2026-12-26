package testkit

import (
	"path/filepath"
	"testing"
)

// TempSQLitePath returns a fresh file path inside a test temp directory for
// the SQLite store. The store itself (and its cgo-free driver) lands with
// storage.local-store in Phase 1; this helper only reserves the path.
func TempSQLitePath(t testing.TB) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "levo.db")
}
