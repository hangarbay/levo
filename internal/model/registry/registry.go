// Package registry implements ascii/model/capability-registry.ascii: passive
// matching over provider records and cached probe results with a 5 minute TTL
// and fail-closed behavior.
package registry

import (
	"errors"
	"sort"
	"sync"

	"github.com/hangarbay/levo/internal/domain"
)

// ProbeTTLSeconds is PROBE_TTL_SECONDS from the contract.
const ProbeTTLSeconds = 300

var (
	// ErrProbeRequired is returned by Register for a stale, non-synthetic,
	// unreachable, or auth-failed probe.
	ErrProbeRequired = errors.New("registry: a fresh successful synthetic probe is required")
	// ErrUnknownProvider is returned for operations on an unknown provider.
	ErrUnknownProvider = errors.New("registry: unknown provider")
)

type entry struct {
	record        domain.ProviderRecord
	probe         *domain.ProbeResult
	probedAt      int64
	invalidReason string
	order         int
}

// Registry stores provider records with their last accepted probe. It is safe
// for concurrent use.
type Registry struct {
	mu      sync.Mutex
	entries map[domain.ProviderId]*entry
	seq     int
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{entries: make(map[domain.ProviderId]*entry)}
}

// IsStale reports whether probe is older than ProbeTTLSeconds at now.
func IsStale(probe domain.ProbeResult, now int64) bool {
	return now > probe.ProbedAt+ProbeTTLSeconds
}

// Register stores record and accepts probe only when the probe is synthetic,
// reachable, auth-valid, and fresh at now.
func (r *Registry) Register(record domain.ProviderRecord, probe domain.ProbeResult, now int64) error {
	if record.ProviderID == "" {
		return ErrUnknownProvider
	}
	if !probe.Synthetic || !probe.Reachable || !probe.AuthValid || IsStale(probe, now) {
		return ErrProbeRequired
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[record.ProviderID]
	if !ok {
		r.seq++
		e = &entry{order: r.seq}
		r.entries[record.ProviderID] = e
	}
	e.record = record
	p := probe
	p.ProviderID = record.ProviderID
	e.probe = &p
	e.probedAt = probe.ProbedAt
	e.invalidReason = ""
	return nil
}

// Invalidate drops the cached probe for providerID and records why. The
// provider record stays so the gateway can re-probe the adapter.
func (r *Registry) Invalidate(providerID domain.ProviderId, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[providerID]
	if !ok {
		return ErrUnknownProvider
	}
	e.probe = nil
	e.invalidReason = reason
	return nil
}

// InvalidateAll drops every cached probe (for example after a permission or
// configuration change) and records the reason on each entry.
func (r *Registry) InvalidateAll(reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.entries {
		e.probe = nil
		e.invalidReason = reason
	}
}

// Record returns the provider record for providerID.
func (r *Registry) Record(providerID domain.ProviderId) (domain.ProviderRecord, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[providerID]
	if !ok {
		return domain.ProviderRecord{}, false
	}
	return e.record, true
}

// Probe returns the cached probe for providerID, or nil when missing/invalid.
func (r *Registry) Probe(providerID domain.ProviderId) *domain.ProbeResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[providerID]
	if !ok || e.probe == nil {
		return nil
	}
	p := *e.probe
	return &p
}

// InvalidationReason reports why the last probe was dropped, if any.
func (r *Registry) InvalidationReason(providerID domain.ProviderId) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[providerID]; ok {
		return e.invalidReason
	}
	return ""
}

// Providers returns all registered provider ids in registration order.
func (r *Registry) Providers() []domain.ProviderId {
	r.mu.Lock()
	defer r.mu.Unlock()
	es := make([]*entry, 0, len(r.entries))
	for _, e := range r.entries {
		es = append(es, e)
	}
	sort.Slice(es, func(i, j int) bool { return es[i].order < es[j].order })
	out := make([]domain.ProviderId, len(es))
	for i, e := range es {
		out[i] = e.record.ProviderID
	}
	return out
}

func hasAll(have []domain.Capability, required []domain.Capability) bool {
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

func consentCovers(consents []domain.Consent, provider domain.ProviderId) bool {
	for _, c := range consents {
		if c.ProviderID == provider {
			return true
		}
	}
	return false
}

// Match returns the first eligible provider in registration order, or false.
// A provider is eligible when it declares every required capability, its
// cached probe is present, fresh, reachable, and auth-valid, its auth mode is
// permitted by the zone (LocalOnly admits only LocalSocket; CloudOptIn admits
// only providers in zone.AllowedProviders covered by a supplied per-task
// consent).
func (r *Registry) Match(required []domain.Capability, zone domain.PrivacyZone, consents []domain.Consent, now int64) (domain.ProviderRecord, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	es := make([]*entry, 0, len(r.entries))
	for _, e := range r.entries {
		es = append(es, e)
	}
	sort.Slice(es, func(i, j int) bool { return es[i].order < es[j].order })
	for _, e := range es {
		if !hasAll(e.record.Capabilities, required) {
			continue
		}
		if e.probe == nil || IsStale(*e.probe, now) || !e.probe.Reachable || !e.probe.AuthValid {
			continue
		}
		switch zone.Mode {
		case domain.PrivacyLocalOnly:
			if e.record.AuthMode != domain.AuthLocalSocket {
				continue
			}
		case domain.PrivacyCloudOptIn:
			if e.record.AuthMode == domain.AuthLocalSocket {
				continue
			}
			if !providerAllowed(zone, e.record.ProviderID) || !consentCovers(consents, e.record.ProviderID) {
				continue
			}
		default:
			continue
		}
		return e.record, true
	}
	return domain.ProviderRecord{}, false
}

func providerAllowed(zone domain.PrivacyZone, p domain.ProviderId) bool {
	if len(zone.AllowedProviders) == 0 {
		return false
	}
	for _, allowed := range zone.AllowedProviders {
		if allowed == p {
			return true
		}
	}
	return false
}
