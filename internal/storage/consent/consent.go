// Package consent implements ascii/storage/consent-store.ascii: a per-task,
// per-provider, scoped consent ledger. Consent is only created by explicit
// Grant, never crosses tasks, and expires when the task ends.
package consent

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/domain"
)

var (
	// ErrTaskEnded is returned when granting consent to a task that has ended.
	ErrTaskEnded = errors.New("consent: task has ended")
	// ErrInvalidConsent is returned when task, provider, or scopes are missing.
	ErrInvalidConsent = errors.New("consent: task, provider, and at least one scope are required")
)

// Store is the consent ledger. It is safe for concurrent use.
type Store struct {
	mu     sync.Mutex
	byTask map[domain.TaskId]map[domain.ProviderId]domain.Consent
	ended  map[domain.TaskId]bool
	bus    *eventbus.Bus
	now    func() int64
}

// New returns an empty ledger. bus and now are optional.
func New(bus *eventbus.Bus, now func() int64) *Store {
	if now == nil {
		now = func() int64 { return 0 }
	}
	return &Store{
		byTask: make(map[domain.TaskId]map[domain.ProviderId]domain.Consent),
		ended:  make(map[domain.TaskId]bool),
		bus:    bus,
		now:    now,
	}
}

func cloneConsent(c domain.Consent) domain.Consent {
	c.Scopes = append([]domain.ConsentScope(nil), c.Scopes...)
	return c
}

func scopesString(scopes []domain.ConsentScope) string {
	parts := make([]string, len(scopes))
	for i, s := range scopes {
		parts[i] = string(s)
	}
	return strings.Join(parts, ",")
}

func (s *Store) emit(typ domain.RunEventType, payload map[string]string) {
	if s.bus == nil {
		return
	}
	// The consent ledger records its own events; a back-pressured bus would
	// leave the grant itself committed, and the caller's next operation will
	// hit the same back-pressure. The error is reported by the bus to other
	// publishers; consent events are non-terminal.
	_ = s.bus.Publish(domain.RunEvent{Type: typ, At: s.now(), Payload: payload})
}

// Grant records an explicit user consent for a task and provider. It is the
// only way a consent comes into existence.
func (s *Store) Grant(c domain.Consent) error {
	if c.TaskID == "" || c.ProviderID == "" || len(c.Scopes) == 0 {
		return ErrInvalidConsent
	}
	s.mu.Lock()
	if s.ended[c.TaskID] {
		s.mu.Unlock()
		return ErrTaskEnded
	}
	if c.GrantedAt == 0 {
		c.GrantedAt = s.now()
	}
	if s.byTask[c.TaskID] == nil {
		s.byTask[c.TaskID] = make(map[domain.ProviderId]domain.Consent)
	}
	stored := cloneConsent(c)
	s.byTask[c.TaskID][c.ProviderID] = stored
	s.mu.Unlock()
	s.emit(domain.EventConsentGranted, map[string]string{
		"task_id": string(c.TaskID), "provider_id": string(c.ProviderID), "scopes": scopesString(c.Scopes),
	})
	return nil
}

// Revoke removes consent immediately for subsequent decisions.
func (s *Store) Revoke(taskID domain.TaskId, providerID domain.ProviderId) error {
	s.mu.Lock()
	if m, ok := s.byTask[taskID]; ok {
		delete(m, providerID)
	}
	s.mu.Unlock()
	s.emit(domain.EventConsentRevoked, map[string]string{
		"task_id": string(taskID), "provider_id": string(providerID),
	})
	return nil
}

// ActiveFor returns the consent for taskID/providerID only when the task is
// active and the consent's scopes include scope.
func (s *Store) ActiveFor(taskID domain.TaskId, providerID domain.ProviderId, scope domain.ConsentScope) (*domain.Consent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended[taskID] {
		return nil, false
	}
	c, ok := s.byTask[taskID][providerID]
	if !ok {
		return nil, false
	}
	for _, sc := range c.Scopes {
		if sc == scope {
			out := cloneConsent(c)
			return &out, true
		}
	}
	return nil, false
}

// HasAny reports whether any active consent exists for taskID/providerID.
func (s *Store) HasAny(taskID domain.TaskId, providerID domain.ProviderId) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended[taskID] {
		return false
	}
	_, ok := s.byTask[taskID][providerID]
	return ok
}

// HasConsent satisfies orchestrator.ConsentChecker (existence check only;
// scope checks happen at the gateway/context layer).
func (s *Store) HasConsent(_ context.Context, taskID domain.TaskId, providerID domain.ProviderId) (bool, error) {
	return s.HasAny(taskID, providerID), nil
}

// Active returns all active consents for taskID (for observability/tests).
func (s *Store) Active(taskID domain.TaskId) []domain.Consent {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended[taskID] {
		return nil
	}
	var out []domain.Consent
	for _, c := range s.byTask[taskID] {
		out = append(out, cloneConsent(c))
	}
	return out
}

// ExpireTask ends the task and drops every consent for it. Consent never
// carries across tasks: a later task starts with none.
func (s *Store) ExpireTask(taskID domain.TaskId) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.byTask[taskID])
	delete(s.byTask, taskID)
	s.ended[taskID] = true
	return n
}

// List returns every active consent across tasks in stable task/provider
// order, for the user-facing consent ledger.
func (s *Store) List() []domain.Consent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Consent
	for taskID, m := range s.byTask {
		if s.ended[taskID] {
			continue
		}
		for _, c := range m {
			out = append(out, cloneConsent(c))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TaskID != out[j].TaskID {
			return out[i].TaskID < out[j].TaskID
		}
		return out[i].ProviderID < out[j].ProviderID
	})
	return out
}
