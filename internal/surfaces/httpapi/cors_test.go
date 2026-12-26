package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hangarbay/levo/internal/app"
	"github.com/hangarbay/levo/internal/surfaces/httpapi"
)

func TestCORS_OnlyDesktopOriginsAllowed(t *testing.T) {
	srv, err := httpapi.New(&app.App{}, "secret")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/tasks", nil)
		req.Header.Set("Origin", origin)
		if method == http.MethodOptions {
			req.Header.Set("Access-Control-Request-Method", "GET")
			req.Header.Set("Access-Control-Request-Headers", "x-levo-token")
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	for _, origin := range []string{"http://127.0.0.1:5173", "http://localhost:5173", "tauri://localhost", "http://tauri.localhost"} {
		rec := do(http.MethodOptions, origin)
		if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != origin {
			t.Fatalf("preflight from %s = %d %v", origin, rec.Code, rec.Header())
		}
		if rec := do(http.MethodGet, origin); rec.Code != http.StatusUnauthorized {
			t.Fatalf("tokenless GET from %s = %d, want 401", origin, rec.Code)
		}
	}
	for _, origin := range []string{"https://evil.example", "http://127.0.0.1:5173.evil.example", "null"} {
		rec := do(http.MethodOptions, origin)
		if rec.Code == http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("preflight from %s was allowed: %d %v", origin, rec.Code, rec.Header())
		}
	}
}
