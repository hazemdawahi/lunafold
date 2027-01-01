package yes

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// passkeys is the switch: with false a new key for a yes is always one that a password locks. A passkey that a list names
// already goes on.
const passkeys = true

// systemPasskeys are the AAGUIDs of the passkeys that ask for a finger, a face or the password of the system. Another one can
// answer after a click or with none (trust.md §5.3).
var systemPasskeys = []string{
	"fbfc3007-154e-4ecc-8c0b-6e020557d7bd", "dd4ec289-e01d-41c9-bb89-70fa845d4bf2", // Apple
	"08987058-cadc-4b81-b6e1-30de50dcbe96", "9ddd1817-af5a-4672-a2b9-3e3dd95000a9", "6028b017-b1d4-4c02-b4b3-afcdafc96bb2", // Windows Hello
	"adce0002-35bc-c60a-648b-0b25f1f05503", "771b48fd-d3d4-4f74-9232-fc157ab0507a", // Chrome and Edge on a Mac
	"ea9b8d66-4d01-1d21-3ce4-b6b48cb575d4", // Google Password Manager
}

type credential struct {
	Type       string   `json:"type"`
	ID         string   `json:"id"`
	Transports []string `json:"transports"`
}

func getOptions(id, challenge string) any {
	return map[string]any{"rpId": signing.PasskeyHost, "allowCredentials": []credential{{"public-key", id, []string{"internal"}}},
		"userVerification": "required", "challenge": challenge, "timeout": contract.WebauthnTimeoutMs}
}

func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // it never fails
	return b64.EncodeToString(b)
}

// makePasskey asks the browser for a passkey of the system. A zero one without an error: a password has to do it; wish says
// that the person chose that.
func (a *Asker) makePasskey(ctx context.Context, who Who) (_ contract.MachineYes, wish bool, _ error) {
	var made contract.MachineYes
	var challenge string // of the last press; good for one answer
	how := "your fingerprint or your Mac's password"
	if a.cfg.GOOS == "windows" {
		how = "Windows Hello"
	}
	r, err := a.ask(ctx, &screen{Screen: Screen{Title: "Choose your yes on this computer", Lines: []string{
		"Lunafold asks for it before a machine joins, leaves or gets more. No program can give it for you.",
	}}, buttons: []button{newButton("Use "+how, needMake), newButton("Choose a password", needClick)},
		press: func(int) (any, error) {
			challenge = random()
			type alg struct {
				Type string `json:"type"`
				Alg  int    `json:"alg"`
			}
			return map[string]any{
				"rp":                     map[string]string{"id": signing.PasskeyHost, "name": "Lunafold"},
				"user":                   map[string]string{"id": random(), "name": who.Name, "displayName": "Lunafold on " + who.Name},
				"challenge":              challenge,
				"pubKeyCredParams":       []alg{{"public-key", -7}, {"public-key", -8}, {"public-key", -257}},
				"authenticatorSelection": map[string]string{"authenticatorAttachment": "platform", "residentKey": "discouraged", "userVerification": "required"},
				"attestation":            "none", "timeout": contract.WebauthnTimeoutMs,
			}, nil
		},
		check: func(r reply) error {
			want := challenge
			challenge = ""
			if r.made == nil {
				return nil // the browser has none, or the person closed its question
			}
			var err error
			if made, err = checkMade(*r.made, want, a.web.port(), a.cfg.aaguids); errors.Is(err, errOtherPasskey) {
				return nil
			} else if err != nil {
				return again("That did not work. Nothing was changed.")
			}
			return nil
		}})
	if err != nil || r.button != 0 {
		return contract.MachineYes{}, true, err
	}
	return made, false, nil
}

var errOtherPasskey = errors.New("yes: this passkey is none of the system")

// madeKey is what the browser gives back for a new passkey.
type madeKey struct {
	ID                string `json:"id"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	PublicKey         string `json:"publicKey"` // SPKI
}

type clientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin"`
}

func readClient(clientDataJSON string) (c clientData, err error) {
	raw, err := b64.DecodeString(clientDataJSON)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(raw, &c)
}

// originHere: the answer was given on this very page, not on one of another port.
func originHere(clientDataJSON string, port int) error {
	c, err := readClient(clientDataJSON)
	if err == nil && c.Origin != origin(port) {
		err = fmt.Errorf("yes: it was given at %q", c.Origin)
	}
	return err
}

// Authenticator data with a new passkey (WebAuthn §6.1, §6.5.1): the hash of the RP ID, a byte of flags, a counter, the
// AAGUID, the length of the id, the id, the key.
const (
	flagsAt  = sha256.Size
	aaguidAt = flagsAt + 1 + 4
	idLenAt  = aaguidAt + 16
	idAt     = idLenAt + 2
	flagsNew = 0x01 | 0x04 | 0x40 // present, verified, a new key is there
)

func checkMade(m madeKey, challenge string, port int, aaguids []string) (contract.MachineYes, error) {
	bad := func(what string) (contract.MachineYes, error) {
		return contract.MachineYes{}, errors.New("yes: the new passkey: " + what)
	}
	c, err := readClient(m.ClientDataJSON)
	auth, err1 := b64.DecodeString(m.AuthenticatorData)
	id, err2 := b64.DecodeString(m.ID)
	spki, err3 := b64.DecodeString(m.PublicKey)
	if errors.Join(err, err1, err2, err3) != nil {
		return bad("its form")
	}
	rp := sha256.Sum256([]byte(signing.PasskeyHost))
	switch {
	case c.Type != "webauthn.create":
		return bad("its type")
	case challenge == "" || c.Challenge != challenge:
		return bad("another challenge")
	case c.CrossOrigin || originHere(m.ClientDataJSON, port) != nil:
		return bad("another page")
	case len(auth) < idAt || !slices.Equal(auth[:flagsAt], rp[:]):
		return bad("another site")
	case auth[flagsAt]&flagsNew != flagsNew:
		return bad("the person was not verified")
	}
	n := int(auth[idLenAt])<<8 | int(auth[idLenAt+1])
	if n == 0 || len(auth) < idAt+n || !slices.Equal(auth[idAt:idAt+n], id) {
		return bad("another id")
	}
	g := auth[aaguidAt:idLenAt]
	if !slices.Contains(aaguids, fmt.Sprintf("%x-%x-%x-%x-%x", g[:4], g[4:6], g[6:8], g[8:10], g[10:])) {
		return contract.MachineYes{}, errOtherPasskey
	}
	key, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return bad("its key")
	}
	switch k := key.(type) { // the kinds that signing.VerifyPasskey reads
	case *ecdsa.PublicKey:
		if k.Curve != elliptic.P256() {
			return bad("the kind of its key")
		}
	case ed25519.PublicKey, *rsa.PublicKey:
	default:
		return bad("the kind of its key")
	}
	return contract.MachineYes{Kind: contract.YesPasskey, ID: m.ID, Key: m.PublicKey}, nil
}
