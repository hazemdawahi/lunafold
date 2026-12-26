package owner

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
)

const joinAt = 1_797_431_435_000

var joinNow = time.UnixMilli(joinAt + 1000)

// joined is an answer for this computer with a yes that k gave, after edits changed the statement or the ceremony.
func joined(t *testing.T, k passkey, edit func(*contract.JoinStatement), edits ...func(*ceremony)) Join {
	t.Helper()
	j := Join{Passkeys: []contract.OwnerPasskey{k.Public(t)}, Host: "lunafold.example.com", RequestID: "jrq_1", Claim: "a-claim",
		Name: "MacBook-Air", Number: "482"}
	claim := sha256.Sum256([]byte(j.Claim))
	s := contract.JoinStatement{Lunafold: "join", V: 1, DeploymentID: dep, Host: j.Host, RequestID: j.RequestID,
		ClaimSha256: hex.EncodeToString(claim[:]), Name: j.Name, Number: j.Number, PasskeyID: k.ID, At: joinAt, Nonce: strings.Repeat("A", 43)}
	if edit != nil {
		edit(&s)
	}
	given := yes(t, k, joinAt, append([]func(*ceremony){func(c *ceremony) { c.Statement = s.Text() }}, edits...)...)
	j.Yes = contract.JoinYes(*given)
	return j
}

