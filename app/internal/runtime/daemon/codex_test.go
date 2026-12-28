package daemon

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/codex"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// codexIn puts a session of Codex below root, with the version that made it and more fields of its first line.
func codexIn(t *testing.T, root, cwd, id, more string) {
	t.Helper()
	dir := filepath.Join(root, ".codex", "sessions", "2026", "12", "26")
	line := `{"timestamp":"2026-12-26T10:00:00.000Z","type":"session_meta","payload":{"session_id":"` + id + `","id":"` + id + `","cwd":"` + filepath.ToSlash(cwd) +
		`","cli_version":"0.171.0","history_mode":"paginated"` + more + `}}` + "\n"
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "rollout-2026-12-26T10-00-00-"+id+".jsonl"), []byte(line), 0o600)); err != nil {
		t.Fatal(err)
	}
}

const (
	codexOne    = "019b5a00-0000-7000-8000-000000000001"
	codexForked = "019b5a00-0000-7000-8000-000000000002"
)

// codexProgram is a stand-in on the PATH of e that says version and writes down how it was called.
func (e *env) codexProgram(t *testing.T, version string) (calls func() []string) {
	t.Helper()
	bin := filepath.Join(e.opts.Home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	e.opts.Env = append(e.opts.Env, codexStandIn(t, bin, version))
	logs := &lockedBuffer{}
	e.opts.Logger = slog.New(slog.NewTextHandler(logs, nil))
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the daemon said:\n%s", logs.String()) // such as why it did not hear the version
		}
	})
	return func() []string {
		raw, _ := os.ReadFile(filepath.Join(bin, "calls"))
		return strings.Fields(string(raw))
	}
}

// codexKinds notes the agents whose state syncs.
func (e *env) codexKinds() func() []string {
	var mu sync.Mutex
	var kinds []string
	e.opts.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) {
		mu.Lock()
		defer mu.Unlock()
		kinds = append(kinds, d.Adapter.Kind())
		return fakes.NewAgentState(), nil
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(kinds)
	}
}

// Nobody adds Codex: a computer that has it syncs its sessions, and of its programs only `codex --version` runs. The hub
// hears of no sign-in.
func TestCodexComesAlongByItself(t *testing.T) {
	if !codexConversations {
		t.Skip("its sessions do not sync here yet")
	}
	e := newEnv(t)
	e.opts.BackgroundOnly = true
	calls, kinds := e.codexProgram(t, "0.171.0"), e.codexKinds()
	var before atomic.Int64 // what the hub had heard when Codex came in
	agentSync := e.opts.Components.AgentSync
	e.opts.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) {
		before.Store(int64(len(e.router.Received())))
		return agentSync(d)
	}
	app := filepath.Join(e.opts.Home, "work", "app")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	codexIn(t, e.opts.Home, app, codexOne, "")
	codexIn(t, e.opts.Home, app, codexForked, `,"history_base":{"thread_id":"`+codexOne+`"}`)
	c, _ := e.start(t)
	waitFor(t, func() bool { return slices.Contains(kinds(), codex.Kind) })
	var st contract.DaemonStatus
	waitFor(t, func() bool {
		var err error
		st, err = c.Status(context.Background())
		return err == nil && len(st.Staying) == 1
	})
	if s := st.Staying[0]; s.Agent != codex.Kind || s.TooOld || s.Sessions == nil || *s.Sessions != 1 {
		t.Errorf("staying %+v", s)
	}
	if !e.router.WaitFor(30*time.Second, func(all []contract.Message) bool {
		return slices.ContainsFunc(all[before.Load():], func(m contract.Message) bool { _, ok := m.(*contract.DeviceStatusMsg); return ok })
	}) {
		t.Error("no status of this computer with Codex in it")
	}
	if _, err := c.Doctor(context.Background()); err != nil {
		t.Error(err)
	}
	if got := calls(); !slices.Equal(got, []string{"--version"}) {
		t.Errorf("Codex was started with %q", got)
	}
	for _, h := range e.router.Hellos() {
		if slices.ContainsFunc(h.Agents, func(a contract.AgentAuthStatus) bool { return a.Agent == codex.Kind }) {
			t.Error("the hub hears of a sign-in of Codex")
		}
	}
	for _, m := range e.router.Received() {
		if s, ok := m.(*contract.DeviceStatusMsg); ok && slices.ContainsFunc(s.Status.Agents, func(a contract.AgentAuthStatus) bool { return a.Agent == codex.Kind }) {
			t.Error("the hub hears of a sign-in of Codex")
		}
	}
}

