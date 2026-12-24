package claude

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if _, dup := m[k]; dup {
			m[k+"#dup"] = v
		}
		m[k] = v
	}
	return m
}

func TestAgentEnvLaptop(t *testing.T) {
	daemon := []string{"PATH=/usr/bin:/bin", "HOME=/Users/sam", "LANG=en_US.UTF-8", "LUNAFOLD_DEVICE_TOKEN=lfd_fake",
		"CLAUDE_CONFIG_DIR=/elsewhere", "CLAUDE_CODE_SKIP_PROMPT_HISTORY=1", "CLAUDE_CODE_TRANSCRIPT_LOCAL_GC=1",
		"EDITOR=vim", "CLAUDE_CODE_OAUTH_TOKEN=fake-oauth"}
	e := newEnv(t, contract.DeviceLaptop, daemon)
	env, err := e.a.AgentEnv(contract.SpawnOptions{Cwd: e.space})
	if err != nil {
		t.Fatal(err)
	}
	m := envMap(env)
	for k, want := range map[string]string{"CLAUDE_AGENT_ACP_PROTOCOL": "v1", "CLAUDE_CODE_EXECUTABLE": "/opt/test/claude",
		"CLAUDE_CODE_RESUME_INTERRUPTED_TURN": "1", "CLAUDE_CODE_RESUME_SHOWS_CUT_OFF_CALLS": "1", "EDITOR": "vim",
		"PATH": "/usr/bin:/bin", "CLAUDE_CODE_OAUTH_TOKEN": "fake-oauth", "LUNAFOLD_ACP": "1"} {
		if m[k] != want {
			t.Errorf("%s = %q, want %q", k, m[k], want)
		}
	}
	for _, k := range []string{"LUNAFOLD_DEVICE_TOKEN", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_SKIP_PROMPT_HISTORY",
		"CLAUDE_CODE_TRANSCRIPT_LOCAL_GC", "DISABLE_AUTOUPDATER"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s passed", k)
		}
	}
	for k := range m {
		if strings.HasSuffix(k, "#dup") {
			t.Errorf("duplicate %s", k)
		}
	}
	// a user-set config dir is passed; an explicit credential replaces the inherited one
	cfg := filepath.Join(e.home, "claude-alt")
	a2, err := New(Options{Role: contract.DeviceLaptop, Home: e.home, ConfigDir: cfg, Executable: "/opt/test/claude",
		Environ: func() []string { return daemon }})
	if err != nil {
		t.Fatal(err)
	}
	env, _ = a2.AgentEnv(contract.SpawnOptions{Credential: &contract.AgentCredential{Kind: contract.AuthAPIKey, Value: "fake-key"}})
	m = envMap(env)
	if m["CLAUDE_CONFIG_DIR"] != cfg || m["ANTHROPIC_API_KEY"] != "fake-key" {
		t.Fatalf("env %v", m)
	}
	if _, ok := m["CLAUDE_CODE_OAUTH_TOKEN"]; ok {
		t.Fatal("two credentials")
	}
	if a2.GlobalConfigPath() != filepath.Join(cfg, ".claude.json") {
		t.Fatalf("global config %s", a2.GlobalConfigPath())
	}
	if _, err := e.a.AgentEnv(contract.SpawnOptions{Executable: "claude"}); !contract.IsCode(err, contract.CodeAgentStartFailed) {
		t.Fatalf("relative executable: %v", err)
	}
}

