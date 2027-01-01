package yes

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// site is the page as a browser has it: the address that the program opened.
type site struct {
	t       *testing.T
	address chan string
	base    string
	gone    atomic.Bool
}

func (s *site) open(_ context.Context, address string) (func(), error) {
	s.address <- address
	return func() { s.gone.Store(true) }, nil
}

func (s *site) origin() string { return s.base[:strings.LastIndex(s.base, "/")] }

func (s *site) wait() {
	s.t.Helper()
	select {
	case s.base = <-s.address:
	case <-time.After(30 * time.Second):
		s.t.Fatal("no page opened")
	}
}

// call is one request; change can make it one that no page of ours sends.
func (s *site) call(method, route string, body any, change func(*http.Request)) (int, http.Header, []byte) {
	s.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		s.t.Fatal(err)
	}
	r, err := http.NewRequestWithContext(s.t.Context(), method, s.base+route, bytes.NewReader(raw))
	if err != nil {
		s.t.Fatal(err)
	}
	if method == http.MethodPost {
		r.Header.Set("Origin", s.origin())
	}
	if change != nil {
		change(r)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return 0, nil, nil
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, got
}

func (s *site) next() (q wireQuestion) {
	s.t.Helper()
	status, _, raw := s.call(http.MethodGet, "/next", nil, nil)
	if status == http.StatusNoContent {
		return q
	}
	if status != http.StatusOK || json.Unmarshal(raw, &q) != nil {
		s.t.Fatalf("next: %d %s", status, raw)
	}
	return q
}

func (s *site) options(q wireQuestion, do string) (o struct{ Challenge string }) {
	s.t.Helper()
	status, _, raw := s.call(http.MethodPost, "/press", answer{ID: q.ID, Do: do}, nil)
	var r struct{ Options *struct{ Challenge string } }
	if status != http.StatusOK || json.Unmarshal(raw, &r) != nil || r.Options == nil {
		s.t.Fatalf("press: %d %s", status, raw)
	}
	return *r.Options
}

func (s *site) answer(a answer) (int, string) {
	s.t.Helper()
	status, _, raw := s.call(http.MethodPost, "/answer", a, nil)
	var r struct{ Said string }
	_ = json.Unmarshal(raw, &r)
	return status, r.Said
}

func pageAsker(t *testing.T, dir string, b Book, aaguids ...string) (*Asker, *site) {
	s := &site{t: t, address: make(chan string, 4)}
	a := Open(Config{Dir: dir, Book: b, GOOS: "darwin", Getenv: env(), TTY: noTTY, Clicked: true, Browser: s.open, aaguids: aaguids})
	t.Cleanup(a.Close)
	return a, s
}

