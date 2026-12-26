// Package runcontrol implements the contract in ascii/core/run-control.ascii:
// run budgets, pause states, and the explicit resume rules.
package runcontrol

import (
	"errors"
	"sync"
	"time"

	"github.com/hangarbay/levo/internal/domain"
)

var (
	// ErrUnknownRun is returned for operations on an unknown run.
	ErrUnknownRun = errors.New("runcontrol: unknown run")
	// ErrRunExists is returned when starting a run id twice.
	ErrRunExists = errors.New("runcontrol: run already exists")
	// ErrInvalidBudget is returned for a budget with non-positive limits.
	ErrInvalidBudget = errors.New("runcontrol: invalid budget")
	// ErrRunClosed is returned for operations on Ended or Cancelled runs.
	ErrRunClosed = errors.New("runcontrol: run is closed")
	// ErrNotPaused is returned when resuming a run that is not paused.
	ErrNotPaused = errors.New("runcontrol: run is not paused")
	// ErrNotRunning is returned by OnStep/OnRetry when the run is not Running.
	ErrNotRunning = errors.New("runcontrol: run is not running")
	// ErrAdjustmentRequired is returned when a budget pause is resumed without
	// an adjustment covering the exceeded limit. The run stays paused.
	ErrAdjustmentRequired = errors.New("runcontrol: adjustment covering the exceeded limit is required")
)

// Limit names used in BudgetHit payloads and ExceededLimit.
const (
	LimitMaxSteps         = "max_steps"
	LimitWallClockSeconds = "wall_clock_seconds"
	LimitCostMilli        = "cost_milli"
	LimitMaxRetries       = "max_retries"
)

// Clock is the minimal time source the controller needs.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

type run struct {
	state     domain.RunState
	reason    *domain.PauseReason
	budget    domain.RunBudget
	usage     domain.Usage
	steps     int
	retries   int
	startedAt time.Time
	exceeded  string
}

// Controller owns run state and budgets. It is safe for concurrent use.
type Controller struct {
	mu    sync.Mutex
	clock Clock
	runs  map[domain.RunId]*run
}

// New returns a Controller using clock (system clock when nil).
func New(clock Clock) *Controller {
	if clock == nil {
		clock = systemClock{}
	}
	return &Controller{clock: clock, runs: make(map[domain.RunId]*run)}
}

func validBudget(b domain.RunBudget) bool {
	return b.MaxSteps > 0 && b.WallClockSeconds > 0 && b.CostMilli >= 0 && b.MaxRetries >= 0
}

// Start creates a run in state Running with the given budget.
func (c *Controller) Start(id domain.RunId, budget domain.RunBudget) (domain.RunState, error) {
	if !validBudget(budget) {
		return "", ErrInvalidBudget
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.runs[id]; ok {
		return "", ErrRunExists
	}
	c.runs[id] = &run{state: domain.RunStateRunning, budget: budget, startedAt: c.clock.Now()}
	return domain.RunStateRunning, nil
}

// OnStep records one step and its usage, then reports whether a budget limit
// was exceeded. Exceeding a limit transitions to BudgetPaused and names the
// exceeded limit (Limit* constants).
func (c *Controller) OnStep(id domain.RunId, delta domain.Usage) (domain.RunState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return "", ErrUnknownRun
	}
	if r.state != domain.RunStateRunning {
		return r.state, ErrNotRunning
	}
	r.steps++
	r.usage.TokensIn += delta.TokensIn
	r.usage.TokensOut += delta.TokensOut
	r.usage.CostMilli += delta.CostMilli
	c.evaluate(id, r)
	return r.state, nil
}

// OnRetry records one retry and reports whether max_retries was exceeded.
func (c *Controller) OnRetry(id domain.RunId) (domain.RunState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return "", ErrUnknownRun
	}
	if r.state != domain.RunStateRunning {
		return r.state, ErrNotRunning
	}
	r.retries++
	if r.retries > r.budget.MaxRetries {
		c.budgetPause(r, LimitMaxRetries)
	} else {
		c.evaluate(id, r)
	}
	return r.state, nil
}

