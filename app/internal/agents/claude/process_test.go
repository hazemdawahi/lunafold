package claude

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
	for k, want := range map[string]string{"CLAUDE_AGENT_ACP_PROTOCOL": "v1", "CLAUDE_CODE_EXECUTABLE": abs("/opt/test/claude"),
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
	a2, err := New(Options{Role: contract.DeviceLaptop, Home: e.home, ConfigDir: cfg, Executable: abs("/opt/test/claude"),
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
	onlyOnAServer(t)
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
		"NODE_OPTIONS": "--x", "CLAUDE_AGENT_ACP_PROTOCOL": "v1", "CLAUDE_CODE_EXECUTABLE": abs("/opt/test/claude"),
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

// A project's tools stand first on the agent's PATH (environment.md §10.5), and the adapter runs with the machine's own Node.
func TestAgentEnvProjectPath(t *testing.T) {
	e := newEnv(t, contract.DeviceMachine, []string{"PATH=/usr/bin", "HOME=/home/luna"})
	const path = "/data/spaces/dev/shop/.venv/bin:/run/lunafold/path/0123456789abcdef/node/bin:/usr/bin:/data/npm-global/bin"
	env, err := e.a.AgentEnv(contract.SpawnOptions{ExtraEnv: []string{"PATH=" + path, "UV_CACHE_DIR=/data/cache/uv"}})
	if err != nil {
		t.Fatal(err)
	}
	if m := envMap(env); m["PATH"] != path || m["PATH#dup"] != "" || m["UV_CACHE_DIR"] != "/data/cache/uv" {
		t.Fatalf("%q", env)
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

// fakeClaude writes a program that answers --version and auth status.
func fakeClaude(t *testing.T, dir, version, authJSON string, exit int) string {
	t.Helper()
	return writeProgram(t, dir, "claude", "case \"$1\" in\n--version) echo \""+version+" (Claude Code)\";;\nauth) printf '%s' '"+
		authJSON+"'; exit "+strconv.Itoa(exit)+";;\nesac\n",
		"if \"%~1\"==\"--version\" echo "+version+" (Claude Code)\nif not \"%~1\"==\"auth\" exit /b 0\necho "+authJSON+"\nexit /b "+strconv.Itoa(exit)+"\n")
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
