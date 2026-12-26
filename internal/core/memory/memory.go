// Package memory implements ascii/core/memory-and-artifacts.ascii: transient,
// run-scoped working memory. Nothing here persists and nothing is promoted to
// storage.persistent-memory implicitly.
package memory

import (
	"errors"
	"strings"
	"sync"

	"github.com/hangarbay/levo/internal/domain"
)

// ErrSecretRejected is returned when a value looks like secret material.
var ErrSecretRejected = errors.New("memory: secret material is not allowed")

// ErrInvalidKey is returned for an empty run id or key.
var ErrInvalidKey = errors.New("memory: run id and key are required")

// LooksLikeSecret conservatively detects credential-like values.
func LooksLikeSecret(v string) bool {
	l := strings.ToLower(v)
	for _, pat := range []string{"sk-", "sk-ant", "sk-or-", "ghp_", "akia", "-----begin", "password=", "password:", "secret=", "token=", "bearer "} {
		if strings.Contains(l, pat) {
			return true
		}
	}
	return false
}

// Store is a transient per-run cache. Scopes every entry by run id.
type Store struct {
	mu    sync.Mutex
	byRun map[domain.RunId]map[string]string
}

// New returns an empty transient store.
func New() *Store { return &Store{byRun: map[domain.RunId]map[string]string{}} }

// Put stores a value for one run. Secrets are rejected.
func (s *Store) Put(runID domain.RunId, key, value string) error {
	if runID == "" || key == "" {
		return ErrInvalidKey
	}
	if LooksLikeSecret(value) {
		return ErrSecretRejected
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byRun[runID] == nil {
		s.byRun[runID] = map[string]string{}
	}
	s.byRun[runID][key] = value
	return nil
}

// Get returns a value for one run; other runs' entries are invisible.
func (s *Store) Get(runID domain.RunId, key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.byRun[runID][key]
	return v, ok
}

// Clear releases all in-memory entries for the run (run end or retention).
func (s *Store) Clear(runID domain.RunId) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byRun, runID)
}
