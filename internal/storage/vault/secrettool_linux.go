//go:build linux

package vault

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/hangarbay/levo/internal/domain"
)

// SecretToolVault stores secrets through secret-tool(1), the libsecret CLI,
// which talks to the desktop environment's secret service (GNOME Keyring,
// KDE Wallet). Secrets are passed over stdin and never appear in argv.
type SecretToolVault struct {
	Service string // secret service attribute value, e.g. "levo"

	// runFn runs secret-tool with args and stdin. Tests replace it to inject
	// failures; nil uses the real tool with a 10 second timeout.
	runFn func(stdin []byte, args ...string) ([]byte, error)
}

// NewSecretToolVault returns a vault backed by the secret service.
func NewSecretToolVault() *SecretToolVault {
	return &SecretToolVault{Service: "levo"}
}

func (v *SecretToolVault) run(stdin []byte, args ...string) ([]byte, error) {
	if v.runFn != nil {
		return v.runFn(stdin, args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "secret-tool", args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			msg := strings.ToLower(string(ee.Stderr))
			if strings.Contains(msg, "no such") || strings.Contains(msg, "not found") {
				return nil, ErrNotFound
			}
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("vault: secret-tool timed out: %w", ErrUnavailable)
		}
		return nil, fmt.Errorf("vault: secret-tool: %w", err)
	}
	return stdout.Bytes(), nil
}

func (v *SecretToolVault) attrs() []string {
	return []string{"service", v.Service}
}

// Store writes the secret for provider and returns an opaque handle that
// encodes the account internally.
func (v *SecretToolVault) Store(provider domain.ProviderId, secret string) (string, error) {
	if provider == "" || secret == "" {
		return "", errors.New("vault: provider and secret are required")
	}
	args := append([]string{"store", "--label=levo"}, v.attrs()...)
	args = append(args, "account", string(provider))
	if _, err := v.run([]byte(secret), args...); err != nil {
		return "", err
	}
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "st-" + hex.EncodeToString(b[:]) + "|" + string(provider), nil
}

// Load reads the secret for the handle returned by Store.
func (v *SecretToolVault) Load(handleID string) (string, error) {
	idx := strings.LastIndexByte(handleID, '|')
	if idx < 0 || idx == len(handleID)-1 {
		return "", ErrNotFound
	}
	provider := handleID[idx+1:]
	args := append([]string{"lookup"}, v.attrs()...)
	args = append(args, "account", provider)
	out, err := v.run(nil, args...)
	if err != nil {
		return "", err
	}
	s := strings.TrimRight(string(out), "\n")
	if s == "" {
		return "", ErrNotFound
	}
	return s, nil
}

// Delete removes the stored secret for provider.
func (v *SecretToolVault) Delete(provider domain.ProviderId) error {
	args := append([]string{"clear"}, v.attrs()...)
	args = append(args, "account", string(provider))
	_, err := v.run(nil, args...)
	return err
}
