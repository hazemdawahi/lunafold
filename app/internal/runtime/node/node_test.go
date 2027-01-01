package node

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

const testToken = "lfd_FAKE-node-token"

type parts struct {
	router  *fakews.Router
	syncer  *fakes.Syncer
	agent   *fakes.AgentState
	adapter *fakes.Adapter
	hooks   *HookDeps
	tokens  []contract.PathProfile
	mu      sync.Mutex
}

// here is the path p of a test as this system has it: on a PC it is on a drive.
func here(p string) string {
	if runtime.GOOS == "windows" {
		return "C:" + filepath.FromSlash(p)
	}
	return p
}

func components(p *parts) Components {
	return Components{
		Storage: func(o StorageOptions) (contract.Storage, error) {
			return fakes.NewStorage("dev_01test", "test", nil), nil
		},
		Syncer:    func(contract.SyncDeps) (contract.Syncer, error) { return p.syncer, nil },
		AgentSync: func(contract.AgentDeps) (contract.AgentStateSync, error) { return p.agent, nil },
		Adapter: func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) {
			return p.adapter, nil
		},
		Tokenizer: func(pr contract.PathProfile, _ ...string) (contract.Tokenizer, error) {
			p.mu.Lock()
			p.tokens = append(p.tokens, pr)
			p.mu.Unlock()
			return fakes.NewTokenizer(pr), nil
		},
		Hooks: func(d HookDeps) (HookHandler, error) {
			p.hooks = &d
			return nil, nil
		},
	}
}

func laptopProfile() contract.PathProfile {
	return contract.PathProfile{Home: here("/Users/sam"), Spaces: map[string]string{"spc_1": here("/Users/sam/proj")},
		TmpRoot: here("/private/tmp/claude-501"), ClaudeConfigDir: here("/Users/sam/.claude"), UID: 501}
}

func newNode(t *testing.T, edit func(*Config)) (*Node, *parts) {
	t.Helper()
	p := &parts{router: fakews.New(t), syncer: fakes.NewSyncer(), agent: fakes.NewAgentState(), adapter: fakes.NewAdapter()}
	p.syncer.StatusValue = []contract.NamespaceSyncStatus{{Namespace: "spc_1", AppliedSeq: 7}}
	cfg := Config{Role: contract.DeviceLaptop, Version: "0.1.0", RouterURL: p.router.URL, DeviceID: "dev_cfg",
		Token:    func(context.Context) (string, error) { return testToken, nil },
		StateDir: t.TempDir(), AgentLogDir: t.TempDir(), Profile: laptopProfile(),
		Capabilities: []contract.Capability{contract.CapabilityACP, contract.CapabilityTUIHooks},
		Spaces: func() []contract.LocalSpace {
			return []contract.LocalSpace{{SpaceID: "spc_1", Path: here("/Users/sam/proj"), Name: "proj"}}
		},
		Components: components(p),
		TuneWS: func(c *wsclient.Config) {
			c.ReconnectBase, c.ReconnectMax = 5*time.Millisecond, 20*time.Millisecond
		}}
	cfg.Book = signing.Open(cfg.StateDir)
	if edit != nil {
		edit(&cfg)
	}
	n, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return n, p
}

func run(t *testing.T, n *Node) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- n.Run(ctx) }()
	var once sync.Once
	var err error
	stop = func() error {
		once.Do(func() {
			cancel()
			select {
			case err = <-done:
			case <-time.After(10 * time.Second):
				t.Error("Run did not return")
			}
		})
		return err
	}
	t.Cleanup(func() { _ = stop() })
	return stop
}

