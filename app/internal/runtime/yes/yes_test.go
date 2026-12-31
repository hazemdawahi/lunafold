package yes

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	testWorkspace = "dep_01kdq0000000000000000000aa"
	testMe        = "dev_01kdq0000000000000000000bb"
	testPC        = "dev_01kdq0000000000000000000cc"
	testBox       = "dev_01kdq0000000000000000000dd"
	testSpace     = "spc_01kdq0000000000000000000ee"
	testPassword  = "four words are good"
)

func TestMain(m *testing.M) {
	memoryKib = 1024
	os.Exit(m.Run())
}

// book is a list of machines in memory with this computer in it.
type book struct {
	mu    sync.Mutex
	list  contract.MachineList
	still []contract.Machine
}

func newBook(key *contract.MachineYes) *book {
	all := contract.ValuesScope{All: true}
	return &book{list: contract.MachineList{N: 4, Before: strings.Repeat("a", 64), At: 1, Spaces: []contract.ListSpace{{ID: testSpace, Name: "dev"}},
		Recovery: contract.RecoveryKeys{Sign: "code", Seal: "code-seal"},
		Machines: []contract.Machine{
			{ID: testMe, Name: "MacBook Air", Kind: contract.KindComputer, Day: "d1", Seal: "s1", Yes: key, Values: all},
			{ID: testPC, Name: "My PC", Kind: contract.KindComputer, Day: "d2", Seal: "s2", Yes: &contract.MachineYes{Kind: contract.YesPassword, Key: "other"}, Values: all},
			{ID: testBox, Name: "gpu-box", Kind: contract.KindServer, Day: "d3", Seal: "s3", Files: contract.FilesAll,
				Values: contract.ValuesScope{Only: []contract.ValuesProject{{SpaceID: testSpace, Root: "work/api"}}}},
		}}}
}

func (b *book) Me() string                      { return testMe }
func (b *book) Workspace() string               { return testWorkspace }
func (b *book) StillListed() []contract.Machine { return b.still }
func (b *book) List() contract.MachineList {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.list
}

func (b *book) Bytes(purpose contract.SignedPurpose, text string) (contract.SignedHead, []byte, error) {
	h := contract.SignedHead{Format: contract.SignedFormat, By: testMe, List: b.List().N}
	if purpose == contract.PurposeList {
		h.List++
	}
	raw, err := contract.SignedBytes(purpose, testWorkspace, h, text)
	return h, raw, err
}

// Beside is a mark that the test looks for; signing has the true one.
func (b *book) Beside(_ contract.SignedPurpose, s contract.Signed) (contract.Signed, error) {
	s.Sig = "by the day key"
	return s, nil
}

// next is the text of the list after this one with a change.
func (b *book) next(t testing.TB, change func(*contract.MachineList)) string {
	t.Helper()
	raw, err := json.Marshal(b.List())
	if err != nil {
		t.Fatal(err)
	}
	var l contract.MachineList
	if err := json.Unmarshal(raw, &l); err != nil {
		t.Fatal(err)
	}
	l.N++
	change(&l)
	if raw, err = json.Marshal(l); err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (b *book) moveOn() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.list.N++
}

func withoutPC(l *contract.MachineList) { l.Machines = append(l.Machines[:1:1], l.Machines[2]) }

func noTTY() (*Terminal, error) { return nil, os.ErrNotExist }

func env(pairs ...string) func(string) string {
	return func(k string) string {
		for i := 0; i < len(pairs); i += 2 {
			if pairs[i] == k {
				return pairs[i+1]
			}
		}
		return ""
	}
}

// goodYes checks a signature with the public half, as another machine does.
func goodYes(t *testing.T, b *book, key contract.MachineYes, purpose contract.SignedPurpose, text string, s contract.Signed) {
	t.Helper()
	head, raw, err := b.Bytes(purpose, text)
	if err != nil {
		t.Fatal(err)
	}
	public, _ := b64.DecodeString(key.Key)
	sig, _ := b64.DecodeString(s.Sig)
	if s.With != contract.WithYes || s.Text != text || s.SignedHead != head || s.Yes != nil || !ed25519.Verify(public, raw, sig) {
		t.Fatalf("the yes does not check out: %+v", s)
	}
}

type given struct {
	which int
	s     contract.Signed
	err   error
}

