package yes

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// The yes key that a password locks (trust.md §13.4). A new one waits beside the old one until the newest list names it, so
// a break between the two never costs the key that still counts.
const (
	keyFile    = "yes"
	newKeyFile = "yes.new"
)

const (
	saltSize   = 16
	lockSize   = 32 // AES-256
	argonLimit = 4  // a reader refuses numbers above this many times ours
)

// memoryKib is what a new key takes. Only a test takes less: a race build needs seconds for each try.
var memoryKib uint32 = contract.YesArgonMemoryKib

var errPassword = errors.New("yes: not the password")

type box struct {
	V         int    `json:"v"`
	ID        string `json:"id"`
	Public    string `json:"public"`
	Salt      string `json:"salt"`
	Passes    uint32 `json:"passes"`
	MemoryKib uint32 `json:"memoryKib"`
	Lanes     uint8  `json:"lanes"`
	Nonce     string `json:"nonce"`
	Box       string `json:"box"`
}

// one: each try takes 64 MiB, so there is one at a time.
var one sync.Mutex

func (b box) lock(workspace, password string) (cipher.AEAD, []byte, error) {
	salt, err := b64.DecodeString(b.Salt)
	if err != nil || len(salt) != saltSize || b.V != 1 ||
		b.Passes < 1 || b.Passes > argonLimit*contract.YesArgonPasses ||
		b.MemoryKib < 1 || b.MemoryKib > argonLimit*contract.YesArgonMemoryKib ||
		b.Lanes < 1 || b.Lanes > argonLimit*contract.YesArgonLanes {
		return nil, nil, errors.New("yes: the file of the key cannot be used")
	}
	more, err := contract.SignedBytes(contract.PurposeYesKey, workspace, contract.SignedHead{Format: contract.SignedFormat, By: b.ID},
		b.Public, b.Salt, strconv.Itoa(int(b.Passes)), strconv.Itoa(int(b.MemoryKib)), strconv.Itoa(int(b.Lanes)))
	if err != nil {
		return nil, nil, err
	}
	one.Lock()
	key := argon2.IDKey(norm.NFC.Bytes([]byte(password)), salt, b.Passes, b.MemoryKib, b.Lanes, lockSize)
	one.Unlock()
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	aead, err := cipher.NewGCM(block)
	return aead, more, err
}

// makeKey locks a new key with password and keeps it as the one that waits.
func makeKey(dir string, who Who, password string) (contract.MachineYes, error) {
	none := contract.MachineYes{}
	seed, salt, nonce := make([]byte, ed25519.SeedSize), make([]byte, saltSize), make([]byte, 12)
	for _, b := range [][]byte{seed, salt, nonce} {
		_, _ = rand.Read(b) // it never fails
	}
	defer clear(seed)
	private := ed25519.NewKeyFromSeed(seed)
	defer clear(private)
	b := box{V: 1, ID: who.ID, Public: b64.EncodeToString(private[ed25519.SeedSize:]), Salt: b64.EncodeToString(salt),
		Passes: contract.YesArgonPasses, MemoryKib: memoryKib, Lanes: contract.YesArgonLanes, Nonce: b64.EncodeToString(nonce)}
	aead, more, err := b.lock(who.Workspace, password)
	if err != nil {
		return none, err
	}
	b.Box = b64.EncodeToString(aead.Seal(nil, nonce, seed, more))
	raw, err := json.Marshal(b)
	if err != nil {
		return none, err
	}
	if err := config.PrivateDir(dir); err != nil {
		return none, err
	}
	if err := config.WriteFileAtomic(filepath.Join(dir, newKeyFile), append(raw, '\n'), 0o600); err != nil {
		return none, err
	}
	return contract.MachineYes{Kind: contract.YesPassword, Key: b.Public}, nil
}

