package proc

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

// consoleLines is how many numbered lines "lines" prints: 1 MB.
const consoleLines = 1 << 20 / 64

func init() {
	// lines names its console, its arguments and a variable, then prints the numbered lines.
	programs["lines"] = func() {
		cols, rows, err := term.GetSize(int(os.Stdout.Fd()))
		fmt.Printf("SIZE:%dx%d:%v\nARGS:%q:%s:ü漢\n", cols, rows, err, os.Args[1:], os.Getenv("SAY"))
		out := bufio.NewWriterSize(os.Stdout, 4096)
		for i := range consoleLines {
			fmt.Fprintf(out, "L%06d:%s\n", i, strings.Repeat("x", 55))
		}
		_ = out.Flush()
		os.Exit(7)
	}
	// keys prints what is typed, each read quoted, and counts the letter a instead of printing it.
	programs["keys"] = func() {
		if _, err := term.MakeRaw(int(os.Stdin.Fd())); err != nil {
			panic(err)
		}
		fmt.Print("READY\r\n")
		pasted := 0
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				panic(err)
			}
			pasted += strings.Count(string(buf[:n]), "a")
			for _, r := range strings.ReplaceAll(string(buf[:n]), "a", "") {
				fmt.Printf("KEY:%x:PASTED:%d;\r\n", r, pasted)
				if r == 'q' {
					os.Exit(0)
				}
			}
		}
	}
	// sizes prints each new size of its console.
	programs["sizes"] = func() {
		for last := ""; ; time.Sleep(20 * time.Millisecond) {
			cols, rows, err := term.GetSize(int(os.Stdout.Fd()))
			if now := fmt.Sprintf("SIZE:%dx%d:%v;", cols, rows, err); now != last {
				fmt.Println(now)
				last = now
			}
		}
	}
	// guest says that it is on the console: one that is just coming to it may miss its end.
	programs["guest"] = func() {
		fmt.Printf("PID:%d;\n", os.Getpid())
		time.Sleep(time.Hour)
	}
	// leaver ends at a line and leaves a child on its console, or away from it.
	programs["leaver"] = func() {
		cmd := exec.Command(os.Args[0])
		away := slices.Contains(os.Args, "away")
		if away { // as a browser is
			cmd.Env = asProgram("sleep")
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
		} else {
			cmd.Env = asProgram("guest")
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		}
		if err := cmd.Start(); err != nil {
			panic(err)
		}
		if away {
			fmt.Printf("PID:%d;\n", cmd.Process.Pid)
		}
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	}
	// closed ends by itself when its console is closed.
	programs["closed"] = func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGTERM) // Go makes it of CTRL_CLOSE_EVENT
		fmt.Println("READY")
		<-ch
		os.Exit(5)
	}
}

