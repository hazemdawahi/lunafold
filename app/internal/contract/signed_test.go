package contract

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// SignedVectors is examples/trust/SignedVectors.json (trust.md §2.4); contracts/ts/test/signed.test.ts checks the same file.
type SignedVectors struct {
	Workspace string `json:"workspace"`
	Keys      []struct {
		Name   string `json:"name"`
		Seed   string `json:"seed"`
		Public string `json:"public"`
	} `json:"keys"`
	Passkey struct {
		Name   string `json:"name"`
		Public string `json:"public"`
	} `json:"passkey"`
	Code struct {
		Text     string `json:"text"`
		Bytes    string `json:"bytes"`
		SignSeed string `json:"signSeed"`
		Sign     string `json:"sign"`
		Seal     string `json:"seal"`
	} `json:"code"`
	Signed []SignedVector `json:"signed"`
}

type SignedVector struct {
	Name    string        `json:"name"`
	Purpose SignedPurpose `json:"purpose"`
	Head    SignedHead    `json:"head"`
	Parts   []string      `json:"parts"`
	Hash    string        `json:"hash"`
	Signer  string        `json:"signer,omitempty"`
	Sig     string        `json:"sig,omitempty"`
	Yes     *PasskeyYes   `json:"yes,omitempty"`
	Beside  string        `json:"beside,omitempty"` // whose day key made Sig, beside the passkey's Yes
	Number  string        `json:"number,omitempty"`
}

func signedVectors(t *testing.T) SignedVectors {
	t.Helper()
	var v SignedVectors
	readJSON(t, filepath.Join(contractsDir, "examples", "trust", "SignedVectors.json"), &v)
	return v
}

func unb64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := sealBytes(s)
	if err != nil {
		t.Fatalf("%q: %v", s, err)
	}
	return b
}

func TestSignedVectors(t *testing.T) {
	v := signedVectors(t)
	keys := map[string]ed25519.PublicKey{}
	for _, k := range v.Keys {
		pub := ed25519.NewKeyFromSeed(unb64(t, k.Seed)).Public().(ed25519.PublicKey)
		if sealText.EncodeToString(pub) != k.Public {
			t.Errorf("%s: the public key is not that of the seed", k.Name)
		}
		keys[k.Name] = pub
	}
	pass, err := x509.ParsePKIXPublicKey(unb64(t, v.Passkey.Public))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[SignedPurpose]int{}
	for _, s := range v.Signed {
		seen[s.Purpose]++
		raw, err := SignedBytes(s.Purpose, v.Workspace, s.Head, s.Parts...)
		if err != nil || SHA256Hex(raw) != s.Hash {
			t.Errorf("%s: other bytes, hash %s, %v", s.Name, SHA256Hex(raw), err)
			continue
		}
		by := s.Signer
		if s.Yes != nil {
			by = s.Beside
		}
		switch {
		case s.Signer != "" && !ed25519.Verify(keys[by], raw, unb64(t, s.Sig)):
			t.Errorf("%s: the signature is not good", s.Name)
		case s.Yes != nil:
			var client struct{ Type, Challenge string }
			clientData := unb64(t, s.Yes.ClientDataJSON)
			if err := json.Unmarshal(clientData, &client); err != nil {
				t.Fatal(err)
			}
			hash, clientHash := sha256.Sum256(raw), sha256.Sum256(clientData)
			signed := sha256.Sum256(append(unb64(t, s.Yes.AuthenticatorData), clientHash[:]...))
			if client.Type != "webauthn.get" || client.Challenge != sealText.EncodeToString(hash[:]) ||
				!ecdsa.VerifyASN1(pass.(*ecdsa.PublicKey), signed[:], unb64(t, s.Yes.Signature)) {
				t.Errorf("%s: the passkey did not sign these bytes", s.Name)
			}
		case s.Number != "":
			h := sha256.Sum256(raw)
			if got := fmt.Sprintf("%0*d", TrustNumberDigits, binary.BigEndian.Uint64(h[:8])%1_000_000); got != s.Number {
				t.Errorf("%s: number %s, want %s", s.Name, got, s.Number)
			}
		}
	}
	if seen[PurposeList] < 2 || seen[PurposeChange] < 2 || seen[PurposeJoinCommit] != 1 || seen[PurposeJoinNumber] != 1 {
		t.Errorf("the file has %v", seen)
	}
}

