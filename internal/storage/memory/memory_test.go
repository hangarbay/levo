package memory_test

import (
	"errors"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/memory"
)

func taskEntry(task domain.TaskId, key, value string) domain.MemoryEntry {
	t := task
	return domain.MemoryEntry{Key: key, Scope: domain.MemoryTask, TaskID: &t, Value: value}
}

func TestPersistentMemory_ContinuityAndIsolation(t *testing.T) {
	now := int64(5000)
	m := memory.New(func() int64 { return now })
	// Task-scope note: visible to the same task, invisible to another task.
	if err := m.Write("task-7", taskEntry("task-7", "invoice_total", "4820"), false); err != nil {
		t.Fatalf("task write: %v", err)
	}
	if v, ok := m.Read("task-7", domain.MemoryTask, "invoice_total"); !ok || v != "4820" {
		t.Fatalf("same task read = %q, %v", v, ok)
	}
	if _, ok := m.Read("task-8", domain.MemoryTask, "invoice_total"); ok {
		t.Fatal("task-8 read task-7's Task-scope note")
	}
	// User-scope preference: requires explicit approval, then crosses tasks.
	user := domain.MemoryEntry{Key: "spreadsheet_style", Scope: domain.MemoryUser, Value: "EUR"}
	if err := m.Write("task-7", user, false); !errors.Is(err, memory.ErrWriteApprovalRequired) {
		t.Fatalf("user write without approval err = %v, want ErrWriteApprovalRequired", err)
	}
	if err := m.Write("task-7", user, true); err != nil {
		t.Fatalf("user write with approval: %v", err)
	}
	if v, ok := m.Read("task-8", domain.MemoryUser, "spreadsheet_style"); !ok || v != "EUR" {
		t.Fatalf("user preference should cross tasks: %q, %v", v, ok)
	}
	// Standing write permission allows User-scope writes without per-write approval.
	m.SetStandingWrite("task-8", true)
	if err := m.Write("task-8", domain.MemoryEntry{Key: "locale", Scope: domain.MemoryUser, Value: "de-DE"}, false); err != nil {
		t.Fatalf("standing write: %v", err)
	}
	// Scope mismatch rejected, secrets rejected.
	if err := m.Write("task-8", taskEntry("task-7", "x", "y"), true); !errors.Is(err, memory.ErrScopeMismatch) {
		t.Fatalf("cross-task write err = %v, want ErrScopeMismatch", err)
	}
	if err := m.Write("task-7", taskEntry("task-7", "api", "sk-secret"), true); !errors.Is(err, memory.ErrSecretRejected) {
		t.Fatalf("secret write err = %v, want ErrSecretRejected", err)
	}
	// Deletion: the agent cannot delete User-scope entries; the user can.
	if err := m.Delete("task-7", domain.MemoryUser, "spreadsheet_style", false); !errors.Is(err, memory.ErrAgentDeleteScope) {
		t.Fatalf("agent user-delete err = %v, want ErrAgentDeleteScope", err)
	}
	if err := m.Delete("task-7", domain.MemoryTask, "invoice_total", false); err != nil {
		t.Fatalf("agent task delete: %v", err)
	}
	// Export shows only entries visible to the caller.
	if err := m.Write("task-7", taskEntry("task-7", "vendor_count", "12"), false); err != nil {
		t.Fatal(err)
	}
	exp8 := m.Export("task-8")
	if len(exp8) != 2 { // two User entries, no task-7 notes
		t.Fatalf("task-8 export = %+v, want 2 user entries", exp8)
	}
	// Task end removes Task-scope entries, keeps User-scope entries.
	if n := m.ExpireTask("task-7"); n != 1 {
		t.Fatalf("ExpireTask removed %d, want 1", n)
	}
	if _, ok := m.Read("task-8", domain.MemoryUser, "spreadsheet_style"); !ok {
		t.Fatal("user preference must persist across task end")
	}
	if err := m.Write("task-7", taskEntry("task-7", "late", "x"), true); !errors.Is(err, memory.ErrTaskEnded) {
		t.Fatalf("write to ended task err = %v, want ErrTaskEnded", err)
	}
	if _, ok := m.Read("task-7", domain.MemoryUser, "spreadsheet_style"); ok {
		t.Fatal("ended task must not read memory")
	}
}