// vtSequence is what a console writes around the text: colours, places, its title.
var vtSequence = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[()][0-9A-Z]|\x1b[=>78M]`)

// screen reads a console as a terminal does: it keeps the text, and it answers the question what kind
// of terminal it is, for which newer consoles wait before the program may start.
type screen struct {
	mu   sync.Mutex
	raw  strings.Builder
	done chan struct{}
}

func watch(c *Console) *screen {
	s := &screen{done: make(chan struct{})}
	go func() {
		defer close(s.done)
		buf := make([]byte, 32*1024)
		for answered := false; ; {
			n, err := c.Read(buf)
			s.mu.Lock()
			s.raw.Write(buf[:n])
			asks := !answered && s.raw.Len() < 1<<16 && strings.Contains(s.raw.String(), "\x1b[c")
			s.mu.Unlock()
			if asks {
				_, _ = io.WriteString(c, "\x1b[?61c")
				answered = true
			}
			if err != nil {
				return
			}
		}
	}()
	return s
}

func (s *screen) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return vtSequence.ReplaceAllString(s.raw.String(), "")
}

func (s *screen) wait(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !strings.Contains(s.text(), text); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no %q in %q", text, s.text())
		}
	}
}

func startConsole(t *testing.T, name string, args ...string) (*Console, *screen) {
	t.Helper()
	c, err := StartConsole(append([]string{os.Args[0]}, args...), t.TempDir(), append(asProgram(name), "SAY=hello"), 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Kill() })
	return c, watch(c)
}

// ended waits for the program and for the end of its output.
func ended(t *testing.T, c *Console, s *screen) int {
	t.Helper()
	type end struct {
		code int
		err  error
	}
	ch := make(chan end, 1)
	go func() {
		code, err := c.Wait()
		<-s.done
		ch <- end{code, err}
	}()
	select {
	case e := <-ch:
		if e.err != nil {
			t.Fatal(e.err)
		}
		return e.code
	case <-time.After(2 * time.Minute):
		t.Fatalf("the console did not end: %q", s.text())
		return 0
	}
}

// D-428: a program on a pseudoconsole has the size it was given, its output arrives whole and in order
// up to its last line, and its exit code comes through.
func TestConsoleGivesTheWholeOutput(t *testing.T) {
	c, s := startConsole(t, "lines", "a b", `"c"`)
	if code := ended(t, c, s); code != 7 {
		t.Fatalf("exit %d", code)
	}
	text := s.text()
	for _, want := range []string{"SIZE:100x30:<nil>", `ARGS:["a b" "\"c\""]:hello:ü漢`} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q in %q", want, text[:min(len(text), 2000)])
		}
	}
	next := 0
	for _, m := range regexp.MustCompile(`L(\d{6}):x`).FindAllStringSubmatch(text, -1) {
		switch n, _ := strconv.Atoi(m[1]); {
		case n == next:
			next++
		case n > next: // a line painted twice is no fault
			t.Fatalf("line %d is missing before line %d", next, n)
		}
	}
	if next != consoleLines {
		t.Fatalf("%d of %d lines", next, consoleLines)
	}
	if err := errors.Join(c.Kill(), c.Close(), c.Resize(80, 24)); err != nil {
		t.Fatalf("after the end: %v", err)
	}
}

// Esc and Ctrl+C reach the program as bytes and end nothing; letters of any script and a paste of
// 100 KB arrive whole.
func TestConsoleTakesWhatIsTyped(t *testing.T) {
	c, s := startConsole(t, "keys")
	s.wait(t, "READY")
	for _, key := range []struct{ typed, want string }{
		{"\x1b", "KEY:1b:PASTED:0;"},
		{"\x03", "KEY:3:PASTED:0;"},
		{"ü", "KEY:fc:PASTED:0;"},
		{"😀", "KEY:1f600:PASTED:0;"},
		{strings.Repeat("a", 100_000) + "z", "KEY:7a:PASTED:100000;"},
	} {
		if _, err := io.WriteString(c, key.typed); err != nil {
			t.Fatal(err)
		}
		s.wait(t, key.want)
	}
	if _, err := io.WriteString(c, "q"); err != nil {
		t.Fatal(err)
	}
	if code := ended(t, c, s); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestConsoleResize(t *testing.T) {
	c, s := startConsole(t, "sizes")
	s.wait(t, "SIZE:100x30:<nil>;")
	if err := c.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	s.wait(t, "SIZE:120x40:<nil>;")
	if err := c.Kill(); err != nil {
		t.Fatal(err)
	}
	if code := ended(t, c, s); code != 1 {
		t.Fatalf("exit %d after Kill", code)
	}
}

// left waits until "leaver" names its child.
func left(t *testing.T, s *screen) int {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if m := regexp.MustCompile(`PID:(\d+);`).FindStringSubmatch(s.text()); m != nil {
			pid, _ := strconv.Atoi(m[1])
			return pid
		}
		if time.Now().After(end) {
			t.Fatalf("no pid in %q", s.text())
		}
	}
}

// What a program left on its console ends with the console and holds up nobody.
func TestConsoleEndsWhatTheProgramLeft(t *testing.T) {
	c, s := startConsole(t, "leaver")
	pid := left(t, s)
	if _, err := io.WriteString(c, "\r"); err != nil {
		t.Fatal(err)
	}
	if code := ended(t, c, s); code != 0 {
		t.Fatalf("exit %d", code)
	}
	waitGone(t, []int{pid, c.Pid})
}

// The browser or the editor that a program opened is the person's: it lives on when the program ends, and when it is
// ended.
func TestConsoleLeavesTheRestAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		end  func(c *Console) error
		code int
	}{
		"the program ended on its own": {func(c *Console) error { _, err := io.WriteString(c, "\r"); return err }, 0},
		"killed":                       {(*Console).Kill, 1},
	} {
		t.Run(name, func(t *testing.T) {
			c, s := startConsole(t, "leaver", "away")
			pid := left(t, s)
			t.Cleanup(func() {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
			})
			if err := tc.end(c); err != nil {
				t.Fatal(err)
			}
			if code := ended(t, c, s); code != tc.code {
				t.Fatalf("exit %d", code)
			}
			waitGone(t, []int{c.Pid})
			time.Sleep(time.Second) // an end takes a moment
			if !Alive(pid) {
				t.Fatal("it ended with the console")
			}
		})
	}
}

// Close is a closed window: the program can end by itself, with its own exit code.
func TestConsoleClose(t *testing.T) {
	c, s := startConsole(t, "closed")
	s.wait(t, "READY")
	go func() { _ = c.Close() }()
	if code := ended(t, c, s); code != 5 {
		t.Fatalf("exit %d", code)
	}
}

func TestConsoleStartsProgramsOnly(t *testing.T) {
	batch := filepath.Join(t.TempDir(), "claude.cmd")
	if err := os.WriteFile(batch, []byte("@exit 0\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := StartConsole([]string{batch}, t.TempDir(), nil, 80, 24); err == nil || !strings.Contains(err.Error(), "claude.cmd is not an .exe") {
		t.Fatalf("a batch file: %v", err)
	}
	if _, err := StartConsole([]string{"no-such-program"}, t.TempDir(), nil, 80, 24); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("a program that is not there: %v", err)
	}
	if _, err := StartConsole([]string{os.Args[0]}, filepath.Join(t.TempDir(), "gone"), nil, 80, 24); err == nil {
		t.Fatal("it started in a folder that is not there")
	}
}

func handles(t *testing.T) int {
	t.Helper()
	var n uint32
	ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount").Call(
		uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		t.Fatal(err)
	}
	return int(n)
}

func TestConsoleLeavesNoHandle(t *testing.T) {
	cmd, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Fatal(err)
	}
	start := func() {
		t.Helper()
		c, err := StartConsole([]string{cmd, "/d", "/c", "exit 3"}, t.TempDir(), nil, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		if code := ended(t, c, watch(c)); code != 3 {
			t.Fatalf("exit %d", code)
		}
	}
	for range 5 { // what Windows and Go open once
		start()
	}
	before := handles(t)
	for range 200 {
		start()
	}
	if after := handles(t); after > before+50 {
		t.Fatalf("%d handles before 200 starts, %d after", before, after)
	}
}
