package wrapper

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/term"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

const (
	programEnv = "LUNAFOLD_WRAPPER_TEST_PROGRAM" // what the test binary does when a test starts it as a program
	folderEnv  = "LUNAFOLD_WRAPPER_TEST_DIR"     // where a wrapper finds its events and writes how it ended
)

func TestMain(m *testing.M) {
	switch os.Getenv(programEnv) {
	case "claude":
		consoleClaude()
	case "stubborn":
		stubbornClaude()
	case "sleep":
		fmt.Printf("PID:%d;\n", os.Getpid()) // on the console by now: one that is just coming to it may miss its end
		time.Sleep(time.Hour)
	case "wrapper":
		consoleWrapper()
	default:
		os.Exit(m.Run())
	}
}

func asProgram(name string) []string { return append(os.Environ(), programEnv+"="+name) }

// consoleClaude is the claude of these tests: it prints its arguments, each new size of its console and
// each byte it reads. q ends it with 3, a closed console with 5.
func consoleClaude() {
	closed := make(chan os.Signal, 1)
	signal.Notify(closed, syscall.SIGTERM) // Go makes it of CTRL_CLOSE_EVENT
	if _, err := term.MakeRaw(int(os.Stdin.Fd())); err != nil {
		panic(err)
	}
	fmt.Printf("READY:%s;\r\n", strings.Join(os.Args[1:], ","))
	go func() {
		<-closed
		os.Exit(5)
	}()
	go func() {
		for last := ""; ; time.Sleep(20 * time.Millisecond) {
			cols, rows, _ := term.GetSize(int(os.Stdout.Fd()))
			if now := fmt.Sprintf("SIZE:%dx%d;", cols, rows); now != last {
				fmt.Print(now + "\r\n")
				last = now
			}
		}
	}()
	b := make([]byte, 1)
	for {
		if _, err := os.Stdin.Read(b); err != nil {
			panic(err)
		}
		fmt.Printf("BYTE:%02x;\r\n", b[0])
		if b[0] == 'q' {
			os.Exit(3)
		}
	}
}

// stubbornClaude starts a child on its console and lets no closed console end it.
func stubbornClaude() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGTERM)
	cmd := exec.Command(os.Args[0])
	cmd.Env = asProgram("sleep")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	time.Sleep(time.Hour)
}

// panickyDaemon breaks in the middle of the wrapper's own run.
type panickyDaemon struct{ *fakeDaemon }

func (panickyDaemon) WrapperState(context.Context, string, contract.WrapperStateReport) error {
	panic("in the middle of a run")
}

// consoleWrapper is `lunafold claude` on a console of its own, with a daemon that sends the events which
// the test writes into the folder. At the end it writes there how it ended and whether both modes of its
// console are as before.
func consoleWrapper() {
	dir := os.Getenv(folderEnv)
	d := &fakeDaemon{events: make(chan [2]string, 16), drop: make(chan error, 1)}
	go func() {
		for i := 0; ; time.Sleep(10 * time.Millisecond) {
			if b, err := os.ReadFile(filepath.Join(dir, fmt.Sprint("event", i))); err == nil {
				name, data, _ := strings.Cut(string(b), " ")
				d.events <- [2]string{name, data}
				i++
			}
		}
	}()
	o := Options{Args: os.Args[1:], Claude: os.Args[0], Daemon: d, In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Cwd: dir,
		PID: os.Getpid(), Env: asProgram("claude")}
	if os.Getenv("LUNAFOLD_WRAPPER_TEST_PANIC") != "" {
		o.Daemon = panickyDaemon{d}
	}
	before := consoleModes()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT) // as cmd/lunafold does
	defer stop()
	code := func() (code int) {
		defer func() {
			if recover() != nil {
				code = 99
			}
		}()
		return Run(ctx, o)
	}()
	d.mu.Lock()
	text := fmt.Sprintf("exit %d, unregistered %d, modes as before %v", code, len(d.gone), before == consoleModes())
	d.mu.Unlock()
	if err := os.WriteFile(filepath.Join(dir, "partial"), []byte(text), 0o600); err != nil {
		panic(err)
	}
	if err := os.Rename(filepath.Join(dir, "partial"), filepath.Join(dir, "end")); err != nil {
		panic(err)
	}
	os.Exit(code)
}

