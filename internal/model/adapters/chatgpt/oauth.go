// Package chatgpt implements the official ChatGPT subscription sign-in used
// by the Codex CLI: an OAuth 2.0 authorization-code flow with PKCE over a
// loopback callback, followed by requests to the official Codex backend.
// Passwords are never requested or stored; only the OAuth token bundle is kept
// in the OS vault through the credential broker.
package chatgpt

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// ClientID is the public OAuth client ID the Codex CLI desktop flow
	// registers with OpenAI's authorization server.
	ClientID = "app_EMoamEEZ73f0CkXaXp7hrann"

	// Issuer is OpenAI's authorization server.
	Issuer = "https://auth.openai.com"

	// CodexBaseURL is the ChatGPT backend that serves Codex requests for
	// ChatGPT-plan accounts. It speaks the Responses API.
	CodexBaseURL = "https://chatgpt.com/backend-api/codex"

	// Scope requests account claims plus a refresh token via offline_access.
	Scope = "openid profile email offline_access"
)

// Endpoints are variables so tests can point them at a stub server.
var (
	authorizeEndpoint = Issuer + "/oauth/authorize"
	tokenEndpoint     = Issuer + "/oauth/token"
	HTTPClient        = &http.Client{Timeout: 30 * time.Second}
)

// Callback ports are the loopback ports OpenAI allow-lists for this client.
var callbackPorts = []int{1455, 1457}

const callbackPath = "/auth/callback"

// Token is the OAuth token bundle. It is persisted only in the vault via the
// credential broker; it is never returned to surfaces or written to logs.
type Token struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	IDToken      string `json:"id_token,omitempty"`
	ExpiresAt    int64  `json:"expires_at"`
	AccountID    string `json:"account_id,omitempty"`
}

type PKCE struct {
	Verifier  string
	Challenge string
}

func NewPKCE() (PKCE, error) {
	verifier, err := randomToken(64)
	if err != nil {
		return PKCE{}, fmt.Errorf("generate code verifier: %w", err)
	}
	sum := sha256.Sum256([]byte(verifier))
	return PKCE{Verifier: verifier, Challenge: base64.RawURLEncoding.EncodeToString(sum[:])}, nil
}

func State() (string, error) { return randomToken(32) }

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// AuthorizeURL builds the browser authorization URL for the redirect URI,
// PKCE pair, and state.
func AuthorizeURL(redirectURI string, pkce PKCE, state string) string {
	vals := url.Values{
		"response_type":              {"code"},
		"client_id":                  {ClientID},
		"redirect_uri":               {redirectURI},
		"scope":                      {Scope},
		"code_challenge":             {pkce.Challenge},
		"code_challenge_method":      {"S256"},
		"id_token_add_organizations": {"true"},
		"codex_cli_simplified_flow":  {"true"},
		"state":                      {state},
		"originator":                 {"levo"},
	}
	return authorizeEndpoint + "?" + vals.Encode()
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// ExchangeCode trades the callback code for an OAuth token bundle.
func ExchangeCode(ctx context.Context, code, redirectURI string, pkce PKCE) (*Token, error) {
	vals := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {ClientID},
		"code_verifier": {pkce.Verifier},
	}
	tok, err := requestToken(ctx, vals)
	if err != nil {
		return nil, fmt.Errorf("exchange authorization code: %w", err)
	}
	return tok, nil
}

// RefreshToken exchanges a refresh token for a fresh token bundle. The
// previous refresh token is kept when the server does not rotate it.
func RefreshToken(ctx context.Context, refreshToken string) (*Token, error) {
	vals := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {ClientID},
	}
	tok, err := requestToken(ctx, vals)
	if err != nil {
		return nil, fmt.Errorf("refresh token: %w", err)
	}
	if tok.RefreshToken == "" {
		tok.RefreshToken = refreshToken
	}
	return tok, nil
}

func requestToken(ctx context.Context, vals url.Values) (*Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(vals.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token endpoint status %d", resp.StatusCode)
	}
	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return nil, fmt.Errorf("decode token response: %w", err)
	}
	if tr.AccessToken == "" {
		return nil, fmt.Errorf("token response contained no access token")
	}
	tok := &Token{
		AccessToken: tr.AccessToken, RefreshToken: tr.RefreshToken, IDToken: tr.IDToken,
		ExpiresAt: time.Now().UTC().Unix() + int64(tr.ExpiresIn),
	}
	claims, err := ParseJWTClaims(tok.IDToken)
	if err != nil || claims == nil {
		claims, _ = ParseJWTClaims(tok.AccessToken)
	}
	tok.AccountID = ExtractAccountID(claims)
	return tok, nil
}

