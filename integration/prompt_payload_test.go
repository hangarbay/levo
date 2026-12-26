//go:build integration

package integration_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/hangarbay/levo/internal/core/agentloop"
	"github.com/hangarbay/levo/internal/core/executor"
	"github.com/hangarbay/levo/internal/core/orchestrator"
	"github.com/hangarbay/levo/internal/core/policy"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/gateway"
	"github.com/hangarbay/levo/internal/model/registry"
	"github.com/hangarbay/levo/internal/model/spi"
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/storage/consent"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

type payloadAdapter struct {
	mu        sync.Mutex
	record    domain.ProviderRecord
	responses []string
	requests  []spi.Request
	probeAt   int64
}

func (a *payloadAdapter) Record() domain.ProviderRecord { return a.record }

func (a *payloadAdapter) Probe(context.Context) (domain.ProbeResult, error) {
	return domain.ProbeResult{
		ProviderID: a.record.ProviderID, Reachable: true, AuthValid: true, Synthetic: true, ProbedAt: a.probeAt,
		Capabilities: append([]domain.Capability(nil), a.record.Capabilities...),
	}, nil
}

func (a *payloadAdapter) Complete(_ context.Context, req spi.Request) (domain.ModelResponse, error) {
	a.mu.Lock()
	a.requests = append(a.requests, req)
	content := ""
	if len(a.responses) > 0 {
		content = a.responses[0]
		a.responses = a.responses[1:]
	}
	a.mu.Unlock()
	return spi.ToModelResponse(content, spi.ChatUsage{TokensIn: 2, TokensOut: 1}), nil
}

func (a *payloadAdapter) snapshot() []spi.Request {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]spi.Request(nil), a.requests...)
}

func newPromptFixture(t *testing.T, record domain.ProviderRecord, responses ...string) (*payloadAdapter, *agentloop.Runner, *orchestrator.Orchestrator, *fakedriver.Driver, *consent.Store) {
	t.Helper()
	h := newHarness(t)
	adapter := &payloadAdapter{record: record, responses: responses, probeAt: h.clock.Unix()}
	consents := consent.New(h.bus, h.clock.Unix)
	gw := gateway.New(registry.New(), consents, h.bus, nil, h.clock)
	if err := gw.Register(context.Background(), adapter); err != nil {
		t.Fatalf("register fake provider: %v", err)
	}
	drv := fakedriver.New()
	pol := policy.New(h.st, h.bus, h.clock)
	ex := executor.New(pol, drv, h.st)
	runner := agentloop.New(agentloop.Deps{
		Driver: drv, Gateway: gw, Policy: pol, Executor: ex, Control: h.ctl, Bus: h.bus,
		Consents: consents, Clock: h.clock.Unix,
		Capabilities: func() []domain.Capability { return adapter.Record().Capabilities },
	})
	orch := orchestrator.New(h.st, h.bus, h.ctl, consents, h.clock)
	orch.SetLoop(runner)
	return adapter, runner, orch, drv, consents
}

func observationWith(screen, passwordText string, image []byte) driver.Observation {
	return driver.Observation{
		Digest:    domain.Observation{CapturedAt: 1, ScreenDigest: screen, AXDigest: "ax"},
		OCRText:   passwordText,
		Image:     image,
		ImageMIME: "image/png",
	}
}

// TestPromptPayloadGate verifies that the user goal reaches the model, local
// runs keep raw context on-device, and the lifecycle completes with the
// model's textual result.
func TestPromptPayloadGate(t *testing.T) {
	adapter, runner, orch, drv, _ := newPromptFixture(t, domain.ProviderRecord{
		ProviderID: "fake-local", ModelID: "fake-model", AuthMode: domain.AuthLocalSocket,
		Capabilities: []domain.Capability{domain.CapTextGeneration, domain.CapToolCalls}, ContextLimit: 1000,
	}, `{"actions":[]}`)
	drv.PushObservation(observationWith("screen-1", "the answer is on screen", nil))
	runID, err := orch.Start(context.Background(), startCommand("Is water wet?", localZone(), ptr(domain.TaskId("task-prompt"))))
	if err != nil {
		t.Fatal(err)
	}
	res, err := runner.RunStep(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	reqs := adapter.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("model calls = %d, want 1", len(reqs))
	}
	req := reqs[0]
	if !strings.Contains(req.Input, "Goal: Is water wet?") || !strings.Contains(req.Input, "the answer is on screen") {
		t.Fatalf("model input missing goal/context: %q", req.Input)
	}
	if req.Extract != nil {
		t.Fatalf("local-only run built a cloud extract: %+v", req.Extract)
	}
	if !res.Done || res.Result != `{"actions":[]}` {
		t.Fatalf("step result = %+v", res)
	}
}

