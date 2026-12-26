// Package interruption implements ascii/core/interruption.ascii: Esc, stop,
// takeover and held input pause immediately and invalidate tokens; injection
// is suppressed while the user holds the input devices; release stays paused
// by default (opt-in resume-on-release per task).
package interruption

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/policy"
	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
)

// Service coordinates user interruption with run control and policy.
type Service struct {
	ctl   *runcontrol.Controller
	pol   *policy.Policy
	bus   *eventbus.Bus
	clock func() int64

	mu              sync.Mutex
	heldInput       map[domain.RunId]bool
	resumeOnRelease map[domain.RunId]bool
}

// New wires an interruption service. bus and clock are optional.
func New(ctl *runcontrol.Controller, pol *policy.Policy, bus *eventbus.Bus, clock func() int64) *Service {
	if clock == nil {
		clock = func() int64 { return time.Now().Unix() }
	}
	return &Service{
		ctl: ctl, pol: pol, bus: bus, clock: clock,
		heldInput: map[domain.RunId]bool{}, resumeOnRelease: map[domain.RunId]bool{},
	}
}

// SetResumeOnRelease enables or disables the per-task opt-in that lets a run
// continue when the user releases held input (default off).
func (s *Service) SetResumeOnRelease(runID domain.RunId, allow bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resumeOnRelease[runID] = allow
}

// InjectionAllowed reports whether agent input injection is permitted right
// now: the run must be Running and input must not be held by the user.
func (s *Service) InjectionAllowed(runID domain.RunId) bool {
	s.mu.Lock()
	held := s.heldInput[runID]
	s.mu.Unlock()
	if held {
		return false
	}
	st, err := s.ctl.State(runID)
	return err == nil && st == domain.RunStateRunning
}

func (s *Service) emit(typ domain.RunEventType, payload map[string]string) {
	if s.bus == nil {
		return
	}
	_ = s.bus.Publish(domain.RunEvent{Type: typ, At: s.clock(), Payload: payload})
}

// Interrupt handles one interruption event for a run.
func (s *Service) Interrupt(ctx context.Context, runID domain.RunId, kind domain.InterruptionKind) (domain.RunState, error) {
	switch kind {
	case domain.InterruptEsc, domain.InterruptStopCommand, domain.InterruptTakeover:
		if s.pol != nil {
			if err := s.pol.InvalidateAll(ctx, runID, string(kind)); err != nil {
				return "", err
			}
		}
		st, err := s.ctl.OnPause(runID, domain.PauseAwaitingReview)
		if err != nil {
			return st, err
		}
		s.emit(domain.EventPaused, map[string]string{"run_id": string(runID), "reason": string(kind)})
		if kind == domain.InterruptTakeover {
			s.emit(domain.EventHandoffStarted, map[string]string{"run_id": string(runID), "reason": "takeover"})
		}
		return st, nil
	case domain.InterruptInputHeld:
		s.mu.Lock()
		s.heldInput[runID] = true
		s.mu.Unlock()
		if s.pol != nil {
			if err := s.pol.InvalidateAll(ctx, runID, "input_held"); err != nil {
				return "", err
			}
		}
		st, err := s.ctl.OnPause(runID, domain.PauseNeedsReview)
		if err != nil {
			return st, err
		}
		s.emit(domain.EventHandoffStarted, map[string]string{"run_id": string(runID), "reason": "input_held"})
		return st, nil
	case domain.InterruptInputRelease:
		s.mu.Lock()
		s.heldInput[runID] = false
		allow := s.resumeOnRelease[runID]
		s.mu.Unlock()
		if !allow {
			// Default: release stays paused awaiting an explicit decision.
			return s.ctl.State(runID)
		}
		// Opt-in resume-on-release: continue only from a pause; other states
		// are returned unchanged by run-control.
		st, err := s.ctl.Resume(runID, nil)
		if errors.Is(err, runcontrol.ErrAdjustmentRequired) || errors.Is(err, runcontrol.ErrNotPaused) {
			return s.ctl.State(runID)
		}
		if err != nil {
			return st, err
		}
		s.emit(domain.EventResumed, map[string]string{"run_id": string(runID), "reason": "input_released"})
		return st, nil
	default:
		return s.ctl.State(runID)
	}
}
