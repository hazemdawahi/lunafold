// Package claude is the Claude Code AgentAdapter (agents.md §1–§5): the ACP adapter process, session
// discovery, the transcript tailer, turn state, titles, auth status, sanitization, TUI hooks and the
// hook handler.
package claude

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// Kind is the agent id; its namespace is agt_claude.
const Kind = "claude"

// Options configure an Adapter beyond NewAdapter's arguments. Empty fields get defaults.
type Options struct {
	Role contract.DeviceKind
	// Executable is the absolute path of `claude` (default: first `claude` on PATH, realpath'd; none on Windows, D-866).
	Executable string
	// ConfigDir is the Claude config dir; set only when the user set CLAUDE_CONFIG_DIR (laptop) or
	// for the agent user's dir (machine). Default: <Home>/.claude.
	ConfigDir string
	// Home is the agent's home directory (default: the process's home).
	Home string
	// TmpRoot is the Claude temp root <tmp>/claude-<uid> (default: computed for this OS and uid).
	TmpRoot string
	// AdapterPrefix is the npm prefix of claude-agent-acp (laptop default
	// ~/.lunafold/agents/claude-agent-acp/<pin>, machine <ToolDataDir>/acp/<pin>, where the runner installs it).
	AdapterPrefix string
	// LunafoldDir is ~/.lunafold (machine-setup.sh, displaced transcripts).
	LunafoldDir string
	// AgentUID and AgentGID are the user the machine runner starts agents as (default luna, 1000).
	AgentUID, AgentGID int
	// ExpectedCLIVersion returns the version the machine must run (the laptop's), "" when unknown.
	ExpectedCLIVersion func() string
	// Environ is the daemon's environment (default os.Environ); tests inject it.
	Environ func() []string
	// Clock is used for timestamps (default contract.SystemClock).
	Clock contract.Clock
	// GenerateManifest makes the laptop generate tooling/manifest.json (agents.md §5); NewAdapter
	// sets it on laptops.
	GenerateManifest bool
	// ToolSource says whether npm's public registry has this version of a global package as it is here (agents.md §5.1), ""
	// while that is not known. nil: the list names no source.
	ToolSource func(ctx context.Context, name, version string) contract.ToolSource
	// ToolDataDir is the machine's data volume for tool setup and the adapter (default /data).
	ToolDataDir string
	// AgentHome is the agent user's home on the machine, HOME of tool setup (default /home/luna).
	AgentHome string
}

// Adapter implements contract.AgentAdapter for Claude Code.
type Adapter struct {
	opts         Options
	userSetCfg   bool
	globalConfig string // ~/.claude.json or <CLAUDE_CONFIG_DIR>/.claude.json
	hooks        *HookInstaller
	// built is when New ran, by the wall clock that stamps files: on a machine, registry files from
	// before it are a previous start's (D-141).
	built time.Time

	mu          sync.Mutex
	spaces      []contract.LocalSpace
	meta        map[string]*transcriptMeta // by transcript path
	attachments map[string]attachment
	versionMemo map[string]string // executable@size@mtime → version
	cwdScan     map[string]cwdScan
	repoScan    map[string]repoScan
	manifest    []byte // last generated tooling/manifest.json
	manifestAt  time.Time
	unsaid      []string // the fields of it that say nothing of this computer (Unsaid)
	// projects are the folders Claude trusts here, of the global config whose size and time are projectsStamp.
	projects      map[string]bool
	projectsStamp string
	// auth is the last check of claude's sign-in that got an answer, authRun the one that runs now (AuthStatus).
	auth, authRun *authCheck
	// terminalModes is the permission mode that a terminal's own hooks named last here, by session (TUIResumeArgv).
	terminalModes map[string]string
}

var (
	_ contract.AgentAdapter    = (*Adapter)(nil)
	_ contract.ToolSetup       = (*Adapter)(nil)
	_ contract.AgentSignIn     = (*Adapter)(nil)
	_ contract.NewAgentAdapter = NewAdapter
	// the optional capabilities AgentStateSync uses
	_ agentstate.Placer           = (*Adapter)(nil)
	_ agentstate.OpenChecker      = (*Adapter)(nil)
	_ agentstate.SaidChecker      = (*Adapter)(nil)
	_ agentstate.TranscriptCopier = (*Adapter)(nil)
	_ agentstate.ConfigMerger     = (*Adapter)(nil)
	_ agentstate.Attacher         = (*Adapter)(nil)
	_ agentstate.DeviceRooter     = (*Adapter)(nil)
	_ agentstate.KindReporter     = (*Adapter)(nil)
	_ agentstate.Generator        = (*Adapter)(nil)
	_ agentstate.Unsayer          = (*Adapter)(nil)
)

