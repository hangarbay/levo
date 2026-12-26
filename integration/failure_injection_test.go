//go:build integration

package integration_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/agentloop"
	"github.com/hangarbay/levo/internal/core/executor"
	"github.com/hangarbay/levo/internal/core/orchestrator"
	"github.com/hangarbay/levo/internal/core/policy"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/adapters/local"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/model/gateway"
	"github.com/hangarbay/levo/internal/model/registry"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/storage/consent"
	"github.com/hangarbay/levo/internal/storage/vault"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

type failureFixture struct {
	h      *harness
	drv    *fakedriver.Driver
	runner *agentloop.Runner
	orch   *orchestrator.Orchestrator
	model  *modelServer
}

func newFailureFixture(t *testing.T, baseURL string, timeout time.Duration, responses ...string) *failureFixture {
	t.Helper()
	h := newHarness(t)
	ctx := context.Background()
	model := newModelServer(t, responses...)
	if baseURL == "" {
		baseURL = model.URL()
	}
	adapter, err := local.New(local.Config{
		ProviderID: "ollama", ModelID: "llama3", BaseURL: baseURL, Timeout: timeout, Now: h.clock.Unix,
	})
	if err != nil {
		t.Fatalf("local.New: %v", err)
	}
	consents := consent.New(h.bus, h.clock.Unix)
	gw := gateway.New(registry.New(), consents, h.bus, nil, h.clock)
	if err := gw.Register(ctx, adapter); err != nil {
		t.Fatalf("register local adapter: %v", err)
	}
	drv := fakedriver.New()
	pol := policy.New(h.st, h.bus, h.clock)
	ex := executor.New(pol, drv, h.st)
	runner := agentloop.New(agentloop.Deps{
		Driver: drv, Gateway: gw, Policy: pol, Executor: ex, Control: h.ctl, Bus: h.bus, Consents: consents, Clock: h.clock.Unix,
	})
	orch := orchestrator.New(h.st, h.bus, h.ctl, consents, h.clock)
	orch.SetLoop(runner)
	return &failureFixture{h: h, drv: drv, runner: runner, orch: orch, model: model}
}