func TestAgentEnvMachine(t *testing.T) {
	daemon := []string{"PATH=/usr/bin", "HOME=/home/luna", "USER=luna", "LC_ALL=C", "TERM=xterm", "NODE_OPTIONS=--x",
		"FOO=bar", "LUNAFOLD_RUNNER=1", "FLY_APP_NAME=x", "AWS_SECRET_ACCESS_KEY=fake", "GOOGLE_CLOUD_PROJECT=p",
		"ANTHROPIC_AUTH_TOKEN=fake", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_OAUTH_REFRESH_TOKEN=fake",
		"ANTHROPIC_ORGANIZATION_ID=o", "CLAUDE_CODE_OAUTH_TOKEN=oauth-fake", "ANTHROPIC_API_KEY=key-fake",
		"CLAUDE_CODE_TRANSCRIPT_LOCAL_GC=1", "CLAUDE_CONFIG_DIR=/x"}
	e := newEnv(t, contract.DeviceMachine, daemon)
	env, err := e.a.AgentEnv(contract.SpawnOptions{ConfigDir: "/home/luna/.claude", TmpDir: "/private/tmp",
		ExtraEnv: []string{"EXTRA=1", "AWS_REGION=x", "LUNAFOLD_X=1", "ANTHROPIC_API_KEY=other"}})
	if err != nil {
		t.Fatal(err)
	}
	m := envMap(env)
	want := map[string]string{"PATH": "/usr/bin:/data/npm-global/bin", "HOME": "/home/luna", "USER": "luna", "LC_ALL": "C", "TERM": "xterm",
		"NODE_OPTIONS": "--x", "CLAUDE_AGENT_ACP_PROTOCOL": "v1", "CLAUDE_CODE_EXECUTABLE": "/opt/test/claude",
		"CLAUDE_CODE_RESUME_INTERRUPTED_TURN": "1", "CLAUDE_CODE_RESUME_SHOWS_CUT_OFF_CALLS": "1",
		"DISABLE_AUTOUPDATER": "1", "DISABLE_UPDATES": "1", "CLAUDE_CODE_TMPDIR": "/private/tmp",
		"CLAUDE_CODE_OAUTH_TOKEN": "oauth-fake", "EXTRA": "1"}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %q, want %q", k, m[k], v)
		}
	}
	if len(m) != len(want) {
		t.Errorf("unexpected variables: %v", env)
	}
	cred, warns := SelectCredential(daemon)
	if cred.Kind != contract.AuthSubscription || len(warns) != 1 || warns[0] != contract.WarnMultipleCredentials {
		t.Fatalf("credential %+v %v", cred, warns)
	}
	if cred, warns := SelectCredential([]string{"ANTHROPIC_API_KEY=k"}); cred.Kind != contract.AuthAPIKey || warns != nil {
		t.Fatalf("api key %+v %v", cred, warns)
	}
	if cred, _ := SelectCredential(nil); cred != nil {
		t.Fatal("credential from nothing")
	}
}

// agents.md §2.1, machine.md §1.7: the image carries no adapter; the runner installs it on the data volume at
// <LUNAFOLD_DATA>/acp/<claudeAgentAcpVersion>, where the machine adapter looks for it. The laptop keeps its own.
func TestAdapterPrefix(t *testing.T) {
	home := t.TempDir()
	for role, want := range map[contract.DeviceKind]string{
		contract.DeviceMachine: filepath.Join("/vol", "acp", contract.ClaudeAgentAcpVersion),
		contract.DeviceLaptop:  filepath.Join(home, ".lunafold", "agents", "claude-agent-acp", contract.ClaudeAgentAcpVersion),
	} {
		a, err := New(Options{Role: role, Home: home, Executable: "/vol/claude/2.1.347/node_modules/.bin/claude", ToolDataDir: "/vol"})
		if err != nil {
			t.Fatal(err)
		}
		if a.opts.AdapterPrefix != want {
			t.Errorf("%s: adapter prefix %q, want %q", role, a.opts.AdapterPrefix, want)
		}
	}
}

