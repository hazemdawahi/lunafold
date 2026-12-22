package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// The agent's own sign-in on this machine (agents.md §3.10, D-355). `lunafold agent login` runs it in the container and
// leaves its time in agent-sign-in.json; the runner looks there at its start and with every health.json it writes.

// signInAgent is Claude's name in agent-sign-in.json.
const signInAgent = "claude"

// signInLook is how often `lunafold agent login` looks whether the machine is ready.
const signInLook = 500 * time.Millisecond

func signInPath(data string) string { return filepath.Join(data, "state", "agent-sign-in.json") }

// signIns is agent-sign-in.json: when each agent last signed in here, in ms.
func signIns(data string) map[string]int64 {
	var m map[string]int64
	if raw, err := os.ReadFile(signInPath(data)); err != nil || json.Unmarshal(raw, &m) != nil || m == nil {
		return map[string]int64{}
	}
	return m
}

// ErrKeyInUse ends an AgentLogin with ifNeeded on a machine whose agents use an API key: it needs no sign-in, and one
// would take the place of a key that the owner set after his last (agents.md §3.10).
var ErrKeyInUse = errors.New("the machine uses an API key")

// ErrHomeNotKept ends an AgentLogin on an own server whose agents' home is not on a volume: the login would end with
// the container, while the credential it replaced would stay out of use (D-356).
var ErrHomeNotKept = errors.New("a sign-in here would be lost at the next update, because /home/luna and /Users are not on volumes. " +
	"Install Lunafold on this server again, or add the volumes of deploy/compose.yaml, then sign in again")

// signedInSince reports whether an agent that last signed in at (0: never) did so after the credential of the
// environment was set. An API key without a date counts as older, and so does every token, whatever its date: an older
// Lunafold can still write one, and a token is used only until the agent has signed in (agents.md §2.2).
func (e Env) signedInSince(at int64) bool {
	token := e.Credential != nil && e.Credential.Kind == contract.AuthSubscription
	return at > 0 && (token || e.CredentialSetAt == nil || at > *e.CredentialSetAt)
}

// onRootFS reports whether dir lies on the root file system, under no other mount, by /proc/self/mountinfo below root
// (field 5 is the mount point); false where that file cannot be read. In a container that is what ends with it.
func onRootFS(root, dir string) bool {
	raw, err := os.ReadFile(filepath.Join(root, "proc", "self", "mountinfo"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(line); len(f) > 4 && f[4] != "/" && (dir == f[4] || strings.HasPrefix(dir, f[4]+"/")) {
			return false
		}
	}
	return true
}

// AgentLogin opens the agent's own sign-in on the given terminal, or with ifNeeded only when the agent has no login yet
// and no API key is in use, and tells the runner about it. waiting is called once when it has to wait for the machine
// first.
func AgentLogin(ctx context.Context, o Options, ifNeeded bool, stdin io.Reader, stdout, stderr io.Writer, waiting func()) (contract.AgentAuthStatus, error) {
	if c := o.Env.Credential; ifNeeded && c != nil && c.Kind == contract.AuthAPIKey && !o.Env.signedInSince(signIns(o.Env.Data)[signInAgent]) {
		return contract.AgentAuthStatus{}, ErrKeyInUse
	}
	agent, home, err := signInAdapter(ctx, o, waiting)
	if err != nil {
		return contract.AgentAuthStatus{}, err
	}
	if r := (&runner{o: o}); o.Env.Provider == "own" && onRootFS(r.pathRoot(), home) {
		return contract.AgentAuthStatus{}, ErrHomeNotKept
	}
	_ = setNoCoreDumps() // docker exec has the container's limit, which an older compose.yaml leaves open
	st, err := agent.SignIn(ctx, ifNeeded, stdin, stdout, stderr)
	if err != nil {
		return st, err
	}
	all := signIns(o.Env.Data)
	at := max(time.Now().UnixMilli(), all[signInAgent]+1)
	if set := o.Env.CredentialSetAt; set != nil {
		at = max(at, *set+1) // set by another clock, maybe
	}
	all[signInAgent] = at
	raw, err := json.Marshal(all)
	if err == nil {
		err = config.WriteFileAtomic(signInPath(o.Env.Data), raw, 0o600)
	}
	return st, err
}

// AgentLogout ends the agent's own login. agent-sign-in.json stays, so that an older credential of the environment does
// not come back into use.
func AgentLogout(ctx context.Context, o Options, stdin io.Reader, stdout, stderr io.Writer) error {
	agent, _, err := signInAdapter(ctx, o, nil)
	if err != nil {
		return err
	}
	return agent.SignOut(ctx, stdin, stdout, stderr)
}

// signInAdapter is the agent's adapter for the home the runner's agents live in, which it returns too, and the pinned
// claude. It waits, at most claudeInstallTimeoutMs, until the runner is ready, since the home can still move before that
// (machine.md §1.3), and claude is installed. Without waiting it takes what is there.
func signInAdapter(ctx context.Context, o Options, waiting func()) (contract.AgentSignIn, string, error) {
	r := &runner{o: o, env: o.Env, data: o.Env.Data, log: slog.New(slog.DiscardHandler)}
	v := r.newVersions()
	ctx, cancel := context.WithTimeout(ctx, v.timeout)
	defer cancel()
	for first := true; ; first = false {
		h, err := readHealth(r.healthPath())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, "", err
		}
		exe := v.installed(ctx)
		if h.AgentHome != "" && (exe != "" || v.skip) && (waiting == nil || h.State == StateReady && h.age(time.Now()) <= healthMaxAge) {
			agent, err := r.adapterIn(h.AgentHome, exe)
			return agent, h.AgentHome, err
		}
		if waiting == nil {
			return nil, "", errors.New(contract.AgentName(signInAgent) + " is not installed there yet")
		}
		if first {
			waiting()
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, "", fmt.Errorf("Lunafold there was not ready within %d minutes: `docker logs lunafold-machine` on the server says why", int(v.timeout.Minutes()))
			}
			return nil, "", contract.NewError(contract.CodeAgentAuthMissing, "the sign-in was not finished") // Ctrl-C, as at Claude's own screen
		case <-time.After(signInLook):
		}
	}
}

