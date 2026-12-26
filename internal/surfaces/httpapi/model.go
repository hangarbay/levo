package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/hangarbay/levo/internal/app"
	"github.com/hangarbay/levo/internal/domain"
)

func (s *Server) handleModelStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.app.ModelStatus(ctx))
}

func (s *Server) handleModelConfigure(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProviderKind string `json:"provider_kind"`
		ProviderID   string `json:"provider_id"`
		ModelID      string `json:"model_id"`
		BaseURL      string `json:"base_url"`
		APIKey       string `json:"api_key"`
	}
	if err := decode(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	req.ProviderID = strings.TrimSpace(req.ProviderID)
	req.ModelID = strings.TrimSpace(req.ModelID)
	req.BaseURL = strings.TrimSpace(req.BaseURL)
	if req.ModelID == "" || req.BaseURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model_id and base_url are required"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	status, err := s.app.ConfigureModel(ctx, app.ModelSelection{
		ProviderKind: app.ProviderKind(strings.TrimSpace(req.ProviderKind)),
		ProviderID:   domain.ProviderId(strings.TrimSpace(req.ProviderID)),
		ModelID:      domain.ModelId(strings.TrimSpace(req.ModelID)),
		BaseURL:      strings.TrimSpace(req.BaseURL),
		APIKey:       req.APIKey,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, status)
}
