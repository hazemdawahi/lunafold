package runner

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// machine.md §1.7: root's install reads no npm config luna controls and gets no secret.
func TestNpmInstallCommand(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-FAKE-for-tests")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api03-FAKE-for-tests")
	t.Setenv("LUNAFOLD_MACHINE_TOKEN", "lfd_FAKE-for-tests")
	proxy := setNpmProxyEnv(t)
	cmd := npmInstallCmd(context.Background(), "2.1.400", "/data/claude/2.1.400", npmCache("/data", "claude-code"), true)
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, "--no-update-notifier --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc") || strings.Contains(args, "--globalconfig /dev/null") ||
		!strings.HasSuffix(args, "@anthropic-ai/claude-code@2.1.400 --allow-scripts=@anthropic-ai/claude-code") {
		t.Fatalf("args %q", args)
	}
	want := append([]string{"PATH=" + os.Getenv("PATH"), "HOME=/root", "npm_config_cache=/data/cache/npm/claude-code"}, proxy...)
	if !slices.Equal(cmd.Env, want) {
		t.Fatalf("env %q", cmd.Env)
	}
	// npm --version (which npm major, for --allow-scripts) as root's other npm calls
	cmd = npmVersionCmd(context.Background())
	if got := strings.Join(cmd.Args, " "); got != "npm --version --no-update-notifier --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc" {
		t.Fatalf("npm --version args %q", got)
	}
	if want := append([]string{"PATH=" + os.Getenv("PATH"), "HOME=/root", "DISABLE_AUTOUPDATER=1"}, proxy...); !slices.Equal(cmd.Env, want) {
		t.Fatalf("npm --version env %q", cmd.Env)
	}
}

// setNpmProxyEnv sets the runner's proxy and CA variables, two of them empty, and returns those npm gets.
func setNpmProxyEnv(t *testing.T) []string {
	t.Helper()
	set := map[string]string{"HTTPS_PROXY": "http://proxy.test:3128", "https_proxy": "", "HTTP_PROXY": "", "http_proxy": "http://proxy.test:3128",
		"NO_PROXY": "localhost,.internal", "no_proxy": "localhost", "NODE_EXTRA_CA_CERTS": "/etc/ssl/proxy-ca.pem"}
	var want []string
	for _, name := range contract.NpmPassthrough {
		t.Setenv(name, set[name])
		if set[name] != "" {
			want = append(want, name+"="+set[name])
		}
	}
	t.Setenv("npm_config_registry", "https://evil.test/")
	return want
}

type chownCall struct {
	path     string
	uid, gid int
}

// machine.md §1.2: the /data layout, modes and owners are recreated at every start.
func TestDataLayoutIsResetAtStart(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(filepath.Join(data, "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(data, "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	var calls []chownCall
	yes := true
	r := &runner{data: data, o: Options{Chown: &yes, Lchown: func(p string, uid, gid int) error {
		calls = append(calls, chownCall{p, uid, gid})
		return nil
	}}}
	if err := r.makeDataDirs(); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]os.FileMode{".": 0o755, "state": 0o700, "state/values": 0o700, "cache": 0o700, "cache/npm": 0o700, "claude": 0o755,
		"acp": 0o755, "logs": 0o700, "logs/agents": 0o700, "npm-global": 0o755,
		"agents": 0o755, "agent-records": 0o711, "keys": 0o700, "handovers": 0o711, "jobs": 0o755, "jobs/luna": 0o700} {
		if st, err := os.Lstat(filepath.Join(data, rel)); err != nil || !st.IsDir() || st.Mode().Perm() != want {
			t.Errorf("%s: %v %v", rel, st, err)
		}
	}
	want := []chownCall{{data, 0, 0}}
	for _, rel := range []string{"state", "state/values", "cache", "cache/npm", "claude", "agents", "agent-records", "keys", "handovers", "acp", "logs", "logs/agents"} {
		want = append(want, chownCall{filepath.Join(data, rel), 0, 0})
	}
	want = append(want, chownCall{filepath.Join(data, "npm-global"), LunaUID, LunaGID},
		chownCall{filepath.Join(data, "jobs"), 0, 0}, chownCall{filepath.Join(data, "jobs", "luna"), LunaUID, LunaGID})
	if !slices.Equal(calls, want) {
		t.Fatalf("chown calls %v", calls)
	}

	g := newRig(t, nil)
	if err := os.MkdirAll(g.data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(g.data, "state")); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), g.opts); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("a symlinked state started: %v", err)
	}
}

