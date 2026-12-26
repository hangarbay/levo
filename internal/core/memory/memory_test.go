package memory_test

import (
	"errors"
	"testing"

	"github.com/hangarbay/levo/internal/core/memory"
	"github.com/hangarbay/levo/internal/domain"
)

func TestTransientMemory_RunIsolationAndNoSecrets(t *testing.T) {
	m := memory.New()
	if err := m.Put("run-1", "invoice_total", "4820"); err != nil {
		t.Fatal(err)
	}
	if v, ok := m.Get("run-1", "invoice_total"); !ok || v != "4820" {
		t.Fatalf("Get(run-1) = %q, %v", v, ok)
	}
	// Another run never sees run-1's private state.
	if _, ok := m.Get("run-2", "invoice_total"); ok {
		t.Fatal("transient memory leaked across runs")
	}
	// Secrets rejected; empty key/run rejected.
	if err := m.Put("run-1", "api", "sk-secret-value"); !errors.Is(err, memory.ErrSecretRejected) {
		t.Fatalf("secret put err = %v, want ErrSecretRejected", err)
	}
	if err := m.Put("", "k", "v"); !errors.Is(err, memory.ErrInvalidKey) {
		t.Fatalf("empty run err = %v", err)
	}
	// Clear releases everything for the run.
	m.Clear("run-1")
	if _, ok := m.Get(domain.RunId("run-1"), "invoice_total"); ok {
		t.Fatal("memory survived Clear")
	}
}
