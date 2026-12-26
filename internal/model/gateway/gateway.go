// Package gateway implements ascii/model/model-gateway.ascii: one normalized
// model contract over the provider adapter SPI, with capability matching,
// probe orchestration (re-probe when stale, fail closed), the privacy guard
// (no cloud escalation without per-task consent), and usage recording.
//
// The gateway never pauses or resumes runs; it returns errors and emits events
// (ProviderFailed, ConsentRequested) for the caller to handle.
package gateway

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/registry"
	"github.com/hangarbay/levo/internal/model/spi"
)

var (
	// ErrNoEligibleProvider is returned when no provider passes the zone and
	// probe checks.
	ErrNoEligibleProvider = errors.New("gateway: no eligible provider")
	// ErrConsentRequired is returned when the only capable cloud providers
	// lack per-task consent.
	ErrConsentRequired = errors.New("gateway: per-task consent required")
)

// Clock is the minimal time source for probe freshness and event timestamps.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// ConsentReader is the read side of storage.consent-store.
type ConsentReader interface {
	ActiveFor(taskID domain.TaskId, providerID domain.ProviderId, scope domain.ConsentScope) (*domain.Consent, bool)
}

// UsageRecord is one usage event: tokens, latency, cost, auth mode, outcome.
type UsageRecord struct {
	RunID      domain.RunId
	StepID     domain.StepId
	ProviderID domain.ProviderId
	AuthMode   domain.AuthMode
	TokensIn   int64
	TokensOut  int64
	CostMilli  int64
	LatencyMS  int64
	OK         bool
	ErrorKind  string
}

// UsageSink receives a UsageRecord for every call, including failures.
type UsageSink interface {
	Record(UsageRecord)
}

// Call is one gateway request: the normalized ModelRequest, the input text,
// the optional redacted extract, and the task the call belongs to.
type Call struct {
	TaskID  domain.TaskId
	Request spi.Request
}

// Gateway routes normalized model calls. It is safe for concurrent use.
type Gateway struct {
	registry *registry.Registry
	consents ConsentReader
	bus      *eventbus.Bus
	usage    UsageSink
	clock    Clock

	mu       sync.Mutex
	order    []domain.ProviderId
	adapters map[domain.ProviderId]spi.Adapter
}

// New wires a gateway. consents, bus, and usage may be nil in tests.
func New(reg *registry.Registry, consents ConsentReader, bus *eventbus.Bus, usage UsageSink, clock Clock) *Gateway {
	if clock == nil {
		clock = systemClock{}
	}
	return &Gateway{
		registry: reg, consents: consents, bus: bus, usage: usage, clock: clock,
		adapters: make(map[domain.ProviderId]spi.Adapter),
	}
}

func (g *Gateway) nowUnix() int64 { return g.clock.Now().UTC().Unix() }

// Unregister removes an adapter and invalidates its cached probe so the
// gateway stops routing to a provider that is no longer configured.
func (g *Gateway) Unregister(providerID domain.ProviderId) {
	g.mu.Lock()
	delete(g.adapters, providerID)
	for i, id := range g.order {
		if id == providerID {
			g.order = append(g.order[:i], g.order[i+1:]...)
			break
		}
	}
	g.mu.Unlock()
	if g.registry != nil {
		_ = g.registry.Invalidate(providerID, "provider reconfigured")
	}
}

// Register stores adapter and runs its initial synthetic probe. The adapter is
// kept even when the probe fails so the gateway can re-probe it later; the
// probe error is returned (fail closed: an unprobed adapter never matches).
func (g *Gateway) Register(ctx context.Context, adapter spi.Adapter) error {
	rec := adapter.Record()
	if rec.ProviderID == "" {
		return errors.New("gateway: adapter without provider id")
	}
	g.mu.Lock()
	if _, exists := g.adapters[rec.ProviderID]; !exists {
		g.order = append(g.order, rec.ProviderID)
	}
	g.adapters[rec.ProviderID] = adapter
	g.mu.Unlock()

	probe, err := adapter.Probe(ctx)
	if err != nil {
		return err
	}
	return g.registry.Register(rec, probe, g.nowUnix())
}

func (g *Gateway) adaptersSnapshot() []spi.Adapter {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]spi.Adapter, 0, len(g.order))
	for _, id := range g.order {
		out = append(out, g.adapters[id])
	}
	return out
}