func waitWelcomed(t *testing.T, n *Node) {
	t.Helper()
	select {
	case <-n.Welcomed():
	case <-time.After(5 * time.Second):
		t.Fatal("no welcome")
	}
	deadline := time.Now().Add(5 * time.Second)
	for n.WS.State() != contract.ConnReady {
		if time.Now().After(deadline) {
			t.Fatal("socket not ready")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestHelloCarriesProfileHeadsAgentsAndCapabilities(t *testing.T) {
	n, p := newNode(t, nil)
	run(t, n)
	waitWelcomed(t, n)
	hellos := p.router.Hellos()
	if len(hellos) != 1 {
		t.Fatalf("hellos %d", len(hellos))
	}
	h := hellos[0]
	if h.Role != contract.DeviceLaptop || h.AppVersion != "0.1.0" || h.PathMode != nil || len(h.InstanceID) != 26 {
		t.Fatalf("hello %+v", h)
	}
	if h.Paths.Home != here("/Users/sam") || h.Paths.Spaces["spc_1"] != here("/Users/sam/proj") || h.Paths.UID != 501 {
		t.Fatalf("paths %+v", h.Paths)
	}
	if h.Heads["spc_1"] != 7 || h.Held == nil || len(h.Held) != 0 {
		t.Fatalf("heads %v held %v", h.Heads, h.Held)
	}
	if len(h.Agents) != 1 || h.Agents[0].Agent != "claude" {
		t.Fatalf("agents %+v", h.Agents)
	}
	if strings.Join(capStrings(h.Capabilities), ",") != "setup_sync,acp,tui_hooks" {
		t.Fatalf("capabilities %v", h.Capabilities)
	}
	if got := p.router.Tokens(); len(got) != 1 || got[0] != testToken {
		t.Fatal("upgrade did not carry the device token")
	}
}

func capStrings(cs []contract.Capability) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = string(c)
	}
	return out
}

// stream.md §5 (D-133): a machine's hello carries setup from Config.Setup, read anew for every hello; a laptop's
// hello (no Setup) leaves the field out.
func TestHelloCarriesSetup(t *testing.T) {
	var done atomic.Bool
	n, p := newNode(t, func(c *Config) {
		c.Setup = func() contract.SetupState {
			if done.Load() {
				return contract.SetupDone
			}
			return contract.SetupRunning
		}
	})
	run(t, n)
	waitWelcomed(t, n)
	done.Store(true)
	n.WS.Reconnect()
	deadline := time.Now().Add(5 * time.Second)
	for len(p.router.Hellos()) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("no second hello")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if hs := p.router.Hellos(); hs[0].Setup != contract.SetupRunning || hs[1].Setup != contract.SetupDone {
		t.Fatalf("setup %q then %q, want running then done", hs[0].Setup, hs[1].Setup)
	}

	laptop, lp := newNode(t, nil)
	run(t, laptop)
	waitWelcomed(t, laptop)
	raw, err := json.Marshal(lp.router.Hellos()[0])
	if err != nil || strings.Contains(string(raw), `"setup"`) {
		t.Fatalf("a hello without Config.Setup carries setup: %s %v", raw, err)
	}
}

func TestWelcomeAndSettingsChanged(t *testing.T) {
	var got []contract.Settings
	var mu sync.Mutex
	n, p := newNode(t, func(c *Config) {
		c.OnSettings = func(s contract.Settings, _ contract.Caps) {
			mu.Lock()
			got = append(got, s)
			mu.Unlock()
		}
	})
	p.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Settings.Mode = contract.ModeCloud
		w.Caps = contract.CapsFor(contract.PlanFree)
	})
	if n.DeviceID() != "dev_cfg" {
		t.Fatalf("device id before welcome %q", n.DeviceID())
	}
	run(t, n)
	waitWelcomed(t, n)
	if n.DeviceID() != "dev_01test" || n.Settings().Mode != contract.ModeCloud {
		t.Fatalf("after welcome: %q %+v", n.DeviceID(), n.Settings())
	}
	st := n.Status()
	if !st.Router.Connected || st.Mode == nil || *st.Mode != contract.ModeCloud || !st.Awake || st.Router.LastConnectedAt == nil {
		t.Fatalf("status %+v", st)
	}
	if len(st.Spaces) != 1 || st.Spaces[0].SpaceID != "spc_1" || st.Leases == nil || st.Guards == nil {
		t.Fatalf("status spaces/leases %+v", st)
	}
	if err := p.router.Push(&contract.SettingsChangedMsg{Settings: contract.Settings{Mode: contract.ModeLaptop, PathMode: contract.PathModeMirror}, Caps: contract.CapsFor(contract.PlanFree)}); err != nil {
		t.Fatal(err)
	}
	ok := p.router.WaitFor(5*time.Second, func([]contract.Message) bool { // the call comes right after the settings count
		mu.Lock()
		defer mu.Unlock()
		return n.Settings().Mode == contract.ModeLaptop && len(got) > 1
	})
	if !ok {
		t.Fatalf("settings.changed not applied: %+v", n.Settings())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0].Mode != contract.ModeCloud || got[1].Mode != contract.ModeLaptop {
		t.Fatalf("OnSettings calls %+v", got)
	}
}

