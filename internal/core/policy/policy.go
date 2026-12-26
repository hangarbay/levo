// Package policy implements ascii/core/policy-and-approval.ascii: intent-aware
// classification, per-task preauthorization, opaque single-use approval token
// handles bound to server-side state, check/consume/renew/handoff, and
// invalidation. The policy keeps no action-execution power; it only decides
// and issues handles.
package policy

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/domain"
)

const (
	// TokenValiditySeconds is TOKEN_VALIDITY_SECONDS from the contract.
	TokenValiditySeconds = 300
	// TokenEntropyBits is APPROVAL_TOKEN_ENTROPY_BITS from the contract.
	TokenEntropyBits = 128
)

var (
	// ErrTokenExpired is returned for an expired token (state becomes Expired).
	ErrTokenExpired = errors.New("policy: token expired")
	// ErrTokenAlreadyConsumed is returned for a token consumed before.
	ErrTokenAlreadyConsumed = errors.New("policy: token already consumed")
	// ErrTargetDrift is returned when the fresh observation no longer matches
	// the token's bound state.
	ErrTargetDrift = errors.New("policy: target drifted since approval")
	// ErrTokenUnusable is returned for unknown or otherwise unusable tokens.
	ErrTokenUnusable = errors.New("policy: token unusable")
	// ErrStaleObservation is returned when a renewal uses an observation
	// captured before the pause began.
	ErrStaleObservation = errors.New("policy: observation predates the pause")
	// ErrInvalidRules is returned for invalid preauthorization/decision input.
	ErrInvalidRules = errors.New("policy: invalid rules or arguments")
)

// Clock is the minimal time source.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// Store is the subset of storage.local-store the policy needs.
type Store interface {
	SaveTokenState(context.Context, domain.ApprovalToken) error
	LoadTokenState(context.Context, domain.TokenHandle) (*domain.ApprovalToken, error)
	TransitionTokenState(context.Context, domain.TokenHandle, domain.ApprovalState, domain.ApprovalState) (bool, error)
	InvalidateUnconsumedTokens(context.Context, domain.RunId) (int, error)
}

// Policy is the approval authority. It is safe for concurrent use.
type Policy struct {
	clock Clock
	store Store
	bus   *eventbus.Bus

	mu        sync.Mutex
	tokens    map[domain.TokenHandle]domain.ApprovalToken
	preauths  map[domain.TaskId][]domain.Preauthorization
	overrides map[domain.TaskId][]domain.PolicyRule
	pausedAt  map[domain.RunId]int64
}

// New wires a policy. store and bus may be nil in decision-only tests.
func New(store Store, bus *eventbus.Bus, clock Clock) *Policy {
	if clock == nil {
		clock = systemClock{}
	}
	return &Policy{
		clock: clock, store: store, bus: bus,
		tokens:    make(map[domain.TokenHandle]domain.ApprovalToken),
		preauths:  make(map[domain.TaskId][]domain.Preauthorization),
		overrides: make(map[domain.TaskId][]domain.PolicyRule),
		pausedAt:  make(map[domain.RunId]int64),
	}
}

func (p *Policy) now() int64 { return p.clock.Now().UTC().Unix() }

// DigestText returns the SHA-256 hex digest of text (used for content and
// action digests).
func DigestText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ObservationDigest binds a screen digest and an AX digest into one value.
func ObservationDigest(obs domain.Observation) string {
	return DigestText(obs.ScreenDigest + "\x00" + obs.AXDigest)
}

// ActionDigest is the digest of the action's canonical JSON form.
func ActionDigest(a domain.Action) string {
	b, err := json.Marshal(a)
	if err != nil {
		return ""
	}
	return DigestText(string(b))
}

func (p *Policy) emit(typ domain.RunEventType, payload map[string]string) error {
	if p.bus == nil {
		return nil
	}
	if payload == nil {
		payload = map[string]string{}
	}
	return p.bus.Publish(domain.RunEvent{Type: typ, At: p.now(), Payload: payload})
}

// --- classification -------------------------------------------------------

