// Package vault implements ascii/storage/secret-vault.ascii: secrets live in
// the OS keychain (or an in-memory vault for tests). Loading is restricted to
// the credential broker by convention: this package is only imported by
// internal/model/credbroker.
package vault

import (
	"errors"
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

// NewPlatformVault returns the OS-backed vault for the running platform:
// macOS keychain, Windows DPAPI, or Linux libsecret (secret-tool). Platforms
// without an implementation get a vault whose operations return ErrUnavailable.
func NewPlatformVault() Vault { return platformVault() }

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

// unavailableVault is used on platforms with no implemented keychain backend.
type unavailableVault struct{}

func (unavailableVault) Store(domain.ProviderId, string) (string, error) {
	return "", ErrUnavailable
}

func (unavailableVault) Load(string) (string, error) { return "", ErrUnavailable }

func (unavailableVault) Delete(domain.ProviderId) error { return ErrUnavailable }
