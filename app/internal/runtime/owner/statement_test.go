package owner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
)

// values.md §5.5: a yes to values is checked as the yes to modes is, with the passkeys of the first contact, and a device
// that knows none takes none.
func TestAnotherStatementOfTheOwner(t *testing.T) {
	k, other := ownertest.New(t, "psk_owner"), ownertest.New(t, "psk_other")
	text := contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: dep, PasskeyID: k.ID, At: 100, Nonce: "n"}.Text()
	as := func(edit func(*ceremony)) *contract.OwnerYes {
		return yes(t, k, 100, func(c *ceremony) { c.Statement = text; edit(c) })
	}
	good := as(func(*ceremony) {})
	changed := func(edit func(*contract.OwnerYes)) *contract.OwnerYes { y := *good; edit(&y); return &y }
	dir := t.TempDir()
	r := open(t, dir)
	check := func(y *contract.OwnerYes, id string) error {
		return r.Check(y.Statement, id, y.ClientDataJSON, y.AuthenticatorData, y.Signature)
	}
	if check(good, k.ID) == nil {
		t.Error("a device without a record took it")
	}
	if (*Record)(nil).Check(good.Statement, k.ID, good.ClientDataJSON, good.AuthenticatorData, good.Signature) == nil {
		t.Error("no record at all took it")
	}
	r.Apply(dep, proof(nil, k.Public(t), other.Public(t)))
	if err := check(good, k.ID); err != nil {
		t.Fatalf("as it should be: %v", err)
	}
	if err := check(good, other.ID); err == nil {
		t.Error("counts for a passkey that the statement does not name")
	}
	for name, y := range map[string]*contract.OwnerYes{
		"another host":              as(func(c *ceremony) { c.Origin = "https://evil.example.com" }),
		"another site's passkey":    as(func(c *ceremony) { c.RPID = "example.com" }),
		"the user was not verified": as(func(c *ceremony) { c.Flags = 0x01 }),
		"a registration":            as(func(c *ceremony) { c.Type = "webauthn.create" }),
		"another challenge":         as(func(c *ceremony) { c.Challenged = "a sign-in" }),
		"inside another site":       as(func(c *ceremony) { c.CrossOrigin = true }),
		"another deployment":        as(func(c *ceremony) { c.Statement = strings.Replace(text, dep, "dep_other", 1) }),
		"another key":               yes(t, passkey{ID: k.ID, Key: other.Key}, 100, func(c *ceremony) { c.Statement = text }),
		"another statement":         changed(func(y *contract.OwnerYes) { y.Statement = strings.Replace(text, `"at":100`, `"at":999`, 1) }),
		"no signature":              changed(func(y *contract.OwnerYes) { y.Signature = "" }),
		"no statement":              changed(func(y *contract.OwnerYes) { y.Statement = "" }),
	} {
		if check(y, k.ID) == nil {
			t.Errorf("%s: it counts", name)
		}
	}
	r.Apply(dep, proof(nil, other.Public(t))) // the owner deleted the passkey
	if check(good, k.ID) == nil {
		t.Error("a deleted passkey's yes counts")
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if check(good, k.ID) == nil {
		t.Error("a damaged record took it")
	}
}
