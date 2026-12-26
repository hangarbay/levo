package vault

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/hangarbay/levo/internal/domain"
)

func randomHandle() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "vault-" + hex.EncodeToString(b[:]), nil
}

// KeychainVault stores secrets in the macOS keychain by shelling out to
// /usr/bin/security. On other platforms its operations return ErrUnavailable
// until their platform vaults are selected via NewPlatformVault.
type KeychainVault struct {
	Service string // keychain service name, e.g. "levo"

	// runFn runs a security(1) subcommand. Tests replace it to inject
	// failures (locked keychain, denied prompt); nil uses the real tool.
	runFn func(args ...string) ([]byte, error)
}

// NewKeychainVault returns a vault backed by the platform keychain.
func NewKeychainVault(service string) *KeychainVault {
	if service == "" {
		service = "levo"
	}
	return &KeychainVault{Service: service}
}

func (v *KeychainVault) run(args ...string) ([]byte, error) {
	if v.runFn != nil {
		return v.runFn(args...)
	}
	if runtime.GOOS != "darwin" {
		return nil, ErrUnavailable
	}
	return runSecurity(args...)
}

func runSecurity(args ...string) ([]byte, error) {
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
	provider, ok := handleAccount(handleID)
	if !ok {
		return "", ErrNotFound
	}
	out, err := v.run("find-generic-password", "-s", v.Service, "-a", provider, "-w")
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

// handleAccount extracts the account suffix from an opaque handle of the form
// "<random>|<provider>".
func handleAccount(handleID string) (string, bool) {
	idx := strings.LastIndexByte(handleID, '|')
	if idx < 0 || idx == len(handleID)-1 {
		return "", false
	}
	return handleID[idx+1:], true
}
