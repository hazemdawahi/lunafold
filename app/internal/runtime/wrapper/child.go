package wrapper

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// child is one claude process on a PTY. pty.Start makes it a session leader, so its process
// group id is its pid.
type child struct {
	cmd      *exec.Cmd
	pty      *os.File
	reported chan struct{} // closed once "started" was reported
	done     chan struct{} // closed after Wait, the output drained and onExit ran
	code     int
	ending   atomic.Bool // ended by the wrapper (stop, restart, exit), not by the user
}

func startChild(o *Options, args []string, size *pty.Winsize, out func([]byte), onExit func(*child)) (*child, error) {
	cmd := exec.Command(o.Claude, args...)
	cmd.Dir, cmd.Env = o.Cwd, o.Env
	f, err := pty.StartWithSize(cmd, size)
	if err != nil {
		return nil, err
	}
	c := &child{cmd: cmd, pty: f, reported: make(chan struct{}), done: make(chan struct{})}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		buf := make([]byte, 32*1024)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				out(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		c.code = exitStatus(cmd.Wait())
		// A grandchild may keep the PTY open: stop reading after a moment.
		select {
		case <-drained:
		case <-time.After(time.Second):
		}
		_ = f.Close()
		<-drained
		onExit(c)
		close(c.done)
	}()
	return c, nil
}

func (c *child) pid() int { return c.cmd.Process.Pid }

// terminate sends SIGTERM to the process group and SIGKILL after wait (agents.md §4.5).
func (c *child) terminate(wait time.Duration) {
	c.ending.Store(true)
	_ = syscall.Kill(-c.pid(), syscall.SIGTERM)
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-c.done:
		return
	case <-t.C:
	}
	_ = syscall.Kill(-c.pid(), syscall.SIGKILL)
	<-c.done
}

// interrupt types Esc (claude's interrupt key) and sends SIGINT after grace if claude still runs
// (config.md §3 lease_lost/interrupt).
func (c *child) interrupt(ctx context.Context, grace time.Duration) {
	_, _ = c.pty.Write([]byte{0x1b})
	go func() {
		t := time.NewTimer(grace)
		defer t.Stop()
		select {
		case <-c.done:
		case <-ctx.Done():
		case <-t.C:
			_ = c.cmd.Process.Signal(syscall.SIGINT)
		}
	}()
}

func (c *child) write(p []byte) { _, _ = c.pty.Write(p) }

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
