// Package signing holds a machine's day key and its list of machines, and says what counts (trust.md §1 to §3): it signs
// for this machine, checks what others signed, and takes a new list only when it follows the one that is here. The hub's
// word is used for nothing in it. The bytes and the shapes are in contract/signed.go.
package signing

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What does not check out is not used, and nothing is deleted or emptied because of it. No error holds a key or a text.
var (
	// ErrUpdate: the format, the key number or the kind is of a newer Lunafold.
	ErrUpdate = errors.New("signed by a newer Lunafold: update Lunafold on this machine")
	// ErrNotOnList: no machine of the list has this id, or this machine is on none.
	ErrNotOnList = errors.New("not signed by a machine of this workspace")
	// ErrMayNot: the signer is on the list and may not do this.
	ErrMayNot = errors.New("the machine that signed this may not do it")
	// ErrSignature: the signature is not that of the signer over these bytes.
	ErrSignature = errors.New("the signature does not check out")
	// ErrContent: the pieces are not the content that was signed.
	ErrContent = errors.New("the content is not the one that was signed")
	// ErrNewerList: the signer knows a newer list. Get the lists first.
	ErrNewerList = errors.New("signed with a newer list of machines than the one here")
	// ErrNoList: this machine is on no list, or on none any more. It uses nothing and signs nothing.
	ErrNoList = errors.New("this machine is on no list of machines")
	// ErrNotNext: the list does not follow the one here.
	ErrNotNext = errors.New("this list of machines does not follow the one here")
	// ErrTwoLists: another list with a number that this machine has already (trust.md §3.4).
	// ErrOlder: this server has the given list and a newer one already (trust.md §17).
	ErrOlder    = errors.New("this server has a newer list of your machines than this computer")
	ErrTwoLists = errors.New("two of your computers changed the list of machines, and neither knew of the other")
	// ErrUnreadable: a file of state/trust is there and cannot be used. It is never taken for a missing one.
	ErrUnreadable = errors.New("cannot be read. Nothing was changed")
)

// b64 is the one form of keys, signatures and random numbers: base64url without padding, no loose bits.
var b64 = base64.RawURLEncoding.Strict()

func known(h contract.SignedHead) error {
	if h.Format != contract.SignedFormat || h.Key != 0 {
		return ErrUpdate
	}
	return nil
}

// verify checks an Ed25519 signature. A key or a signature of another form is a signature that is not good.
func verify(public string, raw []byte, sig string) error {
	key, err := b64.DecodeString(public)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return ErrSignature
	}
	s, err := b64.DecodeString(sig)
	if err != nil || !ed25519.Verify(key, raw, s) {
		return ErrSignature
	}
	return nil
}

// verifySigner checks s over raw with the key that s.With names: the machine's day key or its key for the owner's yes.
func verifySigner(m contract.Machine, raw []byte, s contract.Signed) error {
	switch {
	case s.With == contract.WithDay && s.Yes == nil:
		return verify(m.Day, raw, s.Sig)
	case s.With == contract.WithYes && m.Kind == contract.KindComputer && m.Yes != nil:
		if m.Yes.Kind == contract.YesPassword && s.Yes == nil {
			return verify(m.Yes.Key, raw, s.Sig)
		}
		if m.Yes.Kind == contract.YesPasskey && s.Yes != nil {
			// A passkey can travel to another computer, and any page on localhost can ask for it. The day key does neither.
			if err := verify(m.Day, raw, s.Sig); err != nil {
				return err
			}
			return VerifyPasskey(m.Yes.Key, raw, *s.Yes)
		}
	}
	return ErrSignature
}

// WebAuthn authenticator data (WebAuthn §6.1): the SHA-256 of the RP ID, a byte of flags, a counter.
const (
	authDataMin = 37
	flagUP      = 0x01 // user present
	flagUV      = 0x04 // user verified
)

// PasskeyHost is where every passkey for a yes is made and asked: the page that the program serves on this computer.
const PasskeyHost = "localhost"

