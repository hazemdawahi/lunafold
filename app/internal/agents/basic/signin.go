package basic

import (
	"cmp"
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// SignInIO is where the person is while he signs in.
type SignInIO struct {
	// In is what he types. Only a way of the type terminal reads it, until its reader ends: the caller closes it.
	In io.Reader
	// Out gets what the agent shows: its terminal, or what a way of the type agent prints, such as a link.
	Out io.Writer
	// Cols and Rows are the size of his terminal; 0: 80 and 24.
	Cols, Rows int
}

// OwnLogin is the id of an agent's own sign-in command as a way to sign in. The ways of the list have the agent's own ids.
const OwnLogin = "own_login"

// wayIn is the way to sign in with that id, and the program that it runs in a terminal.
func (a *Adapter) wayIn(id string) (w contract.ListedSignIn, argv []string, ok bool) {
	p := a.o.Profile
	switch {
	case p.Listed != nil:
		i := slices.IndexFunc(p.Listed.SignIn, func(w contract.ListedSignIn) bool { return w.ID == id })
		if i < 0 || !profiles.UsableSignIn(p.Listed.SignIn[i]) {
			return w, nil, false
		}
		w, argv = p.Listed.SignIn[i], a.o.Argv
		if w.Type == contract.SignInTerminal {
			argv = slices.Concat(argv, p.ACP.Args)
		}
		return w, slices.Concat(argv, w.Args), true
	case id != OwnLogin:
	case p.Own != nil:
		return w, p.Own.Login, len(p.Own.Login) > 0
	default:
		for _, own := range p.SignIn.Ways {
			if own.Way == OwnLogin && slices.Contains(own.On, a.o.Role) {
				return w, slices.Concat(a.o.Argv, own.Args), true
			}
		}
	}
	return w, nil, false
}

// SignIn signs in to the agent by one of its ways: one that the list has for it (agent-profiles.md §11.5), or OwnLogin, the
// command of its profile or of the person's file (§2.1, §10). It runs only on the person's tap: authenticate goes to the
// agent once for a way of the type agent, never for one in a terminal, and never by itself. It takes at most
// agentSignInTimeoutMs. It worked when the agent says so, and afterwards its own status does or a session opens. What the
// agent prints goes to the person alone, and it gets no key or token.
func (a *Adapter) SignIn(ctx context.Context, methodID string, person SignInIO) error {
	name := a.o.Profile.Name
	way, argv, ok := a.wayIn(methodID)
	if !ok {
		return contract.Errorf(contract.CodeInvalidRequest, "%s has no way to sign in called %q", name, methodID)
	}
	if !a.signingIn.TryLock() {
		return contract.Errorf(contract.CodeInvalidState, "a sign-in to %s runs already", name)
	}
	defer a.signingIn.Unlock()
	if person.Out == nil {
		person.Out = io.Discard
	}
	o, err := a.connection(ctx)
	if err != nil {
		return err
	}
	o.Env = slices.DeleteFunc(o.Env, func(kv string) bool {
		k, v, _ := strings.Cut(kv, "=")
		return contract.NamesSecret(k) || contract.HoldsAgentCredential(k) || a.o.Text(v) != v
	})
	if way.Type == contract.SignInAgent {
		o.Log = person.Out
		err = profiles.Authenticate(ctx, o, methodID)
	} else {
		err = a.inTerminal(ctx, argv, way.Env, o.Env, person)
	}
	if err != nil {
		return contract.Errorf(contract.CodeAgentAuthFailed, "the sign-in to %s did not work: %v", name, err)
	}
	in := false
	if a.o.Profile.SignIn.Status != nil {
		a.mu.Lock()
		a.askAgain = true
		a.mu.Unlock()
		var st contract.AgentAuthStatus
		st, err = a.AuthStatus(ctx)
		in = st.OK
	} else {
		var r HelloResult
		r, err = a.hello(ctx)
		in = r.Opened
	}
	if err == nil && !in {
		err = contract.Errorf(contract.CodeAgentAuthFailed, "the sign-in to %s did not work: it still asks for one", name)
	}
	return err
}

// inTerminal runs argv, a program of the agent's, in a terminal until it ends, with the variables more on top of env.
func (a *Adapter) inTerminal(ctx context.Context, argv []string, more map[string]string, env []string, person SignInIO) error {
	ctx, cancel := context.WithTimeout(ctx, contract.AgentSignInTimeoutMs*time.Millisecond)
	defer cancel()
	dir, err := os.MkdirTemp("", "lunafold-sign-in-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if a.o.Owner != nil && os.Geteuid() == 0 {
		if err := os.Chown(dir, a.o.Owner.UID, a.o.Owner.GID); err != nil {
			return err
		}
	}
	if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "TERM=") && kv != "TERM=dumb" }) {
		env = append(env, "TERM=xterm-256color")
	}
	for name, value := range more {
		env = append(env, name+"="+value)
	}
	cmd := a.run(ctx, realpathOr(dir), env, argv)
	leadTerminal(cmd)
	cmd.Cancel = func() error { return signalGroup(cmd.Process.Pid, syscall.SIGTERM) } // it can leave the terminal as it was
	tty, err := pty.StartWithAttrs(cmd, &pty.Winsize{Cols: uint16(cmp.Or(person.Cols, 80)), Rows: uint16(cmp.Or(person.Rows, 24))}, cmd.SysProcAttr)
	if err != nil {
		return err
	}
	defer tty.Close()
	if person.In != nil {
		go func() { _, _ = io.Copy(tty, person.In) }()
	}
	shown := make(chan struct{})
	go func() {
		_, _ = io.Copy(person.Out, tty) // ends with an error once nobody has the terminal open
		close(shown)
	}()
	err = cmd.Wait()
	if ctx.Err() != nil {
		_ = signalGroup(cmd.Process.Pid, syscall.SIGKILL)
		err = ctx.Err()
	}
	select {
	case <-shown:
	case <-time.After(time.Second): // what it left running, such as a browser, holds the terminal open
		_ = tty.Close()
		<-shown
	}
	return err
}
