// Package agentloop implements ascii/core/agent-loop.ascii: one step is
// observe -> build context -> model gateway -> decide -> issue/check ->
// execute, with review pauses, drift fail-closed, budget checks, and intent
// sourced only from the user channel.
package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	ctxengine "github.com/hangarbay/levo/internal/core/context"
	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/core/executor"
	"github.com/hangarbay/levo/internal/core/policy"
	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/gateway"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/platform/driver"
)

var (
	// ErrRunNotRegistered is returned when a run was never delivered/started.
	ErrRunNotRegistered = errors.New("agentloop: run not registered")
	// ErrNotRunning is returned when RunStep is called for a run that is not Running.
	ErrNotRunning = errors.New("agentloop: run is not running")
	// ErrNoPendingReview is returned when Review/Handoff has nothing to review.
	ErrNoPendingReview = errors.New("agentloop: no pending review")
	// ErrBadActionPlan is returned when the model output looks like JSON but is not a valid action plan.
	ErrBadActionPlan = errors.New("agentloop: invalid action plan JSON")
)

// ConsentSource supplies the task's consents to the context engine.
type ConsentSource interface {
	Active(taskID domain.TaskId) []domain.Consent
}

// Deps are the collaborators of the loop.
type Deps struct {
	Driver   driver.Driver
	Gateway  *gateway.Gateway
	Policy   *policy.Policy
	Executor *executor.Executor
	Control  *runcontrol.Controller
	Bus      *eventbus.Bus
	Consents ConsentSource
	Clock    func() int64
	// Capabilities reports the configured model's declared capabilities. When
	// nil, no optional screen image is requested.
	Capabilities func() []domain.Capability
}

type pendingReview struct {
	handle domain.TokenHandle
	action domain.Action
}

type runState struct {
	taskID       domain.TaskId
	intent       domain.TaskIntent
	zone         domain.PrivacyZone
	screenFrames bool
	steps        int
	pending      *pendingReview
}

// StepResult reports what one RunStep or Review did.
type StepResult struct {
	Outcomes        []domain.StepOutcome
	Done            bool // model returned no actions: goal reached
	Paused          bool // the run is paused (review, budget, or needs review)
	PausedForReview bool // paused with a pending review for the surface
	Note            string
	// Result is the model's textual answer for a completed step (usually when
	// it returned no further actions).
	Result string
}

// Runner drives runs step by step. It implements orchestrator.Loop (Deliver)
// so Start/Steer commands from the orchestrator register runs and update
// intent; it never reads intent from model output.
type Runner struct {
	deps Deps

	mu   sync.Mutex
	runs map[domain.RunId]*runState
}

// New returns a Runner.
func New(d Deps) *Runner {
	if d.Clock == nil {
		d.Clock = func() int64 { return time.Now().Unix() }
	}
	return &Runner{deps: d, runs: map[domain.RunId]*runState{}}
}

// Deliver implements orchestrator.Loop. It registers Start commands, appends
// Steer notes to the user intent, and forgets pending reviews on Cancel.
func (r *Runner) Deliver(_ context.Context, runID domain.RunId, cmd domain.RunCommand) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch cmd.Kind {
	case domain.CommandStart:
		if cmd.Goal == nil || cmd.PrivacyZone == nil {
			return errors.New("agentloop: start requires goal and privacy zone")
		}
		taskID := domain.TaskId(runID)
		if cmd.TaskID != nil && *cmd.TaskID != "" {
			taskID = *cmd.TaskID
		}
		screenFrames := cmd.ScreenFrames != nil && *cmd.ScreenFrames
		r.runs[runID] = &runState{
			taskID: taskID, intent: domain.TaskIntent{Goal: *cmd.Goal}, zone: *cmd.PrivacyZone,
			screenFrames: screenFrames,
		}
	case domain.CommandSteer:
		if st, ok := r.runs[runID]; ok && cmd.Note != nil {
			st.intent.Goal = st.intent.Goal + " | " + *cmd.Note
		}
	case domain.CommandCancel:
		if st, ok := r.runs[runID]; ok {
			st.pending = nil
		}
	}
	return nil
}

// Register registers a run directly (used by tests and non-orchestrator callers).
func (r *Runner) Register(runID domain.RunId, taskID domain.TaskId, goal string, zone domain.PrivacyZone) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs[runID] = &runState{taskID: taskID, intent: domain.TaskIntent{Goal: goal}, zone: zone}
}

