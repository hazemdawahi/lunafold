package owner

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
)

const (
	dep = "dep_01m1kd33y8hkhye7qrcdejqwks"
	hub = "https://lunafold.example.com"
)

var proof = ownertest.Proof

type (
	passkey  = ownertest.Passkey
	ceremony = ownertest.Ceremony
)

// yes is the owner's yes at this test's router, given with k.
func yes(t *testing.T, k passkey, at int64, edits ...func(*ceremony)) *contract.OwnerYes {
	t.Helper()
	return k.Yes(t, dep, hub, at, edits...)
}

func open(t *testing.T, dir string) *Record {
	t.Helper()
	return Open(dir, hub, "", slog.New(slog.DiscardHandler))
}

func covers(r *Record) bool {
	return r.Covers("claude", "auto") && r.Covers("claude", "bypassPermissions")
}

// The example every part shares (contracts/examples/auth/OwnerProof.json) counts, for Claude's two modes and for nothing
// else, and the record that a device keeps of it is private.
func TestTheSharedExampleCounts(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "auth", "OwnerProof.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p contract.OwnerProof
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	r := open(t, dir)
	if ended := r.Apply(dep, &p); ended || !covers(r) || r.Unknown() {
		t.Fatalf("ended %v, covers %v, unknown %v", ended, covers(r), r.Unknown())
	}
	if r.Covers("codex", "auto") || r.Covers("claude", "dontAsk") || r.Covers("claude", "") {
		t.Fatal("the yes covers what it does not name")
	}
	st, err := os.Stat(filepath.Join(dir, file))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("owner.json: %v %v", st, err)
	}
}

// auth.md §4.5: every check of the yes fails alone. The port of the page is no part of it.
func TestEveryCheckOfTheYes(t *testing.T) {
	k, other := ownertest.New(t, "psk_owner"), ownertest.New(t, "psk_other")
	stranger := passkey{ID: k.ID, Key: other.Key}
	good := yes(t, k, 100)
	as := func(edit func(*ceremony)) *contract.OwnerYes { return yes(t, k, 100, edit) }
	text := func(old, new string) *contract.OwnerYes { // signed as it is written
		return as(func(c *ceremony) { c.Statement = strings.Replace(good.Statement, old, new, 1) })
	}
	changed := func(edit func(*contract.OwnerYes)) *contract.OwnerYes { // after it was signed
		y := *good
		edit(&y)
		return &y
	}
	bytesOf := func(s *string, edit func([]byte) []byte) {
		b, err := base64.RawURLEncoding.DecodeString(*s)
		if err != nil {
			t.Fatal(err)
		}
		*s = base64.RawURLEncoding.EncodeToString(edit(b))
	}
	last := func(b []byte) []byte { b[len(b)-1] ^= 1; return b }
	for name, y := range map[string]*contract.OwnerYes{
		"as it should be":           good,
		"another port":              as(func(c *ceremony) { c.Origin = hub + ":8443" }),
		"another host":              as(func(c *ceremony) { c.Origin = "https://evil.example.com" }),
		"no origin":                 as(func(c *ceremony) { c.Origin = "null" }),
		"another site's passkey":    as(func(c *ceremony) { c.RPID = "example.com" }),
		"the user was not there":    as(func(c *ceremony) { c.Flags = 0x04 }),
		"the user was not verified": as(func(c *ceremony) { c.Flags = 0x01 }),
		"a registration":            as(func(c *ceremony) { c.Type = "webauthn.create" }),
		"another challenge":         as(func(c *ceremony) { c.Challenged = "a sign-in" }),
		"inside another site":       as(func(c *ceremony) { c.CrossOrigin = true }),
		"another deployment":        as(func(c *ceremony) { c.Deployment = "dep_other" }),
		"an unknown passkey":        as(func(c *ceremony) { c.PasskeyID = "psk_unknown" }),
		"another trusted passkey":   as(func(c *ceremony) { c.PasskeyID = other.ID }),
		"another key":               yes(t, stranger, 100),
		"another kind":              text("owner-yes", "owner-passkey"),
		"another version":           text(`"v":1`, `"v":2`),
		"a repeated key":            text(`"at":100`, `"at":1,"at":100`),
		"a key in capitals":         text(`"modes"`, `"Modes"`),
		"a space":                   text(`"v":1`, `"v": 1`),
		"another statement":         changed(func(y *contract.OwnerYes) { y.Statement = strings.Replace(y.Statement, `"at":100`, `"at":999`, 1) }),
		"other client data": changed(func(y *contract.OwnerYes) {
			bytesOf(&y.ClientDataJSON, func(b []byte) []byte { return append(b, ' ') })
		}),
		"another counter":          changed(func(y *contract.OwnerYes) { bytesOf(&y.AuthenticatorData, last) }),
		"short authenticator data": changed(func(y *contract.OwnerYes) { bytesOf(&y.AuthenticatorData, func(b []byte) []byte { return b[:36] }) }),
		"another signature":        changed(func(y *contract.OwnerYes) { bytesOf(&y.Signature, last) }),
		"no signature":             changed(func(y *contract.OwnerYes) { y.Signature = "" }),
		"no base64url":             changed(func(y *contract.OwnerYes) { y.Signature = "é" }),
	} {
		t.Run(name, func(t *testing.T) {
			r := open(t, t.TempDir())
			r.Apply(dep, proof(y, k.Public(t), other.Public(t)))
			if want := name == "as it should be" || name == "another port"; covers(r) != want {
				t.Fatalf("counts %v, want %v", !want, want)
			}
			if want := name == "an unknown passkey"; r.Unknown() != want {
				t.Fatalf("unknown %v", r.Unknown())
			}
		})
	}
}

