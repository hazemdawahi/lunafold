package owner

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

// errUnknownPasskey: the yes names a passkey this device does not trust.
var errUnknownPasskey = errors.New("it was given with a passkey this device does not know")

// WebAuthn authenticator data (WebAuthn §6.1): the SHA-256 of the RP ID, a byte of flags, a counter.
const (
	authDataMin = 37
	flagUP      = 0x01 // user present
	flagUV      = 0x04 // user verified
)

// check verifies a yes to modes with the passkeys of rec (auth.md §4.5): the statement's one form, and signed. The
// statement comes back with an error too, once it was read.
func (rec *record) check(y contract.OwnerYes, host string) (contract.OwnerYesStatement, error) {
	s, err := contract.ParseOwnerYesStatement(y.Statement)
	if err != nil {
		return s, err
	}
	return s, rec.signed(y, s.DeploymentID, s.PasskeyID, host)
}

// signed checks that a statement of the owner is for this deployment, and that the passkey it names, one of rec's, signed it.
func (rec *record) signed(y contract.OwnerYes, deploymentID, passkeyID, host string) error {
	if deploymentID != rec.DeploymentID {
		return errors.New("it is for another deployment")
	}
	return signed(y, passkeyID, rec.Passkeys, host)
}

// signed checks that the passkey passkeyID of keys signed the hash of y's statement on a page of host, after it verified
// the owner.
func signed(y contract.OwnerYes, passkeyID string, keys []contract.OwnerPasskey, host string) error {
	i := slices.IndexFunc(keys, func(k contract.OwnerPasskey) bool { return k.PasskeyID == passkeyID })
	if i < 0 {
		return errUnknownPasskey
	}
	var raw [4][]byte
	for n, part := range []string{y.ClientDataJSON, y.AuthenticatorData, y.Signature, keys[i].PublicKey} {
		b, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil {
			return err
		}
		raw[n] = b
	}
	clientData, authData, signature := raw[0], raw[1], raw[2]
	var client struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if err := json.Unmarshal(clientData, &client); err != nil {
		return err
	}
	origin, err := url.Parse(client.Origin)
	if err != nil {
		return err
	}
	challenge, rpID := sha256.Sum256([]byte(y.Statement)), sha256.Sum256([]byte(host))
	switch {
	case client.Type != "webauthn.get":
		return fmt.Errorf("it is a %q, not a sign-in", client.Type)
	case client.Challenge != base64.RawURLEncoding.EncodeToString(challenge[:]):
		return errors.New("the passkey signed another statement")
	case client.CrossOrigin:
		return errors.New("it was given inside another site's page")
	case host == "" || origin.Hostname() != host: // the port is not compared: a device can reach the router through another one
		return fmt.Errorf("it was given at %s, not at this device's router", client.Origin)
	case len(authData) < authDataMin || !bytes.Equal(authData[:sha256.Size], rpID[:]):
		return errors.New("the passkey is another site's")
	case authData[sha256.Size]&flagUP == 0 || authData[sha256.Size]&flagUV == 0:
		return errors.New("the passkey did not verify the owner")
	}
	key, err := x509.ParsePKIXPublicKey(raw[3])
	if err != nil {
		return err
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
		return errors.New("the signature is not the passkey's")
	}
	return nil
}
