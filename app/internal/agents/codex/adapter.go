// Package codex is the contract.AgentAdapter of OpenAI's Codex (agents.md §8): its session files, its process behind
// codex-acp, its lock, its sign-in state, and what a folder can make it do. A computer syncs the sessions that a person types
// with Codex, and starts nothing of it but "codex --version" (§8.5).
package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Kind is the agent id; its namespace is agt_codex.
const Kind = "codex"

// Options are what the adapter gets from its device. Empty fields get defaults.
type Options struct {
	Role contract.DeviceKind
	// BackgroundOnly: no sessions of our own (config.md §3); the zero value is with them.
	BackgroundOnly bool
	// Executable is the absolute path of the codex program, or of a link to it. Default: the first codex on PATH. On a
	// machine it is the program inside Lunafold's own copy, never the package's codex.js, which can update itself.
	Executable string
	// Home is the home folder of the person on a laptop, of the agent's user on a machine (default: this process's).
	Home string
	// CodexHome is CODEX_HOME. On a laptop it is set only when the owner set it (default <Home>/.codex); on a machine the
	// default is <DataDir>/codex-home.
	CodexHome string
	// AdapterPrefix is the npm prefix of codex-acp (default: <LunafoldDir>/agents/codex-acp/<codexAcpVersion> on a laptop,
	// <DataDir>/codex-acp/<codexAcpVersion> on a machine).
	AdapterPrefix string
	// LunafoldDir is ~/.lunafold, DataDir a machine's data volume (default /data).
	LunafoldDir string
	DataDir     string
	// Owner is the user a machine starts its agents as; nil is this process's own.
	Owner *contract.FileOwner
	// Keys are this machine's keys for Codex, by variable (OPENAI_API_KEY); nil: it has none. A laptop never gets one:
	// codex-acp would store it in the owner's own auth.json (agents.md §8.2).
	Keys func(ctx context.Context) map[string]string
	// Environ is the environment of this process (default os.Environ).
	Environ func() []string
	Clock   contract.Clock
	Logger  *slog.Logger
}

// Adapter is the contract.AgentAdapter of Codex.
type Adapter struct {
	o Options
	// ownHome: the owner set CODEX_HOME on this laptop, so Codex gets it from Lunafold too.
	ownHome bool
	files   files // the sessions on this device's disk (sessions.go)
	runs    runs  // the sessions whose Codex this adapter started (cut.go)
	cli     spawnVersion
	where   whereAsked // where.go
	secrets authSecrets
	disk    proxyDisk
	// exitWait and lockWait are agentExitWaitMs and agentLockWaitMs.
	exitWait, lockWait time.Duration
}

// proxyDisk is what the process and the lock ask about the session files: this adapter.
type proxyDisk interface {
	find(sid string) (chat, bool)
	holds(sid, messageID string) bool
	ended(sid string) bool
}

var (
	_ contract.AgentAdapter      = (*Adapter)(nil)
	_ contract.CutReplier        = (*Adapter)(nil)
	_ contract.SessionGuard      = (*Adapter)(nil)
	_ contract.TranscriptChecker = (*Adapter)(nil)
	_ contract.NewAgentAdapter   = NewAdapter
	// what the agent state sync asks beside them
	_ agentstate.Placer        = (*Adapter)(nil)
	_ agentstate.SessionLooker = (*Adapter)(nil)
	_ agentstate.WorkLister    = (*Adapter)(nil)
	_ agentstate.OpenChecker   = (*Adapter)(nil)
	_ agentstate.Attacher      = (*Adapter)(nil)
	_ agentstate.KindReporter  = (*Adapter)(nil)
	_ agentstate.DeviceRooter  = (*Adapter)(nil)
	_ agentstate.SaidChecker   = (*Adapter)(nil)
)

// NewAdapter is the contract.NewAgentAdapter of Codex; codexHome is CODEX_HOME when it was set, else "".
func NewAdapter(role contract.DeviceKind, executable, codexHome string) (contract.AgentAdapter, error) {
	return New(Options{Role: role, Executable: executable, CodexHome: codexHome})
}