// Every kind of passkey that the router registers gives a yes: ES256 above, EdDSA and RS256 here. A key of another curve
// is no ES256.
func TestTheOtherKindsOfPasskey(t *testing.T) {
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []passkey{{ID: "psk_ed", Key: ed}, {ID: "psk_rs", Key: rs}, {ID: "psk_384", Key: p384}} {
		r := open(t, t.TempDir())
		if r.Apply(dep, proof(yes(t, k, 1), k.Public(t))); covers(r) != (k.ID != "psk_384") {
			t.Errorf("%s: counts %v", k.ID, covers(r))
		}
		bad := yes(t, k, 2)
		bad.Signature = yes(t, k, 3).Signature
		r = open(t, t.TempDir())
		if r.Apply(dep, proof(bad, k.Public(t))); covers(r) {
			t.Errorf("%s: another signature counts", k.ID)
		}
	}
}

// D-372: a device trusts the passkeys of its first contact, which is the first message that names one. A key that comes
// later is never trusted, whatever the router says, and one that the router lists no more, or with other bytes, is gone
// for good, the last one too.
func TestOnlyTheKeysOfTheFirstContact(t *testing.T) {
	first, second, added := ownertest.New(t, "psk_1"), ownertest.New(t, "psk_2"), ownertest.New(t, "psk_3")
	forged := passkey{ID: first.ID, Key: added.Key} // the router's own key under the name of the owner's
	dir := t.TempDir()
	r := open(t, dir)
	r.Apply(dep, nil)
	r.Apply(dep, proof(nil))
	if _, err := os.Stat(filepath.Join(dir, file)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a record with no passkey: %v", err)
	}
	r.Apply(dep, proof(nil, first.Public(t), second.Public(t)))
	if r.Apply(dep, proof(yes(t, forged, 5), first.Public(t), second.Public(t))); covers(r) {
		t.Fatal("a yes that another key signed counts")
	}
	if r.Apply(dep, proof(yes(t, added, 5), first.Public(t), second.Public(t), added.Public(t))); covers(r) || !r.Unknown() {
		t.Fatal("an added passkey gives a yes, or is not reported as unknown")
	}
	// The router puts its key under the first name, then lists the first passkey again: it stays gone, the second counts.
	r.Apply(dep, proof(yes(t, forged, 5), forged.Public(t), second.Public(t)))
	if r.Apply(dep, proof(yes(t, first, 6), first.Public(t), second.Public(t))); covers(r) {
		t.Fatal("a passkey that was dropped gives a yes")
	}
	if r.Apply(dep, proof(yes(t, second, 7), first.Public(t), second.Public(t))); !covers(r) || r.Unknown() {
		t.Fatal("a passkey of the first contact gives no yes")
	}
	// An empty list opens no new first contact, not even after a restart.
	if !r.Apply(dep, proof(nil)) {
		t.Fatal("the yes did not end")
	}
	for _, r := range []*Record{r, open(t, dir)} {
		if r.Apply(dep, proof(yes(t, added, 8), added.Public(t))); covers(r) || !r.Unknown() {
			t.Fatal("a router that emptied the list is trusted afresh")
		}
	}
}

