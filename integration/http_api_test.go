//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/app"
	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/vault"
	"github.com/hangarbay/levo/internal/surfaces/httpapi"
	"github.com/hangarbay/levo/internal/testkit"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

func apiCall(t *testing.T, method, url, token string, body any) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Levo-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// TestLocalAPIGate covers the local HTTP API: the wired app
// behind the token-protected HTTP API, driven from start to review, approve,
// execute and completion against a scripted local model server.
func TestLocalAPIGate(t *testing.T) {
	ctx := context.Background()
	model := newModelServer(t, editPlan, emptyPlan)
	drv := fakedriver.New()
	a, err := app.New(ctx, app.Config{
		StorePath:  testkit.TempSQLitePath(t),
		Driver:     drv,
		ModelURL:   model.URL(),
		ProviderID: "ollama",
		ModelID:    "llama3",
		Now:        time.Now,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer a.Store.Close()
	srv, err := httpapi.New(a, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Static page is served without a token; API requires it.
	resp, err := http.Get(ts.URL + "/")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET / = %v, %v", resp, err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), "levo") || !strings.Contains(string(page), "review") {
		t.Fatal("embedded UI page missing expected content")
	}
	if code, _ := apiCall(t, "POST", ts.URL+"/api/runs", "", map[string]string{"goal": "x"}); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated start status = %d, want 401", code)
	}
	if code, _ := apiCall(t, "GET", ts.URL+"/api/events", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated events status = %d, want 401", code)
	}

	// Start a run.
	code, started := apiCall(t, "POST", ts.URL+"/api/runs", "test-token", map[string]any{"goal": "put 4820 into the expense sheet", "task_id": "task-api"})
	if code != 200 {
		t.Fatalf("start status = %d, body = %v", code, started)
	}
	runID, _ := started["run_id"].(string)
	if runID == "" {
		t.Fatal("no run id returned")
	}
	runURL := ts.URL + "/api/runs/" + runID

	// Step 1: model proposes an Edit; run pauses for review.
	drv.PushObservation(drvObs("screen-1", "ax-1", time.Now().Unix()))
	code, stepped := apiCall(t, "POST", runURL+"/step", "test-token", nil)
	if code != 200 || stepped["paused_for_review"] != true {
		t.Fatalf("step 1 = %d %v, want paused_for_review", code, stepped)
	}
	// The review endpoint returns the full action content (no truncation).
	code, view := apiCall(t, "GET", runURL, "test-token", nil)
	if code != 200 || view["state"] != "AwaitingReview" {
		t.Fatalf("get run = %d %v", code, view)
	}
	review, _ := view["review"].(map[string]any)
	if review == nil || review["content"] != "4820" || review["app"] != "Numbers" {
		t.Fatalf("review view = %v, want full content and target", review)
	}
	if args, _ := review["arguments"].(map[string]any); args["text"] != "4820" {
		t.Fatalf("review arguments = %v", review["arguments"])
	}
	if len(drv.Injected()) != 0 {
		t.Fatal("action executed before approval")
	}

	// Approve: re-observation matches, action executes once.
	drv.PushObservation(drvObs("screen-1", "ax-1", time.Now().Unix()))
	drv.PushObservation(drvObs("screen-2", "ax-1", time.Now().Unix()))
	code, decided := apiCall(t, "POST", runURL+"/review", "test-token", map[string]string{"kind": "approve"})
	if code != 200 {
		t.Fatalf("approve = %d %v", code, decided)
	}
	if injected := drv.Injected(); len(injected) != 1 || injected[0].Arguments["text"] != "4820" {
		t.Fatalf("injected = %+v, want one Type 4820", injected)
	}

	// Step 2: the model returns an empty plan → run completes.
	drv.PushObservation(drvObs("screen-2", "ax-1", time.Now().Unix()))
	code, stepped = apiCall(t, "POST", runURL+"/step", "test-token", nil)
	if code != 200 || stepped["done"] != true {
		t.Fatalf("step 2 = %d %v, want done", code, stepped)
	}
	code, view = apiCall(t, "GET", runURL, "test-token", nil)
	if code != 200 || view["state"] != "Ended" {
		t.Fatalf("final run view = %d %v, want Ended", code, view)
	}

	// Cancel closes a running run and further lifecycle calls are refused.
	code, started = apiCall(t, "POST", ts.URL+"/api/runs", "test-token", map[string]any{"goal": "another task"})
	if code != 200 {
		t.Fatalf("second start = %d %v", code, started)
	}
	second := ts.URL + "/api/runs/" + started["run_id"].(string)
	if code, _ := apiCall(t, "POST", second+"/cancel", "test-token", nil); code != 200 {
		t.Fatalf("cancel = %d", code)
	}
	if code, view := apiCall(t, "GET", second, "test-token", nil); code != 200 || view["state"] != "Cancelled" {
		t.Fatalf("cancelled view = %v", view)
	}
}

// TestSurfaceLedgerGate covers the desktop-surface ledgers over the live API:
// task queue states, the review countdown and budget line, the memory store
// with scope and origin task, and per-task consent grant/revoke.
func TestSurfaceLedgerGate(t *testing.T) {
	ctx := context.Background()
	model := newModelServer(t, editPlan, emptyPlan)
	drv := fakedriver.New()
	a, err := app.New(ctx, app.Config{
		StorePath:  testkit.TempSQLitePath(t),
		Driver:     drv,
		ModelURL:   model.URL(),
		ProviderID: "ollama",
		ModelID:    "llama3",
		Now:        time.Now,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer a.Store.Close()
	srv, err := httpapi.New(a, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Start a run with a task id: the task appears Active in the queue.
	code, started := apiCall(t, "POST", ts.URL+"/api/runs", "test-token",
		map[string]any{"goal": "ledger task", "task_id": "task-ledger"})
	if code != 200 {
		t.Fatalf("start = %d %v", code, started)
	}
	runURL := ts.URL + "/api/runs/" + started["run_id"].(string)
	code, tasks := apiCall(t, "GET", ts.URL+"/api/tasks", "test-token", nil)
	if code != 200 {
		t.Fatalf("tasks = %d %v", code, tasks)
	}
	list, _ := tasks["tasks"].([]any)
	if len(list) != 1 {
		t.Fatalf("tasks = %v, want one task", tasks)
	}
	entry, _ := list[0].(map[string]any)
	if entry["id"] != "task-ledger" || entry["state"] != "Active" || entry["goal"] != "ledger task" {
		t.Fatalf("task entry = %v", entry)
	}

	// macOS permissions are exposed to the desktop onboarding UI.
	code, perms := apiCall(t, "GET", ts.URL+"/api/permissions", "test-token", nil)
	if code != 200 {
		t.Fatalf("permissions = %d %v", code, perms)
	}
	pmap, _ := perms["permissions"].(map[string]any)
	if pmap == nil || pmap["accessibility"] != "granted" {
		t.Fatalf("permissions payload = %v", perms)
	}
	if code, req := apiCall(t, "POST", ts.URL+"/api/permissions/accessibility/request", "test-token", nil); code != 200 || req["state"] != "granted" {
		t.Fatalf("request permission = %d %v", code, req)
	}
	if code, _ := apiCall(t, "GET", ts.URL+"/api/permissions", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated permissions status = %d, want 401", code)
	}

	// Step to a pending review: the run view carries the countdown and budget.
	drv.PushObservation(drvObs("screen-1", "ax-1", time.Now().Unix()))
	code, _ = apiCall(t, "POST", runURL+"/step", "test-token", nil)
	if code != 200 {
		t.Fatalf("step = %d", code)
	}
	code, view := apiCall(t, "GET", runURL, "test-token", nil)
	if code != 200 || view["state"] != "AwaitingReview" {
		t.Fatalf("run view = %d %v", code, view)
	}
	review, _ := view["review"].(map[string]any)
	if review == nil || review["expires_at"].(float64) <= 0 {
		t.Fatalf("review missing expiry: %v", review)
	}
	if review["content"] != "4820" {
		t.Fatalf("review content = %v, want full content", review["content"])
	}
	if now, ok := view["now"].(float64); !ok || now <= 0 {
		t.Fatalf("run view missing server now: %v", view)
	}
	budget, _ := view["budget"].(map[string]any)
	if budget == nil || budget["max_steps"].(float64) <= 0 || budget["steps"].(float64) < 1 {
		t.Fatalf("budget line missing: %v", view["budget"])
	}

	// Memory: the user writes Task- and User-scope entries; the ledger shows
	// scope and origin task; delete and export work.
	code, _ = apiCall(t, "POST", ts.URL+"/api/memory", "test-token",
		map[string]any{"key": "sheet", "scope": "Task", "task_id": "task-ledger", "value": "expense data"})
	if code != 200 {
		t.Fatalf("memory task write = %d", code)
	}
	code, _ = apiCall(t, "POST", ts.URL+"/api/memory", "test-token",
		map[string]any{"key": "tone", "scope": "User", "value": "terse"})
	if code != 200 {
		t.Fatalf("memory user write = %d", code)
	}
	code, mem := apiCall(t, "GET", ts.URL+"/api/memory", "test-token", nil)
	if code != 200 {
		t.Fatalf("memory list = %d %v", code, mem)
	}
	entries, _ := mem["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("memory entries = %v, want 2", entries)
	}
	var sawTask, sawUser bool
	for _, e := range entries {
		m := e.(map[string]any)
		switch m["scope"] {
		case "Task":
			if m["task_id"] != "task-ledger" || m["key"] != "sheet" {
				t.Fatalf("task entry = %v", m)
			}
			sawTask = true
		case "User":
			if m["task_id"] != nil && m["task_id"] != "" {
				t.Fatalf("user entry carries a task: %v", m)
			}
			sawUser = true
		}
	}
	if !sawTask || !sawUser {
		t.Fatalf("memory entries missing a scope: %v", entries)
	}
	code, _ = apiCall(t, "DELETE", ts.URL+"/api/memory?scope=User&key=tone", "test-token", nil)
	if code != 200 {
		t.Fatalf("memory delete = %d", code)
	}
	code, mem = apiCall(t, "GET", ts.URL+"/api/memory/export", "test-token", nil)
	if code != 200 || len(mem["entries"].([]any)) != 1 {
		t.Fatalf("memory export = %d %v", code, mem)
	}

	// Consents: grant for the task, list, then per-task revoke.
	code, _ = apiCall(t, "POST", ts.URL+"/api/consents/grant", "test-token",
		map[string]any{"task_id": "task-ledger", "provider_id": "openai", "scopes": []string{"RedactedContext"}})
	if code != 200 {
		t.Fatalf("consent grant = %d", code)
	}
	code, consents := apiCall(t, "GET", ts.URL+"/api/consents", "test-token", nil)
	if code != 200 {
		t.Fatalf("consents = %d %v", code, consents)
	}
	entries, _ = consents["consents"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["task_id"] != "task-ledger" {
		t.Fatalf("consents = %v", consents)
	}
	code, _ = apiCall(t, "POST", ts.URL+"/api/consents/revoke", "test-token",
		map[string]any{"task_id": "task-ledger", "provider_id": "openai"})
	if code != 200 {
		t.Fatalf("consent revoke = %d", code)
	}
	if code, consents := apiCall(t, "GET", ts.URL+"/api/consents", "test-token", nil); len(consents["consents"].([]any)) != 0 {
		t.Fatalf("consents after revoke = %d %v", code, consents)
	}

	// Cancelling the run cancels the task in the queue.
	if code, _ := apiCall(t, "POST", runURL+"/cancel", "test-token", nil); code != 200 {
		t.Fatalf("cancel = %d", code)
	}
	if code, tasks := apiCall(t, "GET", ts.URL+"/api/tasks", "test-token", nil); code != 200 || tasks["tasks"].([]any)[0].(map[string]any)["state"] != "Cancelled" {
		t.Fatalf("tasks after cancel = %v", tasks)
	}
}

// TestModelSetupGate covers the first-run model wizard surface: current model
// status, loopback validation, saving an unreachable runtime for later, and
// persistence of the chosen model across restarts.
func TestModelSetupGate(t *testing.T) {
	ctx := context.Background()
	model1 := newModelServer(t, emptyPlan)
	model2 := newModelServer(t, emptyPlan)
	db := testkit.TempSQLitePath(t)
	drv := fakedriver.New()
	a, err := app.New(ctx, app.Config{
		StorePath: db, Driver: drv, ModelURL: model1.URL(), ProviderID: "ollama", ModelID: "llama3", Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := httpapi.New(a, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	if code, _ := apiCall(t, "GET", ts.URL+"/api/model", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated model status = %d, want 401", code)
	}
	code, status := apiCall(t, "GET", ts.URL+"/api/model", "test-token", nil)
	if code != 200 || status["reachable"] != true || status["model_id"] != "llama3" || status["base_url"] != model1.URL() {
		t.Fatalf("model status = %d %v", code, status)
	}

	// Non-loopback endpoints are rejected without changing the config.
	if code, res := apiCall(t, "POST", ts.URL+"/api/model", "test-token",
		map[string]any{"model_id": "x", "base_url": "http://example.com"}); code != http.StatusBadRequest {
		t.Fatalf("non-loopback config = %d %v, want 400", code, res)
	}

	// A configured endpoint that is not running yet is saved as unreachable.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	offline := "http://" + ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	code, saved := apiCall(t, "POST", ts.URL+"/api/model", "test-token",
		map[string]any{"model_id": "offline", "base_url": offline})
	if code != 200 || saved["reachable"] != false || saved["error"] == "" {
		t.Fatalf("offline save = %d %v", code, saved)
	}

	// Saving a reachable runtime replaces the configuration immediately.
	code, saved = apiCall(t, "POST", ts.URL+"/api/model", "test-token",
		map[string]any{"provider_id": "ollama", "model_id": "qwen2.5", "base_url": model2.URL()})
	if code != 200 || saved["reachable"] != true || saved["model_id"] != "qwen2.5" {
		t.Fatalf("reachable save = %d %v", code, saved)
	}
	code, status = apiCall(t, "GET", ts.URL+"/api/model", "test-token", nil)
	if code != 200 || status["model_id"] != "qwen2.5" || status["base_url"] != model2.URL() {
		t.Fatalf("model after save = %d %v", code, status)
	}

	// The saved model survives a restart even when CLI defaults differ.
	if err := a.Store.Close(); err != nil {
		t.Fatal(err)
	}
	a2, err := app.New(ctx, app.Config{
		StorePath: db, Driver: fakedriver.New(), ModelURL: model1.URL(),
		ProviderID: "ollama", ModelID: "llama3", Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a2.Store.Close()
	srv2, err := httpapi.New(a2, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	ts2 := httptest.NewServer(srv2.Handler())
	defer ts2.Close()
	if code, status := apiCall(t, "GET", ts2.URL+"/api/model", "test-token", nil); code != 200 ||
		status["model_id"] != "qwen2.5" || status["base_url"] != model2.URL() {
		t.Fatalf("model after restart = %d %v", code, status)
	}
}

// TestCloudModelConsentGate covers cloud provider configuration through the
// setup API and the per-task consent gate before a cloud run starts.
func TestCloudModelConsentGate(t *testing.T) {
	ctx := context.Background()
	a, err := app.New(ctx, app.Config{
		StorePath:  testkit.TempSQLitePath(t),
		Driver:     fakedriver.New(),
		ModelURL:   "http://127.0.0.1:1",
		ProviderID: "ollama",
		ModelID:    "llama3",
		Now:        time.Now,
		Vault:      vault.NewMemoryVault(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Store.Close()
	srv, err := httpapi.New(a, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	events, err := a.Bus.Subscribe("consent-test", eventbus.Options{})
	if err != nil {
		t.Fatal(err)
	}

	// The local-only default refuses a Cloud run with a clear error.
	if code, res := apiCall(t, "POST", ts.URL+"/api/runs", "test-token",
		map[string]any{"goal": "cloud task", "zone": "cloud", "task_id": "task-cloud"}); code != http.StatusConflict {
		t.Fatalf("cloud run with local provider = %d %v, want 409", code, res)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	offline := "https://" + ln.Addr().String()
	_ = ln.Close()
	const secret = "sk-cloud-secret-123"
	code, saved := apiCall(t, "POST", ts.URL+"/api/model", "test-token", map[string]any{
		"provider_kind": "openai", "provider_id": "openai", "model_id": "gpt-x",
		"base_url": offline, "api_key": secret,
	})
	if code != 200 || saved["consent_required"] != true || saved["has_credential"] != true || saved["reachable"] != false {
		t.Fatalf("cloud config = %d %v", code, saved)
	}
	for _, v := range saved {
		if s, ok := v.(string); ok && strings.Contains(s, secret) {
			t.Fatalf("model status leaked the API key: %v", saved)
		}
	}

	// Starting a Cloud run without consent is refused and emits a request.
	code, res := apiCall(t, "POST", ts.URL+"/api/runs", "test-token",
		map[string]any{"goal": "cloud task", "zone": "cloud", "task_id": "task-cloud"})
	if code != http.StatusConflict || !strings.Contains(res["error"].(string), "consent required") {
		t.Fatalf("unconsented cloud start = %d %v", code, res)
	}
	select {
	case evt := <-events:
		if evt.Type != domain.EventConsentRequested || evt.Payload["task_id"] != "task-cloud" ||
			evt.Payload["provider_id"] != "openai" || evt.Payload["scopes"] != "RedactedContext" {
			t.Fatalf("consent event = %+v", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("no ConsentRequested event emitted")
	}

	// An explicit Screen toggle asks for both redacted context and screen
	// frames; nothing is sent until the user grants those scopes.
	code, res = apiCall(t, "POST", ts.URL+"/api/runs", "test-token",
		map[string]any{"goal": "cloud task", "zone": "cloud", "task_id": "task-frames", "screen_frames": true})
	if code != http.StatusConflict || !strings.Contains(res["error"].(string), "consent required") {
		t.Fatalf("unconsented screen-frame start = %d %v", code, res)
	}
	select {
	case evt := <-events:
		if evt.Payload["task_id"] != "task-frames" || evt.Payload["scopes"] != "RedactedContext,ScreenFrames" {
			t.Fatalf("screen-frame consent event = %+v", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("no ScreenFrames consent request emitted")
	}

	// Granting consent for that task lets the same Cloud start proceed.
	if code, res := apiCall(t, "POST", ts.URL+"/api/consents/grant", "test-token",
		map[string]any{"task_id": "task-cloud", "provider_id": "openai", "scopes": []string{"RedactedContext"}}); code != 200 {
		t.Fatalf("consent grant = %d %v", code, res)
	}
	if code, res := apiCall(t, "POST", ts.URL+"/api/runs", "test-token",
		map[string]any{"goal": "cloud task", "zone": "cloud", "task_id": "task-cloud"}); code != 200 || res["run_id"] == "" {
		t.Fatalf("consented cloud start = %d %v", code, res)
	}
}

// TestChatGPTLoginAPIGate covers the ChatGPT subscription sign-in endpoints:
// an authenticated user can start the official OAuth flow, poll its pending
// state, and cancel it cleanly.
func TestChatGPTLoginAPIGate(t *testing.T) {
	a, err := app.New(context.Background(), app.Config{
		StorePath: testkit.TempSQLitePath(t), Driver: fakedriver.New(),
		ModelURL: "http://127.0.0.1:1", ModelID: "llama3", Now: time.Now,
		Vault: vault.NewMemoryVault(), OpenBrowser: func(string) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Store.Close()
	srv, err := httpapi.New(a, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	if code, _ := apiCall(t, "POST", ts.URL+"/api/model/chatgpt/login", "", map[string]string{"model_id": "gpt-5.1-codex"}); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated login start = %d, want 401", code)
	}
	code, started := apiCall(t, "POST", ts.URL+"/api/model/chatgpt/login", "test-token", map[string]string{"model_id": "gpt-5.1-codex"})
	if code != 200 {
		t.Skipf("OAuth callback port unavailable: %d %v", code, started)
	}
	loginID, _ := started["login_id"].(string)
	authURL, _ := started["auth_url"].(string)
	if loginID == "" || !strings.Contains(authURL, "auth.openai.com/oauth/authorize") {
		t.Fatalf("login start = %v", started)
	}
	code, status := apiCall(t, "GET", ts.URL+"/api/model/chatgpt/login/"+loginID, "test-token", nil)
	if code != 200 || status["status"] != "pending" {
		t.Fatalf("login status = %d %v", code, status)
	}
	if !a.CancelChatGPTLogin(loginID) {
		t.Fatal("cancel login failed")
	}
	if code, _ := apiCall(t, "GET", ts.URL+"/api/model/chatgpt/login/"+loginID, "test-token", nil); code != http.StatusNotFound {
		t.Fatalf("cancelled login status = %d, want 404", code)
	}
}
