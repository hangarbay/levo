package chatgpt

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
	"time"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/storage/vault"
)

func tokenFor(t *testing.T, v vault.Vault, tok Token) (*credbroker.Broker, *Manager) {
	t.Helper()
	raw, err := jsonMarshal(tok)
	if err != nil {
		t.Fatal(err)
	}
	b := credbroker.New(v)
	h, _, err := b.StoreRestorable("chatgpt", domain.AuthSubscriptionSession, raw)
	if err != nil {
		t.Fatal(err)
	}
	return b, NewManager(b, h)
}

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

type staticTokens struct{ tok Token }

func (s staticTokens) Token(context.Context) (*Token, error) { return &s.tok, nil }

func TestAdapter_ProbeAndCompleteResponses(t *testing.T) {
	var probeAuth, account, originator string
	var lastBody string
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		probeAuth = r.Header.Get("Authorization")
		account = r.Header.Get("chatgpt-account-id")
		originator = r.Header.Get("originator")
		switch r.URL.Path {
		case "/models":
			if r.URL.Query().Get("client_version") == "" {
				http.Error(w, "missing version", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"models":[]}`))
		case "/responses":
			b, _ := io.ReadAll(r.Body)
			lastBody = string(b)
			w.Header().Set("Content-Type", "text/event-stream")
			item := `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{\"actions\":[]}"}]}`
			_, _ = io.WriteString(w, "event: response.output_text.delta\n")
			_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","delta":"{\"actions\":[]}"}`+"\n\n")
			_, _ = io.WriteString(w, "event: response.output_item.done\n")
			_, _ = io.WriteString(w, "data: "+item+"\n\n")
			_, _ = io.WriteString(w, "event: response.completed\n")
			_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"usage":{"input_tokens":11,"output_tokens":3}}}`+"\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a, err := New(Config{
		ProviderID: "chatgpt", ModelID: "gpt-5.1-codex", BaseURL: srv.URL,
		Tokens: staticTokens{tok: Token{AccessToken: "at-123", AccountID: "acct-9"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := a.Record(); rec.AuthMode != domain.AuthSubscriptionSession {
		t.Fatalf("record = %+v", rec)
	}
	probe, err := a.Probe(context.Background())
	if err != nil || !probe.Reachable || !probe.AuthValid {
		t.Fatalf("Probe = %+v, %v", probe, err)
	}
	if probeAuth != "Bearer at-123" || account != "acct-9" || originator != "levo" {
		t.Fatalf("headers auth=%q account=%q originator=%q", probeAuth, account, originator)
	}

	// Missing extract is refused before any network call.
	before := calls.Load()
	if _, err := a.Complete(context.Background(), spi.Request{Input: "RAW SECRET"}); !errors.Is(err, spi.ErrRedactionRequired) {
		t.Fatalf("Complete(nil extract) err = %v", err)
	}
	if calls.Load() != before {
		t.Fatal("adapter called backend without an extract")
	}

	req := spi.Request{
		Model:   domain.ModelRequest{PrivacyZone: domain.PrivacyZone{Mode: domain.PrivacyCloudOptIn, AllowedProviders: []domain.ProviderId{"chatgpt"}}},
		Input:   "RAW SECRET hunter2",
		Extract: &domain.EgressExtract{Text: "redacted text only"},
	}
	resp, err := a.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Thought == nil || *resp.Thought != `{"actions":[]}` || resp.Usage.TokensIn != 11 || resp.Usage.TokensOut != 3 {
		t.Fatalf("response = %+v", resp)
	}
	if strings.Contains(lastBody, "RAW SECRET") || strings.Contains(lastBody, "hunter2") || !strings.Contains(lastBody, "redacted text only") {
		t.Fatalf("request body leaked raw input: %s", lastBody)
	}
	if !strings.Contains(lastBody, `"model":"gpt-5.1-codex"`) ||
		!strings.Contains(lastBody, `"stream":true`) ||
		!strings.Contains(lastBody, `"tool_choice":"auto"`) ||
		!strings.Contains(lastBody, `"store":false`) ||
		!strings.Contains(lastBody, `"type":"input_text"`) {
		t.Fatalf("Codex request body invalid: %s", lastBody)
	}
}

func TestManagerRefreshesAndRotatesToken(t *testing.T) {
	idToken := signClaims(t, map[string]any{"chatgpt_account_id": "acct-refresh"})
	stubTokenServer(t, tokenResponse{AccessToken: "at-new", RefreshToken: "rt-new", IDToken: idToken, ExpiresIn: 3600})
	v := vault.NewMemoryVault()
	broker, mgr := tokenFor(t, v, Token{AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: time.Now().Unix() - 10})
	tok, err := mgr.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "at-new" || tok.RefreshToken != "rt-new" || tok.AccountID != "acct-refresh" {
		t.Fatalf("refreshed token = %+v", tok)
	}
	// The same credential handle now resolves the rotated bundle.
	secret, err := broker.Resolve(context.Background(), domain.CredentialHandle{ProviderID: "chatgpt", AuthMode: domain.AuthSubscriptionSession, HandleID: mgr.handle.HandleID})
	if err != nil || !strings.Contains(secret, "at-new") {
		t.Fatalf("rotated secret = %q, %v", secret, err)
	}
}
