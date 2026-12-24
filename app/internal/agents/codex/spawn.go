package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// spawnTestCommand replaces codex-acp with a JSON array of arguments (tests only, agents.md §2.2).
const spawnTestCommand = "LUNAFOLD_ACP_AGENT_COMMAND"

func spawnFailed(format string, args ...any) *contract.Error {
	return contract.Errorf(contract.CodeAgentStartFailed, format, args...)
}

// Spawn starts codex-acp behind the proxy (agents.md §8.1 to §8.3). Executable, Home, ConfigDir, TmpDir and Credential of
// the options are another agent's: Codex's program, folders and key came with New.
func (a *Adapter) Spawn(ctx context.Context, opts contract.SpawnOptions) (contract.AgentProcess, error) {
	if err := treeReady(); err != nil {
		return nil, err
	}
	if st, err := os.Stat(opts.Cwd); err != nil || !st.IsDir() || !filepath.IsAbs(opts.Cwd) {
		return nil, spawnFailed("the session's folder %q does not exist", opts.Cwd)
	}
	if opts.LogDir == "" {
		return nil, spawnFailed("no log directory")
	}
	argv, program, err := a.spawnProgram(ctx)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(opts.LogDir, 0o700); err != nil {
		return nil, spawnFailed("log dir: %v", err)
	}
	name := cmp.Or(opts.LogName, "agent-"+contract.NewULID(a.o.Clock.Now())+".log")
	log, err := os.OpenFile(filepath.Join(opts.LogDir, filepath.Base(name)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, spawnFailed("agent log: %v", err)
	}
	key := a.key(ctx)
	vars := a.env(opts.ExtraEnv)
	vars["CODEX_PATH"], vars["CODEX_CONFIG"], vars["NO_BROWSER"] = program, a.settings(opts.Cwd, key != ""), "1"
	if key != "" { // the key alone signs nobody in
		vars["CODEX_API_KEY"], vars["DEFAULT_AUTH_REQUEST"] = key, `{"methodId":"api-key"}`
	}
	cmd := treeCommand(context.WithoutCancel(ctx), a.o.Owner, argv...)
	cmd.Dir, cmd.Env = opts.Cwd, spawnEnv(vars)
	p, err := a.startProxy(cmd, log)
	if err != nil {
		log.Close()
		return nil, spawnFailed("start codex-acp: %v", err)
	}
	return p, nil
}

// spawnProgram returns the command of codex-acp and the codex program that it starts, which must be new enough.
func (a *Adapter) spawnProgram(ctx context.Context) (argv []string, program string, err error) {
	for _, kv := range a.o.Environ() {
		if text, ok := strings.CutPrefix(kv, spawnTestCommand+"="); ok && text != "" {
			if err := json.Unmarshal([]byte(text), &argv); err != nil || len(argv) == 0 || argv[0] == "" {
				return nil, "", spawnFailed("%s must be a non-empty JSON array of strings", spawnTestCommand)
			}
			return argv, cmp.Or(a.o.Executable, argv[0]), nil
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return nil, "", spawnFailed("node not found on PATH")
	}
	if !a.adapterInstalled() {
		return nil, "", spawnFailed("codex-acp %s is not installed at %s", contract.CodexAcpVersion, a.o.AdapterPrefix)
	}
	if program, err = a.program(); err != nil {
		return nil, "", err
	}
	v, err := a.version(ctx, program)
	if err != nil {
		return nil, "", err
	}
	if semver.Compare("v"+v, "v"+contract.CodexMinVersion) < 0 {
		return nil, "", spawnFailed("codex %s is older than %s", v, contract.CodexMinVersion).WithDetails(map[string]any{"cliVersion": v})
	}
	return []string{node, filepath.Join(a.adapterFolder(), "dist", "index.js")}, program, nil
}

func (a *Adapter) adapterFolder() string {
	return filepath.Join(a.o.AdapterPrefix, "node_modules", "@agentclientprotocol", "codex-acp")
}

func (a *Adapter) adapterInstalled() bool {
	var pkg struct{ Version string }
	raw, err := os.ReadFile(filepath.Join(a.adapterFolder(), "package.json"))
	return err == nil && json.Unmarshal(raw, &pkg) == nil && pkg.Version == contract.CodexAcpVersion
}

// program is the codex program. It is looked for, and its links are followed, at every use: an update can put it into
// another folder, and it can be installed while this process runs.
func (a *Adapter) program() (string, error) {
	p := a.o.Executable
	if p == "" {
		var err error
		if p, err = exec.LookPath("codex"); err != nil {
			return "", spawnFailed("codex was not found: %v", err)
		}
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", spawnFailed("codex was not found: %v", err)
	}
	return real, nil
}

// command is a short command of Codex's own, in a folder where no project has a say.
func (a *Adapter) command(ctx context.Context, program string, args ...string) *exec.Cmd {
	cmd := treeCommand(ctx, a.o.Owner, append([]string{program}, args...)...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = string(filepath.Separator), spawnEnv(a.env(nil)), a.exitWait
	return cmd
}

// spawnVersion remembers what the program said of its version, while its file stays the same.
type spawnVersion struct {
	mu   sync.Mutex
	of   os.FileInfo
	text string
}

var spawnVersionText = regexp.MustCompile(`\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?`)

func (a *Adapter) version(ctx context.Context, program string) (string, error) {
	st, err := os.Stat(program)
	if err != nil {
		return "", spawnFailed("codex was not found: %v", err)
	}
	m := &a.cli
	m.mu.Lock()
	defer m.mu.Unlock()
	if authSame(st, m.of) {
		return m.text, nil
	}
	out, err := a.command(ctx, program, "--version").Output()
	v := spawnVersionText.FindString(string(out))
	if err != nil || v == "" {
		return "", spawnFailed("codex did not say its version (%v)", err)
	}
	m.of, m.text = st, v
	return v, nil
}

// spawnInherits are the variables that a machine's agent gets from the runner (agents.md §2.2), beside LC_*.
var spawnInherits = []string{"PATH", "USER", "LOGNAME", "SHELL", "LANG", "TZ", "TERM", "NODE_OPTIONS"}

// spawnOwn are the variables that only Lunafold sets, or nobody (agents.md §8.2). APP_SERVER_LOGS makes codex-acp write
// every prompt, answer and key into a file that others can read.
var spawnOwn = []string{"APP_SERVER_LOGS", "CODEX_API_KEY", "CODEX_CONFIG", "CODEX_HOME", "CODEX_PATH", "DEFAULT_AUTH_REQUEST",
	"INITIAL_AGENT_MODE", "MODEL_PROVIDER"}

// env is the environment of every program of Codex's (agents.md §8.2): what it may inherit, extra, and its folders.
func (a *Adapter) env(extra []string) map[string]string {
	machine := a.o.Role == contract.DeviceMachine
	vars := map[string]string{}
	for _, kv := range a.o.Environ() {
		if k, v, _ := strings.Cut(kv, "="); !machine || slices.Contains(spawnInherits, k) || strings.HasPrefix(k, "LC_") {
			vars[k] = v
		}
	}
	for _, kv := range extra {
		if k, v, _ := strings.Cut(kv, "="); !agentstate.IsCredentialVar(k) {
			vars[k] = v
		}
	}
	maps.DeleteFunc(vars, func(k, _ string) bool {
		return k == "" || strings.HasPrefix(k, "LUNAFOLD_") || slices.Contains(spawnOwn, k)
	})
	vars["HOME"] = a.o.Home
	if machine {
		vars["PATH"] = strings.TrimPrefix(vars["PATH"]+":"+filepath.Join(a.o.DataDir, "npm-global", "bin"), ":") // the tools of agents.md §5
	} else {
		vars[contract.ACPAgentEnv] = "1"
	}
	if machine || a.ownHome {
		vars["CODEX_HOME"] = a.o.CodexHome
	}
	return vars
}

func spawnEnv(vars map[string]string) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		out = append(out, k+"="+vars[k])
	}
	return out
}
