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

// SignIn signs in to an agent of the list, by one of the ways that the list has for it (agent-profiles.md §11.5). It runs
// only on the person's tap: authenticate goes to the agent once for a way of the type agent, never for one in a terminal, and
// never by itself. It takes at most agentSignInTimeoutMs. It worked when the agent says so and a session opens afterwards.
// What the agent prints goes to the person alone.
func (a *Adapter) SignIn(ctx context.Context, methodID string, person SignInIO) error {
	name := a.o.Profile.Name
	if a.o.Profile.Listed == nil {
		return contract.Errorf(contract.CodeNotSupported, "%s is not signed in to through ACP", name)
	}
	ways := a.o.Profile.Listed.SignIn
	i := slices.IndexFunc(ways, func(w contract.ListedSignIn) bool { return w.ID == methodID })
	if i < 0 || !profiles.UsableSignIn(ways[i]) {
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
	if ways[i].Type == contract.SignInAgent {
		o.Log = person.Out
		err = profiles.Authenticate(ctx, o, methodID)
	} else {
		err = a.inTerminal(ctx, ways[i], o.Env, person)
	}
	if err != nil {
		return contract.Errorf(contract.CodeAgentAuthFailed, "the sign-in to %s did not work: %v", name, err)
	}
	if r, err := a.hello(ctx); err != nil {
		return err
	} else if !r.Opened {
		return contract.Errorf(contract.CodeAgentAuthFailed, "the sign-in to %s did not work: it still asks for one", name)
	}
	return nil
}

// inTerminal runs the agent's own program in a terminal, as the way says, until it ends.
func (a *Adapter) inTerminal(ctx context.Context, w contract.ListedSignIn, env []string, person SignInIO) error {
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
	for name, value := range w.Env {
		env = append(env, name+"="+value)
	}
	args := w.Args
	if w.Type == contract.SignInTerminal {
		args = slices.Concat(a.o.Profile.ACP.Args, args)
	}
	cmd := a.command(ctx, realpathOr(dir), env, args)
	cmd.SysProcAttr.Setpgid, cmd.SysProcAttr.Setsid, cmd.SysProcAttr.Setctty = false, true, true
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) } // it can leave the terminal as it was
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
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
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