func TestThePageAnswersOnlyItsOwn(t *testing.T) {
	dir := t.TempDir()
	key := password(t, dir)
	b := newBook(&key)
	a, s := pageAsker(t, dir, b)
	text := b.next(t, withoutPC)
	c := asks(t, a, t.Context(), Question{Purpose: contract.PurposeList, Texts: []string{text}})
	s.wait()
	q := s.next()
	good := answer{ID: q.ID, Do: "0", Password: testPassword}

	secret := s.base[strings.LastIndex(s.base, "/"):]
	if raw, err := b64.DecodeString(secret[1:]); err != nil || len(raw) != 32 {
		t.Fatalf("the secret: %d bytes, %v", len(raw), err)
	}
	port := s.origin()[strings.LastIndex(s.origin(), ":")+1:]
	for name, change := range map[string]func(*http.Request){
		"another host":            func(r *http.Request) { r.Host = "evil.example:" + port },
		"an address for the host": func(r *http.Request) { r.Host = "127.0.0.1:" + port },
		"no port":                 func(r *http.Request) { r.Host = "localhost" },
		"no origin":               func(r *http.Request) { r.Header.Del("Origin") },
		"origin null":             func(r *http.Request) { r.Header.Set("Origin", "null") },
		"another site":            func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"another port":            func(r *http.Request) { r.Header.Set("Origin", "http://localhost:1") },
		"the address as origin":   func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:"+port) },
		"no secret":               func(r *http.Request) { r.URL.Path = "/answer" },
		"another secret":          func(r *http.Request) { r.URL.Path = "/" + random() + "/answer" },
		"a part of the secret":    func(r *http.Request) { r.URL.Path = secret[:20] + "/answer" },
		"another method":          func(r *http.Request) { r.Method = http.MethodPut },
		"a get":                   func(r *http.Request) { r.Method = http.MethodGet },
	} {
		if status, _, body := s.call(http.MethodPost, "/answer", good, change); status != http.StatusNotFound || len(body) > 0 {
			t.Errorf("%s: %d %q", name, status, body)
		}
	}
	for name, change := range map[string]func(*http.Request){
		"another host":   func(r *http.Request) { r.Host = "evil.example:" + port },
		"another secret": func(r *http.Request) { r.URL.Path = "/" + random() + "/next" },
	} {
		if status, _, body := s.call(http.MethodGet, "/next", nil, change); status != http.StatusNotFound || len(body) > 0 {
			t.Errorf("reading, %s: %d %q", name, status, body)
		}
	}
	select {
	case g := <-c:
		t.Fatalf("one of them said yes: %+v", g)
	default:
	}

	_, h, html := s.call(http.MethodGet, "", nil, nil)
	// The page knows each answer of this program by it. No request has it, so whoever gets the port later cannot learn it there.
	proof := h.Get("Lunafold-Page")
	if raw, err := b64.DecodeString(proof); err != nil || len(raw) != 32 || proof == secret[1:] || !strings.Contains(string(html), `const proof = "`+proof+`";`) {
		t.Fatalf("the proof: %q %v", proof, err)
	}
	for _, c := range [][2]string{{http.MethodGet, "/next"}, {http.MethodPost, "/press"}, {http.MethodPost, "/answer"}, {http.MethodGet, "/nothing"}} {
		if status, h, _ := s.call(c[0], c[1], answer{ID: "of before"}, nil); h.Get("Lunafold-Page") != proof {
			t.Errorf("%s %s (%d) has no proof", c[0], c[1], status)
		}
	}
	if _, h, _ := s.call(http.MethodGet, "/next", nil, func(r *http.Request) { r.URL.Path = "/" + random() + "/next" }); h.Get("Lunafold-Page") != "" {
		t.Error("whoever does not know the address gets the proof")
	}
	csp := h.Get("Content-Security-Policy")
	nonce := csp[strings.Index(csp, "nonce-")+6:]
	nonce = nonce[:strings.Index(nonce, "'")]
	if !strings.HasPrefix(csp, "default-src 'none'; ") || !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "form-action 'none'") ||
		h.Get("Referrer-Policy") != "no-referrer" || h.Get("Cache-Control") != "no-store" || h.Get("X-Content-Type-Options") != "nosniff" ||
		h.Get("Cross-Origin-Opener-Policy") != "same-origin" || strings.Count(string(html), nonce) != 2 || strings.Contains(string(html), "{{") {
		t.Fatalf("%v", h)
	}
	if _, h2, _ := s.call(http.MethodGet, "", nil, nil); h2.Get("Content-Security-Policy") == csp {
		t.Fatal("the same nonce twice")
	}

	// It listens on this computer alone.
	addrs, _ := net.InterfaceAddrs()
	for _, ad := range addrs {
		ip, _, _ := net.ParseCIDR(ad.String())
		if ip == nil || ip.IsLoopback() || ip.To4() == nil {
			continue
		}
		if conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), port), time.Second); err == nil {
			conn.Close()
			t.Errorf("it answers at %s", ip)
		}
	}

	if status, _ := s.answer(good); status != http.StatusOK {
		t.Fatal(status)
	}
	g := answer1(t, c)
	if g.err != nil {
		t.Fatal(g.err)
	}
	goodYes(t, b, key, contract.PurposeList, text, g.s)
	if status, _ := s.answer(good); status != http.StatusConflict {
		t.Fatalf("one answer counted twice: %d", status)
	}
}

