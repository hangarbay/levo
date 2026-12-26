// Package credbroker implements ascii/model/credential-broker.ascii: adapters
// receive opaque handles, never secret values; secrets live only in the vault
// (OS keychain in production).
package credbroker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/vault"
)

var (
	// ErrCredentialMissing is returned when no usable credential exists.
	ErrCredentialMissing = errors.New("credbroker: credential missing")
	// ErrUnknownHandle is returned for an unknown or mismatched handle.
	ErrUnknownHandle = errors.New("credbroker: unknown credential handle")
)

type ref struct {
	provider domain.ProviderId
	authMode domain.AuthMode
	vaultID  string
}

// Broker stores credentials in a Vault and hands out opaque handles. It keeps
// no secret material in memory after Store returns.
type Broker struct {
	vault vault.Vault

	mu   sync.Mutex
	refs map[string]ref // handle id -> vault reference
}

// New returns a broker backed by v.
func New(v vault.Vault) *Broker {
	return &Broker{vault: v, refs: make(map[string]ref)}
}

func newHandleID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "cred-" + hex.EncodeToString(b[:]), nil
}

// Store stores a secret for provider and returns an opaque handle. LocalSocket
// providers get a handle with no secret. Secrets are passed straight to the
// vault and are never retained by the broker.
func (b *Broker) Store(provider domain.ProviderId, authMode domain.AuthMode, secret string) (domain.CredentialHandle, error) {
	if provider == "" {
		return domain.CredentialHandle{}, ErrCredentialMissing
	}
	if authMode == domain.AuthLocalSocket {
		return domain.CredentialHandle{ProviderID: provider, AuthMode: authMode}, nil
	}
	if strings.TrimSpace(secret) == "" {
		return domain.CredentialHandle{}, ErrCredentialMissing
	}
	vaultID, err := b.vault.Store(provider, secret)
	if err != nil {
		return domain.CredentialHandle{}, err
	}
	id, err := newHandleID()
	if err != nil {
		return domain.CredentialHandle{}, err
	}
	b.mu.Lock()
	// One handle per provider/auth mode: replace an older one.
	for hid, r := range b.refs {
		if r.provider == provider {
			delete(b.refs, hid)
		}
	}
	b.refs[id] = ref{provider: provider, authMode: authMode, vaultID: vaultID}
	b.mu.Unlock()
	return domain.CredentialHandle{ProviderID: provider, AuthMode: authMode, HandleID: id}, nil
}

// Resolve returns the secret material for a handle. It is the only way for an
// adapter to obtain a secret, and it verifies that the handle belongs to the
// recorded provider.
func (b *Broker) Resolve(_ context.Context, handle domain.CredentialHandle) (string, error) {
	b.mu.Lock()
	r, ok := b.refs[handle.HandleID]
	b.mu.Unlock()
	if !ok || r.provider != handle.ProviderID {
		return "", ErrUnknownHandle
	}
	secret, err := b.vault.Load(r.vaultID)
	if errors.Is(err, vault.ErrNotFound) {
		return "", ErrCredentialMissing
	}
	return secret, err
}

// Forget deletes the stored credential for provider and all its handles.
func (b *Broker) Forget(provider domain.ProviderId) error {
	b.mu.Lock()
	for hid, r := range b.refs {
		if r.provider == provider {
			delete(b.refs, hid)
		}
	}
	b.mu.Unlock()
	return b.vault.Delete(provider)
}