// A codex that is too old switches everything off, also beside an app that locks, and the status says why.
func TestAnOldCodexStaysOut(t *testing.T) {
	if !codexConversations {
		t.Skip("its sessions do not sync here yet")
	}
	e := newEnv(t)
	e.opts.BackgroundOnly = true
	e.codexProgram(t, "0.170.2")
	kinds := e.codexKinds()
	codexIn(t, e.opts.Home, filepath.Join(e.opts.Home, "work"), codexOne, "")
	if err := os.MkdirAll(filepath.Join(e.opts.Home, ".codex", "thread-writer-locks"), 0o700); err != nil {
		t.Fatal(err)
	}
	c, _ := e.start(t)
	waitFor(t, func() bool {
		st, err := c.Status(context.Background())
		return err == nil && len(st.Staying) == 1 && st.Staying[0].Agent == codex.Kind && st.Staying[0].TooOld && st.Staying[0].Sessions == nil
	})
	if slices.Contains(kinds(), codex.Kind) {
		t.Error("its sessions sync")
	}
}

// With sessions of our own, and where the switch is off, nobody even looks for it.
func TestCodexWithSessionsOfOurOwn(t *testing.T) {
	e := newEnv(t)
	e.opts.BackgroundOnly = !codexConversations
	calls, kinds := e.codexProgram(t, "0.171.0"), e.codexKinds()
	codexIn(t, e.opts.Home, filepath.Join(e.opts.Home, "work"), codexOne, "")
	_, done := e.start(t)
	time.Sleep(300 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatal(err)
	default:
	}
	if slices.Contains(kinds(), codex.Kind) || len(calls()) != 0 {
		t.Errorf("agents %v, calls %q", kinds(), calls())
	}
}

// It comes and goes with what is on the computer, and what does not work now is tried again.
func TestCodexComesAndGoes(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, ".codex")
	ad, err := codex.New(codex.Options{Role: contract.DeviceLaptop, BackgroundOnly: true, Home: dir, Environ: func() []string { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	var did []string
	changed, fails := 0, false
	note := func(what string) error {
		if fails {
			return errors.New("not now")
		}
		did = append(did, what)
		return nil
	}
	c := &foundAgent{ad: ad, log: slog.New(slog.DiscardHandler), program: func() string { return "" }, inside: func(string) bool { return true },
		add: func(contract.AgentAdapter) error { return note("add") }, remove: note, changed: func() { changed++ }}
	check := func(what string, stay int64, changes int, want ...string) {
		t.Helper()
		c.look(t.Context())
		got := int64(0)
		if s := c.staying(); len(s) == 1 {
			got = *s[0].Sessions
		}
		if !slices.Equal(did, want) || got != stay || changed != changes {
			t.Fatalf("%s: did %q, %d stay, told %d times", what, did, got, changed)
		}
	}
	check("no Codex", 0, 0)
	if _, err := os.Stat(home); err == nil {
		t.Fatal("a look made a Codex home")
	}
	if err := os.MkdirAll(filepath.Join(home, "thread-writer-locks"), 0o700); err != nil {
		t.Fatal(err)
	}
	fails = true
	check("it cannot be taken in now", 0, 0)
	fails = false
	check("the app was installed", 0, 0, "add")
	check("nothing new", 0, 0, "add")
	codexIn(t, dir, dir, codexForked, `,"history_base":{"thread_id":"`+codexOne+`"}`)
	check("a session was forked", 1, 1, "add")
	check("still there", 1, 1, "add")
	if err := os.RemoveAll(home); err != nil {
		t.Fatal(err)
	}
	check("Codex is gone", 0, 2, "add", "codex")
}

// agents.md §8.5: Lunafold makes no home of Codex on a computer. A look at a file in it makes nothing, whoever took the folder
// away, and the conversation stays at the hub. Words from another computer make the folders inside a home that is there.
func TestALookMakesNoHome(t *testing.T) {
	const news = "words from the other computer"
	for _, gone := range []string{".codex", ".codex/sessions"} {
		t.Run(gone, func(t *testing.T) {
			c := newTyping(t)
			c.begins(codex.Kind, filepath.Join(c.space, "site"))
			at := filepath.Join(c.home, filepath.FromSlash(gone))
			if err := os.RemoveAll(at); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				c.clock.Advance(2 * time.Minute)
				if err := c.pass(codex.Kind); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Lstat(at); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("a look made %s: %v", gone, err)
				}
			}
			c.elsewhere(codex.Kind, codexSays("event_msg", map[string]any{"type": "item_completed", "thread_id": codexTalk, "turn_id": "t2",
				"item": map[string]any{"type": "UserMessage", "id": "i2", "content": []any{map[string]any{"type": "text", "text": news}}}}))
			for range 3 {
				c.clock.Advance(2 * time.Minute)
				_ = c.pass(codex.Kind) // without a home the words cannot come
			}
			text, err := os.ReadFile(c.files[codex.Kind])
			if home := gone != ".codex"; home != strings.Contains(string(text), news) {
				t.Errorf("the words from the other computer: %v, %q", err, text)
			}
			if _, err := os.Lstat(filepath.Join(c.home, ".codex")); (gone == ".codex") != errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the home of Codex: %v", err)
			}
			if _, ok := c.hub.Entry(contract.AgentNamespace(codex.Kind), "sessions/"+codexTalk+"/transcript.jsonl"); !ok {
				t.Error("the conversation is gone from the hub")
			}
		})
	}
}
