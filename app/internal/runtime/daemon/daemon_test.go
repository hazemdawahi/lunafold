package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

const testToken = "lfd_FAKE-daemon-token"

type env struct {
	router  *fakews.Router
	paths   config.Paths
	secrets *fakes.Secrets
	syncer  *fakes.Syncer
	adapter *fakes.Adapter
	opts    Options
	spaceID string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root, err := os.MkdirTemp("", "lfd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	e := &env{router: fakews.New(t), paths: config.PathsIn(filepath.Join(root, ".lunafold")), secrets: fakes.NewSecrets(),
		syncer: fakes.NewSyncer(), adapter: fakes.NewAdapter()}
	now := time.Unix(1_800_000_000, 0)
	e.spaceID = contract.NewID(contract.IDPrefixSpace, now)
	cfg := contract.LaptopConfig{Version: 1, RouterURL: e.router.URL, DeploymentID: contract.NewID(contract.IDPrefixDeployment, now),
		DeviceID: contract.NewID(contract.IDPrefixDevice, now), DeviceName: "Test Mac",
		Spaces: []contract.LocalSpace{{SpaceID: e.spaceID, Path: filepath.Join(root, "work"), Name: "work"}},
		Agents: contract.AgentsConfig{Claude: contract.ClaudeAgentConfig{Enabled: true, AcpAdapter: config.AcpAdapterSpec}}, Plan: contract.PlanFree}
	if err := e.paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(e.paths.ConfigFile, cfg); err != nil {
		t.Fatal(err)
	}
	_ = e.secrets.Set(context.Background(), contract.KeychainDeviceToken, testToken)
	e.syncer.FlushSeqs[e.spaceID] = 42
	e.opts = testOptions(e.paths, root, e.secrets, e.syncer, e.adapter)
	return e
}

func testOptions(paths config.Paths, home string, secrets contract.SecretStore, syncer contract.Syncer, adapter contract.AgentAdapter) Options {
	return Options{BigFiles: true, Paths: paths, Home: home, UID: os.Getuid(), Version: "0.1.0", Secrets: secrets, TestHooks: true, rights: func() (bool, error) { return false, nil },
		Logger: slog.New(slog.DiscardHandler), Env: []string{"TEMP=" + home}, // every PC has it
		Components: node.Components{
			Storage: func(node.StorageOptions) (contract.Storage, error) {
				return fakes.NewStorage("dev_01test", "t", nil), nil
			},
			Syncer:    func(contract.SyncDeps) (contract.Syncer, error) { return syncer, nil },
			AgentSync: func(contract.AgentDeps) (contract.AgentStateSync, error) { return fakes.NewAgentState(), nil },
			Adapter:   func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) { return adapter, nil },
			Tokenizer: func(p contract.PathProfile, _ ...string) (contract.Tokenizer, error) {
				return fakes.NewTokenizer(p), nil
			},
		},
		Doctor: DoctorProbes{Command: func(context.Context, string, ...string) (string, error) { return "v22.22.0\n", nil }},
		TuneWS: func(c *wsclient.Config) { c.ReconnectBase, c.ReconnectMax = 5*time.Millisecond, 20*time.Millisecond }}
}

