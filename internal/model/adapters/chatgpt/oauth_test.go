package chatgpt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func signClaims(t *testing.T, claims any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("h.%s.s", base64.RawURLEncoding.EncodeToString(payload))
}

func stubTokenServer(t *testing.T, resp any) *url.Values {
	t.Helper()
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		got = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	orig := tokenEndpoint
	tokenEndpoint = srv.URL
	t.Cleanup(func() { tokenEndpoint = orig })
	return &got
}

func TestAuthorizeURL(t *testing.T) {
	pkce := PKCE{Verifier: "v", Challenge: "c"}
	got := AuthorizeURL("http://localhost:1455/auth/callback", pkce, "state123")
	if !strings.HasPrefix(got, Issuer+"/oauth/authorize?") {
		t.Fatalf("authorize URL = %s", got)
	}
	q, err := url.ParseQuery(got[strings.Index(got, "?")+1:])
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("client_id") != ClientID || q.Get("response_type") != "code" ||
		q.Get("code_challenge") != "c" || q.Get("code_challenge_method") != "S256" ||
		q.Get("state") != "state123" || q.Get("originator") != "levo" ||
		q.Get("codex_cli_simplified_flow") != "true" ||
		q.Get("redirect_uri") != "http://localhost:1455/auth/callback" {
		t.Fatalf("authorize query = %v", q)
	}
}

func TestPKCEAndState(t *testing.T) {
	a, err := NewPKCE()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewPKCE()
	if a.Verifier == "" || a.Challenge == "" || a.Verifier == a.Challenge || a.Verifier == b.Verifier {
		t.Fatalf("PKCE pair = %+v %+v", a, b)
	}
	s1, _ := State()
	s2, _ := State()
	if s1 == "" || s1 == s2 {
		t.Fatal("state not unique")
	}
}

func TestExchangeAndRefreshToken(t *testing.T) {
	idToken := signClaims(t, map[string]any{"chatgpt_account_id": "acct-123"})
	got := stubTokenServer(t, tokenResponse{AccessToken: "at", RefreshToken: "rt", IDToken: idToken, ExpiresIn: 3600})
	tok, err := ExchangeCode(context.Background(), "code", "http://localhost:1455/auth/callback", PKCE{Verifier: "verifier"})
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "at" || tok.RefreshToken != "rt" || tok.AccountID != "acct-123" {
		t.Fatalf("token = %+v", tok)
	}
	if got.Get("grant_type") != "authorization_code" || got.Get("code") != "code" || got.Get("code_verifier") != "verifier" {
		t.Fatalf("exchange form = %v", got)
	}
	if tok.ExpiresAt < time.Now().Unix()+3500 {
		t.Fatalf("expiry = %d", tok.ExpiresAt)
	}

	// Refresh keeps the old refresh token when the server does not rotate it.
	stubTokenServer(t, tokenResponse{AccessToken: "at-new", ExpiresIn: 600})
	refreshed, err := RefreshToken(context.Background(), "rt-old")
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.AccessToken != "at-new" || refreshed.RefreshToken != "rt-old" {
		t.Fatalf("refreshed = %+v", refreshed)
	}
}

func TestParseJWTClaims(t *testing.T) {
	inner := signClaims(t, map[string]any{"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "nested"}})
	claims, err := ParseJWTClaims(inner)
	if err != nil || ExtractAccountID(claims) != "nested" {
		t.Fatalf("claims = %+v, %v", claims, err)
	}
	if _, err := ParseJWTClaims("not-a-jwt"); err == nil {
		t.Fatal("invalid JWT accepted")
	}
}

func TestFlowCallbackSuccessAndFailures(t *testing.T) {
	idToken := signClaims(t, map[string]any{"chatgpt_account_id": "acct-flow"})
	stubTokenServer(t, tokenResponse{AccessToken: "at-flow", ExpiresIn: 300, IDToken: idToken})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	flow := startFlowWithListener(ln, "http://localhost:1455/auth/callback", PKCE{Verifier: "v"}, "state")
	rec := httptest.NewRecorder()
	flow.handleCallback(rec, httptest.NewRequest(http.MethodGet, "/auth/callback?code=abc&state=state", nil))
	if rec.Code != 200 {
		t.Fatalf("callback page = %d", rec.Code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tok, err := flow.Wait(ctx)
	flow.Close()
	if err != nil || tok.AccessToken != "at-flow" || tok.AccountID != "acct-flow" {
		t.Fatalf("Wait = %+v, %v", tok, err)
	}

	ln2, _ := net.Listen("tcp", "127.0.0.1:0")
	bad := startFlowWithListener(ln2, "http://localhost:1455/auth/callback", PKCE{Verifier: "v"}, "state")
	bad.handleCallback(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/auth/callback?code=abc&state=evil", nil))
	if _, err := bad.Wait(context.Background()); err == nil || !strings.Contains(err.Error(), "state mismatch") {
		t.Fatalf("state mismatch err = %v", err)
	}
	bad.Close()

	ln3, _ := net.Listen("tcp", "127.0.0.1:0")
	cancelled := startFlowWithListener(ln3, "http://localhost:1455/auth/callback", PKCE{Verifier: "v"}, "state")
	done := make(chan error, 1)
	go func() { _, err := cancelled.Wait(context.Background()); done <- err }()
	cancelled.Close()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("cancel err = %v", err)
	}
}
