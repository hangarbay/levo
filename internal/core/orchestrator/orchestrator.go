// Package orchestrator implements the contract in
// ascii/core/session-orchestrator.ascii: RunLifecycle (start, steer, review,
// pause, cancel, resume) over the local store, event bus and run control.
//
// Safety and audit events are never dropped. When the event bus reports
// back-pressure, the event is preserved in an ordered outbox, the run pauses
// with reason BackPressure, and the operation reports the back-pressure to its
// caller. Terminal events (RunEnded) keep the bus's active-run count raised
// until they are actually delivered, so the audit subscriber stays protected.
// Flush retries pending events in order; Resume refuses to resume while any
// event is still pending.
package orchestrator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
)

var (
	// ErrInvalidCommand is returned when a RunCommand is missing required
	// fields for its kind (goal, privacy_zone, budget, run id, note, review).
	ErrInvalidCommand = errors.New("orchestrator: invalid command")
	// ErrConsentRequired is returned when a CloudOptIn task starts without
	// per-task consent for every allowed provider.
	ErrConsentRequired = errors.New("orchestrator: per-task consent required")
	// ErrInvalidState is returned when a command is not valid in the run's
	// current state.
	ErrInvalidState = errors.New("orchestrator: invalid run state for command")
	// ErrEventsPending is returned when an operation needs the pending-event
	// outbox to be empty but the bus is still applying back-pressure.
	ErrEventsPending = errors.New("orchestrator: events pending delivery; drain the bus and flush")
)

// Clock is the minimal time source for event timestamps.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// Store is the subset of storage.local-store the orchestrator uses.
type Store interface {
	SaveCheckpoint(context.Context, domain.Checkpoint) error
	InvalidateUnconsumedTokens(context.Context, domain.RunId) (int, error)
}

// ConsentChecker answers whether a per-task consent exists for a provider.
// The concrete implementation is storage.consent-store (Phase 2).
type ConsentChecker interface {
	HasConsent(ctx context.Context, taskID domain.TaskId, providerID domain.ProviderId) (bool, error)
}

// Loop receives commands for the active agent loop. Phase 1 has no real loop;
// later phases wire core.agent-loop here.
type Loop interface {
	Deliver(ctx context.Context, runID domain.RunId, cmd domain.RunCommand) error
}

type runRecord struct {
	taskID domain.TaskId
	zone   domain.PrivacyZone
	budget domain.RunBudget
}

type pendingKind int

const (
	pendingEventKind pendingKind = iota
	pendingCommandKind
)

// pendingEntry is one item preserved after a back-pressure failure. Entries
// are delivered in FIFO order: events are published to the bus, commands are
// handed to the agent loop. A Start command therefore always follows its
// TaskStarted event.
type pendingEntry struct {
	kind     pendingKind
	runID    domain.RunId
	evt      domain.RunEvent
	terminal bool // run is closed; do not try to pause it
	endRun   bool // call bus.RunEnded after successful delivery
	cmd      domain.RunCommand
}

// Orchestrator owns run lifecycle. It is safe for concurrent use.
type Orchestrator struct {
	store   Store
	bus     *eventbus.Bus
	ctl     *runcontrol.Controller
	consent ConsentChecker
	clock   Clock

	mu      sync.Mutex
	runs    map[domain.RunId]*runRecord
	loop    Loop
	pending []pendingEntry
}

// New wires an orchestrator. consent may be nil for LocalOnly-only tests;
// starting a CloudOptIn run without a consent checker returns
// ErrConsentRequired.
func New(st Store, bus *eventbus.Bus, ctl *runcontrol.Controller, consent ConsentChecker, clock Clock) *Orchestrator {
	if clock == nil {
		clock = systemClock{}
	}
	return &Orchestrator{
		store: st, bus: bus, ctl: ctl, consent: consent, clock: clock,
		runs: make(map[domain.RunId]*runRecord),
	}
}

// SetLoop registers the agent loop that receives delivered commands.
func (o *Orchestrator) SetLoop(loop Loop) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.loop = loop
}

func (o *Orchestrator) deliver(ctx context.Context, runID domain.RunId, cmd domain.RunCommand) error {
	o.mu.Lock()
	loop := o.loop
	o.mu.Unlock()
	if loop == nil {
		return nil
	}
	return loop.Deliver(ctx, runID, cmd)
}

