package apitoken_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/adapters/apitoken"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/storage/vault"
)

type capture struct {
	calls    atomic.Int64
	auth     string
	apiKey   string
	version  string
	lastBody string
	authFail atomic.Bool
}

func (c *capture) server(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		c.calls.Add(1)
		if c.authFail.Load() {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		c.auth = r.Header.Get("Authorization")
		c.apiKey = r.Header.Get("x-api-key")
		c.version = r.Header.Get("anthropic-version")
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		c.calls.Add(1)
		c.auth = r.Header.Get("Authorization")
		c.apiKey = r.Header.Get("x-api-key")
		c.version = r.Header.Get("anthropic-version")
		body, _ := io.ReadAll(r.Body)
		c.lastBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "cloud answer"}}},
			"usage":   map[string]int{"prompt_tokens": 5, "completion_tokens": 2},
		})
	})
	return httptest.NewServer(mux)
}

func TestApiToken_ProbeCompleteAndRedactionEnforcement(t *testing.T) {
	cap := &capture{}
	srv := cap.server(t)
	defer srv.Close()
	broker := credbroker.New(vault.NewMemoryVault())
	handle, err := broker.Store("openai", domain.AuthAPIKey, "sk-test-key")
	if err != nil {
		t.Fatal(err)
	}
	a, err := apitoken.New(apitoken.Config{ProviderID: "openai", ModelID: "gpt-x", BaseURL: srv.URL}, broker, handle)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if rec := a.Record(); rec.AuthMode != domain.AuthAPIKey {
		t.Fatalf("Record auth = %s", rec.AuthMode)
	}
	probe, err := a.Probe(context.Background())
	if err != nil || !probe.Reachable || !probe.AuthValid || cap.auth != "Bearer sk-test-key" {
		t.Fatalf("Probe = %+v, %v, auth=%q", probe, err, cap.auth)
	}

	// A cloud call without a redacted extract is refused before any network call.
	before := cap.calls.Load()
	req := spi.Request{
		Model: domain.ModelRequest{RunID: "r", StepID: "s", PrivacyZone: domain.PrivacyZone{Mode: domain.PrivacyCloudOptIn, AllowedProviders: []domain.ProviderId{"openai"}}},
		Input: "RAW UNREDACTED SECRET hunter2",
	}
	if _, err := a.Complete(context.Background(), req); !errors.Is(err, spi.ErrRedactionRequired) {
		t.Fatalf("Complete(nil extract) err = %v, want ErrRedactionRequired", err)
	}
	if cap.calls.Load() != before {
		t.Fatal("adapter contacted provider despite missing extract")
	}

	// With an extract, only the redacted text is sent; the raw Input never is.
	req.Extract = &domain.EgressExtract{Text: "redacted text only", Redactions: []string{"password-field in AX path /p"}}
	resp, err := a.Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Thought == nil || *resp.Thought != "cloud answer" || resp.Usage.TokensIn != 5 {
		t.Fatalf("response = %+v", resp)
	}
	if strings.Contains(cap.lastBody, "RAW UNREDACTED") || strings.Contains(cap.lastBody, "hunter2") {
		t.Fatalf("raw input leaked to provider: %s", cap.lastBody)
	}
	if !strings.Contains(cap.lastBody, "redacted text only") {
		t.Fatalf("provider did not receive the extract: %s", cap.lastBody)
	}
	// The API key travels only in the Authorization header, never in errors.
	if cap.auth != "Bearer sk-test-key" {
		t.Fatalf("auth header = %q", cap.auth)
	}
}

func TestApiToken_AuthFailureMapsToTaxonomyWithoutLeakingKey(t *testing.T) {
	cap := &capture{}
	cap.authFail.Store(true)
	srv := cap.server(t)
	defer srv.Close()
	broker := credbroker.New(vault.NewMemoryVault())
	handle, _ := broker.Store("anthropic", domain.AuthAPIKey, "sk-ant-secret-key")
	a, err := apitoken.New(apitoken.Config{
		ProviderID: "anthropic", ModelID: "claude-x", BaseURL: srv.URL,
		AuthHeader: "x-api-key", ExtraHeaders: map[string]string{"anthropic-version": "2023-06-01"},
	}, broker, handle)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := a.Probe(context.Background())
	if !errors.Is(err, spi.ErrAuthRejected) {
		t.Fatalf("Probe err = %v, want ErrAuthRejected", err)
	}
	if !probe.Reachable || probe.AuthValid {
		t.Fatalf("probe = %+v, want reachable but auth-invalid", probe)
	}
	if strings.Contains(err.Error(), "sk-ant-secret-key") {
		t.Fatal("error leaks secret")
	}
	// Direct Complete with a working auth header would send x-api-key; verify header mapping on success path.
	cap.authFail.Store(false)
	if _, err := a.Probe(context.Background()); err != nil {
		t.Fatalf("Probe after fixing auth: %v", err)
	}
	if cap.apiKey != "sk-ant-secret-key" || cap.version != "2023-06-01" || cap.auth != "" {
		t.Fatalf("headers apiKey=%q version=%q auth=%q", cap.apiKey, cap.version, cap.auth)
	}
}

func TestApiToken_HandleMismatchRejected(t *testing.T) {
	broker := credbroker.New(vault.NewMemoryVault())
	handle, _ := broker.Store("openai", domain.AuthAPIKey, "key")
	_, err := apitoken.New(apitoken.Config{ProviderID: "anthropic", ModelID: "m", BaseURL: "https://api.example.com"}, broker, handle)
	if err == nil {
		t.Fatal("expected mismatch error")
	}
}
