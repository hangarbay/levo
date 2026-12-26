// Package overlay implements ascii/platform/overlay.ascii: agent annotations
// rendered as an ephemeral non-interactive overlay, and user ink captured as a
// pending steer note that only the user can confirm.
package overlay

import (
	"context"
	"errors"
	"sync"

	"github.com/hangarbay/levo/internal/domain"
)

var (
	// ErrInvalidAnnotation is returned for annotations missing an id or kind.
	ErrInvalidAnnotation = errors.New("overlay: annotation id and kind are required")
	// ErrNotUserInk is returned when ingest is called with anything but user ink.
	ErrNotUserInk = errors.New("overlay: only user-authored ink can become a steer note")
	// ErrUnknownPending is returned when confirming an unknown ink note.
	ErrUnknownPending = errors.New("overlay: unknown pending ink note")
)

// Renderer draws annotations above all windows without intercepting input.
type Renderer interface {
	Render(ctx context.Context, taskID domain.TaskId, a domain.Annotation) error
	Clear(ctx context.Context, taskID domain.TaskId) error
}

// PendingSteer is a user-ink annotation waiting for explicit confirmation.
type PendingSteer struct {
	NoteID string
	TaskID domain.TaskId
	Stroke domain.Annotation
}

// Service manages per-task overlays. It is safe for concurrent use.
type Service struct {
	renderer      Renderer
	mu            sync.Mutex
	active        map[domain.TaskId][]domain.Annotation
	pending       map[string]PendingSteer
	pendingByTask map[domain.TaskId][]string
}

// New returns an overlay service using renderer.
func New(renderer Renderer) *Service {
	return &Service{
		renderer:      renderer,
		active:        map[domain.TaskId][]domain.Annotation{},
		pending:       map[string]PendingSteer{},
		pendingByTask: map[domain.TaskId][]string{},
	}
}

// Annotate renders an annotation (agent highlights, arrows, text) for a task.
// Annotations are ephemeral: nothing is persisted, and Clear removes them.
func (s *Service) Annotate(ctx context.Context, taskID domain.TaskId, a domain.Annotation) error {
	if a.AnnotationID == "" || a.Kind == "" {
		return ErrInvalidAnnotation
	}
	if a.CreatedBy == "" {
		a.CreatedBy = domain.AuthorAgent
	}
	if s.renderer != nil {
		if err := s.renderer.Render(ctx, taskID, a); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.active[taskID] = append(s.active[taskID], a)
	s.mu.Unlock()
	return nil
}

// Active returns a copy of the task's current annotations (for tests/UI).
func (s *Service) Active(taskID domain.TaskId) []domain.Annotation {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.Annotation(nil), s.active[taskID]...)
}

// Clear removes every annotation for the task. Callers invoke it on step end,
// pause, or explicit user Clear; overlays never outlive the step that drew them.
func (s *Service) Clear(ctx context.Context, taskID domain.TaskId) error {
	if s.renderer != nil {
		if err := s.renderer.Clear(ctx, taskID); err != nil {
			return err
		}
	}
	s.mu.Lock()
	delete(s.active, taskID)
	s.mu.Unlock()
	return nil
}

// IngestInk renders user ink and records it as a pending steer note. It never
// emits a command or executes anything on its own; only ConfirmInk turns a
// pending note into a steer command, and only the user can confirm.
func (s *Service) IngestInk(ctx context.Context, taskID domain.TaskId, stroke domain.Annotation) (PendingSteer, error) {
	if stroke.Kind != domain.AnnotationInk || stroke.CreatedBy != domain.AuthorUser || stroke.AnnotationID == "" {
		return PendingSteer{}, ErrNotUserInk
	}
	if s.renderer != nil {
		if err := s.renderer.Render(ctx, taskID, stroke); err != nil {
			return PendingSteer{}, err
		}
	}
	p := PendingSteer{NoteID: stroke.AnnotationID, TaskID: taskID, Stroke: stroke}
	s.mu.Lock()
	s.pending[p.NoteID] = p
	s.pendingByTask[taskID] = append(s.pendingByTask[taskID], p.NoteID)
	s.mu.Unlock()
	return p, nil
}

// Pending returns pending user-ink steer notes for a task.
func (s *Service) Pending(taskID domain.TaskId) []PendingSteer {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []PendingSteer
	for _, id := range s.pendingByTask[taskID] {
		if p, ok := s.pending[id]; ok {
			out = append(out, p)
		}
	}
	return out
}

// ConfirmInk is the user's explicit confirmation: it consumes the pending note
// and returns the steer command to deliver through the session orchestrator.
// A note can be confirmed only once.
func (s *Service) ConfirmInk(taskID domain.TaskId, noteID string) (domain.RunCommand, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pending[noteID]
	if !ok || p.TaskID != taskID {
		return domain.RunCommand{}, ErrUnknownPending
	}
	delete(s.pending, noteID)
	ids := s.pendingByTask[taskID]
	for i, id := range ids {
		if id == noteID {
			s.pendingByTask[taskID] = append(ids[:i], ids[i+1:]...)
			break
		}
	}
	note := "User ink annotation"
	if p.Stroke.Target != nil && p.Stroke.Target.App != "" {
		note += " on " + p.Stroke.Target.App
	}
	if p.Stroke.Region != nil && *p.Stroke.Region != "" {
		note += " at " + *p.Stroke.Region
	}
	runID := domain.RunId(taskID) // Phase 5 surfaces map task -> active run explicitly
	return domain.RunCommand{Kind: domain.CommandSteer, RunID: &runID, Note: &note}, nil
}