// keyOf is the locked key whose public half the list has. The one that waited takes the place of the old one here.
func keyOf(dir, public string) (box, error) {
	for _, name := range []string{keyFile, newKeyFile} {
		path := filepath.Join(dir, name)
		raw, err := ownfile.Read(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return box{}, fmt.Errorf("%s cannot be read. Nothing was changed", path)
		}
		var b box
		if json.Unmarshal(raw, &b) != nil || b.Public != public {
			continue
		}
		if name == newKeyFile {
			_ = ownfile.Replace(path, filepath.Join(dir, keyFile)) // else it is found here the next time
		}
		return b, nil
	}
	return box{}, ErrNoKey
}

// sign signs raw with the key whose public half the list has.
func sign(dir, workspace, public, password string, raw []byte) (string, error) {
	b, err := keyOf(dir, public)
	if err != nil {
		return "", err
	}
	aead, more, err := b.lock(workspace, password)
	if err != nil {
		return "", err
	}
	nonce, err1 := b64.DecodeString(b.Nonce)
	locked, err2 := b64.DecodeString(b.Box)
	if err1 != nil || err2 != nil || len(nonce) != aead.NonceSize() {
		return "", errors.New("yes: the file of the key cannot be used")
	}
	seed, err := aead.Open(nil, nonce, locked, more)
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", errPassword
	}
	defer clear(seed)
	private := ed25519.NewKeyFromSeed(seed)
	defer clear(private)
	if b64.EncodeToString(private[ed25519.SeedSize:]) != public {
		return "", errors.New("yes: the file holds another key")
	}
	return b64.EncodeToString(ed25519.Sign(private, raw)), nil
}

// Who is the computer that gets a new key for a yes. Before its first list it is on none, so the caller says it.
type Who struct {
	Workspace, ID, Name string
	// Space is the name of the workspace, "" when nobody knows it yet.
	Space string
}

// MakeKey makes a new key for the yes on this computer: a passkey of the system on the page, or one that a password locks. It
// counts with the first list that names it; until then the one before goes on.
func (a *Asker) MakeKey(ctx context.Context, who Who) (contract.MachineYes, error) {
	none := contract.MachineYes{}
	var lines []string
	if passkeys && a.web != nil && (a.cfg.GOOS == "darwin" || a.cfg.GOOS == "windows") {
		made, wish, err := a.makePasskey(ctx, who)
		if err != nil || made != none {
			return made, err
		}
		if !wish {
			lines = append(lines, "This browser cannot ask for your finger or your computer's password here.")
		}
	}
	var made contract.MachineYes
	sc := &screen{Screen: Screen{Title: "Choose a password for your yes on this computer", Lines: append(lines,
		"Lunafold asks for it before a machine joins, leaves or gets more.",
		"A program on this computer can try many. Four words are good.",
	)}, field: "A new password for your yes", twice: true, buttons: []button{newButton("Use this password", needPassword)},
		check: func(r reply) error {
			if err := goodPassword(r.secret, who.Name, who.Space); err != nil {
				return err
			}
			if r.secret != r.twice {
				return again("The two are not the same. Try again.")
			}
			var err error
			made, err = makeKey(a.cfg.Dir, who, r.secret)
			return err
		}}
	_, err := a.ask(ctx, sc)
	return made, err
}

// goodPassword refuses what is easy to guess. names: of the computer, and of the workspace.
func goodPassword(password string, names ...string) error {
	p := norm.NFC.String(password)
	switch {
	case !utf8.ValidString(password):
		return again("Lunafold cannot read this password. Use other letters.")
	case utf8.RuneCountInString(p) < contract.YesPasswordMinChars:
		return again(fmt.Sprintf("Use at least %d characters. Four words are good.", contract.YesPasswordMinChars))
	}
	for i, n := range names {
		if n != "" && strings.EqualFold(strings.TrimSpace(p), norm.NFC.String(n)) {
			return again("The name of this " + []string{"computer", "workspace"}[min(i, 1)] + " is no password. Four words are good.")
		}
	}
	return nil
}