// machine.md §1.2: /.fly becomes root:root 0700; a failure as root on Fly stops the start.
func TestFlyDirIsLocked(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fly")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var calls []chownCall
	yes := true
	log := slog.New(slog.DiscardHandler)
	r := &runner{log: log, env: Env{Provider: "fly"}, o: Options{FlyDir: dir, Chown: &yes, Lchown: func(p string, uid, gid int) error {
		calls = append(calls, chownCall{p, uid, gid})
		return nil
	}}}
	if err := r.lockFly(); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 || !slices.Equal(calls, []chownCall{{dir, 0, 0}}) {
		t.Fatalf("not locked: %v %v %v", st, err, calls)
	}
	r.o.FlyDir = filepath.Join(t.TempDir(), "absent")
	if err := r.lockFly(); err != nil {
		t.Fatalf("absent dir: %v", err)
	}
	r.o.FlyDir, r.o.Lchown = dir, func(string, int, int) error { return os.ErrPermission }
	if err := r.lockFly(); err == nil || !strings.Contains(err.Error(), "cannot lock") {
		t.Fatalf("failure as root on fly: %v", err)
	}

	g := newRig(t, nil)
	g.opts.FlyDir = filepath.Join(t.TempDir(), "fly")
	if err := os.Mkdir(g.opts.FlyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(g.opts.FlyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if st, err := os.Stat(g.opts.FlyDir); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("Run did not lock %s: %v %v", g.opts.FlyDir, st, err)
	}
}

type toolAdapter struct {
	*fakes.Adapter
	calls atomic.Int32
}

func (a *toolAdapter) SetupTools(context.Context) []contract.Warning {
	a.calls.Add(1)
	return []contract.Warning{{Code: contract.WarnToolInstallFailed, Message: "npm install failed", Details: map[string]any{"tool": "fake"}}}
}

func hasWarning(ms []contract.Message, code contract.WarningCode) bool {
	for _, m := range ms {
		if ds, ok := m.(*contract.DeviceStatusMsg); ok {
			for _, w := range ds.Status.Warnings {
				if w.Code == code {
					return true
				}
			}
		}
	}
	return false
}

// agents.md §5: tool setup runs once per process after the first config sync, its warnings in
// device.status; never with the test agent.
func TestRunnerSetsUpToolsOnce(t *testing.T) {
	for _, testAgent := range []bool{false, true} {
		g := newRig(t, func(e *Env) {
			if testAgent {
				e.TestAgentCommand = []string{"/bin/fake-acp-agent"}
			}
		})
		ad := &toolAdapter{Adapter: fakes.NewAdapter()}
		g.opts.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) { return ad, nil }
		cancel, done := g.run(t)
		eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
		if !testAgent {
			// The warning can miss the device.status of the welcome and come with the next one, which the
			// engine sends deviceStatusMinIntervalMs plus its 1 s margin later.
			if !g.router.WaitFor(10*time.Second, func(ms []contract.Message) bool { return hasWarning(ms, contract.WarnToolInstallFailed) }) {
				t.Fatal("tool_install_failed not in device.status")
			}
			for want := 2; want <= 3; want++ {
				g.router.Drop(websocket.StatusGoingAway)
				eventually(t, "reconnect", func() bool { return len(g.router.Hellos()) == want })
			}
		}
		cancel()
		<-done
		if n, want := ad.calls.Load(), map[bool]int32{false: 1, true: 0}[testAgent]; n != want {
			t.Fatalf("test agent %v: SetupTools called %d times", testAgent, n)
		}
	}
}

// machine.md §1.7: no Claude Code alignment and no adapter install while the test agent replaces Claude.
func TestClaudeAlignmentSkippedForTestAgent(t *testing.T) {
	r := &runner{data: t.TempDir(), log: slog.New(slog.DiscardHandler), env: Env{TestAgentCommand: []string{"/bin/fake-acp-agent"}},
		o: Options{InstallClaude: func(context.Context, string, string) error {
			t.Error("Claude Code installed under the test agent")
			return nil
		}, InstallLocked: func(context.Context, string, string) error {
			t.Error("an image lockfile installed under the test agent")
			return nil
		}, ClaudeImageVersion: func(context.Context) (string, error) {
			t.Error("the pinned version read under the test agent")
			return "", nil
		}}}
	v := r.newVersions()
	if err := v.Prepare(context.Background()); err != nil || v.executable() != "" {
		t.Fatalf("prepare: %v %q", err, v.executable())
	}
}

