package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"

	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
)

// The commands of the agents that the owner added (agents.md §3.12). Claude's own are in agentlogin.go and agentauth.go.

// firstAgent is the one that is always here, with commands of its own.
var firstAgent = contract.AgentProfiles()[0].Kind

// agentsHere is how this device keeps its agents: this computer, or the server in whose container this runs.
func (e *Env) agentsHere(ctx context.Context) (manager.Options, contract.SecretStore, error) {
	if e.getenv(runner.EnvProvider) != "" {
		env, err := runner.ParseEnv(e.Environ)
		if err != nil {
			return manager.Options{}, nil, err
		}
		o, err := runner.AgentsHere(ctx, runner.Options{Env: env, Version: e.Version, PathRoot: e.machineRoot, BackgroundOnly: e.backgroundOnly(), Sleeping: e.sleeping()}, func() { e.printf("Getting this server ready (about a minute).\n") })
		return o, runner.KeyStore(env), err
	}
	p := e.paths()
	redact := func(s string) string { s, _ = agentstate.RedactText(s); return s }
	return manager.Options{Folders: manager.OnComputer(p.Root, p.StateDir), Role: contract.DeviceLaptop, Home: e.Home, Version: e.Version,
		Text: redact, Keys: manager.KeysFrom(e.Secrets, nil)}, e.Secrets, nil
}

// agentHere is agentsHere for the agent that a command names, with its profile. A server knows no other than Lunafold's own,
// so a wrong name waits for nothing there.
func (e *Env) agentHere(ctx context.Context, kind string) (o manager.Options, p contract.AgentProfile, store contract.SecretStore, err error) {
	unknown := usageError{fmt.Sprintf("there is no agent %q: `lunafold agent list` shows yours", kind)}
	if _, ok := manager.ProfileHere(manager.Folders{}, kind); !ok && e.getenv(runner.EnvProvider) != "" {
		return o, p, nil, unknown
	}
	if o, store, err = e.agentsHere(ctx); err != nil {
		return o, p, nil, err
	}
	p, ok := manager.ProfileHere(o.Folders, kind)
	if !ok {
		return o, p, nil, unknown
	}
	return o, p, store, nil
}

// runAgentList is `lunafold agent list`: the agents of this device and how each stands.
func runAgentList(ctx context.Context, e *Env, args []string) error {
	if len(args) != 0 {
		return usageError{"expected: agent list"}
	}
	o, _, err := e.agentsHere(ctx)
	if err != nil {
		return err
	}
	e.printf("%-14s %s\n", firstAgent, contract.AgentName(firstAgent)+", always here")
	for _, a := range manager.Standings(o.State) {
		e.printf("%-14s %s, %s\n", a.Kind, a.Name, a)
	}
	return nil
}

// runAgentChange is `lunafold agent add` and `agent remove`. An agent is a program that then runs on every machine of the
// owner's, so only a passkey tap adds one (auth.md §4.4): the command leads to the page with that tap.
func runAgentChange(e *Env, verb string, args []string) error {
	if len(args) != 1 {
		return usageError{"expected: agent " + verb + " <agent>"}
	}
	p, ok := manager.ProfileHere(manager.Folders{}, args[0])
	if !ok || args[0] == firstAgent {
		return usageError{fmt.Sprintf("Lunafold has no agent %q to %s", args[0], verb)}
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	e.printf("To %s %s on all your machines, open this page and confirm it there:\n%s/#/settings/agents\n", verb, p.Name, strings.TrimRight(cfg.RouterURL, "/"))
	return nil
}

// runAgentPort is `lunafold agent port <port>`, in a server's container only: what comes in goes to that port in there. It
// is how the page of a sign-in finds its way back to an agent that waits in the container.
func runAgentPort(ctx context.Context, e *Env, args []string) error {
	if len(args) != 1 || e.getenv(runner.EnvProvider) == "" {
		return usageError{"agent port runs on a server, for a sign-in from a computer"}
	}
	port, err := strconv.ParseUint(args[0], 10, 16)
	if err != nil || port < firstOpenPort {
		return usageError{"expected: agent port <port>"}
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("localhost", args[0]))
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	go func() {
		_, _ = io.Copy(conn, e.Stdin)
		_ = conn.(*net.TCPConn).CloseWrite()
	}()
	_, err = io.Copy(e.Stdout, conn)
	return err
}

// firstOpenPort is the first port that a program needs no right for.
const firstOpenPort = 1024

// agentFlags checks the options that the commands of an agent share: a server is named on a computer, and what a computer
// passes on is for the container.
func (e *Env) agentFlags(f map[string]string) error {
	if e.getenv(runner.EnvProvider) != "" {
		return onlyFlags(f, "with", "as")
	}
	if _, on := f["on"]; !on {
		return onlyFlags(f, "with")
	}
	return onlyFlags(f, "with", "on", "dir")
}

func runLoginOfAgent(ctx context.Context, e *Env, f map[string]string, kind string) error {
	if err := e.agentFlags(f); err != nil {
		return err
	}
	if e.onServer(f) {
		return e.agentOn(ctx, f, "login", kind)
	}
	return e.loginAgentHere(ctx, kind, f["with"], f["as"])
}

func runLogoutOfAgent(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args, "on", "dir")
	if err == nil {
		err = e.agentFlags(f)
	}
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"expected: agent logout <agent>"}
	}
	return e.logoutAgent(ctx, f, pos[0])
}

