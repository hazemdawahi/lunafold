package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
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
		e.Credential.Kind != contract.AuthSubscription || e.Fly["FLY_REGION"] != "iad" || e.LogLevel != slog.LevelInfo {
		t.Fatalf("env %+v", e)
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
	h := &healthFile{path: p, version: "0.1.0", clock: clock, probe: func() (bool, int) { return connected, 2 }}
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

type fakeClock struct{ t time.Time }

func (c fakeClock) Now() time.Time                          { return c.t }
func (c fakeClock) NewTimer(d time.Duration) contract.Timer { return contract.SystemClock.NewTimer(d) }
func (c fakeClock) NewTicker(d time.Duration) contract.Ticker {
	return contract.SystemClock.NewTicker(d)
}

func TestClaudeVersionAlignment(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	want := "2.1.400"
	installs := 0
	install := func(_ context.Context, v, prefix string) error {
		installs++
		bin := filepath.Join(prefix, "node_modules", ".bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755)
	}
	cv := &claudeVersions{dir: dir, primary: func(context.Context) (string, error) { return want, nil },
		image:   func(context.Context) (string, error) { return "2.1.347 (Claude Code)\n", nil },
		install: install, timeout: time.Minute, log: slog.New(slog.DiscardHandler)}
	for _, v := range []string{"2.1.100", "2.1.200", "2.1.300"} {
		if err := os.MkdirAll(filepath.Join(dir, v), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := cv.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if cv.executable() != filepath.Join(dir, want, "node_modules", ".bin", "claude") || installs != 1 || cv.warnings() != nil {
		t.Fatalf("installed: %q %d", cv.executable(), installs)
	}
	left, _ := os.ReadDir(dir)
	if len(left) != contract.ClaudeVersionsKept || left[0].Name() != "2.1.200" {
		t.Fatalf("pruned to %v", left)
	}
	if err := cv.Prepare(ctx); err != nil || installs != 1 {
		t.Fatalf("second prepare reinstalled: %d", installs)
	}
	want = "2.1.347"
	if err := cv.Prepare(ctx); err != nil || cv.executable() != "" {
		t.Fatalf("image version: %q", cv.executable())
	}
	want = "2.1.500"
	cv.install = func(context.Context, string, string) error { return errors.New("registry down") }
	if err := cv.Prepare(ctx); err != nil || cv.executable() != "" || len(cv.warnings()) != 1 || cv.warnings()[0] != contract.WarnClaudeVersionSkew {
		t.Fatalf("skew: %v %v", err, cv.warnings())
	}
	if _, err := os.Stat(filepath.Join(dir, "2.1.500")); !os.IsNotExist(err) {
		t.Fatal("partial install kept")
	}
	old := &claudeVersions{dir: dir, primary: cv.primary, install: cv.install, timeout: time.Minute, log: cv.log,
		image: func(context.Context) (string, error) { return "2.0.1", nil }}
	if err := old.Prepare(ctx); !contract.IsCode(err, contract.CodeInstallFailed) {
		t.Fatalf("old image: %v", err)
	}
	want = "1.0; rm -rf /"
	if err := cv.Prepare(ctx); err != nil || len(cv.warnings()) != 1 {
		t.Fatalf("invalid version: %v", err)
	}
	unknown := &claudeVersions{primary: func(context.Context) (string, error) { return "", nil }}
	if err := unknown.Prepare(ctx); err != nil || unknown.executable() != "" {
		t.Fatal("unknown primary version")
	}
}