// evaluate checks steps, elapsed time, and cost in that order.
func (c *Controller) evaluate(_ domain.RunId, r *run) {
	if r.steps > r.budget.MaxSteps {
		c.budgetPause(r, LimitMaxSteps)
		return
	}
	elapsed := c.clock.Now().Sub(r.startedAt)
	if elapsed.Seconds() > float64(r.budget.WallClockSeconds) {
		c.budgetPause(r, LimitWallClockSeconds)
		return
	}
	if r.budget.CostMilli > 0 && r.usage.CostMilli > r.budget.CostMilli {
		c.budgetPause(r, LimitCostMilli)
	}
}

func (c *Controller) budgetPause(r *run, limit string) {
	r.state = domain.RunStateBudgetPaused
	reason := domain.PauseBudgetHit
	r.reason = &reason
	r.exceeded = limit
}

// OnPause transitions a run to the paused state for reason. Reason maps as:
// AwaitingReview -> AwaitingReview; BudgetHit -> BudgetPaused; NeedsReview ->
// NeedsReview; BackPressure -> NeedsReview (with reason BackPressure).
func (c *Controller) OnPause(id domain.RunId, reason domain.PauseReason) (domain.RunState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return "", ErrUnknownRun
	}
	if r.state == domain.RunStateEnded || r.state == domain.RunStateCancelled {
		return r.state, ErrRunClosed
	}
	switch reason {
	case domain.PauseAwaitingReview:
		r.state = domain.RunStateAwaitingReview
	case domain.PauseBudgetHit:
		r.state = domain.RunStateBudgetPaused
		if r.exceeded == "" {
			r.exceeded = "manual"
		}
	case domain.PauseNeedsReview, domain.PauseBackPressure:
		r.state = domain.RunStateNeedsReview
	default:
		return r.state, errors.New("runcontrol: unknown pause reason")
	}
	rr := reason
	r.reason = &rr
	return r.state, nil
}

// Resume applies the contract's resume rules:
//   - BudgetPaused resumes only when adjustment extends the specific limit
//     that was exceeded; otherwise it stays paused with ErrAdjustmentRequired.
//   - AwaitingReview and NeedsReview (including BackPressure) resume after an
//     explicit user decision; timeout never resumes by itself because nothing
//     calls Resume automatically.
//   - Running returns ErrNotPaused; closed runs return ErrRunClosed.
func (c *Controller) Resume(id domain.RunId, adjustment *domain.BudgetAdjustment) (domain.RunState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return "", ErrUnknownRun
	}
	switch r.state {
	case domain.RunStateEnded, domain.RunStateCancelled:
		return r.state, ErrRunClosed
	case domain.RunStateRunning:
		return r.state, ErrNotPaused
	case domain.RunStateAwaitingReview, domain.RunStateNeedsReview:
		r.state = domain.RunStateRunning
		r.reason = nil
		return r.state, nil
	case domain.RunStateBudgetPaused:
		if !adjustmentCovers(r, c, adjustment) {
			return r.state, ErrAdjustmentRequired
		}
		c.applyAdjustment(r, adjustment)
		r.state = domain.RunStateRunning
		r.reason = nil
		r.exceeded = ""
		return r.state, nil
	default:
		return r.state, errors.New("runcontrol: unknown state")
	}
}