// D-373: the yes stands over restarts and messages without `owner`, ends once with a take-back, and neither it nor an
// older one ever counts again; a later one does. It ends too when its passkey is gone, not when another one is.
func TestTheYesEndsForGood(t *testing.T) {
	k, other := ownertest.New(t, "psk_1"), ownertest.New(t, "psk_2")
	keys := []contract.OwnerPasskey{k.Public(t), other.Public(t)}
	dir := t.TempDir()
	r := open(t, dir)
	old, given, later := yes(t, k, 10), yes(t, k, 20), yes(t, other, 30)
	r.Apply(dep, proof(given, keys...))
	if ended := r.Apply(dep, proof(old, keys...)); ended || !covers(r) {
		t.Fatal("an older yes took the place of the one that stands")
	}
	if ended := r.Apply(dep, proof(yes(t, k, 25, func(c *ceremony) { c.Flags = 0 }), keys...)); ended || !covers(r) {
		t.Fatal("a yes that fails ended the one that stands")
	}
	r = open(t, dir)
	if covers(r) {
		t.Fatal("a yes counts before the router named its deployment")
	}
	if ended := r.Apply(dep, nil); ended || !covers(r) {
		t.Fatal("the yes does not stand after a restart, with an older router")
	}
	if !r.Apply(dep, proof(nil, keys...)) || covers(r) {
		t.Fatal("the take-back did not end the yes")
	}
	if r.Apply(dep, proof(nil, keys...)) {
		t.Fatal("the yes ended twice")
	}
	for _, r := range []*Record{r, open(t, dir)} {
		for _, y := range []*contract.OwnerYes{given, old, yes(t, k, 20)} {
			if r.Apply(dep, proof(y, keys...)); covers(r) || r.Unknown() {
				t.Fatal("a yes that ended counts again")
			}
		}
	}
	if r.Apply(dep, proof(later, keys...)); !covers(r) {
		t.Fatal("a later yes does not count")
	}
	if ended := r.Apply(dep, proof(later, keys[1])); ended || !covers(r) {
		t.Fatal("the yes ended with another passkey")
	}
	if !r.Apply(dep, proof(later, keys[0])) || covers(r) {
		t.Fatal("the yes outlived its passkey")
	}
	if r.Apply(dep, proof(later, keys...)); covers(r) {
		t.Fatal("a yes whose passkey was gone counts again")
	}
}

// D-373: a device also learns of a yes that ended while it was away, or before it knew the owner at all. The router names
// the time up to which every yes ended, the device keeps the latest one it saw, and no yes given by then counts here.
func TestAYesThatEndedElsewhereNeverCounts(t *testing.T) {
	k := ownertest.New(t, "psk_1")
	key := k.Public(t)
	ended := func(at int64) *contract.OwnerProof {
		p := proof(nil, key)
		p.EndedAt = &at
		return p
	}
	for name, before := range map[string]*contract.OwnerProof{
		"it knew the passkey and was away": proof(nil, key),
		"it held an earlier yes":           proof(yes(t, k, 10), key),
		"the end is the first it hears":    nil, // a new device, or one after a reset
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			r := open(t, dir)
			r.Apply(dep, before)
			r.Apply(dep, ended(20))
			r.Apply(dep, ended(15)) // an earlier end takes nothing back
			for _, r := range []*Record{r, open(t, dir)} {
				for _, at := range []int64{10, 20} {
					if r.Apply(dep, proof(yes(t, k, at), key)); covers(r) || r.Unknown() {
						t.Fatalf("the yes of %d counts, and every yes ended at 20", at)
					}
				}
			}
			if r.Apply(dep, proof(yes(t, k, 21), key)); !covers(r) {
				t.Fatal("a later yes does not count")
			}
		})
	}
}

