package credbroker_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/model/credbroker"
	"github.com/hangarbay/levo/internal/storage/vault"
)

func TestBroker_StoreResolveForgetAndIsolation(t *testing.T) {
	v := vault.NewMemoryVault()
	b := credbroker.New(v)
	ctx := context.Background()

	h, err := b.Store("openai", domain.AuthAPIKey, "sk-secret-value-123")
	if err != nil {
		t.Fatalf("Store: %v", err)
	}
	if h.ProviderID != "openai" || h.AuthMode != domain.AuthAPIKey || h.HandleID == "" {
		t.Fatalf("handle = %+v", h)
	}
	// The handle must not contain the secret.
	if strings.Contains(h.HandleID, "sk-secret") {
		t.Fatal("handle leaks secret material")
	}
	secret, err := b.Resolve(ctx, h)
	if err != nil || secret != "sk-secret-value-123" {
		t.Fatalf("Resolve = %q, %v", secret, err)
	}
	// A handle bound to a different provider is rejected.
	wrong := h
	wrong.ProviderID = "anthropic"
	if _, err := b.Resolve(ctx, wrong); err != credbroker.ErrUnknownHandle {
		t.Fatalf("mismatched provider err = %v, want ErrUnknownHandle", err)
	}
	// LocalSocket gets a handle with no secret and no vault entry.
	local, err := b.Store("ollama", domain.AuthLocalSocket, "")
	if err != nil || local.HandleID != "" {
		t.Fatalf("local handle = %+v, %v; want empty handle id", local, err)
	}
	// Missing secret is rejected for secret-bearing auth modes.
	if _, err := b.Store("anthropic", domain.AuthAPIKey, "  "); err != credbroker.ErrCredentialMissing {
		t.Fatalf("empty secret err = %v, want ErrCredentialMissing", err)
	}
	// Forget removes the secret and the handle.
	if err := b.Forget("openai"); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if _, err := b.Resolve(ctx, h); err != credbroker.ErrUnknownHandle {
		t.Fatalf("Resolve after Forget err = %v, want ErrUnknownHandle", err)
	}
}

func TestBroker_RestoreReplacesOldHandle(t *testing.T) {
	b := credbroker.New(vault.NewMemoryVault())
	first, err := b.Store("openai", domain.AuthAPIKey, "key-one")
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.Store("openai", domain.AuthAPIKey, "key-two")
	if err != nil {
		t.Fatal(err)
	}
	if first.HandleID == second.HandleID {
		t.Fatal("expected a new handle on replace")
	}
	if _, err := b.Resolve(context.Background(), first); err != credbroker.ErrUnknownHandle {
		t.Fatalf("old handle err = %v, want ErrUnknownHandle", err)
	}
	if got, err := b.Resolve(context.Background(), second); err != nil || got != "key-two" {
		t.Fatalf("new handle Resolve = %q, %v", got, err)
	}
}

func TestBroker_StoreRestorableAndRestore(t *testing.T) {
	v := vault.NewMemoryVault()
	b := credbroker.New(v)
	handle, vaultID, err := b.StoreRestorable("openai", domain.AuthAPIKey, "sk-secret-value")
	if err != nil {
		t.Fatal(err)
	}
	if handle.HandleID == "" || vaultID == "" || strings.Contains(vaultID, "sk-secret") {
		t.Fatalf("restorable handle/vault id = %+v %q", handle, vaultID)
	}
	restored, err := credbroker.New(v).Restore("openai", domain.AuthAPIKey, handle.HandleID, vaultID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.ProviderID != "openai" {
		t.Fatalf("restored provider = %s", restored.ProviderID)
	}
	b2 := credbroker.New(v)
	restored2, err := b2.Restore("openai", domain.AuthAPIKey, handle.HandleID, vaultID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b2.Resolve(context.Background(), restored2); err != nil || got != "sk-secret-value" {
		t.Fatalf("restored Resolve = %q, %v", got, err)
	}
	if _, err := b2.Restore("openai", domain.AuthAPIKey, handle.HandleID, vaultID); err == nil {
		t.Fatal("double restore accepted")
	}
	if _, err := credbroker.New(v).Restore("openai", domain.AuthAPIKey, "", vaultID); err == nil {
		t.Fatal("empty handle accepted")
	}
}
