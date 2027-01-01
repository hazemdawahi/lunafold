package runner

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
)

func baseEnv() []string {
	return []string{"LUNAFOLD_ROUTER_URL=https://lf.example.workers.dev/", "LUNAFOLD_MACHINE_TOKEN=lfd_FAKE-t", "LUNAFOLD_PROVIDER=fly",
		"LUNAFOLD_IDLE_EXIT=600", "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-FAKE", "FLY_REGION=iad", "HOME=/root"}
}

func TestParseEnv(t *testing.T) {
	e, err := ParseEnv(baseEnv())
	if err != nil {
		t.Fatal(err)
	}
	if e.RouterURL != "https://lf.example.workers.dev" || e.Data != "/data" || e.IdleExit != 10*time.Minute || e.PathMode != nil ||
		e.Credential.Kind != contract.AuthSubscription || e.Fly["FLY_REGION"] != "iad" || e.LogLevel != slog.LevelInfo || len(e.Host) != 0 {
		t.Fatalf("env %+v", e)
	}
	own, err := ParseEnv(append(baseEnv(), "LUNAFOLD_HOST_FACTS=e30", "LUNAFOLD_HOST_POWEROFF=yes", "LUNAFOLD_HOST_RESTART=no", "LUNAFOLD_HOST_LATER=1"))
	if err != nil || len(own.Host) != 3 || own.Host[EnvHostFacts] != "e30" || own.Host[EnvHostPowerOff] != "yes" || own.Host[EnvHostRestart] != "no" {
		t.Fatalf("what the installation says of the host: %+v %v", own.Host, err)
	}
	both, err := ParseEnv(append(baseEnv(), "ANTHROPIC_API_KEY=sk-ant-api03-FAKE", "LUNAFOLD_PATH_MODE=rewrite", "LUNAFOLD_LOG_LEVEL=debug",
		"LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1700000000000", `LUNAFOLD_ACP_AGENT_COMMAND=["/bin/fake-acp-agent","--x"]`, "LUNAFOLD_DATA=/tmp/d/"))
	if err != nil {
		t.Fatal(err)
	}
	if both.Credential.Kind != contract.AuthSubscription || len(both.CredentialWarns) != 1 || both.CredentialWarns[0] != contract.WarnMultipleCredentials ||
		*both.PathMode != contract.PathModeRewrite || both.LogLevel != slog.LevelDebug || *both.CredentialSetAt != 1700000000000 ||
		len(both.TestAgentCommand) != 2 || both.Data != "/tmp/d" {
		t.Fatalf("env %+v", both)
	}
	key, _ := ParseEnv(append(filter(baseEnv(), "CLAUDE_CODE_OAUTH_TOKEN"), "ANTHROPIC_API_KEY=sk-ant-api03-FAKE"))
	if key.Credential.Kind != contract.AuthAPIKey {
		t.Fatalf("api key %+v", key.Credential)
	}
	none, err := ParseEnv(filter(baseEnv(), "CLAUDE_CODE_OAUTH_TOKEN"))
	if err != nil || none.Credential != nil {
		t.Fatalf("no credential must still start: %v", err)
	}
	bad := map[string][]string{
		"LUNAFOLD_ROUTER_URL":              filter(baseEnv(), "LUNAFOLD_ROUTER_URL"),
		"https":                            append(filter(baseEnv(), "LUNAFOLD_ROUTER_URL"), "LUNAFOLD_ROUTER_URL=http://example.com"),
		"LUNAFOLD_PROVIDER is":             filter(baseEnv(), "LUNAFOLD_PROVIDER"),
		"fly, own or local":                append(filter(baseEnv(), "LUNAFOLD_PROVIDER"), "LUNAFOLD_PROVIDER=aws"),
		"LUNAFOLD_IDLE_EXIT is":            filter(baseEnv(), "LUNAFOLD_IDLE_EXIT"),
		"seconds":                          append(filter(baseEnv(), "LUNAFOLD_IDLE_EXIT"), "LUNAFOLD_IDLE_EXIT=-1"),
		"mirror or rewrite":                append(baseEnv(), "LUNAFOLD_PATH_MODE=copy"),
		"debug, info":                      append(baseEnv(), "LUNAFOLD_LOG_LEVEL=trace"),
		"device token":                     append(filter(baseEnv(), "LUNAFOLD_MACHINE_TOKEN"), "LUNAFOLD_MACHINE_TOKEN=abc"),
		"enrollment code":                  append(baseEnv(), "LUNAFOLD_ENROLL_CODE=xyz"),
		"absolute path":                    append(baseEnv(), "LUNAFOLD_DATA=data"),
		"JSON array":                       append(baseEnv(), "LUNAFOLD_ACP_AGENT_COMMAND=fake-acp-agent"),
		"epoch milliseconds":               append(baseEnv(), "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=soon"),
		"local provider needs an absolute": append(filter(append(filter(baseEnv(), "LUNAFOLD_PROVIDER"), "LUNAFOLD_PROVIDER=local"), "HOME"), "HOME=rel"),
	}
	for want, env := range bad {
		if _, err := ParseEnv(env); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func filter(env []string, key string) []string {
	var out []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return out
}

func TestTokenOrderAndFallback(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	store := secrets.FileStore{Dir: dir}
	enrolls := 0
	enroll := func(context.Context, string) (string, error) { enrolls++; return "lfd_FAKE-enrolled", nil }
	log := slog.New(slog.DiscardHandler)

	if err := newTokens(store, Env{}, enroll, log).resolve(ctx); err == nil || !strings.Contains(err.Error(), EnvEnrollCode) {
		t.Fatalf("no source: %v", err)
	}
	tk := newTokens(store, Env{MachineToken: "lfd_FAKE-env", EnrollCode: "lfe_FAKE"}, enroll, log)
	if err := tk.resolve(ctx); err != nil || tk.cur != "lfd_FAKE-env" || enrolls != 0 {
		t.Fatalf("env token first when no file: %v %q", err, tk.cur)
	}
	if err := store.Set(ctx, contract.KeychainDeviceToken, "lfd_FAKE-file"); err != nil {
		t.Fatal(err)
	}
	tk = newTokens(store, Env{MachineToken: "lfd_FAKE-env", EnrollCode: "lfe_FAKE"}, enroll, log)
	if err := tk.resolve(ctx); err != nil || tk.cur != "lfd_FAKE-file" {
		t.Fatalf("file token first: %q", tk.cur)
	}
	if !tk.onUnauthorized(ctx) || tk.cur != "lfd_FAKE-env" {
		t.Fatalf("fallback to env: %q", tk.cur)
	}
	if _, err := store.Get(ctx, contract.KeychainDeviceToken); !errors.Is(err, contract.ErrSecretNotFound) {
		t.Fatalf("revoked file token kept: %v", err)
	}
	if !tk.onUnauthorized(ctx) || tk.cur != "lfd_FAKE-enrolled" || enrolls != 1 {
		t.Fatalf("fallback to enrollment: %q", tk.cur)
	}
	if tk.onUnauthorized(ctx) {
		t.Fatal("retried with nothing left")
	}
	failing := newTokens(secrets.FileStore{Dir: filepath.Join(t.TempDir(), "s")}, Env{EnrollCode: "lfe_FAKE"},
		func(context.Context, string) (string, error) {
			return "", contract.NewError(contract.CodeUnauthorized, "code used")
		}, log)
	if err := failing.resolve(ctx); err == nil || !strings.Contains(err.Error(), "enrollment failed") {
		t.Fatalf("enroll failure: %v", err)
	}
}

func TestTokenRotatesOnce(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	store := secrets.FileStore{Dir: filepath.Join(t.TempDir(), "state")}
	tk := newTokens(store, Env{MachineToken: "lfd_FAKE-env"}, nil, log)
	if err := tk.resolve(ctx); err != nil {
		t.Fatal(err)
	}
	calls := 0
	rotate := func(ctx context.Context, id string) (string, error) {
		calls++
		if cur, err := tk.get(ctx); err != nil || cur != "lfd_FAKE-env" || id != "dev_1" {
			t.Errorf("rotate with %q %q %v", cur, id, err)
		}
		return "lfd_FAKE-rotated", nil
	}
	if ok, err := tk.rotateOnce(ctx, "", rotate); ok || err != nil || calls != 0 {
		t.Fatalf("rotated before the welcome: %v %v", ok, err)
	}
	if ok, err := tk.rotateOnce(ctx, "dev_1", rotate); !ok || err != nil || tk.cur != "lfd_FAKE-rotated" {
		t.Fatalf("rotate: %v %v %q", ok, err, tk.cur)
	}
	if v, _ := store.Get(ctx, contract.KeychainDeviceToken); v != "lfd_FAKE-rotated" {
		t.Fatalf("rotated token not kept: %q", v)
	}
	if ok, _ := tk.rotateOnce(ctx, "dev_1", rotate); ok || calls != 1 {
		t.Fatal("rotated twice")
	}

	again := newTokens(store, Env{MachineToken: "lfd_FAKE-env"}, nil, log)
	if err := again.resolve(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, _ := again.rotateOnce(ctx, "dev_1", rotate); ok || calls != 1 {
		t.Fatal("rotated a token that came from an earlier rotation")
	}

	failing := newTokens(secrets.FileStore{Dir: filepath.Join(t.TempDir(), "s")}, Env{MachineToken: "lfd_FAKE-env"}, nil, log)
	if err := failing.resolve(ctx); err != nil {
		t.Fatal(err)
	}
	ok, err := failing.rotateOnce(ctx, "dev_1", func(context.Context, string) (string, error) {
		return "", contract.NewError(contract.CodeForbidden, "no")
	})
	if ok || contract.CodeOf(err) != contract.CodeForbidden || failing.cur != "lfd_FAKE-env" {
		t.Fatalf("failed rotation: %v %v %q", ok, err, failing.cur)
	}
}

func TestComputeLayout(t *testing.T) {
	spaces := []contract.Space{{SpaceID: "spc_a", DavName: "Docs"}, {SpaceID: "spc_b", DavName: "../evil"}, {SpaceID: "spc_c", DavName: "c"}}
	rw := computeLayout(contract.PathModeRewrite, &contract.PathProfile{Home: "/Users/sam"}, spaces, machineBase())
	if rw.Profile.Home != "/home/luna" || rw.Profile.ClaudeConfigDir != "/home/luna/.claude" || rw.Profile.TmpRoot != "/tmp/claude-1000" ||
		rw.Profile.Spaces["spc_a"] != "/work/Docs" || rw.Profile.Spaces["spc_b"] != "/work/spc_b" || len(rw.Warnings) != 0 {
		t.Fatalf("rewrite %+v", rw.Profile)
	}
	laptop := &contract.PathProfile{Home: "/Volumes/home/sam", Spaces: map[string]string{"spc_a": "/Users/sam/Docs", "spc_c": "/Users/../etc"}}
	m := computeLayout(contract.PathModeMirror, laptop, spaces, machineBase())
	if m.Profile.Home != "/home/luna" || m.Profile.Spaces["spc_a"] != "/Users/sam/Docs" || m.Profile.Spaces["spc_b"] != "/work/spc_b" ||
		m.Profile.Spaces["spc_c"] != "/work/c" || m.Profile.TmpRoot != "/private/tmp/claude-1000" || len(m.Warnings) != 2 {
		t.Fatalf("mirror %+v %+v", m.Profile, m.Warnings)
	}
	// A PC's paths are no server's: it gets its own layout, and nobody is warned.
	pc := computeLayout(contract.PathModeMirror, &contract.PathProfile{Home: `C:\Users\alice`,
		Spaces: map[string]string{"spc_a": `D:\Users\dev`, "spc_c": "c:/Users/alice/dev"}}, spaces, machineBase())
	if pc.Profile.Home != "/home/luna" || pc.Profile.ClaudeConfigDir != "/home/luna/.claude" || pc.Profile.Spaces["spc_a"] != "/work/Docs" ||
		pc.Profile.Spaces["spc_c"] != "/work/c" || len(pc.Warnings) != 0 {
		t.Fatalf("a PC's %+v %+v", pc.Profile, pc.Warnings)
	}
	// A space whose folder would not be directly below /work is left out: both names come from the router, and the runner
	// writes there as root.
	for _, s := range []contract.Space{{SpaceID: "../data/state"}, {SpaceID: "..", DavName: "."}, {SpaceID: "a/b", DavName: `x\y`},
		{SpaceID: "/data/state", DavName: "../../data/state"}, {DavName: ""}, {SpaceID: "spc\x00"}} {
		for _, mode := range []contract.PathMode{contract.PathModeRewrite, contract.PathModeMirror} {
			if l := computeLayout(mode, laptop, []contract.Space{s, spaces[0]}, machineBase()); len(l.Spaces) != 1 || len(l.Profile.Spaces) != 1 ||
				l.Spaces[0].SpaceID != "spc_a" {
				t.Fatalf("%q %q in %s: %+v", s.SpaceID, s.DavName, mode, l.Spaces)
			}
		}
	}
	none := computeLayout(contract.PathModeMirror, nil, nil, localBase("/tmp/h", "/tmp/d", 501, ""))
	if none.Profile.Home != "/tmp/h" || none.Profile.UID != 501 || none.Profile.TmpRoot != "/tmp/d/tmp/claude-501" {
		t.Fatalf("mirror without laptop paths %+v", none.Profile)
	}
	// harness.md N4(b): the local runner's Claude temp root is never the owner's /tmp/claude-<uid>.
	if l := computeLayout(contract.PathModeRewrite, nil, nil, localBase("/tmp/h", "/tmp/d", 501, "/t/agent")); l.Profile.TmpRoot != "/t/agent/claude-501" {
		t.Fatalf("CLAUDE_CODE_TMPDIR temp root %q", l.Profile.TmpRoot)
	}
	r := &runner{base: localBase("/tmp/h", "/tmp/d", 501, "relative"), versions: &claudeVersions{}}
	if o, _ := r.spawn(contract.SpawnOptions{}); o.TmpDir != "/tmp/d/tmp" {
		t.Fatalf("local agent CLAUDE_CODE_TMPDIR %q", o.TmpDir)
	}
	if e, err := ParseEnv(append(filter(baseEnv(), "LUNAFOLD_PROVIDER"), "LUNAFOLD_PROVIDER=local", "CLAUDE_CODE_TMPDIR=/t/agent/")); err != nil || e.TmpDir != "/t/agent" {
		t.Fatalf("env %+v %v", e, err)
	}
	root := t.TempDir()
	if err := makeDirs(m, root, nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"home/luna/.claude", "Users/sam/Docs", "work/spc_b", "work/c"} {
		if st, err := os.Stat(filepath.Join(root, d)); err != nil || !st.IsDir() {
			t.Fatalf("%s: %v", d, err)
		}
	}
}

func TestCheckHealth(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "health.json")
	now := time.UnixMilli(1_800_000_000_000)
	clock := fakeClock{now}
	connected := true
	h := &healthFile{path: p, version: "0.1.0", clock: clock, probe: func() (bool, int, string) { return connected, 2, "/Users/sam" }}
	if err := CheckHealth(p, now); err == nil {
		t.Fatal("missing file healthy")
	}
	h.set(StateReady)
	if err := CheckHealth(p, now.Add(29*time.Second)); err != nil {
		t.Fatalf("fresh: %v", err)
	}
	if err := CheckHealth(p, now.Add(31*time.Second)); err == nil {
		t.Fatal("stale file healthy")
	}
	connected = false
	h.write()
	if err := CheckHealth(p, now); err == nil || !strings.Contains(err.Error(), "router not connected") {
		t.Fatalf("disconnected: %v", err)
	}
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckHealth(p, now); err == nil {
		t.Fatal("garbage healthy")
	}
}

// A health loop write that probed before set("draining") must not leave "ready" in the file once the runner drains
// (TestRunnerServesAndStopsOnSIGTERM flaked on it): set writes at once, and every write takes the state it writes
// under the lock it writes under.
func TestHealthFileEndsWithLatestState(t *testing.T) {
	p := filepath.Join(t.TempDir(), "health.json")
	inProbe, release := make(chan struct{}), make(chan struct{})
	var probes atomic.Int32
	h := &healthFile{path: p, version: "0.1.0", clock: fakeClock{time.UnixMilli(1_800_000_000_000)}, probe: func() (bool, int, string) {
		if probes.Add(1) == 2 { // the health loop's write below
			close(inProbe)
			<-release
		}
		return true, 0, ""
	}}
	state := func() string {
		t.Helper()
		var got Health
		data, err := os.ReadFile(p)
		if err == nil {
			err = json.Unmarshal(data, &got)
		}
		if err != nil {
			t.Fatal(err)
		}
		return got.State
	}
	h.set(StateReady)
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		h.write() // blocked in its probe until set("draining") has returned
	}()
	<-inProbe
	h.set(StateDraining)
	if got := state(); got != StateDraining {
		t.Fatalf("after set: %q", got)
	}
	close(release)
	<-wrote
	if got := state(); got != StateDraining {
		t.Fatalf("a write that probed before set(%q) left %q", StateDraining, got)
	}
}

type fakeClock struct{ t time.Time }

func (c fakeClock) Now() time.Time                          { return c.t }
func (c fakeClock) NewTimer(d time.Duration) contract.Timer { return contract.SystemClock.NewTimer(d) }
func (c fakeClock) NewTicker(d time.Duration) contract.Ticker {
	return contract.SystemClock.NewTicker(d)
}

// machine.md §1.7: the machine runs the laptop's Claude Code version; the version the image's lockfile pins is
// installed from that lockfile and is the fallback; every executable is an installed one under /data/claude.
func TestClaudeVersionAlignment(t *testing.T) {
	ctx := context.Background()
	tv := newTestVersions(t)
	dir := tv.dir
	want := ""
	tv.primary = func(context.Context) (string, error) { return want, nil }
	exe := func(v string) string { return filepath.Join(dir, v, "node_modules", ".bin", "claude") }

	// Laptop version unknown: the pinned version, installed from the image's lockfile, with the adapter.
	if err := tv.Prepare(ctx); err != nil || tv.executable() != exe("2.1.347") || tv.warnings() != nil {
		t.Fatalf("unknown laptop version: %v %q %v", err, tv.executable(), tv.warnings())
	}
	if locked, versions := tv.counts(); locked["acp"] != 1 || locked["claude-code"] != 1 || len(versions) != 0 {
		t.Fatalf("installs %v %v", locked, versions)
	}
	// The laptop runs the pinned version: nothing more to install.
	want = "2.1.347"
	if err := tv.Prepare(ctx); err != nil || tv.executable() != exe("2.1.347") {
		t.Fatalf("pinned version: %v %q", err, tv.executable())
	}

	// Another version is installed next to it; the newest claudeVersionsKept stay, the pinned one always.
	for _, v := range []string{"2.1.100", "2.1.200", "2.1.300"} {
		writeTestFile(t, filepath.Join(dir, v, installMarker), "npm @anthropic-ai/claude-code@"+v+"\n")
	}
	want = "2.1.400"
	if err := tv.Prepare(ctx); err != nil || tv.executable() != exe("2.1.400") || tv.warnings() != nil {
		t.Fatalf("laptop version: %v %q %v", err, tv.executable(), tv.warnings())
	}
	if got := entryNames(t, dir); !slices.Equal(got, []string{".lock", "2.1.300", "2.1.347", "2.1.400"}) {
		t.Fatalf("kept %v", got)
	}
	if err := tv.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if locked, versions := tv.counts(); !slices.Equal(versions, []string{"2.1.400"}) || locked["claude-code"] != 1 || locked["acp"] != 1 {
		t.Fatalf("a second prepare installed again: %v %v", locked, versions)
	}

	// The laptop's version cannot be installed: the pinned version with claude_version_skew, nothing half installed.
	want = "2.1.500"
	tv.install = func(_ context.Context, _ string, prefix string) error {
		writeTestFile(t, filepath.Join(prefix, "node_modules", "half"), "x")
		return errors.New("npm install: exit status 1")
	}
	if err := tv.Prepare(ctx); err != nil || tv.executable() != exe("2.1.347") || !slices.Equal(tv.warnings(), []contract.WarningCode{contract.WarnClaudeVersionSkew}) {
		t.Fatalf("skew: %v %q %v", err, tv.executable(), tv.warnings())
	}
	if got := entryNames(t, dir); slices.Contains(got, "2.1.500") || slices.ContainsFunc(got, func(n string) bool { return strings.HasSuffix(n, ".partial") }) {
		t.Fatalf("a failed install left %v", got)
	}
	// An npm install that leaves no claude counts as failed.
	tv.install = func(context.Context, string, string) error { return nil }
	if err := tv.Prepare(ctx); err != nil || tv.executable() != exe("2.1.347") || len(tv.warnings()) != 1 {
		t.Fatalf("install without claude: %v %q", err, tv.executable())
	}
	// A laptop version that is no version: the pinned one with the warning.
	want = "1.0; rm -rf /"
	if err := tv.Prepare(ctx); err != nil || tv.executable() != exe("2.1.347") || len(tv.warnings()) != 1 {
		t.Fatalf("invalid version: %v", err)
	}

	// A pinned version older than claudeCodeMinVersion is no fallback.
	old := newTestVersions(t)
	old.primary = tv.primary
	old.image = func(context.Context) (string, error) { return "2.0.1", nil }
	old.install = tv.install
	if err := old.Prepare(ctx); !contract.IsCode(err, contract.CodeInstallFailed) {
		t.Fatalf("old pinned version: %v", err)
	}
	// The pinned version itself cannot be installed (npm unreachable): install_failed, for the laptop's version too.
	offline := newTestVersions(t)
	locked := offline.installLocked
	offline.installLocked = func(ctx context.Context, pkg, prefix string) error {
		if pkg == "claude-code" {
			return errors.New("npm ci: exit status 1")
		}
		return locked(ctx, pkg, prefix)
	}
	offline.install = tv.install
	for _, v := range []string{"", "2.1.347", "2.1.500"} {
		offline.primary = func(context.Context) (string, error) { return v, nil }
		if err := offline.Prepare(ctx); !contract.IsCode(err, contract.CodeInstallFailed) || offline.executable() != "" {
			t.Fatalf("laptop %q, pinned version not installable: %v %q", v, err, offline.executable())
		}
	}
}

// machine.md §1.8: a command on the server cannot look into the state folder, so what it may know lies beside it.
func TestAStatusThatEverybodyOnTheServerReads(t *testing.T) {
	dir, now := t.TempDir(), time.UnixMilli(1_800_000_000_000)
	h := &healthFile{path: filepath.Join(dir, "health.json"), open: StatusFile(dir), version: "0.1.0", clock: fakeClock{now}, probe: func() (bool, int, string) { return true, 2, "/Users/sam" },
		sync: func() *contract.RunnerSync { return &contract.RunnerSync{Unsigned: []string{"x"}} }}
	h.set(StateReady)
	st, home, ok := StatusNow(StatusFile(dir), now)
	if !ok || home != "/Users/sam" || !st.Router.Connected || len(st.Unsigned) != 1 {
		t.Errorf("%+v %q %v", st, home, ok)
	}
	for file, want := range map[string]os.FileMode{h.path: 0o600, h.open: 0o644} {
		if is, err := os.Stat(file); err != nil || runtime.GOOS != "windows" && is.Mode().Perm() != want {
			t.Errorf("%s: %v %v", file, is, err)
		}
	}
}
