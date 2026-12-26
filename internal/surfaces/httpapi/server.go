// Package httpapi is the headless API and first local web surface: a
// token-protected JSON API over the wired app, an SSE event stream, and a
// small embedded page for starting runs and reviewing actions.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/hangarbay/levo/internal/app"
	"github.com/hangarbay/levo/internal/core/agentloop"
	"github.com/hangarbay/levo/internal/core/orchestrator"
	"github.com/hangarbay/levo/internal/domain"
)

// Server exposes the API over HTTP.
type Server struct {
	app      *app.App
	token    string
	mux      *http.ServeMux
	seq      atomic.Int64
	frontend http.Handler
}

// New builds a server. token must be non-empty; every /api route requires it.
func New(a *app.App, token string) (*Server, error) {
	return NewWithFrontend(a, token, nil)
}

// NewWithFrontend is New with a custom UI handler served at "/".
func NewWithFrontend(a *app.App, token string, frontend http.Handler) (*Server, error) {
	if a == nil || token == "" {
		return nil, errors.New("httpapi: app and token are required")
	}
	s := &Server{app: a, token: token, frontend: frontend}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleUI)
	mux.HandleFunc("POST /api/runs", s.auth(s.handleStart))
	mux.HandleFunc("GET /api/runs/{id}", s.auth(s.handleGetRun))
	mux.HandleFunc("POST /api/runs/{id}/step", s.auth(s.handleStep))
	mux.HandleFunc("POST /api/runs/{id}/review", s.auth(s.handleReview))
	mux.HandleFunc("POST /api/runs/{id}/handoff", s.auth(s.handleHandoff))
	mux.HandleFunc("POST /api/runs/{id}/resume", s.auth(s.handleResume))
	mux.HandleFunc("POST /api/runs/{id}/cancel", s.auth(s.handleCancel))
	mux.HandleFunc("POST /api/runs/{id}/steer", s.auth(s.handleSteer))
	mux.HandleFunc("GET /api/events", s.auth(s.handleEvents))
	mux.HandleFunc("GET /api/model", s.auth(s.handleModelStatus))
	mux.HandleFunc("POST /api/model", s.auth(s.handleModelConfigure))
	mux.HandleFunc("POST /api/model/chatgpt/login", s.auth(s.handleChatGPTLoginStart))
	mux.HandleFunc("GET /api/model/chatgpt/login/{id}", s.auth(s.handleChatGPTLoginStatus))
	mux.HandleFunc("GET /api/tasks", s.auth(s.handleTasks))
	mux.HandleFunc("GET /api/permissions", s.auth(s.handlePermissions))
	mux.HandleFunc("POST /api/permissions/{name}/request", s.auth(s.handleRequestPermission))
	mux.HandleFunc("POST /api/tasks/{id}/activate", s.auth(s.handleTaskActivate))
	mux.HandleFunc("GET /api/memory", s.auth(s.handleMemoryList))
	mux.HandleFunc("POST /api/memory", s.auth(s.handleMemoryWrite))
	mux.HandleFunc("DELETE /api/memory", s.auth(s.handleMemoryDelete))
	mux.HandleFunc("GET /api/memory/export", s.auth(s.handleMemoryExport))
	mux.HandleFunc("GET /api/consents", s.auth(s.handleConsents))
	mux.HandleFunc("POST /api/consents/grant", s.auth(s.handleConsentGrant))
	mux.HandleFunc("POST /api/consents/revoke", s.auth(s.handleConsentRevoke))
	s.mux = mux
	return s, nil
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler { return cors(s.mux) }

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("X-Levo-Token")
		if got == "" {
			got = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		if got == "" && r.URL.Path == "/api/events" {
			got = r.URL.Query().Get("token")
		}
		if got != s.token {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

type startRequest struct {
	Goal         string `json:"goal"`
	TaskID       string `json:"task_id,omitempty"`
	Zone         string `json:"zone,omitempty"` // "local" (default) or "cloud"
	MaxSteps     int    `json:"max_steps,omitempty"`
	ScreenFrames bool   `json:"screen_frames,omitempty"`
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	var req startRequest
	if err := decode(r, &req); err != nil || strings.TrimSpace(req.Goal) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "goal is required"})
		return
	}
	zone := domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}
	var cloudProvider domain.ProviderId
	var consentScopes string
	if req.Zone == "cloud" {
		if !s.app.ActiveModelIsCloud() {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "select a cloud provider in Model setup before starting a Cloud run"})
			return
		}
		if strings.TrimSpace(req.TaskID) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "task_id is required for cloud runs so consent can be granted per task"})
			return
		}
		// Cloud runs need per-task consent granted beforehand; the orchestrator
		// refuses starts without it. The configured provider is the only
		// consent candidate so consent is explicit about the destination.
		cloudProvider = s.app.ActiveProviderID()
		zone = domain.PrivacyZone{Mode: domain.PrivacyCloudOptIn, AllowedProviders: []domain.ProviderId{cloudProvider}}
		consentScopes = string(domain.ScopeRedactedContext)
		if req.ScreenFrames {
			consentScopes += "," + string(domain.ScopeScreenFrames)
		}
	}
	steps := req.MaxSteps
	if steps <= 0 {
		steps = 20
	}
	screenFrames := req.ScreenFrames && s.app.SupportsScreenFrames()
	cmd := domain.RunCommand{
		Kind: domain.CommandStart, Goal: &req.Goal, PrivacyZone: &zone,
		ScreenFrames: &screenFrames,
		Budget:       &domain.RunBudget{MaxSteps: steps, WallClockSeconds: 600, CostMilli: 1000, MaxRetries: 2},
	}
	if req.TaskID != "" {
		t := domain.TaskId(req.TaskID)
		cmd.TaskID = &t
		// Mirror the task in the user-ordered queue (Active when free). Queue
		// errors never block starting the run itself.
		if _, qerr := s.app.Tasks.Enqueue(t, req.Goal); qerr == nil {
			_, _ = s.app.Tasks.Activate(t)
		}
	}
	id, err := s.app.Orchestrator.Start(r.Context(), cmd)
	if err != nil {
		if req.Zone == "cloud" && errors.Is(err, orchestrator.ErrConsentRequired) {
			_ = s.app.Bus.Publish(domain.RunEvent{
				Type: domain.EventConsentRequested,
				At:   s.app.Now(),
				Payload: map[string]string{
					"task_id":     req.TaskID,
					"provider_id": string(cloudProvider),
					"scopes":      consentScopes,
				},
			})
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "consent required: grant consent for task " + req.TaskID + " to " + string(cloudProvider),
			})
			return
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"run_id": string(id)})
}

