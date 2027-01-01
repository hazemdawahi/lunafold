package runner

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/ports"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

const machineToken = "lfd_FAKE-machine-token"

type rig struct {
	router *fakews.Router
	data   string
	root   string
	syncer *fakes.Syncer
	agent  *fakes.AgentState
	opts   Options
}

func newRig(t *testing.T, edit func(*Env)) *rig {
	t.Helper()
	dir := t.TempDir()
	g := &rig{router: fakews.New(t), data: filepath.Join(dir, "data"), root: filepath.Join(dir, "root"), syncer: fakes.NewSyncer(), agent: fakes.NewAgentState()}
	rewrite := contract.PathModeRewrite
	env := Env{RouterURL: g.router.URL, MachineToken: machineToken, Provider: "local", Data: g.data, Home: filepath.Join(dir, "home"),
		PathMode: &rewrite, LogLevel: slog.LevelInfo, Fly: map[string]string{},
		Credential: &contract.AgentCredential{Kind: contract.AuthSubscription, Value: "sk-ant-oat01-FAKE-credential"}}
	if edit != nil {
		edit(&env)
	}
	no := false
	manifests := filepath.Join(dir, "manifests")
	writeTestFile(t, filepath.Join(manifests, "claude-code", "package-lock.json"), `{"lockfileVersion":3}`)
	writeTestFile(t, filepath.Join(manifests, "acp", "package-lock.json"), `{"lockfileVersion":3}`)
	g.opts = Options{BigFiles: true, Env: env, Version: "0.1.0", Logger: slog.New(slog.DiscardHandler), Chown: &no, PathRoot: g.root,
		ClaudeImageVersion: func(context.Context) (string, error) { return "2.1.347 (Claude Code)", nil },
		InstallClaude:      func(context.Context, string, string) error { return os.ErrPermission },
		InstallLocked:      func(_ context.Context, pkg, prefix string) error { return fakeLockedInstall(pkg, prefix) },
		ManifestDir:        manifests,
		ReadSockets:        func() ([]ports.Socket, error) { return nil, nil }, // never what runs on the developer's computer
		InstallRetry:       []time.Duration{10 * time.Millisecond},
		StopBudget:         2 * time.Second, HealthEvery: 20 * time.Millisecond, IdleCheck: 10 * time.Millisecond,
		Components: node.Components{
			Storage: func(node.StorageOptions) (contract.Storage, error) {
				return fakes.NewStorage("dev_01test", "m", nil), nil
			},
			Syncer:    func(contract.SyncDeps) (contract.Syncer, error) { return g.syncer, nil },
			AgentSync: func(contract.AgentDeps) (contract.AgentStateSync, error) { return g.agent, nil },
			Adapter: func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) {
				return fakes.NewAdapter(), nil
			},
			Tokenizer: func(p contract.PathProfile, _ ...string) (contract.Tokenizer, error) {
				return fakes.NewTokenizer(p), nil
			},
		},
		TuneWS: func(c *wsclient.Config) { c.ReconnectBase, c.ReconnectMax = 5*time.Millisecond, 20*time.Millisecond }}
	return g
}

// onList puts the server on a list, as every one is that starts without sessions: M[0] is its owner's computer and M[1] itself.
func (g *rig) onList(t *testing.T) *signtest.World {
	t.Helper()
	w := signtest.New(t, contract.KindComputer, contract.KindServer)
	if err := os.CopyFS(filepath.Join(g.data, "state"), os.DirFS(w.M[1].Dir)); err != nil {
		t.Fatal(err)
	}
	return w
}

func (g *rig) run(t *testing.T) (cancel func(), done chan error) {
	t.Helper()
	ctx, cancelFn := context.WithCancel(context.Background())
	done = make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		done <- Run(ctx, g.opts)
		close(finished)
	}()
	t.Cleanup(func() {
		cancelFn()
		select {
		case <-finished:
		case <-time.After(20 * time.Second):
			t.Error("runner did not stop")
		}
	})
	return cancelFn, done
}