// Claims holds untrusted routing metadata from a token's JWT payload.
type Claims struct {
	ChatGPTAccountID string `json:"chatgpt_account_id"`
	Auth             *struct {
		ChatGPTAccountID string `json:"chatgpt_account_id"`
	} `json:"https://api.openai.com/auth"`
}

// ParseJWTClaims decodes the payload of a JWT without verifying its
// signature; the server verifies signatures on every request.
func ParseJWTClaims(token string) (*Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[1] == "" {
		return nil, fmt.Errorf("invalid JWT structure")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return nil, fmt.Errorf("decode JWT payload: %w", err)
		}
	}
	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("decode JWT claims: %w", err)
	}
	return &claims, nil
}

func ExtractAccountID(claims *Claims) string {
	if claims == nil {
		return ""
	}
	if claims.ChatGPTAccountID != "" {
		return claims.ChatGPTAccountID
	}
	if claims.Auth != nil {
		return claims.Auth.ChatGPTAccountID
	}
	return ""
}

// Flow is one browser authorization attempt.
type Flow struct {
	authURL     string
	pkce        PKCE
	state       string
	redirectURI string
	listener    net.Listener
	server      *http.Server
	result      chan *http.Request
	done        chan struct{}
	closeOnce   sync.Once
}

// StartFlow binds one of the allowed loopback callback ports and returns the
// flow holding the authorization URL to open in a browser.
func StartFlow() (*Flow, error) {
	pkce, err := NewPKCE()
	if err != nil {
		return nil, err
	}
	state, err := State()
	if err != nil {
		return nil, err
	}
	listener, port, err := listenCallback()
	if err != nil {
		return nil, err
	}
	return startFlowWithListener(listener, fmt.Sprintf("http://localhost:%d%s", port, callbackPath), pkce, state), nil
}

func startFlowWithListener(listener net.Listener, redirectURI string, pkce PKCE, state string) *Flow {
	f := &Flow{
		pkce: pkce, state: state, redirectURI: redirectURI, listener: listener,
		result: make(chan *http.Request, 1), done: make(chan struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc(callbackPath, f.handleCallback)
	f.server = &http.Server{Handler: mux}
	f.authURL = AuthorizeURL(redirectURI, pkce, state)
	go func() { _ = f.server.Serve(listener) }()
	return f
}

func (f *Flow) URL() string         { return f.authURL }
func (f *Flow) RedirectURI() string { return f.redirectURI }

func (f *Flow) Close() {
	f.closeOnce.Do(func() {
		if f.server != nil {
			_ = f.server.Close()
		}
		if f.done != nil {
			close(f.done)
		}
	})
}

func (f *Flow) handleCallback(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if query.Get("error") != "" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("<!doctype html><title>Levo sign-in</title><h1>Sign-in failed</h1><p>You can close this tab and return to Levo.</p>"))
	} else {
		_, _ = w.Write([]byte("<!doctype html><title>Levo sign-in</title><h1>Sign-in complete</h1><p>You can close this tab and return to Levo.</p>"))
	}
	select {
	case f.result <- r:
	default:
	}
}

// Wait blocks until the callback arrives and exchanges the code for tokens.
func (f *Flow) Wait(ctx context.Context) (*Token, error) {
	var req *http.Request
	select {
	case req = <-f.result:
	case <-f.done:
		return nil, fmt.Errorf("authorization cancelled")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	q := req.URL.Query()
	if code := q.Get("error"); code != "" {
		return nil, fmt.Errorf("authorization failed: %s: %s", code, q.Get("error_description"))
	}
	if q.Get("state") != f.state {
		return nil, fmt.Errorf("authorization state mismatch")
	}
	code := q.Get("code")
	if code == "" {
		return nil, fmt.Errorf("authorization response contained no code")
	}
	return ExchangeCode(ctx, code, f.redirectURI, f.pkce)
}

func listenCallback() (net.Listener, int, error) {
	var lastErr error
	for _, port := range callbackPorts {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return ln, port, nil
		}
		lastErr = err
	}
	return nil, 0, fmt.Errorf("open OAuth callback port: %w", lastErr)
}
