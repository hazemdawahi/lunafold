// Package secrets implements contract.SecretStore: the macOS Keychain on a Mac, a file only the
// owner may read on a Linux laptop (config.md §2), and a root-only file store on the machine
// (machine.md §1.2). Values are never logged.
package secrets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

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

// Default is a laptop's device token store (config.md §2): the login Keychain on macOS; on Linux
// the file device-token in dir (~/.lunafold/secrets), which only the owner may read (D-189; the
// system keyring comes later).
func Default(dir string) contract.SecretStore {
	if runtime.GOOS == "darwin" {
		return NewKeychain()
	}
	return FileStore{Dir: dir, Private: true}
}

// Where names the place of s's device token for messages: the file of a FileStore, else the
// Keychain.
func Where(s contract.SecretStore) string {
	if f, ok := s.(FileStore); ok {
		return filepath.Join(f.Dir, string(contract.KeychainDeviceToken))
	}
	return "the Keychain"
}

// FileStore keeps secrets as files named after the account in a directory of mode 0700, files
// 0600: /data/state on the machine, ~/.lunafold/secrets on a Linux laptop.
type FileStore struct {
	Dir string
	// Private refuses to read a file that another user could open, or one in such a folder, as ssh
	// does with its keys (the Linux laptop, D-189).
	Private bool
}

// ExposedError: the token file, or its folder, could be opened by another user. Such a token
// counts as leaked: a chmod does not undo a copy (D-189).
type ExposedError struct {
	Path string
	Why  string
}

func (e *ExposedError) Error() string {
	return "secrets: " + e.Path + " " + e.Why + ": treat the device token as leaked. Revoke this device in Lunafold (Devices), " +
		"then set this computer up again; the new token is written with mode 0600"
}

// checkPrivate refuses dir and file unless each is the owner's, not a link, and opens for no one
// else.
func checkPrivate(dir, file string) error {
	for _, p := range []string{dir, file} {
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		why := ""
		sys, _ := st.Sys().(*syscall.Stat_t)
		switch {
		case st.Mode()&os.ModeSymlink != 0:
			why = "is a symbolic link"
		case (p == dir) != st.IsDir() || p == file && !st.Mode().IsRegular():
			why = "is not a regular file and folder"
		case sys == nil || int(sys.Uid) != os.Getuid():
			why = "belongs to another user"
		case st.Mode().Perm()&0o077 != 0:
			why = fmt.Sprintf("can be opened by other users (mode %04o)", st.Mode().Perm())
		}
		if why != "" {
			return &ExposedError{Path: p, Why: why}
		}
	}
	return nil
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
	if f.Private {
		if err := checkPrivate(f.Dir, p); errors.Is(err, os.ErrNotExist) {
			return "", contract.ErrSecretNotFound
		} else if err != nil {
			return "", err
		}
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