// The parts of a change in their order, from the fields.
func TestSignedChangeBytes(t *testing.T) {
	v := signedVectors(t)
	for _, s := range v.Signed {
		if s.Purpose != PurposeChange {
			continue
		}
		num := func(i int) int64 {
			n, err := strconv.ParseInt(s.Parts[i], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		c := SignedChange{
			Namespace: s.Parts[0], Path: s.Parts[1], Kind: SignedChangeKind(s.Parts[2]), Before: num(3), Stamp: num(4), Content: s.Parts[5],
			Exec: s.Parts[6] == "1", MtimeMs: num(7), BytesFrom: s.Parts[8], Override: s.Parts[9] == "1",
			Result: s.Parts[10] != "0", Cut: s.Parts[10] == "2", Wal: s.Parts[11] == "1",
		}
		raw, err := c.Bytes(v.Workspace, s.Head)
		if err != nil || SHA256Hex(raw) != s.Hash {
			t.Errorf("%s: %v", s.Name, err)
		}
		half := c // a hub that says of a database that no -wal belongs to it would else cost its last rows
		half.Wal = !half.Wal
		if other, err := half.Bytes(v.Workspace, s.Head); err != nil || bytes.Equal(raw, other) {
			t.Errorf("%s: with a -wal or without, the same bytes are signed (%v)", s.Name, err)
		}
		if cut := c; cut.Result && !cut.Cut { // one word of the hub about a file that can be half of one would else cost the one before it
			cut.Cut = true
			if other, err := cut.Bytes(v.Workspace, s.Head); err != nil || bytes.Equal(raw, other) {
				t.Errorf("%s: cut off or not, the same bytes are signed (%v)", s.Name, err)
			}
			cut.Result = false
			if _, err := cut.Bytes(v.Workspace, s.Head); err == nil {
				t.Error("a file that is no result was cut off")
			}
		}
		c.Before = -1
		if _, err := c.Bytes(v.Workspace, s.Head); err == nil {
			t.Error("a stamp below 0 was taken")
		}
	}
}

// Two different things never give the same bytes, and an unknown format gives none.
func TestSignedBytesRefuses(t *testing.T) {
	h := SignedHead{Format: SignedFormat, By: ByRecovery, List: 1}
	for name, part := range map[string]string{"a NUL": "a\x00b", "no UTF-8": "a\xff"} {
		if _, err := SignedBytes(PurposeList, "dep", h, part); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if _, err := SignedBytes(PurposeList, "a\x00b", h); err == nil {
		t.Error("a NUL in the workspace was taken")
	}
	h.Chain = "0123456789abcde"
	if _, err := SignedBytes(PurposeStart, "dep", h); err == nil {
		t.Error("15 letters of a list's hash were taken")
	}
	h.Chain = ""
	h.Format = SignedFormat + 1
	if _, err := SignedBytes(PurposeList, "dep", h); err == nil {
		t.Error("an unknown format was taken")
	}
}

// The recovery code and what is worked out of it (trust.md §4.3), and that list 2 follows list 1.
func TestRecoveryCodeVector(t *testing.T) {
	v := signedVectors(t)
	code, err := base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding).DecodeString(strings.ReplaceAll(v.Code.Text, "-", ""))
	if err != nil || !bytes.Equal(code, unb64(t, v.Code.Bytes)) {
		t.Fatalf("the code reads as %x, %v", code, err)
	}
	derive := func(info string) []byte {
		b, err := hkdf.Key(sha256.New, code, []byte(v.Workspace), info, 32)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	seed := derive("lunafold/recovery-sign/1")
	if sealText.EncodeToString(seed) != v.Code.SignSeed ||
		sealText.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)) != v.Code.Sign {
		t.Error("another key signs for the code")
	}
	k, err := hpke.DHKEM(ecdh.P256()).DeriveKeyPair(derive("lunafold/recovery-seal/1"))
	if err != nil || base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()) != v.Code.Seal {
		t.Errorf("another key opens for the code: %v", err)
	}
	var lists []MachineList
	var hashes []string
	for _, s := range v.Signed {
		if len(lists) > 1 && s.Head.List == lists[1].N && s.Purpose != PurposeList && s.Head.Chain != ListChain(hashes[1]) {
			t.Errorf("%s: it names another list than list 2", s.Name)
		}
		if s.Purpose == PurposeList {
			var l MachineList
			if err := strictDecode([]byte(s.Parts[0]), &l); err != nil {
				t.Fatal(err)
			}
			lists, hashes = append(lists, l), append(hashes, s.Hash)
		}
	}
	if lists[0].Recovery.Sign != v.Code.Sign || lists[1].N != lists[0].N+1 || lists[1].Before != hashes[0] {
		t.Errorf("list 2 does not follow list 1: %+v", lists[1])
	}
}

// The words of the code are those of the schema.
func TestSignedPurposesMatchSchema(t *testing.T) {
	var got []string
	for _, p := range SignedPurposes {
		got = append(got, string(p))
	}
	if want := enumOf(t, schemas(t).def("trust/SignedPurpose")); !slices.Equal(got, want) {
		t.Errorf("SignedPurposes %v, schema %v", got, want)
	}
}
