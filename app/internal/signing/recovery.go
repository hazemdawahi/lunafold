package signing

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	codeBytes = 20
	codeChars = 32
	codeGroup = 4
)

var codeText = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

var (
	// ErrNotThisCode: no list names this code and is signed by it.
	ErrNotThisCode = errors.New("this is not the code of this workspace")
	// ErrOldCode: a newer code was made since.
	ErrOldCode = errors.New("this is an older code: a newer one was made since")
)

// Code is the recovery code (trust.md §4.3). It never goes into a log, an error or the output of a command; print it only
// with Text, for the person alone.
type Code struct{ secret [codeBytes]byte }

// NewCode makes one.
func NewCode() Code {
	var c Code
	_, _ = rand.Read(c.secret[:]) // it never fails
	return c
}

// ParseCode reads what a person typed: in lower case too, with spaces, O for 0, I and L for 1.
func ParseCode(typed string) (Code, error) {
	var c Code
	s := strings.NewReplacer("O", "0", "I", "1", "L", "1", "-", "").Replace(strings.ToUpper(strings.Join(strings.Fields(typed), "")))
	if n := len([]rune(s)); n != codeChars {
		return c, fmt.Errorf("A recovery code has %d letters and digits. This one has %d.", codeChars, n)
	}
	b, err := codeText.DecodeString(s)
	if err != nil {
		return c, fmt.Errorf("A recovery code has only the letters and digits that Lunafold showed. This one has another sign.")
	}
	copy(c.secret[:], b)
	return c, nil
}

// Text is the code as the person sees it once.
func (c Code) Text() string {
	return strings.Join(slices.Collect(func(yield func(string) bool) {
		for g := range slices.Chunk([]byte(codeText.EncodeToString(c.secret[:])), codeGroup) {
			if !yield(string(g)) {
				return
			}
		}
	}), "-")
}

// Format keeps the code out of whatever prints a value.
func (Code) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "a recovery code") }

// RecoveryKey holds the two keys that come out of a code for one workspace. They are in memory only as long as they are used.
type RecoveryKey struct {
	sign ed25519.PrivateKey
	seal hpke.PrivateKey
}

// Format keeps the keys out of whatever prints a value.
func (RecoveryKey) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, "the keys of a recovery code")
}

// Keys works both keys out.
func (c Code) Keys(workspace string) (k RecoveryKey, err error) {
	derive := func(info string) []byte {
		var b []byte
		if err == nil {
			b, err = hkdf.Key(sha256.New, c.secret[:], []byte(workspace), info, 32)
		}
		return b
	}
	seed, seal := derive("lunafold/recovery-sign/1"), derive("lunafold/recovery-seal/1")
	if err != nil {
		return k, err
	}
	k.sign = ed25519.NewKeyFromSeed(seed)
	k.seal, err = hpke.DHKEM(ecdh.P256()).DeriveKeyPair(seal)
	return k, err
}

// Public are the public halves, for the list.
func (k RecoveryKey) Public() contract.RecoveryKeys {
	return contract.RecoveryKeys{Sign: public(k.sign), Seal: b64.EncodeToString(k.seal.PublicKey().Bytes())}
}

// SealPrivate opens the .env values that are sealed for the code, as contract.OpenSealed takes it.
func (k RecoveryKey) SealPrivate() (string, error) {
	b, err := k.seal.Bytes()
	return b64.EncodeToString(b), err
}

// SignFirst makes l the first list of a workspace, with this code.
func (k RecoveryKey) SignFirst(workspace string, l contract.MachineList) (contract.Signed, error) {
	l.N, l.Before, l.Recovery = 1, "", k.Public()
	if err := checkForm(l); err != nil {
		return contract.Signed{}, err
	}
	text, err := json.Marshal(l)
	if err != nil {
		return contract.Signed{}, err
	}
	return k.signList(workspace, l.N, string(text))
}

// SignNext signs the list after last with one change, in the place of a yes.
func (k RecoveryKey) SignNext(workspace string, last contract.Signed, at int64, change func(*contract.MachineList)) (contract.Signed, error) {
	c, _, err := readList(workspace, last)
	if err != nil {
		return contract.Signed{}, err
	}
	text, err := nextText(last.Text, c, at, change)
	if err != nil {
		return contract.Signed{}, err
	}
	return k.signList(workspace, c.N+1, text)
}

// SignList signs the text of the next list, as Disk.Next made it, in the place of a yes.
func (k RecoveryKey) SignList(workspace, text string) (contract.Signed, error) {
	var l contract.MachineList
	if err := json.Unmarshal([]byte(text), &l); err != nil {
		return contract.Signed{}, err
	}
	return k.signList(workspace, l.N, text)
}

func (k RecoveryKey) signList(workspace string, n int64, text string) (contract.Signed, error) {
	h := contract.SignedHead{Format: contract.SignedFormat, By: contract.ByRecovery, List: n}
	return signText(k.sign, contract.WithRecovery, contract.PurposeList, workspace, h, text)
}

// Cosign adds the signature of a new code to the list that brings its keys, beside the yes or the old code's.
func (k RecoveryKey) Cosign(workspace string, s contract.Signed) (contract.Signed, error) {
	c, raw, err := readList(workspace, s)
	if err != nil {
		return s, err
	}
	if c.Recovery != k.Public() {
		return s, errors.New("this list names another recovery code")
	}
	s.RecoverySig = b64.EncodeToString(ed25519.Sign(k.sign, raw))
	return s, nil
}

// Lists gives the part of lists that a new computer may believe because of the code (trust.md §4.3): from the first one that
// names the code's key and is signed by it, each next one checked.
func (k RecoveryKey) Lists(workspace string, lists []contract.Signed) ([]contract.Signed, error) {
	mine := k.Public()
	for i, s := range lists {
		one, raw, err := readList(workspace, s)
		if err != nil || one.Recovery != mine {
			continue
		}
		if (s.With != contract.WithRecovery || verify(mine.Sign, raw, s.Sig) != nil) && verify(mine.Sign, raw, s.RecoverySig) != nil {
			continue
		}
		chain := []chained{one}
		for _, next := range lists[i+1:] {
			if one, err = follow(workspace, chain, next); err != nil {
				return nil, err
			}
			chain = append(chain, one)
		}
		if one.Recovery != mine {
			return nil, ErrOldCode
		}
		return lists[i:], nil
	}
	return nil, ErrNotThisCode
}