// adapterIn builds the agent's adapter as node.New does, for the agents' home.
func (r *runner) adapterIn(home, exe string) (contract.AgentSignIn, error) {
	if r.o.Components.AgentAdapter == nil {
		return nil, errors.New("this build has no agent adapter")
	}
	ad, err := r.o.Components.AgentAdapter(node.AdapterOptions{Role: contract.DeviceMachine, Executable: exe, Home: home,
		ConfigDir: filepath.Join(home, ".claude"), DataDir: r.data})
	if err != nil {
		return nil, err
	}
	agent, ok := ad.(contract.AgentSignIn)
	if !ok {
		return nil, errors.New("this agent has no sign-in of its own")
	}
	return agent, nil
}

// signedIn reports a sign-in since the last look. One that is newer than the credential of the environment takes its
// place (agents.md §2.2): the credential leaves this process's environment, which the adapter reads, and no agent
// starts with it any more.
func (r *runner) signedIn() bool {
	at := signIns(r.data)[signInAgent]
	r.mu.Lock()
	defer r.mu.Unlock()
	if at <= r.signInAt {
		return false
	}
	r.signInAt = at
	if e := &r.env; e.Credential != nil && e.signedInSince(at) {
		for _, name := range []string{EnvOAuthToken, EnvAPIKey, EnvCredentialSetAt} {
			_ = os.Unsetenv(name)
		}
		e.Credential, e.CredentialWarns, e.CredentialSetAt = nil, nil, nil
		r.log.Info("the agent's own sign-in replaces the credential of the environment")
	}
	return true
}

// keyEndsLogin signs the agent out where the machine uses an API key that counts before the agent's own login, while
// the agents' home still holds that login: the owner moved the machine to the key, and the login would stay valid there,
// open to every program of the agent user (machine.md §3.1). It runs once per start, with the adapter's own claude.
func (r *runner) keyEndsLogin(ctx context.Context) {
	agent, ok := r.n.Adapter.(contract.AgentSignIn)
	r.mu.Lock()
	env, home := r.env, r.layout.Profile.Home
	r.mu.Unlock()
	if c := env.Credential; !ok || c == nil || c.Kind != contract.AuthAPIKey || env.signedInSince(signIns(r.data)[signInAgent]) || !r.holdsLogin(home) {
		return
	}
	var err error
	if !r.versions.skip {
		_, err = r.versions.pinned(ctx)
	}
	if err == nil {
		err = agent.SignOut(ctx, nil, io.Discard, io.Discard)
	}
	if err != nil {
		r.log.Warn("the agent's own login was not ended", "code", string(contract.CodeOf(err)))
		return
	}
	r.log.Info("the machine's API key counts before the agent's own login, which was ended")
}
