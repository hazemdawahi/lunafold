package runner

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// valuesHub answers the two routes of a machine with one file, sealed for the key that its hello brought.
type valuesHub struct {
	mu      sync.Mutex
	key     string
	version int64
	text    string
	refuse  map[string]any // the details of a 401
	asks    int
	within  string            // the lists of projects that the last question had, "" for none
	owner   ownertest.Passkey // it signs the yes
	unasked bool              // the owner has not said yes: the project is in the answer's asks
}

var valuesRef = contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: "spc_1", Root: "shop"}, Name: ".env"}

func (h *valuesHub) set(text string, refuse map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.version, h.text, h.refuse = h.version+1, text, refuse
}

func (h *valuesHub) serve(t *testing.T, r *fakews.Router) {
	answer := func(w http.ResponseWriter, v func() any) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.key = r.Hellos()[0].SealKey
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
			if h.unasked {
				return contract.MyValuesResponse{Files: []contract.MyValuesFile{}, Ended: []contract.ValuesFileRef{}, Yeses: []contract.ValuesYes{},
					Asks: []contract.ValuesAsk{{ValuesProject: valuesRef.ValuesProject, Files: 1, Names: 1}}}
			}
			y := h.owner.Yes(t, "dep_01test", r.URL, 1, func(c *ownertest.Ceremony) {
				c.Statement = contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: "dep_01test", PasskeyID: h.owner.ID, Nonce: "n"}.Text()
			})
			return contract.MyValuesResponse{Files: []contract.MyValuesFile{{ValuesFileRef: valuesRef, Version: h.version}}, Ended: []contract.ValuesFileRef{},
				Yeses: []contract.ValuesYes{{YesID: "yes_1", Statement: y.Statement, ClientDataJSON: y.ClientDataJSON, AuthenticatorData: y.AuthenticatorData, Signature: y.Signature}}}
		})
	})
	r.Handle("GET /v1/values/mine/copy", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, func() any {
			sealed, err := contract.Seal(h.key, contract.EnvSealContext("dep_01test", "dev_01test", valuesRef, h.version), []byte(h.text))
			if err != nil {
				t.Error(err)
			}
			return contract.MyValuesCopy{Version: h.version, Sealed: sealed}
		})
	})
}

// valuesRig is a runner with a space whose project shop is on the disk, and what it logs.
func valuesRig(t *testing.T) (g *rig, h *valuesHub, shop string, logs *lockedBuffer) {
	t.Helper()
	g, h, logs = newRig(t, nil), &valuesHub{version: 1, text: "A=s3cret-1\n", owner: ownertest.New(t, "psk_1")}, &lockedBuffer{}
	g.opts.PathRoot = "" // the real folders, below the test's own
	g.opts.Logger = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "dev", DavName: "dev"}}
		w.Owner = ownertest.Proof(nil, h.owner.Public(t))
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
// has moved, so no environment file is touched before that; then the values are in the new folder and not in the old one.
func TestTheValuesWaitUntilFileSyncHasMoved(t *testing.T) {
	g, h, shop, _ := valuesRig(t)
	var dav atomic.Value
	dav.Store("dev")
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "dev", DavName: dav.Load().(string)}}
		w.Owner = ownertest.Proof(nil, h.owner.Public(t))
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
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the values stay in the old folder: %v", err)
	}
}

// values.md §6.4: a machine that learns at its start, before any welcome, that it was removed empties its files before its
// token goes; any other 401 changes nothing.
func TestARemovedRunnerEmptiesItsFilesFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		details map[string]any
		want    string // of the file; "": gone
	}{
		"removed":       {map[string]any{"reason": "revoked"}, "OWN=s3cret-own\n"},
		"a wrong token": {map[string]any{}, "A=s3cret-1\nOWN=s3cret-own\n"},
	} {
		t.Run(name, func(t *testing.T) {
			g, h, shop, _ := valuesRig(t)
			env, state := filepath.Join(shop, ".env"), filepath.Join(g.data, "state")
			cancel, done := g.run(t)
			eventually(t, "the file", fileIs(env, "A=s3cret-1\n"))
			cancel()
			<-done
			if err := os.WriteFile(env, []byte("A=s3cret-1\nOWN=s3cret-own\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			token := filepath.Join(state, "device-token")
			if err := os.WriteFile(token, []byte("refused"), 0o600); err != nil { // the fake router's 401 at the upgrade
				t.Fatal(err)
			}
			g.opts.Env.MachineToken = ""

			h.set("", tc.details)
			welcomes := len(g.router.Welcomed())
			ends := func() {
				t.Helper()
				_, done := g.run(t)
				select {
				case err := <-done:
					if err == nil {
						t.Error("the runner ended without an error")
					}
				case <-time.After(20 * time.Second):
					t.Fatal("the runner did not end")
				}
			}
			if name == "removed" && os.Geteuid() != 0 { // root writes into a folder that allows nobody
				if err := os.Chmod(shop, 0o500); err != nil {
					t.Fatal(err)
				}
				ends()
				if err := os.Chmod(shop, 0o755); err != nil {
					t.Fatal(err)
				}
				if data, err := os.ReadFile(token); err != nil || string(data) != "refused" || !fileIs(env, "A=s3cret-1\nOWN=s3cret-own\n")() {
					t.Errorf("the values are still there, so the token has to stay for the next start: %v", err)
				}
			}
			ends()
			if n := len(g.router.Welcomed()); n != welcomes {
				t.Errorf("%d more welcomes", n-welcomes)
			}
			if !fileIs(env, tc.want)() {
				data, _ := os.ReadFile(env)
				t.Errorf("the file is %q, want %q", data, tc.want)
			}
			if _, err := os.Stat(token); !os.IsNotExist(err) {
				t.Errorf("the refused token stays: %v", err)
			}
			_, err := os.Stat(filepath.Join(state, "values", "key"))
			if removed := name == "removed"; removed != os.IsNotExist(err) {
				t.Errorf("the key: %v", err)
			}
		})
	}
}

// values.md §5.6, §6.5, §6.7: a session is asked for its project's values once, before any agent. After the yes the agent
// reads the newest ones in its first moment, each time, also where the project's folder comes only then; and what it says of
// them leaves the machine without the values, also when it says one that came a moment ago.
func TestTheAgentFindsItsValues(t *testing.T) {
	g, h, shop, _ := valuesRig(t)
	h.unasked = true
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
	eventually(t, "the question", func() bool { return len(failures()) == 1 })
	raw, err := json.Marshal(failures()[0].Error)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"trust_required", `"group":"values"`, `"name":"1 value in 1 file"`, `"root":"shop"`, `"agentTrusted":false`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the question lacks %s: %s", want, raw)
		}
	}
	if len(found) != 0 {
		t.Fatal("an agent started before the answer")
	}

	h.mu.Lock()
	h.unasked = false
	h.mu.Unlock()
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
	said := agentstate.SecretToken("s3cret-of-start-19")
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
	eventually(t, "what the last agent said", func() bool { return strings.Contains(sent(), said) })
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
