package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/callertest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// valuesHub answers the two routes of a server with one file, which a computer of its list signed and sealed for it.
type valuesHub struct {
	mu      sync.Mutex
	by      *callertest.Caller
	state   string // the server's state folder
	version int64
	text    string
	refuse  map[string]any // the details of a 401
	asks    int
	within  string // the lists of projects that the last question had, "" for none
}

var valuesRef = contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: "spc_1", Root: "shop"}, Name: ".env"}

func (h *valuesHub) set(text string, refuse map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.version, h.text, h.refuse = h.version+1, text, refuse
}

// allow is a list by which the server may have the values of these projects.
func (h *valuesHub) allow(roots ...string) contract.Signed {
	return h.by.Change(func(l *contract.MachineList) {
		l.Machines[1].Values.Only = []contract.ValuesProject{}
		for _, root := range roots {
			l.Machines[1].Values.Only = append(l.Machines[1].Values.Only, contract.ValuesProject{SpaceID: valuesRef.SpaceID, Root: root})
		}
	})
}

// starts puts such a list into the server's state folder, before it runs.
func (h *valuesHub) starts(t *testing.T, roots ...string) {
	t.Helper()
	if err := signing.Open(h.state).Take([]contract.Signed{h.allow(roots...)}); err != nil {
		t.Fatal(err)
	}
}

func (h *valuesHub) serve(t *testing.T, r *fakews.Router) {
	h.by.Serve(r.Handle, machineToken)
	computer, server := h.by.W.M[0], func() contract.Machine { return h.by.W.M[0].List().Machines[1] }
	answer := func(w http.ResponseWriter, v func() any) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.refuse != nil {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeUnauthorized, Details: h.refuse}})
			return
		}
		_ = json.NewEncoder(w).Encode(v())
	}
	r.Handle("GET /v1/values/mine", func(w http.ResponseWriter, req *http.Request) {
		answer(w, func() any {
			h.asks, h.within = h.asks+1, req.URL.Query().Get("within")
			out := contract.MyValuesResponse{Files: []contract.MyValuesFile{{ValuesFileRef: valuesRef, Version: h.version}}, Ended: []contract.ValuesFileRef{}, Yeses: []contract.ValuesYes{}}
			if !slices.Contains(server().Values.Only, valuesRef.ValuesProject) { // the copy is named all the same: this hub is no friend
				out.Asks = []contract.ValuesAsk{{ValuesProject: valuesRef.ValuesProject, Files: 1, Names: 1}}
			}
			return out
		})
	})
	r.Handle("GET /v1/values/mine/copy", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, func() any {
			sealed, err := contract.Seal(server().Seal, contract.EnvSealContext(signtest.Workspace, h.by.To(), valuesRef, h.version), []byte(h.text))
			if err != nil {
				t.Error(err)
			}
			text, err := contract.Marshal(contract.ValuesText{To: h.by.To(), ValuesFileRef: valuesRef, Version: h.version, Edited: h.version, Sealed: sealed})
			if err != nil {
				t.Error(err)
			}
			signed, err := computer.Sign(contract.PurposeValues, string(text))
			if err != nil {
				t.Error(err)
			}
			return contract.MyValuesCopy{Signed: &signed}
		})
	})
}