func TestThePageAsksOneAfterTheOther(t *testing.T) {
	dir := t.TempDir()
	key := password(t, dir)
	b := newBook(&key)
	a, s := pageAsker(t, dir, b)
	removal := b.next(t, withoutPC)
	deletes := `{"spaceId":"` + testSpace + `","count":300,"sha256":"` + strings.Repeat("ab", 32) + `"}`
	first := asks(t, a, t.Context(), Question{Purpose: contract.PurposeDeletes, Texts: []string{deletes}})
	s.wait()
	q1 := s.next()
	second := asks(t, a, t.Context(), Question{Purpose: contract.PurposeList, Texts: []string{removal}})
	time.Sleep(50 * time.Millisecond)
	if q := s.next(); q.ID != q1.ID || q.Title != "Delete 300 files on all your machines?" {
		t.Fatalf("%+v", q)
	}
	// An answer for a question that the page does not show counts for none.
	if status, _ := s.answer(answer{ID: "q2", Do: "0", Password: testPassword}); status != http.StatusConflict {
		t.Fatal(status)
	}
	// A click on the yes button without the password is no yes.
	if status, said := s.answer(answer{ID: q1.ID, Do: "0"}); status != http.StatusForbidden || !strings.Contains(said, "not the password") {
		t.Fatal(status, said)
	}
	if status, said := s.answer(answer{ID: q1.ID, Do: "0", Password: "wrong password"}); status != http.StatusForbidden || !strings.Contains(said, "not the password") {
		t.Fatal(status, said)
	}
	for _, do := range []string{"", "2", "-1", "x"} {
		if status, _ := s.answer(answer{ID: q1.ID, Do: do, Password: testPassword}); status != http.StatusConflict {
			t.Fatalf("%q: %d", do, status)
		}
	}
	if status, _ := s.answer(answer{ID: q1.ID, Do: "0", Password: testPassword}); status != http.StatusOK {
		t.Fatal(status)
	}
	g := answer1(t, first)
	if g.err != nil {
		t.Fatal(g.err)
	}
	goodYes(t, b, key, contract.PurposeDeletes, deletes, g.s)

	q2 := s.next()
	if q2.Title != "Remove My PC?" {
		t.Fatalf("%+v", q2)
	}
	b.moveOn() // another computer was quicker
	if status, _ := s.answer(answer{ID: q2.ID, Do: "0", Password: testPassword}); status != http.StatusConflict {
		t.Fatal(status)
	}
	if g := answer1(t, second); !errors.Is(g.err, ErrChanged) || g.s.Sig != "" {
		t.Fatalf("%+v", g)
	}
	if len(s.address) > 0 {
		t.Fatal("a second page opened")
	}
	if s.gone.Load() {
		t.Fatal("what opens the browser went before the page")
	}

	// The last sentence, and then the end. Who waits hears of it.
	a.Tell("My PC is out.", "Its SSH key stays.", "To bring it: lunafold yes --code")
	if q := s.next(); q.Title != "My PC is out." || len(q.Buttons) != 0 || !slices.Equal(q.Lines, []string{"Its SSH key stays.", "To bring it: lunafold yes --code"}) {
		t.Fatalf("%+v", q)
	}
	third := asks(t, a, t.Context(), Question{Purpose: contract.PurposeDeletes, Texts: []string{deletes}})
	for s.next().Title == "My PC is out." {
		time.Sleep(5 * time.Millisecond)
	}
	a.web.stop() // what the clock of yesPageTtlMs does
	if g := answer1(t, third); !errors.Is(g.err, ErrClosed) {
		t.Fatalf("%+v", g)
	}
	if status, _, _ := s.call(http.MethodGet, "/next", nil, nil); status == http.StatusOK {
		t.Fatal("the page is still there")
	}
	if !s.gone.Load() {
		t.Fatal("what opened the browser is still on the disk")
	}
}

