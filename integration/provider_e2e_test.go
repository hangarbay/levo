//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/app"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/storage/vault"
	"github.com/hangarbay/levo/internal/surfaces/httpapi"
	"github.com/hangarbay/levo/internal/testkit"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

// TestProviderE2EGate drives the real HTTP surface through the ChatGPT
// subscription adapter against a fake Codex SSE provider: consent gate, start,
// model payload (goal + authorized image), streamed result, and lifecycle.
func TestProviderE2EGate(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var bodies []string
	var auths []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			_, _ = w.Write([]byte(`{"models":[]}`))
		case "/responses":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			bodies = append(bodies, string(body))
			auths = append(auths, r.Header.Get("Authorization")+"|"+r.Header.Get("chatgpt-account-id"))
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: response.output_text.delta\n")
			_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","delta":"{\"actions\":[]}"}`+"\n\n")
			_, _ = io.WriteString(w, "event: response.completed\n")
			_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"usage":{"input_tokens":7,"output_tokens":2}}}`+"\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()

	db := testkit.TempSQLitePath(t)
	v := vault.NewMemoryVault()
	a0, err := app.New(ctx, app.Config{
		StorePath: db, Driver: fakedriver.New(), ModelURL: "http://127.0.0.1:1",
		ProviderID: "ollama", ModelID: "llama3", Now: time.Now, Vault: v,
	})
	if err != nil {
		t.Fatal(err)
	}
	b := credbroker.New(v)
	handle, vaultID, err := b.StoreRestorable("chatgpt", domain.AuthSubscriptionSession,
		`{"access_token":"at-e2e","refresh_token":"rt-e2e","expires_at":4102444800,"account_id":"acct-e2e"}`)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{
		"provider_kind": "chatgpt", "provider_id": "chatgpt", "model_id": "gpt-5.1-codex",
		"base_url": provider.URL, "auth_mode": "SubscriptionSession",
		"credential_id": handle.HandleID, "credential_vault": vaultID, "supports_vision": true,
	})
	if err := a0.Store.SaveSetting(ctx, "model.config", string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := a0.Store.Close(); err != nil {
		t.Fatal(err)
	}

	drv := fakedriver.New()
	a, err := app.New(ctx, app.Config{
		StorePath: db, Driver: drv, ModelURL: "http://127.0.0.1:1",
		ProviderID: "ollama", ModelID: "llama3", Now: time.Now, Vault: v,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Store.Close()
	status := a.ModelStatus(ctx)
	if !status.Reachable || status.ProviderKind != app.ProviderChatGPT || !status.SupportsScreen {
		t.Fatalf("restored provider status = %+v", status)
	}
	srv, err := httpapi.New(a, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	startBody := map[string]any{"goal": "Is water wet?", "zone": "cloud", "task_id": "task-e2e", "screen_frames": true}
	if code, _ := apiCall(t, "POST", ts.URL+"/api/runs", "test-token", startBody); code != http.StatusConflict {
		t.Fatalf("unconsented start = %d, want 409", code)
	}
	if code, _ := apiCall(t, "POST", ts.URL+"/api/consents/grant", "test-token", map[string]any{
		"task_id": "task-e2e", "provider_id": "chatgpt", "scopes": []string{"RedactedContext", "ScreenFrames"},
	}); code != 200 {
		t.Fatalf("consent grant = %d", code)
	}
	code, started := apiCall(t, "POST", ts.URL+"/api/runs", "test-token", startBody)
	if code != 200 {
		t.Fatalf("start = %d %v", code, started)
	}
	runID := started["run_id"].(string)
	drv.PushObservation(driver.Observation{
		Digest:    domain.Observation{CapturedAt: 1, ScreenDigest: "s", AXDigest: "a"},
		OCRText:   "water is liquid",
		Image:     []byte("PNG-E2E"),
		ImageMIME: "image/png",
	})
	code, step := apiCall(t, "POST", ts.URL+"/api/runs/"+runID+"/step", "test-token", nil)
	if code != 200 || step["done"] != true || step["result"] != `{"actions":[]}` {
		t.Fatalf("step = %d %v", code, step)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(bodies))
	}
	if auths[0] != "Bearer at-e2e|acct-e2e" {
		t.Fatalf("auth headers = %q", auths[0])
	}
	body := bodies[0]
	for _, want := range []string{`"stream":true`, `"store":false`, "Is water wet?", "water is liquid", "input_image", "UE5HLUUyRQ=="} {
		if !strings.Contains(body, want) {
			t.Fatalf("provider request missing %q: %s", want, body)
		}
	}
	if !strings.Contains(body, "data:image/png;base64") {
		t.Fatalf("provider image data missing: %s", body)
	}
}
