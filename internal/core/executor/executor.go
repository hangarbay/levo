// Package executor implements ascii/core/action-executor.ascii: consume the
// approval token atomically before dispatch, check the action kind, record
// checkpoints, verify the postcondition, and never replay an OS action whose
// outcome is unknown.
package executor

import (
	"context"
	"errors"
	"fmt"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
)

var (
	// ErrUnsupportedAction is returned for an action kind the driver cannot perform.
	ErrUnsupportedAction = errors.New("executor: unsupported action kind")
	// ErrPostconditionUnverified is returned when the expected result cannot be observed.
	ErrPostconditionUnverified = errors.New("executor: postcondition unverified")
)

// Policy is the approval authority subset the executor calls.
type Policy interface {
	Consume(ctx context.Context, handle domain.TokenHandle, fresh domain.Observation) (domain.ApprovalToken, error)
}

// CheckpointStore persists intent and outcome checkpoints.
type CheckpointStore interface {
	SaveCheckpoint(ctx context.Context, cp domain.Checkpoint) error
}

// Request is one approved action to execute.
type Request struct {
	RunID  domain.RunId
	Action domain.Action
	Handle domain.TokenHandle
	Fresh  domain.Observation
	// Postcondition decides whether the after-observation satisfies the
	// action. A nil Postcondition accepts any successful observation.
	Postcondition func(before, after domain.Observation) bool
}

// Executor performs approved actions through the OS driver boundary.
type Executor struct {
	policy Policy
	drv    driver.Driver
	store  CheckpointStore
}

// New wires an executor.
func New(policy Policy, drv driver.Driver, store CheckpointStore) *Executor {
	return &Executor{policy: policy, drv: drv, store: store}
}

// Ambiguous reports whether a stored checkpoint represents an action whose
// outcome is unknown (an intent checkpoint with no outcome). Such a step must
// be paused for review and never replayed.
func Ambiguous(cp *domain.Checkpoint) bool {
	return cp != nil && cp.Action != nil && cp.Outcome == nil
}

// Execute consumes the approval token exactly once and dispatches the action.
//
// Order matters and is part of the contract:
//  1. unsupported action kinds are refused BEFORE consuming the token;
//  2. policy.Consume verifies drift/expiry and atomically consumes the token,
//     durably, before anything is dispatched;
//  3. an intent checkpoint is written before dispatch;
//  4. the driver injects the action (the driver refuses a missing target);
//  5. a fresh observation verifies the postcondition; failure pauses the step.
func (e *Executor) Execute(ctx context.Context, req Request) (domain.StepOutcome, error) {
	if req.RunID == "" || req.Action.ActionID == "" {
		return "", errors.New("executor: run id and action id are required")
	}
	if !e.drv.Supports(req.Action.Kind) {
		return domain.OutcomeSkipped, fmt.Errorf("%w: %s", ErrUnsupportedAction, req.Action.Kind)
	}

	// Authoritative atomic gate: drift, expiry, single use.
	if _, err := e.policy.Consume(ctx, req.Handle, req.Fresh); err != nil {
		return "", err
	}

	// Intent checkpoint: the token is consumed and the outcome is now unknown.
	intent := domain.Checkpoint{
		RunID: req.RunID, StepID: req.Action.ActionID,
		Observation: &req.Fresh, Action: &req.Action, TokenID: &req.Handle,
	}
	if e.store != nil {
		if err := e.store.SaveCheckpoint(ctx, intent); err != nil {
			// Nothing was dispatched; the consumed token plus missing outcome
			// is an ambiguous step that recovery pauses for review.
			return domain.OutcomePausedForReview, fmt.Errorf("executor: intent checkpoint: %w", err)
		}
	}

	if err := e.drv.Inject(ctx, req.Action); err != nil {
		outcome := domain.OutcomeFailed
		saveErr := e.recordOutcome(ctx, req, outcome, nil)
		if errors.Is(err, driver.ErrTargetGone) {
			return outcome, errors.Join(fmt.Errorf("%w: %v", driver.ErrTargetGone, err), saveErr)
		}
		return outcome, errors.Join(err, saveErr)
	}

	after, err := e.drv.Observe(ctx, driver.ObserveRequest{DisplayID: req.Action.Target.DisplayID})
	if err != nil {
		outcome := domain.OutcomePausedForReview
		saveErr := e.recordOutcome(ctx, req, outcome, nil)
		return outcome, errors.Join(fmt.Errorf("%w: observation failed: %v", ErrPostconditionUnverified, err), saveErr)
	}
	verify := req.Postcondition
	if verify == nil {
		verify = func(_, after domain.Observation) bool { return after.ScreenDigest != "" }
	}
	if !verify(req.Fresh, after.Digest) {
		outcome := domain.OutcomePausedForReview
		saveErr := e.recordOutcome(ctx, req, outcome, &after.Digest)
		return outcome, errors.Join(ErrPostconditionUnverified, saveErr)
	}
	if saveErr := e.recordOutcome(ctx, req, domain.OutcomeExecuted, &after.Digest); saveErr != nil {
		// The action did run; report the persistence failure so the caller
		// records it without re-executing the action.
		return domain.OutcomeExecuted, fmt.Errorf("executor: outcome checkpoint: %w", saveErr)
	}
	return domain.OutcomeExecuted, nil
}

// recordOutcome persists the outcome checkpoint; nil when the store is nil.
func (e *Executor) recordOutcome(ctx context.Context, req Request, outcome domain.StepOutcome, after *domain.Observation) error {
	if e.store == nil {
		return nil
	}
	cp := domain.Checkpoint{
		RunID: req.RunID, StepID: req.Action.ActionID,
		Action: &req.Action, Outcome: &outcome, Observation: after,
	}
	if err := e.store.SaveCheckpoint(ctx, cp); err != nil {
		return fmt.Errorf("executor: outcome checkpoint: %w", err)
	}
	return nil
}