var securitySensitiveKeywords = []string{
	"password", "passkey", "firewall", "vpn", "filevault", "disk encryption",
	"screen recording", "screen capture", "accessibility permission", "microphone permission",
	"grant access", "full disk access", "apple id", "account password", "two-factor",
	"2fa", "login password", "security settings", "security & privacy", "privacy settings",
	"chmod", "executable permission", "permission change", "reset password", "change password",
	"modify account", "delete account", "install security", "uninstall security",
	"keychain access", "authentication settings", "data sharing", "sharing settings",
}

func actionText(a domain.Action) string {
	var b strings.Builder
	if a.ProposedContent != nil {
		b.WriteString(*a.ProposedContent)
		b.WriteString(" ")
	}
	if a.Target.WindowTitle != nil {
		b.WriteString(*a.Target.WindowTitle)
		b.WriteString(" ")
	}
	keys := make([]string, 0, len(a.Arguments))
	for k := range a.Arguments {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(a.Arguments[k])
		b.WriteString(" ")
	}
	return strings.ToLower(b.String())
}

// isSecuritySensitive conservatively classifies actions that touch security
// posture, credentials, permissions, or accounts. Classification is only
// based on the proposed action text, never on model claims about it.
func isSecuritySensitive(a domain.Action) bool {
	text := actionText(a)
	for _, kw := range securitySensitiveKeywords {
		if strings.Contains(text, kw) {
			return true
		}
	}
	return false
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func paCovers(pa domain.Preauthorization, a domain.Action) bool {
	if a.Class == domain.ClassSend || a.Class == domain.ClassSystemChange {
		return false
	}
	if !containsString(pa.Apps, a.Target.App) {
		return false
	}
	for _, k := range pa.Kinds {
		if k == a.Kind {
			return true
		}
	}
	return false
}

func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func contentDigest(a domain.Action) string {
	if a.ProposedContent == nil {
		return DigestText("")
	}
	return DigestText(*a.ProposedContent)
}

func sendMatches(a domain.Action, req domain.SendRequest) bool {
	if !sameStrings(splitList(a.Arguments["recipients"]), splitList(strings.Join(req.Recipients, ","))) {
		return false
	}
	subject := ""
	if req.Subject != nil {
		subject = *req.Subject
	}
	if a.Arguments["subject"] != subject {
		return false
	}
	if !sameStrings(splitList(a.Arguments["attachments"]), splitList(strings.Join(req.Attachments, ","))) {
		return false
	}
	return contentDigest(a) == req.ContentDigest
}

func matchesExactSend(a domain.Action, intent domain.TaskIntent) bool {
	for _, req := range intent.Sends {
		if sendMatches(a, req) {
			return true
		}
	}
	return false
}

func requestedChange(a domain.Action, intent domain.TaskIntent) bool {
	text := actionText(a)
	for _, rc := range intent.RequestedChanges {
		rc = strings.ToLower(strings.TrimSpace(rc))
		if rc != "" && strings.Contains(text, rc) {
			return true
		}
	}
	return false
}

func strictness(v domain.PolicyVerdict) int {
	switch v {
	case domain.VerdictDeny:
		return 2
	case domain.VerdictAskUser:
		return 1
	default:
		return 0
	}
}

// SetAppOverride configures a per-app rule for a task. Overrides can only
// make decisions stricter; weakening is ignored in Decide.
func (p *Policy) SetAppOverride(taskID domain.TaskId, app string, verdict domain.PolicyVerdict) error {
	if taskID == "" || app == "" {
		return ErrInvalidRules
	}
	switch verdict {
	case domain.VerdictApprove, domain.VerdictAskUser, domain.VerdictDeny:
	default:
		return ErrInvalidRules
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	rules := p.overrides[taskID]
	for i := range rules {
		if rules[i].App == app {
			rules[i].Verdict = verdict
			return nil
		}
	}
	p.overrides[taskID] = append(rules, domain.PolicyRule{App: app, Verdict: verdict})
	return nil
}

// EffectiveRules returns the merged per-app rules with floors locked.
func (p *Policy) EffectiveRules(taskID domain.TaskId) domain.PolicyRules {
	p.mu.Lock()
	defer p.mu.Unlock()
	return domain.PolicyRules{
		Rules:        append([]domain.PolicyRule(nil), p.overrides[taskID]...),
		FloorsLocked: true,
	}
}

// Decide classifies action against the task intent and the task's rules.
func (p *Policy) Decide(taskID domain.TaskId, action domain.Action, intent domain.TaskIntent) domain.PolicyDecision {
	p.mu.Lock()
	preauths := append([]domain.Preauthorization(nil), p.preauths[taskID]...)
	rules := append([]domain.PolicyRule(nil), p.overrides[taskID]...)
	p.mu.Unlock()

	var d domain.PolicyDecision
	switch {
	case isSecuritySensitive(action):
		d = domain.PolicyDecision{Verdict: domain.VerdictDeny, Basis: domain.BasisBlocked, Reason: "security-sensitive action is never automated"}
	default:
		covered := false
		for _, pa := range preauths {
			if paCovers(pa, action) {
				covered = true
				break
			}
		}
		switch {
		case covered:
			d = domain.PolicyDecision{Verdict: domain.VerdictApprove, Basis: domain.BasisPreauthorized, Reason: "covered by task preauthorization"}
		case action.Class == domain.ClassSend && matchesExactSend(action, intent):
			d = domain.PolicyDecision{Verdict: domain.VerdictApprove, Basis: domain.BasisExactRequested, Reason: "exact user-requested send"}
		case action.Class == domain.ClassSend:
			d = domain.PolicyDecision{Verdict: domain.VerdictAskUser, Basis: domain.BasisActionTimeReview, Reason: "send does not exactly match a user request"}
		case action.Class == domain.ClassSystemChange && requestedChange(action, intent):
			d = domain.PolicyDecision{Verdict: domain.VerdictAskUser, Basis: domain.BasisActionTimeReview, Reason: "requested settings change requires action-time review"}
		case action.Class == domain.ClassSystemChange:
			d = domain.PolicyDecision{Verdict: domain.VerdictDeny, Basis: domain.BasisBlocked, Reason: "system change was not requested by the user"}
		case action.Class == domain.ClassEdit:
			d = domain.PolicyDecision{Verdict: domain.VerdictAskUser, Basis: domain.BasisActionTimeReview, Reason: "edit requires action-time review"}
		default:
			d = domain.PolicyDecision{Verdict: domain.VerdictApprove, Basis: domain.BasisDefaultAllowed, Reason: "read or navigate action"}
		}
	}

	// Per-app overrides can only tighten a decision; floors stay locked.
	for _, r := range rules {
		if r.App != action.Target.App {
			continue
		}
		if strictness(r.Verdict) > strictness(d.Verdict) {
			d.Verdict = r.Verdict
			if r.Verdict == domain.VerdictDeny {
				d.Basis = domain.BasisBlocked
			} else {
				d.Basis = domain.BasisActionTimeReview
			}
			d.Reason = "per-app rule for " + action.Target.App + " tightens the decision"
		}
	}
	return d
}

// GrantPreauthorization records an explicit user preauthorization for a task.
// It never covers Send, SystemChange, or security-sensitive actions (enforced
// again in Decide) and expires with the task.
func (p *Policy) GrantPreauthorization(taskID domain.TaskId, kinds []domain.ActionKind, apps []string) (domain.Preauthorization, error) {
	if taskID == "" || len(kinds) == 0 || len(apps) == 0 {
		return domain.Preauthorization{}, ErrInvalidRules
	}
	pa := domain.Preauthorization{
		TaskID: taskID, Kinds: append([]domain.ActionKind(nil), kinds...),
		Apps: append([]string(nil), apps...), GrantedAt: p.now(),
	}
	p.mu.Lock()
	p.preauths[taskID] = append(p.preauths[taskID], pa)
	p.mu.Unlock()
	if err := p.emit(domain.EventPreauthorizationGranted, map[string]string{
		"task_id": string(taskID), "apps": strings.Join(apps, ","),
	}); err != nil {
		return pa, err
	}
	return pa, nil
}

// --- token lifecycle ------------------------------------------------------

func newHandle() (domain.TokenHandle, error) {
	var b [32]byte // 256 bits, above the 128-bit contract minimum
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("policy: token randomness: %w", err)
	}
	return domain.TokenHandle(base64.RawURLEncoding.EncodeToString(b[:])), nil
}

// load returns the token bound to handle, consulting the store on a cache
// miss (crash recovery) and copying it so callers cannot mutate cached state.
func (p *Policy) load(ctx context.Context, handle domain.TokenHandle) (domain.ApprovalToken, error) {
	if t, ok := p.tokens[handle]; ok {
		return t, nil
	}
	if p.store == nil {
		return domain.ApprovalToken{}, ErrTokenUnusable
	}
	t, err := p.store.LoadTokenState(ctx, handle)
	if err != nil {
		return domain.ApprovalToken{}, err
	}
	if t == nil {
		return domain.ApprovalToken{}, ErrTokenUnusable
	}
	t.TokenID = handle
	p.tokens[handle] = *t
	return *t, nil
}

func (p *Policy) persist(ctx context.Context, t domain.ApprovalToken) error {
	if p.store == nil {
		return nil
	}
	return p.store.SaveTokenState(ctx, t)
}

func (p *Policy) setStateLocked(ctx context.Context, t *domain.ApprovalToken, from, to domain.ApprovalState) (bool, error) {
	if p.store != nil {
		ok, err := p.store.TransitionTokenState(ctx, t.TokenID, from, to)
		if err != nil {
			return false, err
		}
		if !ok {
			// Re-read to reflect whoever changed it first.
			if latest, lerr := p.store.LoadTokenState(ctx, t.TokenID); lerr == nil && latest != nil {
				latest.TokenID = t.TokenID
				p.tokens[t.TokenID] = *latest
			}
			return false, nil
		}
	}
	t.State = to
	p.tokens[t.TokenID] = *t
	return true, nil
}

// Issue creates a fresh opaque single-use handle bound to the action, its
// exact target, and the observation digest. The handle is returned; the bound
// state stays in policy and the store and is never embedded in the handle.
func (p *Policy) Issue(ctx context.Context, runID domain.RunId, action domain.Action, observation domain.Observation) (domain.TokenHandle, error) {
	handle, err := newHandle()
	if err != nil {
		return "", err
	}
	t := domain.ApprovalToken{
		TokenID:             handle,
		RunID:               runID,
		StepID:              action.ActionID,
		ActionDigest:        ActionDigest(action),
		Target:              action.Target,
		ObservedStateDigest: ObservationDigest(observation),
		ExpiresAt:           p.now() + TokenValiditySeconds,
		State:               domain.ApprovalPending,
	}
	p.mu.Lock()
	p.tokens[handle] = t
	p.mu.Unlock()
	if err := p.persist(ctx, t); err != nil {
		return "", err
	}
	if err := p.emit(domain.EventApprovalGranted, map[string]string{
		"run_id": string(runID), "step_id": string(action.ActionID),
		"target_app": action.Target.App, "action_digest": t.ActionDigest,
	}); err != nil {
		return handle, err
	}
	return handle, nil
}

func (p *Policy) describe(t domain.ApprovalToken) map[string]string {
	return map[string]string{"run_id": string(t.RunID), "step_id": string(t.StepID), "target_app": t.Target.App}
}

func (p *Policy) expireLocked(ctx context.Context, t *domain.ApprovalToken) error {
	if _, err := p.setStateLocked(ctx, t, domain.ApprovalPending, domain.ApprovalExpired); err != nil {
		return err
	}
	return p.emit(domain.EventApprovalExpired, p.describe(*t))
}

// Check verifies, without consuming, that the token is Pending, not expired,
// and still matches the fresh observation.
func (p *Policy) Check(ctx context.Context, handle domain.TokenHandle, fresh domain.Observation) (domain.ApprovalToken, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, err := p.load(ctx, handle)
	if err != nil {
		return domain.ApprovalToken{}, err
	}
	switch t.State {
	case domain.ApprovalPending:
	case domain.ApprovalConsumed:
		return t, ErrTokenAlreadyConsumed
	case domain.ApprovalExpired:
		return t, ErrTokenExpired
	default:
		return t, ErrTokenUnusable
	}
	if p.now() > t.ExpiresAt {
		return t, errors.Join(ErrTokenExpired, p.expireLocked(ctx, &t))
	}
	if ObservationDigest(fresh) != t.ObservedStateDigest {
		return t, ErrTargetDrift
	}
	return t, nil
}

// Consume atomically verifies and marks the token Consumed exactly once. On
// drift the token is invalidated; on expiry it becomes Expired.
func (p *Policy) Consume(ctx context.Context, handle domain.TokenHandle, fresh domain.Observation) (domain.ApprovalToken, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, err := p.load(ctx, handle)
	if err != nil {
		return domain.ApprovalToken{}, err
	}
	switch t.State {
	case domain.ApprovalPending:
	case domain.ApprovalConsumed:
		return t, ErrTokenAlreadyConsumed
	case domain.ApprovalExpired:
		return t, ErrTokenExpired
	default:
		return t, ErrTokenUnusable
	}
	if p.now() > t.ExpiresAt {
		return t, errors.Join(ErrTokenExpired, p.expireLocked(ctx, &t))
	}
	if ObservationDigest(fresh) != t.ObservedStateDigest {
		ok, err := p.setStateLocked(ctx, &t, domain.ApprovalPending, domain.ApprovalInvalidated)
		if err != nil {
			return t, err
		}
		if ok {
			if err := p.emit(domain.EventApprovalDenied, map[string]string{
				"run_id": string(t.RunID), "step_id": string(t.StepID), "reason": "target_drift",
			}); err != nil {
				return t, errors.Join(ErrTargetDrift, err)
			}
		}
		return p.tokens[handle], ErrTargetDrift
	}
	ok, err := p.setStateLocked(ctx, &t, domain.ApprovalPending, domain.ApprovalConsumed)
	if err != nil {
		return t, err
	}
	if !ok {
		return p.tokens[handle], ErrTokenAlreadyConsumed
	}
	if err := p.emit(domain.EventTokenConsumed, p.describe(t)); err != nil {
		return t, err
	}
	return t, nil
}

// NotePause records when a pause began for a run; renewals must use an
// observation captured at or after that time.
func (p *Policy) NotePause(runID domain.RunId, at int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pausedAt[runID] = at
}

// Renew always invalidates the old handle and never extends or reuses it.
// A Renew decision re-presents (no token); Deny issues nothing; Approve on the
// current action and a fresh observation issues a NEW handle bound to them.
func (p *Policy) Renew(ctx context.Context, handle domain.TokenHandle, action domain.Action, fresh domain.Observation, decision domain.ReviewDecision) (*domain.ApprovalToken, error) {
	if decision.TokenID == "" {
		decision.TokenID = handle
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	t, err := p.load(ctx, handle)
	if err != nil {
		return nil, err
	}
	if t.State == domain.ApprovalConsumed {
		return nil, ErrTokenUnusable
	}
	if paused, ok := p.pausedAt[t.RunID]; ok && fresh.CapturedAt < paused {
		return nil, ErrStaleObservation
	}
	// Invalidate the old handle regardless of the outcome.
	if t.State != domain.ApprovalInvalidated {
		if _, err := p.setStateLocked(ctx, &t, t.State, domain.ApprovalInvalidated); err != nil {
			return nil, err
		}
		if err := p.emit(domain.EventApprovalDenied, map[string]string{
			"run_id": string(t.RunID), "step_id": string(t.StepID), "reason": "renewed",
		}); err != nil {
			return nil, err
		}
	}
	switch decision.Kind {
	case domain.ReviewRenew:
		if err := p.emit(domain.EventApprovalRequested, p.describe(t)); err != nil {
			return nil, err
		}
		return nil, nil
	case domain.ReviewDeny:
		if err := p.emit(domain.EventApprovalDenied, map[string]string{
			"run_id": string(t.RunID), "step_id": string(t.StepID), "reason": "denied",
		}); err != nil {
			return nil, err
		}
		return nil, nil
	case domain.ReviewApprove:
		newHandle, err := newHandle()
		if err != nil {
			return nil, err
		}
		nt := domain.ApprovalToken{
			TokenID:             newHandle,
			RunID:               t.RunID,
			StepID:              action.ActionID,
			ActionDigest:        ActionDigest(action),
			Target:              action.Target,
			ObservedStateDigest: ObservationDigest(fresh),
			ExpiresAt:           p.now() + TokenValiditySeconds,
			State:               domain.ApprovalPending,
		}
		p.tokens[newHandle] = nt
		if err := p.persist(ctx, nt); err != nil {
			return nil, err
		}
		if err := p.emit(domain.EventApprovalGranted, map[string]string{
			"run_id": string(nt.RunID), "step_id": string(nt.StepID),
			"target_app": nt.Target.App, "action_digest": nt.ActionDigest, "renewed": "true",
		}); err != nil {
			return &nt, err
		}
		return &nt, nil
	default:
		return nil, ErrInvalidRules
	}
}

// Handoff invalidates the token and announces that the user is taking over
// the step (performing it manually or grabbing the device).
func (p *Policy) Handoff(ctx context.Context, handle domain.TokenHandle, reason string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, err := p.load(ctx, handle)
	if err != nil {
		if errors.Is(err, ErrTokenUnusable) {
			return nil
		}
		return err
	}
	if t.State == domain.ApprovalPending {
		if _, err := p.setStateLocked(ctx, &t, domain.ApprovalPending, domain.ApprovalInvalidated); err != nil {
			return err
		}
	}
	return p.emit(domain.EventHandoffStarted, map[string]string{
		"run_id": string(t.RunID), "step_id": string(t.StepID), "reason": reason,
	})
}

// Invalidate invalidates one token. "expired" records Expired and emits
// ApprovalExpired; other reasons record Invalidated and emit ApprovalDenied.
func (p *Policy) Invalidate(ctx context.Context, handle domain.TokenHandle, reason string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, err := p.load(ctx, handle)
	if err != nil {
		if errors.Is(err, ErrTokenUnusable) {
			return nil
		}
		return err
	}
	if t.State != domain.ApprovalPending {
		return nil
	}
	if reason == "expired" {
		return p.expireLocked(ctx, &t)
	}
	ok, err := p.setStateLocked(ctx, &t, domain.ApprovalPending, domain.ApprovalInvalidated)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return p.emit(domain.EventApprovalDenied, map[string]string{
		"run_id": string(t.RunID), "step_id": string(t.StepID), "reason": reason,
	})
}

// InvalidateAll invalidates every unconsumed token of a run (steer, cancel,
// takeover).
func (p *Policy) InvalidateAll(ctx context.Context, runID domain.RunId, reason string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for h, t := range p.tokens {
		if t.RunID == runID && t.State == domain.ApprovalPending {
			t.State = domain.ApprovalInvalidated
			p.tokens[h] = t
		}
	}
	n := 0
	if p.store != nil {
		var err error
		n, err = p.store.InvalidateUnconsumedTokens(ctx, runID)
		if err != nil {
			return err
		}
	}
	if n == 0 {
		return nil
	}
	return p.emit(domain.EventApprovalDenied, map[string]string{
		"run_id": string(runID), "reason": reason, "invalidated": fmt.Sprintf("%d", n),
	})
}

// TokenState returns a token's current state (for callers/tests that hold a
// handle; the handle itself carries no semantics).
func (p *Policy) TokenState(ctx context.Context, handle domain.TokenHandle) (domain.ApprovalState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, err := p.load(ctx, handle)
	if err != nil {
		return "", err
	}
	return t.State, nil
}

// TokenExpiry returns a token's expiry (unix seconds) so surfaces can render
// the pending-review countdown.
func (p *Policy) TokenExpiry(ctx context.Context, handle domain.TokenHandle) (int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, err := p.load(ctx, handle)
	if err != nil {
		return 0, err
	}
	return t.ExpiresAt, nil
}
