//go:build !windows

package wrapper

import (
	"os"
	"os/exec"
	"os/signal"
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

func (c *child) write(p []byte) { _, _ = c.pty.Write(p) }

// resize gives claude's PTY the size of t.
func (c *child) resize(t *terminal) {
	if t.f != nil {
		_ = pty.InheritSize(t.f, c.pty)
	}
}

func (t *terminal) size() *pty.Winsize {
	if t.f == nil {
		return nil
	}
	ws, err := pty.GetsizeFull(t.f)
	if err != nil {
		return nil
	}
	return ws
}

// onResize calls fn on every SIGWINCH until stop is called.
func (t *terminal) onResize(fn func()) (stop func()) {
	if t.f == nil {
		return func() {}
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ch:
				fn()
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(ch)
		close(done)
	}
}
