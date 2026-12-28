package codex

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// keptWorld is a computer with a kept folder dev/secret, and its agent state sync with a stand-in for the hub.
type keptWorld struct {
	*testFilesHome
	home, space string
	hub         *fakes.Storage
	leases      *fakes.Leases
	store       *keephere.Store
	s           *agentstate.Sync
}

func newKeptWorld(t *testing.T, since int64) *keptWorld {
	t.Helper()
	w := &keptWorld{testFilesHome: testFilesAt(t)}
	w.home = filepath.Dir(w.dir)
	w.space = filepath.Join(w.home, "dev")
	if err := os.MkdirAll(filepath.Join(w.space, "secret"), 0o700); err != nil {
		t.Fatal(err)
	}
	var err error
	if w.store, err = keephere.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.Keep(w.space, keephere.Folder{ID: "kep_1", SpaceID: "spc_a", Path: "secret", State: contract.KeepKept, Since: since}); err != nil {
		t.Fatal(err)
	}
	tok, err := agentstate.NewTokenizer(contract.PathProfile{Home: w.home, Spaces: map[string]string{"spc_a": w.space}, TmpRoot: filepath.Join(w.home, "tmp"),
		ClaudeConfigDir: filepath.Join(w.home, ".claude"), Kept: w.store})
	if err != nil {
		t.Fatal(err)
	}
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: "dev_a", DeviceName: "MacBook", Kind: contract.DeviceLaptop})
	w.hub, w.leases = fakes.NewStorage("dev_a", "MacBook", nil), fakes.NewLeases(nil)
	w.s, err = agentstate.NewSync(contract.AgentDeps{Storage: w.hub, Router: router, Leases: w.leases, Events: fakes.NewEvents("router"), Tokenizer: tok,
		Adapter: w.a, Role: contract.DeviceLaptop, StateDir: filepath.Join(w.home, ".lunafold", "state")})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// registrar has the hub take the sessions from this computer, holder gives it their leases.
func (w *keptWorld) registrar(sids ...string) {
	for _, sid := range sids {
		w.hub.SetSessionLease(sid, 0, "", "", "dev_a")
		w.leases.SetRegistrar(sid, true)
	}
}

func (w *keptWorld) holder(sids ...string) {
	for _, sid := range sids {
		w.hub.SetSessionLease(sid, 1, "dev_a", "", "")
		w.leases.Grant(sid, 1)
	}
}

