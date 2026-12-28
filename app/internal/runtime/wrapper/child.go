package wrapper

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// exitStatus is the exit code to pass through; a signal gives 128+signal like a shell.
func exitStatus(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return 1
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ee.ExitCode()
}

// command is claude on the wrapper's own terminal.
func command(ctx context.Context, o *Options) *exec.Cmd {
	cmd := exec.CommandContext(ctx, o.Claude, o.Args...)
	cmd.Dir, cmd.Env = o.Cwd, o.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.In, o.Out, o.Err
	return cmd
}

// runDirect runs claude on the wrapper's own terminal when the daemon cannot be reached.
func runDirect(ctx context.Context, o *Options) int { return direct(command(ctx, o), o) }

// Direct runs claude as one that is typed by hand (agents.md §4.5). On macOS and Linux claude takes this program's place, so
// Ctrl+Z and every signal are its own. Where it cannot, as on Windows, Direct returns its exit status: what the terminal
// sends, such as Ctrl+C, claude gets by itself, and a SIGTERM that only this program gets is passed on.
func Direct(o Options) int {
	o.defaults()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	cmd := command(ctx, &o)
	// A caller with streams of its own, such as a test, is still there afterwards.
	if cmd.Err == nil && o.In == os.Stdin && o.Out == os.Stdout && o.Err == os.Stderr && os.Chdir(o.Cwd) == nil {
		_ = syscall.Exec(cmd.Path, cmd.Args, cmd.Environ()) // comes back only when it failed
	}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	return direct(cmd, &o)
}

func direct(cmd *exec.Cmd, o *Options) int {
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if cmd.ProcessState != nil && cmd.ProcessState.Success() {
			return 0 // it ended by itself just as it was told to
		}
		if !errors.As(err, &ee) {
			say(o.Err, "Lunafold: cannot start claude: "+err.Error())
			return 127
		}
		return exitStatus(err)
	}
	return 0
}