// loginAgentHere signs in to an agent on this device, in the terminal of the person. as is the server's name in the words.
func (e *Env) loginAgentHere(ctx context.Context, kind, with, as string) error {
	o, p, store, err := e.agentHere(ctx, kind)
	if err != nil {
		return err
	}
	where := "this computer"
	if o.Role == contract.DeviceMachine {
		where = cmp.Or(as, "this server")
	}
	way, err := e.signInWay(p, manager.Ways(p, o.Role), with, where)
	if err != nil {
		return err
	}
	if w, ok := keyWay(p, o.Role, way.ID); ok {
		return e.keepAgentKey(ctx, o, store, p, w, where)
	}
	mark := manager.MarkPath(o.State, kind, "")
	if err := manager.WriteMark(mark, manager.MarkRunning, e.Now()); err != nil {
		return err
	}
	err = e.signInAgent(ctx, o, p, way.ID, where)
	end := manager.MarkDone
	switch {
	case ctx.Err() != nil:
		end = manager.MarkStopped
	case err != nil:
		end = manager.MarkFailed
	}
	if werr := manager.WriteMark(mark, end, e.Now()); err == nil {
		err = werr
	}
	if err != nil {
		return err
	}
	e.printf("Signed in to %s on %s.\n", p.Name, where)
	return nil
}

// signInWay is the way that the person named, the only one, or the one that he picks.
func (e *Env) signInWay(p contract.AgentProfile, ways []contract.AgentSignInMethod, with, where string) (contract.AgentSignInMethod, error) {
	if with != "" {
		if i := slices.IndexFunc(ways, func(w contract.AgentSignInMethod) bool { return w.ID == with }); i >= 0 {
			return ways[i], nil
		}
		return contract.AgentSignInMethod{}, fmt.Errorf("%s has no way to sign in called %q on %s", p.Name, with, where)
	}
	switch {
	case len(ways) == 0:
		return contract.AgentSignInMethod{}, fmt.Errorf("%s has no sign-in that Lunafold can open on %s", p.Name, where)
	case len(ways) == 1:
		return ways[0], nil
	}
	for i, w := range ways {
		e.printf("%2d  %s\n", i+1, w.Name)
	}
	if !e.Interactive {
		return contract.AgentSignInMethod{}, errors.New("say which one with --with=" + ways[0].ID)
	}
	e.printf("Sign in to %s with (1 to %d): ", p.Name, len(ways))
	line, err := e.secretLine() // it shares the reader of every prompt
	if err != nil {
		return contract.AgentSignInMethod{}, err
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(ways) {
		return contract.AgentSignInMethod{}, fmt.Errorf("%q is none of them", line)
	}
	return ways[n-1], nil
}

// signInAgent opens the agent's own sign-in, by its way of the list or by the command that its profile names.
func (e *Env) signInAgent(ctx context.Context, o manager.Options, p contract.AgentProfile, way, where string) error {
	ad, err := e.agentSetUp(ctx, o, p, where)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, contract.AgentSignInTimeoutMs*time.Millisecond)
	defer cancel()
	person := basic.SignInIO{In: e.Stdin, Out: e.Stdout}
	inTerminal := p.Listed == nil || slices.ContainsFunc(p.Listed.SignIn, func(w contract.ListedSignIn) bool { return w.ID == way && w.Type != contract.SignInAgent })
	if f, ok := e.Stdin.(*os.File); ok && inTerminal && term.IsTerminal(int(f.Fd())) {
		if ws, err := pty.GetsizeFull(f); err == nil {
			person.Cols, person.Rows = int(ws.Cols), int(ws.Rows)
		}
		if was, err := term.MakeRaw(int(f.Fd())); err == nil { // the agent's terminal does the rest
			defer func() { _ = term.Restore(int(f.Fd()), was) }()
		}
	}
	return ad.SignIn(ctx, way, person)
}

