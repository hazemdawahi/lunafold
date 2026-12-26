package claude

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// TestCommandEnv replaces the adapter command with a JSON argv array (tests only, agents.md §2.2).
const TestCommandEnv = "LUNAFOLD_ACP_AGENT_COMMAND"

const (
	envOAuthToken = "CLAUDE_CODE_OAUTH_TOKEN"
	envAPIKey     = "ANTHROPIC_API_KEY"
)

// machineAllow are the variables a machine agent inherits (agents.md §2.2); LC_* by prefix.
var machineAllow = map[string]bool{"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"LANG": true, "TZ": true, "TERM": true, "NODE_OPTIONS": true}

// neverSet are variables Lunafold never passes to an agent it starts, whatever their origin, so synced
// transcripts are never trimmed or stopped (agents.md §2.2, CR-32).
var neverSet = map[string]bool{"CLAUDE_CODE_SKIP_PROMPT_HISTORY": true, "CLAUDE_CODE_TRANSCRIPT_LOCAL_GC": true}

// neverPassed are the machine's forbidden variables (also refused in ExtraEnv everywhere).
func neverPassed(k string) bool {
	k = varName(k)
	switch k {
	case "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
		"CLAUDE_CODE_OAUTH_REFRESH_TOKEN", "ANTHROPIC_PROFILE", "ANTHROPIC_FEDERATION_RULE_ID", "ANTHROPIC_ORGANIZATION_ID":
		return true
	}
	return strings.HasPrefix(k, "LUNAFOLD_") || strings.HasPrefix(k, "FLY_") || strings.HasPrefix(k, "AWS_") ||
		strings.HasPrefix(k, "GOOGLE_")
}

// SelectCredential picks the one machine credential from env (agents.md §2.2, D-25): the OAuth token
// wins over an API key, with warning multiple_credentials when both are set.
func SelectCredential(env []string) (*contract.AgentCredential, []contract.WarningCode) {
	oauth, key := lookupEnv(env, envOAuthToken), lookupEnv(env, envAPIKey)
	switch {
	case oauth != "" && key != "":
		return &contract.AgentCredential{Kind: contract.AuthSubscription, Value: oauth},
			[]contract.WarningCode{contract.WarnMultipleCredentials}
	case oauth != "":
		return &contract.AgentCredential{Kind: contract.AuthSubscription, Value: oauth}, nil
	case key != "":
		return &contract.AgentCredential{Kind: contract.AuthAPIKey, Value: key}, nil
	}
	return nil, nil
}

// AgentEnv builds the agent environment of agents.md §2.2 from the daemon's environment.
func (a *Adapter) AgentEnv(opts contract.SpawnOptions) ([]string, error) {
	exe := opts.Executable
	if exe == "" {
		exe = a.opts.Executable
	}
	if exe == "" || !filepath.IsAbs(exe) {
		return nil, contract.Errorf(contract.CodeAgentStartFailed, "claude executable is not an absolute path: %q", exe)
	}
	base := a.opts.Environ()
	vars := map[string]string{} // by varName; each name as it was given, and its value
	var order []string
	set := func(k, v string) {
		name := varName(k)
		if _, ok := vars[name]; !ok {
			order = append(order, name)
		}
		vars[name] = k + "=" + v
	}
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		name := varName(k)
		if !ok || neverSet[name] {
			continue
		}
		if a.opts.Role == contract.DeviceMachine {
			if machineAllow[name] || strings.HasPrefix(name, "LC_") {
				set(k, v)
			}
			continue
		}
		if !strings.HasPrefix(name, "LUNAFOLD_") && name != "CLAUDE_CONFIG_DIR" {
			set(k, v)
		}
	}
	if a.opts.Role == contract.DeviceMachine {
		set("PATH", a.npmPath(strings.TrimPrefix(vars["PATH"], "PATH="))) // the tools of tool setup (agents.md §5)
	}
	set("CLAUDE_AGENT_ACP_PROTOCOL", "v"+strconv.Itoa(contract.AcpProtocolVersion))
	set("CLAUDE_CODE_EXECUTABLE", exe)
	if a.opts.Role != contract.DeviceMachine {
		set(contract.ACPAgentEnv, "1") // its claude runs the user's hooks too; Lunafold's then do nothing (agents.md §4.3)
	}
	for _, kv := range a.ContinuationEnv() {
		k, v, _ := strings.Cut(kv, "=")
		set(k, v)
	}
	if opts.Home != "" {
		set("HOME", opts.Home)
		if foldsVars { // the home of Windows' own programs
			set("USERPROFILE", opts.Home)
		}
	}
	if opts.TmpDir != "" {
		set("CLAUDE_CODE_TMPDIR", opts.TmpDir)
	}
	cfg := opts.ConfigDir
	if cfg == "" && a.userSetCfg {
		cfg = a.opts.ConfigDir
	}
	if a.opts.Role == contract.DeviceMachine {
		set("DISABLE_AUTOUPDATER", "1")
		set("DISABLE_UPDATES", "1")
	} else if cfg != "" {
		set("CLAUDE_CONFIG_DIR", cfg)
	}
	cred := opts.Credential
	if cred == nil && a.opts.Role == contract.DeviceMachine {
		cred, _ = SelectCredential(base)
	}
	if cred != nil {
		delete(vars, envOAuthToken)
		delete(vars, envAPIKey)
		switch cred.Kind {
		case contract.AuthSubscription:
			set(envOAuthToken, cred.Value)
		case contract.AuthAPIKey:
			set(envAPIKey, cred.Value)
		default:
			return nil, contract.Errorf(contract.CodeAgentStartFailed, "unsupported credential kind %q", cred.Kind)
		}
	}
	for _, kv := range opts.ExtraEnv {
		k, v, ok := strings.Cut(kv, "=")
		name := varName(k)
		if !ok || k == "" || neverPassed(k) || neverSet[name] || name == envOAuthToken || name == envAPIKey ||
			name == "CLAUDE_CONFIG_DIR" || agentstate.IsCredentialVar(k) {
			continue
		}
		set(k, v)
	}
	out := make([]string, 0, len(order))
	for _, name := range order {
		if kv, ok := vars[name]; ok {
			out = append(out, kv)
			delete(vars, name) // a credential that was replaced is in order twice
		}
	}
	return out, nil
}

