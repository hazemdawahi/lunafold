package values

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// keyFile is a machine's or a computer's private seal key in its values folder, as contract.NewSealKey writes it (values.md §3.1).
const keyFile = "key"

// ErrNoKey: the folder holds no key.
var ErrNoKey = errors.New("this machine has no seal key yet: its runner makes one when it starts")

// readKey reads the machine's key pair in dir. ErrNoKey says that there is none, or a file that holds none; any other
// error that there may be one which cannot be read now.
func readKey(dir string) (private, public string, err error) {
	b, err := os.ReadFile(filepath.Join(dir, keyFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", ErrNoKey
	}
	if err != nil {
		return "", "", err
	}
	private = strings.TrimSpace(string(b))
	if public, err = contract.SealPublicKey(private); err != nil {
		return "", "", ErrNoKey
	}
	return private, public, nil
}

// openKey is readKey for the runner: where there is no key it makes one. A key that cannot be read is not replaced, since
// everything sealed for it would be lost to a passing disk error (D-538).
func openKey(dir string) (private, public string, err error) {
	if private, public, err = readKey(dir); !errors.Is(err, ErrNoKey) {
		return private, public, err
	}
	if private, public, err = contract.NewSealKey(); err != nil {
		return "", "", err
	}
	if err := config.WriteFileAtomic(filepath.Join(dir, keyFile), []byte(private), 0o600); err != nil {
		return "", "", err
	}
	return private, public, nil
}

// computerKeys is the folder of a computer's own key (values.md §10.1) in its state folder.
const computerKeys = "values"

func (c *Computer) keys() string { return filepath.Join(c.Dir, "state", computerKeys) }

// PublicKey is the public half of this computer's key, for its hello. It makes the key where there is none. The private half
// goes with what stays out of chats: it opens all that is sealed for this computer.
func (c *Computer) PublicKey() (string, error) {
	private, public, err := openKey(c.keys())
	if err == nil {
		c.keepOut(private)
	}
	return public, err
}

// KeepKey makes private, which setup made for a join, the key of the computer with that state folder.
func KeepKey(stateDir, private string) error {
	if _, err := contract.SealPublicKey(private); err != nil {
		return errors.New("not a seal key")
	}
	return config.WriteFileAtomic(filepath.Join(stateDir, computerKeys, keyFile), []byte(private), 0o600)
}

// PublicKey is the public half of the machine's key in dir, for `lunafold runner seal-key`. It makes none.
func PublicKey(dir string) (string, error) {
	_, public, err := readKey(dir)
	return public, err
}