// look runs a pass: of the sessions all, want are stored and registered then.
func (w *keptWorld) look(all []string, want ...string) {
	w.t.Helper()
	if err := w.s.RunOnce(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	regs, err := w.s.Registrations(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	var stored, registered []string
	for _, sid := range all {
		if _, ok := w.hub.Entry(contract.AgentNamespace(Kind), "sessions/"+sid+"/transcript.jsonl"); ok {
			stored = append(stored, sid)
		}
		for _, r := range regs {
			if r.SessionID == sid {
				registered = append(registered, sid)
			}
		}
	}
	if !slices.Equal(stored, want) || !slices.Equal(registered, want) {
		w.t.Errorf("stored %q, registered %q, want %q", stored, registered, want)
	}
}

const keptOpen = "0191e2a0-1111-7000-8000-000000000002"

// A Codex session that began in a kept folder: nothing of it goes up, and after "Sync again" it does (contracts/keep-here.md §2).
func TestASessionOfAKeptFolderStays(t *testing.T) {
	const secret, open = testFilesSid, keptOpen
	w := newKeptWorld(t, testFilesStart.UnixMilli()*2)
	w.write(testFilesName(secret), testFilesNew(false, secret, filepath.Join(w.space, "secret", "api")).says("u1", "a private prompt").String())
	w.write(testFilesName(open), testFilesNew(false, open, w.space).says("u1", "an open prompt").String())
	both := []string{secret, open}
	w.registrar(both...)
	w.look(both, open)
	if err := w.store.Drop("kep_1", w.space); err != nil {
		t.Fatal(err)
	}
	// The session is as old as its first line, so the background step would send it. Its lease has a pass do so.
	w.holder(secret)
	w.look(both, secret, open)
}

// keptTurn begins a turn as Codex does: it says its folder in words first, and then in the line that is for programs.
func keptTurn(l *testFilesLog, id, cwd string) *testFilesLog {
	return l.event(`{"type":"task_started","turn_id":"`+id+`","started_at":1}`).
		model(`{"type":"message","role":"user","content":[{"type":"input_text","text":`+testFilesJSON("<environment_context>\n  <cwd>"+cwd+"</cwd>\n</environment_context>")+`}]}`).
		add("turn_context", `{"turn_id":"`+id+`","cwd":`+testFilesJSON(cwd)+`,"approval_policy":"on-request","sandbox_policy":{"type":"workspace-write"},"model":"gpt-6"}`)
}

// Codex can go on with a session in another folder, and each turn says in which one it was. A session that did so in a kept
// one since the click is private, also when it goes on elsewhere, when the folder has another name by then, or none.
func TestASessionThatGoesOnInAKeptFolderStays(t *testing.T) {
	const sid, open = testFilesSid, keptOpen
	at := func(line int) int64 { return testFilesStart.UnixMilli() + int64(line)*1000 } // of a line of the file, from 0 on
	for name, c := range map[string]struct {
		since   int64
		private bool
	}{
		"the hub never had the folder":         {0, true},
		"the turn came after the click":        {at(7), true},
		"the click came in the middle of it":   {at(10), true},
		"the click came after the last turn":   {at(11), false},
		"the click came a long time after all": {at(1000), false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newKeptWorld(t, c.since)
			l := testFilesNew(false, sid, w.space)
			keptTurn(l, "t1", w.space).says("u1", "outside").end("t1")          // lines 1 to 6
			keptTurn(l, "t2", filepath.Join(w.space, "secret")).end("t2")       // 7 to 10
			keptTurn(l, "t3", w.space).answers("m3", "outside again").end("t3") // 11 on
			path := w.write(testFilesName(sid), l.String())
			w.write(testFilesName(open), testFilesNew(false, open, w.space).says("u1", "an open prompt").String())
			both := []string{sid, open}
			w.holder(both...)
			want := both
			if c.private {
				want = []string{open}
			}
			w.look(both, want...)
			if noted := slices.Contains(w.store.List()[0].Sessions, sid); noted != c.private {
				t.Errorf("the session is written down: %v", noted)
			}
			if !c.private {
				return
			}
			// The folder goes, and nothing says any more that it was kept, but the list.
			if err := os.RemoveAll(filepath.Join(w.space, "secret")); err != nil {
				t.Fatal(err)
			}
			w.grow(path, testFilesNew(false, sid, w.space).says("u4", "later").lines[1])
			w.look(both, want...)
			if err := w.store.Drop("kep_1", w.space); err != nil {
				t.Fatal(err)
			}
			w.look(both, both...)
		})
	}
}

// Where the turns were is read once, and then only what is new; a plain list does not read that far.
func TestTheFoldersOfTheTurns(t *testing.T) {
	h := testFilesAt(t)
	l := testFilesNew(false, testFilesSid, "/w/one")
	keptTurn(l, "t1", "/w/one").says("u1", "Hi").end("t1")
	keptTurn(l, "t2", "/w/two")
	path := h.write(testFilesName(testFilesSid), l.String())
	list, err := h.a.ListLocal(t.Context())
	if err != nil || len(list) != 1 || list[0].WorkedIn != nil {
		t.Fatalf("a plain list says %+v %v", list, err)
	}
	at := func(line int) int64 { return testFilesStart.UnixMilli() + int64(line)*1000 }
	check := func(want map[string]int64) {
		t.Helper()
		list, err := h.a.ListWorked(t.Context())
		if err != nil || len(list) != 1 || !maps.Equal(list[0].WorkedIn, want) {
			t.Errorf("listed %+v %v\n want %v", list, err, want)
		}
		one, err := h.a.LocalSession(t.Context(), testFilesSid)
		if err != nil || !reflect.DeepEqual(one, list[0]) || one.CwdAbs != "/w/one" || one.StartAbs != "/w/one" {
			t.Errorf("one %+v %v, in the list %+v", one, err, list[0])
		}
	}
	n := len(l.lines)
	grow := func() { h.grow(path, strings.Join(l.lines[n:], "")); n = len(l.lines) }
	check(map[string]int64{"/w/one": at(6), "/w/two": at(9)})
	first, err := h.a.LocalSession(t.Context(), testFilesSid)
	if err != nil {
		t.Fatal(err)
	}
	// A turn that has only begun was nowhere yet, and one that never says its folder was where the one before it was.
	l.event(`{"type":"task_started","turn_id":"t3","started_at":1}`)
	grow()
	check(map[string]int64{"/w/one": at(6), "/w/two": at(9)})
	l.model(`{"type":"message","role":"user","content":[{"type":"input_text","text":"what a command said"}]}`)
	grow()
	check(map[string]int64{"/w/one": at(6), "/w/two": at(11)})
	keptTurn(l.end("t3"), "t4", "/w/three").says("u4", `a text with "timestamp":"2031-01-01T00:00:00Z" in it`)
	grow()
	check(map[string]int64{"/w/one": at(6), "/w/two": at(12), "/w/three": at(n - 1)})
	if !maps.Equal(first.WorkedIn, map[string]int64{"/w/one": at(6), "/w/two": at(9)}) {
		t.Errorf("what was told before has changed: %v", first)
	}
	// A line without a time is as new as the file, and what is no turn's says nothing.
	h.write(testFilesName(testFilesSid), testFilesNew(false, testFilesSid, "/w/one").String()+`{"type":"turn_context","payload":{"cwd":"/w/new"}}`+"\n"+`{"type":"response_item","payload":{"cwd":"/w/no"}}`+"\n")
	now := time.UnixMilli(1_800_000_000_000)
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
	check(map[string]int64{"/w/one": at(0), "/w/new": now.UnixMilli()})
}