// NewAdapter is A2's adapter constructor (contract.NewAgentAdapter). configDir is the Claude config
// dir when the user set one (CLAUDE_CONFIG_DIR), else "".
func NewAdapter(role contract.DeviceKind, executable, configDir string) (contract.AgentAdapter, error) {
	return New(Options{Role: role, Executable: executable, ConfigDir: configDir,
		GenerateManifest: role == contract.DeviceLaptop})
}

// New returns an Adapter with explicit options.
func New(opts Options) (*Adapter, error) {
	if opts.Role != contract.DeviceLaptop && opts.Role != contract.DeviceMachine {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "claude adapter: unknown role %q", opts.Role)
	}
	if opts.Environ == nil {
		opts.Environ = os.Environ
	}
	if opts.Clock == nil {
		opts.Clock = contract.SystemClock
	}
	if opts.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, contract.Errorf(contract.CodeInternal, "claude adapter: home directory: %v", err)
		}
		opts.Home = home
	}
	defaultCfg := filepath.Join(opts.Home, ".claude")
	userSet := opts.ConfigDir != "" && filepath.Clean(opts.ConfigDir) != defaultCfg
	if opts.ConfigDir == "" {
		opts.ConfigDir = defaultCfg
	}
	for name, p := range map[string]string{"config dir": opts.ConfigDir, "home": opts.Home} {
		if !filepath.IsAbs(p) {
			return nil, contract.Errorf(contract.CodeInvalidRequest, "claude adapter: %s is not absolute: %q", name, p)
		}
	}
	opts.ConfigDir = filepath.Clean(opts.ConfigDir)
	if opts.AgentUID == 0 && opts.AgentGID == 0 {
		opts.AgentUID, opts.AgentGID = 1000, 1000
	}
	uid := os.Getuid()
	if opts.Role == contract.DeviceMachine {
		uid = opts.AgentUID
	}
	if opts.TmpRoot == "" {
		opts.TmpRoot = defaultTmpRoot(opts.Environ(), uid)
	}
	if opts.LunafoldDir == "" {
		opts.LunafoldDir = filepath.Join(opts.Home, ".lunafold")
	}
	if opts.ToolDataDir == "" {
		opts.ToolDataDir = "/data"
	}
	if opts.AgentHome == "" {
		opts.AgentHome = "/home/luna"
	}
	if opts.AdapterPrefix == "" {
		if opts.Role == contract.DeviceMachine {
			opts.AdapterPrefix = filepath.Join(opts.ToolDataDir, "acp", contract.ClaudeAgentAcpVersion)
		} else {
			opts.AdapterPrefix = filepath.Join(opts.LunafoldDir, "agents", "claude-agent-acp", contract.ClaudeAgentAcpVersion)
		}
	}
	if opts.Executable == "" && runtime.GOOS != "windows" { // there it is the caller's (profiles.Program): npm's claude.cmd is no program
		if p, err := exec.LookPath("claude"); err == nil {
			if real, err := filepath.EvalSymlinks(p); err == nil {
				p = real
			}
			opts.Executable = p
		}
	}
	global := filepath.Join(opts.Home, ".claude.json")
	switch {
	case userSet && opts.Role == contract.DeviceMachine && filepath.Base(opts.ConfigDir) == ".claude":
		global = filepath.Join(filepath.Dir(opts.ConfigDir), ".claude.json")
	case userSet:
		global = filepath.Join(opts.ConfigDir, ".claude.json")
	}
	a := &Adapter{opts: opts, userSetCfg: userSet, globalConfig: global, built: time.Now(), meta: map[string]*transcriptMeta{},
		attachments: map[string]attachment{}, versionMemo: map[string]string{},
		cwdScan: map[string]cwdScan{}, repoScan: map[string]repoScan{}}
	a.hooks = NewHookInstaller(filepath.Join(opts.ConfigDir, "settings.json"), managedSettingsPath(opts.Environ()), opts.Clock, nil)
	return a, nil
}

// defaultTmpRoot is <tmp>/claude-<uid>: CLAUDE_CODE_TMPDIR, else /private/tmp on macOS, else $TMPDIR
// or /tmp (claude-state.md §1). On Windows it is WindowsTmpRoot.
func defaultTmpRoot(env []string, uid int) string {
	if runtime.GOOS == "windows" {
		return WindowsTmpRoot(env)
	}
	base := ""
	if v := lookupEnv(env, "CLAUDE_CODE_TMPDIR"); v != "" {
		base = v
	} else if runtime.GOOS == "darwin" {
		base = "/private/tmp"
	} else if v := lookupEnv(env, "TMPDIR"); v != "" {
		base = v
	} else {
		base = "/tmp"
	}
	return filepath.Join(base, "claude-"+strconv.Itoa(uid))
}

