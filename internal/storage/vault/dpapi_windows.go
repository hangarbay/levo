//go:build windows

// DPAPIVault encrypts secrets with the Windows Data Protection API
// (CryptProtectData/CryptUnprotectData, user scope) and persists the blobs as
// files under the user's config directory. No secret material is stored in
// plaintext on disk.
package vault

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/hangarbay/levo/internal/domain"
)

// DPAPIVault stores DPAPI-encrypted blobs on disk, one per provider.
type DPAPIVault struct {
	// Dir holds the blob files; empty uses %AppData%\levo\vault.
	Dir string
}

// NewDPAPIVault returns a vault backed by Windows DPAPI.
func NewDPAPIVault() *DPAPIVault { return &DPAPIVault{} }

type dataBlob struct {
	size uint32
	data *byte
}

var (
	crypt32                = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procLocalFree          = kernel32.NewProc("LocalFree")
)

const cryptProtectUIForbidden = 0x1

func protect(secret []byte) ([]byte, error) {
	in := dataBlob{}
	if len(secret) > 0 {
		in.size = uint32(len(secret))
		in.data = &secret[0]
	}
	var out dataBlob
	r1, _, callErr := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, cryptProtectUIForbidden, uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("vault: dpapi protect: %w", callErr)
	}
	defer func() { _, _, _ = procLocalFree.Call(uintptr(unsafe.Pointer(out.data))) }()
	return append([]byte(nil), unsafe.Slice(out.data, out.size)...), nil
}

func unprotect(blob []byte) ([]byte, error) {
	in := dataBlob{}
	if len(blob) > 0 {
		in.size = uint32(len(blob))
		in.data = &blob[0]
	}
	var out dataBlob
	r1, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&out)), 0,
	)
	if r1 == 0 {
		return nil, fmt.Errorf("vault: dpapi unprotect: %w", callErr)
	}
	defer func() { _, _, _ = procLocalFree.Call(uintptr(unsafe.Pointer(out.data))) }()
	return append([]byte(nil), unsafe.Slice(out.data, out.size)...), nil
}

func (v *DPAPIVault) dir() (string, error) {
	if v.Dir != "" {
		return v.Dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("vault: dpapi dir: %w", err)
	}
	return filepath.Join(base, "levo", "vault"), nil
}

func (v *DPAPIVault) path(provider domain.ProviderId) (string, string, error) {
	dir, err := v.dir()
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(provider))
	name := hex.EncodeToString(sum[:])
	return filepath.Join(dir, name+".blob"), name, nil
}

// Store encrypts the secret with DPAPI and writes the blob for provider.
func (v *DPAPIVault) Store(provider domain.ProviderId, secret string) (string, error) {
	if provider == "" || secret == "" {
		return "", errors.New("vault: provider and secret are required")
	}
	blob, err := protect([]byte(secret))
	if err != nil {
		return "", err
	}
	dir, err := v.dir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("vault: dpapi dir: %w", err)
	}
	path, name, err := v.path(provider)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, blob, 0o600); err != nil {
		return "", fmt.Errorf("vault: dpapi write: %w", err)
	}
	var rnd [12]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	return "dpapi-" + hex.EncodeToString(rnd[:]) + "|" + name, nil
}

// Load reads and decrypts the blob for the handle returned by Store.
func (v *DPAPIVault) Load(handleID string) (string, error) {
	idx := strings.LastIndexByte(handleID, '|')
	if idx < 0 || idx == len(handleID)-1 {
		return "", ErrNotFound
	}
	dir, err := v.dir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, handleID[idx+1:]+".blob")
	blob, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("vault: dpapi read: %w", err)
	}
	secret, err := unprotect(blob)
	if err != nil {
		return "", err
	}
	return string(secret), nil
}

// Delete removes the blob for provider.
func (v *DPAPIVault) Delete(provider domain.ProviderId) error {
	path, _, err := v.path(provider)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("vault: dpapi delete: %w", err)
	}
	return nil
}