// Intent returns a copy of the user-sourced intent for a run.
func (r *Runner) Intent(runID domain.RunId) (domain.TaskIntent, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.runs[runID]
	if !ok {
		return domain.TaskIntent{}, false
	}
	cp := st.intent
	cp.Sends = append([]domain.SendRequest(nil), st.intent.Sends...)
	cp.RequestedChanges = append([]string(nil), st.intent.RequestedChanges...)
	return cp, true
}

// PendingReview returns the action awaiting review, if any.
func (r *Runner) PendingReview(runID domain.RunId) (domain.Action, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.runs[runID]
	if !ok || st.pending == nil {
		return domain.Action{}, false
	}
	return st.pending.action, true
}

// PendingReviewDetail returns the pending review's token handle and action,
// for surfaces that render review metadata such as the expiry countdown.
func (r *Runner) PendingReviewDetail(runID domain.RunId) (domain.TokenHandle, domain.Action, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.runs[runID]
	if !ok || st.pending == nil {
		return "", domain.Action{}, false
	}
	return st.pending.handle, st.pending.action, true
}

func (r *Runner) emit(typ domain.RunEventType, payload map[string]string) {
	if r.deps.Bus == nil {
		return
	}
	_ = r.deps.Bus.Publish(domain.RunEvent{Type: typ, At: r.deps.Clock(), Payload: payload})
}

func localText(obs driver.Observation) string {
	var b strings.Builder
	for _, f := range obs.Fields {
		b.WriteString(f.Path)
		b.WriteString(": ")
		b.WriteString(f.Value)
		b.WriteString("\n")
	}
	if obs.OCRText != "" {
		b.WriteString(obs.OCRText)
	}
	return b.String()
}

// buildModelPrompt puts the user's goal in front of the on-device screen
// context so every provider sees the task, not just observation text.
func buildModelPrompt(goal, screenText string) string {
	goal = strings.TrimSpace(goal)
	screenText = strings.TrimSpace(screenText)
	switch {
	case goal == "" && screenText == "":
		return ""
	case goal == "":
		return screenText
	case screenText == "":
		return goal
	}
	return "Goal: " + goal + "\n\nScreen context:\n" + screenText
}

func toContextCapture(obs driver.Observation) ctxengine.Capture {
	ax := make([]ctxengine.AXField, 0, len(obs.Fields))
	for _, f := range obs.Fields {
		ax = append(ax, ctxengine.AXField{Path: f.Path, Role: f.Role, Value: f.Value})
	}
	return ctxengine.Capture{Digest: obs.Digest, AX: ax, OCRText: obs.OCRText}
}