func newRunID() (domain.RunId, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("orchestrator: run id: %w", err)
	}
	return domain.RunId("run-" + hex.EncodeToString(b[:])), nil
}

// flushLocked delivers pending entries in FIFO order and stops at the first
// failure: a back-pressure error for events, a loop error for commands. An
// entry is removed only after it was delivered, so nothing is lost and nothing
// is delivered twice. Callers must hold o.mu.
func (o *Orchestrator) flushLocked(ctx context.Context) error {
	for len(o.pending) > 0 {
		head := o.pending[0]
		switch head.kind {
		case pendingEventKind:
			if err := o.bus.Publish(head.evt); err != nil {
				return err
			}
			if head.endRun {
				o.bus.RunEnded()
			}
		case pendingCommandKind:
			if o.loop != nil {
				if err := o.loop.Deliver(ctx, head.runID, head.cmd); err != nil {
					return err
				}
			}
		}
		o.pending = o.pending[1:]
	}
	return nil
}

// enqueueCommandLocked appends a command to the outbox. Callers must hold o.mu.
func (o *Orchestrator) enqueueCommandLocked(runID domain.RunId, cmd domain.RunCommand) {
	o.pending = append(o.pending, pendingEntry{kind: pendingCommandKind, runID: runID, cmd: cmd})
}

// emit publishes a run event without ever dropping it. Earlier pending entries
// are flushed first to keep FIFO order. If the bus reports BackPressure, the
// event is appended to the outbox, the run is paused with reason BackPressure
// (unless it is already terminal), and the back-pressure error is returned so
// the caller does not treat the transition as fully delivered.
func (o *Orchestrator) emit(ctx context.Context, runID domain.RunId, typ domain.RunEventType, payload map[string]string, terminal, endRun bool) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if payload == nil {
		payload = map[string]string{}
	}
	evt := domain.RunEvent{Type: typ, At: o.clock.Now().UTC().Unix(), Payload: payload}
	err := o.flushLocked(ctx)
	if err == nil {
		err = o.bus.Publish(evt)
	}
	if err != nil {
		o.pending = append(o.pending, pendingEntry{kind: pendingEventKind, runID: runID, evt: evt, terminal: terminal, endRun: endRun})
		if !terminal {
			_, _ = o.ctl.OnPause(runID, domain.PauseBackPressure)
		}
		return err
	}
	if endRun {
		o.bus.RunEnded()
	}
	return nil
}

// Flush retries pending entries in order: undelivered events are published,
// then queued commands (such as a Start held behind its TaskStarted event) are
// handed to the loop exactly once. It returns the first error while the outbox
// cannot drain, or nil once it is empty.
func (o *Orchestrator) Flush(ctx context.Context) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.flushLocked(ctx)
}

// PendingEvents reports how many events are waiting in the outbox.
func (o *Orchestrator) PendingEvents() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, e := range o.pending {
		if e.kind == pendingEventKind {
			n++
		}
	}
	return n
}

// PendingCommands reports how many loop commands are waiting in the outbox.
func (o *Orchestrator) PendingCommands() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, e := range o.pending {
		if e.kind == pendingCommandKind {
			n++
		}
	}
	return n
}