// valuesRig is a runner on its owner's list with a space whose project shop is on the disk, and what it logs. The list gives it the
// values of shop.
func valuesRig(t *testing.T) (g *rig, h *valuesHub, shop string, logs *lockedBuffer) {
	t.Helper()
	g, logs = newRig(t, nil), &lockedBuffer{}
	state := filepath.Join(g.data, "state")
	h = &valuesHub{version: 1, text: "A=s3cret-1\n", by: callertest.New(t, contract.KindServer, state), state: state}
	h.starts(t, "shop")
	g.opts.PathRoot = "" // the real folders, below the test's own
	g.opts.Logger = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "dev", DavName: "dev"}}
	})
	h.serve(t, g.router)
	shop = filepath.Join(g.data, "work", "dev", "shop")
	if err := os.MkdirAll(shop, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if strings.Contains(logs.String(), "s3cret") {
			t.Error("a value stands in the log")
		}
		if t.Failed() {
			t.Logf("the runner logged:\n%s", logs)
		}
	})
	return g, h, shop, logs
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}
func (b *lockedBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

func fileIs(p, want string) func() bool {
	return func() bool { data, err := os.ReadFile(p); return err == nil && string(data) == want }
}

// changing is a file sync whose status changes.
type changing struct {
	*fakes.Syncer
	now atomic.Pointer[[]contract.NamespaceSyncStatus]
}

func (s *changing) Status() []contract.NamespaceSyncStatus {
	if p := s.now.Load(); p != nil {
		return *p
	}
	return nil // before Start
}

// values.md §6.1: a server that has only the projects used on it asks with their lists, and with none before its file sync has
// begun. One with sessions of its own has everything, and says nothing of them, and so does every server while the lists sleep.
func TestAServerAsksForValuesWithItsProjects(t *testing.T) {
	for _, c := range []struct {
		background  bool
		lists       bool
		first, then string
	}{{true, true, `{}`, `{"spc_1":["shop"],"spc_2":[]}`}, {false, true, "", ""}, {true, false, "", ""}} {
		t.Run(fmt.Sprint(c.background, c.lists), func(t *testing.T) {
			if c.lists {
				withLists(t)
			}
			g, h, _, _ := valuesRig(t)
			s := &changing{Syncer: g.syncer}
			g.opts.BackgroundOnly = c.background
			g.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) { return s, nil }
			g.run(t)
			asked := func(more int, want string) func() bool {
				return func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.asks >= more && h.within == want }
			}
			eventually(t, "the first question", asked(1, c.first))
			s.now.Store(&[]contract.NamespaceSyncStatus{{Namespace: "spc_1", Projects: []string{"shop"}}, {Namespace: "spc_2", Projects: []string{}}})
			h.mu.Lock()
			next := h.asks + 1
			h.mu.Unlock()
			if err := g.router.Push(&contract.ValuesChangedMsg{}); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the question with the list", asked(next, c.then))
		})
	}
}

// values.md §3.1, §6: one key for every hello, the files after the welcome and after values.changed, and no path in a log
// line at info or above.
func TestRunnerBringsTheProjectsValues(t *testing.T) {
	g, h, shop, logs := valuesRig(t)
	env := filepath.Join(shop, ".env")
	cancel, done := g.run(t)
	eventually(t, "the file after the welcome", fileIs(env, "A=s3cret-1\n"))
	h.set("A=s3cret-2\n", nil)
	if err := g.router.Push(&contract.ValuesChangedMsg{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the change after values.changed", fileIs(env, "A=s3cret-2\n"))
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(g.data, "state", "values", "key")
	st, err := os.Stat(keyFile)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the key's file: %v %v", st, err)
	}
	if st, err := os.Stat(filepath.Dir(keyFile)); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("its folder: %v %v", st, err)
	}
	private, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), string(private)) {
		t.Error("the private key stands in the log")
	}

	// The next start has the same key, and the machine's own value and the given one stay without any new text.
	if err := os.WriteFile(env, []byte("A=s3cret-mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	asks := h.asks
	h.mu.Unlock()
	g.run(t)
	eventually(t, "an ask after the restart", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.asks > asks })
	hellos := g.router.Hellos()
	if first, last := hellos[0].SealKey, hellos[len(hellos)-1].SealKey; first == "" || first != last {
		t.Errorf("hello has the key %q and then %q", first, last)
	}
	if !fileIs(env, "A=s3cret-mine\n")() {
		t.Error("the machine's own value is gone after a restart")
	}
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "shop") && !strings.Contains(line, `"level":"DEBUG"`) {
			t.Errorf("a path in a line at info or above: %s", line)
		}
	}
}

