package runner

import (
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// The enrollment of enroll.go in the runner that is at work (auth.md §3.1, machine.md §1.4 and §6.5).

const joinCode = "lfe_FAKE-code"

func hubJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func whoIs(dir, state string) func() bool {
	return func() bool { w, _ := ReadWho(dir); return w.State == state }
}

func TestAServerWaitsForTheYesAndIsHealthy(t *testing.T) {
	g := newRig(t, func(e *Env) { e.MachineToken, e.EnrollCode, e.HostName = "", joinCode, "build-box.example.com" })
	state := filepath.Join(g.data, "state")
	writeTestFile(t, filepath.Join(state, "health.json"), `{"ts":1,"state":"ready","agentHome":"/home/was"}`)
	var asked, yes atomic.Int32
	var claim atomic.Value
	g.router.Handle("POST /v1/enroll", func(w http.ResponseWriter, r *http.Request) {
		var req contract.EnrollRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		who, err := ReadWho(state)
		if n := asked.Add(1); err != nil || req.Hostname != "build-box" || req.AppVersion != "0.1.0" || req.OS != contract.OSLinux || (n > 1 && (who.State != WhoAsks || who.Word != "K7QM" || claim.Load() != req.Claim)) {
			t.Errorf("request %d: %+v, who %+v, %v", n, req, who, err)
		}
		claim.Store(req.Claim)
		if yes.Load() == 0 {
			hubJSON(w, 202, contract.EnrollWaitingResponse{Waiting: true, Word: "K7QM", RetryAfterMs: 20, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
			return
		}
		hubJSON(w, 201, contract.EnrollResponse{DeploymentID: "dep_01test", Device: contract.Device{DeviceID: "dev_01test"}, Token: "lfd_FAKE-enrolled"})
	})
	g.run(t)
	health := g.opts.Env.Data + "/state/health.json"
	eventually(t, "healthy while it waits", func() bool { return CheckHealth(health, time.Now()) == nil })
	if h := g.health(t); h.State != StateStarting || h.AgentHome != "/home/was" || len(g.router.Hellos()) != 0 {
		t.Fatalf("while it waits: %+v", h)
	}
	yes.Store(1)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if who, err := ReadWho(state); err != nil || who.State != WhoConnected || who.Device != "dev_01test" || who.CodeHash == "" || g.router.Tokens()[0] != "lfd_FAKE-enrolled" {
		t.Fatalf("%+v %v", who, err)
	}
}

// A refused server asks nothing more, also after a restart, and tells the outer process, which keeps it up (machine.md §1.5).
// It is not healthy, although the run before it was.
func TestARefusedServerStaysUpAndSilent(t *testing.T) {
	g := newRig(t, func(e *Env) { e.MachineToken, e.EnrollCode = "", joinCode })
	health := filepath.Join(g.data, "state", "health.json")
	writeTestFile(t, health, fmt.Sprintf(`{"ts":%d,"state":"ready","routerConnected":true,"agentHome":"/home/was"}`, time.Now().UnixMilli()))
	var asked atomic.Int32
	g.router.Handle("POST /v1/enroll", func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		hubJSON(w, 401, contract.ErrorResponse{Error: contract.NewError(contract.CodeCodeInvalid, "no").Body()})
	})
	for range 2 {
		_, done := g.run(t)
		select {
		case err := <-done:
			if !errors.Is(err, ErrGone) {
				t.Fatalf("it ended with %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("it does not say that it was refused")
		}
		if who, err := ReadWho(filepath.Join(g.data, "state")); err != nil || who.State != WhoRefused {
			t.Fatalf("%+v %v", who, err)
		}
		if err := CheckHealth(health, time.Now()); err == nil || g.health(t).AgentHome != "/home/was" {
			t.Fatalf("%v, %+v", err, g.health(t))
		}
		if asked.Load() != 1 || len(g.router.Hellos()) != 0 {
			t.Fatalf("%d requests, %d hellos", asked.Load(), len(g.router.Hellos()))
		}
	}
}

func TestAServerIsStoppedWhileItAsks(t *testing.T) {
	g := newRig(t, func(e *Env) { e.MachineToken, e.EnrollCode = "", joinCode })
	g.router.Handle("POST /v1/enroll", func(w http.ResponseWriter, _ *http.Request) {
		hubJSON(w, 202, contract.EnrollWaitingResponse{Waiting: true, Word: "K7QM", RetryAfterMs: 60000, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	})
	cancel, done := g.run(t)
	eventually(t, "asks", whoIs(filepath.Join(g.data, "state"), WhoAsks))
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A line pasted on a server whose old token the hub refuses: it waits for the yes with everything built already. It is
// healthy then, and a stop does not wait for the owner.
func TestAServerAtWorkWaitsForTheYes(t *testing.T) {
	g := newRig(t, func(e *Env) { e.MachineToken, e.EnrollCode = "", joinCode })
	state := filepath.Join(g.data, "state")
	writeTestFile(t, filepath.Join(state, "device-token"), "refused") // the fake router's 401 at the upgrade
	g.router.Handle("POST /v1/enroll", func(w http.ResponseWriter, _ *http.Request) {
		hubJSON(w, 202, contract.EnrollWaitingResponse{Waiting: true, Word: "K7QM", RetryAfterMs: 60000, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	})
	cancel, done := g.run(t)
	eventually(t, "asks", whoIs(state, WhoAsks))
	eventually(t, "healthy", func() bool { return CheckHealth(filepath.Join(state, "health.json"), time.Now()) == nil })
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it does not stop")
	}
}

func TestAServerFromBeforeSaysThatItIsConnected(t *testing.T) {
	g := newRig(t, nil)
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if who, err := ReadWho(filepath.Join(g.data, "state")); err != nil || who != (Who{State: WhoConnected, Device: "dev_01test"}) {
		t.Fatalf("%+v %v", who, err)
	}
	if _, err := os.Stat(filepath.Join(g.data, "state", "claim")); !os.IsNotExist(err) {
		t.Fatalf("a claim without a code: %v", err)
	}
}

func TestATokenThatIsRefusedForGood(t *testing.T) {
	ctx, dir, log := context.Background(), filepath.Join(t.TempDir(), "state"), slog.New(slog.DiscardHandler)
	tk := newTokens(secrets.FileStore{Dir: dir}, Env{MachineToken: "lfd_FAKE-env"}, nil, log)
	if err := tk.resolve(ctx); err != nil || tk.onUnauthorized(ctx) {
		t.Fatalf("%v", err)
	}
	if who, err := ReadWho(dir); err != nil || who != (Who{State: WhoRefused}) {
		t.Fatalf("%+v %v", who, err)
	}
	// It came in with a code, and the owner removed it later: the code is not asked again, also after a restart.
	asked := 0
	hub := &Enrollment{Dir: dir, Enroll: func(context.Context, string, string, string) (routerapi.EnrollAnswer, error) {
		if asked++; asked > 1 {
			return routerapi.EnrollAnswer{}, contract.NewError(contract.CodeCodeInvalid, "no")
		}
		return routerapi.EnrollAnswer{Server: &contract.EnrollResponse{Token: "lfd_FAKE-enrolled", Device: contract.Device{DeviceID: "dev_1"}}}, nil
	}}
	enroll := func(ctx context.Context, code string) (string, error) {
		res, err := hub.Run(ctx, code)
		return res.Token, err
	}
	for range 2 {
		tk = newTokens(secrets.FileStore{Dir: dir}, Env{EnrollCode: "lfe_FAKE"}, enroll, log)
		err := tk.resolve(ctx)
		if err == nil && tk.onUnauthorized(ctx) {
			t.Fatal("went on")
		}
		if who, werr := ReadWho(dir); werr != nil || who.State != WhoRefused || asked != 1 {
			t.Fatalf("%v: %+v %v, %d requests", err, who, werr, asked)
		}
	}
}

// ofTheOldHub fills a state directory as a server of the deployment has it, and returns its names.
func ofTheOldHub(t *testing.T, state, deployment string) []string {
	t.Helper()
	for name, text := range map[string]string{"sync.db": "old", "sync.db-wal": "old", "agentstate/base/x": "old", "leases.json": "{}", "owner.json": "{}",
		"agent-sign-in.json": "{}", "values/key": "mine", "kept/files/2026-12-30 114912/notes.md": "kept for a person", "claim": "damaged", "who": `{"state":"connected","device":"dev_old"}`} {
		writeTestFile(t, filepath.Join(state, name), text)
	}
	if err := saveWelcome(filepath.Join(state, "welcome.json"), welcomeState{Spaces: []contract.Space{}, DeploymentID: deployment, DeviceID: "dev_old"}); err != nil {
		t.Fatal(err)
	}
	return namesIn(t, state)
}

func namesIn(t *testing.T, dir string) []string {
	t.Helper()
	all, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, f := range all {
		names = append(names, f.Name())
	}
	return names
}

// D-634: the state of another hub is gone before the runner keeps the new one's token, in a runner that starts and in one
// that is at work, which then ends at once. The same hub changes nothing.
func TestAnotherHubStartsWithAnEmptyState(t *testing.T) {
	const own = "lfd_FAKE-enrolled"
	for name, tc := range map[string]struct {
		last   string
		atWork bool
	}{
		"another hub, at the start": {last: "dep_old"}, "another hub, at work": {last: "dep_old", atWork: true},
		"the same hub, at the start": {last: "dep_01test"}, "the same hub, at work": {last: "dep_01test", atWork: true}, "a state without a name": {},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t, func(e *Env) { e.MachineToken, e.EnrollCode = "", joinCode })
			state := filepath.Join(g.data, "state")
			before := ofTheOldHub(t, state, tc.last)
			if tc.atWork {
				writeTestFile(t, filepath.Join(state, "device-token"), "refused")
			}
			g.router.Handle("POST /v1/enroll", func(w http.ResponseWriter, _ *http.Request) {
				if got := namesIn(t, state); !slices.Contains(got, "sync.db") {
					t.Errorf("gone before the hub let it in: %q", got)
				}
				hubJSON(w, 201, contract.EnrollResponse{DeploymentID: "dep_01test", Device: contract.Device{DeviceID: "dev_01test"}, Token: own})
			})
			var atExit atomic.Value
			g.opts.Exit = func(status int) {
				token, _ := os.ReadFile(filepath.Join(state, "device-token"))
				if status != 1 || string(token) != own {
					t.Errorf("status %d with token %q", status, token)
				}
				atExit.Store(namesIn(t, state))
			}
			another := tc.last == "dep_old"
			cancel, done := g.run(t)
			if another && tc.atWork {
				if err := <-done; !errors.Is(err, ErrStopped) {
					t.Fatalf("Run: %v", err)
				}
				// The health loop of this test's fast runner can write its file once more.
				got := slices.DeleteFunc(atExit.Load().([]string), func(n string) bool { return strings.Contains(n, "health.json") })
				if !slices.Equal(got, []string{"claim", "device-token", "kept", "values", "who"}) {
					t.Fatalf("at the exit: %q", got)
				}
				return
			}
			eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
			cancel()
			<-done
			if atExit.Load() != nil {
				t.Fatal("it ended the process")
			}
			after := namesIn(t, state)
			for _, n := range before {
				keeps := !another || n == "claim" || n == "who" || n == "values" || n == "kept" || n == "welcome.json"
				if n == "leases.json" || n == "owner.json" || n == "agentstate" {
					continue // the runner may make its own again
				}
				if keeps != slices.Contains(after, n) {
					t.Errorf("%s kept: %v, want %v", n, !keeps, keeps)
				}
			}
			if key, _ := os.ReadFile(filepath.Join(state, "values", "key")); len(key) == 0 {
				t.Error("the values are gone")
			}
		})
	}
}

// The same for a server that its owner's list brings to another workspace: its keys and that list stay. The next start knows the
// workspace by the list, whatever the hub calls itself.
func TestAnotherWorkspaceStartsWithAnEmptyState(t *testing.T) {
	for last, goes := range map[string]bool{"dep_old": true, signtest.Workspace: false, "": false} {
		t.Run("from "+last, func(t *testing.T) {
			g, _, book, _ := listed(t)
			state := filepath.Join(g.data, "state")
			ofTheOldHub(t, state, last)
			g.router.Handle("POST /v1/trust/token", func(w http.ResponseWriter, _ *http.Request) {
				hubJSON(w, 201, map[string]any{"token": machineToken})
			})
			cancel, done := g.run(t)
			eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
			cancel()
			<-done
			after := namesIn(t, state)
			if slices.Contains(after, "sync.db") == goes {
				t.Errorf("the state of the workspace before is there: %v, want %v", !goes, goes)
			}
			for _, n := range []string{"trust", "values", "kept"} {
				if !slices.Contains(after, n) {
					t.Errorf("%s is gone", n)
				}
			}
			if w, _, err := loadWelcome(filepath.Join(state, "welcome.json")); err != nil || w.DeploymentID != signtest.Workspace || book.Me() == "" {
				t.Errorf("the state is now of %q, %v, and the server is %q on its list", w.DeploymentID, err, book.Me())
			}
		})
	}
}

// A cut at any place of the deletion leaves a state that says which hub it is of, or none: never a rest of the old one that
// the next start takes for its own.
func TestACutWhileTheOldHubsStateGoes(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	ofTheOldHub(t, state, "dep_old")
	inWay := filepath.Join(state, "sync.db-wal")
	if err := os.Remove(inWay); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(inWay, "x"), "old")
	if err := os.Chmod(inWay, 0o500); err != nil { // its deletion fails
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(inWay, 0o700) })
	if err := forgetHub(state); err == nil {
		t.Skip("this user can delete everything")
	}
	if w, ok, err := loadWelcome(filepath.Join(state, "welcome.json")); err != nil || !ok || w.DeploymentID != "dep_old" {
		t.Fatalf("after the cut: %+v %v %v", w, ok, err)
	}
	if err := os.Chmod(inWay, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := forgetHub(state); err != nil {
		t.Fatal(err)
	}
	if got := namesIn(t, state); !slices.Equal(got, []string{"claim", "kept", "values", "who"}) {
		t.Fatalf("left %q", got)
	}
}

// The agents that the last owner added go with his hub: their copies, what they wrote down, and above all his keys.
func TestTheOldHubsAgentsGo(t *testing.T) {
	data := t.TempDir()
	state := filepath.Join(data, "state")
	ofTheOldHub(t, state, "dep_old")
	if err := KeyStore(Env{Data: data}).Set(t.Context(), contract.AgentKeyAccount("gemini", "GEMINI_API_KEY"), "FAKE-key-of-the-last-owner"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"agents/gemini/1/bin", "agent-records/gemini/trust.json", "handovers/ses_1.md", "claude/2/claude"} {
		writeTestFile(t, filepath.Join(data, f), "old")
	}
	if err := forgetHub(state); err != nil {
		t.Fatal(err)
	}
	if got := namesIn(t, data); !slices.Equal(got, []string{"claude", "state"}) {
		t.Fatalf("left %q", got)
	}
}

// A copied server is a server of its own to the hub: its claim is another than the first one's.
func TestACopiedServerHasAClaimOfItsOwn(t *testing.T) {
	g := newRig(t, nil)
	state := filepath.Join(g.data, "state")
	first, err := (&Enrollment{Dir: state}).claim()
	if err != nil {
		t.Fatal(err)
	}
	if err := config.WriteFileAtomic(filepath.Join(state, "who"), []byte(`{"state":"connected","device":"dev_first"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	atExchange := make(chan string, 1)
	copied, _ := g.onACopy(t, 1, func() {
		raw, _ := os.ReadFile(filepath.Join(state, "claim"))
		who, _ := ReadWho(state)
		atExchange <- string(raw) + " " + who.Device
	})
	copied()
	g.run(t)
	eventually(t, "the new device at work", func() bool {
		toks := g.router.Tokens()
		return len(toks) > 0 && toks[len(toks)-1] == ownToken && g.health(t).State == StateReady
	})
	if got := <-atExchange; got == first+" " || len(got) != len(first)+1 {
		t.Fatalf("claim and device at the exchange: %d characters, the first one's: %v", len(got), got == first+" ")
	}
}