func TestSpawnWithTestCommand(t *testing.T) {
	script := `echo "$CLAUDE_AGENT_ACP_PROTOCOL $CLAUDE_CODE_EXECUTABLE $PWD"; cat; echo to-log >&2`
	argv, _ := json.Marshal([]string{"/bin/sh", "-c", script})
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=/usr/bin:/bin", TestCommandEnv + "=" + string(argv)})
	logs := filepath.Join(e.home, "logs")
	ctx := context.Background()
	p, err := e.a.Spawn(ctx, contract.SpawnOptions{Cwd: e.space, LogDir: logs, LogName: "agent-" + testSID + ".log"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(p.Stdin(), "ping\n"); err != nil {
		t.Fatal(err)
	}
	_ = p.Stdin().Close()
	out, _ := io.ReadAll(p.Stdout())
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	if want := "v1 /opt/test/claude " + e.space + "\nping\n"; string(out) != want {
		t.Fatalf("stdout %q, want %q", out, want)
	}
	logged, _ := os.ReadFile(filepath.Join(logs, "agent-"+testSID+".log"))
	if string(logged) != "to-log\n" {
		t.Fatalf("log %q", logged)
	}
	if st, _ := os.Stat(filepath.Join(logs, "agent-"+testSID+".log")); st.Mode().Perm() != 0o600 {
		t.Fatalf("log mode %v", st.Mode())
	}

	// own process group: a group signal reaches the child's children too
	argv, _ = json.Marshal([]string{"/bin/sh", "-c", "sleep 30 & wait"})
	e2 := newEnv(t, contract.DeviceLaptop, []string{"PATH=/usr/bin:/bin", TestCommandEnv + "=" + string(argv)})
	p, err = e2.a.Spawn(ctx, contract.SpawnOptions{Cwd: e2.space, LogDir: logs})
	if err != nil {
		t.Fatal(err)
	}
	if pgid, err := syscall.Getpgid(p.Pid()); err != nil || pgid != p.Pid() {
		t.Fatalf("pgid %d %v, pid %d", pgid, err, p.Pid())
	}
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	if err := p.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = p.Kill()
		t.Fatal("group signal did not stop the agent")
	}

	for name, opts := range map[string]contract.SpawnOptions{
		"missing cwd": {Cwd: filepath.Join(e.home, "nope"), LogDir: logs},
		"no log dir":  {Cwd: e.space},
	} {
		if _, err := e.a.Spawn(ctx, opts); !contract.IsCode(err, contract.CodeAgentStartFailed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := newEnv(t, contract.DeviceLaptop, []string{TestCommandEnv + "=not-json"})
	if _, err := bad.a.Spawn(ctx, contract.SpawnOptions{Cwd: bad.space, LogDir: logs}); !contract.IsCode(err, contract.CodeAgentStartFailed) {
		t.Fatalf("bad test command: %v", err)
	}
}

// fakeClaude writes an executable script answering --version and auth status.
func fakeClaude(t *testing.T, dir, version, authJSON string, exit int) string {
	t.Helper()
	p := filepath.Join(dir, "claude")
	body := "#!/bin/sh\ncase \"$1\" in\n--version) echo \"" + version + " (Claude Code)\";;\nauth) printf '%s' '" +
		authJSON + "'; exit " + strconv.Itoa(exit) + ";;\nesac\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSpawnChecksCLIVersion(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	_ = node
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + os.Getenv("PATH")})
	script := filepath.Join(e.a.opts.AdapterPrefix, "node_modules", "@agentclientprotocol", "claude-agent-acp", "dist", "index.js")
	writeFile(t, script, "process.stdin.pipe(process.stdout)\n")
	bin := filepath.Join(e.home, "bin")
	_ = os.MkdirAll(bin, 0o700)
	old := fakeClaude(t, bin, "2.1.300", "{}", 0)
	ctx := context.Background()
	logs := filepath.Join(e.home, "logs")
	_, err = e.a.Spawn(ctx, contract.SpawnOptions{Cwd: e.space, LogDir: logs, Executable: old})
	var ce *contract.Error
	if !contract.IsCode(err, contract.CodeAgentStartFailed) || !asError(err, &ce) || ce.Details["cliVersion"] != "2.1.300" {
		t.Fatalf("old CLI: %v", err)
	}
	bin2 := filepath.Join(e.home, "bin2")
	_ = os.MkdirAll(bin2, 0o700)
	cur := fakeClaude(t, bin2, contract.ClaudeCodeMinVersion, "{}", 0)
	p, err := e.a.Spawn(ctx, contract.SpawnOptions{Cwd: e.space, LogDir: logs, Executable: cur})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(p.Stdin(), "x\n")
	_ = p.Stdin().Close()
	out, _ := io.ReadAll(p.Stdout())
	_ = p.Wait()
	if string(out) != "x\n" {
		t.Fatalf("adapter output %q", out)
	}
}

func asError(err error, target **contract.Error) bool {
	e, ok := err.(*contract.Error)
	if ok {
		*target = e
	}
	return ok
}

// The agent has ended only once all of its process group has (agents.md §2.3): the adapter's claude can work on
// after it. Here the adapter is a shell and its claude a loop that writes a line every 20 ms.
func TestTheAgentEndsWithItsClaude(t *testing.T) {
	const worker = `while :; do echo x >>"$B"; sleep 0.02; done`
	for name, c := range map[string]struct {
		script string
		kill   bool
		max    time.Duration
	}{
		"it ends its work first":         {`sh -c 'trap "sleep 0.5; exit 0" TERM; ` + worker + `' & c=$!; sleep 0.3; kill -TERM $c; exit 0`, false, 2 * time.Second},
		"it does not hear that it ended": {`sh -c 'trap "" HUP; ` + worker + `' & sleep 0.3; exit 0`, false, 3500 * time.Millisecond},
		"it ignores everything":          {`sh -c 'trap "" HUP TERM; ` + worker + `' & sleep 0.3; exit 0`, false, 6 * time.Second},
		"the adapter is killed":          {`sh -c 'trap "" HUP; ` + worker + `' & wait`, true, 1500 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			argv, _ := json.Marshal([]string{"/bin/sh", "-c", c.script})
			e := newEnv(t, contract.DeviceLaptop, []string{"PATH=/usr/bin:/bin", "B=" + filepath.Join(t.TempDir(), "beacon"), TestCommandEnv + "=" + string(argv)})
			beacon := lookupEnv(e.a.opts.Environ(), "B")
			p, err := e.a.Spawn(context.Background(), contract.SpawnOptions{Cwd: e.space, LogDir: filepath.Join(e.home, "logs")})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Kill() })
			for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if st, err := os.Stat(beacon); err == nil && st.Size() > 0 {
					break
				}
				if time.Now().After(end) {
					t.Fatal("the claude does not work")
				}
			}
			start := time.Now()
			if c.kill {
				_ = syscall.Kill(p.Pid(), syscall.SIGKILL)
			}
			_ = p.Wait()
			took := time.Since(start)
			last, _ := os.Stat(beacon)
			time.Sleep(200 * time.Millisecond)
			if now, _ := os.Stat(beacon); now.Size() != last.Size() {
				t.Fatal("the agent counts as ended and its claude works on")
			}
			if took > c.max+3*time.Second { // three seconds for a busy computer
				t.Fatalf("the end took %v, want at most about %v", took, c.max)
			}
		})
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"2.1.327", "2.1.327", 0}, {"2.1.400", "2.1.327", 1}, {"2.1.30", "2.1.300", -1}, {"3.0.0", "2.99.99", 1}} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("%s vs %s = %d", c.a, c.b, got)
		}
	}
}