// start runs the daemon; done receives Run's result once.
func (e *env) start(t *testing.T) (*control.Client, chan error) {
	t.Helper()
	done := make(chan error, 1)
	finished := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		err := Run(ctx, e.opts)
		done <- err
		close(finished)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(30 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	c := control.NewClient(e.paths.Socket)
	waitFor(t, func() bool {
		st, err := c.Status(context.Background())
		return err == nil && st.Router.Connected
	})
	return c, done
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Minute) // a busy Mac with three processors takes its time
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRunNeedsConfigAndToken(t *testing.T) {
	e := newEnv(t)
	o := e.opts
	o.Paths = config.PathsIn(filepath.Join(t.TempDir(), "none"))
	if err := Run(context.Background(), o); !errors.Is(err, ErrNotSetUp) {
		t.Fatalf("no config: %v", err)
	}
	_ = e.secrets.Delete(context.Background(), contract.KeychainDeviceToken)
	err := Run(context.Background(), e.opts)
	if err == nil || !strings.Contains(err.Error(), "run "+contract.SetupCommand("")) {
		t.Fatalf("no token: %v", err)
	}
}

func TestControlSocketRoutes(t *testing.T) {
	e := newEnv(t)
	e.router.Handle("GET /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.SessionsPage{Sessions: []contract.SessionSummary{{SessionID: "ses_1"}}})
	})
	e.router.Handle("PUT /v1/mode", func(w http.ResponseWriter, r *http.Request) {
		var req contract.SetModeRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(contract.ModeResponse{Mode: req.Mode, ChangedAt: 1})
	})
	c, _ := e.start(t)
	ctx := context.Background()
	st, err := c.Status(ctx)
	if err != nil || st.Version != "0.1.0" || st.DeviceID != "dev_01test" || len(st.Spaces) != 1 || !st.Awake {
		t.Fatalf("status %+v %v", st, err)
	}
	h, caps, tmp := e.router.Hellos()[0], 16, "claude-"+strconv.Itoa(os.Getuid())
	if contract.HostOS() == contract.OSWindows {
		caps, tmp = 14, "claude" // without `power` and `forwards` (D-762, D-529), and there is no uid
	}
	if h.Paths.Spaces[e.spaceID] == "" || filepath.Base(h.Paths.TmpRoot) != tmp || len(h.Capabilities) != caps || slices.Contains(h.Capabilities, contract.CapabilityPower) != (caps == 16) || slices.Contains(h.Capabilities, contract.CapabilityForwards) != (caps == 16) || !slices.Contains(h.Capabilities, contract.CapabilityData) || !slices.Contains(h.Capabilities, contract.CapabilityDataRelay) || !slices.Contains(h.Capabilities, contract.CapabilityJobs) || !slices.Contains(h.Capabilities, contract.CapabilityJobStart) || !slices.Contains(h.Capabilities, contract.CapabilitySetupSync) ||
		!slices.Contains(h.Capabilities, contract.CapabilityAgents) || !slices.Contains(h.Capabilities, contract.CapabilityAgentMode) || !slices.Contains(h.Capabilities, contract.CapabilityOwnerYes) || !slices.Contains(h.Capabilities, contract.CapabilityValues) || !slices.Contains(h.Capabilities, contract.CapabilityKeepHere) {
		t.Fatalf("hello %+v", h)
	}
	if s, err := c.Sessions(ctx); err != nil || len(s) != 1 {
		t.Fatalf("sessions %v %v", s, err)
	}
	if m, err := c.SetMode(ctx, contract.ModeCloud); err != nil || m.Mode != contract.ModeCloud {
		t.Fatalf("mode %v %v", m, err)
	}
	heads, err := c.Flush(ctx, nil)
	if err != nil || heads[e.spaceID] != 42 {
		t.Fatalf("flush %v %v", heads, err)
	}
	unknown := "spc_unknown"
	if _, err := c.Flush(ctx, &unknown); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("flush unknown space: %v", err)
	}
	for _, a := range []string{"pause", "resume", "rescan"} {
		if err := c.SyncControl(ctx, a, nil); err != nil {
			t.Fatalf("%s: %v", a, err)
		}
	}
	rep, err := c.Hook(ctx, "SessionStart", []byte(`{"session_id":"ses_1"}`))
	if err != nil || rep.ExitCode != 0 || rep.Stdout != nil {
		t.Fatalf("hook without handler: %+v %v", rep, err)
	}
	checks, err := c.Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]contract.DoctorCheck{}
	for _, ch := range checks {
		byID[ch.ID] = ch
	}
	if !byID["keychain"].OK || !byID["node"].OK || !byID["daemon"].OK || !byID["router"].OK || !byID["config"].OK {
		t.Fatalf("doctor %+v", checks)
	}
}

func TestSleepWakeNetworkAndShutdown(t *testing.T) {
	e := newEnv(t)
	c, done := e.start(t)
	ctx := context.Background()
	if err := c.TestPower(ctx, contract.PowerWillSleep); err != nil {
		t.Fatal(err)
	}
	budget := int64(contract.SleepFlushBudgetMs)
	if contract.HostOS() == contract.OSWindows {
		budget = windowsTiming(engine.Timing{}).SleepBudget.Milliseconds()
	}
	sl := fakews.OfType[*contract.PresenceSleepingMsg](e.router)
	if len(sl) != 1 || sl[0].Reason != "system_sleep" || sl[0].FlushBudgetMs != budget {
		t.Fatalf("presence.sleeping %+v, want a budget of %d ms", sl, budget)
	}
	waitFor(t, func() bool { st, _ := c.Status(ctx); return !st.Router.Connected && !st.Awake })
	if err := c.TestPower(ctx, contract.PowerDidWake); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { st, _ := c.Status(ctx); return st.Router.Connected && st.Awake })
	if len(e.router.Hellos()) != 2 {
		t.Fatalf("hellos %d", len(e.router.Hellos()))
	}
	if err := c.TestNetwork(ctx, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { st, _ := c.Status(ctx); return !st.Router.Connected })
	if err := c.TestNetwork(ctx, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { st, _ := c.Status(ctx); return st.Router.Connected })
	if err := c.TestPower(ctx, "nap"); !contract.IsCode(err, contract.CodeBadRequest) {
		t.Fatalf("bad power event: %v", err)
	}
	if err := c.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("daemon did not stop after /v1/shutdown")
	}
	sl = fakews.OfType[*contract.PresenceSleepingMsg](e.router)
	if len(sl) != 2 || sl[1].Reason != "user" {
		t.Fatalf("shutdown presence.sleeping %+v", sl)
	}
	if _, err := os.Stat(e.paths.Socket); !os.IsNotExist(err) {
		t.Fatalf("socket left behind: %v", err)
	}
}

