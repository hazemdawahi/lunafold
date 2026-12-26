package contract

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/hpke"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// SealVectors is examples/values/SealVectors.json: what Go sealed and what a browser sealed, each with its key.
type SealVectors struct {
	Vectors []SealVector `json:"vectors"`
}

type SealVector struct {
	Name       string      `json:"name"`
	SealedBy   string      `json:"sealedBy"` // go | browser
	Context    SealContext `json:"context"`
	Info       string      `json:"info"`
	PrivateKey string      `json:"privateKey"`
	PublicKey  string      `json:"publicKey"`
	Value      string      `json:"value"`
	Sealed     string      `json:"sealed"`
}

func sealVectors(t *testing.T) []SealVector {
	t.Helper()
	var v SealVectors
	readJSON(t, filepath.Join(contractsDir, "examples", "values", "SealVectors.json"), &v)
	return v.Vectors
}

// Both halves of the format: Go opens what it sealed itself and what the browser sealed (values.md §2.1).
func TestSealVectors(t *testing.T) {
	by := map[string]bool{}
	for _, v := range sealVectors(t) {
		by[v.SealedBy] = true
		if info, err := v.Context.Info(); err != nil || sealText.EncodeToString(info) != v.Info {
			t.Errorf("%s: info %q %v", v.Name, info, err)
		}
		if pub, err := SealPublicKey(v.PrivateKey); err != nil || pub != v.PublicKey {
			t.Errorf("%s: public key %s %v", v.Name, pub, err)
		}
		if got, err := OpenSealed(v.PrivateKey, v.Context, v.Sealed); err != nil || string(got) != v.Value {
			t.Errorf("%s: opened %q %v", v.Name, got, err)
		}
	}
	if !by["go"] || !by["browser"] {
		t.Errorf("sealed by %v, want one of go and one of browser", by)
	}
}

// Each part of the context, the key and every region of the bytes: changed, nothing opens (values.md §2.2).
func TestSealedOpensOnlyAsSealed(t *testing.T) {
	v := sealVectors(t)[0]
	for part, change := range map[string]func(*SealContext){
		"kind":         func(c *SealContext) { c.Kind = "agent" },
		"deploymentId": func(c *SealContext) { c.DeploymentID += "x" },
		"to":           func(c *SealContext) { c.To += "x" },
		"spaceId":      func(c *SealContext) { c.SpaceID += "x" },
		"root":         func(c *SealContext) { c.Root = "other" },
		"name":         func(c *SealContext) { c.Name = ".env.local" },
		"version":      func(c *SealContext) { c.Version++ },
		"a border":     func(c *SealContext) { c.Root, c.Name = "", "shop/.env" },
	} {
		c := v.Context
		change(&c)
		if got, err := OpenSealed(v.PrivateKey, c, v.Sealed); err != ErrNotOpened {
			t.Errorf("another %s: %q %v", part, got, err)
		}
	}
	if n := reflect.TypeFor[SealContext]().NumField(); n != 7 {
		t.Errorf("SealContext has %d fields: put a new one into Info and into this table", n)
	}
	other, _, err := NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenSealed(other, v.Context, v.Sealed); err != ErrNotOpened {
		t.Errorf("another key: %q %v", got, err)
	}
	raw, err := sealText.DecodeString(v.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 1, encSize - 1, encSize, len(raw) - 17, len(raw) - 1} {
		b := bytes.Clone(raw)
		b[i] ^= 1
		if got, err := OpenSealed(v.PrivateKey, v.Context, sealText.EncodeToString(b)); err != ErrNotOpened {
			t.Errorf("byte %d changed: %q %v", i, got, err)
		}
	}
	for _, n := range []int{0, encSize - 1, encSize, len(raw) - 1} {
		if got, err := OpenSealed(v.PrivateKey, v.Context, sealText.EncodeToString(raw[:n])); err != ErrNotOpened {
			t.Errorf("cut to %d bytes: %q %v", n, got, err)
		}
	}
	// The same bytes, spelled another way (values.md §2.1): something after them, and loose bits in the last letter.
	loose := v.Sealed[:len(v.Sealed)-1] + string(v.Sealed[len(v.Sealed)-1]+1)
	if b, err := base64.RawURLEncoding.DecodeString(loose); err != nil || !bytes.Equal(b, raw) {
		t.Fatalf("the last letter of this vector has no loose bits: %v", err)
	}
	for _, text := range []string{v.Sealed + "\n", v.Sealed[:9] + "\r" + v.Sealed[9:], v.Sealed + "=", v.Sealed + " ", loose} {
		if got, err := OpenSealed(v.PrivateKey, v.Context, text); err != ErrNotOpened {
			t.Errorf("another spelling, ending in %q: %q %v", text[len(text)-3:], got, err)
		}
	}
}