func (g *rig) health(t *testing.T) Health {
	t.Helper()
	var h Health
	data, err := os.ReadFile(filepath.Join(g.data, "state", "health.json"))
	if err == nil {
		err = json.Unmarshal(data, &h)
	}
	if err != nil {
		return Health{}
	}
	return h
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRunnerServesAndStopsOnSIGTERM(t *testing.T) {
	g := newRig(t, nil)
	cancel, done := g.run(t)
	eventually(t, "ready", func() bool { h := g.health(t); return h.State == StateReady && h.RouterConnected })
	if err := CheckHealth(filepath.Join(g.data, "state", "health.json"), time.Now()); err != nil {
		t.Fatalf("health: %v", err)
	}
	h := g.router.Hellos()[0]
	if h.Role != contract.DeviceMachine || h.PathMode == nil || *h.PathMode != contract.PathModeRewrite ||
		!slices.Equal(h.Capabilities, []contract.Capability{contract.CapabilitySetupSync, contract.CapabilityACP, contract.CapabilityAgentMode, contract.CapabilityOwnerYes, contract.CapabilityPower, contract.CapabilityAgents, contract.CapabilityPorts, contract.CapabilityData, contract.CapabilityJobs, contract.CapabilityKeepHere, contract.CapabilityJobStart}) ||
		h.Paths.Home != g.opts.Env.Home {
		t.Fatalf("hello %+v", h)
	}
	if g.router.Tokens()[0] != machineToken {
		t.Fatal("upgrade did not use the machine token")
	}
	if len(g.syncer.Spaces) != 0 || !hasCall(g.agent.Calls(), "SyncConfig") {
		t.Fatalf("setup: spaces %v calls %v", g.syncer.Spaces, g.agent.Calls())
	}
	for _, d := range []string{"state", "logs"} {
		st, err := os.Stat(filepath.Join(g.data, d))
		if err != nil || st.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", d, st, err)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no exit after SIGTERM")
	}
	sl := fakews.OfType[*contract.PresenceSleepingMsg](g.router)
	if len(sl) != 1 || sl[0].Reason != "shutdown" || sl[0].FlushBudgetMs != 2000 {
		t.Fatalf("presence.sleeping %+v", sl)
	}
	if g.health(t).State != StateDraining {
		t.Fatalf("health after stop %+v", g.health(t))
	}
}

// A server says what it is made of, and lets hints wait while it has no work (stream.md §7.6).
func TestRunnerSaysItsHardwareAndLetsHintsWait(t *testing.T) {
	g := newRig(t, nil)
	g.run(t)
	eventually(t, "a status with the hardware and the free disk", func() bool {
		all := fakews.OfType[*contract.DeviceStatusMsg](g.router)
		if len(all) == 0 {
			return false
		}
		st := all[len(all)-1].Status
		return st.Hardware != nil && st.Hardware.CPUs != nil && st.Hardware.DiskBytes != nil && st.DiskFreeBytes != nil
	})
	for seq := range int64(3) {
		if err := g.router.Push(&contract.SyncHeadMsg{Namespace: "spc_1", Seq: seq + 1}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the first hint", func() bool { return g.syncer.Heads()["spc_1"] > 0 })
	time.Sleep(50 * time.Millisecond)
	if got := g.syncer.Heads()["spc_1"]; got != 1 {
		t.Errorf("hint %d passed; the later ones wait", got)
	}
}

func hasCall(calls []fakes.AgentCall, m string) bool {
	for _, c := range calls {
		if c.Method == m {
			return true
		}
	}
	return false
}

func TestIdleExitCountsAgainOnMachineBusy(t *testing.T) {
	g := newRig(t, func(e *Env) { e.IdleExit = 100 * time.Millisecond })
	var calls atomic.Int32
	g.router.On(contract.TypePresenceSleeping, func(contract.Message) (any, error) {
		if calls.Add(1) == 1 {
			return nil, contract.NewError(contract.CodeMachineBusy, "a session needs the machine")
		}
		return nil, nil
	})
	start := time.Now()
	_, done := g.run(t)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("idle exit: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no idle exit")
	}
	if calls.Load() != 2 || time.Since(start) < 200*time.Millisecond {
		t.Fatalf("presence.sleeping calls %d after %s", calls.Load(), time.Since(start))
	}
	if sl := fakews.OfType[*contract.PresenceSleepingMsg](g.router); sl[1].Reason != "shutdown" {
		t.Fatalf("idle reason %+v", sl[1])
	}
}

func TestEnrollmentKeepsTokenInState(t *testing.T) {
	g := newRig(t, func(e *Env) { e.MachineToken, e.EnrollCode = "", "lfe_FAKE-code" })
	var auth atomic.Value
	g.router.Handle("POST /v1/enroll", func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		var req contract.EnrollRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Code != "lfe_FAKE-code" || req.OS != contract.OSLinux {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(contract.EnrollResponse{DeploymentID: "dep_1", Token: "lfd_FAKE-enrolled"})
	})
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if auth.Load() != "" || g.router.Tokens()[0] != "lfd_FAKE-enrolled" {
		t.Fatalf("enroll auth %q, upgrade token used", auth.Load())
	}
	p := filepath.Join(g.data, "state", "device-token")
	st, err := os.Stat(p)
	data, _ := os.ReadFile(p)
	if err != nil || st.Mode().Perm() != 0o600 || string(data) != "lfd_FAKE-enrolled" {
		t.Fatalf("token file %v %v", st, err)
	}
}

func TestMirrorFirstStartReconnectsOnceWithLaptopPaths(t *testing.T) {
	g := newRig(t, func(e *Env) { e.PathMode, e.Provider = nil, "own" })
	laptop := &contract.PathProfile{Home: "/Users/sam", Spaces: map[string]string{"spc_1": "/Users/sam/proj", "spc_2": "/Volumes/ext/x"}, UID: 501}
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Settings.PathMode = contract.PathModeMirror
		w.LaptopPaths = laptop
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "proj", DavName: "proj"}, {SpaceID: "spc_2", Name: "x", DavName: "x"}}
	})
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	hellos := g.router.Hellos()
	if len(hellos) != 2 {
		t.Fatalf("hellos %d", len(hellos))
	}
	if hellos[0].Paths.Home != "/home/luna" || *hellos[0].PathMode != contract.PathModeRewrite {
		t.Fatalf("first hello %+v", hellos[0].Paths)
	}
	p := hellos[1].Paths
	if *hellos[1].PathMode != contract.PathModeMirror || p.Home != "/Users/sam" || p.Spaces["spc_1"] != "/Users/sam/proj" ||
		p.Spaces["spc_2"] != "/work/x" || p.TmpRoot != "/private/tmp/claude-1000" || p.UID != 1000 {
		t.Fatalf("mirror hello %+v", p)
	}
	for _, d := range []string{"Users/sam/.claude", "Users/sam/proj", "work/x"} {
		if st, err := os.Stat(filepath.Join(g.root, d)); err != nil || !st.IsDir() {
			t.Fatalf("%s not created: %v", d, err)
		}
	}
	if len(g.syncer.Spaces) != 2 || g.syncer.Profile.Home != "/Users/sam" {
		t.Fatalf("syncer %+v", g.syncer.Spaces)
	}
	ok := g.router.WaitFor(5*time.Second, func(ms []contract.Message) bool {
		for _, m := range ms {
			if ds, ok := m.(*contract.DeviceStatusMsg); ok {
				for _, w := range ds.Status.Warnings {
					if w.Code == contract.WarnMirrorUnavailable && w.Details["path"] == "/Volumes/ext/x" {
						return true
					}
				}
			}
		}
		return false
	})
	if !ok {
		t.Fatal("mirror_unavailable not reported")
	}
	var ws welcomeState
	data, _ := os.ReadFile(filepath.Join(g.data, "state", "welcome.json"))
	if json.Unmarshal(data, &ws) != nil || ws.LaptopPaths == nil || ws.PathMode != contract.PathModeMirror {
		t.Fatalf("welcome.json %s", data)
	}
}