// keeper is an adapter that counts what it is asked to keep.
type keeper struct {
	*fakes.Adapter
	kept atomic.Int64
	err  error
}

func (k *keeper) KeepSessions(context.Context) error {
	k.kept.Add(1)
	return k.err
}

func (k *keeper) ReleaseSessions(context.Context) error { return nil }

// agents.md §4.7: a computer keeps its old conversations once the owner keeps older work on his computers, chosen before
// the start or during it, once a start, and also when it could not.
func TestKeepsOldConversationsWhenTheOwnerKeepsThem(t *testing.T) {
	for name, tc := range map[string]struct {
		atStart bool
		err     error
	}{"chosen before": {atStart: true}, "chosen while it runs": {}, "a file that cannot be written": {atStart: true, err: errors.New("no")}} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			k := &keeper{Adapter: e.adapter, err: tc.err}
			e.opts.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) { return k, nil }
			var settings contract.Settings
			e.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
				settings = w.Settings
				if tc.atStart {
					w.Settings.OlderWork = contract.OlderWorkMachines
				}
			})
			e.start(t)
			if !tc.atStart {
				if err := e.router.Push(&contract.SettingsChangedMsg{Settings: settings}); err != nil {
					t.Fatal(err)
				}
				if n := k.kept.Load(); n != 0 {
					t.Fatalf("asked %d times before he chose", n)
				}
			}
			for range 2 {
				settings.OlderWork = contract.OlderWorkMachines
				if err := e.router.Push(&contract.SettingsChangedMsg{Settings: settings}); err != nil {
					t.Fatal(err)
				}
			}
			waitFor(t, func() bool { return k.kept.Load() > 0 })
			if n := k.kept.Load(); n != 1 {
				t.Fatalf("asked %d times", n)
			}
		})
	}
}

func TestSecondDaemonRefused(t *testing.T) {
	e := newEnv(t)
	e.start(t)
	err := Run(context.Background(), e.opts)
	if !contract.IsCode(err, contract.CodeAlreadyExists) {
		t.Fatalf("second daemon: %v", err)
	}
}

func TestTokenReloadOnUnauthorized(t *testing.T) {
	e := newEnv(t)
	d := &Daemon{opts: e.opts, token: testToken}
	if d.reloadToken(context.Background()) {
		t.Fatal("unchanged token retried")
	}
	_ = e.secrets.Set(context.Background(), contract.KeychainDeviceToken, "lfd_FAKE-rotated")
	if !d.reloadToken(context.Background()) {
		t.Fatal("changed token not retried")
	}
	if tok, _ := d.currentToken(context.Background()); tok != "lfd_FAKE-rotated" {
		t.Fatal("token not replaced")
	}
}

type stubReview struct{ got []control.ReviewDecision }

func (s *stubReview) Reviews(context.Context) ([]control.ReviewItem, error) {
	return []control.ReviewItem{{Namespace: "spc_x", Path: "CLAUDE.md", Kind: "protected"}}, nil
}
func (s *stubReview) Change(context.Context, string, string) (control.ReviewChange, error) {
	return control.ReviewChange{}, nil
}
func (s *stubReview) Decide(_ context.Context, d control.ReviewDecision) error {
	s.got = append(s.got, d)
	return nil
}