func lookupEnv(env []string, key string) string {
	if foldsVars {
		return lookupEnvFold(env, key)
	}
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && k == key {
			return v
		}
	}
	return ""
}

func managedSettingsPath(env []string) string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/ClaudeCode/managed-settings.json"
	case "windows":
		return windowsManagedSettings(env)
	}
	return "/etc/claude-code/managed-settings.json"
}

// machineFile is where Claude Code reads standing instructions for a whole Linux machine, from every project.
const machineFile = "/etc/claude-code/CLAUDE.md"

// MachineFile is the file in which a server tells its agents what it has (machine.md §7.12). It never syncs.
func (a *Adapter) MachineFile() string { return machineFile }

// Kind returns "claude".
func (a *Adapter) Kind() string { return Kind }

// Capabilities: Claude supports everything.
func (a *Adapter) Capabilities() contract.AgentCaps {
	return contract.AgentCaps{ACPResume: true, ACPLoad: true, ACPList: true, ElicitationForm: true, TUIHooks: true,
		BuiltInContinuation: true}
}

// ClientCapabilities are exactly agents.md §2.4.
func (a *Adapter) ClientCapabilities() json.RawMessage {
	raw, _ := contract.Marshal(contract.AcpClientCapabilities{})
	return raw
}

// ConfigDir is the Claude config dir <cfg>.
func (a *Adapter) ConfigDir() string { return a.opts.ConfigDir }

// GlobalConfigPath is ~/.claude.json (or <CLAUDE_CONFIG_DIR>/.claude.json).
func (a *Adapter) GlobalConfigPath() string { return a.globalConfig }

// TmpRoot is the Claude temp root <tmp>/claude-<uid>.
func (a *Adapter) TmpRoot() string { return a.opts.TmpRoot }

// AgentHome is the agent user's home on the machine, HOME of tool setup.
func (a *Adapter) AgentHome() string { return a.opts.AgentHome }

// Executable is the absolute path of the claude CLI ("" when not found).
func (a *Adapter) Executable() string { return a.opts.Executable }

// ProjectDirName is enc(realpath(cwd)) of state.md §16 for this device (the path as given when it
// does not exist). On Windows a folder that Claude Code made already, for the same path in other letters, is the one.
func (a *Adapter) ProjectDirName(cwdAbs string) string {
	name := agentstate.Enc(agentstate.EncInput(realpathOr(cwdAbs)))
	if runtime.GOOS != "windows" {
		return name
	}
	entries, _ := os.ReadDir(filepath.Join(a.opts.ConfigDir, "projects"))
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return sameProjectDir(names, name)
}

// ContinuationEnv are the agents.md §3.7 variables.
func (a *Adapter) ContinuationEnv() []string {
	return []string{"CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1", "CLAUDE_CODE_RESUME_SHOWS_CUT_OFF_CALLS=1"}
}

// sessionMeta turns Auto and Bypass permissions off in the agent (D-347). The ACP adapter (claude-agent-acp) drops Bypass
// permissions from the session's modes for allowDangerouslySkipPermissions false, and hands settings to Claude Code as
// its --settings, which outrank a project's files. With Auto off, a transcript or a settings file that names it starts
// in Manual, Plan mode asks for its commands instead of a model, and a subagent cannot ask for Auto either.
var sessionMeta = json.RawMessage(`{"claudeCode":{"options":{"allowDangerouslySkipPermissions":false,` +
	`"settings":{"disableAutoMode":"disable","permissions":{"disableBypassPermissionsMode":"disable"}}}}}`)

// pickedMeta opens the agent for the mode the owner picked, and for no more (D-375): Auto mode leaves Bypass permissions
// off; Bypass permissions has Auto on too.
var pickedMeta = map[string]json.RawMessage{
	"auto":              json.RawMessage(`{"claudeCode":{"options":{"allowDangerouslySkipPermissions":false,"settings":{"permissions":{"disableBypassPermissionsMode":"disable"}}}}}`),
	"bypassPermissions": json.RawMessage(`{"claudeCode":{"options":{"allowDangerouslySkipPermissions":true}}}`),
}

// SessionMeta is the `_meta` of session/new and session/resume (agents.md §2.4).
func (a *Adapter) SessionMeta(picked string) json.RawMessage {
	if m, ok := pickedMeta[picked]; ok {
		return m
	}
	return sessionMeta
}

