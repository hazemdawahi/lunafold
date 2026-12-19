package wrapper

import (
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/term"
)

// terminal is the wrapper's own terminal: raw while claude runs, cooked while it is stopped. All
// methods do nothing when the input is not a terminal.
type terminal struct {
	f     *os.File
	mu    sync.Mutex
	saved *term.State
}

func newTerminal(in io.Reader) *terminal {
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return &terminal{}
	}
	return &terminal{f: f}
}

// isTerminal reports whether the input is a terminal.
func (t *terminal) isTerminal() bool { return t.f != nil }

func (t *terminal) raw() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.f == nil || t.saved != nil {
		return
	}
	if st, err := term.MakeRaw(int(t.f.Fd())); err == nil {
		t.saved = st
	}
}

func (t *terminal) restore() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.saved != nil {
		_ = term.Restore(int(t.f.Fd()), t.saved)
		t.saved = nil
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

func (t *terminal) resize(p *os.File) {
	if t.f != nil {
		_ = pty.InheritSize(t.f, p)
	}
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
