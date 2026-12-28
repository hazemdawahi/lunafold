// Package basic is the one adapter of every agent at the basic level (agent-profiles.md §6): it reads what it has to
// know from the agent's profile, keeps Lunafold's own record of each session, and gives an agent that has not got a
// conversation that conversation as text. What only one agent does stands in the file named after its kind.
package basic

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Options are what the adapter of one kind gets from its device.
type Options struct {
	Profile contract.AgentProfile
	Role    contract.DeviceKind
	// Argv starts the agent's program: the one found on a laptop, the copy installed on a machine.
	Argv []string
	// StateDir is this kind's own folder on this device, never synced. On a machine Owner must be able to pass the
	// folders above it, since the agent reads a long handover there.
	StateDir string
	// Home is the home folder of the person on a laptop, of the agent's user on a machine.
	Home string
	// Owner is the user a machine starts its agents as; nil is this process's own.
	Owner *contract.FileOwner
	// Environ is the environment of this process (default os.Environ).
	Environ func() []string
	// Keys are this device's keys for the profile's ways to sign in, by variable; nil: it has none.
	Keys func(ctx context.Context) map[string]string
	// SignedIn asks whether the agent is signed in (agent-profiles.md §2.1).
	SignedIn func(ctx context.Context, p contract.AgentProfile, argv, env []string) (contract.AgentAuthStatus, error)
	// Text takes the secrets out of what goes into the record, as events.Redactor.Text does for events (stream.md §8.7).
	Text func(string) string
	// Version is Lunafold's own, for a hello.
	Version string
	// Handover makes the text of a conversation (agent-profiles.md §7).
	Handover contract.BuildHandover
	// Note is what a server tells its agents of itself (environment.md §10.6); nil or "": nothing.
	Note   func() string
	Clock  contract.Clock
	Logger *slog.Logger
}

// Adapter is the contract.AgentAdapter of one basic kind.
type Adapter struct {
	o Options

	mu    sync.Mutex
	known map[string]agentSession // sessions.json, by Lunafold's session id
	facts map[string]*facts       // by session id
	// continued is the continuation prompt last made for a session: Lunafold wrote it, not the owner.
	continued map[string]string
	versions  map[string]string         // of Argv's program, by its size and time
	proved    string                    // the version whose settings were seen in force
	signedIn  *contract.AgentAuthStatus // the last answer of AuthStatus
	askAgain  bool                      // it is from before the last hello
	asking    *signInCheck              // the check that runs now
	signedOut bool                      // the last start asked for a sign-in; counts for an agent of the list
	named     []contract.ListedMode     // the modes that an agent named here of which the list knows none

	signingIn sync.Mutex // one sign-in at a time
}

var (
	_ contract.AgentAdapter    = (*Adapter)(nil)
	_ agentstate.Placer        = (*Adapter)(nil)
	_ agentstate.SessionLooker = (*Adapter)(nil)
	_ agentstate.DeviceRooter  = (*Adapter)(nil)
)

// New returns the adapter of o.Profile's kind. It refuses options without redaction: the record is synced.
func New(o Options) (*Adapter, error) {
	kind := o.Profile.Kind
	switch {
	case kind == "" || len(o.Argv) == 0 || o.Argv[0] == "" || (o.Role != contract.DeviceLaptop && o.Role != contract.DeviceMachine):
		return nil, contract.Errorf(contract.CodeInvalidRequest, "agent adapter %q: a profile, a program and a role are required", kind)
	case !filepath.IsAbs(o.StateDir) || !filepath.IsAbs(o.Home):
		return nil, contract.Errorf(contract.CodeInvalidRequest, "agent adapter %q: the state folder and the home folder must be absolute", kind)
	case o.SignedIn == nil || o.Text == nil || o.Handover == nil:
		return nil, contract.Errorf(contract.CodeInvalidRequest, "agent adapter %q: sign-in, redaction and handover are required", kind)
	case o.Role == contract.DeviceMachine && os.Geteuid() == 0 && (o.Owner == nil || o.Owner.UID == 0):
		return nil, contract.Errorf(contract.CodeInvalidRequest, "agent adapter %q: a machine's agent never runs as root, so its user is required", kind)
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
	a := &Adapter{o: o, facts: map[string]*facts{}, continued: map[string]string{}, versions: map[string]string{}}
	if err := os.MkdirAll(a.recordsDir(), 0o700); err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "agent adapter %q: %v", kind, err)
	}
	if o.Owner != nil { // the records stay closed to the agent, which only passes through
		if err := os.Chmod(o.StateDir, 0o711); err != nil {
			return nil, contract.Errorf(contract.CodeInternal, "agent adapter %q: %v", kind, err)
		}
	}
	a.loadSessions()
	return a, nil
}