// Start handles RunCommandKind Start: validates the command, checks per-task
// consent for cloud zones, starts the run, persists the initial checkpoint
// before the first model call, emits TaskStarted, and delivers the command.
// If TaskStarted hits back-pressure, the run is paused and the BackPressure
// error is returned together with the created run id.
func (o *Orchestrator) Start(ctx context.Context, cmd domain.RunCommand) (domain.RunId, error) {
	if cmd.Kind != domain.CommandStart || cmd.Goal == nil || cmd.PrivacyZone == nil || cmd.Budget == nil {
		return "", ErrInvalidCommand
	}
	runID, err := newRunID()
	if err != nil {
		return "", err
	}
	taskID := domain.TaskId(runID)
	if cmd.TaskID != nil && *cmd.TaskID != "" {
		// The task may come from the task queue; per-task consent is granted
		// for that task before the run starts.
		taskID = *cmd.TaskID
	}
	if err := o.checkConsent(ctx, taskID, cmd.PrivacyZone); err != nil {
		return "", err
	}
	if _, err := o.ctl.Start(runID, *cmd.Budget); err != nil {
		if errors.Is(err, runcontrol.ErrInvalidBudget) {
			return "", ErrInvalidCommand
		}
		return "", err
	}
	o.mu.Lock()
	o.runs[runID] = &runRecord{taskID: taskID, zone: *cmd.PrivacyZone, budget: *cmd.Budget}
	o.mu.Unlock()

	// Initial checkpoint is persisted before any model call can happen.
	if err := o.store.SaveCheckpoint(ctx, domain.Checkpoint{RunID: runID, StepID: "initial"}); err != nil {
		_, _ = o.ctl.Cancel(runID)
		return "", err
	}
	o.bus.RunStarted()
	if err := o.emit(ctx, runID, domain.EventTaskStarted, map[string]string{
		"run_id": string(runID), "goal": *cmd.Goal, "zone": string(cmd.PrivacyZone.Mode), "task_id": string(taskID),
	}, false, false); err != nil {
		// The run exists and is paused. The event is preserved in the outbox
		// and the original Start command is queued right behind it so Flush
		// delivers TaskStarted first and then the saved Start goal exactly once.
		o.mu.Lock()
		o.enqueueCommandLocked(runID, cmd)
		o.mu.Unlock()
		return runID, err
	}
	if err := o.deliver(ctx, runID, cmd); err != nil {
		return runID, err
	}
	return runID, nil
}

func (o *Orchestrator) checkConsent(ctx context.Context, taskID domain.TaskId, zone *domain.PrivacyZone) error {
	if zone.Mode == domain.PrivacyLocalOnly {
		return nil
	}
	if zone.Mode != domain.PrivacyCloudOptIn || len(zone.AllowedProviders) == 0 || o.consent == nil {
		return ErrConsentRequired
	}
	for _, p := range zone.AllowedProviders {
		ok, err := o.consent.HasConsent(ctx, taskID, p)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: provider %s", ErrConsentRequired, p)
		}
	}
	return nil
}

// Steer delivers a note to a Running run and invalidates every unconsumed
// approval token of the run (new user input invalidates tokens).
func (o *Orchestrator) Steer(ctx context.Context, cmd domain.RunCommand) error {
	if cmd.Kind != domain.CommandSteer || cmd.RunID == nil || cmd.Note == nil {
		return ErrInvalidCommand
	}
	runID := *cmd.RunID
	if !o.known(runID) {
		return runcontrol.ErrUnknownRun
	}
	if st, err := o.ctl.State(runID); err != nil {
		return err
	} else if st != domain.RunStateRunning {
		return ErrInvalidState
	}
	if _, err := o.store.InvalidateUnconsumedTokens(ctx, runID); err != nil {
		return err
	}
	return o.deliver(ctx, runID, cmd)
}

// Review delivers a ReviewDecision to a run in AwaitingReview.
func (o *Orchestrator) Review(ctx context.Context, cmd domain.RunCommand) error {
	if cmd.Kind != domain.CommandReview || cmd.RunID == nil || cmd.Review == nil {
		return ErrInvalidCommand
	}
	runID := *cmd.RunID
	if !o.known(runID) {
		return runcontrol.ErrUnknownRun
	}
	if st, err := o.ctl.State(runID); err != nil {
		return err
	} else if st != domain.RunStateAwaitingReview {
		return ErrInvalidState
	}
	return o.deliver(ctx, runID, cmd)
}

// Pause pauses the run with NeedsReview until an explicit resume. If the
// Paused event hits back-pressure, the run pauses with reason BackPressure and
// the error is returned; the event stays in the outbox for Flush.
func (o *Orchestrator) Pause(ctx context.Context, cmd domain.RunCommand) error {
	if cmd.Kind != domain.CommandPause || cmd.RunID == nil {
		return ErrInvalidCommand
	}
	runID := *cmd.RunID
	if !o.known(runID) {
		return runcontrol.ErrUnknownRun
	}
	st, err := o.ctl.OnPause(runID, domain.PauseNeedsReview)
	if err != nil {
		return err
	}
	if st == domain.RunStateNeedsReview {
		if err := o.emit(ctx, runID, domain.EventPaused, map[string]string{"run_id": string(runID), "reason": string(domain.PauseNeedsReview)}, false, false); err != nil {
			return err
		}
	}
	return nil
}

