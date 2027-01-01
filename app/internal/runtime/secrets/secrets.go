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
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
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

// Keychain stores the device token and the agents' keys under service "lunafold" (config.md §2).
type Keychain struct {
	backend Backend
}

// NewKeychain uses zalando/go-keyring (which runs /usr/bin/security on macOS).
func NewKeychain() *Keychain { return &Keychain{backend: goKeyring{}} }

// NewKeychainWith uses the given backend (tests).
func NewKeychainWith(b Backend) *Keychain { return &Keychain{backend: b} }

// ErrAccount is returned for any account other than device-token and those of the agents' keys.
var ErrAccount = errors.New("secrets: only the device token and the keys of agents are kept")

func checkAccount(a contract.KeychainAccount) error {
	if a != contract.KeychainDeviceToken && !a.ForAgentKey() {
		return fmt.Errorf("%w (got %q)", ErrAccount, a)
	}
	return nil
}

// checkValue refuses a value that a's account cannot hold. Which keys an agent takes, its profile says.
func checkValue(a contract.KeychainAccount, value string) error {
	if a == contract.KeychainDeviceToken {
		return ValidateDeviceToken(value)
	}
	if value == "" || strings.ContainsFunc(value, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return errors.New("secrets: a key is one word without spaces")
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
		return "", failed("read", err)
	}
	return v, nil
}

func (k *Keychain) Set(_ context.Context, a contract.KeychainAccount, value string) error {
	if err := checkAccount(a); err != nil {
		return err
	}
	if err := checkValue(a, value); err != nil {
		return err
	}
	if err := k.backend.Set(contract.KeychainService, string(a), value); err != nil {
		return failed("write", err)
	}
	return nil
}

func (k *Keychain) Delete(_ context.Context, a contract.KeychainAccount) error {
	if err := checkAccount(a); err != nil {
		return err
	}
	err := k.backend.Delete(contract.KeychainService, string(a))
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return failed("delete", err)
	}
	return nil
}

// ErrNoCredentials: Windows gives a sign-in over the network no credentials (config.md §2, D-427).
var ErrNoCredentials = errors.New("a sign-in over the network, such as SSH, cannot open Windows Credential Manager: run this on the PC itself")

// noLogonSession is ERROR_NO_SUCH_LOGON_SESSION, Credential Manager's answer to such a sign-in.
const noLogonSession = syscall.Errno(1312)

func failed(what string, err error) error {
	if errors.Is(err, noLogonSession) {
		return ErrNoCredentials
	}
	return fmt.Errorf("secrets: keychain %s failed: %w", what, err)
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

// Default is a laptop's device token store (config.md §2): the login Keychain on macOS, Credential
// Manager on Windows (D-427); on Linux the file device-token in dir (~/.lunafold/secrets), which
// only the owner may read (D-189; the system keyring comes later).
func Default(dir string) contract.SecretStore {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return NewKeychain()
	}
	return FileStore{Dir: dir, Private: true}
}

// CredentialManager is where Where finds the token on a Windows PC.
const CredentialManager = "Windows Credential Manager"

// Where names the place of s's device token for messages: the file of a FileStore, else the
// Keychain, on Windows Credential Manager.
func Where(s contract.SecretStore) string {
	if f, ok := s.(FileStore); ok {
		return filepath.Join(f.Dir, string(contract.KeychainDeviceToken))
	}
	return keychainName
}

// FileStore keeps secrets as files named after the account in a directory of mode 0700, files
// 0600: /data/state on the machine and /data/keys for its agents' keys, ~/.lunafold/secrets on a Linux laptop.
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
	// AgentKey: only the file of an agent's key is open.
	AgentKey bool
	// Rights: it is this user's own, and only its rights are wrong. Setup puts them right; a link or another user's file it leaves alone.
	Rights bool
}

func (e *ExposedError) Error() string {
	if e.AgentKey {
		return "secrets: " + e.Path + " " + e.Why + ": treat this key as leaked. Delete it on its maker's page, " +
			"then give Lunafold a new one with lunafold agent key"
	}
	return e.What() + ". " + e.WayOut()
}

// What is wrong with the token's file, and WayOut what the owner does.
func (e *ExposedError) What() string {
	return "secrets: " + e.Path + " " + e.Why + ": treat this computer's key as leaked"
}

func (e *ExposedError) WayOut() string {
	npx := contract.SetupCommand("")
	if !e.Rights {
		return "Look at it. Is it not yours? Delete it, then type: " + npx + ". This computer gets another key. Your files stay"
	}
	return "Type: " + npx + ". It makes the file private again. If you do not trust the other users here: on another computer, lunafold remove \"<the name of this one>\", then here once more: " + npx + ". Your files stay"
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
			if open, ok := errors.AsType[*ExposedError](err); ok {
				open.AgentKey = a.ForAgentKey() && open.Path == p
			}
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
	if err := checkValue(a, value); err != nil {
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
	if err := ownfile.Replace(tmp.Name(), p); err != nil {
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
