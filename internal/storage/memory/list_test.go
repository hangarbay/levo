package memory_test

import (
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/memory"
)

// TestStore_ListAll covers the user-facing memory view: every scope and origin
// task is visible in stable order.
func TestStore_ListAll(t *testing.T) {
	s := memory.New(func() int64 { return 10 })
	taskA, taskB := domain.TaskId("task-a"), domain.TaskId("task-b")
	if err := s.Write(taskA, domain.MemoryEntry{Key: "sheet", Scope: domain.MemoryTask, TaskID: &taskA, Value: "expenses"}, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(taskB, domain.MemoryEntry{Key: "sheet", Scope: domain.MemoryTask, TaskID: &taskB, Value: "budget"}, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("", domain.MemoryEntry{Key: "tone", Scope: domain.MemoryUser, Value: "terse"}, true); err != nil {
		t.Fatal(err)
	}
	all := s.ListAll()
	if len(all) != 3 {
		t.Fatalf("ListAll = %+v, want 3 entries", all)
	}
	// Order: Task scope first, then key, then task id; User scope after.
	if all[0].Scope != domain.MemoryTask || *all[0].TaskID != "task-a" || all[1].TaskID == nil || *all[1].TaskID != "task-b" {
		t.Fatalf("task entries = %+v", all[:2])
	}
	if all[2].Scope != domain.MemoryUser || all[2].Key != "tone" || all[2].TaskID != nil {
		t.Fatalf("user entry = %+v", all[2])
	}
}