func TestAuthStatus(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name, json string
		exit       int
		ok         bool
		kind       contract.AuthKind
		warn       []contract.WarningCode
	}{
		{"subscription", `{"loggedIn":true,"authMethod":"claude.ai","subscriptionType":"max"}`, 0, true, contract.AuthSubscription, nil},
		{"oauth token", `{"loggedIn":true,"authMethod":"oauth_token"}`, 0, true, contract.AuthSubscription, nil},
		{"api key", `{"loggedIn":true,"authMethod":"api_key"}`, 0, true, contract.AuthAPIKey, []contract.WarningCode{contract.WarnAPIKeyBilling}},
		{"third party", `{"loggedIn":true,"authMethod":"third_party"}`, 0, true, contract.AuthCloudProvider, nil},
		{"logged out", `{"loggedIn":false,"authMethod":"none"}`, 1, false, contract.AuthNone, nil},
		{"unknown method", `{"loggedIn":true,"authMethod":"something_new"}`, 0, true, contract.AuthOther, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, contract.DeviceLaptop, []string{"PATH=/usr/bin:/bin"})
			e.a.opts.Executable = fakeClaude(t, e.home, "2.1.400", c.json, c.exit)
			st, err := e.a.AuthStatus(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if st.OK != c.ok || st.Kind != c.kind || st.CLIVersion == nil || *st.CLIVersion != "2.1.400" || st.Agent != "claude" {
				t.Fatalf("%+v", st)
			}
			if strings.Join(warnStrings(st.Warnings), ",") != strings.Join(warnStrings(c.warn), ",") {
				t.Fatalf("warnings %v", st.Warnings)
			}
			if st.CheckedAt != testStart.UnixMilli() {
				t.Fatalf("checkedAt %d", st.CheckedAt)
			}
		})
	}

	t.Run("machine warnings", func(t *testing.T) {
		setAt := testStart.Add(-(contract.AgentTokenWarnAfterDays + 1) * 24 * time.Hour).UnixMilli()
		e := newEnv(t, contract.DeviceMachine, []string{"PATH=/usr/bin:/bin", "CLAUDE_CODE_OAUTH_TOKEN=a",
			"ANTHROPIC_API_KEY=b", CredentialSetAtEnv + "=" + strconv.FormatInt(setAt, 10)})
		e.a.opts.Executable = fakeClaude(t, e.home, "2.1.400", `{"loggedIn":true,"authMethod":"oauth_token"}`, 0)
		e.a.opts.ExpectedCLIVersion = func() string { return "2.1.401" }
		e.a.opts.AdapterPrefix = filepath.Join(e.home, "acp")
		pkg := filepath.Join(e.a.opts.AdapterPrefix, "node_modules", "@agentclientprotocol", "claude-agent-acp", "package.json")
		writeFile(t, pkg, `{"name":"@agentclientprotocol/claude-agent-acp","version":"`+contract.ClaudeAgentAcpVersion+`"}`)
		st, err := e.a.AuthStatus(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{string(contract.WarnMultipleCredentials), string(contract.WarnAgentTokenExpiring),
			string(contract.WarnClaudeVersionSkew)}
		if strings.Join(warnStrings(st.Warnings), ",") != strings.Join(want, ",") {
			t.Fatalf("warnings %v", st.Warnings)
		}
		if st.CredentialSetAt == nil || *st.CredentialSetAt != setAt || st.AdapterVersion == nil {
			t.Fatalf("%+v", st)
		}
	})
}

