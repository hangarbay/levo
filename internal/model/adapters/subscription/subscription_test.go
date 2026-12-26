package subscription_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/adapters/subscription"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/storage/vault"
)

func planAPIServer(t *testing.T, seenAuth *string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		*seenAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		*seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "plan answer"}}},
			"usage":   map[string]int{"prompt_tokens": 4, "completion_tokens": 1},
		})
	})
	return httptest.NewServer(mux)
}

func TestSubscription_PlanAPIWorksWithOfficialToken(t *testing.T) {
	var auth string
	srv := planAPIServer(t, &auth)
	defer srv.Close()
	broker := credbroker.New(vault.NewMemoryVault())
	handle, err := broker.Store("planco", domain.AuthSubscriptionSession, "refresh-or-access-token")
	if err != nil {
		t.Fatal(err)
	}
	a, err := subscription.New(subscription.Config{
		ProviderID: "planco", ModelID: "plan-model", BaseURL: srv.URL, Surface: subscription.SurfacePlanAPI,
	}, broker, handle)
	if err != nil {
		t.Fatal(err)
	}
	if rec := a.Record(); rec.AuthMode != domain.AuthSubscriptionSession {
		t.Fatalf("auth mode = %s", rec.AuthMode)
	}
	probe, err := a.Probe(context.Background())
	if err != nil || !probe.Reachable || !probe.AuthValid || !probe.Synthetic {
		t.Fatalf("Probe = %+v, %v", probe, err)
	}
	if auth != "Bearer refresh-or-access-token" {
		t.Fatalf("auth header = %q", auth)
	}
	// Redacted extract required, and only the extract is sent.
	req := spi.Request{Input: "RAW", Extract: &domain.EgressExtract{Text: "redacted plan input"}}
	resp, err := a.Complete(context.Background(), req)
	if err != nil || resp.Thought == nil || *resp.Thought != "plan answer" {
		t.Fatalf("Complete = %+v, %v", resp, err)
	}
	if _, err := a.Complete(context.Background(), spi.Request{Input: "RAW"}); !errors.Is(err, spi.ErrRedactionRequired) {
		t.Fatalf("Complete(nil extract) err = %v, want ErrRedactionRequired", err)
	}
}

func TestSubscription_UnsupportedPlanIsHiddenNotScraped(t *testing.T) {
	broker := credbroker.New(vault.NewMemoryVault())
	handle, _ := broker.Store("chatplan", domain.AuthSubscriptionSession, "refresh-token")
	for _, surface := range []subscription.SurfaceKind{subscription.SurfaceOAuthApp, subscription.SurfaceCLISignIn, "unknown"} {
		a, err := subscription.New(subscription.Config{
			ProviderID: "chatplan", ModelID: "m", BaseURL: "http://127.0.0.1:1", Surface: surface,
		}, broker, handle)
		if err != nil {
			t.Fatal(err)
		}
		probe, err := a.Probe(context.Background())
		if !errors.Is(err, spi.ErrUnsupportedPlan) {
			t.Fatalf("surface %q: Probe err = %v, want ErrUnsupportedPlan", surface, err)
		}
		if probe.Reachable || probe.AuthValid {
			t.Fatalf("surface %q: probe must be unsuccessful: %+v", surface, probe)
		}
		if _, err := a.Complete(context.Background(), spi.Request{Extract: &domain.EgressExtract{Text: "x"}}); !errors.Is(err, spi.ErrUnsupportedPlan) {
			t.Fatalf("surface %q: Complete err = %v, want ErrUnsupportedPlan", surface, err)
		}
	}
}
