package tasks_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/hangarbay/levo/internal/core/tasks"
	"github.com/hangarbay/levo/internal/domain"
)

func TestTaskQueue_QueueAndActivate(t *testing.T) {
	q := tasks.New()
	if st, err := q.Enqueue("t1", "reconcile expenses"); err != nil || st != domain.TaskQueued {
		t.Fatalf("enqueue t1 = %s, %v", st, err)
	}
	if st, err := q.Enqueue("t2", "file receipts"); err != nil || st != domain.TaskQueued {
		t.Fatalf("enqueue t2 = %s, %v", st, err)
	}
	if got := q.Queued(); !reflect.DeepEqual(got, []domain.TaskId{"t1", "t2"}) {
		t.Fatalf("queued = %v", got)
	}
	if st, err := q.Activate("t1"); err != nil || st != domain.TaskActive {
		t.Fatalf("activate t1 = %s, %v", st, err)
	}
	if q.Active() != "t1" {
		t.Fatalf("active = %q, want t1", q.Active())
	}
	// Only one Active task at a time.
	if _, err := q.Activate("t2"); !errors.Is(err, tasks.ErrTaskAlreadyActive) {
		t.Fatalf("activate t2 while t1 active err = %v, want ErrTaskAlreadyActive", err)
	}
	if st, _ := q.State("t2"); st != domain.TaskQueued {
		t.Fatalf("t2 state = %s, want Queued", st)
	}
	// Done frees the slot; the user then activates the next task explicitly.
	if st, err := q.Complete("t1", domain.OutcomeExecuted); err != nil || st != domain.TaskDone {
		t.Fatalf("complete t1 = %s, %v", st, err)
	}
	if st, err := q.Activate("t2"); err != nil || st != domain.TaskActive {
		t.Fatalf("activate t2 after t1 done = %s, %v", st, err)
	}
}

func TestTaskQueue_NoAutoAdvance(t *testing.T) {
	q := tasks.New()
	_, _ = q.Enqueue("t1", "first")
	_, _ = q.Enqueue("t2", "second")
	if _, err := q.Activate("t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Complete("t1", domain.OutcomeExecuted); err != nil {
		t.Fatal(err)
	}
	// The second task stays Queued until the user activates it.
	if st, _ := q.State("t2"); st != domain.TaskQueued {
		t.Fatalf("t2 state = %s, want Queued", st)
	}
	if q.Active() != "" {
		t.Fatalf("active = %q, want none", q.Active())
	}
	if got := q.Queued(); !reflect.DeepEqual(got, []domain.TaskId{"t2"}) {
		t.Fatalf("queued = %v, want [t2]", got)
	}
}

func TestTaskQueue_OutcomeMapping(t *testing.T) {
	cases := []struct {
		outcome domain.StepOutcome
		want    domain.TaskState
	}{
		{domain.OutcomeExecuted, domain.TaskDone},
		{domain.OutcomeFailed, domain.TaskFailed},
		{domain.OutcomeDenied, domain.TaskCancelled},
	}
	for i, tc := range cases {
		q := tasks.New()
		id := domain.TaskId("t")
		_, _ = q.Enqueue(id, "g")
		_, _ = q.Activate(id)
		got, err := q.Complete(id, tc.outcome)
		if err != nil || got != tc.want {
			t.Fatalf("case %d: Complete(%s) = %s, %v; want %s", i, tc.outcome, got, err, tc.want)
		}
	}
	q := tasks.New()
	_, _ = q.Enqueue("t", "g")
	_, _ = q.Activate("t")
	if _, err := q.Complete("t", domain.OutcomePausedForReview); !errors.Is(err, tasks.ErrInvalidOutcome) {
		t.Fatalf("invalid outcome err = %v, want ErrInvalidOutcome", err)
	}
	if st, _ := q.State("t"); st != domain.TaskActive {
		t.Fatalf("state after invalid outcome = %s, want Active", st)
	}
	if _, err := q.Complete("nope", domain.OutcomeExecuted); !errors.Is(err, tasks.ErrUnknownTask) {
		t.Fatalf("unknown task err = %v", err)
	}
}

func TestTaskQueue_ReorderOnlyExplicitAndOnlyQueued(t *testing.T) {
	q := tasks.New()
	for _, id := range []domain.TaskId{"t1", "t2", "t3"} {
		_, _ = q.Enqueue(id, "g-"+string(id))
	}
	if _, err := q.Activate("t1"); err != nil {
		t.Fatal(err)
	}
	// Queue order is untouched by execution.
	if got := q.Queued(); !reflect.DeepEqual(got, []domain.TaskId{"t2", "t3"}) {
		t.Fatalf("queued = %v", got)
	}
	if err := q.Reorder([]domain.TaskId{"t3", "t2"}); err != nil {
		t.Fatalf("Reorder: %v", err)
	}
	if got := q.Queued(); !reflect.DeepEqual(got, []domain.TaskId{"t3", "t2"}) {
		t.Fatalf("queued after reorder = %v, want [t3 t2]", got)
	}
	// Reorder must be a permutation: missing, extra, duplicate, active tasks rejected.
	for _, bad := range [][]domain.TaskId{
		{"t3"}, {"t3", "t2", "t1"}, {"t3", "t3"}, {"t1", "t2"},
	} {
		if err := q.Reorder(bad); !errors.Is(err, tasks.ErrInvalidQueue) {
			t.Fatalf("Reorder(%v) err = %v, want ErrInvalidQueue", bad, err)
		}
	}
	if got := q.Queued(); !reflect.DeepEqual(got, []domain.TaskId{"t3", "t2"}) {
		t.Fatalf("queued changed after rejected reorder: %v", got)
	}
	// Active task is still t1 and its slot is preserved.
	if got := q.All(); !reflect.DeepEqual(got, []domain.TaskId{"t1", "t3", "t2"}) {
		t.Fatalf("all = %v, want [t1 t3 t2]", got)
	}
}

func TestTaskQueue_Errors(t *testing.T) {
	q := tasks.New()
	if _, err := q.Enqueue("", "g"); !errors.Is(err, tasks.ErrInvalidTask) {
		t.Fatalf("empty id err = %v", err)
	}
	if _, err := q.Enqueue("t1", "g"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Enqueue("t1", "g2"); !errors.Is(err, tasks.ErrTaskExists) {
		t.Fatalf("duplicate err = %v", err)
	}
	if _, err := q.Activate("missing"); !errors.Is(err, tasks.ErrUnknownTask) {
		t.Fatalf("activate unknown err = %v", err)
	}
	if _, err := q.Complete("t1", domain.OutcomeExecuted); !errors.Is(err, tasks.ErrNotActive) {
		t.Fatalf("complete non-active err = %v", err)
	}
}