// agentSetUp is the agent as the daemon or the runner set it up. It waits while they still do.
func (e *Env) agentSetUp(ctx context.Context, o manager.Options, p contract.AgentProfile, where string) (*manager.Adapter, error) {
	ctx, cancel := context.WithTimeout(ctx, contract.AgentSetUpWaitMs*time.Millisecond)
	defer cancel()
	for first := true; ; first = false {
		all := manager.Standings(o.State)
		i := slices.IndexFunc(all, func(a manager.Standing) bool { return a.Kind == p.Kind })
		if i < 0 {
			return nil, fmt.Errorf("%s is not among your agents on %s: add it in Lunafold first", p.Name, where)
		}
		if ad, err := manager.Open(o, p.Kind); err == nil {
			return ad, nil
		}
		if all[i].State != contract.AgentInstalling {
			return nil, fmt.Errorf("%s is not ready on %s: %s", p.Name, where, all[i])
		}
		if first {
			e.printf("Getting %s ready on %s.\n", p.Name, where)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%s is not ready on %s yet: try again in a few minutes", p.Name, where)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// keyWay is the way with a key in that variable on such a device.
func keyWay(p contract.AgentProfile, on contract.DeviceKind, env string) (contract.ProfileSignInWay, bool) {
	i := slices.IndexFunc(p.SignIn.Ways, func(w contract.ProfileSignInWay) bool {
		return w.Way == "api_key" && slices.Contains(w.On, on) && w.Env == env
	})
	if i < 0 || p.Listed != nil || p.Own != nil {
		return contract.ProfileSignInWay{}, false
	}
	return p.SignIn.Ways[i], true
}

// runAgentKey is `lunafold agent key <agent>`: the owner pastes a key, which stays on that device and goes to that agent
// alone (agent-profiles.md §2.1).
func runAgentKey(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args, "with", "on", "dir", "as")
	if err == nil {
		err = e.agentFlags(f)
	}
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"expected: agent key <agent>"}
	}
	if pos[0] == firstAgent {
		return usageError{"for a server's " + contract.PickedName(firstAgent) + ": lunafold agent auth set --ssh <[user@]host>"}
	}
	if e.onServer(f) {
		return e.agentOn(ctx, f, "key", pos[0])
	}
	o, p, store, err := e.agentHere(ctx, pos[0])
	if err != nil {
		return err
	}
	where := "this computer"
	if o.Role == contract.DeviceMachine {
		where = cmp.Or(f["as"], "this server")
	}
	ways := slices.DeleteFunc(manager.Ways(p, o.Role), func(w contract.AgentSignInMethod) bool { _, ok := keyWay(p, o.Role, w.ID); return !ok })
	if len(ways) == 0 {
		return fmt.Errorf("%s takes no key from Lunafold: sign in with `lunafold agent login %s`", p.Name, p.Kind)
	}
	way, err := e.signInWay(p, ways, f["with"], where)
	if err != nil {
		return err
	}
	w, _ := keyWay(p, o.Role, way.ID)
	return e.keepAgentKey(ctx, o, store, p, w, where)
}

func (e *Env) keepAgentKey(ctx context.Context, o manager.Options, store contract.SecretStore, p contract.AgentProfile, w contract.ProfileSignInWay, where string) error {
	if w.Note != "" {
		e.printf("%s\n", w.Note)
	}
	key, err := e.secret(fmt.Sprintf("Key for %s (%s), it stays hidden: ", p.Name, w.Env))
	if err != nil {
		return err
	}
	if !w.Takes(key) {
		starts := ""
		if w.Prefix != "" {
			starts = ": one starts with " + w.Prefix
		}
		return fmt.Errorf("that is no key that %s takes as %s%s", p.Name, w.Env, starts)
	}
	if err := store.Set(ctx, contract.AgentKeyAccount(p.Kind, w.Env), key); err != nil {
		return err
	}
	e.askAgain(o, p.Kind)
	e.printf("%s uses this key on %s from its next session on.\n", p.Name, where)
	return nil
}

// askAgain has the daemon or the runner ask the agent again how it stands.
func (e *Env) askAgain(o manager.Options, kind string) {
	if err := manager.WriteMark(manager.MarkPath(o.State, kind, ""), manager.MarkDone, e.Now()); err != nil {
		fmt.Fprintf(e.Stderr, "lunafold: this shows only after the next start of Lunafold: %v\n", err)
	}
}

// logoutAgent forgets the keys that the owner gave for an agent. A sign-in that the agent made itself is the agent's.
func (e *Env) logoutAgent(ctx context.Context, f map[string]string, kind string) error {
	if e.onServer(f) {
		return e.agentOn(ctx, f, "logout", kind)
	}
	o, p, store, err := e.agentHere(ctx, kind)
	if err != nil {
		return err
	}
	had := false
	for _, w := range p.SignIn.Ways {
		if _, ok := keyWay(p, o.Role, w.Env); !ok {
			continue
		}
		account := contract.AgentKeyAccount(kind, w.Env)
		switch _, err := store.Get(ctx, account); {
		case errors.Is(err, contract.ErrSecretNotFound):
			continue
		case err != nil:
			return err
		}
		if err := store.Delete(ctx, account); err != nil {
			return err
		}
		had = true
	}
	if !had {
		return fmt.Errorf("Lunafold holds no key for %s here. A sign-in of its own ends in %s itself", p.Name, p.Name)
	}
	e.askAgain(o, kind)
	e.printf("Lunafold no longer has your key for %s here. It still works until you delete it at its maker.\n", p.Name)
	return nil
}