// A date far ahead of the device's own clock is a lie of the router: a yes dated so would outlast every take-back, and an
// end dated so would rule out every yes to come (config.md §9, ownerYesAheadMaxMs).
func TestDatesFarAheadOfTheClock(t *testing.T) {
	k := ownertest.New(t, "psk_1")
	key := k.Public(t)
	const now = int64(1_800_000_000_000)
	edge := now + contract.OwnerYesAheadMaxMs
	r := open(t, t.TempDir())
	r.now = func() time.Time { return time.UnixMilli(now) }
	far := proof(nil, key)
	far.EndedAt = new(edge + 1)
	r.Apply(dep, far)
	if r.Apply(dep, proof(yes(t, k, edge+1), key)); covers(r) || r.Unknown() {
		t.Fatal("a yes dated ahead of the clock counts")
	}
	if r.Apply(dep, proof(yes(t, k, now), key)); !covers(r) {
		t.Fatal("an end dated ahead of the clock rules out the owner's yes")
	}
	if r.Apply(dep, proof(yes(t, k, edge), key)); !covers(r) {
		t.Fatal("a yes within a day of the clock does not count")
	}
	if !r.Apply(dep, proof(nil, key)) || covers(r) {
		t.Fatal("the take-back did not end the yes")
	}
}

// A take-back that could not be written lasts while the device runs: the file still names the yes, and no message brings
// it back.
func TestATakeBackThatCannotBeWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only folder")
	}
	k := ownertest.New(t, "psk_1")
	key := k.Public(t)
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r := open(t, dir)
	given := yes(t, k, 10)
	r.Apply(dep, proof(given, key))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	if !r.Apply(dep, proof(nil, key)) || covers(r) {
		t.Fatal("the take-back did not end the yes")
	}
	for _, p := range []*contract.OwnerProof{nil, proof(given, key), nil} {
		if r.Apply(dep, p); covers(r) {
			t.Fatal("the yes counts again while its end is not written")
		}
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r.Apply(dep, nil)
	if r := open(t, dir); r.Apply(dep, proof(given, key)) || covers(r) {
		t.Fatal("the end was not written once it could be")
	}
	if r.Apply(dep, proof(yes(t, k, 11), key)); !covers(r) {
		t.Fatal("a later yes does not count")
	}
}

// A record that another user put there, or a link in its place, is none of this device's: no yes counts and the file
// stays (machine.md §1.3).
func TestARecordOfAnotherUser(t *testing.T) {
	k := ownertest.New(t, "psk_1")
	dir := t.TempDir()
	path := filepath.Join(dir, file)
	r := open(t, dir)
	p := proof(yes(t, k, 10), k.Public(t))
	r.Apply(dep, p)
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { euid = os.Geteuid })
	euid = func() int { return os.Geteuid() + 1 }
	if !r.Apply(dep, p) || covers(r) || !r.Unknown() {
		t.Fatal("a record of another user counts")
	}
	euid = os.Geteuid
	if r.Apply(dep, p); !covers(r) {
		t.Fatal("the yes does not count with the device's own record")
	}
	elsewhere := filepath.Join(t.TempDir(), file)
	if err := errors.Join(os.Rename(path, elsewhere), os.Symlink(elsewhere, path)); err != nil {
		t.Fatal(err)
	}
	if !r.Apply(dep, p) || covers(r) || !r.Unknown() {
		t.Fatal("a link in the record's place counts")
	}
	if got, _ := os.ReadFile(elsewhere); !bytes.Equal(got, kept) {
		t.Fatalf("the file behind the link was written:\n%s\n%s", got, kept)
	}
}