// New returns the adapter of o.
func New(o Options) (*Adapter, error) {
	if o.Role != contract.DeviceLaptop && o.Role != contract.DeviceMachine {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "codex adapter: unknown role %q", o.Role)
	}
	if o.Environ == nil {
		o.Environ = os.Environ
	}
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, contract.Errorf(contract.CodeInternal, "codex adapter: home directory: %v", err)
		}
		o.Home = home
	}
	o.LunafoldDir = cmp.Or(o.LunafoldDir, filepath.Join(o.Home, ".lunafold"))
	o.DataDir = cmp.Or(o.DataDir, "/data")
	ownHome := o.Role == contract.DeviceLaptop && o.CodexHome != ""
	home, prefix := filepath.Join(o.Home, ".codex"), filepath.Join(o.LunafoldDir, "agents", "codex-acp", contract.CodexAcpVersion)
	if o.Role == contract.DeviceMachine {
		home, prefix = filepath.Join(o.DataDir, "codex-home"), filepath.Join(o.DataDir, "codex-acp", contract.CodexAcpVersion)
	}
	o.CodexHome, o.AdapterPrefix = cmp.Or(o.CodexHome, home), cmp.Or(o.AdapterPrefix, prefix)
	for name, p := range map[string]string{"home": o.Home, "CODEX_HOME": o.CodexHome, "adapter prefix": o.AdapterPrefix, "executable": o.Executable} {
		if !filepath.IsAbs(p) && (p != "" || name != "executable") {
			return nil, contract.Errorf(contract.CodeInvalidRequest, "codex adapter: %s is not absolute: %q", name, p)
		}
	}
	if o.Role == contract.DeviceMachine && o.Owner == nil && os.Geteuid() == 0 {
		return nil, contract.NewError(contract.CodeInvalidRequest, "codex adapter: a machine's runner starts no agent as root")
	}
	o.CodexHome = filepath.Clean(o.CodexHome)
	a := &Adapter{o: o, ownHome: ownHome, exitWait: contract.AgentExitWaitMs * time.Millisecond, lockWait: contract.AgentLockWaitMs * time.Millisecond}
	a.disk = a
	return a, nil
}

// Kind returns "codex".
func (a *Adapter) Kind() string { return Kind }

// Capabilities: Codex has no hooks of Lunafold's yet, and does not go on with a cut reply by itself.
func (a *Adapter) Capabilities() contract.AgentCaps {
	return contract.AgentCaps{ACPResume: true, ACPLoad: true, ACPList: true, ElicitationForm: true}
}

// ClientCapabilities are those of agents.md §2.4.
func (a *Adapter) ClientCapabilities() json.RawMessage {
	raw, _ := contract.Marshal(contract.AcpClientCapabilities{})
	return raw
}

// CodexHome is CODEX_HOME on this device.
func (a *Adapter) CodexHome() string { return a.o.CodexHome }

// SharedAndConfigMap is empty: only sessions of Codex sync (state.md §13.2).
func (a *Adapter) SharedAndConfigMap(ctx context.Context, _ []contract.LocalSpace) ([]contract.StateFile, error) {
	return nil, ctx.Err()
}

// SharedDevicePath places nothing, as SharedAndConfigMap lists nothing.
func (a *Adapter) SharedDevicePath(string, []contract.LocalSpace) (string, bool) { return "", false }

// Sanitize refuses every file: none of Codex's config files syncs.
func (a *Adapter) Sanitize(logicalPath string, _ []byte) ([]byte, []contract.Redaction, error) {
	return nil, nil, contract.Errorf(contract.CodeNotSupported, "codex has no config file %s", logicalPath)
}

// ProjectDirName is the name every agent state folder of a project has (state.md §16); no session of Codex is kept by it.
func (a *Adapter) ProjectDirName(cwdAbs string) string {
	return agentstate.Enc(agentstate.EncInput(realpathOr(cwdAbs)))
}

// ContinuationEnv is empty: a cut reply goes on with the continuation prompt.
func (a *Adapter) ContinuationEnv() []string { return nil }

// TUIResumeArgv is nil until sessions of Codex move into its terminal.
func (a *Adapter) TUIResumeArgv(string, string) []string { return nil }

// Hooks is nil: Lunafold installs none into Codex yet.
func (a *Adapter) Hooks() contract.HookInstaller { return nil }

// SessionMeta is nil: what Lunafold switches off inside Codex are its settings (agents.md §8.2).
func (a *Adapter) SessionMeta(string) json.RawMessage { return nil }

func realpathOr(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}