// A welcome can take a while to come. What it says that a lease has left counts from the hello, and the device
// renews its leases as soon as the connection is ready (modes.md §5.5).
func TestTheLeasesOfANewConnection(t *testing.T) {
	n, p := newNode(t, nil)
	var listed []contract.Lease
	for _, sid := range []string{"ses_late", "ses_ok"} {
		l := contract.Lease{SessionID: sid, HolderDeviceID: "dev_01test", Epoch: 3, Kind: contract.RunnerACP, Status: contract.LeaseActive}
		n.Leases.Grant(l)
		listed = append(listed, l)
	}
	p.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		listed[0].ExpiresAt = w.ServerTime + contract.SelfFenceMarginMs + 200
		listed[1].ExpiresAt = w.ServerTime + contract.LeaseTtlMs
		w.Leases = listed
		time.Sleep(400 * time.Millisecond)
	})
	run(t, n)
	waitWelcomed(t, n)
	if _, held := n.Leases.Held("ses_late"); held {
		t.Error("a lease whose fence passed while the welcome was on its way is held")
	}
	if _, held := n.Leases.Held("ses_ok"); !held {
		t.Error("the other lease is not held")
	}
	if !p.router.WaitFor(5*time.Second, func(ms []contract.Message) bool {
		return slices.ContainsFunc(ms, func(m contract.Message) bool {
			r, ok := m.(*contract.LeaseRenewMsg)
			return ok && slices.ContainsFunc(r.Leases, func(l contract.HeldLease) bool { return l.SessionID == "ses_ok" })
		})
	}) {
		t.Error("no renew on the new connection")
	}
}

func TestRejectedWelcomeReconnectsWithNewProfile(t *testing.T) {
	var calls atomic.Int32
	var n *Node
	mirror := contract.PathProfile{Home: here("/Users/sam"), Spaces: map[string]string{"spc_1": here("/Users/sam/proj")}, TmpRoot: here("/private/tmp/claude-1000"), UID: 1000}
	n, p := newNode(t, func(c *Config) {
		c.Role = contract.DeviceMachine
		mode := contract.PathModeMirror
		c.PathMode = &mode
		c.Components.Hooks = nil
		c.Capabilities = []contract.Capability{contract.CapabilityACP}
		c.Profile = contract.PathProfile{Home: here("/home/luna"), Spaces: map[string]string{}, TmpRoot: here("/tmp/claude-1000"), UID: 1000}
		c.AcceptWelcome = func(w contract.DeviceWelcomeMsg) bool {
			if calls.Add(1) > 1 {
				return true
			}
			if err := n.SetProfile(mirror); err != nil {
				t.Error(err)
			}
			return false
		}
		c.OnSettings = func(contract.Settings, contract.Caps) {
			if calls.Load() < 2 {
				t.Error("settings applied from a rejected welcome")
			}
		}
	})
	run(t, n)
	waitWelcomed(t, n)
	hellos := p.router.Hellos()
	if len(hellos) != 2 || hellos[0].Paths.Home != here("/home/luna") || hellos[1].Paths.Home != here("/Users/sam") {
		t.Fatalf("hellos %+v", hellos)
	}
	if *hellos[1].PathMode != contract.PathModeMirror || len(hellos[1].Capabilities) != 2 {
		t.Fatalf("machine hello %+v", hellos[1])
	}
	if n.Tokenizer.Profile().Home != here("/Users/sam") || n.Profile().TmpRoot != here("/private/tmp/claude-1000") {
		t.Fatalf("tokenizer profile %+v", n.Tokenizer.Profile())
	}
}