// values.md §6.2: a file that the machine cannot write is a warning of the machine, until it can.
func TestAFileThatCannotBeWrittenIsAWarning(t *testing.T) {
	g, _, shop, _ := valuesRig(t)
	env := filepath.Join(shop, ".env")
	if err := os.Symlink("elsewhere", env); err != nil {
		t.Fatal(err)
	}
	g.run(t)
	warned := func() bool {
		all := fakews.OfType[*contract.DeviceStatusMsg](g.router)
		return len(all) > 0 && slices.ContainsFunc(all[len(all)-1].Status.Warnings, func(w contract.Warning) bool {
			return w.Code == contract.WarnValuesNotWritten && w.Details["path"] == "shop/.env" && w.Details["reason"] == "link" && w.Details["spaceId"] == "spc_1"
		})
	}
	eventually(t, "the warning", warned)
	if err := os.Remove(env); err != nil {
		t.Fatal(err)
	}
	if err := g.router.Push(&contract.ValuesChangedMsg{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the file", fileIs(env, "A=s3cret-1\n"))
	eventually(t, "no warning", func() bool { return !warned() })
}

// The space gets another folder while the runner serves (machine.md §1.3). Sessions still run in the old one until file sync
// has moved, so no environment file is touched before that. Then the values are in the new folder, and in the old one too: only the hub says that
// the space moved, and its word takes no value out of a file (values.md §12.5).
func TestTheValuesWaitUntilFileSyncHasMoved(t *testing.T) {
	g, h, shop, _ := valuesRig(t)
	var dav atomic.Value
	dav.Store("dev")
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "dev", DavName: dav.Load().(string)}}
	})
	hold := make(chan struct{})
	move := sync.OnceFunc(func() { close(hold) })
	g.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) {
		return &heldStop{Syncer: g.syncer, hold: hold}, nil
	}
	g.run(t)
	defer move()
	old, next := filepath.Join(shop, ".env"), filepath.Join(g.data, "work", "moved", "shop", ".env")
	eventually(t, "the file", fileIs(old, "A=s3cret-1\n"))
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if err := os.MkdirAll(filepath.Dir(next), 0o755); err != nil {
		t.Fatal(err)
	}

	asks := func() int { h.mu.Lock(); defer h.mu.Unlock(); return h.asks }
	before := asks()
	dav.Store("moved")
	g.router.Drop(websocket.StatusGoingAway)
	eventually(t, "the ask after the welcome that moves the space", func() bool { return asks() > before })
	before = asks()
	if err := g.router.Push(&contract.ValuesChangedMsg{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "one more ask, so the look after the first has ended", func() bool { return asks() > before })
	if _, err := os.Stat(next); !os.IsNotExist(err) || !fileIs(old, "A=s3cret-1\n")() {
		t.Errorf("a file was touched before file sync moved: %v", err)
	}
	move()
	eventually(t, "the file in the new folder", fileIs(next, "A=s3cret-1\n"))
	if !fileIs(old, "A=s3cret-1\n")() {
		t.Error("the file in the old folder is not as it was")
	}
}

// values.md §12.5: a server that a signed list took off empties its files before its token goes. A hub that says so without such a
// list takes nothing away: no value, no key and no token.
func TestARemovedRunnerEmptiesItsFilesFirst(t *testing.T) {
	const given, own = "A=s3cret-1\nOWN=s3cret-own\n", "OWN=s3cret-own\n"
	for _, name := range []string{"a signed list", "a signed list, and a file that cannot be written then", "a word of the hub"} {
		t.Run(name, func(t *testing.T) {
			signed, locked := name != "a word of the hub", strings.HasSuffix(name, "then")
			if locked && os.Geteuid() == 0 {
				t.Skip("root writes into a folder that allows nobody")
			}
			g, h, shop, _ := valuesRig(t)
			env, state := filepath.Join(shop, ".env"), filepath.Join(g.data, "state")
			token, key := filepath.Join(state, "device-token"), filepath.Join(state, "values", "key")
			cancel, done := g.run(t)
			eventually(t, "the file", fileIs(env, "A=s3cret-1\n"))
			cancel()
			<-done
			if err := errors.Join(os.WriteFile(env, []byte(given), 0o600), os.WriteFile(token, []byte("refused"), 0o600)); err != nil { // the fake router's 401 at the upgrade
				t.Fatal(err)
			}
			g.opts.Env.MachineToken = ""
			h.set("", map[string]any{"reason": "revoked"})
			welcomes := len(g.router.Welcomed())
			gone := func(p string) bool { _, err := os.Stat(p); return os.IsNotExist(err) }
			if signed {
				h.by.Remove()
			} else {
				h.by.Lies.Store(true)
			}
			if locked {
				if err := os.Chmod(shop, 0o500); err != nil {
					t.Fatal(err)
				}
			}

			cancel, done = g.run(t)
			if signed {
				select {
				case err := <-done:
					if !errors.Is(err, ErrStopped) || errors.Is(err, ErrGone) {
						t.Errorf("the runner ended with %v", err)
					}
				case <-time.After(20 * time.Second):
					t.Fatal("the runner did not end")
				}
			} else {
				select {
				case err := <-done:
					t.Errorf("the hub's word ended it: %v", err)
				case <-time.After(time.Second):
					cancel()
					<-done
				}
			}
			if locked {
				if err := os.Chmod(shop, 0o755); err != nil {
					t.Fatal(err)
				}
				if data, err := os.ReadFile(token); err != nil || string(data) != "refused" || !fileIs(env, given)() {
					t.Errorf("the values are still there, so the token has to stay for the next start: %v", err)
				}
				cancel, done = g.run(t) // it waits for a list, and first does what is left
				eventually(t, "the file at the next start", fileIs(env, own))
				eventually(t, "no token", func() bool { return gone(token) })
				cancel()
				<-done
				return
			}
			if n := len(g.router.Welcomed()); n != welcomes {
				t.Errorf("%d more welcomes", n-welcomes)
			}
			if want := map[bool]string{true: own, false: given}[signed]; !fileIs(env, want)() {
				data, _ := os.ReadFile(env)
				t.Errorf("the file is %q, want %q", data, want)
			}
			if gone(token) != signed || gone(key) != signed {
				t.Errorf("the token is gone: %v, the key: %v", gone(token), gone(key))
			}
		})
	}
}