// SessionMode is the permission mode on the transcript's last prompt: each prompt records its own.
func (a *Adapter) SessionMode(ctx context.Context, sessionID string) string {
	m, err := a.Meta(ctx, sessionID)
	if err != nil {
		return ""
	}
	return m.Mode
}

// terminalResumeModes are the modes a terminal gets back by itself when it was in one (TUIResumeArgv). Never Bypass
// permissions: nobody is at the keyboard for that start.
var terminalResumeModes = []string{contract.DefaultSessionMode, contract.AcceptEditsMode, "auto", "dontAsk"}

// sawTerminalMode keeps the permission mode that a hook of a terminal's Claude named for the session. It is kept in
// memory only: after a restart of this program a terminal comes back in the mode that asks.
func (a *Adapter) sawTerminalMode(sessionID, mode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.terminalModes == nil {
		a.terminalModes = map[string]string{}
	}
	a.terminalModes[sessionID] = mode
}

// TUIResumeArgv is ["claude", "--permission-mode", mode, "-r", id] plus the prompt when given. Nobody types this command,
// and without a mode Claude resumes in the one on the transcript's last prompt, which the router can write. So it names
// the mode: the one this device's own hooks saw in a terminal last, so that a session that ran in Auto there and went on
// in Accept edits on a server gets Auto back (D-343), else the mode that asks. The transcript can only narrow it: a
// reply that was cut in Plan or in the mode that asks goes on in that mode.
func (a *Adapter) TUIResumeArgv(sessionID, prompt string) []string {
	a.mu.Lock()
	mode := a.terminalModes[sessionID]
	a.mu.Unlock()
	if !slices.Contains(terminalResumeModes, mode) {
		mode = contract.DefaultSessionMode
	}
	if last := a.SessionMode(context.Background(), sessionID); last == "plan" || last == contract.DefaultSessionMode {
		mode = last
	}
	argv := []string{"claude", "--permission-mode", mode, "-r", sessionID}
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv
}

// Hooks returns the settings.json hook installer.
func (a *Adapter) Hooks() contract.HookInstaller { return a.hooks }

// attachment is the terminal that a session's hooks told of, and when: only a process that had its number by then
// counts as that terminal (proc.AliveSince).
type attachment struct {
	contract.RegistrationAttached
	told time.Time
}

// SetAttachment records (or with nil clears) the terminal attached to a session; registrations
// carry it (stream.md §7.5).
func (a *Adapter) SetAttachment(sessionID string, att *contract.RegistrationAttached) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if att == nil {
		delete(a.attachments, sessionID)
		return
	}
	a.attachments[sessionID] = attachment{*att, time.Now()}
}

// DeviceRoots are the directories of the paths StateMap, SessionDevicePath and SharedDevicePath
// return: the config dir, the temp root, ~/.lunafold and the global config's directory.
func (a *Adapter) DeviceRoots() []string {
	return []string{a.opts.ConfigDir, a.opts.TmpRoot, a.opts.LunafoldDir, filepath.Dir(a.globalConfig)}
}

// Attachment returns the terminal attached to a session: the one its hooks recorded, unless it was killed since, which
// runs no SessionEnd hook, else a live terminal process the registry names (wrapped false; the runtime marks its
// wrappers), else nil.
func (a *Adapter) Attachment(sessionID string) *contract.RegistrationAttached {
	a.mu.Lock()
	att, ok := a.attachments[sessionID]
	a.mu.Unlock()
	if ok && (att.PID == nil || proc.AliveSince(int(*att.PID), att.told.Add(registrySlack))) {
		return &att.RegistrationAttached
	}
	if pid, ok := a.terminalPID(sessionID); ok {
		return &contract.RegistrationAttached{Kind: "tui", PID: &pid}
	}
	return nil
}

// SessionKind is how a session was last driven here (registrations, stream.md §7.5): tui while a
// terminal is attached or when the transcript was written by the interactive CLI (entrypoint
// "cli"), else acp.
func (a *Adapter) SessionKind(ctx context.Context, sessionID string) contract.RunnerKind {
	if a.Attachment(sessionID) != nil {
		return contract.RunnerTUI
	}
	if m, err := a.Meta(ctx, sessionID); err == nil && m.Entrypoint == "cli" {
		return contract.RunnerTUI
	}
	return contract.RunnerACP
}

func (a *Adapter) now() int64 { return a.opts.Clock.Now().UnixMilli() }

// ctxErr wraps a context error as an *contract.Error.
func ctxErr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return contract.Errorf(contract.CodeUnavailable, "claude adapter: %v", err)
	}
	return nil
}