func TestStartSyncAndStopOnShutdown(t *testing.T) {
	n, p := newNode(t, nil)
	stop := run(t, n)
	ctx := context.Background()
	if err := n.StartSync(ctx); err != nil {
		t.Fatal(err)
	}
	if err := n.StartSync(ctx); err != nil {
		t.Fatalf("second StartSync: %v", err)
	}
	if len(p.syncer.Spaces) != 1 || p.syncer.Profile.Home != here("/Users/sam") {
		t.Fatalf("syncer start %+v %+v", p.syncer.Spaces, p.syncer.Profile)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !hasCall(p.agent.Calls(), "Start") {
		if time.Now().After(deadline) {
			t.Fatal("agent state sync not started")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err := stop(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if err := p.syncer.Start(ctx, nil, contract.PathProfile{}); err != nil {
		t.Fatalf("syncer not stopped at shutdown: %v", err)
	}
}

func hasCall(calls []fakes.AgentCall, method string) bool {
	for _, c := range calls {
		if c.Method == method {
			return true
		}
	}
	return false
}

func TestHookDepsWiring(t *testing.T) {
	n, p := newNode(t, nil)
	if p.hooks == nil {
		t.Fatal("hook handler not built")
	}
	d := p.hooks
	if d.Leases != n.Engine || d.Permissions != n.Engine || d.Oracle != n.Leases || d.Events != n.Events || d.Router != n.WS {
		t.Fatal("hook deps not wired to the runtime")
	}
	if d.Profile().Home != here("/Users/sam") || d.Wrapped(12345) {
		t.Fatal("hook profile or wrapped check")
	}
	reg, err := d.Registration(context.Background(), "ses_x")
	if err != nil || reg != nil {
		t.Fatalf("registration of unknown session: %v %v", reg, err)
	}
	d.OnAuthFailed("ses_x")
	st := n.Engine.AgentAuth(context.Background())
	if len(st) != 1 || st[0].OK {
		t.Fatalf("auth after terminal auth failure: %+v", st)
	}
	d.OnReply(time.Now().Add(time.Minute))
	if st := n.Engine.AgentAuth(context.Background()); len(st) != 1 || slices.Contains(st[0].Warnings, contract.WarnAgentAuthFailed) {
		t.Fatalf("auth after a terminal reply that worked: %+v", st)
	}
	// agents.md §4.4: the hooks see the lease a tui grant is bringing back to its terminal (they
	// neither release nor keep it), and only that one.
	if d.Returning == nil || d.Returning("ses_1", 3) {
		t.Fatal("returning check not wired")
	}
	// D-129: the SessionEnd hook keeps a terminal that waits for the session from the cloud machine.
	if d.Waiting == nil || d.Waiting("ses_1") != nil {
		t.Fatal("waiting check not wired")
	}
	run(t, n)
	waitWelcomed(t, n)
	now := time.Now().UnixMilli()
	if err := p.router.Push(&contract.LeaseGrantedMsg{Lease: contract.Lease{SessionID: "ses_1", HolderDeviceID: "dev_01test", Epoch: 3,
		Kind: contract.RunnerTUI, Status: contract.LeaseGranted, GrantedAt: now, ExpiresAt: now + 60_000}, Reason: contract.GrantReturnToLaptop,
		Session: contract.SessionSummary{SessionID: "ses_1", Agent: "claude", SpaceID: "spc_1", Cwd: "proj"}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !d.Returning("ses_1", 3) {
		if time.Now().After(deadline) {
			t.Fatal("the hooks do not see the tui grant bringing ses_1 back")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if d.Returning("ses_1", 4) || d.Returning("ses_2", 3) {
		t.Fatal("returning for a lease the grant does not bring back")
	}
	// A terminal with the session open (a wrapper registering again, no lease asked) ends the return.
	sid := "ses_1"
	if _, err := n.Engine.Wrappers().Register(context.Background(), contract.WrapperHello{PID: int64(os.Getpid()), Cwd: here("/Users/sam/proj"),
		Argv: []string{"claude"}, SessionID: &sid, Stopped: "stale"}); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for d.Returning("ses_1", 3) {
		if time.Now().After(deadline) {
			t.Fatal("the return did not end")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestDevicesAndHolderOf(t *testing.T) {
	n, p := newNode(t, nil)
	var ua, auth atomic.Value
	p.router.Handle("GET /v1/devices", func(w http.ResponseWriter, r *http.Request) {
		ua.Store(r.Header.Get("User-Agent"))
		auth.Store(r.Header.Get("Authorization"))
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{
			{DeviceID: "dev_m", Kind: contract.DeviceMachine, Name: "cloud"}, {DeviceID: "dev_01test", Kind: contract.DeviceLaptop, Name: "mac"}}})
	})
	p.router.Handle("GET /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		runner := "dev_m"
		_ = json.NewEncoder(w).Encode(contract.SessionsPage{Sessions: []contract.SessionSummary{{SessionID: "ses_1", RunnerDeviceID: &runner}}})
	})
	kind, name := n.holderOf(context.Background(), "ses_1")
	if kind != contract.DeviceMachine || name != "cloud" {
		t.Fatalf("holder %s %q", kind, name)
	}
	if n.DeviceName("dev_01test") != "mac" || n.DeviceName("dev_unknown") != "" {
		t.Fatal("device names")
	}
	if auth.Load() != "Bearer "+testToken || !strings.HasPrefix(ua.Load().(string), "lunafold/0.1.0 ") {
		t.Fatalf("headers: %v %v", auth.Load() != nil, ua.Load())
	}
}

// A computer that was added a moment ago is on no list here yet, and its name stands in the first text about it (agents.md §4.4).
func TestTheNameOfAComputerThatIsNew(t *testing.T) {
	const token = testToken + "_names"
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	n, p := newNode(t, func(c *Config) {
		c.Clock, c.BackgroundOnly = clock, true
		c.Token = func(context.Context) (string, error) { return token, nil }
	})
	var list atomic.Pointer[[]contract.Device]
	adds := func(name string) {
		var all []contract.Device
		if had := list.Load(); had != nil {
			all = slices.Clone(*had)
		}
		all = append(all, contract.Device{DeviceID: "dev_" + name, Kind: contract.DeviceLaptop, Name: name})
		list.Store(&all)
	}
	var asked atomic.Int32
	var silent atomic.Bool
	speaks := make(chan struct{})
	p.router.Handle("GET /v1/devices", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.NotFound(w, r) // left over from another test, whose hub had this port before
			return
		}
		asked.Add(1)
		if silent.Load() {
			<-speaks
		}
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: *list.Load()})
	})
	adds("mac")
	n.Devices(context.Background())
	adds("second")
	if got := n.DeviceName("dev_second"); got != "second" {
		t.Fatalf("the first text about it says %q", got)
	}
	for range 5 {
		if got := n.DeviceName("dev_nobody"); got != "" {
			t.Fatalf("a device that nobody knows has the name %q", got)
		}
	}
	if got := asked.Load(); got != 2 {
		t.Fatalf("asked %d times within a second", got-1)
	}

	// A hub that says nothing holds one text up for hookFastPathMs, and nothing else here. Its late answer counts.
	adds("third")
	silent.Store(true)
	clock.Advance(time.Second)
	first := make(chan string, 1)
	began := time.Now()
	go func() { first <- n.DeviceName("dev_third") }()
	for asked.Load() < 3 && time.Since(began) < 5*time.Second {
		time.Sleep(time.Millisecond)
	}
	for !n.mu.TryLock() {
		if len(first) > 0 {
			t.Fatal("it waits with the lock")
		}
		time.Sleep(time.Millisecond)
	}
	n.mu.Unlock()
	if got := <-first; got != "" || time.Since(began) > (contract.HookFastPathMs+4000)*time.Millisecond {
		t.Fatalf("a hub that says nothing: %q after %s", got, time.Since(began))
	}
	close(speaks)
	for got := ""; got != "third"; got = n.DeviceName("dev_third") {
		if time.Since(began) > 10*time.Second {
			t.Fatal("the late answer is lost")
		}
	}
	if got := asked.Load(); got != 3 {
		t.Fatalf("asked %d times", got)
	}
}

// With sessions of our own a hook has hookFastPathMs in all, and one that answers late lets its prompt through.
func TestANewNameHoldsNoHookUpWithSessionsOfOurOwn(t *testing.T) {
	n, p := newNode(t, nil)
	speaks := make(chan struct{})
	p.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		<-speaks
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{})
	})
	defer func() { // the question ends before its hub does: else it goes to the next test's
		close(speaks)
		<-n.askDevices()
	}()
	least := time.Hour
	for range 3 { // a busy machine can be slow once
		began := time.Now()
		if got := n.DeviceName("dev_new"); got != "" {
			t.Fatalf("a computer that nobody told of has the name %q", got)
		}
		least = min(least, time.Since(began))
	}
	if least >= contract.HookFastPathMs*time.Millisecond {
		t.Fatalf("a hub that says nothing holds a hook up for %s", least)
	}
}

func TestUnwiredComponentsFail(t *testing.T) {
	_, err := New(Config{RouterURL: "http://127.0.0.1:1", Token: func(context.Context) (string, error) { return testToken, nil }})
	if !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("err %v", err)
	}
	p := &parts{syncer: fakes.NewSyncer(), agent: fakes.NewAgentState(), adapter: fakes.NewAdapter()}
	c := components(p)
	c.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) {
		return nil, contract.NewError(contract.CodeNotFound, "claude not found")
	}
	_, err = New(Config{RouterURL: "http://127.0.0.1:1", Token: func(context.Context) (string, error) { return testToken, nil }, Components: c})
	if !contract.IsCode(err, contract.CodeNotFound) || !strings.Contains(err.Error(), "agent adapter") {
		t.Fatalf("adapter failure: %v", err)
	}
}