// RunStep executes one loop step for a Running run.
func (r *Runner) RunStep(ctx context.Context, runID domain.RunId) (StepResult, error) {
	r.mu.Lock()
	st, ok := r.runs[runID]
	if !ok {
		r.mu.Unlock()
		return StepResult{}, ErrRunNotRegistered
	}
	taskID, goal, intent, zone := st.taskID, st.intent.Goal, st.intent, st.zone
	stepNo := st.steps + 1
	st.steps = stepNo
	r.mu.Unlock()

	if state, err := r.deps.Control.State(runID); err != nil || state != domain.RunStateRunning {
		return StepResult{}, ErrNotRunning
	}

	// Per-task consent is read before observation so the driver captures a
	// screen frame only when the user explicitly authorized screen frames and
	// the configured provider declares Vision.
	var consents []domain.Consent
	if r.deps.Consents != nil {
		consents = r.deps.Consents.Active(taskID)
	}
	var caps map[domain.Capability]bool
	if r.deps.Capabilities != nil {
		caps = map[domain.Capability]bool{}
		for _, c := range r.deps.Capabilities() {
			caps[c] = true
		}
	}
	includeImage := st.screenFrames && caps[domain.CapVision] &&
		(zone.Mode == domain.PrivacyLocalOnly || ctxengine.ScreenFramesAllowed(zone, consents))
	requiredCaps := []domain.Capability{domain.CapTextGeneration}
	if includeImage {
		requiredCaps = append(requiredCaps, domain.CapVision)
	}

	// 1. Fresh observation.
	obs, err := r.deps.Driver.Observe(ctx, driver.ObserveRequest{IncludeImage: includeImage})
	if err != nil {
		return StepResult{}, err
	}
	// 2. Context pack: the user goal and, only with zone+consent, redacted
	// screen text and an explicitly authorized screen frame.
	pack := ctxengine.BuildContext(ctxengine.BuildInput{
		RunID: runID, Goal: goal, Capture: toContextCapture(obs), Zone: zone, Consents: consents,
		Image: obs.Image, ImageMIME: obs.ImageMIME,
	})
	screenText := localText(obs)
	modelInput := buildModelPrompt(goal, screenText)

	var modelImage *spi.ChatImage
	if includeImage && len(obs.Image) > 0 && zone.Mode == domain.PrivacyLocalOnly {
		modelImage = &spi.ChatImage{MIME: obs.ImageMIME, Data: obs.Image}
	}
	if pack.Pack.EgressExtract != nil && pack.Pack.EgressExtract.Image != nil {
		modelImage = &spi.ChatImage{MIME: pack.Pack.EgressExtract.Image.MIME, Data: pack.Pack.EgressExtract.Image.Data}
	}
	// 3. Model call through the gateway.
	resp, err := r.deps.Gateway.Complete(ctx, gateway.Call{TaskID: taskID, Request: spi.Request{
		Model: domain.ModelRequest{
			RunID: runID, StepID: domain.StepId(fmt.Sprintf("step-%d", stepNo)),
			ContextDigest: policy.DigestText(modelInput), PrivacyZone: zone,
			RequiredCapabilities: requiredCaps,
		},
		Input:   modelInput,
		Extract: pack.Pack.EgressExtract,
		Image:   modelImage,
	}})
	if err != nil {
		return StepResult{}, err
	}
	// 4. Budget accounting.
	if state, _ := r.deps.Control.OnStep(runID, resp.Usage); state == domain.RunStateBudgetPaused {
		limit, _ := r.deps.Control.ExceededLimit(runID)
		return StepResult{Paused: true, Note: "budget:" + limit}, nil
	}

	// 5. Parse proposed actions.
	thought := ""
	if resp.Thought != nil {
		thought = *resp.Thought
	}
	actions, err := ParseActions(thought)
	if err != nil {
		return StepResult{}, err
	}
	if len(actions) == 0 {
		return StepResult{Done: true, Result: thought}, nil
	}

	// 6. Decide and act.
	var outcomes []domain.StepOutcome
	for _, action := range actions {
		decision := r.deps.Policy.Decide(taskID, action, intent)
		switch decision.Verdict {
		case domain.VerdictDeny:
			outcomes = append(outcomes, domain.OutcomeDenied)
		case domain.VerdictApprove:
			outcome, paused, note := r.act(ctx, runID, taskID, action, obs.Digest, &outcomes, decision)
			_ = note
			if paused {
				return StepResult{Outcomes: outcomes, Paused: true, Note: outcome}, nil
			}
		case domain.VerdictAskUser:
			handle, err := r.deps.Policy.Issue(ctx, runID, action, obs.Digest)
			if err != nil {
				return StepResult{Outcomes: outcomes}, err
			}
			r.deps.Policy.NotePause(runID, r.deps.Clock())
			r.mu.Lock()
			st.pending = &pendingReview{handle: handle, action: action}
			r.mu.Unlock()
			if _, err := r.deps.Control.OnPause(runID, domain.PauseAwaitingReview); err != nil {
				return StepResult{Outcomes: outcomes}, err
			}
			r.emit(domain.EventApprovalRequested, map[string]string{
				"run_id": string(runID), "step_id": string(action.ActionID), "target_app": action.Target.App,
			})
			outcomes = append(outcomes, domain.OutcomePausedForReview)
			return StepResult{Outcomes: outcomes, Paused: true, PausedForReview: true, Note: "review:" + decision.Reason}, nil
		}
	}
	return StepResult{Outcomes: outcomes}, nil
}

// act issues a token, re-observes, checks, and executes an approved action.
// It returns a pause note when the run must stop (drift, expired, failure).
func (r *Runner) act(ctx context.Context, runID domain.RunId, taskID domain.TaskId, action domain.Action, approvedObs domain.Observation, outcomes *[]domain.StepOutcome, _ domain.PolicyDecision) (string, bool, string) {
	handle, err := r.deps.Policy.Issue(ctx, runID, action, approvedObs)
	if err != nil {
		return err.Error(), true, ""
	}
	fresh, err := r.deps.Driver.Observe(ctx, driver.ObserveRequest{DisplayID: action.Target.DisplayID})
	if err != nil {
		_, _ = r.deps.Control.OnPause(runID, domain.PauseNeedsReview)
		*outcomes = append(*outcomes, domain.OutcomePausedForReview)
		return "observation failed: " + err.Error(), true, ""
	}
	// Re-observe before acting: drift fails closed and invalidates the token.
	if _, err := r.deps.Policy.Check(ctx, handle, fresh.Digest); err != nil {
		_ = r.deps.Policy.Invalidate(ctx, handle, "drift")
		_, _ = r.deps.Control.OnPause(runID, domain.PauseNeedsReview)
		*outcomes = append(*outcomes, domain.OutcomePausedForReview)
		return "drift: " + err.Error(), true, ""
	}
	outcome, exErr := r.deps.Executor.Execute(ctx, executor.Request{
		RunID: runID, Action: action, Handle: handle, Fresh: fresh.Digest,
	})
	*outcomes = append(*outcomes, outcome)
	if exErr != nil || outcome != domain.OutcomeExecuted {
		_, _ = r.deps.Control.OnPause(runID, domain.PauseNeedsReview)
		note := "action did not complete"
		if exErr != nil {
			note = exErr.Error()
		}
		return note, true, ""
	}
	return "", false, ""
}

