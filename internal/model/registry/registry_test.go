package registry_test

import (
	"errors"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/registry"
)

func rec(id domain.ProviderId, auth domain.AuthMode, caps ...domain.Capability) domain.ProviderRecord {
	return domain.ProviderRecord{ProviderID: id, ModelID: "m", AuthMode: auth, Capabilities: caps, ContextLimit: 1000}
}

func probe(id domain.ProviderId, at int64) domain.ProbeResult {
	return domain.ProbeResult{ProviderID: id, Reachable: true, AuthValid: true, Synthetic: true, ProbedAt: at, Capabilities: []domain.Capability{domain.CapTextGeneration}}
}

func TestRegistry_ProbeRequiredAndFailClosed(t *testing.T) {
	r := registry.New()
	local := rec("ollama", domain.AuthLocalSocket, domain.CapTextGeneration)
	now := int64(1000)
	// Missing, non-synthetic, unreachable, auth-invalid, and stale probes are all rejected.
	bad := []domain.ProbeResult{
		{ProviderID: "ollama", Reachable: true, AuthValid: true, Synthetic: false, ProbedAt: now},
		{ProviderID: "ollama", Reachable: false, AuthValid: true, Synthetic: true, ProbedAt: now},
		{ProviderID: "ollama", Reachable: true, AuthValid: false, Synthetic: true, ProbedAt: now},
		probe("ollama", now-registry.ProbeTTLSeconds-1),
	}
	for i, p := range bad {
		if err := r.Register(local, p, now); !errors.Is(err, registry.ErrProbeRequired) {
			t.Fatalf("bad probe %d: err = %v, want ErrProbeRequired", i, err)
		}
	}
	if _, ok := r.Match(nil, domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}, nil, now); ok {
		t.Fatal("no provider should match without a valid probe")
	}
	if err := r.Register(local, probe("ollama", now), now); err != nil {
		t.Fatalf("Register fresh probe: %v", err)
	}
	if _, ok := r.Match([]domain.Capability{domain.CapTextGeneration}, domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}, nil, now); !ok {
		t.Fatal("local provider should match after a fresh probe")
	}
	// TTL boundary: valid at 300s, stale at 301s.
	if _, ok := r.Match(nil, domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}, nil, now+registry.ProbeTTLSeconds); !ok {
		t.Fatal("probe at exactly TTL should still match")
	}
	if _, ok := r.Match(nil, domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}, nil, now+registry.ProbeTTLSeconds+1); ok {
		t.Fatal("probe past TTL must not match (fail closed)")
	}
}

func TestRegistry_ZoneAndConsentFiltering(t *testing.T) {
	r := registry.New()
	now := int64(500)
	cloud := rec("openai", domain.AuthAPIKey, domain.CapTextGeneration)
	local := rec("ollama", domain.AuthLocalSocket, domain.CapTextGeneration)
	if err := r.Register(cloud, probe("openai", now), now); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(local, probe("ollama", now), now); err != nil {
		t.Fatal(err)
	}
	// LocalOnly admits only LocalSocket.
	m, ok := r.Match(nil, domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}, nil, now)
	if !ok || m.ProviderID != "ollama" {
		t.Fatalf("LocalOnly match = %+v, %v; want ollama", m, ok)
	}
	// CloudOptIn requires the provider in AllowedProviders and a per-task consent.
	zone := domain.PrivacyZone{Mode: domain.PrivacyCloudOptIn, AllowedProviders: []domain.ProviderId{"openai"}}
	if _, ok := r.Match(nil, zone, nil, now); ok {
		t.Fatal("CloudOptIn without consent must not match")
	}
	consents := []domain.Consent{{TaskID: "t", ProviderID: "openai", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}}
	m, ok = r.Match(nil, zone, consents, now)
	if !ok || m.ProviderID != "openai" {
		t.Fatalf("CloudOptIn with consent match = %+v, %v; want openai", m, ok)
	}
	// Consent for a provider that is not allowed in the zone does not help.
	zoneOther := domain.PrivacyZone{Mode: domain.PrivacyCloudOptIn, AllowedProviders: []domain.ProviderId{"anthropic"}}
	if _, ok := r.Match(nil, zoneOther, consents, now); ok {
		t.Fatal("consent for a non-allowed provider must not match")
	}
}

func TestRegistry_CapabilityAndInvalidation(t *testing.T) {
	r := registry.New()
	now := int64(10)
	local := rec("ollama", domain.AuthLocalSocket, domain.CapTextGeneration)
	if err := r.Register(local, probe("ollama", now), now); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Match([]domain.Capability{domain.CapVision}, domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}, nil, now); ok {
		t.Fatal("partial capability match must not be returned")
	}
	if err := r.Invalidate("ollama", "runtime restarted"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Match(nil, domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}, nil, now); ok {
		t.Fatal("invalidated probe must not match")
	}
	if reason := r.InvalidationReason("ollama"); reason != "runtime restarted" {
		t.Fatalf("reason = %q", reason)
	}
	if p := r.Probe("ollama"); p != nil {
		t.Fatalf("probe after invalidate = %+v, want nil", p)
	}
	if rec, ok := r.Record("ollama"); !ok || rec.ProviderID != "ollama" {
		t.Fatal("record must survive invalidation for re-probing")
	}
	if err := r.Invalidate("missing", "x"); !errors.Is(err, registry.ErrUnknownProvider) {
		t.Fatalf("invalidating unknown provider err = %v", err)
	}
}
