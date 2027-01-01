package signing

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The lists of the contract's test values, which other code made: list 2 follows list 1 by a passkey and by a password's key.
func TestTheListsOfTheContract(t *testing.T) {
	b, err := os.ReadFile("../../../contracts/examples/trust/SignedVectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Workspace string
		Keys      []struct{ Name, Public string }
		Signed    []struct {
			Name    string
			Purpose contract.SignedPurpose
			Head    contract.SignedHead
			Parts   []string
			Hash    string
			Signer  string
			Sig     string
			Yes     *contract.PasskeyYes
		}
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	var first contract.Signed
	seen := 0
	for _, s := range v.Signed {
		if s.Purpose != contract.PurposeList {
			continue
		}
		l := contract.Signed{SignedHead: s.Head, With: contract.WithYes, Text: s.Parts[0], Sig: s.Sig, Yes: s.Yes}
		if s.Head.By == contract.ByRecovery {
			l.With = contract.WithRecovery
			first = l
		} else if s.Yes == nil {
			// The key behind a password is in no list of the test values: only the signature is looked at.
			m := contract.Machine{Kind: contract.KindComputer, Yes: &contract.MachineYes{Kind: contract.YesPassword}}
			for _, k := range v.Keys {
				if k.Name == s.Signer {
					m.Yes.Key = k.Public
				}
			}
			raw, err := contract.SignedBytes(contract.PurposeList, v.Workspace, l.SignedHead, l.Text)
			if err := errors.Join(err, verifySigner(m, raw, l)); err != nil {
				t.Errorf("%s: %v", s.Name, err)
			}
		} else if err := CheckNext(v.Workspace, first, l); err != nil {
			t.Errorf("%s: %v", s.Name, err)
		}
		if _, hash, err := ReadList(v.Workspace, l); err != nil || hash != s.Hash {
			t.Errorf("%s: hash %s, %v", s.Name, hash, err)
		}
		seen++
	}
	if seen < 2 {
		t.Errorf("%d lists", seen)
	}
}

// passkey answers as a browser does.
func passkey(t *testing.T, key *ecdsa.PrivateKey, raw []byte, change func(client map[string]any, auth []byte) []byte) contract.PasskeyYes {
	t.Helper()
	challenge, rp := sha256.Sum256(raw), sha256.Sum256([]byte(PasskeyHost))
	client := map[string]any{"type": "webauthn.get", "challenge": b64.EncodeToString(challenge[:]), "origin": "http://localhost:49152", "crossOrigin": false}
	auth := append(rp[:], flagUP|flagUV, 0, 0, 0, 1)
	if change != nil {
		auth = change(client, auth)
	}
	data, _ := json.Marshal(client)
	hash := sha256.Sum256(data)
	digest := sha256.Sum256(slices.Concat(auth, hash[:]))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return contract.PasskeyYes{ClientDataJSON: b64.EncodeToString(data), AuthenticatorData: b64.EncodeToString(auth), Signature: b64.EncodeToString(sig)}
}

func TestAPasskeyCountsForItsOwnTextAndPageAlone(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	spki, raw := b64.EncodeToString(der), []byte("text")
	if err := VerifyPasskey(spki, raw, passkey(t, key, raw, nil)); err != nil {
		t.Fatal(err)
	}
	set := func(k string, v any) func(map[string]any, []byte) []byte {
		return func(c map[string]any, a []byte) []byte { c[k] = v; return a }
	}
	flags := func(f byte) func(map[string]any, []byte) []byte {
		return func(_ map[string]any, a []byte) []byte { a[sha256.Size] = f; return a }
	}
	for what, y := range map[string]contract.PasskeyYes{
		"another text":       passkey(t, key, []byte("other"), nil),
		"made, not asked":    passkey(t, key, raw, set("type", "webauthn.create")),
		"a page of the hub":  passkey(t, key, raw, set("origin", "https://lunafold.example.com")),
		"a name like it":     passkey(t, key, raw, set("origin", "http://localhost.example.com")),
		"in another page":    passkey(t, key, raw, set("crossOrigin", true)),
		"nobody there":       passkey(t, key, raw, flags(flagUV)),
		"nobody was asked":   passkey(t, key, raw, flags(flagUP)),
		"another site's key": passkey(t, key, raw, func(_ map[string]any, a []byte) []byte { a[0]++; return a }),
		"too short":          passkey(t, key, raw, func(_ map[string]any, a []byte) []byte { return a[:33] }),
		"nothing":            {},
		"another one's finger": func() contract.PasskeyYes {
			k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			return passkey(t, k, raw, nil)
		}(),
	} {
		if err := VerifyPasskey(spki, raw, y); !errors.Is(err, ErrSignature) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// A passkey can travel to another computer, so its yes counts only beside the day key of the computer that asked.
func TestAPasskeysYesNeedsTheDayKeyBesideIt(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	own, day, _ := ed25519.GenerateKey(rand.Reader)
	_, another, _ := ed25519.GenerateKey(rand.Reader)
	m := contract.Machine{Kind: contract.KindComputer, Day: b64.EncodeToString(own), Yes: &contract.MachineYes{Kind: contract.YesPasskey, ID: "x", Key: b64.EncodeToString(der)}}
	raw := []byte("text")
	yes := passkey(t, key, raw, nil)
	sig := func(k ed25519.PrivateKey) string { return b64.EncodeToString(ed25519.Sign(k, raw)) }
	if err := verifySigner(m, raw, contract.Signed{With: contract.WithYes, Yes: &yes, Sig: sig(day)}); err != nil {
		t.Error(err)
	}
	for what, s := range map[string]contract.Signed{
		"alone":                         {With: contract.WithYes, Yes: &yes},
		"beside another computer's key": {With: contract.WithYes, Yes: &yes, Sig: sig(another)},
		"the day key alone":             {With: contract.WithYes, Sig: sig(day)},
	} {
		if err := verifySigner(m, raw, s); !errors.Is(err, ErrSignature) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// The form of a list is checked whoever signed it.
func TestTheFormOfAList(t *testing.T) {
	k, _ := NewCode().Keys("dep_01kdq0000000000000000000aa")
	seals := make([]string, 3)
	for i := range seals {
		_, seals[i], _ = contract.NewSealKey()
	}
	day := func(i int) string { c, _ := NewCode().Keys(fmt.Sprint("w", i)); return c.Public().Sign }
	good := func() contract.MachineList {
		return contract.MachineList{
			N: 1, Spaces: []contract.ListSpace{{ID: "spc_01kdq0000000000000000000dd", Name: "dev"}}, Recovery: k.Public(),
			Machines: []contract.Machine{
				{ID: "dev_01kdq0000000000000000000bb", Name: "MacBook Air", Kind: contract.KindComputer, Day: day(1), Seal: seals[0], Values: contract.ValuesScope{All: true}},
				{ID: "dev_01kdq0000000000000000000cc", Name: "gpu-box", Kind: contract.KindServer, Day: day(2), Seal: seals[1], Values: contract.ValuesScope{Only: []contract.ValuesProject{}}},
			},
		}
	}
	if err := checkForm(good()); err != nil {
		t.Fatal(err)
	}
	for what, change := range map[string]func(*contract.MachineList){
		"no number":                   func(l *contract.MachineList) { l.N = 0 },
		"a first one that follows":    func(l *contract.MachineList) { l.Before = contract.SHA256Hex(nil) },
		"a second one that does not":  func(l *contract.MachineList) { l.N = 2 },
		"no computer":                 func(l *contract.MachineList) { l.Machines = l.Machines[1:] },
		"no machine":                  func(l *contract.MachineList) { l.Machines = nil },
		"one name twice":              func(l *contract.MachineList) { l.Machines[1].Name = "macbook air" },
		"a space at the end":          func(l *contract.MachineList) { l.Machines[1].Name = "gpu " },
		"two spaces in a row":         func(l *contract.MachineList) { l.Machines[1].Name = "MacBook  Air" },
		"a name with a new line":      func(l *contract.MachineList) { l.Machines[1].Name = "a\nb" },
		"one id twice":                func(l *contract.MachineList) { l.Machines[1].ID = l.Machines[0].ID },
		"no id":                       func(l *contract.MachineList) { l.Machines[1].ID = "../x" },
		"one day key twice":           func(l *contract.MachineList) { l.Machines[1].Day = l.Machines[0].Day },
		"one seal key twice":          func(l *contract.MachineList) { l.Machines[1].Seal = l.Machines[0].Seal },
		"the code's key as a day key": func(l *contract.MachineList) { l.Machines[1].Day = l.Recovery.Sign },
		"a yes key on a server": func(l *contract.MachineList) {
			l.Machines[1].Yes = &contract.MachineYes{Kind: contract.YesPassword, Key: day(3)}
		},
		"a day key as a yes key": func(l *contract.MachineList) {
			l.Machines[0].Yes = &contract.MachineYes{Kind: contract.YesPassword, Key: l.Machines[0].Day}
		},
		"a passkey without an id": func(l *contract.MachineList) {
			l.Machines[0].Yes = &contract.MachineYes{Kind: contract.YesPasskey, Key: day(3)}
		},
		"files of a computer": func(l *contract.MachineList) { l.Machines[0].Files = contract.FilesAll },
		"other files":         func(l *contract.MachineList) { l.Machines[1].Files = "some" },
		"values both ways":    func(l *contract.MachineList) { l.Machines[1].Values.All = true },
		"no values field":     func(l *contract.MachineList) { l.Machines[1].Values = contract.ValuesScope{} },
		"an unknown kind":     func(l *contract.MachineList) { l.Machines[1].Kind = "phone" },
		"no seal key":         func(l *contract.MachineList) { l.Machines[1].Seal = "" },
		"no recovery code":    func(l *contract.MachineList) { l.Recovery = contract.RecoveryKeys{} },
	} {
		l := good()
		change(&l)
		if checkForm(l) == nil {
			t.Errorf("%s was taken", what)
		}
	}
}