func hasAll(have, required []domain.Capability) bool {
	for _, want := range required {
		found := false
		for _, h := range have {
			if h == want {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func providerAllowed(zone domain.PrivacyZone, p domain.ProviderId) bool {
	for _, a := range zone.AllowedProviders {
		if a == p {
			return true
		}
	}
	return false
}

func consentFor(consents []domain.Consent, p domain.ProviderId) bool {
	for _, c := range consents {
		if c.ProviderID == p {
			return true
		}
	}
	return false
}

func (g *Gateway) emit(runID domain.RunId, typ domain.RunEventType, payload map[string]string) error {
	if g.bus == nil {
		return nil
	}
	return g.bus.Publish(domain.RunEvent{Type: typ, At: g.nowUnix(), Payload: payload})
}

func (g *Gateway) recordUsage(call Call, rec domain.ProviderRecord, tokensIn, tokensOut, latencyMS int64, ok bool, errKind string) {
	if g.usage == nil {
		return
	}
	g.usage.Record(UsageRecord{
		RunID: call.Request.Model.RunID, StepID: call.Request.Model.StepID,
		ProviderID: rec.ProviderID, AuthMode: rec.AuthMode,
		TokensIn: tokensIn, TokensOut: tokensOut, CostMilli: 0,
		LatencyMS: latencyMS, OK: ok, ErrorKind: errKind,
	})
}

// Complete routes one normalized call:
//  1. consents are read for the task (privacy guard),
//  2. the registry matches a provider with a fresh, successful probe,
//  3. when nothing matches, eligible candidates are re-probed and re-matched,
//     failing closed when the probe cannot run,
//  4. cloud adapters receive only the redacted extract.
func (g *Gateway) Complete(ctx context.Context, call Call) (domain.ModelResponse, error) {
	req := call.Request
	zone := req.Model.PrivacyZone
	required := req.Model.RequiredCapabilities
	now := g.nowUnix()

	var consents []domain.Consent
	if zone.Mode == domain.PrivacyCloudOptIn && g.consents != nil {
		for _, p := range zone.AllowedProviders {
			if c, ok := g.consents.ActiveFor(call.TaskID, p, domain.ScopeRedactedContext); ok {
				consents = append(consents, *c)
			}
		}
	}

	matched, ok := g.registry.Match(required, zone, consents, now)
	if !ok {
		anyCapable := false
		var consentMissing, probeFailed []domain.ProviderId
		for _, adapter := range g.adaptersSnapshot() {
			rec := adapter.Record()
			if !hasAll(rec.Capabilities, required) {
				continue
			}
			anyCapable = true
			switch zone.Mode {
			case domain.PrivacyLocalOnly:
				if rec.AuthMode != domain.AuthLocalSocket {
					continue // cloud providers never qualify in a local-only zone
				}
			case domain.PrivacyCloudOptIn:
				if rec.AuthMode == domain.AuthLocalSocket || !providerAllowed(zone, rec.ProviderID) {
					continue
				}
				if !consentFor(consents, rec.ProviderID) {
					consentMissing = append(consentMissing, rec.ProviderID)
					continue
				}
			default:
				continue
			}
			probe, err := adapter.Probe(ctx)
			if err != nil || !probe.Reachable || !probe.AuthValid || registry.IsStale(probe, now) {
				probeFailed = append(probeFailed, rec.ProviderID)
				continue
			}
			if err := g.registry.Register(rec, probe, now); err != nil {
				probeFailed = append(probeFailed, rec.ProviderID)
			}
		}
		matched, ok = g.registry.Match(required, zone, consents, now)
		if !ok {
			if len(consentMissing) > 0 {
				payload := map[string]string{"task_id": string(call.TaskID)}
				for i, p := range consentMissing {
					payload["provider_"+itoa(i)] = string(p)
				}
				emitErr := g.emit(req.Model.RunID, domain.EventConsentRequested, payload)
				return domain.ModelResponse{}, errors.Join(ErrConsentRequired, emitErr)
			}
			if len(probeFailed) > 0 {
				return domain.ModelResponse{}, spi.Wrap("", spi.ErrProviderUnavailable, "probe failed and provider excluded")
			}
			if !anyCapable {
				return domain.ModelResponse{}, spi.Wrap("", spi.ErrCapabilityUnsupported, "no provider declares the required capabilities")
			}
			return domain.ModelResponse{}, ErrNoEligibleProvider
		}
	}

	g.mu.Lock()
	adapter, exists := g.adapters[matched.ProviderID]
	g.mu.Unlock()
	if !exists {
		return domain.ModelResponse{}, spi.Wrap(matched.ProviderID, spi.ErrProviderUnavailable, "adapter missing")
	}

	// Cloud-bound auth modes require a redacted extract; adapters also refuse
	// a nil extract themselves.
	if matched.AuthMode != domain.AuthLocalSocket && req.Extract == nil {
		return domain.ModelResponse{}, spi.Wrap(matched.ProviderID, spi.ErrRedactionRequired, "cloud call requires redacted extract")
	}

	start := time.Now()
	resp, err := adapter.Complete(ctx, req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		kind := spi.Classify(err)
		if kind == err && !errors.Is(err, spi.ErrUnsupportedPlan) && !errors.Is(err, spi.ErrRedactionRequired) && !errors.Is(err, spi.ErrNonLoopback) && !errors.Is(err, spi.ErrBadResponse) {
			kind = spi.ErrProviderUnavailable
			err = spi.Wrap(matched.ProviderID, kind, "provider call failed")
		}
		emitErr := g.emit(req.Model.RunID, domain.EventProviderFailed, map[string]string{
			"provider_id": string(matched.ProviderID), "auth_mode": string(matched.AuthMode),
			"error": kind.Error(),
		})
		g.recordUsage(call, matched, 0, 0, latency, false, kind.Error())
		return domain.ModelResponse{}, errors.Join(err, emitErr)
	}
	g.recordUsage(call, matched, resp.Usage.TokensIn, resp.Usage.TokensOut, latency, true, "")
	return resp, nil
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [12]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(b[pos:])
}