// Kind is the profile's.
func (a *Adapter) Kind() string { return a.o.Profile.Kind }

// Name is the agent's name for people.
func (a *Adapter) Name() string { return a.o.Profile.Name }

// PhoneModes are the modes in which a web page may start it on this device, a session's first one first: nil for an agent
// without modes, and none for one that starts from no page (agents.md §3.12).
func (a *Adapter) PhoneModes() []contract.AgentModeName {
	p := a.profile()
	if p.WithoutModes() {
		return nil
	}
	out := []contract.AgentModeName{}
	for _, id := range p.PhoneModes(a.o.Role) {
		if m, ok := p.Mode(id); ok {
			out = append(out, contract.AgentModeName{ID: m.ID, Name: m.Name})
		}
	}
	return out
}

// profile is the agent's, with the modes that it named here last when the list knows none: many name them only to who is
// signed in, which the test of the list was not (agent-profiles.md §11.3).
func (a *Adapter) profile() contract.AgentProfile {
	p := a.o.Profile
	a.mu.Lock()
	defer a.mu.Unlock()
	if p.WithoutModes() && len(a.named) > 0 {
		l := *p.Listed
		l.Modes = a.named
		p = l.Profile()
	}
	return p
}

// names keeps the modes that the agent named at a start.
func (a *Adapter) names(modes []contract.ListedMode) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.named = modes
}

// Capabilities are what a session has through this adapter, whatever the agent itself can do: it always resumes, it has no
// hooks in a terminal, and it does not go on with a cut reply by itself.
func (a *Adapter) Capabilities() contract.AgentCaps {
	return contract.AgentCaps{ACPResume: true, ElicitationForm: true}
}

// ClientCapabilities are those of agents.md §2.4.
func (a *Adapter) ClientCapabilities() json.RawMessage {
	raw, _ := contract.Marshal(contract.AcpClientCapabilities{})
	return raw
}

// signInCheck is one question to the agent about its sign-in; st and err are set once done is closed.
type signInCheck struct {
	done chan struct{}
	st   contract.AgentAuthStatus
	err  error
}

// AuthStatus asks the agent, with the environment it runs in. A check can renew a sign-in: so one runs at a time, and the
// end of ctx never cuts it short (D-357). It goes on by its own limit, agentProbeTimeoutMs, and the caller gets the last
// answer. Each check starts the agent's program, so a yes holds for agentAuthCheckIntervalMs or until the next hello.
func (a *Adapter) AuthStatus(ctx context.Context) (contract.AgentAuthStatus, error) {
	a.mu.Lock()
	run, last := a.asking, a.signedIn
	if run == nil && !a.askAgain && last != nil && last.OK && a.o.Profile.SignIn.Status != nil {
		if age := a.o.Clock.Now().UnixMilli() - last.CheckedAt; age >= 0 && age < contract.AgentAuthCheckIntervalMs {
			a.mu.Unlock()
			return *last, nil
		}
	}
	if run == nil {
		a.askAgain = false
		run = &signInCheck{done: make(chan struct{})}
		a.asking = run
		go func() {
			run.st, run.err = a.askSignedIn(context.WithoutCancel(ctx))
			a.mu.Lock()
			if a.asking = nil; run.err == nil {
				a.signedIn = &run.st
			}
			a.mu.Unlock()
			close(run.done)
		}()
	}
	a.mu.Unlock()
	select {
	case <-run.done:
		return run.st, run.err
	case <-ctx.Done():
	}
	if last == nil {
		return contract.AgentAuthStatus{}, contract.Errorf(contract.CodeUnavailable, "%s has not said yet whether it is signed in", a.o.Profile.Name)
	}
	return *last, nil
}