// TestFailureInjectionGate covers failure injection: injected
// failures (provider timeout, permission revoked mid-run, failing vault) must
// fail closed without executing actions or retaining secrets.
func TestFailureInjectionGate(t *testing.T) {
	t.Run("provider timeout", func(t *testing.T) {
		var chats atomic.Int32
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/models":
				_, _ = w.Write([]byte(`{"data":[]}`))
			case "/v1/chat/completions":
				chats.Add(1)
				time.Sleep(200 * time.Millisecond)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"actions\":[]}"}}]}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer slow.Close()

		f := newFailureFixture(t, slow.URL, 50*time.Millisecond, editPlan)
		ctx := context.Background()
		runID, err := f.orch.Start(ctx, startCommand("edit the sheet", localZone(), ptr(domain.TaskId("task-timeout"))))
		if err != nil {
			t.Fatal(err)
		}
		f.drv.PushObservation(drvObs("screen-1", "ax-1", f.h.clock.Unix()))
		if _, err := f.runner.RunStep(ctx, runID); !errors.Is(err, spi.ErrProviderUnavailable) {
			t.Fatalf("RunStep error = %v, want ErrProviderUnavailable", err)
		}
		if chats.Load() != 1 {
			t.Fatalf("chat requests = %d, want 1 (timed out)", chats.Load())
		}
		if len(f.drv.Injected()) != 0 || f.drv.InjectCalls() != 0 {
			t.Fatal("action executed despite provider timeout")
		}
	})

	t.Run("permission revoked mid-run", func(t *testing.T) {
		f := newFailureFixture(t, "", 0, editPlan, emptyPlan)
		ctx := context.Background()
		runID, err := f.orch.Start(ctx, startCommand("edit the sheet", localZone(), ptr(domain.TaskId("task-perm"))))
		if err != nil {
			t.Fatal(err)
		}
		// Revoke Accessibility before the step: observation must fail closed.
		f.drv.SetPermission(driver.PermissionAccessibility, driver.PermissionDenied)
		f.drv.PushObservation(drvObs("screen-1", "ax-1", f.h.clock.Unix()))
		if _, err := f.runner.RunStep(ctx, runID); !errors.Is(err, driver.ErrPermissionMissing) {
			t.Fatalf("RunStep error = %v, want ErrPermissionMissing", err)
		}
		if len(f.drv.Injected()) != 0 || f.drv.InjectCalls() != 0 {
			t.Fatal("action executed while permission was revoked")
		}
		if f.model.requestCount() != 0 {
			t.Fatalf("model called %d times without an observation", f.model.requestCount())
		}

		// Re-grant: the step proceeds, the review approves, and the action
		// executes exactly once.
		f.drv.SetPermission(driver.PermissionAccessibility, driver.PermissionGranted)
		f.drv.PushObservation(drvObs("screen-1", "ax-1", f.h.clock.Unix()))
		f.drv.PushObservation(drvObs("screen-1", "ax-1", f.h.clock.Unix()))
		f.drv.PushObservation(drvObs("screen-2", "ax-1", f.h.clock.Unix()))
		f.drv.PushObservation(drvObs("screen-2", "ax-1", f.h.clock.Unix()))
		res, err := f.runner.RunStep(ctx, runID)
		if err != nil || !res.PausedForReview {
			t.Fatalf("RunStep after re-grant = %+v, %v; want paused for review", res, err)
		}
		if _, err := f.runner.Review(ctx, runID, domain.ReviewDecision{Kind: domain.ReviewApprove}); err != nil {
			t.Fatalf("Review: %v", err)
		}
		injected := f.drv.Injected()
		if len(injected) != 1 || injected[0].Arguments["text"] != "4820" {
			t.Fatalf("injected = %+v, want one Type 4820", injected)
		}
		res, err = f.runner.RunStep(ctx, runID)
		if err != nil || !res.Done {
			t.Fatalf("final RunStep = %+v, %v; want done", res, err)
		}
	})

	t.Run("credential broker vault failure", func(t *testing.T) {
		boom := errors.New("vault exploded")
		const secret = "sk-test-secret-value"

		// Store failure: the error propagates, no handle is issued, and the
		// secret is not echoed back or retained.
		fv := &failingVault{storeErr: boom}
		b := credbroker.New(fv)
		h, err := b.Store("openai", domain.AuthAPIKey, secret)
		if !errors.Is(err, boom) {
			t.Fatalf("Store error = %v, want vault failure", err)
		}
		if h.HandleID != "" {
			t.Fatalf("Store issued handle %q despite vault failure", h.HandleID)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("Store error leaked the secret: %v", err)
		}
		if got, err := b.Resolve(context.Background(), domain.CredentialHandle{ProviderID: "openai", AuthMode: domain.AuthAPIKey, HandleID: "cred-any"}); err == nil || got != "" {
			t.Fatalf("Resolve after failed Store = %q, %v; want error", got, err)
		}

		// Load failure: Store succeeds, Resolve propagates the vault error and
		// returns no secret material.
		fv = &failingVault{loadErr: boom}
		b = credbroker.New(fv)
		h, err = b.Store("openai", domain.AuthAPIKey, secret)
		if err != nil {
			t.Fatalf("Store with failing load: %v", err)
		}
		if got, err := b.Resolve(context.Background(), h); !errors.Is(err, boom) || got != "" {
			t.Fatalf("Resolve = %q, %v; want vault failure and no secret", got, err)
		}

		// Missing secret in the vault maps to ErrCredentialMissing.
		fv = &failingVault{loadErr: vault.ErrNotFound}
		b = credbroker.New(fv)
		h, err = b.Store("openai", domain.AuthAPIKey, secret)
		if err != nil {
			t.Fatalf("Store with missing load: %v", err)
		}
		if got, err := b.Resolve(context.Background(), h); !errors.Is(err, credbroker.ErrCredentialMissing) || got != "" {
			t.Fatalf("Resolve on missing secret = %q, %v; want ErrCredentialMissing", got, err)
		}

		// Forget propagates delete failures.
		fv = &failingVault{deleteErr: boom}
		b = credbroker.New(fv)
		if err := b.Forget("openai"); !errors.Is(err, boom) {
			t.Fatalf("Forget error = %v, want vault failure", err)
		}
	})
}

func (m *modelServer) requestCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requests
}

type failingVault struct {
	storeErr  error
	loadErr   error
	deleteErr error
}

func (v *failingVault) Store(domain.ProviderId, string) (string, error) {
	if v.storeErr != nil {
		return "", v.storeErr
	}
	return "vault-handle", nil
}

func (v *failingVault) Load(string) (string, error) {
	if v.loadErr != nil {
		return "", v.loadErr
	}
	return "", vault.ErrNotFound
}

func (v *failingVault) Delete(domain.ProviderId) error {
	if v.deleteErr != nil {
		return v.deleteErr
	}
	return nil
}
