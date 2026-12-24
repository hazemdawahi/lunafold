package runner

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
)

// valuesHub answers the two routes of a machine with one file, sealed for the key that its hello brought.
type valuesHub struct {
	mu      sync.Mutex
	key     string
	version int64
	text    string
	refuse  map[string]any // the details of a 401
	asks    int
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
	r.Handle("GET /v1/values/mine", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, func() any {
			h.asks++
			yes := contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: "dep_01test", PasskeyID: "psk_1", Nonce: "n"}
			return contract.MyValuesResponse{Files: []contract.MyValuesFile{{ValuesFileRef: valuesRef, Version: h.version}}, Ended: []contract.ValuesFileRef{},
				Yeses: []contract.ValuesYes{{YesID: "yes_1", Statement: yes.Text()}}}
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
	g, h, logs = newRig(t, nil), &valuesHub{version: 1, text: "A=s3cret-1\n"}, &lockedBuffer{}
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

// The space gets another folder while the runner serves (machine.md §1.3). Sessions still run in the old one until file sync
// has moved, so no environment file is touched before that; then the values are in the new folder and not in the old one.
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