func TestSealRoundTrip(t *testing.T) {
	private, public, err := NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	c := EnvSealContext("dep_a", "dev_b", ValuesFileRef{ValuesProject{"spc_c", ""}, ".env"}, 3)
	for size, padded := range map[int]int{0: 256, 1: 256, 255: 256, 256: 512, ValueFileMaxBytes: ValueFileMaxBytes + 256} {
		value := bytes.Repeat([]byte{0x80, 0}, size/2+1)[:size] // bytes that look like padding
		sealed, err := Seal(public, c, value)
		if err != nil {
			t.Fatal(err)
		}
		if raw, _ := sealText.DecodeString(sealed); len(raw) != encSize+padded+16 {
			t.Errorf("%d bytes: sealed %d, want %d", size, len(raw), encSize+padded+16)
		}
		if got, err := OpenSealed(private, c, sealed); err != nil || !bytes.Equal(got, value) {
			t.Errorf("%d bytes: got %d %v", size, len(got), err)
		}
	}
	a, _ := Seal(public, c, nil)
	if b, _ := Seal(public, c, nil); a == b {
		t.Error("the same value sealed twice gives the same bytes")
	}
	info, err := c.Info()
	if err != nil {
		t.Fatal(err)
	}
	k, err := sealPrivate(private)
	if err != nil {
		t.Fatal(err)
	}
	for held, want := range map[string]error{"A\x80\x00": nil, "": ErrNotOpened, "\x00\x00": ErrNotOpened, "A": ErrNotOpened, "A\x00": ErrNotOpened, "\x80A": ErrNotOpened} {
		sealed, err := hpke.Seal(k.PublicKey(), hpke.HKDFSHA256(), hpke.AES256GCM(), info, []byte(held))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := OpenSealed(private, c, sealText.EncodeToString(sealed)); err != want || err == nil && string(got) != "A" {
			t.Errorf("sealed as %q, without a padding or with one: %q %v", held, got, err)
		}
	}
	c.Root = "a\x00b"
	if _, err := Seal(public, c, nil); err == nil {
		t.Error("a NUL in the context was sealed")
	}
	c.Root = ""
	for _, key := range []string{"", public + "\n", public + "=", private} {
		if _, err := Seal(key, c, nil); err == nil {
			t.Errorf("sealed for the key %q", key)
		}
	}
	for _, key := range []string{public, private + "\n", private + "!"} {
		if _, err := SealPublicKey(key); err == nil || strings.Contains(err.Error(), key[:9]) {
			t.Errorf("a damaged private key: %v (the error must not repeat it)", err)
		}
	}
}

// yesPublicKey is the passkey of examples/values/ValuesYes.json (SPKI, base64url); contracts/ts/test/values.test.ts has it too.
const yesPublicKey = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEw73ApFMdMCfcxELivpKzzJ-ot6-ThAh0TvckIQ7OwAVLMt2Fq4sVt7vmEQwmUS8bh3lEO8fdSBVZOXYVRR-nBg"

