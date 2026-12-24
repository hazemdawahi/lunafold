package wrapper

import (
	"errors"
	"sync/atomic"
	"time"

	"github.com/creack/pty"
)

// child is one claude process on a pseudoconsole. It is not written yet (ConPTY, D-428): startChild
// refuses, so `lunafold claude` says that it cannot start claude.
type child struct {
	reported chan struct{} // closed once "started" was reported
	done     chan struct{} // closed after the process ended, the output drained and onExit ran
	code     int
	ending   atomic.Bool // ended by the wrapper (stop, restart, exit), not by the user
}

func startChild(*Options, []string, *pty.Winsize, func([]byte), func(*child)) (*child, error) {
	return nil, errors.New("lunafold claude does not work on Windows yet")
}

func (c *child) pid() int { return 0 }

func (c *child) terminate(time.Duration) {}

func (c *child) write([]byte) {}

func (c *child) resize(*terminal) {}

func (t *terminal) size() *pty.Winsize { return nil }

func (t *terminal) onResize(func()) (stop func()) { return func() {} }