func warnStrings(ws []contract.WarningCode) []string {
	var out []string
	for _, w := range ws {
		out = append(out, string(w))
	}
	return out
}

func TestLiveSessionsAndSingleWriter(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	child := exec.Command("/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = child.Wait(); close(exited) }()
	t.Cleanup(func() { _ = child.Process.Kill() })
	reg := func(pid int, sid string) {
		writeFile(t, filepath.Join(e.cfg, "sessions", strconv.Itoa(pid)+".json"),
			`{"pid":`+strconv.Itoa(pid)+`,"sessionId":"`+sid+`","cwd":"`+e.space+`","status":"idle"}`)
	}
	reg(child.Process.Pid, testSID)
	reg(os.Getpid(), "2b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b")
	dead := exec.Command("/bin/sh", "-c", "exit 0")
	_ = dead.Run()
	reg(dead.Process.Pid, testSID)
	writeFile(t, filepath.Join(e.cfg, "sessions", "notes.json"), `{"pid":1,"sessionId":"x"}`)

	open, pids := e.a.SessionOpen(testSID)
	if !open || len(pids) != 1 || pids[0] != child.Process.Pid {
		t.Fatalf("open %v pids %v", open, pids)
	}
	ctx := context.Background()
	err := e.a.EnsureSingleWriter(ctx, testSID, "lease_lost", nil)
	var ce *contract.Error
	if !contract.IsCode(err, contract.CodeOpenInTerminal) || !asError(err, &ce) ||
		ce.Details["pausedReason"] != string(contract.PausedOpenInStaleTerminal) || ce.Details["sessionId"] != testSID {
		t.Fatalf("unwrapped TUI: %v", err)
	}
	w := &stopper{pid: child.Process.Pid}
	if err := e.a.EnsureSingleWriter(ctx, testSID, "kind_switch", w); err != nil {
		t.Fatalf("wrapped TUI: %v", err)
	}
	<-exited
	if w.reason != "kind_switch" {
		t.Fatalf("reason %q", w.reason)
	}
	if err := e.a.EnsureSingleWriter(ctx, "3b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b", "stale", nil); err != nil {
		t.Fatalf("closed session: %v", err)
	}
}

type stopper struct {
	pid    int
	reason string
}

func (s *stopper) StopWrapped(_ context.Context, _ string, reason string) (int, error) {
	s.reason = reason
	return 1, syscall.Kill(s.pid, syscall.SIGTERM)
}