// The example is a yes that a passkey really signed: the challenge is the SHA-256 of the statement's bytes.
func TestValuesYesIsSigned(t *testing.T) {
	var yes ValuesYes
	readJSON(t, filepath.Join(contractsDir, "examples", "values", "ValuesYes.json"), &yes)
	unb64 := func(s string) []byte {
		b, err := sealText.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var client struct{ Type, Challenge string }
	clientData := unb64(yes.ClientDataJSON)
	hash := sha256.Sum256([]byte(yes.Statement))
	if err := json.Unmarshal(clientData, &client); err != nil || client.Type != "webauthn.get" || client.Challenge != sealText.EncodeToString(hash[:]) {
		t.Errorf("clientDataJSON %s %v", clientData, err)
	}
	key, err := x509.ParsePKIXPublicKey(unb64(yesPublicKey))
	if err != nil {
		t.Fatal(err)
	}
	clientHash := sha256.Sum256(clientData)
	signed := sha256.Sum256(append(unb64(yes.AuthenticatorData), clientHash[:]...))
	if !ecdsa.VerifyASN1(key.(*ecdsa.PublicKey), signed[:], unb64(yes.Signature)) {
		t.Error("the signature does not verify")
	}
}

func TestValuesYesStatement(t *testing.T) {
	var yes ValuesYes
	var want ValuesYesStatement
	readJSON(t, filepath.Join(contractsDir, "examples", "values", "ValuesYes.json"), &yes)
	readJSON(t, filepath.Join(contractsDir, "examples", "values", "ValuesYesStatement.json"), &want)
	got, err := ParseValuesYesStatement(yes.Statement)
	if err != nil || !reflect.DeepEqual(got, want) || got.Text() != yes.Statement {
		t.Fatalf("parsed %+v %v", got, err)
	}
	// The one form: keys sorted, U+2028 escaped, no HTML escapes. contracts/ts/test/values.test.ts has the same text.
	odd := ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: "d", PasskeyID: "p", Project: &ValuesProject{"s", "a\u2028<&>\"é"},
		Keys: []YesKey{{"dev_2", "k2"}, {"dev_1", "k1"}}, At: 5, Nonce: "n"}
	if text := `{"lunafold":"values-yes","v":1,"deploymentId":"d","passkeyId":"p","project":{"spaceId":"s","root":"a\u2028<&>\"é"},"deviceId":null,"keys":[{"deviceId":"dev_1","sealKey":"k1"},{"deviceId":"dev_2","sealKey":"k2"}],"at":5,"nonce":"n"}`; odd.Text() != text {
		t.Errorf("text %s", odd.Text())
	}
	for name, text := range map[string]string{
		"another kind":      strings.Replace(yes.Statement, "values-yes", "owner-yes", 1),
		"another version":   strings.Replace(yes.Statement, `"v":1`, `"v":2`, 1),
		"a space":           strings.Replace(yes.Statement, `"v":1`, `"v": 1`, 1),
		"another case":      strings.Replace(yes.Statement, `"deviceId":"dev_01m3f0e8y8fyaaajtar921sh8d","keys"`, `"deviceid":"dev_01m3f0e8y8fyaaajtar921sh8d","keys"`, 1),
		"a key twice":       strings.Replace(yes.Statement, `"at":`, `"deviceId":null,"at":`, 1),
		"an unknown key":    strings.Replace(yes.Statement, `"at":`, `"until":1,"at":`, 1),
		"text after":        yes.Statement + " ",
		"a number for text": strings.Replace(odd.Text(), `"nonce":"n"`, `"nonce":7`, 1),
		"a list for one":    strings.Replace(odd.Text(), `"deviceId":null`, `"deviceId":["dev_1"]`, 1),
		"text for a number": strings.Replace(odd.Text(), `"at":5`, `"at":"5"`, 1),
		"a fraction":        strings.Replace(odd.Text(), `"at":5`, `"at":5.5`, 1),
		"a null in a place": strings.Replace(odd.Text(), `"spaceId":"s"`, `"spaceId":null`, 1),
		"no list of keys":   strings.Replace(odd.Text(), `[{"deviceId":"dev_1","sealKey":"k1"},{"deviceId":"dev_2","sealKey":"k2"}]`, "null", 1),
		"keys not in order": strings.Replace(odd.Text(), `[{"deviceId":"dev_1","sealKey":"k1"},{"deviceId":"dev_2","sealKey":"k2"}]`, `[{"deviceId":"dev_2","sealKey":"k2"},{"deviceId":"dev_1","sealKey":"k1"}]`, 1),
		"nothing":           "",
	} {
		if text == yes.Statement || text == odd.Text() {
			t.Fatalf("%s: the case changes nothing", name)
		}
		if s, err := ParseValuesYesStatement(text); err == nil {
			t.Errorf("%s: taken as %+v", name, s)
		}
	}
}

