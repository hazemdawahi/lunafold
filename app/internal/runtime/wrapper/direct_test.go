//go:build !windows

package wrapper

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func script(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "claude")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// `lunafold claude` without sessions of our own (config.md §3) is claude itself: its arguments, folder, environment,
// input, output and exit status, and not a word of ours.
func TestDirectIsClaudeItself(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	o := Options{Claude: script(t, dir, `read line; printf '%s|' "$@" "$(pwd -P)" "$MARK" "$line"; echo oops >&2; exit 7`),
		Args: []string{"--resume", "a b"}, In: strings.NewReader("typed\n"), Out: &out, Err: &errOut, Cwd: dir, Env: append(os.Environ(), "MARK=mine")}
	if code := Direct(o); code != 7 || out.String() != "--resume|a b|"+dir+"|mine|typed|" || errOut.String() != "oops\n" {
		t.Errorf("exit %d, %q, %q", code, out.String(), errOut.String())
	}
	o.Claude, out = filepath.Join(dir, "none"), bytes.Buffer{}
	errOut.Reset()
	if code := Direct(o); code != 127 || !strings.Contains(errOut.String(), "cannot start claude") {
		t.Errorf("no claude: exit %d, %q", code, errOut.String())
	}
}

// On the terminal itself claude takes this program's place: when it stops at Ctrl+Z, the shell sees the program stop that it
// started, and gives its prompt back.
func TestDirectGivesClaudeItsPlace(t *testing.T) {
	const asLunafold = "LUNAFOLD_TEST_DIRECT" // this test program is `lunafold claude`, and this the claude that it starts
	if claude := os.Getenv(asLunafold); claude != "" {
		os.Exit(Direct(Options{Claude: claude, Args: []string{"--resume", "a b"}, In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Cwd: filepath.Dir(claude), Env: append(os.Environ(), "MARK=mine")}))
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := func(claude string) (cmd *exec.Cmd, out, errOut *bytes.Buffer) {
		out, errOut = &bytes.Buffer{}, &bytes.Buffer{}
		cmd = exec.Command(os.Args[0], "-test.run=^TestDirectGivesClaudeItsPlace$")
		cmd.Env = append(os.Environ(), asLunafold+"="+claude)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader("typed\n"), out, errOut
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil { // a failed test leaves it, and a claude that stands still
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				_ = cmd.Wait()
			}
		})
		return cmd, out, errOut
	}
	cmd, out, errOut := start(script(t, dir, `kill -STOP $$; read line; printf '%s|' "$@" "$(pwd -P)" "$MARK" "$line"; echo oops >&2; exit 5`))
	var st syscall.WaitStatus
	stopped := func() bool { return st&0x7f == 0x7f } // st.Stopped() says no to a SIGSTOP on a Mac
	for end := time.Now().Add(30 * time.Second); !stopped(); time.Sleep(5 * time.Millisecond) {
		if pid, err := syscall.Wait4(cmd.Process.Pid, &st, syscall.WNOHANG|syscall.WUNTRACED, nil); err != nil || pid != 0 && !stopped() {
			t.Fatalf("it ended before claude stopped: %v, status %#x, %q, %q", err, st, out, errOut)
		}
		if time.Now().After(end) {
			t.Fatal("claude stopped, and the program that the shell started did not")
		}
	}
	if err := cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); cmd.ProcessState.ExitCode() != 5 || out.String() != "--resume|a b|"+dir+"|mine|typed|" || errOut.String() != "oops\n" {
		t.Errorf("%v, %q, %q", err, out, errOut)
	}

	// One that the system cannot start leaves this program in its place, which says so.
	odd := filepath.Join(dir, "odd")
	if err := os.WriteFile(odd, []byte("no program\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd, out, errOut = start(odd)
	if err := cmd.Wait(); cmd.ProcessState.ExitCode() != 127 || out.Len() != 0 || !strings.Contains(errOut.String(), "cannot start claude") {
		t.Errorf("no program: %v, %q, %q", err, out, errOut)
	}
}

// A SIGTERM that only this program gets ends claude too, which may take its time to end well.
func TestDirectPassesATerminateOn(t *testing.T) {
	for body, want := range map[string]int{
		`trap 'exit 0' TERM; : > ready.new; mv ready.new ready; while :; do sleep 0.05; done`: 0,
		`trap 'exit 3' TERM; : > ready.new; mv ready.new ready; while :; do sleep 0.05; done`: 3,
		`: > ready.new; mv ready.new ready; exec sleep 600`:                                   128 + int(syscall.SIGTERM),
	} {
		dir := t.TempDir()
		ended := make(chan int, 1)
		go func() {
			ended <- Direct(Options{Claude: script(t, dir, body), In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Cwd: dir, Env: os.Environ()})
		}()
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
				break
			}
			if time.Now().After(end) {
				t.Fatal("claude did not start")
			}
		}
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		select {
		case code := <-ended:
			if code != want {
				t.Errorf("%s: exit %d, want %d", body, code, want)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s goes on", body)
		}
	}
}
