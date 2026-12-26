// Package memory implements ascii/storage/persistent-memory.ascii: the
// user-controlled persistent store with Task and User scopes, explicit
// read/write boundaries, retention, deletion, and export.
package memory

import (
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hangarbay/levo/internal/domain"
)

var (
	// ErrScopeMismatch is returned when a Task-scope write names another task.
	ErrScopeMismatch = errors.New("memory: task scope write must match the current task")
	// ErrSecretRejected is returned when a value looks like secret material.
	ErrSecretRejected = errors.New("memory: secret material is not allowed")
	// ErrWriteApprovalRequired is returned when a User-scope write lacks user approval.
	ErrWriteApprovalRequired = errors.New("memory: user-scope write requires explicit user approval")
	// ErrTaskEnded is returned for writes to an ended task.
	ErrTaskEnded = errors.New("memory: task has ended")
	// ErrNotFound is returned by Delete for an unknown key.
	ErrNotFound = errors.New("memory: entry not found")
	// ErrInvalidEntry is returned for entries missing a key or scope.
	ErrInvalidEntry = errors.New("memory: key and valid scope are required")
	// ErrAgentDeleteScope is returned when an agent tries to delete a User-scope entry.
	ErrAgentDeleteScope = errors.New("memory: only the user can delete user-scope entries")
)

// Store is the persistent memory store (in-memory here; persistence through
// local-store is a wiring concern).
type Store struct {
	mu       sync.Mutex
	entries  map[string]domain.MemoryEntry
	ended    map[domain.TaskId]bool
	standing map[domain.TaskId]bool // standing "memory write" permission per task
	now      func() int64
}

// New returns an empty store. now defaults to time.Now.
func New(now func() int64) *Store {
	if now == nil {
		now = func() int64 { return time.Now().Unix() }
	}
	return &Store{entries: map[string]domain.MemoryEntry{}, ended: map[domain.TaskId]bool{}, standing: map[domain.TaskId]bool{}, now: now}
}

// SetStandingWrite enables or disables the standing "memory write" permission
// for a task (user-controlled setting; shown in the timeline).
func (s *Store) SetStandingWrite(taskID domain.TaskId, allow bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.standing[taskID] = allow
}

func looksLikeSecret(v string) bool {
	l := strings.ToLower(v)
	for _, pat := range []string{"sk-", "sk-ant", "sk-or-", "ghp_", "akia", "-----begin", "password=", "password:", "secret=", "token=", "bearer "} {
		if strings.Contains(l, pat) {
			return true
		}
	}
	return false
}

func keyOf(scope domain.MemoryScope, taskID *domain.TaskId, key string) string {
	t := ""
	if scope == domain.MemoryTask && taskID != nil {
		t = string(*taskID)
	}
	return string(scope) + "|" + t + "|" + key
}

// Write stores an entry.
//   - Task scope: entry.TaskID must equal callerTask; the task must not have
//     ended; agent writes are allowed (and audited by the caller).
//   - User scope: entry.TaskID is ignored/nil; requires userApproved or the
//     caller task's standing write permission; otherwise ErrWriteApprovalRequired.
//   - Secrets are always rejected.
func (s *Store) Write(callerTask domain.TaskId, entry domain.MemoryEntry, userApproved bool) error {
	if entry.Key == "" || (entry.Scope != domain.MemoryTask && entry.Scope != domain.MemoryUser) {
		return ErrInvalidEntry
	}
	if looksLikeSecret(entry.Value) {
		return ErrSecretRejected
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch entry.Scope {
	case domain.MemoryTask:
		if entry.TaskID == nil || *entry.TaskID != callerTask || callerTask == "" {
			return ErrScopeMismatch
		}
		if s.ended[callerTask] {
			return ErrTaskEnded
		}
	case domain.MemoryUser:
		if s.ended[callerTask] {
			return ErrTaskEnded
		}
		if !userApproved && !s.standing[callerTask] {
			return ErrWriteApprovalRequired
		}
		entry.TaskID = nil
	}
	entry.Value = string(append([]byte(nil), entry.Value...))
	entry.UpdatedAt = s.now()
	s.entries[keyOf(entry.Scope, entry.TaskID, entry.Key)] = entry
	return nil
}

// Read returns Task-scope entries only for the calling task and User-scope
// entries to any active task.
func (s *Store) Read(callerTask domain.TaskId, scope domain.MemoryScope, key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended[callerTask] {
		return "", false
	}
	var tid *domain.TaskId
	if scope == domain.MemoryTask {
		tid = &callerTask
	}
	e, ok := s.entries[keyOf(scope, tid, key)]
	if !ok {
		return "", false
	}
	return e.Value, true
}

// List returns visible entries for the caller in stable key order.
func (s *Store) List(callerTask domain.TaskId) []domain.MemoryEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended[callerTask] {
		return nil
	}
	var out []domain.MemoryEntry
	for _, e := range s.entries {
		if e.Scope == domain.MemoryUser || (e.Scope == domain.MemoryTask && e.TaskID != nil && *e.TaskID == callerTask) {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// Delete removes an entry immediately. The user may delete any visible entry;
// the agent may delete only Task-scope entries of its own task.
func (s *Store) Delete(callerTask domain.TaskId, scope domain.MemoryScope, key string, byUser bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if scope == domain.MemoryUser && !byUser {
		return ErrAgentDeleteScope
	}
	var tid *domain.TaskId
	if scope == domain.MemoryTask {
		tid = &callerTask
	}
	k := keyOf(scope, tid, key)
	if _, ok := s.entries[k]; !ok {
		return ErrNotFound
	}
	delete(s.entries, k)
	return nil
}

// ExpireTask ends a task: its Task-scope entries are removed (retention:
// task-scope entries never outlive their task), and its standing permission is
// dropped. User-scope entries persist until the user deletes them.
func (s *Store) ExpireTask(taskID domain.TaskId) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for k, e := range s.entries {
		if e.Scope == domain.MemoryTask && e.TaskID != nil && *e.TaskID == taskID {
			delete(s.entries, k)
			removed++
		}
	}
	s.ended[taskID] = true
	delete(s.standing, taskID)
	return removed
}

// Export returns every entry visible to the calling task as a copy.
func (s *Store) Export(callerTask domain.TaskId) []domain.MemoryEntry {
	return s.List(callerTask)
}

// ListAll returns every entry in every scope for the user-facing memory
// surface: the user may inspect, edit, delete, and export anything, with each
// entry's scope and origin task visible.
func (s *Store) ListAll() []domain.MemoryEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.MemoryEntry, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		if out[i].Key != out[j].Key {
			return out[i].Key < out[j].Key
		}
		a, b := "", ""
		if out[i].TaskID != nil {
			a = string(*out[i].TaskID)
		}
		if out[j].TaskID != nil {
			b = string(*out[j].TaskID)
		}
		return a < b
	})
	return out
}