// VerifyPasskey checks that the passkey with this public key (SPKI) signed raw on a page of http://localhost, any port,
// after it verified the person (trust.md §5.3). The local page looks at its own port besides.
func VerifyPasskey(spki string, raw []byte, y contract.PasskeyYes) error {
	var parts [4][]byte
	for i, s := range []string{y.ClientDataJSON, y.AuthenticatorData, y.Signature, spki} {
		b, err := b64.DecodeString(s)
		if err != nil {
			return ErrSignature
		}
		parts[i] = b
	}
	clientData, authData, signature := parts[0], parts[1], parts[2]
	var client struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if json.Unmarshal(clientData, &client) != nil {
		return ErrSignature
	}
	origin, err := url.Parse(client.Origin)
	if err != nil {
		return ErrSignature
	}
	challenge, rp := sha256.Sum256(raw), sha256.Sum256([]byte(PasskeyHost))
	if client.Type != "webauthn.get" || client.CrossOrigin || client.Challenge != b64.EncodeToString(challenge[:]) ||
		origin.Scheme != "http" || origin.Hostname() != PasskeyHost ||
		len(authData) < authDataMin || !bytes.Equal(authData[:sha256.Size], rp[:]) ||
		authData[sha256.Size]&(flagUP|flagUV) != flagUP|flagUV {
		return ErrSignature
	}
	key, err := x509.ParsePKIXPublicKey(parts[3])
	if err != nil {
		return ErrSignature
	}
	clientHash := sha256.Sum256(clientData)
	message := slices.Concat(authData, clientHash[:])
	digest := sha256.Sum256(message)
	ok := false
	switch k := key.(type) {
	case *ecdsa.PublicKey: // ES256
		ok = k.Curve == elliptic.P256() && ecdsa.VerifyASN1(k, digest[:], signature)
	case ed25519.PublicKey: // EdDSA
		ok = ed25519.Verify(k, message, signature)
	case *rsa.PublicKey: // RS256
		ok = rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], signature) == nil
	}
	if !ok {
		return ErrSignature
	}
	return nil
}

// changeOf is what the signature of a change covers. The content is worked out from the pieces or the target, so that a
// contentId that somebody wrote beside them counts for nothing. A delete is an entry with the path and the kind "gone".
func changeOf(ns string, e contract.Entry, before, stamp int64) (contract.SignedChange, error) {
	c := contract.SignedChange{Namespace: ns, Path: e.Path, Kind: contract.SignedChangeKind(e.Kind), Before: before, Stamp: stamp}
	if (c.Kind == contract.ChangeGone || c.Kind == contract.ChangeDir) && (e.NeverSyncOverride || e.Result || e.Cut) || c.Kind != contract.ChangeFile && e.Wal {
		return c, ErrContent // only a file has these, so nobody signed them here
	}
	switch c.Kind {
	case contract.ChangeGone:
		return c, nil
	case contract.ChangeDir:
		c.MtimeMs = e.MtimeMs
		return c, nil
	case contract.ChangeFile:
		size := int64(0)
		for _, p := range e.Chunks {
			size += p.Size
		}
		c.Content, c.Exec = contract.ContentID(e.Chunks), e.Exec
		if size != e.Size {
			return c, ErrContent
		}
	case contract.ChangeSymlink:
		c.Content = contract.SymlinkContentID(e.Target)
	default:
		return c, fmt.Errorf("%w (a change of an unknown kind)", ErrUpdate)
	}
	if e.ContentID != c.Content {
		return c, ErrContent
	}
	c.MtimeMs, c.BytesFrom, c.Override, c.Result, c.Cut, c.Wal = e.MtimeMs, e.BytesFrom, e.NeverSyncOverride, e.Result, e.Cut, e.Wal
	if c.Cut && !c.Result {
		return c, ErrContent // only a result can be cut off
	}
	return c, nil
}