type reviewView struct {
	ActionID  string            `json:"action_id"`
	Kind      string            `json:"kind"`
	Class     string            `json:"class"`
	App       string            `json:"app"`
	ElementID string            `json:"element_id,omitempty"`
	Arguments map[string]string `json:"arguments"`
	Content   string            `json:"content"`
	ExpiresAt int64             `json:"expires_at,omitempty"`
}

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	id := domain.RunId(r.PathValue("id"))
	state, err := s.app.Control.State(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown run"})
		return
	}
	resp := map[string]any{"run_id": string(id), "state": string(state), "now": s.app.Now()}
	if snap, serr := s.app.Control.Snapshot(id); serr == nil {
		resp["budget"] = map[string]any{
			"steps": snap.Steps, "max_steps": snap.Budget.MaxSteps,
			"retries": snap.Retries, "max_retries": snap.Budget.MaxRetries,
			"cost_milli": snap.Usage.CostMilli, "cost_limit_milli": snap.Budget.CostMilli,
			"elapsed_seconds": snap.ElapsedSeconds, "wall_clock_seconds": snap.Budget.WallClockSeconds,
			"exceeded_limit": snap.ExceededLimit,
		}
	}
	if action, ok := s.app.Runner.PendingReview(id); ok {
		view := reviewView{ActionID: string(action.ActionID), Kind: string(action.Kind), Class: string(action.Class), App: action.Target.App, Arguments: action.Arguments}
		if action.Target.ElementID != nil {
			view.ElementID = *action.Target.ElementID
		}
		if action.ProposedContent != nil {
			view.Content = *action.ProposedContent // full content, never truncated
		}
		if handle, _, ok := s.app.Runner.PendingReviewDetail(id); ok {
			if exp, expErr := s.app.Policy.TokenExpiry(r.Context(), handle); expErr == nil {
				view.ExpiresAt = exp
			}
		}
		resp["review"] = view
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleStep(w http.ResponseWriter, r *http.Request) {
	id := domain.RunId(r.PathValue("id"))
	res, err := s.app.Runner.RunStep(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	if res.Done {
		if err := s.app.Orchestrator.Complete(r.Context(), id); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		s.completeTask(id, domain.OutcomeExecuted)
	}
	writeJSON(w, http.StatusOK, stepJSON(res))
}

func stepJSON(res agentloop.StepResult) map[string]any {
	outcomes := make([]string, len(res.Outcomes))
	for i, o := range res.Outcomes {
		outcomes[i] = string(o)
	}
	return map[string]any{"outcomes": outcomes, "done": res.Done, "paused": res.Paused, "paused_for_review": res.PausedForReview, "note": res.Note, "result": res.Result}
}

func (s *Server) handleReview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"` // approve | renew | deny
	}
	if err := decode(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "kind is required"})
		return
	}
	var kind domain.ReviewDecisionKind
	switch req.Kind {
	case "approve":
		kind = domain.ReviewApprove
	case "renew":
		kind = domain.ReviewRenew
	case "deny":
		kind = domain.ReviewDeny
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "kind must be approve, renew, or deny"})
		return
	}
	res, err := s.app.Runner.Review(r.Context(), domain.RunId(r.PathValue("id")), domain.ReviewDecision{Kind: kind})
	if err != nil {
		body := stepJSON(res)
		body["error"] = err.Error()
		writeJSON(w, http.StatusConflict, body)
		return
	}
	writeJSON(w, http.StatusOK, stepJSON(res))
}

