//go:build darwin || linux

package power

import (
	"bufio"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// A terminal is idle since somebody typed in it: what its program prints does not count. The process of the session is
// enough to find its terminal, and one without a terminal says nothing.
func TestTerminalIdleCountsFromTheLastInput(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer ptmx.Close()
	defer tty.Close()
	cmd := exec.Command("/bin/sh", "-c", `stty -echo; echo ready; while read -r l; do echo "got $l"; done`)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	out := bufio.NewReader(ptmx)
	waitLine := func(want string) {
		t.Helper()
		_ = ptmx.SetReadDeadline(time.Now().Add(10 * time.Second))
		for {
			l, err := out.ReadString('\n')
			if err != nil {
				t.Fatalf("waiting for %q: %v", want, err)
			}
			if strings.TrimSpace(l) == want {
				return
			}
		}
	}
	waitLine("ready")
	pid := int64(cmd.Process.Pid)
	hourAgo := time.Now().Add(-time.Hour)
	for end := time.Now().Add(10 * time.Second); ; { // the shell starts to read a moment after "ready", which a Mac counts as a use
		if err := os.Chtimes(tty.Name(), hourAgo, hourAgo); err != nil {
			t.Fatal(err)
		}
		if _, err := tty.WriteString("printed\n"); err != nil {
			t.Fatal(err)
		}
		waitLine("printed")
		if d, ok := terminalIdle(pid); ok && d >= 59*time.Minute {
			break
		} else if time.Now().After(end) {
			t.Fatalf("nobody typed for an hour: %v %v", d, ok)
		}
	}
	if _, err := ptmx.WriteString("hello\n"); err != nil {
		t.Fatal(err)
	}
	waitLine("got hello")
	if d, ok := terminalIdle(pid); !ok || d < 0 || d > 10*time.Second {
		t.Fatalf("somebody typed just now: %v %v", d, ok)
	}
	if d, ok := OwnerIdle([]int64{pid}); !ok || d > 10*time.Second {
		t.Fatalf("OwnerIdle %v %v: the terminal was used just now", d, ok)
	}

	alone := exec.Command("/bin/sleep", "30")
	alone.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := alone.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = alone.Process.Kill(); _ = alone.Wait() }()
	if d, ok := terminalIdle(int64(alone.Process.Pid)); ok {
		t.Fatalf("a process without a terminal: %v", d)
	}
}