func TestSecondStartSendsPersistedMirrorProfile(t *testing.T) {
	g := newRig(t, func(e *Env) { e.PathMode, e.Provider = nil, "own" })
	ws := welcomeState{PathMode: contract.PathModeMirror, LaptopPaths: &contract.PathProfile{Home: "/Users/sam", Spaces: map[string]string{"spc_1": "/Users/sam/p"}},
		Spaces: []contract.Space{{SpaceID: "spc_1", DavName: "p"}}}
	if err := os.MkdirAll(filepath.Join(g.data, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := saveWelcome(filepath.Join(g.data, "state", "welcome.json"), ws); err != nil {
		t.Fatal(err)
	}
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Settings.PathMode = contract.PathModeRewrite // a later change applies at the next start only
		w.LaptopPaths, w.Spaces = ws.LaptopPaths, ws.Spaces
	})
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if hs := g.router.Hellos(); len(hs) != 1 || hs[0].Paths.Home != "/Users/sam" || *hs[0].PathMode != contract.PathModeMirror {
		t.Fatalf("hellos %+v", hs)
	}
}

func TestSpawnOptionsOnTheMachine(t *testing.T) {
	r := &runner{env: Env{Credential: &contract.AgentCredential{Kind: contract.AuthAPIKey, Value: "sk-ant-api03-FAKE"}},
		versions: &claudeVersions{exe: "/data/claude/2.1.400/node_modules/.bin/claude"}}
	mirror := contract.PathModeMirror
	r.mode = &mirror
	r.layout = computeLayout(mirror, &contract.PathProfile{Home: "/Users/sam"}, nil, machineBase())
	o, err := r.spawn(contract.SpawnOptions{Cwd: "/Users/sam/p", ConfigDir: "/should/not/pass"})
	if err != nil || o.Home != "/Users/sam" || o.ConfigDir != "" || o.TmpDir != "/private/tmp" || o.Credential.Kind != contract.AuthAPIKey ||
		o.Executable != "/data/claude/2.1.400/node_modules/.bin/claude" {
		t.Fatalf("spawn %+v %v", o, err)
	}
	rewrite := contract.PathModeRewrite
	r.mode = &rewrite
	if o, _ := r.spawn(contract.SpawnOptions{}); o.TmpDir != "" {
		t.Fatalf("rewrite tmp %q", o.TmpDir)
	}
}

func TestRunnerRotatesItsTokenOnce(t *testing.T) {
	g := newRig(t, nil)
	var rotations atomic.Int32
	g.router.Handle("POST /v1/devices/dev_01test/rotate-token", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+machineToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		rotations.Add(1)
		_ = json.NewEncoder(w).Encode(contract.TokenResponse{Token: "lfd_FAKE-rotated"})
	})
	g.run(t)
	eventually(t, "reconnect with the rotated token", func() bool {
		toks := g.router.Tokens()
		return len(toks) == 2 && toks[1] == "lfd_FAKE-rotated"
	})
	data, err := os.ReadFile(filepath.Join(g.data, "state", "device-token"))
	if err != nil || string(data) != "lfd_FAKE-rotated" || rotations.Load() != 1 {
		t.Fatalf("token file %q %v, rotations %d", data, err, rotations.Load())
	}
}
