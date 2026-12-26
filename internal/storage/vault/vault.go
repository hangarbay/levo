// Package vault implements ascii/storage/secret-vault.ascii: secrets live in
// the OS keychain (or an in-memory vault for tests). Loading is restricted to
// the credential broker by convention: this package is only imported by
// internal/model/credbroker.
package vault

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"sync"

	"github.com/hangarbay/levo/internal/domain"
)

var (
	// ErrNotFound is returned when no secret is stored for a handle/provider.
	ErrNotFound = errors.New("vault: not found")
	// ErrUnavailable is returned when the OS vault cannot be used here.
	ErrUnavailable = errors.New("vault: platform keychain unavailable")
)

// Vault stores secrets and returns opaque handle ids.
type Vault interface {
	Store(provider domain.ProviderId, secret string) (handleID string, err error)
	Load(handleID string) (string, error)
	Delete(provider domain.ProviderId) error
}

// MemoryVault is an in-memory Vault for tests. It never touches disk.
type MemoryVault struct {
	mu         sync.Mutex
	byProvider map[domain.ProviderId]string // provider -> handleID
	byHandle   map[string]string            // handleID -> secret
}

// NewMemoryVault returns an empty in-memory vault.
func NewMemoryVault() *MemoryVault {
	return &MemoryVault{byProvider: map[domain.ProviderId]string{}, byHandle: map[string]string{}}
}

func randomHandle() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "vault-" + hex.EncodeToString(b[:]), nil
}

func (v *MemoryVault) Store(provider domain.ProviderId, secret string) (string, error) {
	if provider == "" || secret == "" {
		return "", errors.New("vault: provider and secret are required")
	}
	id, err := randomHandle()
	if err != nil {
		return "", err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if old, ok := v.byProvider[provider]; ok {
		delete(v.byHandle, old)
	}
	v.byProvider[provider] = id
	v.byHandle[id] = secret
	return id, nil
}

func (v *MemoryVault) Load(handleID string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s, ok := v.byHandle[handleID]
	if !ok {
		return "", ErrNotFound
	}
	return s, nil
}

func (v *MemoryVault) Delete(provider domain.ProviderId) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if id, ok := v.byProvider[provider]; ok {
		delete(v.byHandle, id)
		delete(v.byProvider, provider)
	}
	return nil
}

// KeychainVault stores secrets in the OS keychain. On macOS it shells out to
// /usr/bin/security; on other platforms it returns ErrUnavailable until their
// platform vaults are implemented (target-go names DPAPI and libsecret).
type KeychainVault struct {
	Service string // keychain service name, e.g. "levo"
}

// NewKeychainVault returns a vault backed by the platform keychain.
func NewKeychainVault(service string) *KeychainVault {
	if service == "" {
		service = "levo"
	}
	return &KeychainVault{Service: service}
}

func (v *KeychainVault) run(args ...string) ([]byte, error) {
	if runtime.GOOS != "darwin" {
		return nil, ErrUnavailable
	}
	out, err := exec.Command("/usr/bin/security", args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 44 { // errSecItemNotFound
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("vault: keychain: %w", err)
	}
	return out, nil
}

// Store writes the secret to the keychain under service/account=provider and
// returns an opaque handle that encodes the keychain account internally
// (callers only pass it back to Load).
func (v *KeychainVault) Store(provider domain.ProviderId, secret string) (string, error) {
	if provider == "" || secret == "" {
		return "", errors.New("vault: provider and secret are required")
	}
	if _, err := v.run("add-generic-password", "-U", "-s", v.Service, "-a", string(provider), "-w", secret); err != nil {
		return "", err
	}
	rnd, err := randomHandle()
	if err != nil {
		return "", err
	}
	return rnd + "|" + string(provider), nil
}

// Load reads the secret for the handle returned by Store.
func (v *KeychainVault) Load(handleID string) (string, error) {
	idx := -1
	for i := len(handleID) - 1; i >= 0; i-- {
		if handleID[i] == '|' {
			idx = i
			break
		}
	}
	if idx < 0 || idx == len(handleID)-1 {
		return "", ErrNotFound
	}
	provider := domain.ProviderId(handleID[idx+1:])
	out, err := v.run("find-generic-password", "-s", v.Service, "-a", string(provider), "-w")
	if err != nil {
		return "", err
	}
	// Strip trailing newline added by security(1).
	s := string(out)
	if n := len(s); n > 0 && s[n-1] == '\n' {
		s = s[:n-1]
	}
	return s, nil
}

// Delete removes the keychain entry for provider.
func (v *KeychainVault) Delete(provider domain.ProviderId) error {
	_, err := v.run("delete-generic-password", "-s", v.Service, "-a", string(provider))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
