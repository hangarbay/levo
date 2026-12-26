package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWindowAPIRequiresTokenAndSwitchesModes(t *testing.T) {
	ctl := newWindowControl()
	var modes []string
	ctl.SetImpl(func(mode string) error {
		modes = append(modes, mode)
		return nil
	}, "overlay")
	handler := &windowAPIHandler{next: http.NotFoundHandler(), control: ctl, token: "secret"}
	server := httptest.NewServer(handler)
	defer server.Close()

	do := func(method, path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, server.URL+path, nil)
		if token != "" {
			req.Header.Set("X-Levo-Token", token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := do(http.MethodPost, "/api/window/details", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/window/details", "secret"); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"mode":"details"`) {
		t.Fatalf("details = %d %s", rec.Code, rec.Body.String())
	}
	if ctl.Mode() != "details" {
		t.Fatalf("mode = %s", ctl.Mode())
	}
	if rec := do(http.MethodPost, "/api/window/overlay", "secret"); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"mode":"overlay"`) {
		t.Fatalf("overlay = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/window/expanded", "secret"); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"mode":"expanded"`) {
		t.Fatalf("expanded = %d %s", rec.Code, rec.Body.String())
	}
	if len(modes) != 3 || modes[0] != "details" || modes[1] != "overlay" || modes[2] != "expanded" {
		t.Fatalf("native calls = %v", modes)
	}
}

func TestWindowControlUnavailable(t *testing.T) {
	ctl := newWindowControl()
	ctl.SetUnavailable()
	if err := ctl.Show("details"); err == nil {
		t.Fatal("fallback window control accepted a mode")
	}
	if ctl.Mode() != "overlay" {
		t.Fatalf("fallback mode = %s", ctl.Mode())
	}
}