// modes.md §5.4: the router answers a late grant ack with a connection-level error stale_epoch;
// the node hands it to the engine, which drops that grant. A lease the router confirms stays.
func TestStaleGrantErrorFrameDropsTheGrant(t *testing.T) {
	n, p := newNode(t, nil)
	run(t, n)
	waitWelcomed(t, n)
	n.Leases.Grant(contract.Lease{SessionID: "ses_1", HolderDeviceID: "dev_01test", Epoch: 3, Kind: contract.RunnerTUI, Status: contract.LeaseGranted})
	n.Leases.Grant(contract.Lease{SessionID: "ses_2", HolderDeviceID: "dev_01test", Epoch: 5, Kind: contract.RunnerTUI, Status: contract.LeaseGranted})
	push := func(sid string, cur int64, holder any) {
		t.Helper()
		if err := p.router.Push(&contract.ErrorMsg{Code: contract.CodeStaleEpoch, Message: "the session lease moved on",
			Details: map[string]any{"sessionId": sid, "currentEpoch": cur, "holderDeviceId": holder}}); err != nil {
			t.Fatal(err)
		}
	}
	push("ses_2", 5, "dev_01test")
	push("ses_1", 3, nil)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := n.Leases.Lease("ses_1"); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stale grant not dropped")
		}
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // errors are handled off the read loop, in any order
	if ep, ok := n.Leases.Held("ses_2"); !ok || ep != 5 {
		t.Fatalf("confirmed lease dropped (%v, %d)", ok, ep)
	}
}