// command returns the adapter argv: LUNAFOLD_ACP_AGENT_COMMAND (tests) or node + the pinned adapter.
func (a *Adapter) command() ([]string, bool, error) {
	if raw := lookupEnv(a.opts.Environ(), TestCommandEnv); raw != "" {
		var argv []string
		if err := json.Unmarshal([]byte(raw), &argv); err != nil || len(argv) == 0 || argv[0] == "" {
			return nil, true, contract.Errorf(contract.CodeAgentStartFailed, "%s must be a non-empty JSON array of strings", TestCommandEnv)
		}
		return argv, true, nil
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return nil, false, contract.Errorf(contract.CodeAgentStartFailed, "node not found on PATH")
	}
	script := filepath.Join(a.opts.AdapterPrefix, "node_modules", "@agentclientprotocol", "claude-agent-acp", "dist", "index.js")
	if _, err := os.Stat(script); err != nil {
		return nil, false, contract.Errorf(contract.CodeAgentStartFailed, "claude-agent-acp %s is not installed at %s",
			contract.ClaudeAgentAcpVersion, a.opts.AdapterPrefix)
	}
	return []string{node, script}, false, nil
}

var semverRe = regexp.MustCompile(`\d+\.\d+\.\d+`)

// CLIVersion runs `claude --version` and returns the first semver (agents.md §3.6), memoized per
// executable size and mtime.
func (a *Adapter) CLIVersion(ctx context.Context, exe string) (string, error) {
	if exe == "" {
		exe = a.opts.Executable
	}
	st, err := os.Stat(exe)
	if err != nil {
		return "", contract.Errorf(contract.CodeAgentStartFailed, "claude not found: %v", err)
	}
	memo := exe + "@" + strconv.FormatInt(st.Size(), 10) + "@" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
	a.mu.Lock()
	v, ok := a.versionMemo[memo]
	a.mu.Unlock()
	if ok {
		return v, nil
	}
	out, err := proc.Command(ctx, exe, "--version").Output()
	if err != nil {
		return "", contract.Errorf(contract.CodeAgentStartFailed, "claude --version: %v", err)
	}
	v = semverRe.FindString(string(out))
	if v == "" {
		return "", contract.Errorf(contract.CodeAgentStartFailed, "claude --version printed no version")
	}
	a.mu.Lock()
	a.versionMemo[memo] = v
	a.mu.Unlock()
	return v, nil
}

// CompareVersions compares dotted numeric versions (a < b → -1).
func CompareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
	}
	return 0
}

// agentUser is the user that a server's runner, which is root, starts agents as; ok is false where that is this process's own.
func (a *Adapter) agentUser() (uid, gid int, ok bool) {
	if a.opts.Role != contract.DeviceMachine || os.Geteuid() != 0 {
		return 0, 0, false
	}
	uid, gid = a.opts.AgentUID, a.opts.AgentGID
	if u, err := user.Lookup("luna"); err == nil {
		uid, _ = strconv.Atoi(u.Uid)
		gid, _ = strconv.Atoi(u.Gid)
	}
	return uid, gid, true
}

// Spawn starts the ACP adapter in its own process group with stderr in LogDir (agents.md §2.1–§2.3).
// The claude CLI must be at least claudeCodeMinVersion (agent_start_failed {cliVersion}); the
// version is not checked when LUNAFOLD_ACP_AGENT_COMMAND replaces the adapter.
func (a *Adapter) Spawn(ctx context.Context, opts contract.SpawnOptions) (contract.AgentProcess, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if st, err := os.Stat(opts.Cwd); err != nil || !st.IsDir() || !filepath.IsAbs(opts.Cwd) {
		return nil, contract.Errorf(contract.CodeAgentStartFailed, "session cwd %q does not exist", opts.Cwd)
	}
	argv, testCmd, err := a.command()
	if err != nil {
		return nil, err
	}
	env, err := a.AgentEnv(opts)
	if err != nil {
		return nil, err
	}
	if !testCmd {
		exe := lookupEnv(env, "CLAUDE_CODE_EXECUTABLE")
		v, err := a.CLIVersion(ctx, exe)
		if err != nil {
			return nil, err
		}
		if CompareVersions(v, contract.ClaudeCodeMinVersion) < 0 {
			return nil, contract.Errorf(contract.CodeAgentStartFailed, "claude %s is older than %s", v,
				contract.ClaudeCodeMinVersion).WithDetails(map[string]any{"cliVersion": v})
		}
	}
	if opts.LogDir == "" {
		return nil, contract.NewError(contract.CodeAgentStartFailed, "no log directory")
	}
	if err := os.MkdirAll(opts.LogDir, 0o700); err != nil {
		return nil, contract.Errorf(contract.CodeAgentStartFailed, "log dir: %v", err)
	}
	name := opts.LogName
	if name == "" {
		name = "agent-" + contract.NewULID(a.opts.Clock.Now()) + ".log"
	}
	logf, err := os.OpenFile(filepath.Join(opts.LogDir, filepath.Base(name)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, contract.Errorf(contract.CodeAgentStartFailed, "agent log: %v", err)
	}
	return a.startProcess(argv, opts.Cwd, env, logf)
}