// Review applies a user's review decision to the pending action. It must be
// called only for a run in AwaitingReview with a pending review.
func (r *Runner) Review(ctx context.Context, runID domain.RunId, decision domain.ReviewDecision) (StepResult, error) {
	r.mu.Lock()
	st, ok := r.runs[runID]
	if !ok {
		r.mu.Unlock()
		return StepResult{}, ErrRunNotRegistered
	}
	if st.pending == nil {
		r.mu.Unlock()
		return StepResult{}, ErrNoPendingReview
	}
	pending := *st.pending
	r.mu.Unlock()
	if state, _ := r.deps.Control.State(runID); state != domain.RunStateAwaitingReview {
		return StepResult{}, ErrNoPendingReview
	}

	switch decision.Kind {
	case domain.ReviewApprove:
		fresh, err := r.deps.Driver.Observe(ctx, driver.ObserveRequest{DisplayID: pending.action.Target.DisplayID})
		if err != nil {
			return StepResult{Paused: true, Note: "observation failed: " + err.Error()}, err
		}
		outcome, exErr := r.deps.Executor.Execute(ctx, executor.Request{
			RunID: runID, Action: pending.action, Handle: pending.handle, Fresh: fresh.Digest,
		})
		if exErr != nil || outcome != domain.OutcomeExecuted {
			// Drift, expiry, or a failed action: fail closed and clear the
			// pending review; the surface must start a fresh review.
			_ = r.deps.Policy.Invalidate(ctx, pending.handle, "review_failed")
			r.mu.Lock()
			st.pending = nil
			r.mu.Unlock()
			_, _ = r.deps.Control.OnPause(runID, domain.PauseNeedsReview)
			note := "action did not complete"
			if exErr != nil {
				note = exErr.Error()
			}
			return StepResult{Outcomes: []domain.StepOutcome{domain.OutcomePausedForReview}, Paused: true, Note: note}, exErr
		}
		r.mu.Lock()
		st.pending = nil
		r.mu.Unlock()
		if _, err := r.deps.Control.Resume(runID, nil); err != nil {
			return StepResult{}, err
		}
		r.emit(domain.EventApprovalGranted, map[string]string{
			"run_id": string(runID), "step_id": string(pending.action.ActionID), "target_app": pending.action.Target.App,
		})
		return StepResult{Outcomes: []domain.StepOutcome{outcome}}, nil

	case domain.ReviewRenew:
		fresh, err := r.deps.Driver.Observe(ctx, driver.ObserveRequest{DisplayID: pending.action.Target.DisplayID})
		if err != nil {
			return StepResult{Paused: true, Note: "observation failed: " + err.Error()}, err
		}
		// Re-present: old handle dies, nothing is issued by Renew; then a new
		// pending review is bound to the current content and observation.
		if _, err := r.deps.Policy.Renew(ctx, pending.handle, pending.action, fresh.Digest, domain.ReviewDecision{TokenID: pending.handle, Kind: domain.ReviewRenew}); err != nil {
			return StepResult{Paused: true, Note: err.Error()}, err
		}
		newHandle, err := r.deps.Policy.Issue(ctx, runID, pending.action, fresh.Digest)
		if err != nil {
			return StepResult{Paused: true, Note: err.Error()}, err
		}
		r.deps.Policy.NotePause(runID, r.deps.Clock())
		r.mu.Lock()
		st.pending = &pendingReview{handle: newHandle, action: pending.action}
		r.mu.Unlock()
		return StepResult{Paused: true, PausedForReview: true, Note: "re-presented for review"}, nil

	case domain.ReviewDeny:
		fresh, err := r.deps.Driver.Observe(ctx, driver.ObserveRequest{DisplayID: pending.action.Target.DisplayID})
		if err == nil {
			_, _ = r.deps.Policy.Renew(ctx, pending.handle, pending.action, fresh.Digest, domain.ReviewDecision{TokenID: pending.handle, Kind: domain.ReviewDeny})
		} else {
			_ = r.deps.Policy.Invalidate(ctx, pending.handle, "denied")
		}
		r.mu.Lock()
		st.pending = nil
		r.mu.Unlock()
		if _, err := r.deps.Control.Resume(runID, nil); err != nil {
			return StepResult{}, err
		}
		return StepResult{Outcomes: []domain.StepOutcome{domain.OutcomeDenied}, Note: "denied"}, nil
	default:
		return StepResult{}, errors.New("agentloop: unknown review decision")
	}
}

