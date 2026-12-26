package contract

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Sealing (values.md §2, D-536, D-537): HPKE (RFC 9180) in base mode with DHKEM(P-256, HKDF-SHA256), HKDF-SHA256 and
// AES-256-GCM, from Go's standard library. The browser's half is router/web/src/lib/seal.ts; each opens what the other
// sealed (contracts/examples/values/SealVectors.json). Keys and sealed values travel as base64url without padding.

const (
	// SealFormat is the first part of every context: this format, with its suite.
	SealFormat = "lunafold/seal/v1"
	// SealKindEnv is the kind of a project's environment file.
	SealKindEnv = "env"
)

// SealContext is what a sealed value is bound to (values.md §2.2): it opens only with every part as it was sealed.
type SealContext struct {
	Kind         string `json:"kind"`
	DeploymentID string `json:"deploymentId"`
	// To is the id of whoever holds the private key: a device, or for an owner's key the passkey that opens it.
	To      string `json:"to"`
	SpaceID string `json:"spaceId"`
	// Root is the project's folder in the space ("" for the space's own folder), Name the file's path in the project.
	Root    string `json:"root"`
	Name    string `json:"name"`
	Version int64  `json:"version"`
}

// Info is the context as HPKE's info: the format and the parts in order, joined by one NUL byte. A part that holds a NUL
// is refused, so two different contexts never give the same bytes.
func (c SealContext) Info() ([]byte, error) {
	parts := []string{SealFormat, c.Kind, c.DeploymentID, c.To, c.SpaceID, c.Root, c.Name, strconv.FormatInt(c.Version, 10)}
	info := strings.Join(parts, "\x00")
	if strings.Count(info, "\x00") != len(parts)-1 {
		return nil, errors.New("seal: a part of the context holds a NUL")
	}
	return []byte(info), nil
}

// ErrNotOpened: the bytes were sealed for another key or another context, or were changed since.
var ErrNotOpened = errors.New("seal: not sealed for this key and this place, or changed since")

// sealText is base64url without padding; Strict refuses a second spelling of the last character.
var sealText = base64.RawURLEncoding.Strict()

// sealBytes reads sealText in its one spelling: Go's reader skips line breaks, and the browser's half refuses them.
func sealBytes(s string) ([]byte, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, errors.New("seal: a line break in base64url")
	}
	return sealText.DecodeString(s)
}

var sealKeyForm = regexp.MustCompile(`^B[A-P][A-Za-z0-9_-]{85}$`)

// IsSealKey reports whether a text has the form of a public key: 65 bytes that start with 0x04, base64url. Whether it is a
// point of the curve only Seal says.
func IsSealKey(s string) bool { return sealKeyForm.MatchString(s) }

func sealKEM() hpke.KEM { return hpke.DHKEM(ecdh.P256()) }

// encSize is the encapsulated key in front of the ciphertext: an uncompressed P-256 point.
const encSize = 65

// NewSealKey makes a key pair. The private half never leaves the device that made it.
func NewSealKey() (private, public string, err error) {
	k, err := sealKEM().GenerateKey()
	if err != nil {
		return "", "", fmt.Errorf("seal: %w", err)
	}
	b, err := k.Bytes()
	if err != nil {
		return "", "", fmt.Errorf("seal: %w", err)
	}
	return sealText.EncodeToString(b), sealText.EncodeToString(k.PublicKey().Bytes()), nil
}

// SealPublicKey is the public half of a private key.
func SealPublicKey(private string) (string, error) {
	k, err := sealPrivate(private)
	if err != nil {
		return "", err
	}
	return sealText.EncodeToString(k.PublicKey().Bytes()), nil
}

func sealPrivate(private string) (hpke.PrivateKey, error) {
	b, err := sealBytes(private)
	if err != nil {
		return nil, errors.New("seal: the private key is not base64url") // never the text itself
	}
	k, err := sealKEM().NewPrivateKey(b)
	if err != nil {
		return nil, errors.New("seal: not a P-256 private key")
	}
	return k, nil
}

// Seal seals value for the holder of the public key, bound to c.
func Seal(public string, c SealContext, value []byte) (string, error) {
	info, err := c.Info()
	if err != nil {
		return "", err
	}
	b, err := sealBytes(public)
	if err != nil {
		return "", errors.New("seal: the public key is not base64url")
	}
	pk, err := sealKEM().NewPublicKey(b)
	if err != nil {
		return "", errors.New("seal: not a P-256 public key")
	}
	sealed, err := hpke.Seal(pk, hpke.HKDFSHA256(), hpke.AES256GCM(), info, sealPad(value))
	if err != nil {
		return "", fmt.Errorf("seal: %w", err)
	}
	return sealText.EncodeToString(sealed), nil
}

// OpenSealed opens what Seal or the browser sealed for the private key, with exactly the context it was sealed with;
// ErrNotOpened otherwise.
func OpenSealed(private string, c SealContext, sealed string) ([]byte, error) {
	info, err := c.Info()
	if err != nil {
		return nil, err
	}
	k, err := sealPrivate(private)
	if err != nil {
		return nil, err
	}
	b, err := sealBytes(sealed)
	if err != nil || len(b) < encSize {
		return nil, ErrNotOpened
	}
	padded, err := hpke.Open(k, hpke.HKDFSHA256(), hpke.AES256GCM(), info, b)
	if err != nil {
		return nil, ErrNotOpened
	}
	return sealUnpad(padded)
}

// sealPad appends one byte 0x80 and zero bytes up to a multiple of SealPadBytes (ISO/IEC 7816-4), since the length of a
// ciphertext shows the length of what it holds (RFC 9180 §9.7.6).
func sealPad(value []byte) []byte {
	out := make([]byte, (len(value)/SealPadBytes+1)*SealPadBytes)
	copy(out, value)
	out[len(value)] = 0x80
	return out
}

func sealUnpad(padded []byte) ([]byte, error) {
	b := bytes.TrimRight(padded, "\x00")
	if len(b) == 0 || b[len(b)-1] != 0x80 {
		return nil, ErrNotOpened
	}
	return b[:len(b)-1], nil
}
