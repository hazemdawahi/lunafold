package wrapper

import (
	"bytes"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/creack/pty"
	"golang.org/x/sys/windows"
	"golang.org/x/term"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// child is one claude process on a pseudoconsole (D-428).
type child struct {
	con        *proc.Console
	cols, rows int
	reported   chan struct{} // closed once "started" was reported
	done       chan struct{} // closed after the process ended, the output drained and onExit ran
	code       int
	ending     atomic.Bool // ended by the wrapper (stop, restart, exit), not by the user
	win32Keys  atomic.Bool // the console asked for keys as win32 sequences
}

const (
	// askWin32Keys is how a newer console asks for each key as a sequence of its own, before anything else that it writes.
	askWin32Keys = "\x1b[?9001h"
	// escKey is Esc pressed and released as such sequences (virtual key; scan code; character; down; modifiers; count). Once
	// a console got one of them it takes a single ESC byte for the begin of a sequence and waits for the rest.
	// https://github.com/microsoft/terminal/blob/main/doc/specs/%234999%20-%20Improved%20keyboard%20handling%20in%20Conpty.md
	escKey = "\x1b[27;1;27;1;0;1_\x1b[27;1;27;0;0;1_"
)

// inputModesOff ends what a console asks of its terminal and an ended claude cannot take back: keys as
// win32 sequences, focus events, the mouse, bracketed paste, a hidden cursor. A console that is closed
// leaves them on, and the next program that reads VT input would get them.
const inputModesOff = "\x1b[?9001l\x1b[?1004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[?25h"

func startChild(o *Options, args []string, size *pty.Winsize, out func([]byte), onExit func(*child)) (*child, error) {
	if stopped.Swap(false) {
		endLineRead(o.In)
	}
	c := &child{cols: 80, rows: 24, reported: make(chan struct{}), done: make(chan struct{})}
	if size != nil {
		c.cols, c.rows = int(size.Cols), int(size.Rows)
	}
	con, err := proc.StartConsole(append([]string{o.Claude}, args...), o.Cwd, o.Env, c.cols, c.rows)
	if err != nil {
		return nil, err
	}
	c.con = con
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		// A console begins with a question to its terminal, and the answer comes through write: it
		// would be lost before the session knows this child.
		<-c.reported
		buf := make([]byte, 32*1024)
		var begin []byte // of the output, until the console asked for win32 keys or shows something long
		for {
			n, err := con.Read(buf)
			if n > 0 {
				if !c.win32Keys.Load() && len(begin) < 256 {
					begin = append(begin, buf[:n]...)
					c.win32Keys.Store(bytes.Contains(begin, []byte(askWin32Keys)))
				}
				out(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		code, err := con.Wait()
		open := errors.Is(err, proc.ErrStillOpen)
		if err != nil && !open {
			code = 1
		}
		c.code = code
		if !open {
			<-drained
		}
		if isConsole(o.Out) {
			out([]byte(inputModesOff))
		}
		onExit(c)
		close(c.done)
	}()
	return c, nil
}

func (c *child) pid() int { return c.con.Pid }

// terminate closes the console, which claude sees as a closed window, and ends claude after half of
// wait (agents.md §4.5): when the wrapper's own window was closed, Windows ends the wrapper after about
// five seconds, and it still has to unregister.
func (c *child) terminate(wait time.Duration) {
	c.ending.Store(true)
	stopped.Store(true)
	go func() { _ = c.con.Close() }()
	t := time.NewTimer(wait / 2)
	defer t.Stop()
	select {
	case <-c.done:
		return
	case <-t.C:
	}
	_ = c.con.Kill()
	<-c.done
}

func (c *child) write(p []byte) {
	if string(p) == "\x1b" && c.win32Keys.Load() {
		p = []byte(escKey)
	}
	_, _ = c.con.Write(p)
}

// resize gives claude's console the size of t.
func (c *child) resize(t *terminal) {
	ws := t.size()
	if ws == nil || int(ws.Cols) == c.cols && int(ws.Rows) == c.rows {
		return
	}
	if c.con.Resize(int(ws.Cols), int(ws.Rows)) == nil {
		c.cols, c.rows = int(ws.Cols), int(ws.Rows)
	}
}

// size is the size of the wrapper's window. Only an output handle knows it, and the output may be a
// file, so the console is asked by its name.
func (t *terminal) size() *pty.Winsize {
	if t.f == nil {
		return nil
	}
	con, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		return nil
	}
	defer con.Close()
	cols, rows, err := term.GetSize(int(con.Fd()))
	if err != nil {
		return nil
	}
	return &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}
}

// onResize calls fn every wrapperResizePollMs until stop is called, since Windows tells nobody of a new
// size: resize sees whether it changed. Until then the wrapper's console also understands the VT
// sequences that claude's console writes.
func (t *terminal) onResize(fn func()) (stop func()) {
	restore := vtOutput()
	if t.f == nil {
		return restore
	}
	tick := time.NewTicker(contract.WrapperResizePollMs * time.Millisecond)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-tick.C:
				fn()
			case <-done:
				return
			}
		}
	}()
	return func() {
		tick.Stop()
		close(done)
		restore()
	}
}

// vtOutput turns VT sequences on for the wrapper's console, if it has one; restore puts its mode back.
func vtOutput() (restore func()) {
	con, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		return func() {}
	}
	h := windows.Handle(con.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		_ = con.Close()
		return func() {}
	}
	_ = windows.SetConsoleMode(h, mode|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.DISABLE_NEWLINE_AUTO_RETURN)
	return func() {
		_ = windows.SetConsoleMode(h, mode)
		_ = con.Close()
	}
}

func isConsole(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// stopped says that the wrapper ended a claude since the last start: its input may wait for a line.
var stopped atomic.Bool

var writeConsoleInput = windows.NewLazySystemDLL("kernel32.dll").NewProc("WriteConsoleInputW")

// endLineRead ends the read that the wrapper's reader began while claude was stopped. Windows gives such
// a read a whole line, also when the console became raw meanwhile, so the keys typed for the new claude
// would wait for Enter. Nothing but a key ends it: an Enter, as libuv's src/win/tty.c does it. The
// session has no child yet, so what the read returns is dropped.
func endLineRead(in io.Reader) {
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return
	}
	enter := struct { // INPUT_RECORD with a KEY_EVENT_RECORD
		kind                   uint16
		_                      uint16
		down                   int32
		repeat, key, scan, chr uint16
		control                uint32
	}{kind: 1, down: 1, repeat: 1, key: windows.VK_RETURN, scan: 0x1c, chr: '\r'}
	var n uint32
	_, _, _ = writeConsoleInput.Call(f.Fd(), uintptr(unsafe.Pointer(&enter)), 1, uintptr(unsafe.Pointer(&n)))
	_ = windows.FlushConsoleInputBuffer(windows.Handle(f.Fd())) // the Enter, when no read waited for it
}