// S13: config.json's overrides reach A1 and A2.
func TestConfigOverridesReachTheComponents(t *testing.T) {
	e := newEnv(t)
	three := int64(3)
	if err := config.Update(e.paths.ConfigFile, func(c *contract.LaptopConfig) error {
		c.Overrides = &contract.Overrides{UploadConcurrency: &three}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := make(chan [2]contract.Overrides, 1)
	var syncO contract.Overrides
	e.opts.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) { syncO = d.Overrides; return e.syncer, nil }
	e.opts.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) {
		got <- [2]contract.Overrides{syncO, d.Overrides}
		return fakes.NewAgentState(), nil
	}
	e.start(t)
	o := <-got
	if o[0].UploadConcurrency == nil || *o[0].UploadConcurrency != 3 || o[1].UploadConcurrency == nil || *o[1].UploadConcurrency != 3 {
		t.Fatalf("overrides %+v %+v", o[0], o[1])
	}
}

// config.md §1 (D-374): once the owner's yes stands, a laptop with no list of its own takes both of its modes, and one with
// a list only those the list names. A list that is written while the daemon runs counts too: it is the one switch that
// needs no router.
func TestTheLaptopsOwnListKeepsTheModesOfTheYesOff(t *testing.T) {
	for _, tc := range []struct {
		list, taken []string
		late        bool
	}{
		{list: nil, taken: contract.OwnerYesModes},
		{list: []string{"default", "acceptEdits", "plan"}},
		{list: []string{"bypassPermissions"}, taken: []string{"bypassPermissions"}},
		{list: []string{"default", "acceptEdits", "plan"}, late: true},
		{list: []string{}, late: true},
		{list: []string{"auto"}, taken: []string{"auto"}, late: true},
	} {
		e := newEnv(t)
		write := func() {
			if err := config.Update(e.paths.ConfigFile, func(c *contract.LaptopConfig) error { c.RemoteSessionModes = tc.list; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		if !tc.late {
			write()
		}
		k := ownertest.New(t, "psk_1")
		e.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
			w.Owner = ownertest.Proof(k.Yes(t, w.DeploymentID, e.router.URL, 10), k.Public(t))
		})
		e.start(t)
		if tc.late {
			write()
		}
		var taken []string
		for i, mode := range contract.OwnerYesModes {
			if err := e.router.Push(&contract.SessionCreateMsg{RequestID: "req_" + mode, Agent: "claude", SpaceID: "spc_none", AgentModeID: &mode,
				Lease: contract.Lease{SessionID: "req_" + mode, HolderDeviceID: "dev_01test", Epoch: 1, Kind: contract.RunnerACP, Status: contract.LeaseGranted}}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return len(fakews.OfType[*contract.SessionCreateFailedMsg](e.router)) > i }) // it has no such space
			if fakews.OfType[*contract.SessionCreateFailedMsg](e.router)[i].Error.Code != contract.CodeModeNotAllowed {
				taken = append(taken, mode)
			}
		}
		if !slices.Equal(taken, tc.taken) {
			t.Errorf("remoteSessionModes %v: takes %v, want %v", tc.list, taken, tc.taken)
		}
	}
}

func TestConfigReloadReviewAndGuards(t *testing.T) {
	e := newEnv(t)
	rv := &stubReview{}
	e.opts.Review = func(contract.Syncer) control.ReviewBackend { return rv }
	e.syncer.GuardsValue = []contract.LocalGuard{{SpaceID: e.spaceID, Reason: "batch_threshold", DeleteCount: 3}}
	c, _ := e.start(t)
	ctx := context.Background()
	st, _ := c.Status(ctx)
	if len(st.Guards) != 1 || st.Guards[0].DeleteCount != 3 {
		t.Fatalf("guards %+v", st.Guards)
	}
	items, err := c.Reviews(ctx)
	if err != nil || len(items) != 1 || items[0].Path != "CLAUDE.md" {
		t.Fatalf("reviews %v %v", items, err)
	}
	if err := c.Decide(ctx, control.ReviewDecision{Namespace: "spc_x", Path: "CLAUDE.md"}); err != nil || len(rv.got) != 1 {
		t.Fatalf("decide %v", err)
	}
	second := contract.NewID(contract.IDPrefixSpace, time.Unix(1_800_000_100, 0))
	time.Sleep(10 * time.Millisecond) // a new mtime
	if err := config.Update(e.paths.ConfigFile, func(c *contract.LaptopConfig) error {
		c.Spaces = append(c.Spaces, contract.LocalSpace{SpaceID: second, Path: filepath.Join(os.TempDir(), "second"), Name: "second", NeverSyncOverrides: []string{".env"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.syncer.FlushSeqs[second] = 9
	heads, err := c.Flush(ctx, &second)
	if err != nil || heads[second] != 9 {
		t.Fatalf("flush of a space added while running: %v %v", heads, err)
	}
}