// sharedJoin is the example that every part shares, as the computer of the examples checks it.
func sharedJoin(t *testing.T) Join {
	t.Helper()
	read := func(name string, v any) {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", filepath.FromSlash(name)))
		if err == nil {
			err = json.Unmarshal(raw, v)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var wait contract.JoinWaitResponse
	var claim contract.JoinDeviceRequest
	var s contract.JoinStatement
	read("files-api/JoinWaitResponse.approved.json", &wait)
	read("files-api/JoinDeviceRequest.json", &claim)
	read("auth/JoinStatement.json", &s)
	return Join{Yes: *wait.Yes, Passkeys: wait.Passkeys, Host: s.Host, RequestID: s.RequestID, Claim: claim.Claim, Name: s.Name, Number: s.Number}
}

// The shared example is good, and with any one character of it changed it is not.
func TestTheSharedJoinWithOneCharacterChanged(t *testing.T) {
	good := sharedJoin(t)
	s, err := good.Check(joinNow)
	if err != nil || s.DeploymentID != dep {
		t.Fatalf("%+v %v", s, err)
	}
	for name, field := range map[string]func(*Join) *string{
		"statement":         func(j *Join) *string { return &j.Yes.Statement },
		"clientDataJSON":    func(j *Join) *string { return &j.Yes.ClientDataJSON },
		"authenticatorData": func(j *Join) *string { return &j.Yes.AuthenticatorData },
		"signature":         func(j *Join) *string { return &j.Yes.Signature },
		"passkeyId":         func(j *Join) *string { return &j.Passkeys[0].PasskeyID },
		"publicKey":         func(j *Join) *string { return &j.Passkeys[0].PublicKey },
		"host":              func(j *Join) *string { return &j.Host },
		"requestId":         func(j *Join) *string { return &j.RequestID },
		"claim":             func(j *Join) *string { return &j.Claim },
		"name":              func(j *Join) *string { return &j.Name },
		"number":            func(j *Join) *string { return &j.Number },
	} {
		text := *field(&good)
		for i := range text {
			to := byte('1')
			if text[i] == to {
				to = '2'
			}
			changed := text[:i] + string(to) + text[i+1:]
			// The last character of base64url can hold bits that stand for nothing.
			was, err1 := base64.RawURLEncoding.DecodeString(text)
			is, err2 := base64.RawURLEncoding.DecodeString(changed)
			if i == len(text)-1 && err1 == nil && err2 == nil && string(was) == string(is) {
				continue
			}
			j := good
			j.Passkeys = append([]contract.OwnerPasskey(nil), good.Passkeys...)
			*field(&j) = changed
			_, err := j.Check(joinNow)
			if err == nil {
				t.Errorf("%s: character %d changed to %c, and it counts", name, i, to)
			}
			if errors.Is(err, ErrWrongNumber) != (name == "number") {
				t.Errorf("%s: character %d: %v", name, i, err)
			}
		}
	}
}

// auth.md §4.7: every check fails alone, each with a signature that is right for what was signed. Only another number
// is ErrWrongNumber.
func TestEveryCheckOfAJoin(t *testing.T) {
	k, other := ownertest.New(t, "psk_owner"), ownertest.New(t, "psk_other")
	says := func(edit func(*contract.JoinStatement)) Join { return joined(t, k, edit) }
	touch := func(edit func(*ceremony)) Join { return joined(t, k, nil, edit) }
	written := func(old, new string) Join { // signed as it is written
		text := joined(t, k, nil).Yes.Statement
		if !strings.Contains(text, old) {
			t.Fatalf("no %s in %s", old, text)
		}
		return touch(func(c *ceremony) { c.Statement = strings.Replace(text, old, new, 1) })
	}
	with := func(edit func(*Join)) Join { j := joined(t, k, nil); edit(&j); return j }
	at := func(ms int64) Join { return says(func(s *contract.JoinStatement) { s.At = joinNow.UnixMilli() + ms }) }
	const ttl = contract.JoinRequestTtlMs
	for name, tc := range map[string]struct {
		j    Join
		want string // a part of the reason; "": it counts
	}{
		"as it should be":  {with(func(*Join) {}), ""},
		"ten minutes old":  {at(-ttl), ""},
		"older":            {at(-ttl - 1), "ten minutes"},
		"ten minutes on":   {at(ttl), ""},
		"further on":       {at(ttl + 1), "ten minutes"},
		"the router's day": {with(func(j *Join) { j.Now = joinAt + ttl }), ""},
		"another day":      {with(func(j *Join) { j.Now = joinAt + ttl + 1 }), "ten minutes"},

		"no deployment":     {says(func(s *contract.JoinStatement) { s.DeploymentID = "" }), "no deployment"},
		"another host":      {says(func(s *contract.JoinStatement) { s.Host = "evil.example.com" }), "another router"},
		"another request":   {says(func(s *contract.JoinStatement) { s.RequestID = "jrq_2" }), "another request"},
		"another claim":     {says(func(s *contract.JoinStatement) { s.ClaimSha256 = strings.Repeat("0", 64) }), "another claim"},
		"another name":      {says(func(s *contract.JoinStatement) { s.Name = "MacBook-Pro" }), "another name"},
		"another number":    {says(func(s *contract.JoinStatement) { s.Number = "483" }), ErrWrongNumber.Error()},
		"no number":         {says(func(s *contract.JoinStatement) { s.Number = "" }), ErrWrongNumber.Error()},
		"an owner-yes":      {written(`"join"`, `"owner-yes"`), "one form"},
		"another version":   {written(`"v":1`, `"v":2`), "one form"},
		"another key order": {written(`"name":"MacBook-Air","number":"482"`, `"number":"482","name":"MacBook-Air"`), "one form"},
		"a repeated key":    {written(`"number":"482"`, `"number":"483","number":"482"`), "one form"},
		"an unknown key":    {written(`"v":1`, `"v":1,"x":1`), "one form"},
		"a space":           {written(`"v":1`, `"v": 1`), "one form"},

		"a page elsewhere":          {touch(func(c *ceremony) { c.Origin = "https://evil.example.com" }), "not at this device's router"},
		"another site's passkey":    {touch(func(c *ceremony) { c.RPID = "example.com" }), "another site's"},
		"a registration":            {touch(func(c *ceremony) { c.Type = "webauthn.create" }), "not a sign-in"},
		"a plain sign-in":           {touch(func(c *ceremony) { c.Challenged = "a sign-in" }), "another statement"},
		"inside another site":       {touch(func(c *ceremony) { c.CrossOrigin = true }), "another site's page"},
		"the user was not there":    {touch(func(c *ceremony) { c.Flags = 0x04 }), "did not verify"},
		"the user was not verified": {touch(func(c *ceremony) { c.Flags = 0x01 }), "did not verify"},

		"a passkey not listed": {with(func(j *Join) { j.Passkeys = []contract.OwnerPasskey{other.Public(t)} }), errUnknownPasskey.Error()},
		"no passkeys":          {with(func(j *Join) { j.Passkeys = nil }), errUnknownPasskey.Error()},
		"a key that did not sign": {with(func(j *Join) {
			j.Passkeys = []contract.OwnerPasskey{passkey{ID: k.ID, Key: other.Key}.Public(t)}
		}), "not the passkey's"},

		"two digits":   {with(func(j *Join) { j.Number = "48" }), "three digits"},
		"four digits":  {with(func(j *Join) { j.Number = "4820" }), "three digits"},
		"a letter":     {with(func(j *Join) { j.Number = "4a2" }), "three digits"},
		"other digits": {with(func(j *Join) { j.Number = "٤" + "2" }), "three digits"}, // three bytes
	} {
		_, err := tc.j.Check(joinNow)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
		if errors.Is(err, ErrWrongNumber) != (tc.want == ErrWrongNumber.Error()) {
			t.Errorf("%s: %v is or is not ErrWrongNumber", name, err)
		}
	}
	// A wrong number is told only when the yes is the owner's.
	j := joined(t, passkey{ID: k.ID, Key: other.Key}, func(s *contract.JoinStatement) { s.Number = "483" })
	j.Passkeys = []contract.OwnerPasskey{k.Public(t)}
	if _, err := j.Check(joinNow); err == nil || errors.Is(err, ErrWrongNumber) {
		t.Errorf("a forged yes with another number: %v", err)
	}
}

// A statement of version 2 names the key that the owner's other computers seal for: it counts only for the computer that has
// the private half, and no reason shows that. One of version 1 names none and stays good.
func TestAJoinThatNamesASealKey(t *testing.T) {
	k := ownertest.New(t, "psk_owner")
	private, public, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	otherPrivate, _, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	shown := func(number string) string { // as the request had it
		sum := sha256.Sum256([]byte(contract.JoinNumberText("a-claim", number)))
		return hex.EncodeToString(sum[:])
	}
	named := func(s *contract.JoinStatement) { s.V, s.SealKey, s.NumberSha256 = 2, public, shown("482") }
	for name, tc := range map[string]struct {
		edit    func(*contract.JoinStatement)
		private string
		want    string
	}{
		"its own":                     {named, private, ""},
		"another computer's":          {named, otherPrivate, "another seal key"},
		"without one here":            {named, "", "another seal key"},
		"no key at all":               {named, "x", "is none"},
		"version 1":                   {nil, "", ""},
		"version 1 from an older hub": {nil, private, ""},
		"with another number":         {func(s *contract.JoinStatement) { named(s); s.Number = "483" }, private, ErrWrongNumber.Error()},
		"both wrong":                  {func(s *contract.JoinStatement) { named(s); s.Number = "483" }, otherPrivate, "another seal key"},
		"another computer's number":   {func(s *contract.JoinStatement) { named(s); s.NumberSha256 = shown("483") }, private, "another number"},
	} {
		j := joined(t, k, tc.edit)
		j.SealPrivate = tc.private
		_, err := j.Check(joinNow)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
		if err != nil && (strings.Contains(err.Error(), private) || strings.Contains(err.Error(), otherPrivate)) {
			t.Errorf("%s: the reason shows a private key", name)
		}
	}
}

// The three kinds of key that a passkey can have (auth.md §2). A key of another curve is none of them.
func TestAJoinWithEachKindOfKey(t *testing.T) {
	es, err1 := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	_, ed, err2 := ed25519.GenerateKey(rand.Reader)
	rs, err3 := rsa.GenerateKey(rand.Reader, 2048)
	p384, err4 := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		t.Fatal(err)
	}
	for name, k := range map[string]passkey{"ES256": {ID: "psk_1", Key: es}, "EdDSA": {ID: "psk_1", Key: ed}, "RS256": {ID: "psk_1", Key: rs},
		"P-384": {ID: "psk_1", Key: p384}} {
		j := joined(t, k, nil)
		if _, err := j.Check(joinNow); (err == nil) != (name != "P-384") {
			t.Errorf("%s: %v", name, err)
		}
		sig, err := base64.RawURLEncoding.DecodeString(j.Yes.Signature)
		if err != nil {
			t.Fatal(err)
		}
		sig[len(sig)-1] ^= 1
		j.Yes.Signature = base64.RawURLEncoding.EncodeToString(sig)
		if _, err := j.Check(joinNow); err == nil {
			t.Errorf("%s: another signature counts", name)
		}
	}
}

// What the check cannot stop (auth.md §4.5, §4.7): this computer takes the list from the router, so one that lies from
// the start and lists a passkey of its own is believed, once the owner typed the number on its page. Without the number
// it is not. After such a join the owner's real passkey is a stranger here, so his yes to the modes does not count.
func TestARouterThatListsItsOwnPasskey(t *testing.T) {
	rogue, owner := ownertest.New(t, "psk_1"), ownertest.New(t, "psk_1")
	if _, err := joined(t, rogue, func(s *contract.JoinStatement) { s.Number = "000" }).Check(joinNow); !errors.Is(err, ErrWrongNumber) {
		t.Fatalf("without the number: %v", err)
	}
	j := joined(t, rogue, nil)
	s, err := j.Check(joinNow)
	if err != nil {
		t.Fatalf("the limit moved, so auth.md §4.5 and D-722 are wrong now: %v", err)
	}
	dir := t.TempDir()
	if err := KeepJoined(dir, s.DeploymentID, j.Passkeys); err != nil {
		t.Fatal(err)
	}
	r := open(t, dir)
	if r.Apply(dep, proof(yes(t, owner, 10), owner.Public(t))); covers(r) {
		t.Fatal("a key that came later counts")
	}
}

// The passkeys of the join are what a first contact would keep: the owner's yes counts with them, no other key does,
// and a record that is there is left alone, also one that cannot be read.
func TestTheJoinIsTheFirstContact(t *testing.T) {
	k, later := ownertest.New(t, "psk_1"), ownertest.New(t, "psk_2")
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, file)
	if err := KeepJoined(dir, dep, []contract.OwnerPasskey{k.Public(t)}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	r := open(t, dir)
	if r.Apply(dep, proof(yes(t, later, 10), k.Public(t), later.Public(t))); covers(r) || !r.Unknown() {
		t.Fatal("a passkey that was not on the join's list counts")
	}
	if r.Apply(dep, proof(yes(t, k, 11), k.Public(t), later.Public(t))); !covers(r) {
		t.Fatal("the owner's yes does not count")
	}
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := KeepJoined(dir, "dep_other", []contract.OwnerPasskey{later.Public(t)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(kept) {
		t.Fatalf("a record was written over: %s", got)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := KeepJoined(dir, dep, []contract.OwnerPasskey{k.Public(t)}); err == nil {
		t.Fatal("a record that cannot be read is no error")
	}
	if got, _ := os.ReadFile(path); string(got) != "{" {
		t.Fatalf("a record that cannot be read was written over: %s", got)
	}
}
