package wrapper

import (
	"context"
	"errors"
	"os/exec"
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

// runDirect runs claude on the wrapper's own terminal when the daemon cannot be reached.
func runDirect(ctx context.Context, o *Options) int {
	cmd := exec.CommandContext(ctx, o.Claude, o.Args...)
	cmd.Dir, cmd.Env = o.Cwd, o.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.In, o.Out, o.Err
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			say(o.Err, "Lunafold: cannot start claude: "+err.Error())
			return 127
		}
		return exitStatus(err)
	}
	return 0
}
