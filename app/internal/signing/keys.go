package signing

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// The files of a machine's state/trust (trust.md §10.1). The folder is open to this user and the system alone, each file is
// 0600 and is written whole or not at all.
const (
	folder    = "trust"
	keyFile   = "key"
	listsFile = "lists.json"
	lockFile  = "lock"
)

// Dir is the folder of the day key and the lists in a machine's state folder.
func Dir(stateDir string) string { return filepath.Join(stateDir, folder) }

func dayPath(stateDir string) string { return filepath.Join(Dir(stateDir), keyFile) }

// sealPath is where the values have the seal key (values.md §3.1, §10.1).
func sealPath(stateDir string) string { return filepath.Join(stateDir, "values", "key") }

func unreadable(path string) error { return fmt.Errorf("%s %w", path, ErrUnreadable) }

// readKey is the text of a key's file; "" without an error: there is none. One that is there and cannot be used is never
// taken for a missing one, since a new key in its place would lose the machine its place on the list.
func readKey(path string) (string, error) {
	b, err := ownfile.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	text := strings.TrimSpace(string(b))
	if err != nil || text == "" {
		return "", unreadable(path)
	}
	return text, nil
}

func readDay(path string) (ed25519.PrivateKey, error) {
	text, err := readKey(path)
	if err != nil || text == "" {
		return nil, err
	}
	seed, err := b64.DecodeString(text)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, unreadable(path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// readSeal is the public half of the seal key; "" without one.
func readSeal(path string) (string, error) {
	text, err := readKey(path)
	if err != nil || text == "" {
		return "", err
	}
	public, err := contract.SealPublicKey(text)
	if err != nil {
		return "", unreadable(path)
	}
	return public, nil
}

func public(key ed25519.PrivateKey) string {
	return b64.EncodeToString(key.Public().(ed25519.PublicKey))
}

// Keys are the two keys that a machine makes before it asks to come in (trust.md §1).
type Keys struct {
	day  ed25519.PrivateKey
	seal string
}

// LoadKeys reads both keys in a state folder and makes what is missing. A day key that was taken off the list is replaced: it
// never comes back.
func LoadKeys(stateDir string) (*Keys, error) {
	d := Open(stateDir)
	unlock, err := d.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	s, err := d.load()
	if err != nil {
		return nil, err
	}
	if s.key != nil && s.ended(public(s.key)) {
		if err := DropKeys(stateDir); err != nil {
			return nil, err
		}
	}
	return makeKeys(dayPath(stateDir), sealPath(stateDir))
}

// makeKeys reads the keys at these two paths and makes what is missing. The lock is held.
func makeKeys(day, seal string) (k *Keys, err error) {
	k = &Keys{}
	if k.day, err = readDay(day); err != nil {
		return nil, err
	}
	if k.day == nil {
		seed := make([]byte, ed25519.SeedSize)
		_, _ = rand.Read(seed) // it never fails
		if err := config.WriteFileAtomic(day, []byte(b64.EncodeToString(seed)+"\n"), 0o600); err != nil {
			return nil, err
		}
		k.day = ed25519.NewKeyFromSeed(seed)
	}
	if k.seal, err = readSeal(seal); err != nil || k.seal != "" {
		return k, err
	}
	private, public, err := contract.NewSealKey()
	if err != nil {
		return nil, err
	}
	k.seal = public
	return k, config.WriteFileAtomic(seal, []byte(private), 0o600)
}

// DayKey is the public half of this machine's day key; it makes both keys where they are missing.
func (d *Disk) DayKey() (string, error) {
	k, err := LoadKeys(d.stateDir)
	if err != nil {
		return "", err
	}
	return k.Day(), nil
}

// DropKeys deletes both keys, and those of a way in that is not over: of a machine that a signed list took off (trust.md §18).
func DropKeys(stateDir string) error {
	var errs []error
	day, seal := dayPath(stateDir), sealPath(stateDir)
	for _, p := range []string{day, seal, newOf(day), newOf(seal)} {
		if err := os.Remove(p); !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Day and Seal are the public halves, as the list has them.
func (k *Keys) Day() string  { return public(k.day) }
func (k *Keys) Seal() string { return k.seal }

// Sign signs with the day key for a machine that is on no list yet, as the steps of a join need it (trust.md §4.2). A
// machine of the list signs with its Book.
func (k *Keys) Sign(purpose contract.SignedPurpose, workspace string, h contract.SignedHead, parts ...string) (string, error) {
	raw, err := contract.SignedBytes(purpose, workspace, h, parts...)
	if err != nil {
		return "", err
	}
	return b64.EncodeToString(ed25519.Sign(k.day, raw)), nil
}

// SignJoin is the last word of a computer that asks to come in: by is the id of its request (trust.md §15.2).
func (k *Keys) SignJoin(workspace, by, text string) (contract.Signed, error) {
	return signText(k.day, contract.WithDay, contract.PurposeJoinReady, workspace, contract.SignedHead{Format: contract.SignedFormat, By: by}, text)
}

func signText(key ed25519.PrivateKey, with contract.SignedWith, purpose contract.SignedPurpose, workspace string, h contract.SignedHead, text string) (contract.Signed, error) {
	raw, err := contract.SignedBytes(purpose, workspace, h, text)
	if err != nil {
		return contract.Signed{}, err
	}
	return contract.Signed{SignedHead: h, With: with, Text: text, Sig: b64.EncodeToString(ed25519.Sign(key, raw))}, nil
}

// nonce is 16 random bytes, so that no two requests for a token are the same.
func nonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return b64.EncodeToString(b)
}
