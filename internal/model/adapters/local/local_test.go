package local_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/adapters/local"
	"github.com/hangarbay/levo/internal/model/spi"
)

func openAIServer(t *testing.T, modelSeen *string, inputSeen *string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "llama3"}}})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if modelSeen != nil {
			*modelSeen = body.Model
		}
		if inputSeen != nil && len(body.Messages) > 0 {
			*inputSeen = body.Messages[0].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "local answer"}}},
			"usage":   map[string]int{"prompt_tokens": 7, "completion_tokens": 3},
		})
	})
	return httptest.NewServer(mux)
}

func TestLocal_ProbeAndCompleteOverLoopback(t *testing.T) {
	var modelSeen, inputSeen string
	srv := openAIServer(t, &modelSeen, &inputSeen)
	defer srv.Close()
	now := func() int64 { return 1000 }
	a, err := local.New(local.Config{ProviderID: "ollama", ModelID: "llama3", BaseURL: srv.URL, Now: now})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if rec := a.Record(); rec.AuthMode != domain.AuthLocalSocket || rec.ProviderID != "ollama" {
		t.Fatalf("Record = %+v", rec)
	}
	probe, err := a.Probe(context.Background())
	if err != nil || !probe.Reachable || !probe.AuthValid || !probe.Synthetic || probe.ProbedAt != 1000 {
		t.Fatalf("Probe = %+v, %v", probe, err)
	}
	req := spi.Request{Model: domain.ModelRequest{RunID: "r", StepID: "s", PrivacyZone: domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}}, Input: "raw local observation text"}
	resp, err := a.Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Thought == nil || *resp.Thought != "local answer" || resp.Usage.TokensIn != 7 || resp.Usage.TokensOut != 3 {
		t.Fatalf("response = %+v", resp)
	}
	if modelSeen != "llama3" || inputSeen != "raw local observation text" {
		t.Fatalf("server saw model=%q input=%q", modelSeen, inputSeen)
	}
}

func TestLocal_RejectsNonLoopbackEndpoints(t *testing.T) {
	for _, u := range []string{"http://192.168.1.5:11434", "https://api.example.com", "http://10.0.0.2:8000", "ftp://localhost:21", "not a url"} {
		if local.IsLoopbackURL(u) {
			t.Fatalf("IsLoopbackURL(%q) = true, want false", u)
		}
	}
	for _, u := range []string{"http://127.0.0.1:11434", "http://localhost:8000", "http://[::1]:8000"} {
		if !local.IsLoopbackURL(u) {
			t.Fatalf("IsLoopbackURL(%q) = false, want true", u)
		}
	}
	_, err := local.New(local.Config{ProviderID: "ollama", ModelID: "m", BaseURL: "http://192.168.1.5:11434"})
	if !errors.Is(err, spi.ErrNonLoopback) {
		t.Fatalf("New(non-loopback) err = %v, want ErrNonLoopback", err)
	}
}

func TestLocal_ProbeFailureReportsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	a, err := local.New(local.Config{ProviderID: "ollama", ModelID: "m", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	probe, err := a.Probe(context.Background())
	if !errors.Is(err, spi.ErrProviderUnavailable) {
		t.Fatalf("Probe err = %v, want ErrProviderUnavailable", err)
	}
	if probe.Reachable || probe.AuthValid {
		t.Fatalf("failed probe must not be reachable/auth valid: %+v", probe)
	}
	// Complete maps HTTP errors to the taxonomy too.
	if _, err := a.Complete(context.Background(), spi.Request{Input: "x"}); !errors.Is(err, spi.ErrProviderUnavailable) {
		t.Fatalf("Complete err = %v, want ErrProviderUnavailable", err)
	}
}

func TestLocal_ProbeEndpointErrorsNeverLeakBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret-in-error-body-should-not-appear", http.StatusUnauthorized)
	}))
	defer srv.Close()
	a, _ := local.New(local.Config{ProviderID: "ollama", ModelID: "m", BaseURL: srv.URL})
	_, err := a.Probe(context.Background())
	if err == nil || strings.Contains(err.Error(), "secret-in-error-body") {
		t.Fatalf("Probe err = %v (must not include response body)", err)
	}
	if !errors.Is(err, spi.ErrAuthRejected) {
		t.Fatalf("Probe err = %v, want ErrAuthRejected", err)
	}
}