func (a *Adapter) askSignedIn(ctx context.Context) (contract.AgentAuthStatus, error) {
	env, err := a.env(ctx, contract.SpawnOptions{})
	if err != nil {
		return contract.AgentAuthStatus{}, err
	}
	st, err := a.o.SignedIn(ctx, a.o.Profile, a.o.Argv, env)
	a.mu.Lock()
	if a.o.Profile.Listed != nil && a.signedOut {
		st.OK, st.Kind = false, contract.AuthNone
	}
	a.mu.Unlock()
	if st.CLIVersion == nil {
		if v, verr := a.version(ctx); verr == nil && v != "" {
			st.CLIVersion = &v
		}
	}
	return st, err
}

// SharedAndConfigMap is empty: the agent's own setup stays on its device (agent-profiles.md §3).
func (a *Adapter) SharedAndConfigMap(ctx context.Context, _ []contract.LocalSpace) ([]contract.StateFile, error) {
	return nil, ctx.Err()
}

// SharedDevicePath places nothing, as SharedAndConfigMap lists nothing.
func (a *Adapter) SharedDevicePath(string, []contract.LocalSpace) (string, bool) { return "", false }

// Sanitize refuses every file: none of this kind's is a config file.
func (a *Adapter) Sanitize(logicalPath string, _ []byte) ([]byte, []contract.Redaction, error) {
	return nil, nil, contract.Errorf(contract.CodeNotSupported, "%s has no config file %s", a.Kind(), logicalPath)
}

// ProjectDirName is the name every agent state folder of a project has (state.md §16); no record is kept by it.
func (a *Adapter) ProjectDirName(cwdAbs string) string {
	return agentstate.Enc(agentstate.EncInput(realpathOr(cwdAbs)))
}

// ContinuationEnv is empty: a cut reply goes on with the continuation prompt.
func (a *Adapter) ContinuationEnv() []string { return nil }

// ContinuationPrompt is the prompt of handoff.md §11 rule 4. A basic agent's subagents are not known to Lunafold.
func (a *Adapter) ContinuationPrompt(_ context.Context, sessionID string, c contract.Continuation) string {
	here := "your laptop"
	if a.o.Role == contract.DeviceMachine {
		here = "the cloud machine"
	}
	text := "Lunafold stopped your last turn before it ended, and now continues this session on " + here + "."
	if c.Reason == contract.ContinuationAgentRestarted {
		text = "Lunafold restarted this session while you were working, and your last turn was interrupted."
	}
	if c.TurnState == contract.TurnAwaitingPermission {
		text += " A permission request you made was cancelled; ask again if you still need it."
	}
	text += contract.OtherSystemText(c.FromOS, contract.HostOS()) + contract.OldFilesText(c.PendingPaths) + " Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly."
	a.mu.Lock()
	a.continued[sessionID] = text
	a.mu.Unlock()
	return text
}

// TUIResumeArgv is nil: sessions of the agent's own terminal stay there (agent-profiles.md §3).
func (a *Adapter) TUIResumeArgv(string, string) []string { return nil }

// Hooks is nil: a basic agent has none.
func (a *Adapter) Hooks() contract.HookInstaller { return nil }

// SessionMeta is nil: what turns modes off inside the agent are its settings (agent-profiles.md §4), which no pick changes.
func (a *Adapter) SessionMeta(string) json.RawMessage { return nil }

func realpathOr(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}