// TestPromptCloudFramesGate verifies that a screen frame reaches a cloud
// provider only with explicit ScreenFrames consent, and that the cloud extract
// carries the scrubbed goal plus scrubbed screen context.
func TestPromptCloudFramesGate(t *testing.T) {
	record := domain.ProviderRecord{
		ProviderID: "fake-cloud", ModelID: "fake-cloud-model", AuthMode: domain.AuthAPIKey,
		Capabilities: []domain.Capability{domain.CapTextGeneration, domain.CapToolCalls, domain.CapVision},
		ContextLimit: 1000,
	}
	adapter, runner, orch, drv, consents := newPromptFixture(t, record, `{"actions":[]}`)
	ctx := context.Background()
	if err := consents.Grant(domain.Consent{
		TaskID: "task-vision", ProviderID: "fake-cloud",
		Scopes: []domain.ConsentScope{domain.ScopeRedactedContext, domain.ScopeScreenFrames},
	}); err != nil {
		t.Fatal(err)
	}
	drv.PushObservation(observationWith("screen-vision", "password: hunter2", []byte("PNG-AUTHORIZED")))
	cmd := startCommand("Is water wet?", cloudZone("fake-cloud"), ptr(domain.TaskId("task-vision")))
	screen := true
	cmd.ScreenFrames = &screen
	runID, err := orch.Start(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunStep(ctx, runID); err != nil {
		t.Fatal(err)
	}
	reqs := adapter.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("model calls = %d", len(reqs))
	}
	req := reqs[0]
	if req.Extract == nil {
		t.Fatal("cloud call had no extract")
	}
	if !strings.Contains(req.Extract.Text, "Goal: Is water wet?") ||
		!strings.Contains(req.Extract.Text, "screen text:") {
		t.Fatalf("cloud extract missing goal/context: %q", req.Extract.Text)
	}
	if strings.Contains(req.Extract.Text, "hunter2") {
		t.Fatalf("cloud extract leaked secret: %q", req.Extract.Text)
	}
	if req.Extract.Image == nil || string(req.Extract.Image.Data) != "PNG-AUTHORIZED" ||
		req.Extract.Image.MIME != "image/png" {
		t.Fatalf("authorized image = %+v", req.Extract.Image)
	}
	if req.Image == nil || string(req.Image.Data) != "PNG-AUTHORIZED" {
		t.Fatalf("spi image handoff = %+v", req.Image)
	}

	// RedactedContext alone never authorizes screen pixels, even when the
	// provider supports Vision and an image was captured.
	adapter2, runner2, orch2, drv2, consents2 := newPromptFixture(t, record, `{"actions":[]}`)
	if err := consents2.Grant(domain.Consent{
		TaskID: "task-no-frames", ProviderID: "fake-cloud",
		Scopes: []domain.ConsentScope{domain.ScopeRedactedContext},
	}); err != nil {
		t.Fatal(err)
	}
	drv2.PushObservation(observationWith("screen-no-frames", "password: hunter2", []byte("PNG-MUST-NOT-LEAVE")))
	cmd2 := startCommand("Is water wet?", cloudZone("fake-cloud"), ptr(domain.TaskId("task-no-frames")))
	cmd2.ScreenFrames = &screen
	runID2, err := orch2.Start(ctx, cmd2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner2.RunStep(ctx, runID2); err != nil {
		t.Fatal(err)
	}
	reqs2 := adapter2.snapshot()
	if len(reqs2) != 1 {
		t.Fatalf("second model calls = %d", len(reqs2))
	}
	req2 := reqs2[0]
	if req2.Extract == nil || req2.Extract.Image != nil {
		t.Fatalf("screen frame sent without ScreenFrames consent: %+v", req2.Extract)
	}
	if !strings.Contains(req2.Extract.Text, "Goal: Is water wet?") ||
		strings.Contains(req2.Extract.Text, "hunter2") {
		t.Fatalf("redacted extract = %q", req2.Extract.Text)
	}
	if req2.Image != nil {
		t.Fatal("spi image sent without ScreenFrames consent")
	}
}

func TestPromptLocalScreenGate(t *testing.T) {
	adapter, runner, orch, drv, _ := newPromptFixture(t, domain.ProviderRecord{
		ProviderID: "fake-local-vision", ModelID: "fake-model", AuthMode: domain.AuthLocalSocket,
		Capabilities: []domain.Capability{domain.CapTextGeneration, domain.CapToolCalls, domain.CapVision}, ContextLimit: 1000,
	}, `{"actions":[]}`)
	drv.PushObservation(observationWith("screen-local", "password: hunter2", []byte("PNG-LOCAL")))
	cmd := startCommand("Is water wet?", localZone(), ptr(domain.TaskId("task-local-vision")))
	screen := true
	cmd.ScreenFrames = &screen
	runID, err := orch.Start(context.Background(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunStep(context.Background(), runID); err != nil {
		t.Fatal(err)
	}
	reqs := adapter.snapshot()
	if len(reqs) != 1 || reqs[0].Extract != nil {
		t.Fatalf("local request = %+v", reqs)
	}
	if reqs[0].Image == nil || string(reqs[0].Image.Data) != "PNG-LOCAL" {
		t.Fatalf("local screen image = %+v", reqs[0].Image)
	}
	if !strings.Contains(reqs[0].Input, "Goal: Is water wet?") {
		t.Fatalf("local input missing goal: %q", reqs[0].Input)
	}
}
