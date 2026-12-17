// Package secrets implements contract.SecretStore: the macOS Keychain on the laptop (config.md §2)
// and a root-only file store on the machine (machine.md §1.2). Values are never logged.
package secrets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zalando/go-keyring"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Backend is the keyring API used by Keychain; tests inject a fake.
type Backend interface {
	Get(service, user string) (string, error)
	Set(service, user, password string) error
	Delete(service, user string) error
}

type goKeyring struct{}

func (goKeyring) Get(service, user string) (string, error) { return keyring.Get(service, user) }
func (goKeyring) Set(service, user, password string) error {
	return keyring.Set(service, user, password)
}
func (goKeyring) Delete(service, user string) error { return keyring.Delete(service, user) }

// Keychain stores only the device token under service "lunafold" (config.md §2).
type Keychain struct {
	backend Backend
}

// NewKeychain uses zalando/go-keyring (which runs /usr/bin/security on macOS).
func NewKeychain() *Keychain { return &Keychain{backend: goKeyring{}} }

// NewKeychainWith uses the given backend (tests).
func NewKeychainWith(b Backend) *Keychain { return &Keychain{backend: b} }

// ErrAccount is returned for any account other than device-token.
var ErrAccount = errors.New("secrets: only the device-token account is kept")

func checkAccount(a contract.KeychainAccount) error {
	if a != contract.KeychainDeviceToken {
		return fmt.Errorf("%w (got %q)", ErrAccount, a)
	}
	return nil
}

func (k *Keychain) Get(_ context.Context, a contract.KeychainAccount) (string, error) {
	if err := checkAccount(a); err != nil {
		return "", err
	}
	v, err := k.backend.Get(contract.KeychainService, string(a))
	if errors.Is(err, keyring.ErrNotFound) || (err == nil && v == "") {
		return "", contract.ErrSecretNotFound
	}
	if err != nil {
		return "", fmt.Errorf("secrets: keychain read failed: %w", err)
	}
	return v, nil
}

func (k *Keychain) Set(_ context.Context, a contract.KeychainAccount, value string) error {
	if err := checkAccount(a); err != nil {
		return err
	}
	if err := ValidateDeviceToken(value); err != nil {
		return err
	}
	if err := k.backend.Set(contract.KeychainService, string(a), value); err != nil {
		return fmt.Errorf("secrets: keychain write failed: %w", err)
	}
	return nil
}

func (k *Keychain) Delete(_ context.Context, a contract.KeychainAccount) error {
	if err := checkAccount(a); err != nil {
		return err
	}
	err := k.backend.Delete(contract.KeychainService, string(a))
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("secrets: keychain delete failed: %w", err)
	}
	return nil
}

// ValidateDeviceToken checks the lfd_ prefix and that the value is one printable line.
func ValidateDeviceToken(v string) error {
	if !strings.HasPrefix(v, contract.TokenPrefixDevice) || len(v) <= len(contract.TokenPrefixDevice) {
		return errors.New("secrets: a device token starts with lfd_")
	}
	for _, r := range v {
		if r <= ' ' || r == 0x7f {
			return errors.New("secrets: the device token contains whitespace or control characters")
		}
	}
	return nil
}

// FileStore keeps secrets as files named after the account in a root-only directory
// (/data/state on the machine): directory 0700, files 0600.
type FileStore struct {
	Dir string
}

func (f FileStore) path(a contract.KeychainAccount) (string, error) {
	if err := checkAccount(a); err != nil {
		return "", err
	}
	return filepath.Join(f.Dir, string(a)), nil
}

func (f FileStore) Get(_ context.Context, a contract.KeychainAccount) (string, error) {
	p, err := f.path(a)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", contract.ErrSecretNotFound
	}
	if err != nil {
		return "", fmt.Errorf("secrets: %w", err)
	}
	v := strings.TrimSpace(string(data))
	if v == "" {
		return "", contract.ErrSecretNotFound
	}
	return v, nil
}

func (f FileStore) Set(_ context.Context, a contract.KeychainAccount, value string) error {
	p, err := f.path(a)
	if err != nil {
		return err
	}
	if err := ValidateDeviceToken(value); err != nil {
		return err
	}
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return fmt.Errorf("secrets: %w", err)
	}
	if err := os.Chmod(f.Dir, 0o700); err != nil {
		return fmt.Errorf("secrets: %w", err)
	}
	tmp, err := os.CreateTemp(f.Dir, ".secret-*")
	if err != nil {
		return fmt.Errorf("secrets: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("secrets: %w", err)
	}
	if _, err := tmp.WriteString(value); err != nil {
		tmp.Close()
		return fmt.Errorf("secrets: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("secrets: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("secrets: %w", err)
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return fmt.Errorf("secrets: %w", err)
	}
	return nil
}

func (f FileStore) Delete(_ context.Context, a contract.KeychainAccount) error {
	p, err := f.path(a)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("secrets: %w", err)
	}
	return nil
}