// secretTokenizer replaces own secrets like A2's agentstate.Tokenizer (SecretRedactor).
type secretTokenizer struct {
	*fakes.Tokenizer
	secrets []string
}

func (t secretTokenizer) RedactOwnSecrets(s string) string {
	for _, v := range t.secrets {
		s = strings.ReplaceAll(s, v, "@@LF_SECRET:0badf00d@@")
	}
	return s
}

// stream.md §8.7 SEC-2: event text redaction is wired: value detectors, then the device's own
// secrets through the tokenizer, whose RedactOwnSecrets the node's wrapper passes on to A2.
func TestEventTextRedactionWired(t *testing.T) {
	const fakeSecret = "lfd_FAKE_device_token"
	n, _ := newNode(t, func(c *Config) {
		c.Secrets = []string{fakeSecret}
		c.Components.Tokenizer = func(pr contract.PathProfile, secrets ...string) (contract.Tokenizer, error) {
			return secretTokenizer{Tokenizer: fakes.NewTokenizer(pr), secrets: secrets}, nil
		}
		c.Components.RedactText = func(s string) (string, bool) {
			out := strings.ReplaceAll(s, "AKIAFAKE", "[redacted:aws_access_key]")
			return out, out != s
		}
	})
	var tok contract.Tokenizer = n.Tokenizer
	sr, ok := tok.(interface{ RedactOwnSecrets(string) string })
	if !ok || sr.RedactOwnSecrets("a "+fakeSecret) != "a @@LF_SECRET:0badf00d@@" {
		t.Fatal("tokenizer wrapper hides RedactOwnSecrets")
	}
	if got := n.Redactor.Text("key AKIAFAKE, token " + fakeSecret); got != "key [redacted:aws_access_key], token @@LF_SECRET:0badf00d@@" {
		t.Fatalf("event text redaction %q", got)
	}
	// Without the optional pieces the text passes unchanged.
	plain, _ := newNode(t, nil)
	if got := plain.Redactor.Text("AKIAFAKE " + fakeSecret); got != "AKIAFAKE "+fakeSecret {
		t.Fatalf("plain %q", got)
	}
}