// adjustmentCovers reports whether adjustment extends the exceeded limit far
// enough that the run can continue without immediately pausing again.
func adjustmentCovers(r *run, c *Controller, adj *domain.BudgetAdjustment) bool {
	if adj == nil {
		return false
	}
	switch r.exceeded {
	case LimitMaxSteps:
		return adj.Steps != nil && *adj.Steps >= r.steps && *adj.Steps > r.budget.MaxSteps
	case LimitWallClockSeconds:
		elapsed := int64(c.clock.Now().Sub(r.startedAt).Seconds())
		return adj.WallClockSeconds != nil && *adj.WallClockSeconds >= elapsed && *adj.WallClockSeconds > r.budget.WallClockSeconds
	case LimitCostMilli:
		return adj.CostMilli != nil && *adj.CostMilli >= r.usage.CostMilli && *adj.CostMilli > r.budget.CostMilli
	case LimitMaxRetries:
		return adj.MaxRetries != nil && *adj.MaxRetries >= r.retries && *adj.MaxRetries > r.budget.MaxRetries
	default:
		// A manual BudgetHit pause has no numeric limit to extend.
		return false
	}
}

func (c *Controller) applyAdjustment(r *run, adj *domain.BudgetAdjustment) {
	switch r.exceeded {
	case LimitMaxSteps:
		r.budget.MaxSteps = *adj.Steps
	case LimitWallClockSeconds:
		r.budget.WallClockSeconds = *adj.WallClockSeconds
	case LimitCostMilli:
		r.budget.CostMilli = *adj.CostMilli
	case LimitMaxRetries:
		r.budget.MaxRetries = *adj.MaxRetries
	}
}

// Cancel moves the run to Cancelled.
func (c *Controller) Cancel(id domain.RunId) (domain.RunState, error) {
	return c.closeRun(id, domain.RunStateCancelled)
}

// End moves the run to Ended.
func (c *Controller) End(id domain.RunId) (domain.RunState, error) {
	return c.closeRun(id, domain.RunStateEnded)
}

func (c *Controller) closeRun(id domain.RunId, final domain.RunState) (domain.RunState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return "", ErrUnknownRun
	}
	if r.state == domain.RunStateEnded || r.state == domain.RunStateCancelled {
		return r.state, ErrRunClosed
	}
	r.state = final
	r.reason = nil
	return r.state, nil
}

// State returns the current run state.
func (c *Controller) State(id domain.RunId) (domain.RunState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return "", ErrUnknownRun
	}
	return r.state, nil
}

// ExceededLimit returns the limit name that caused the current budget pause,
// or "" when the run is not budget-paused.
func (c *Controller) ExceededLimit(id domain.RunId) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return "", ErrUnknownRun
	}
	return r.exceeded, nil
}

// PauseReason returns the reason for the current pause, or nil when Running.
func (c *Controller) PauseReason(id domain.RunId) (*domain.PauseReason, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return nil, ErrUnknownRun
	}
	if r.reason == nil {
		return nil, nil
	}
	reason := *r.reason
	return &reason, nil
}

// RunSnapshot is a point-in-time view of a run for surfaces.
type RunSnapshot struct {
	State          domain.RunState
	Reason         *domain.PauseReason
	Budget         domain.RunBudget
	Usage          domain.Usage
	Steps          int
	Retries        int
	ElapsedSeconds int64
	ExceededLimit  string
}

// Snapshot returns the run's state, budget, usage, and elapsed time so
// surfaces can render the budget line without touching controller internals.
func (c *Controller) Snapshot(id domain.RunId) (RunSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return RunSnapshot{}, ErrUnknownRun
	}
	out := RunSnapshot{
		State:          r.state,
		Budget:         r.budget,
		Usage:          r.usage,
		Steps:          r.steps,
		Retries:        r.retries,
		ElapsedSeconds: int64(c.clock.Now().Sub(r.startedAt).Seconds()),
		ExceededLimit:  r.exceeded,
	}
	if r.reason != nil {
		reason := *r.reason
		out.Reason = &reason
	}
	return out, nil
}

// Budget returns the run's current budget (after any adjustments).
func (c *Controller) Budget(id domain.RunId) (domain.RunBudget, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return domain.RunBudget{}, ErrUnknownRun
	}
	return r.budget, nil
}

// Steps reports how many steps were recorded.
func (c *Controller) Steps(id domain.RunId) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.runs[id]
	if !ok {
		return 0, ErrUnknownRun
	}
	return r.steps, nil
}
