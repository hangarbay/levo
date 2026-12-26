package app_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/app"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/storage/vault"
	"github.com/hangarbay/levo/internal/testkit"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

func newAppForModel(t *testing.T, db string, v vault.Vault) *app.App {
	t.Helper()
	a, err := app.New(context.Background(), app.Config{
		StorePath: db, Driver: fakedriver.New(), ModelURL: "http://127.0.0.1:1",
		ProviderID: "ollama", ModelID: "llama3", Now: time.Now, Vault: v,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Store.Close() })
	return a
}

func closedHTTPSLoopback(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "https://" + ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return url
}

func TestConfigureModel_ProvidersSecretsAndPersistence(t *testing.T) {
	ctx := context.Background()
	db := testkit.TempSQLitePath(t)
	v := vault.NewMemoryVault()
	a := newAppForModel(t, db, v)

	// Local configuration stays loopback-only and has no credential.
	status, err := a.ConfigureModel(ctx, app.ModelSelection{
		ProviderKind: app.ProviderLocal, ProviderID: "ollama", ModelID: "llama3",
		BaseURL: "http://127.0.0.1:11434",
	})
	if err != nil || status.Reachable {
		t.Fatalf("local status = %+v, %v", status, err)
	}
	if status.AuthMode != domain.AuthLocalSocket || status.HasCredential || status.ConsentRequired {
		t.Fatalf("local status = %+v", status)
	}

	// Non-loopback local endpoints are rejected.
	if _, err := a.ConfigureModel(ctx, app.ModelSelection{
		ProviderKind: app.ProviderLocal, ProviderID: "ollama", ModelID: "llama3", BaseURL: "http://example.com",
	}); err == nil {
		t.Fatal("non-loopback local endpoint accepted")
	}

	// A cloud provider requires an API key, stores it out of the app, and
	// marks data leaving the device as consent-gated.
	if _, err := a.ConfigureModel(ctx, app.ModelSelection{
		ProviderKind: app.ProviderOpenAI, ProviderID: "openai", ModelID: "gpt-x",
		BaseURL: closedHTTPSLoopback(t),
	}); err == nil || !strings.Contains(err.Error(), "api_key is required") {
		t.Fatalf("cloud without key err = %v", err)
	}
	offline := closedHTTPSLoopback(t)
	status, err = a.ConfigureModel(ctx, app.ModelSelection{
		ProviderKind: app.ProviderOpenAI, ProviderID: "openai", ModelID: "gpt-x",
		BaseURL: offline, APIKey: "sk-secret-value-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if status.Reachable || status.Error == "" || status.AuthMode != domain.AuthAPIKey ||
		!status.HasCredential || !status.ConsentRequired {
		t.Fatalf("cloud status = %+v", status)
	}
	joined := status.Error + "\n" + status.BaseURL
	if strings.Contains(joined, "sk-secret-value-123") {
		t.Fatal("status leaks the API key")
	}
	raw, ok, err := a.Store.LoadSetting(ctx, "model.config")
	if err != nil || !ok || strings.Contains(raw, "sk-secret-value-123") {
		t.Fatalf("settings leak secret: %q %v %v", raw, ok, err)
	}

	// A restart restores the credential from the same vault and keeps the
	// cloud provider consent-gated.
	a2 := newAppForModel(t, db, v)
	status = a2.ModelStatus(ctx)
	if status.ProviderKind != app.ProviderOpenAI || status.ProviderID != "openai" ||
		!status.HasCredential || !status.ConsentRequired || status.Reachable {
		t.Fatalf("restarted status = %+v", status)
	}
	if strings.Contains(status.Error, "sk-secret-value-123") {
		t.Fatal("restart error leaks the API key")
	}

	// Switching back to a local provider removes the cloud configuration.
	status, err = a2.ConfigureModel(ctx, app.ModelSelection{
		ProviderKind: app.ProviderLocal, ProviderID: "ollama", ModelID: "llama3",
		BaseURL: "http://127.0.0.1:11434",
	})
	if err != nil {
		t.Fatal(err)
	}
	if status.ConsentRequired || status.HasCredential || status.AuthMode != domain.AuthLocalSocket {
		t.Fatalf("switched status = %+v", status)
	}
	if a2.ActiveProviderID() != "ollama" {
		t.Fatalf("active provider = %s", a2.ActiveProviderID())
	}
}

func TestCloudBaseURL_RequiresHTTPS(t *testing.T) {
	// Covered through ConfigureModel: an http cloud endpoint is rejected.
	ctx := context.Background()
	a := newAppForModel(t, testkit.TempSQLitePath(t), vault.NewMemoryVault())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	if _, err := a.ConfigureModel(ctx, app.ModelSelection{
		ProviderKind: app.ProviderOpenAICompatible, ProviderID: "openai-compatible", ModelID: "m",
		BaseURL: srv.URL, APIKey: "k",
	}); err == nil {
		t.Fatal("plain-http cloud endpoint accepted")
	}
}

func TestChatGPTConfigRestoresAndUsesLoginFlow(t *testing.T) {
	ctx := context.Background()
	db := testkit.TempSQLitePath(t)
	v := vault.NewMemoryVault()
	a := newAppForModel(t, db, v)
	if _, err := a.ConfigureModel(ctx, app.ModelSelection{
		ProviderKind: app.ProviderChatGPT, ProviderID: "chatgpt", ModelID: "gpt-5.1-codex",
	}); err == nil || !strings.Contains(err.Error(), "sign-in flow") {
		t.Fatalf("direct ChatGPT configure err = %v", err)
	}

	// Simulate the token bundle and saved config a completed sign-in writes.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	defer srv.Close()
	b := credbroker.New(v)
	handle, vaultID, err := b.StoreRestorable("chatgpt", domain.AuthSubscriptionSession,
		`{"access_token":"at","refresh_token":"rt","expires_at":4102444800,"account_id":"acct"}`)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{
		"provider_kind": "chatgpt", "provider_id": "chatgpt", "model_id": "gpt-5.1-codex",
		"base_url": srv.URL, "auth_mode": "SubscriptionSession",
		"credential_id": handle.HandleID, "credential_vault": vaultID,
	})
	if err := a.Store.SaveSetting(ctx, "model.config", string(raw)); err != nil {
		t.Fatal(err)
	}
	_ = a.Store.Close()

	a2 := newAppForModel(t, db, v)
	status := a2.ModelStatus(ctx)
	if status.ProviderKind != app.ProviderChatGPT || status.AuthMode != domain.AuthSubscriptionSession ||
		!status.HasCredential || !status.ConsentRequired || !status.Reachable {
		t.Fatalf("restored ChatGPT status = %+v", status)
	}
	if !a2.ActiveModelIsCloud() {
		t.Fatal("ChatGPT subscription should be cloud consent-gated")
	}

	// Login start returns an official authorization URL and pending status; the
	// flow can be cancelled cleanly.
	id, authURL, err := a2.StartChatGPTLogin(ctx, "chatgpt", "gpt-5.1-codex")
	if err != nil {
		t.Skipf("OAuth callback ports unavailable: %v", err)
	}
	if id == "" || !strings.Contains(authURL, "auth.openai.com/oauth/authorize") {
		t.Fatalf("login start = %q %q", id, authURL)
	}
	if st, ok := a2.ChatGPTLoginStatus(id); !ok || st.Status != "pending" {
		t.Fatalf("login status = %+v, %v", st, ok)
	}
	if !a2.CancelChatGPTLogin(id) {
		t.Fatal("CancelChatGPTLogin = false")
	}
}
