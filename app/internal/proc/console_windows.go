package proc

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Console is a program on a pseudoconsole (ConPTY) of its own (D-428). As in a person's own window, what
// it leaves on the console ends with the console, and what it opened elsewhere, such as a browser, lives
// on. The program itself never outlives this process: a closed console does not end one that is just
// starting, the job does. Somebody has to call Read until it fails, since Windows closes a pseudoconsole
// only once its output was read.
type Console struct {
	Pid     int
	in, out *os.File
	job     windows.Handle // holds the program alone
	read    chan struct{}  // closed once Read failed

	mu       sync.Mutex
	process  windows.Handle // 0 once the program ended
	console  windows.Handle // 0 once the console is closed
	closing  sync.Once
	readFail sync.Once
}

// StartConsole starts argv in dir with env on a console of this size. argv[0] is an .exe or finds one:
// a batch file would read its arguments as commands of its own.
func StartConsole(argv []string, dir string, env []string, cols, rows int) (*Console, error) {
	// os/exec cannot start a program on a pseudoconsole. It still finds the program and completes env.
	cmd := exec.Command(argv[0], argv[1:]...)
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	if !strings.EqualFold(filepath.Ext(cmd.Path), ".exe") {
		return nil, fmt.Errorf("%s is not an .exe", cmd.Path)
	}
	cmd.Env = env
	app, err := windows.UTF16PtrFromString(cmd.Path)
	if err != nil {
		return nil, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(argv))
	if err != nil {
		return nil, err
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, err
	}
	block, err := envBlock(cmd.Environ())
	if err != nil {
		return nil, err
	}
	c := &Console{read: make(chan struct{})}
	if c.job, err = newJob(alone); err != nil {
		return nil, err
	}
	if err := c.open(cols, rows); err != nil {
		_ = windows.CloseHandle(c.job)
		return nil, err
	}
	var pi windows.ProcessInformation
	if err := c.create(app, line, cwd, block, &pi); err != nil {
		// The pipes first: nobody reads, and the console may wait until its output is gone.
		_ = c.in.Close()
		_ = c.out.Close()
		_ = c.Close()
		_ = windows.CloseHandle(c.job)
		return nil, err
	}
	_ = windows.CloseHandle(pi.Thread)
	c.Pid, c.process = int(pi.ProcessId), pi.Process
	return c, nil
}

// open makes the console and the two pipes to it. Windows wants pipes without overlapped I/O, which
// os.Pipe gives.
func (c *Console) open(cols, rows int) error {
	in, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer in.Close() // the console has copies of its two ends
	r, out, err := os.Pipe()
	if err != nil {
		_ = w.Close()
		return err
	}
	defer out.Close()
	if err := windows.CreatePseudoConsole(coord(cols, rows), windows.Handle(in.Fd()), windows.Handle(out.Fd()), 0, &c.console); err != nil {
		_ = w.Close()
		_ = r.Close()
		return fmt.Errorf("no pseudoconsole: %w", err)
	}
	c.in, c.out = w, r
	return nil
}

// create creates the process on the console and in the job. It inherits no handle. The empty standard
// handles make it take those of its console: without them it would get this process's, which may be a
// file or a pipe.
func (c *Console) create(app, line, cwd *uint16, block []uint16, pi *windows.ProcessInformation) error {
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return err
	}
	defer attrs.Delete()
	// This attribute's value is the console's handle itself, not a pointer to it.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&c.console)), unsafe.Sizeof(c.console)); err != nil {
		return err
	}
	if err := attrs.Update(procThreadAttributeJobList, unsafe.Pointer(&c.job), unsafe.Sizeof(c.job)); err != nil {
		return err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	return windows.CreateProcess(app, line, nil, nil, false,
		windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT, &block[0], cwd, &si.StartupInfo, pi)
}

func coord(cols, rows int) windows.Coord {
	side := func(n int) int16 { return int16(min(max(n, 1), math.MaxInt16)) }
	return windows.Coord{X: side(cols), Y: side(rows)}
}

// Read reads what the console shows, as text with VT sequences in UTF-8, until the console is closed.
func (c *Console) Read(p []byte) (int, error) {
	n, err := c.out.Read(p)
	if err != nil {
		_ = c.out.Close()
		c.readFail.Do(func() { close(c.read) })
	}
	return n, err
}

// Write types p, in UTF-8 with VT sequences.
func (c *Console) Write(p []byte) (int, error) { return c.in.Write(p) }

// Resize gives the console another size. It does nothing once the console is closed.
func (c *Console) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.console == 0 {
		return nil
	}
	return windows.ResizePseudoConsole(c.console, coord(cols, rows))
}

// ErrStillOpen is Wait's error for a console that did not close: Read may never end then. The exit code is the program's.
var ErrStillOpen = errors.New("the console did not close")

// closeWait is how long Wait waits for the console. Windows ends what ignores a closed console after some five seconds,
// but a program that came to the console in the moment of its end can hear of nothing and hold it for good.
const closeWait = 2 * contract.AgentExitWaitMs * time.Millisecond

// Wait waits for the program to end, closes the console and waits until its output was read. It is called
// once. Windows gives what the program left on the console a few seconds to end.
func (c *Console) Wait() (code int, err error) {
	_, err = windows.WaitForSingleObject(c.process, windows.INFINITE)
	var status uint32
	if err == nil {
		err = windows.GetExitCodeProcess(c.process, &status)
	}
	c.mu.Lock()
	_ = windows.CloseHandle(c.process)
	c.process = 0
	c.mu.Unlock()
	_ = windows.CloseHandle(c.job)
	closed := make(chan struct{})
	go func() {
		_ = c.Close()
		<-c.read // since Windows 11 24H2 Close returns before the console has ended
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(closeWait):
		err = errors.Join(err, ErrStillOpen)
	}
	_ = c.in.Close()
	return int(status), err
}

// Kill ends the program, and then Wait does the rest.
func (c *Console) Kill() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.process == 0 {
		return nil
	}
	return windows.TerminateProcess(c.process, 1)
}

// Close closes the console, as a person closes a window: its programs get CTRL_CLOSE_EVENT. Before
// Windows 11 24H2 it returns only when they are gone and the output was read, so never call it where
// Read is called.
func (c *Console) Close() error {
	c.closing.Do(func() {
		c.mu.Lock()
		console := c.console
		c.console = 0
		c.mu.Unlock()
		windows.ClosePseudoConsole(console)
	})
	return nil
}