// Handoff yields the pending step to the user: the token is invalidated and
// the run pauses for review until the user explicitly resumes.
func (r *Runner) Handoff(ctx context.Context, runID domain.RunId, reason string) error {
	r.mu.Lock()
	st, ok := r.runs[runID]
	if !ok {
		r.mu.Unlock()
		return ErrRunNotRegistered
	}
	if st.pending == nil {
		r.mu.Unlock()
		return ErrNoPendingReview
	}
	handle := st.pending.handle
	st.pending = nil
	r.mu.Unlock()
	if err := r.deps.Policy.Handoff(ctx, handle, reason); err != nil {
		return err
	}
	_, err := r.deps.Control.OnPause(runID, domain.PauseNeedsReview)
	return err
}

// --- action plan parsing ---------------------------------------------------

type actionJSON struct {
	ActionID     string            `json:"action_id"`
	Kind         string            `json:"kind"`
	Class        string            `json:"class"`
	App          string            `json:"app"`
	Window       *string           `json:"window_title,omitempty"`
	ElementID    *string           `json:"element_id,omitempty"`
	DisplayID    *string           `json:"display_id,omitempty"`
	Arguments    map[string]string `json:"arguments,omitempty"`
	Content      *string           `json:"content,omitempty"`
	ProposedText *string           `json:"proposed_content,omitempty"`
}

type planJSON struct {
	Actions []actionJSON `json:"actions"`
}

func validKind(k string) bool {
	for _, v := range (domain.ActionKind("")).Values() {
		if v == k {
			return true
		}
	}
	return false
}

func validClass(c string) bool {
	for _, v := range (domain.ActionClass("")).Values() {
		if v == c {
			return true
		}
	}
	return false
}

// ParseActions extracts the action plan from model text. Text without a JSON
// object means "no actions" (the run is done). A JSON object with an invalid
// schema returns ErrBadActionPlan.
func ParseActions(text string) ([]domain.Action, error) {
	start := strings.Index(text, "{")
	if start < 0 {
		return nil, nil
	}
	end := strings.LastIndex(text, "}")
	if end <= start {
		// Looks like a JSON object but is incomplete: fail closed.
		return nil, fmt.Errorf("%w: unterminated JSON", ErrBadActionPlan)
	}
	var plan planJSON
	if err := json.Unmarshal([]byte(text[start:end+1]), &plan); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadActionPlan, err)
	}
	out := make([]domain.Action, 0, len(plan.Actions))
	for i, aj := range plan.Actions {
		if !validKind(aj.Kind) || !validClass(aj.Class) || aj.App == "" {
			return nil, fmt.Errorf("%w: action %d needs a valid kind, class, and app", ErrBadActionPlan, i)
		}
		content := aj.Content
		if content == nil {
			content = aj.ProposedText
		}
		id := aj.ActionID
		if id == "" {
			id = fmt.Sprintf("a%d", i+1)
		}
		args := aj.Arguments
		if args == nil {
			args = map[string]string{}
		}
		risk := domain.RiskLow
		if aj.Class == string(domain.ClassSend) || aj.Class == string(domain.ClassSystemChange) {
			risk = domain.RiskSensitive
		}
		out = append(out, domain.Action{
			ActionID: domain.StepId(id), Kind: domain.ActionKind(aj.Kind), Class: domain.ActionClass(aj.Class),
			Target:    domain.ActionTarget{App: aj.App, WindowTitle: aj.Window, ElementID: aj.ElementID, DisplayID: aj.DisplayID},
			Arguments: args, ProposedContent: content, Risk: risk,
		})
	}
	return out, nil
}

// SortedArgs returns action arguments as stable "key=value" lines (for UI).
func SortedArgs(a domain.Action) []string {
	keys := make([]string, 0, len(a.Arguments))
	for k := range a.Arguments {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+a.Arguments[k])
	}
	return out
}