// While the record cannot be read, or the router names another deployment, no yes counts, nothing new is trusted and the
// file stays as it is; the yes counts again once that is over.
func TestARecordThatCannotBeUsed(t *testing.T) {
	k, stranger := ownertest.New(t, "psk_1"), ownertest.New(t, "psk_9")
	dir := t.TempDir()
	path := filepath.Join(dir, file)
	r := open(t, dir)
	r.Apply(dep, proof(yes(t, k, 10), k.Public(t)))
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Apply("dep_other", proof(stranger.Yes(t, "dep_other", hub, 50), stranger.Public(t))) || covers(r) || !r.Unknown() {
		t.Fatal("another deployment is trusted")
	}
	if ended := r.Apply(dep, proof(yes(t, k, 10), k.Public(t))); ended || !covers(r) {
		t.Fatal("the yes does not count for its own deployment again")
	}
	for _, broken := range []string{"{", "null", `{"version":2,"deploymentId":"` + dep + `"}`, ""} {
		if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		if r.Apply(dep, proof(yes(t, stranger, 60), stranger.Public(t))); covers(r) || !r.Unknown() {
			t.Fatalf("%q: trusted afresh", broken)
		}
		if got, _ := os.ReadFile(path); string(got) != broken {
			t.Fatalf("%q was written over: %s", broken, got)
		}
	}
	if err := os.WriteFile(path, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	if r.Apply(dep, nil); !covers(r) {
		t.Fatal("the yes does not count once the record is whole again")
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, kept) {
		t.Fatalf("a record that did not change was written:\n%s\n%s", got, kept)
	}
	// A device that reaches the router at another host keeps the yes, and does not count it there.
	moved := Open(dir, "https://other.example.com", "", slog.New(slog.DiscardHandler))
	if moved.Apply(dep, proof(yes(t, k, 10), k.Public(t))); covers(moved) {
		t.Fatal("a yes for another host counts")
	}
	if r.Apply(dep, nil); !covers(r) {
		t.Fatal("the yes was gone for its own host")
	}
}

// A yes that cannot be kept does not count: a device that could not write its record would trust each contact as the
// first one.
func TestAYesThatCannotBeKeptDoesNotCount(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only folder")
	}
	k := ownertest.New(t, "psk_1")
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	r := open(t, dir)
	if r.Apply(dep, proof(yes(t, k, 10), k.Public(t))); covers(r) {
		t.Fatal("a yes counts that this device could not keep")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if r.Apply(dep, proof(yes(t, k, 10), k.Public(t))); !covers(r) {
		t.Fatal("the yes does not count once it can be kept")
	}
}

// Only an act on the device makes the next contact the first one again: a token set by hand (Reset), or a machine that is
// started with another token or enrollment code; not a restart with the same ones or with none.
func TestTrustedAfreshAfterAnActOnTheDevice(t *testing.T) {
	k, next := ownertest.New(t, "psk_1"), ownertest.New(t, "psk_2")
	start := func(dir, credential string) *Record { return Open(dir, hub, credential, slog.New(slog.DiscardHandler)) }
	trustsNext := func(r *Record) bool {
		r.Apply(dep, proof(yes(t, next, 5), next.Public(t)))
		return covers(r)
	}
	for _, tc := range []struct {
		first, second string
		fresh         bool
	}{{"code-1", "code-1", false}, {"code-1", "", false}, {"code-1", "code-2", true}, {"", "code-1", true}, {"", "", false}} {
		dir := t.TempDir()
		start(dir, tc.first).Apply(dep, proof(yes(t, k, 9), k.Public(t)))
		if got := trustsNext(start(dir, tc.second)); got != tc.fresh {
			t.Errorf("%q then %q: trusted afresh %v, want %v", tc.first, tc.second, got, tc.fresh)
		}
	}
	// The file goes while the device runs: `lunafold keychain set device-token` is another process.
	dir := t.TempDir()
	r := open(t, dir)
	r.Apply(dep, proof(yes(t, k, 9), k.Public(t)))
	if err := Reset(dir); err != nil {
		t.Fatal(err)
	}
	if !trustsNext(r) {
		t.Fatal("not trusted afresh after a reset")
	}
	if err := errors.Join(Reset(dir), Reset(dir)); err != nil {
		t.Fatalf("a reset with no record: %v", err)
	}
	if !r.Apply(dep, proof(nil, k.Public(t))) || covers(r) {
		t.Fatal("the yes of before the reset still counts")
	}
}
