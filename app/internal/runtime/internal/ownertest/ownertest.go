// Package ownertest is a passkey of the owner for tests: it signs his yes as an authenticator and a browser do (auth.md
// §4.5).
package ownertest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Passkey is an authenticator that holds one key of the owner.
type Passkey struct {
	ID  string
	Key crypto.Signer
}

// Ceremony is what the browser and the passkey make of one touch; a test changes one field of it.
type Ceremony struct {
	Deployment, PasskeyID, Type, Origin, RPID string
	// Statement is what the page shows the router asked for, Challenged what the passkey signed; "": the one at At.
	Statement, Challenged string
	At                    int64
	CrossOrigin           bool
	// Flags of the authenticator data: 0x01 the user was present, 0x04 the user was verified.
	Flags byte
}

// New is a passkey with a new ES256 key.
func New(t testing.TB, id string) Passkey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return Passkey{id, key}
}

// Public is the passkey as the router lists it.
func (k Passkey) Public(t testing.TB) contract.OwnerPasskey {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(k.Key.Public())
	if err != nil {
		t.Fatal(err)
	}
	return contract.OwnerPasskey{PasskeyID: k.ID, PublicKey: base64.RawURLEncoding.EncodeToString(der)}
}

// Yes is the owner's yes to OwnerYesModes for a deployment, given at the router's origin at a time, after edits changed
// the ceremony.
func (k Passkey) Yes(t testing.TB, deployment, origin string, at int64, edits ...func(*Ceremony)) *contract.OwnerYes {
	t.Helper()
	u, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	c := Ceremony{Deployment: deployment, PasskeyID: k.ID, Type: "webauthn.get", Origin: origin, RPID: u.Hostname(), At: at, Flags: 0x05}
	for _, edit := range edits {
		edit(&c)
	}
	if c.Statement == "" {
		c.Statement = contract.OwnerYesStatement{Lunafold: "owner-yes", V: 1, DeploymentID: c.Deployment, PasskeyID: c.PasskeyID,
			Modes: map[string][]string{"claude": contract.OwnerYesModes}, At: c.At, Nonce: strings.Repeat("A", 43)}.Text()
	}
	if c.Challenged == "" {
		c.Challenged = c.Statement
	}
	b64 := base64.RawURLEncoding.EncodeToString
	challenge, rp := sha256.Sum256([]byte(c.Challenged)), sha256.Sum256([]byte(c.RPID))
	client, err := json.Marshal(map[string]any{"type": c.Type, "challenge": b64(challenge[:]), "origin": c.Origin, "crossOrigin": c.CrossOrigin})
	if err != nil {
		t.Fatal(err)
	}
	authData := append(rp[:], c.Flags, 0, 0, 0, 0)
	clientHash := sha256.Sum256(client)
	signed, hash := slices.Concat(authData, clientHash[:]), crypto.Hash(0)
	if _, ok := k.Key.(ed25519.PrivateKey); !ok {
		digest := sha256.Sum256(signed)
		signed, hash = digest[:], crypto.SHA256
	}
	sig, err := k.Key.Sign(rand.Reader, signed, hash)
	if err != nil {
		t.Fatal(err)
	}
	return &contract.OwnerYes{Statement: c.Statement, ClientDataJSON: b64(client), AuthenticatorData: b64(authData), Signature: b64(sig)}
}

// Proof is what the router sends of the owner: his passkeys, and his yes or nil.
func Proof(yes *contract.OwnerYes, keys ...contract.OwnerPasskey) *contract.OwnerProof {
	return &contract.OwnerProof{Passkeys: keys, Yes: yes}
}
