package httpapi

// ledger.go serves the user-facing ledgers: the task queue, the persistent
// memory store, and the consent ledger. These handlers act as the user
// channel: every write here is the user's own decision, so memory writes are
// user-approved by definition and deletes are byUser.

import (
	"net/http"
	"strings"

	"github.com/hangarbay/levo/internal/core/tasks"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/storage/memory"
)

func (s *Server) completeTask(runID domain.RunId, outcome domain.StepOutcome) {
	tid, err := s.app.Orchestrator.TaskID(runID)
	if err != nil || tid == "" {
		return
	}
	_, _ = s.app.Tasks.Complete(tid, outcome)
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	entries := s.app.Tasks.Entries()
	out := make([]map[string]any, 0, len(entries))
	for _, t := range entries {
		out = append(out, map[string]any{"id": string(t.ID), "goal": t.Goal, "state": string(t.State)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
}

func (s *Server) handlePermissions(w http.ResponseWriter, r *http.Request) {
	states, err := s.app.Driver.Permissions(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	out := make(map[string]string, len(states))
	for permission, state := range states {
		out[string(permission)] = string(state)
	}
	writeJSON(w, http.StatusOK, map[string]any{"permissions": out})
}

func (s *Server) handleRequestPermission(w http.ResponseWriter, r *http.Request) {
	var p driver.Permission
	switch driver.Permission(r.PathValue("name")) {
	case driver.PermissionScreenRecording:
		p = driver.PermissionScreenRecording
	case driver.PermissionAccessibility:
		p = driver.PermissionAccessibility
	case driver.PermissionMicrophone:
		p = driver.PermissionMicrophone
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown permission"})
		return
	}
	state, err := s.app.Driver.RequestPermission(r.Context(), p)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"state": string(state)})
}

func (s *Server) handleTaskActivate(w http.ResponseWriter, r *http.Request) {
	id := domain.TaskId(r.PathValue("id"))
	state, err := s.app.Tasks.Activate(id)
	if err != nil {
		if err == tasks.ErrUnknownTask {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"state": string(state)})
}

type memoryEntryJSON struct {
	Key       string `json:"key"`
	Scope     string `json:"scope"`
	TaskID    string `json:"task_id,omitempty"`
	Value     string `json:"value"`
	UpdatedAt int64  `json:"updated_at"`
}

func memoryJSON(entries []domain.MemoryEntry) []memoryEntryJSON {
	out := make([]memoryEntryJSON, 0, len(entries))
	for _, e := range entries {
		j := memoryEntryJSON{Key: e.Key, Scope: string(e.Scope), Value: e.Value, UpdatedAt: e.UpdatedAt}
		if e.TaskID != nil {
			j.TaskID = string(*e.TaskID)
		}
		out = append(out, j)
	}
	return out
}

func (s *Server) handleMemoryList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"entries": memoryJSON(s.app.Memory.ListAll())})
}

func (s *Server) handleMemoryExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Disposition", `attachment; filename="levo-memory.json"`)
	writeJSON(w, http.StatusOK, map[string]any{"entries": memoryJSON(s.app.Memory.ListAll())})
}

func memoryScope(name string) (domain.MemoryScope, bool) {
	switch domain.MemoryScope(name) {
	case domain.MemoryTask, domain.MemoryUser:
		return domain.MemoryScope(name), true
	}
	return "", false
}

func (s *Server) handleMemoryWrite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key          string `json:"key"`
		Scope        string `json:"scope"`
		TaskID       string `json:"task_id,omitempty"`
		Value        string `json:"value"`
		UserApproved bool   `json:"user_approved,omitempty"`
	}
	if err := decode(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	scope, ok := memoryScope(req.Scope)
	if !ok || strings.TrimSpace(req.Key) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "key and a valid scope are required"})
		return
	}
	caller := domain.TaskId(req.TaskID)
	entry := domain.MemoryEntry{Key: req.Key, Scope: scope, Value: req.Value}
	if scope == domain.MemoryTask {
		if caller == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "task_id is required for Task scope"})
			return
		}
		entry.TaskID = &caller
	}
	if err := s.app.Memory.Write(caller, entry, true); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMemoryDelete(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scope, ok := memoryScope(q.Get("scope"))
	if !ok || strings.TrimSpace(q.Get("key")) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "key and a valid scope are required"})
		return
	}
	if err := s.app.Memory.Delete(domain.TaskId(q.Get("task_id")), scope, q.Get("key"), true); err != nil {
		if err == memory.ErrNotFound {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleConsents(w http.ResponseWriter, r *http.Request) {
	consents := s.app.Consent.List()
	out := make([]map[string]any, 0, len(consents))
	for _, c := range consents {
		scopes := make([]string, 0, len(c.Scopes))
		for _, sc := range c.Scopes {
			scopes = append(scopes, string(sc))
		}
		out = append(out, map[string]any{
			"task_id": string(c.TaskID), "provider_id": string(c.ProviderID),
			"scopes": scopes, "granted_at": c.GrantedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"consents": out})
}

func (s *Server) handleConsentGrant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TaskID     string   `json:"task_id"`
		ProviderID string   `json:"provider_id"`
		Scopes     []string `json:"scopes"`
	}
	if err := decode(r, &req); err != nil || req.TaskID == "" || req.ProviderID == "" || len(req.Scopes) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "task_id, provider_id, and scopes are required"})
		return
	}
	c := domain.Consent{TaskID: domain.TaskId(req.TaskID), ProviderID: domain.ProviderId(req.ProviderID), GrantedAt: s.app.Now()}
	for _, sc := range req.Scopes {
		c.Scopes = append(c.Scopes, domain.ConsentScope(sc))
	}
	if err := s.app.Consent.Grant(c); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleConsentRevoke(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TaskID     string `json:"task_id"`
		ProviderID string `json:"provider_id"`
	}
	if err := decode(r, &req); err != nil || req.TaskID == "" || req.ProviderID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "task_id and provider_id are required"})
		return
	}
	if err := s.app.Consent.Revoke(domain.TaskId(req.TaskID), domain.ProviderId(req.ProviderID)); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
