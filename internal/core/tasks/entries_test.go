package tasks_test

import (
	"testing"

	"github.com/hangarbay/levo/internal/core/tasks"
	"github.com/hangarbay/levo/internal/domain"
)

// TestQueue_Entries exposes goal and state per task in queue order.
func TestQueue_Entries(t *testing.T) {
	q := tasks.New()
	if _, err := q.Enqueue("t1", "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Enqueue("t2", "second"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Activate("t1"); err != nil {
		t.Fatal(err)
	}
	got := q.Entries()
	if len(got) != 2 {
		t.Fatalf("Entries = %+v", got)
	}
	if got[0].ID != "t1" || got[0].Goal != "first" || got[0].State != domain.TaskActive {
		t.Fatalf("entry 0 = %+v", got[0])
	}
	if got[1].ID != "t2" || got[1].Goal != "second" || got[1].State != domain.TaskQueued {
		t.Fatalf("entry 1 = %+v", got[1])
	}
}