func consoleModes() (modes [2]uint32) {
	_ = windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &modes[0])
	_ = windows.GetConsoleMode(windows.Handle(os.Stdout.Fd()), &modes[1])
	return modes
}

// vtSequence is what a console writes around the text: colours, places, its title.
var vtSequence = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[()][0-9A-Z]|\x1b[=>78M]`)

// window is the terminal that a wrapper runs in.
type window struct {
	con    *proc.Console
	dir    string
	out    *syncBuffer
	events int
	code   chan int
}

// folder is a folder of the test in which programs run. Windows removes it only once they are gone: those that a console
// left get a moment, and one that stays fails the test.
func folder(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "lunafold-console-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if err := os.RemoveAll(dir); err == nil {
				return
			} else if time.Now().After(end) {
				t.Errorf("a program still runs in the test's folder: %v", err)
				return
			}
		}
	})
	return dir
}

func openWindow(t *testing.T, env ...string) *window {
	t.Helper()
	w := &window{dir: folder(t), out: &syncBuffer{}, code: make(chan int, 1)}
	con, err := proc.StartConsole([]string{os.Args[0], "--model", "opus"}, w.dir,
		append(append(asProgram("wrapper"), folderEnv+"="+w.dir), env...), 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	w.con = con
	t.Cleanup(func() { _ = con.Kill() })
	read := make(chan struct{})
	go func() {
		defer close(read)
		buf := make([]byte, 32*1024)
		for answered := 0; ; {
			n, err := con.Read(buf)
			_, _ = w.out.Write(buf[:n])
			// Newer consoles ask what terminal it is, and wait for the answer.
			for ; answered < strings.Count(w.out.String(), "\x1b[c"); answered++ {
				_, _ = io.WriteString(con, "\x1b[?61c")
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		code, err := con.Wait()
		if err != nil {
			code = -1
		}
		<-read
		w.code <- code
	}()
	return w
}

func (w *window) text() string { return vtSequence.ReplaceAllString(w.out.String(), "") }

func (w *window) wait(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !strings.Contains(w.text(), text); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no %q in %q", text, w.text())
		}
	}
}

func (w *window) type_(t *testing.T, s string) {
	t.Helper()
	if _, err := io.WriteString(w.con, s); err != nil {
		t.Fatal(err)
	}
}

func (w *window) send(t *testing.T, name contract.WrapperEventName, data any) {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(w.dir, "partial-event")
	if err := os.WriteFile(partial, []byte(string(name)+" "+string(raw)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(partial, filepath.Join(w.dir, fmt.Sprint("event", w.events))); err != nil {
		t.Fatal(err)
	}
	w.events++
}

func (w *window) ended(t *testing.T, code int, end string) {
	t.Helper()
	select {
	case got := <-w.code:
		b, _ := os.ReadFile(filepath.Join(w.dir, "end"))
		if got != code || string(b) != end {
			t.Fatalf("exit %d, %q, want exit %d, %q; the window: %q", got, b, code, end, w.text())
		}
	case <-time.After(time.Minute):
		t.Fatalf("the wrapper did not end: %q", w.text())
	}
}

// `lunafold claude` in a console window: claude has the window's size, also after a change, and gets
// every key as it is typed. Ctrl+C is claude's and does not end the wrapper; claude's exit code does,
// and the window has its modes back.
func TestWrapperInAConsole(t *testing.T) {
	w := openWindow(t)
	w.wait(t, "READY:--model,opus;")
	w.wait(t, "SIZE:100x30;")
	if err := w.con.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	w.wait(t, "SIZE:120x40;")
	w.type_(t, "\x03")
	w.wait(t, "BYTE:03;")
	w.type_(t, "h")
	w.wait(t, "BYTE:68;")
	w.send(t, contract.WrapperEventInterrupt, contract.WrapperInterruptEvent{SessionID: "ses_1"})
	w.wait(t, "BYTE:1b;")
	w.type_(t, "q")
	w.ended(t, 3, "exit 3, unregistered 1, modes as before true")
}

// While claude is stopped the window waits for lines. The claude that starts after it gets each key at
// once again, although a read for a line was still open.
func TestRestartInAConsoleTakesEachKey(t *testing.T) {
	w := openWindow(t)
	w.wait(t, "READY:--model,opus;")
	w.send(t, contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_1", Reason: "return"})
	w.wait(t, "Lunafold: this session continued on")
	// The first n ends the read that began while claude ran. The next read waits for Enter and shows what
	// is typed.
	for i := 0; !strings.Contains(w.text(), "nn"); i++ {
		if i == 300 {
			t.Fatalf("no line is read: %q", w.text())
		}
		w.type_(t, "n")
		time.Sleep(100 * time.Millisecond)
	}
	w.send(t, contract.WrapperEventRestart, contract.WrapperRestartEvent{SessionID: "ses_1", Args: []string{"--resume", "ses_1"}})
	w.wait(t, "READY:--resume,ses_1;")
	w.type_(t, "z")
	w.wait(t, "BYTE:7a;")
	if strings.Contains(w.text(), "BYTE:6e;") {
		t.Fatalf("what was typed while claude was stopped reached the next one: %q", w.text())
	}
	w.type_(t, "q")
	w.ended(t, 3, "exit 3, unregistered 1, modes as before true")
}

// A closed window ends claude, and the wrapper unregisters in the seconds that Windows leaves it, so the
// daemon no longer takes the session as open in a terminal (agents.md §4.5).
func TestClosedWindowEndsClaudeAndUnregisters(t *testing.T) {
	w := openWindow(t)
	w.wait(t, "READY:--model,opus;")
	go func() { _ = w.con.Close() }()
	select {
	case <-w.code:
	case <-time.After(time.Minute):
		t.Fatal("the wrapper did not end")
	}
	b, err := os.ReadFile(filepath.Join(w.dir, "end"))
	if err != nil || !strings.HasPrefix(string(b), "exit 130, unregistered 1,") {
		t.Fatalf("%q %v", b, err)
	}
}

func TestPanicPutsTheConsoleBack(t *testing.T) {
	w := openWindow(t, "LUNAFOLD_WRAPPER_TEST_PANIC=1")
	w.ended(t, 99, "exit 99, unregistered 1, modes as before true")
}

// A claude that a closed console does not end is ended after half of the wait, well before Windows would
// do it. What it left on the console ends with the console.
func TestTerminateEndsAStubbornClaude(t *testing.T) {
	out := &syncBuffer{}
	exited := make(chan int, 1)
	o := &Options{Claude: os.Args[0], Cwd: folder(t), Env: asProgram("stubborn")}
	c, err := startChild(o, nil, nil, func(p []byte) { _, _ = out.Write(p) }, func(c *child) { exited <- c.code })
	if err != nil {
		t.Fatal(err)
	}
	close(c.reported)
	c.write([]byte("\x1b[?61c")) // the answer to a newer console's question
	pid := regexp.MustCompile(`PID:(\d+);`)
	waitFor(t, "the child of claude", func() bool { return pid.MatchString(vtSequence.ReplaceAllString(out.String(), "")) })
	grandchild, _ := strconv.Atoi(pid.FindStringSubmatch(vtSequence.ReplaceAllString(out.String(), ""))[1])
	ended := make(chan struct{})
	go func() {
		c.terminate(2 * time.Second)
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(time.Minute):
		t.Fatal("terminate did not return")
	}
	if code := <-exited; code != 1 || !c.ending.Load() {
		t.Fatalf("exit %d, ended by the wrapper: %v", code, c.ending.Load())
	}
	waitFor(t, "the end of both", func() bool { return !proc.Alive(c.pid()) && !proc.Alive(grandchild) })
}