// The same cases run in contracts/ts/test/values.test.ts.
func TestValuesYesCovers(t *testing.T) {
	shop, blog, one := ValuesProject{"spc_1", "shop"}, ValuesProject{"spc_1", "blog"}, "dev_1"
	keys := []YesKey{{"dev_1", "k1"}, {"dev_2", "k2"}}
	for _, c := range []struct {
		name    string
		project *ValuesProject
		device  *string
		ask     ValuesProject
		to, key string
		want    bool
	}{
		{"this project on this machine", &shop, &one, shop, "dev_1", "k1", true},
		{"another project", &shop, &one, blog, "dev_1", "k1", false},
		{"the same folder in another space", &shop, &one, ValuesProject{"spc_2", "shop"}, "dev_1", "k1", false},
		{"a folder below", &shop, &one, ValuesProject{"spc_1", "shop/api"}, "dev_1", "k1", false},
		{"another machine", &shop, &one, shop, "dev_2", "k2", false},
		{"the machine with a new key", &shop, &one, shop, "dev_1", "k2", false},
		{"every project on this machine", nil, &one, blog, "dev_1", "k1", true},
		{"every project, the machine with a new key", nil, &one, blog, "dev_1", "k2", false},
		{"this project on every machine", &shop, nil, shop, "dev_9", "k9", true},
		{"another project on every machine", &shop, nil, blog, "dev_1", "k1", false},
		{"every project on every machine", nil, nil, blog, "dev_9", "k9", true},
	} {
		s := ValuesYesStatement{Project: c.project, DeviceID: c.device, Keys: keys}
		if got := s.Covers(c.ask, c.to, c.key); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// The same cases run in contracts/ts/test/values.test.ts, there also against the schema's patterns.
func TestValuesNames(t *testing.T) {
	for p, want := range map[string]bool{
		".env": true, "apps/web/.env": true, ".env.local": true, ".env.production.local": true, "apps/api/.dev.vars": true, ".env.example.local": true,
		".env.example": false, "a/.env.sample": false, ".env.template": false, ".env.": false, ".envrc": false, "env": false, "a.env": false,
		".ENV": false, ".env/config": false, ".dev.vars.example": false, "": false,
		".env.Example": false, "a/.env.SAMPLE": false, ".env.Template": false, ".env.Local": true, ".env.EXAMPLES": true,
	} {
		if got := IsValuesFile(p); got != want {
			t.Errorf("IsValuesFile(%q) = %v", p, got)
		}
		if want && !IsNeverSynced(p) {
			t.Errorf("%q is an environment file and would also go through the file sync", p)
		}
	}
	for n, want := range map[string]bool{
		"DATABASE_URL": true, "_": true, "a1": true, strings.Repeat("A", ValueNameMaxChars): true,
		"": false, "1A": false, "A-B": false, "A.B": false, "A B": false, "A=1": false, "É": false, "A\n": false, strings.Repeat("A", ValueNameMaxChars+1): false,
	} {
		if got := IsValueName(n); got != want {
			t.Errorf("IsValueName(%q) = %v", n, got)
		}
	}
}

// values.md §10.2, §11.2, §11.3: the example files are one story, signed by one passkey. The same files are read in
// contracts/ts/test/values.test.ts.
func TestTheYesForAComputerAndTheOwnersKey(t *testing.T) {
	example := func(name string, v any) { readJSON(t, filepath.Join(contractsDir, "examples", name), v) }
	var view ValuesView
	var join JoinStatement
	var wait JoinWaitResponse
	var ofComputer ValuesYesStatement
	example("values/ValuesView.computers.json", &view)
	example("auth/JoinStatement.with-key.json", &join)
	example("files-api/JoinWaitResponse.with-key.json", &wait)
	example("values/ValuesYesStatement.computer.json", &ofComputer)
	fresh, owner := view.Computers[1], view.OwnerKeys[0]

	// The join, version 2: one written form, and never a key in version 1 or none in version 2.
	text := fresh.Yes.Statement
	if got, err := ParseJoinStatement(text); err != nil || got != join || got.Text() != text || got.V != 2 || got.SealKey != *fresh.SealKey {
		t.Fatalf("parsed %+v %v", got, err)
	}
	keyPart, numberPart := `"sealKey":"`+join.SealKey+`",`, `"numberSha256":"`+join.NumberSha256+`",`
	for name, bad := range map[string]string{
		"a key in version 1":     strings.Replace(text, `"v":2`, `"v":1`, 1),
		"no key in version 2":    strings.Replace(text, keyPart, "", 1),
		"no hash of the number":  strings.Replace(text, numberPart, "", 1),
		"half a hash":            strings.Replace(text, join.NumberSha256, join.NumberSha256[:32], 1),
		"the hash in version 1":  strings.Replace(strings.Replace(text, keyPart, "", 1), `"v":2`, `"v":1`, 1),
		"an empty key":           strings.Replace(text, keyPart, `"sealKey":"",`, 1),
		"a key that is none":     strings.Replace(text, join.SealKey, join.SealKey[:86], 1),
		"the key somewhere else": strings.Replace(strings.Replace(text, keyPart, "", 1), `"at":`, keyPart+`"at":`, 1),
		"version 3":              strings.Replace(text, `"v":2`, `"v":3`, 1),
	} {
		if bad == text {
			t.Fatalf("%s: the case changes nothing", name)
		}
		if s, err := ParseJoinStatement(bad); err == nil {
			t.Errorf("%s: taken as %+v", name, s)
		}
	}

	// Whose key a yes names.
	var v1 JoinStatement
	example("auth/JoinStatement.json", &v1)
	change := func(f func(*ValuesYesStatement)) string {
		s := ofComputer
		f(&s)
		return s.Text()
	}
	one, machine := *ofComputer.DeviceID, "dev_01m3f0e8y8fyaaajtar921sh8d"
	other := join
	other.Number = "483"
	for _, c := range []struct{ name, statement, to, want string }{
		{"the join", text, fresh.DeviceID, join.SealKey},
		{"the join, for a device that did not come of it", text, one, ""},
		{"a join where he typed the number of another computer", other.Text(), fresh.DeviceID, ""},
		{"a yes for this computer", ofComputer.Text(), one, ofComputer.Keys[0].SealKey},
		{"a join of version 1", v1.Text(), JoinedDeviceID(v1.RequestID), ""},
		{"a yes for another computer", ofComputer.Text(), fresh.DeviceID, ""},
		{"a yes for one project", change(func(s *ValuesYesStatement) { s.Project = &ValuesProject{"spc_1", "shop"} }), one, ""},
		{"a yes for every machine", change(func(s *ValuesYesStatement) { s.DeviceID = nil }), one, ""},
		{"a yes with a second key", change(func(s *ValuesYesStatement) { s.Keys = append(s.Keys[:1:1], YesKey{machine, join.SealKey}) }), one, ""},
		{"a yes with another device's key", change(func(s *ValuesYesStatement) { s.Keys = []YesKey{{machine, join.SealKey}} }), one, ""},
		{"a yes without a key", change(func(s *ValuesYesStatement) { s.Keys = []YesKey{} }), one, ""},
		{"the statement of an owner's key", OwnerKeyStatement{"owner-key", 1, "d", "p", 5, "n"}.Text(), one, ""},
		{"nothing", "", one, ""},
	} {
		got, passkey, err := ComputerYesKey(ComputerYes{ValuesYes{Statement: c.statement}, fresh.Yes.Claim}, c.to)
		if got != c.want || (err == nil) != (c.want != "") || (err == nil && passkey != join.PasskeyID) {
			t.Errorf("%s: %q by %q, %v", c.name, got, passkey, err)
		}
	}
	for name, claim := range map[string]string{"no claim": "", "the claim of another request": strings.Repeat("A", len(fresh.Yes.Claim))} {
		if key, _, err := ComputerYesKey(ComputerYes{ValuesYes{Statement: text}, claim}, fresh.DeviceID); err == nil {
			t.Errorf("a join with %s names %s", name, key)
		}
	}

	// The owner's key: named by the nonce of any statement that this passkey signed.
	if !owner.Named() {
		t.Error("the nonce of the example does not name its key")
	}
	for name, f := range map[string]func(*OwnerKey){
		"another key":     func(k *OwnerKey) { k.SealKey = join.SealKey },
		"another mix":     func(k *OwnerKey) { k.Mix = strings.Repeat("A", 43) },
		"another passkey": func(k *OwnerKey) { k.PasskeyID = "psk_01m7674jy84czdz9ccgj27e4q9" },
		"no statement":    func(k *OwnerKey) { k.Statement = "" },
		"a random nonce":  func(k *OwnerKey) { k.Statement = v1.Text() },
	} {
		k := owner
		if f(&k); k.Named() {
			t.Errorf("%s: named", name)
		}
	}
	var stepUp OwnerKeyStatement
	var options LoginOptionsResponse
	example("values/OwnerKeyStatement.json", &stepUp)
	example("files-api/LoginOptionsResponse.owner-key.json", &options)
	k := OwnerKey{PasskeyID: stepUp.PasskeyID, SealKey: owner.SealKey, Mix: options.OwnerKey.Mix, Statement: stepUp.Text()}
	if options.Statement != k.Statement || !k.Named() {
		t.Errorf("a step-up does not name the key: %+v", options)
	}
	for name, bad := range map[string]string{
		"another kind":    strings.Replace(k.Statement, "owner-key", "owner-yes", 1),
		"another version": strings.Replace(k.Statement, `"v":1`, `"v":2`, 1),
		"an unknown key":  strings.Replace(k.Statement, `"at":`, `"x":1,"at":`, 1),
		"text after":      k.Statement + " ",
	} {
		if s, err := ParseOwnerKeyStatement(bad); err == nil {
			t.Errorf("%s: taken as %+v", name, s)
		}
	}

	// The signature under both is the passkey's.
	unb64 := func(s string) []byte {
		b, err := sealText.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	public, err := x509.ParsePKIXPublicKey(unb64(wait.Passkeys[0].PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	clientHash := sha256.Sum256(unb64(fresh.Yes.ClientDataJSON))
	signed := sha256.Sum256(append(unb64(fresh.Yes.AuthenticatorData), clientHash[:]...))
	if !ecdsa.VerifyASN1(public.(*ecdsa.PublicKey), signed[:], unb64(fresh.Yes.Signature)) || owner.Signature != fresh.Yes.Signature || wait.Yes.Signature != fresh.Yes.Signature {
		t.Error("the signature does not verify")
	}
}