// handoff.md A2, modes.md §3.2: a space A1 does not materialize (too large) ends the grant with
// session.error insufficient_storage and a release with the granted continuation.
func TestSpaceTooLargeReleases(t *testing.T) {
	g := newRig(t, nil)
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "big", DavName: "big", TotalBytes: 1 << 40}}
	})
	g.syncer.StatusValue = []contract.NamespaceSyncStatus{{Namespace: "spc_1",
		LastError: &contract.ErrorBody{Code: contract.CodeInsufficientStorage, Message: "sync: the space is too large for this machine"}}}
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	sid := "0198c0de-0000-7000-8000-0000000000b1"
	now := time.Now().UnixMilli()
	cont := contract.Continuation{Needed: true, Reason: contract.ContinuationBringBack, TurnState: contract.TurnMidTurn}
	if err := g.router.Push(&contract.LeaseGrantedMsg{Lease: contract.Lease{SessionID: sid, HolderDeviceID: "dev_01test", Epoch: 1,
		Kind: contract.RunnerACP, Status: contract.LeaseGranted, GrantedAt: now, ExpiresAt: now + 60_000}, Reason: contract.GrantPrompt,
		Continuation: &cont, Session: contract.SessionSummary{SessionID: sid, Agent: "claude", SpaceID: "spc_1", Cwd: "."}}); err != nil {
		t.Fatal(err)
	}
	released := g.router.WaitFor(10*time.Second, func(ms []contract.Message) bool {
		for _, m := range ms {
			if r, ok := m.(*contract.LeaseReleaseMsg); ok && r.SessionID == sid && r.Continuation.Reason == contract.ContinuationBringBack {
				return true
			}
		}
		return false
	})
	if !released {
		t.Fatal("no release with the granted continuation")
	}
	var found bool
	for _, m := range fakews.OfType[*contract.SessionEventsMsg](g.router) {
		for _, ev := range m.Events {
			var d contract.SessionErrorData
			if m.SessionID == sid && ev.Type == contract.EventSessionError && json.Unmarshal(ev.Data, &d) == nil {
				found = d.Error.Code == contract.CodeInsufficientStorage && !d.Error.Retryable &&
					d.Error.Details["limitName"] == "machineSpaceMaxPercent" && d.Error.Details["spaceId"] == "spc_1"
			}
		}
	}
	if !found || hasCall(g.agent.Calls(), "PrepareSession") {
		t.Fatalf("session.error %v, agent calls %v", found, g.agent.Calls())
	}
}

// D-811: a full router says nothing about this server's disk, so a session still comes here.
func TestAFullHubIsNoSpaceTooLarge(t *testing.T) {
	sy := fakes.NewSyncer()
	n := &node.Node{Syncer: sy}
	for limit, tooLarge := range map[string]bool{"storageBudgetBytes": false, "doStorage": false, "machineSpaceMaxPercent": true, "": true} {
		sy.StatusValue = []contract.NamespaceSyncStatus{{Namespace: "spc_1",
			LastError: &contract.ErrorBody{Code: contract.CodeInsufficientStorage, Details: map[string]any{"limitName": limit}}}}
		if err := spaceTooLarge(n, "spc_1"); (err != nil) != tooLarge {
			t.Errorf("limitName %q: %v", limit, err)
		}
	}
}

// security-device F1: parents the runner creates stay root's; only HOME, the config dir and the
// space roots go to luna, and a symlink on the way is refused.
func TestMirrorParentsStayRoot(t *testing.T) {
	root := t.TempDir()
	l := computeLayout(contract.PathModeMirror, &contract.PathProfile{Home: "/Users/sam", Spaces: map[string]string{"spc_1": "/Users/shared/proj"}},
		[]contract.Space{{SpaceID: "spc_1", DavName: "proj"}, {SpaceID: "spc_2", DavName: "two"}}, machineBase())
	var luna []string
	rec := func(p string, uid, gid int) error {
		if uid != LunaUID || gid != LunaGID {
			t.Errorf("%s chowned to %d:%d", p, uid, gid)
		}
		luna = append(luna, strings.TrimPrefix(p, root))
		return nil
	}
	if err := makeDirs(l, root, rec); err != nil {
		t.Fatal(err)
	}
	slices.Sort(luna)
	if want := []string{"/Users/sam", "/Users/sam/.claude", "/Users/shared/proj", "/work/two"}; !slices.Equal(luna, want) {
		t.Fatalf("given to luna: %v", luna)
	}
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(root, "Users", "sam", "link")); err != nil {
		t.Fatal(err)
	}
	evil := computeLayout(contract.PathModeMirror, &contract.PathProfile{Home: "/Users/sam", Spaces: map[string]string{"spc_1": "/Users/sam/link/x"}},
		[]contract.Space{{SpaceID: "spc_1", DavName: "x"}}, machineBase())
	if err := makeDirs(evil, root, rec); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("followed a symlink: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(target, "x")); !os.IsNotExist(err) {
		t.Fatal("created a directory through the symlink")
	}
}

