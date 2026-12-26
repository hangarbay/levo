// Package tasks implements the contract in ascii/core/task-list.ascii: an
// ordered task queue with exactly one Active task and no auto-advance.
package tasks

import (
	"errors"
	"sync"

	"github.com/hangarbay/levo/internal/domain"
)

var (
	// ErrUnknownTask is returned for operations on an unknown task.
	ErrUnknownTask = errors.New("tasks: unknown task")
	// ErrTaskAlreadyActive is returned when activating while another task is Active.
	ErrTaskAlreadyActive = errors.New("tasks: another task is already active")
	// ErrTaskExists is returned when enqueueing a duplicate task id.
	ErrTaskExists = errors.New("tasks: task already exists")
	// ErrInvalidQueue is returned when Reorder is not a permutation of the queued tasks.
	ErrInvalidQueue = errors.New("tasks: reorder must be a permutation of the queued tasks")
	// ErrInvalidOutcome is returned by Complete for an outcome that does not
	// map to Done, Failed, or Cancelled.
	ErrInvalidOutcome = errors.New("tasks: outcome must be Executed, Failed, or Denied")
	// ErrNotActive is returned when completing a task that is not Active.
	ErrNotActive = errors.New("tasks: task is not active")
	// ErrInvalidTask is returned when a task id or goal is empty.
	ErrInvalidTask = errors.New("tasks: task id and goal are required")
)

type task struct {
	id    domain.TaskId
	goal  string
	state domain.TaskState
}

// Queue owns task states and the user-ordered queue. It is safe for
// concurrent use.
type Queue struct {
	mu    sync.Mutex
	tasks map[domain.TaskId]*task
	order []domain.TaskId
}

// New returns an empty queue.
func New() *Queue {
	return &Queue{tasks: make(map[domain.TaskId]*task)}
}

// Enqueue creates a task in state Queued and appends it to the queue in call
// order. The queue is only reordered by explicit user Reorder calls.
func (q *Queue) Enqueue(id domain.TaskId, goal string) (domain.TaskState, error) {
	if id == "" || goal == "" {
		return "", ErrInvalidTask
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.tasks[id]; ok {
		return "", ErrTaskExists
	}
	q.tasks[id] = &task{id: id, goal: goal, state: domain.TaskQueued}
	q.order = append(q.order, id)
	return domain.TaskQueued, nil
}

// Activate moves a Queued task to Active. It fails with ErrTaskAlreadyActive
// while any other task is Active. A queued task may be activated only after
// the previous Active task reached Done, Failed, or Cancelled.
func (q *Queue) Activate(id domain.TaskId) (domain.TaskState, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	t, ok := q.tasks[id]
	if !ok {
		return "", ErrUnknownTask
	}
	for _, other := range q.tasks {
		if other.id != id && other.state == domain.TaskActive {
			return "", ErrTaskAlreadyActive
		}
	}
	if t.state == domain.TaskActive {
		return domain.TaskActive, nil
	}
	if t.state != domain.TaskQueued {
		return t.state, errors.New("tasks: only a queued task can be activated")
	}
	t.state = domain.TaskActive
	return domain.TaskActive, nil
}

// Complete ends an Active task. The outcome maps as: Executed -> Done,
// Failed -> Failed, Denied -> Cancelled; other outcomes are ErrInvalidOutcome.
// Completing never activates the next queued task (no auto-advance).
func (q *Queue) Complete(id domain.TaskId, outcome domain.StepOutcome) (domain.TaskState, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	t, ok := q.tasks[id]
	if !ok {
		return "", ErrUnknownTask
	}
	if t.state != domain.TaskActive {
		return t.state, ErrNotActive
	}
	var final domain.TaskState
	switch outcome {
	case domain.OutcomeExecuted:
		final = domain.TaskDone
	case domain.OutcomeFailed:
		final = domain.TaskFailed
	case domain.OutcomeDenied:
		final = domain.TaskCancelled
	default:
		return t.state, ErrInvalidOutcome
	}
	t.state = final
	return final, nil
}

// Reorder replaces the order of Queued tasks with next. It must be a
// permutation of the currently queued task ids. Completed tasks and the
// Active task are not part of it.
func (q *Queue) Reorder(next []domain.TaskId) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	queued := map[domain.TaskId]bool{}
	for _, id := range q.order {
		if q.tasks[id].state == domain.TaskQueued {
			queued[id] = true
		}
	}
	if len(next) != len(queued) {
		return ErrInvalidQueue
	}
	seen := map[domain.TaskId]bool{}
	for _, id := range next {
		if !queued[id] || seen[id] {
			return ErrInvalidQueue
		}
		seen[id] = true
	}
	// Keep non-queued tasks in place and rewrite only the queued slots.
	var rebuilt []domain.TaskId
	qi := 0
	for _, id := range q.order {
		if q.tasks[id].state == domain.TaskQueued {
			rebuilt = append(rebuilt, next[qi])
			qi++
		} else {
			rebuilt = append(rebuilt, id)
		}
	}
	q.order = rebuilt
	return nil
}

// State returns a task's state.
func (q *Queue) State(id domain.TaskId) (domain.TaskState, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	t, ok := q.tasks[id]
	if !ok {
		return "", ErrUnknownTask
	}
	return t.state, nil
}

// Queued returns queued task ids in queue order.
func (q *Queue) Queued() []domain.TaskId {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []domain.TaskId
	for _, id := range q.order {
		if q.tasks[id].state == domain.TaskQueued {
			out = append(out, id)
		}
	}
	return out
}

// Active returns the single active task id, or "" when none is active.
func (q *Queue) Active() domain.TaskId {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, id := range q.order {
		if q.tasks[id].state == domain.TaskActive {
			return id
		}
	}
	return ""
}

// All returns every task id in queue order (any state).
func (q *Queue) All() []domain.TaskId {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]domain.TaskId(nil), q.order...)
}

// TaskInfo is a read-only view of a queued task for surfaces.
type TaskInfo struct {
	ID    domain.TaskId
	Goal  string
	State domain.TaskState
}

// Entries returns every task in queue order with its goal and state.
func (q *Queue) Entries() []TaskInfo {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]TaskInfo, 0, len(q.order))
	for _, id := range q.order {
		t := q.tasks[id]
		out = append(out, TaskInfo{ID: t.id, Goal: t.goal, State: t.state})
	}
	return out
}