func (s *Server) handleHandoff(w http.ResponseWriter, r *http.Request) {
	if err := s.app.Runner.Handoff(r.Context(), domain.RunId(r.PathValue("id")), "user handoff"); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "handed off"})
}

func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	id := domain.RunId(r.PathValue("id"))
	var req struct {
		Steps int `json:"max_steps,omitempty"`
	}
	_ = decode(r, &req)
	cmd := domain.RunCommand{Kind: domain.CommandResume, RunID: &id}
	if req.Steps > 0 {
		cmd.Adjustment = &domain.BudgetAdjustment{Steps: &req.Steps}
	}
	if err := s.app.Orchestrator.Resume(r.Context(), cmd); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "resumed"})
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	id := domain.RunId(r.PathValue("id"))
	if err := s.app.Orchestrator.Cancel(r.Context(), domain.RunCommand{Kind: domain.CommandCancel, RunID: &id}); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	s.completeTask(id, domain.OutcomeDenied)
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

func (s *Server) handleSteer(w http.ResponseWriter, r *http.Request) {
	id := domain.RunId(r.PathValue("id"))
	var req struct {
		Note string `json:"note"`
	}
	if err := decode(r, &req); err != nil || strings.TrimSpace(req.Note) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "note is required"})
		return
	}
	if err := s.app.Orchestrator.Steer(r.Context(), domain.RunCommand{Kind: domain.CommandSteer, RunID: &id, Note: &req.Note}); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "steered"})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	id := fmt.Sprintf("sse-%d", s.seq.Add(1))
	ch, err := s.app.Bus.Subscribe(id, eventbusOptions())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer func() { _ = s.app.Bus.Detach(id, "client disconnected") }()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			b, _ := json.Marshal(map[string]any{"type": evt.Type, "at": evt.At, "payload": evt.Payload})
			fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		}
	}
}
