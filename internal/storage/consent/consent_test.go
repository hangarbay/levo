package consent_test

import (
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/consent"
	"github.com/hangarbay/levo/internal/testkit"
)

func newStore() (*consent.Store, *eventbus.Bus, *testkit.FakeClock) {
	clock := testkit.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	bus := eventbus.New()
	return consent.New(bus, func() int64 { return clock.Unix() }), bus, clock
}

func TestConsent_GrantActiveForScopesAndEvents(t *testing.T) {
	st, bus, _ := newStore()
	ch, _ := bus.Subscribe("audit", eventbus.Options{Audit: true})
	c := domain.Consent{TaskID: "task-1", ProviderID: "openai", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}
	if err := st.Grant(c); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	e := <-ch
	if e.Type != domain.EventConsentGranted || e.Payload["task_id"] != "task-1" || e.Payload["provider_id"] != "openai" || e.Payload["scopes"] != "RedactedContext" {
		t.Fatalf("event = %+v", e)
	}
	if got, ok := st.ActiveFor("task-1", "openai", domain.ScopeRedactedContext); !ok || got.GrantedAt == 0 {
		t.Fatalf("ActiveFor(RedactedContext) = %+v, %v", got, ok)
	}
	// Scope not granted is not returned.
	if _, ok := st.ActiveFor("task-1", "openai", domain.ScopeScreenFrames); ok {
		t.Fatal("ActiveFor(ScreenFrames) must not return a consent granting only RedactedContext")
	}
	// HasConsent satisfies the orchestrator checker.
	if ok, _ := st.HasConsent(nil, "task-1", "openai"); !ok {
		t.Fatal("HasConsent should be true")
	}
	// Revoke takes effect immediately and emits ConsentRevoked.
	if err := st.Revoke("task-1", "openai"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	e = <-ch
	if e.Type != domain.EventConsentRevoked {
		t.Fatalf("event = %+v, want ConsentRevoked", e)
	}
	if _, ok := st.ActiveFor("task-1", "openai", domain.ScopeRedactedContext); ok {
		t.Fatal("consent must be gone after revoke")
	}
}

func TestConsent_NoCarryOverAndExpireTask(t *testing.T) {
	st, _, _ := newStore()
	if err := st.Grant(domain.Consent{TaskID: "task-1", ProviderID: "openai", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}); err != nil {
		t.Fatal(err)
	}
	// A different task starts with no consents.
	if _, ok := st.ActiveFor("task-2", "openai", domain.ScopeRedactedContext); ok {
		t.Fatal("consent must not carry across tasks")
	}
	// Ending a task drops its consents.
	if err := st.Grant(domain.Consent{TaskID: "task-1", ProviderID: "anthropic", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}); err != nil {
		t.Fatal(err)
	}
	if n := st.ExpireTask("task-1"); n != 2 {
		t.Fatalf("ExpireTask removed %d, want 2", n)
	}
	if _, ok := st.ActiveFor("task-1", "openai", domain.ScopeRedactedContext); ok {
		t.Fatal("consent must expire with the task")
	}
	// Granting to an ended task is refused.
	if err := st.Grant(domain.Consent{TaskID: "task-1", ProviderID: "openai", Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}); err != consent.ErrTaskEnded {
		t.Fatalf("Grant on ended task err = %v, want ErrTaskEnded", err)
	}
	// Invalid consent rejected.
	if err := st.Grant(domain.Consent{TaskID: "t"}); err != consent.ErrInvalidConsent {
		t.Fatalf("invalid consent err = %v", err)
	}
}