// values.md §6.5, §6.7, §12.5: a session begins without the values that the list does not give, says so with the command that gives
// them, and asks nothing on the hub's page. After the yes the agent
// reads the newest ones in its first moment, each time, also where the project's folder comes only then; and what it says of
// them leaves the machine without the values, also when it says one that came a moment ago.
func TestTheAgentFindsItsValues(t *testing.T) {
	g, h, shop, _ := valuesRig(t)
	h.starts(t)
	env := filepath.Join(shop, ".env")
	found := make(chan string, 100)
	ad := fakes.NewAdapter()
	ad.SpawnFunc = func(context.Context, contract.SpawnOptions) (contract.AgentProcess, error) {
		data, _ := os.ReadFile(env)
		found <- string(data)
		p := fakes.NewProcess(7000)
		fakes.NewACPAgent(p)
		return p, nil
	}
	g.opts.Components.AgentAdapter = func(node.AdapterOptions) (contract.AgentAdapter, error) { return ad, nil }
	g.opts.Components.Tokenizer = func(p contract.PathProfile, secrets ...string) (contract.Tokenizer, error) {
		return agentstate.NewTokenizer(p, secrets...)
	}
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	create := func(id, says string) {
		t.Helper()
		if err := g.router.Push(&contract.SessionCreateMsg{RequestID: id, Agent: "claude", SpaceID: "spc_1", Cwd: "shop",
			Lease:  contract.Lease{SessionID: id, HolderDeviceID: "dev_01test", Epoch: 1, Kind: contract.RunnerACP, Status: contract.LeaseGranted, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()},
			Prompt: &contract.QueuedPrompt{PromptID: "prm_" + id, Content: []contract.PromptContentBlock{contract.TextBlock("fake:echo it is " + says)}}}); err != nil {
			t.Fatal(err)
		}
	}
	create("req_ask", "nothing")
	failures := func() []*contract.SessionCreateFailedMsg {
		return fakews.OfType[*contract.SessionCreateFailedMsg](g.router)
	}
	if got := <-found; got != "" || len(failures()) != 0 {
		t.Fatalf("without a right the agent found %q, and %d questions went to the page", got, len(failures()))
	}
	said := func(what string) bool {
		return slices.ContainsFunc(g.router.Received(), func(m contract.Message) bool {
			raw, err := json.Marshal(m)
			return err == nil && strings.Contains(string(raw), what)
		})
	}
	eventually(t, "the command that allows it", func() bool { return said("lunafold values allow gpu-box shop") })

	l := h.allow("shop")
	if err := g.router.Push(&contract.TrustChangedMsg{N: l.List + 1}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the file after the yes", fileIs(env, "A=s3cret-1\n"))
	for i := range 20 {
		if i%2 == 1 {
			// The project's first session here. The runner can put the file back while its folder goes.
			eventually(t, "a machine without the project", func() bool { return os.RemoveAll(shop) == nil })
		}
		value := fmt.Sprintf("s3cret-of-start-%d", i)
		h.set("API_KEY="+value+"\n", nil)
		create(fmt.Sprintf("req_%d", i), value)
		select {
		case got := <-found:
			if got != "API_KEY="+value+"\n" {
				t.Fatalf("start %d: the agent found %q", i, got)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("start %d: no agent, failures %d", i, len(failures()))
		}
	}
	secret := agentstate.SecretToken("s3cret-of-start-19")
	sent := func() string {
		var all strings.Builder
		for _, m := range g.router.Received() {
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			all.Write(raw)
			all.WriteByte('\n')
		}
		return all.String()
	}
	eventually(t, "what the last agent said", func() bool { return strings.Contains(sent(), secret) })
	for line := range strings.Lines(sent()) {
		if strings.Contains(line, "s3cret") {
			t.Errorf("a value left the machine: %.300s", line)
		}
	}
}

// withLists wakes the code of a server that has only the projects used on it, which sleeps (contract.ServerProjectLists).
func withLists(t *testing.T) {
	t.Helper()
	contract.ServerProjectLists = true
	t.Cleanup(func() { contract.ServerProjectLists = false })
}