// key is a passkey in software: what a browser with a finger gives back, and what a program can make up.
type softKey struct {
	key    *ecdsa.PrivateKey
	id     []byte
	aaguid string
}

func newSoftKey(t *testing.T) *softKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &softKey{k, []byte("the id of the passkey"), systemPasskeys[0]}
}

// touch is one use of it; a test changes what is false.
type touch struct {
	typ, challenge, origin, rp string
	flags                      byte
	cross                      bool
}

func (u touch) client() []byte {
	raw, _ := json.Marshal(map[string]any{"type": u.typ, "challenge": u.challenge, "origin": u.origin, "crossOrigin": u.cross})
	return raw
}

func (u touch) auth() []byte {
	rp := sha256.Sum256([]byte(u.rp))
	return append(append(rp[:], u.flags), 0, 0, 0, 0)
}

func (k *softKey) public(t *testing.T) string {
	raw, err := x509.MarshalPKIXPublicKey(&k.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return b64.EncodeToString(raw)
}

func (k *softKey) get(t *testing.T, u touch) *contract.PasskeyYes {
	client, auth := u.client(), u.auth()
	hash := sha256.Sum256(client)
	digest := sha256.Sum256(append(auth[:len(auth):len(auth)], hash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return &contract.PasskeyYes{ClientDataJSON: b64.EncodeToString(client), AuthenticatorData: b64.EncodeToString(auth), Signature: b64.EncodeToString(sig)}
}

func (k *softKey) make(t *testing.T, u touch) *madeKey {
	aaguid, err := hex.DecodeString(strings.ReplaceAll(k.aaguid, "-", ""))
	if err != nil {
		t.Fatal(err)
	}
	auth := append(u.auth(), aaguid...)
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(k.id)))
	auth = append(append(auth, k.id...), 0xa0)
	return &madeKey{ID: b64.EncodeToString(k.id), ClientDataJSON: b64.EncodeToString(u.client()), AuthenticatorData: b64.EncodeToString(auth), PublicKey: k.public(t)}
}

func TestAPasskeyIsMadeAndSaysYes(t *testing.T) {
	dir, k := t.TempDir(), newSoftKey(t)
	b := newBook(nil)
	a, s := pageAsker(t, dir, b)
	made := make(chan contract.MachineYes, 1)
	go func() {
		key, err := a.MakeKey(t.Context(), Who{testWorkspace, testMe, "MacBook Air", ""})
		if err != nil {
			t.Error(err)
		}
		made <- key
	}()
	s.wait()
	q := s.next()
	if len(q.Buttons) != 2 || q.Buttons[0].Need != needMake || q.Buttons[1].Need != needClick {
		t.Fatalf("%+v", q)
	}
	good := touch{typ: "webauthn.create", origin: s.origin(), rp: "localhost", flags: 0x45}
	for name, change := range map[string]func(*touch){
		"another challenge":    func(u *touch) { u.challenge = random() },
		"no challenge":         func(u *touch) { u.challenge = "" },
		"another port":         func(u *touch) { u.origin = "http://localhost:1" },
		"https":                func(u *touch) { u.origin = "https" + strings.TrimPrefix(u.origin, "http") },
		"in another's frame":   func(u *touch) { u.cross = true },
		"another site":         func(u *touch) { u.rp = "evil.example" },
		"nobody was verified":  func(u *touch) { u.flags = 0x41 },
		"nobody was there":     func(u *touch) { u.flags = 0x44 },
		"no new key":           func(u *touch) { u.flags = 0x05 },
		"a yes and no new key": func(u *touch) { u.typ = "webauthn.get" },
	} {
		u := good
		u.challenge = s.options(q, "0").Challenge
		change(&u)
		if status, _ := s.answer(answer{ID: q.ID, Do: "0", Made: k.make(t, u)}); status != http.StatusForbidden {
			t.Fatalf("%s: %d", name, status)
		}
	}
	u := good
	u.challenge = s.options(q, "0").Challenge
	bad := k.make(t, u)
	bad.ID = b64.EncodeToString([]byte("another id of a passk"))
	if status, _ := s.answer(answer{ID: q.ID, Do: "0", Made: bad}); status != http.StatusForbidden {
		t.Fatal(status)
	}
	if status, _ := s.answer(answer{ID: q.ID, Do: "0", Made: k.make(t, u)}); status != http.StatusForbidden {
		t.Fatalf("one challenge was good for two answers: %d", status)
	}
	u.challenge = s.options(q, "0").Challenge
	if status, _ := s.answer(answer{ID: q.ID, Do: "0", Made: k.make(t, u)}); status != http.StatusOK {
		t.Fatal(status)
	}
	key := <-made
	if key != (contract.MachineYes{Kind: contract.YesPasskey, ID: b64.EncodeToString(k.id), Key: k.public(t)}) {
		t.Fatalf("%+v", key)
	}

	b.list.Machines[0].Yes = &key
	text, other := b.next(t, withoutPC), b.next(t, func(l *contract.MachineList) { l.Machines = l.Machines[:2] })
	c := asks(t, a, t.Context(), Question{Purpose: contract.PurposeList, Texts: []string{text, other}})
	for q = s.next(); q.Title != "Remove My PC?"; q = s.next() {
		time.Sleep(5 * time.Millisecond)
	}
	good = touch{typ: "webauthn.get", origin: s.origin(), rp: "localhost", flags: 0x05, challenge: s.options(q, "0").Challenge}
	for name, change := range map[string]func(*touch){
		"the challenge of the other button": func(u *touch) { u.challenge = s.options(q, "1").Challenge },
		"another port":                      func(u *touch) { u.origin = "http://localhost:1" },
		"another site":                      func(u *touch) { u.origin = "https://evil.example" },
		"another site's passkey":            func(u *touch) { u.rp = "evil.example" },
		"in another's frame":                func(u *touch) { u.cross = true },
		"nobody was verified":               func(u *touch) { u.flags = 0x01 },
		"a new passkey":                     func(u *touch) { u.typ = "webauthn.create" },
	} {
		u := good
		change(&u)
		if status, _ := s.answer(answer{ID: q.ID, Do: "0", Passkey: k.get(t, u)}); status != http.StatusForbidden {
			t.Fatalf("%s: %d", name, status)
		}
	}
	if status, _ := s.answer(answer{ID: q.ID, Do: "0", Passkey: newSoftKey(t).get(t, good)}); status != http.StatusForbidden {
		t.Fatalf("another key: %d", status)
	}
	if status, _ := s.answer(answer{ID: q.ID, Do: "0", Password: testPassword}); status != http.StatusForbidden {
		t.Fatalf("a password where a passkey is asked for: %d", status)
	}
	if status, _ := s.answer(answer{ID: q.ID, Do: "0", Passkey: k.get(t, good)}); status != http.StatusOK {
		t.Fatal(status)
	}
	g := answer1(t, c)
	_, raw, _ := b.Bytes(contract.PurposeList, text)
	if g.err != nil || g.s.Text != text || g.s.Sig != "by the day key" || g.s.Yes == nil || signing.VerifyPasskey(key.Key, raw, *g.s.Yes) != nil {
		t.Fatalf("%+v", g)
	}
}

// A browser without a passkey of the system, and a password manager that would answer by itself, both lead to a password.
func TestNoPasskeyOfTheSystemMeansAPassword(t *testing.T) {
	for name, one := range map[string]func(*site, wireQuestion, *softKey) answer{
		"none": func(_ *site, q wireQuestion, _ *softKey) answer { return answer{ID: q.ID, Do: "0"} },
		"a password manager": func(s *site, q wireQuestion, k *softKey) answer {
			k.aaguid = "00000000-0000-0000-0000-000000000000"
			return answer{ID: q.ID, Do: "0", Made: k.make(t, touch{typ: "webauthn.create", origin: s.origin(), rp: "localhost", flags: 0x45, challenge: s.options(q, "0").Challenge})}
		},
		"the person wants a password": func(_ *site, q wireQuestion, _ *softKey) answer { return answer{ID: q.ID, Do: "1"} },
	} {
		dir := filepath.Join(t.TempDir(), "trust")
		b := newBook(nil)
		a, s := pageAsker(t, dir, b)
		made := make(chan contract.MachineYes, 1)
		go func() {
			key, err := a.MakeKey(t.Context(), Who{testWorkspace, testMe, "MacBook Air", ""})
			if err != nil {
				t.Error(err)
			}
			made <- key
		}()
		s.wait()
		if status, said := s.answer(one(s, s.next(), newSoftKey(t))); status != http.StatusOK {
			t.Fatalf("%s: %d %s", name, status, said)
		}
		q := s.next()
		for ; !q.Twice; q = s.next() {
			time.Sleep(5 * time.Millisecond)
		}
		if said := strings.Contains(strings.Join(q.Lines, " "), "This browser cannot ask"); said != (name != "the person wants a password") {
			t.Fatalf("%s: %+v", name, q)
		}
		if status, _ := s.answer(answer{ID: q.ID, Do: "0", Password: testPassword, Twice: "another"}); status != http.StatusForbidden {
			t.Fatal(status)
		}
		if status, _ := s.answer(answer{ID: q.ID, Do: "0", Password: testPassword, Twice: testPassword}); status != http.StatusOK {
			t.Fatal(status)
		}
		key := <-made
		if key.Kind != contract.YesPassword {
			t.Fatalf("%s: %+v", name, key)
		}
		if _, err := sign(dir, testWorkspace, key.Key, testPassword, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTheRecoveryCodeOnThePage(t *testing.T) {
	a, s := pageAsker(t, t.TempDir(), nil)
	done := make(chan error, 1)
	go func() { done <- a.ShowCode(t.Context(), "0W3G-E1R7") }()
	s.wait()
	q := s.next()
	if q.Code != "0W3G-E1R7" || len(q.Buttons) != 1 || q.Buttons[0].Text != "I saved it" {
		t.Fatalf("%+v", q)
	}
	if status, _ := s.answer(answer{ID: q.ID, Do: "0"}); status != http.StatusOK {
		t.Fatal(status)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if q := s.next(); q.Code != "" {
		t.Fatal("the code is still there")
	}
}

// A click at the icon opens the page: what another computer changed stands there, and counts as seen after the button.
func TestThePageSaysTheNews(t *testing.T) {
	dir, b := t.TempDir(), newBook(nil)
	after := b.List()
	after.Machines = append(slices.Clone(after.Machines), contract.Machine{ID: "dev_n", Name: "nas", Kind: contract.KindServer})
	if _, err := KeepNews(dir, testMe, b.List(), after, testPC); err != nil {
		t.Fatal(err)
	}
	a, s := pageAsker(t, dir, b)
	told := make(chan bool, 1)
	go func() { told <- a.TellNews(t.Context()) }()
	s.wait()
	q := s.next()
	if q.Title != "What changed on your machines" || len(Unseen(dir, after)) != 1 {
		t.Fatalf("%+v", q)
	}
	s.answer(answer{ID: q.ID, Do: "0"})
	if !<-told || len(Unseen(dir, after)) != 0 || a.TellNews(t.Context()) {
		t.Error("it comes once")
	}
}