func asks(t *testing.T, a *Asker, ctx context.Context, q Question) chan given {
	c := make(chan given, 1)
	go func() {
		which, s, err := a.Ask(ctx, q)
		c <- given{which, s, err}
	}()
	return c
}

func answer1(t *testing.T, c chan given) given {
	t.Helper()
	select {
	case g := <-c:
		return g
	case <-time.After(30 * time.Second):
		t.Fatal("no answer")
		panic("")
	}
}

func password(t testing.TB, dir string) contract.MachineYes {
	t.Helper()
	key, err := makeKey(dir, Who{testWorkspace, testMe, "MacBook Air", ""}, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestTheKeyOpensWithItsPasswordAlone(t *testing.T) {
	memoryKib = contract.YesArgonMemoryKib // once with the numbers that a person gets
	t.Cleanup(func() { memoryKib = 1024 })
	dir := filepath.Join(t.TempDir(), "trust")
	key, err := makeKey(dir, Who{testWorkspace, testMe, "MacBook Air", ""}, "caf\u00e9 am Markt")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := keyOf(dir, key.Key); err != nil || b.Passes != 3 || b.MemoryKib != 65536 || b.Lanes != 4 || len(b.Salt) != 22 {
		t.Fatalf("%+v %v", b, err)
	}
	raw := []byte("some bytes")
	for _, same := range []string{"caf\u00e9 am Markt", "cafe\u0301 am Markt"} { // another system types the accent in two parts
		sig, err := sign(dir, testWorkspace, key.Key, same, raw)
		if err != nil {
			t.Fatal(err)
		}
		public, _ := b64.DecodeString(key.Key)
		if s, _ := b64.DecodeString(sig); !ed25519.Verify(public, raw, s) {
			t.Fatal("not its signature")
		}
	}
	if _, err := sign(dir, testWorkspace, key.Key, "cafe am Markt", raw); !errors.Is(err, errPassword) {
		t.Fatalf("another password: %v", err)
	}
	if _, err := sign(dir, "dep_other", key.Key, "caf\u00e9 am Markt", raw); err == nil {
		t.Fatal("the key of another workspace signed")
	}
	info, err := os.Stat(filepath.Join(dir, keyFile)) // the first yes put it into its place
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
	memoryKib = 1024
	// Two keys of one password have nothing in common.
	a, err := makeKey(dir, Who{testWorkspace, testMe, "", ""}, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if b := password(t, dir); a.Key == b.Key {
		t.Fatal("the same key twice")
	}
}

func TestAChangedKeyFileSignsNothing(t *testing.T) {
	dir := t.TempDir()
	key := password(t, dir)
	raw, err := os.ReadFile(filepath.Join(dir, newKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), testPassword) {
		t.Fatal("the password stands in the file")
	}
	other := b64.EncodeToString(make([]byte, 16))
	for name, change := range map[string]func(*box){
		"passes":          func(b *box) { b.Passes = 1 },
		"memory":          func(b *box) { b.MemoryKib = 2048 },
		"lanes":           func(b *box) { b.Lanes = 1 },
		"salt":            func(b *box) { b.Salt = other },
		"id":              func(b *box) { b.ID = testPC },
		"box":             func(b *box) { b.Box = b.Box[:10] + "AAAA" + b.Box[14:] },
		"no box":          func(b *box) { b.Box = "" },
		"nonce":           func(b *box) { b.Nonce = other },
		"no passes":       func(b *box) { b.Passes = 0 },
		"no lanes":        func(b *box) { b.Lanes = 0 },
		"too much memory": func(b *box) { b.MemoryKib = 4*contract.YesArgonMemoryKib + 1 },
		"too many passes": func(b *box) { b.Passes = 4*contract.YesArgonPasses + 1 },
		"too many lanes":  func(b *box) { b.Lanes = 4*contract.YesArgonLanes + 1 },
		"another form":    func(b *box) { b.V = 2 },
	} {
		var b box
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		change(&b)
		changed, _ := json.Marshal(b)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, keyFile), changed, 0o600); err != nil {
			t.Fatal(err)
		}
		if sig, err := sign(dir, testWorkspace, key.Key, testPassword, []byte("x")); err == nil || sig != "" {
			t.Errorf("%s: it signed", name)
		} else if strings.Contains(err.Error(), testPassword) {
			t.Errorf("%s: the password stands in the error", name)
		}
	}
}

// A break between a new key and the list that names it must not cost the key that still counts.
func TestANewKeyWaitsForItsList(t *testing.T) {
	dir := t.TempDir()
	old := password(t, dir)
	if _, err := sign(dir, testWorkspace, old.Key, testPassword, []byte("x")); err != nil {
		t.Fatal(err)
	}
	fresh, err := makeKey(dir, Who{testWorkspace, testMe, "", ""}, "another four words")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sign(dir, testWorkspace, old.Key, testPassword, []byte("x")); err != nil {
		t.Fatalf("the old key is gone too early: %v", err)
	}
	if _, err := sign(dir, testWorkspace, fresh.Key, "another four words", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := sign(dir, testWorkspace, old.Key, testPassword, []byte("x")); !errors.Is(err, ErrNoKey) {
		t.Fatalf("the old key is still there: %v", err)
	}
}

func TestPasswordsThatAreNone(t *testing.T) {
	for _, p := range []string{"", "1234567", "e\u0301e\u0301e\u0301e\u0301", "macbook air", " MacBook Air ", "bad\xff\xffbytes"} {
		var a again
		if err := goodPassword(p, "MacBook Air"); !errors.As(err, &a) {
			t.Errorf("%q was taken: %v", p, err)
		}
	}
	if err := goodPassword(" My-Workspace", "MacBook Air", "my-workspace"); err == nil || !strings.Contains(err.Error(), "The name of this workspace is no password") {
		t.Errorf("the name of the workspace: %v", err)
	}
	if err := goodPassword("12345678", "MacBook Air"); err != nil {
		t.Error(err)
	}
}

func TestNobodyToAsk(t *testing.T) {
	dir := t.TempDir()
	key := password(t, dir)
	b := newBook(&key)
	text := b.next(t, withoutPC)
	opened := false
	browser := func(context.Context, string) (func(), error) { opened = true; return func() {}, nil }
	pc := &contract.MachineYes{Kind: contract.YesPasskey, ID: "id", Key: "key"}
	for name, c := range map[string]struct {
		cfg  Config
		want error
	}{
		"no terminal":                 {Config{Dir: dir, Book: b, GOOS: "darwin", Getenv: env()}, ErrNoTerminal},
		"no terminal, a passkey":      {Config{Dir: dir, Book: newBook(pc), GOOS: "darwin", Getenv: env()}, ErrNoTerminal},
		"Codex":                       {Config{Dir: dir, Book: newBook(pc), GOOS: "darwin", Getenv: env("CODEX_CI", "1"), TTY: func() (*Terminal, error) { t.Error("it took the terminal"); return nil, os.ErrNotExist }}, ErrNoTerminal},
		"an agent":                    {Config{Dir: dir, Book: newBook(pc), GOOS: "darwin", Getenv: env("CLAUDECODE", "1"), TTY: func() (*Terminal, error) { t.Error("it took the terminal"); return nil, os.ErrNotExist }}, ErrNoTerminal},
		"clicked, without a screen":   {Config{Dir: dir, Book: b, GOOS: "linux", Getenv: env(), Clicked: true}, ErrNoTerminal},
		"no key":                      {Config{Dir: dir, Book: newBook(nil), GOOS: "darwin", Getenv: env(), Clicked: true}, ErrNoKey},
		"only wanting a page":         {Config{Dir: dir, Book: newBook(pc), GOOS: "darwin", Getenv: env(), Page: true}, ErrNoTerminal},
		"on no list":                  {Config{Dir: dir, GOOS: "darwin", Getenv: env(), Clicked: true}, ErrNoKey},
		"over SSH, though it clicked": {Config{Dir: dir, Book: b, GOOS: "darwin", Getenv: env("SSH_CONNECTION", "x"), Clicked: true}, ErrNoTerminal},
	} {
		c.cfg.Browser = browser
		if c.cfg.TTY == nil {
			c.cfg.TTY = noTTY
		}
		a := Open(c.cfg)
		if s, err := a.Yes(t.Context(), contract.PurposeList, text); !errors.Is(err, c.want) || s.Sig != "" || s.Yes != nil {
			t.Errorf("%s: %v", name, err)
		}
		a.Close()
	}
	if opened {
		t.Error("a browser opened")
	}
}
