package vault

import (
	"errors"
	"strings"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
)

func TestMemoryVault_StoreLoadDelete(t *testing.T) {
	v := NewMemoryVault()
	h, err := v.Store("openai", "sk-secret")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v.Load(h); err != nil || got != "sk-secret" {
		t.Fatalf("Load = %q, %v", got, err)
	}
	if err := v.Delete("openai"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Load(h); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load after Delete = %v, want ErrNotFound", err)
	}
	// Replacing a provider's secret invalidates the old handle.
	h1, _ := v.Store("openai", "one")
	h2, _ := v.Store("openai", "two")
	if _, err := v.Load(h1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old handle still loadable: %v", err)
	}
	if got, _ := v.Load(h2); got != "two" {
		t.Fatalf("new handle = %q", got)
	}
	if _, err := v.Store("", "x"); err == nil {
		t.Fatal("empty provider accepted")
	}
}

// TestKeychainVault_InjectedFailures proves that keychain denials and
// missing entries propagate as errors and never fabricate a secret.
func TestKeychainVault_InjectedFailures(t *testing.T) {
	locked := errors.New("keychain locked")
	var calls [][]string
	v := NewKeychainVault("levo")
	v.runFn = func(args ...string) ([]byte, error) {
		calls = append(calls, args)
		switch args[0] {
		case "add-generic-password":
			if args[len(args)-1] == "sk-denied" {
				return nil, locked
			}
			return nil, nil
		case "find-generic-password":
			switch args[len(args)-2] {
			case "openai":
				return []byte("sk-secret\n"), nil
			case "locked":
				return nil, locked
			default:
				return nil, ErrNotFound
			}
		case "delete-generic-password":
			return nil, ErrNotFound
		}
		return nil, errors.New("unexpected")
	}

	// Store failure propagates and issues no handle.
	if _, err := v.Store("acme", "sk-denied"); !errors.Is(err, locked) {
		t.Fatalf("Store error = %v, want keychain locked", err)
	}
	// Load failure propagates without returning a secret.
	h, err := v.Store("openai", "sk-secret")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v.Load(h); err != nil || got != "sk-secret" {
		t.Fatalf("Load = %q, %v", got, err)
	}
	badHandle := strings.SplitN(h, "|", 2)[0] + "|locked"
	if got, err := v.Load(badHandle); !errors.Is(err, locked) || got != "" {
		t.Fatalf("Load locked = %q, %v; want error", got, err)
	}
	if got, err := v.Load("no-separator"); !errors.Is(err, ErrNotFound) || got != "" {
		t.Fatalf("Load malformed handle = %q, %v; want ErrNotFound", got, err)
	}
	// Deleting a missing entry is idempotent; other failures propagate.
	if err := v.Delete("missing"); err != nil {
		t.Fatalf("Delete missing = %v", err)
	}
	v.runFn = func(args ...string) ([]byte, error) { return nil, locked }
	if err := v.Delete("openai"); !errors.Is(err, locked) {
		t.Fatalf("Delete error = %v, want keychain locked", err)
	}
	// Every call kept the secret out of the Load argv.
	for _, c := range calls {
		if c[0] == "find-generic-password" {
			for _, a := range c {
				if strings.Contains(a, "sk-secret") {
					t.Fatalf("secret leaked into Load argv: %v", c)
				}
			}
		}
	}
}

func TestPlatformVault_SelectsBackend(t *testing.T) {
	v := NewPlatformVault()
	if v == nil {
		t.Fatal("NewPlatformVault returned nil")
	}
	// No operation may panic; on platforms without a backend it must fail
	// closed with ErrUnavailable instead.
	fv, ok := v.(unavailableVault)
	if !ok {
		return
	}
	if _, err := fv.Store("openai", "x"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Store on unavailable backend = %v", err)
	}
	if _, err := fv.Load("h"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Load on unavailable backend = %v", err)
	}
	if err := fv.Delete(domain.ProviderId("openai")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Delete on unavailable backend = %v", err)
	}
}
