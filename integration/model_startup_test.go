//go:build integration

package integration_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/hangarbay/levo/internal/app"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/testkit"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

// TestModelStartsAfterRuntime proves the runtime starts without a model, fails
// steps closed meanwhile, and recovers in the same run once the model is up.
func TestModelStartsAfterRuntime(t *testing.T) {
	ctx := context.Background()
	model := newModelServer(t, emptyPlan)
	var up atomic.Bool
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		model.srv.Config.Handler.ServeHTTP(w, r)
	}))
	defer gate.Close()
	drv := fakedriver.New()
	a, err := app.New(ctx, app.Config{StorePath: testkit.TempSQLitePath(t), Driver: drv, ModelURL: gate.URL})
	if err != nil {
		t.Fatalf("app.New without a model: %v", err)
	}
	defer a.Store.Close()
	if !errors.Is(a.ModelUnavailable, spi.ErrProviderUnavailable) {
		t.Fatalf("ModelUnavailable = %v, want ErrProviderUnavailable", a.ModelUnavailable)
	}
	runID, err := a.Orchestrator.Start(ctx, startCommand("goal", localZone(), ptr(domain.TaskId("task-late"))))
	if err != nil {
		t.Fatal(err)
	}
	drv.PushObservation(drvObs("s", "a", a.Now()))
	if _, err := a.Runner.RunStep(ctx, runID); !errors.Is(err, spi.ErrProviderUnavailable) {
		t.Fatalf("step while down = %v, want ErrProviderUnavailable", err)
	}
	if model.requestCount() != 0 || drv.InjectCalls() != 0 {
		t.Fatal("step acted while the model was down")
	}
	up.Store(true)
	drv.PushObservation(drvObs("s", "a", a.Now()))
	if res, err := a.Runner.RunStep(ctx, runID); err != nil || !res.Done {
		t.Fatalf("step after model start = %+v, %v; want done", res, err)
	}
}