// Cancel invalidates unconsumed tokens and moves the run to Cancelled, then
// emits the terminal RunEnded event. The bus's active-run count is lowered
// only after RunEnded is actually delivered: on back-pressure the event stays
// in the outbox, the audit subscriber remains protected, and the error is
// returned. Call Flush after draining to complete delivery.
func (o *Orchestrator) Cancel(ctx context.Context, cmd domain.RunCommand) error {
	if cmd.Kind != domain.CommandCancel || cmd.RunID == nil {
		return ErrInvalidCommand
	}
	runID := *cmd.RunID
	if !o.known(runID) {
		return runcontrol.ErrUnknownRun
	}
	if _, err := o.store.InvalidateUnconsumedTokens(ctx, runID); err != nil {
		return err
	}
	if _, err := o.ctl.Cancel(runID); err != nil {
		return err
	}
	if err := o.emit(ctx, runID, domain.EventRunEnded, map[string]string{"run_id": string(runID), "task_id": o.taskIDOf(runID), "reason": "cancelled"}, true, true); err != nil {
		// RunEnded is preserved in the outbox and the bus still counts the run
		// as active, so the audit subscriber stays protected until delivery.
		return err
	}
	return o.deliver(ctx, runID, cmd)
}

// Complete ends a run that reached its goal: the run moves to Ended, RunEnded
// (reason completed) is delivered through the outbox, and the bus's active-run
// count is lowered only after that terminal event is delivered.
func (o *Orchestrator) Complete(ctx context.Context, runID domain.RunId) error {
	if !o.known(runID) {
		return runcontrol.ErrUnknownRun
	}
	if _, err := o.ctl.End(runID); err != nil {
		return err
	}
	return o.emit(ctx, runID, domain.EventRunEnded, map[string]string{"run_id": string(runID), "task_id": o.taskIDOf(runID), "reason": "completed"}, true, true)
}

// Resume delegates to run-control. Pending events must be delivered first:
// while the outbox cannot drain, Resume returns ErrEventsPending and the run
// stays paused. Budget pauses need the specific-limit adjustment; review and
// back-pressure pauses need only the explicit call. If the Resumed event hits
// back-pressure afterwards, the run pauses again with reason BackPressure and
// the error is returned.
func (o *Orchestrator) Resume(ctx context.Context, cmd domain.RunCommand) error {
	if cmd.Kind != domain.CommandResume || cmd.RunID == nil {
		return ErrInvalidCommand
	}
	runID := *cmd.RunID
	if !o.known(runID) {
		return runcontrol.ErrUnknownRun
	}
	o.mu.Lock()
	err := o.flushLocked(ctx)
	o.mu.Unlock()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrEventsPending, err)
	}
	if _, err := o.ctl.Resume(runID, cmd.Adjustment); err != nil {
		return err
	}
	if err := o.emit(ctx, runID, domain.EventResumed, map[string]string{"run_id": string(runID)}, false, false); err != nil {
		return err
	}
	return o.deliver(ctx, runID, cmd)
}

func (o *Orchestrator) taskIDOf(runID domain.RunId) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if r, ok := o.runs[runID]; ok {
		return string(r.taskID)
	}
	return ""
}

func (o *Orchestrator) known(runID domain.RunId) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, ok := o.runs[runID]
	return ok
}

// State reports the run state.
func (o *Orchestrator) State(runID domain.RunId) (domain.RunState, error) {
	if !o.known(runID) {
		return "", runcontrol.ErrUnknownRun
	}
	return o.ctl.State(runID)
}

// TaskID returns the task id associated with the run (Phase 1 maps one task
// to one run).
func (o *Orchestrator) TaskID(runID domain.RunId) (domain.TaskId, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	r, ok := o.runs[runID]
	if !ok {
		return "", runcontrol.ErrUnknownRun
	}
	return r.taskID, nil
}