func recordAdapters(g *rig) func() []node.AdapterOptions {
	var mu sync.Mutex
	var built []node.AdapterOptions
	g.opts.Components.AgentAdapter = func(o node.AdapterOptions) (contract.AgentAdapter, error) {
		mu.Lock()
		built = append(built, o)
		mu.Unlock()
		return fakes.NewAdapter(), nil
	}
	return func() []node.AdapterOptions {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(built)
	}
}

// Under LUNAFOLD_PROVIDER=local tool setup runs in the runner's own HOME: there is no /home/luna.
func TestLocalProviderToolSetupHome(t *testing.T) {
	g := newRig(t, nil)
	built := recordAdapters(g)
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if b := built(); len(b) == 0 || b[0].Home != g.opts.Env.Home || b[0].AgentHome != g.opts.Env.Home {
		t.Fatalf("adapters %+v, want AgentHome %s", b, g.opts.Env.Home)
	}
}

// agents.md §2.2: the adapter and agent state work in the agent's HOME, config dir and temp root;
// a first welcome that moves HOME (mirror) rebuilds them before anything runs.
func TestMirrorFirstStartBuildsTheAdapterForTheAgentHome(t *testing.T) {
	g := newRig(t, func(e *Env) { e.PathMode, e.Provider = nil, "own" })
	built := recordAdapters(g)
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Settings.PathMode = contract.PathModeMirror
		w.LaptopPaths = &contract.PathProfile{Home: "/Users/sam", Spaces: map[string]string{"spc_1": "/Users/sam/proj"}, UID: 501}
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "proj", DavName: "proj"}}
	})
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	b := built()
	// The adapter's own claude is the pinned one the runner installs on the volume (machine.md §1.7).
	want := node.AdapterOptions{Role: contract.DeviceMachine, ConfigDir: "/Users/sam/.claude", Home: "/Users/sam",
		TmpRoot: "/private/tmp/claude-1000", DataDir: g.data, Executable: filepath.Join(g.data, "claude", "2.1.347", "node_modules", ".bin", "claude")}
	if len(b) != 2 || b[0].Home != "/home/luna" || b[0].ConfigDir != "/home/luna/.claude" || b[1] != want {
		t.Fatalf("adapters %+v", b)
	}
	if hs := g.router.Hellos(); len(hs) != 2 || hs[1].Paths.Home != "/Users/sam" {
		t.Fatalf("hellos %d", len(hs))
	}
	if !hasCall(g.agent.Calls(), "Start") {
		t.Fatal("agent state not started")
	}
}

// A HOME change after set-up applies at the next start; the new space roots apply at once.
func TestAgentHomeKeptAfterSetUp(t *testing.T) {
	mirror := contract.PathModeMirror
	g := newRig(t, func(e *Env) { e.PathMode, e.Provider = &mirror, "own" })
	built := recordAdapters(g)
	spy := &startSpy{Syncer: g.syncer}
	g.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) { return spy, nil }
	home := "/Users/sam"
	var mu sync.Mutex
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		mu.Lock()
		h := home
		mu.Unlock()
		w.Settings.PathMode = contract.PathModeMirror
		w.LaptopPaths = &contract.PathProfile{Home: h, Spaces: map[string]string{"spc_1": h + "/proj"}, UID: 501}
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "proj", DavName: "proj"}}
	})
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	n := len(g.router.Hellos())
	mu.Lock()
	home = "/Users/alex"
	mu.Unlock()
	g.router.Drop(websocket.StatusGoingAway)
	eventually(t, "hello with the new space root", func() bool {
		hs := g.router.Hellos()
		return len(hs) >= n+2 && hs[n+1].Paths.Spaces["spc_1"] == "/Users/alex/proj"
	})
	if hs := g.router.Hellos(); hs[n+1].Paths.Home != "/Users/sam" || len(built()) != 2 {
		t.Fatalf("home %q, %d adapters", hs[n+1].Paths.Home, len(built()))
	}
	eventually(t, "sync restarted", func() bool {
		sp := spy.started()
		return len(sp) == 1 && sp[0].Path == "/Users/alex/proj"
	})
}

type startSpy struct {
	*fakes.Syncer
	mu     sync.Mutex
	spaces []contract.LocalSpace
}

func (s *startSpy) Start(ctx context.Context, spaces []contract.LocalSpace, p contract.PathProfile) error {
	s.mu.Lock()
	s.spaces = spaces
	s.mu.Unlock()
	return s.Syncer.Start(ctx, spaces, p)
}

func (s *startSpy) started() []contract.LocalSpace {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.spaces)
}
