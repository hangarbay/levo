//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/app"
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

// TestPhase5_LocalAPIGate is the Phase 5 integration gate: the wired app
// behind the token-protected HTTP API, driven from start to review, approve,
// execute and completion against a scripted local model server.
func TestPhase5_LocalAPIGate(t *testing.T) {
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
