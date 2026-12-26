//go:build !darwin && !linux && !windows

package vault

func platformVault() Vault { return unavailableVault{} }
