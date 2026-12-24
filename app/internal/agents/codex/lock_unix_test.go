//go:build !windows

package codex

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// lockedOut reports whether the first lock is held by somebody for himself alone.
func (r *testProcRig) lockedOut() bool {
	f, err := testProcFlock(testProcFirst(r.home), syscall.LOCK_SH)
	if err == nil {
		f.Close()
	}
	return err != nil
}

func (r *testProcRig) open() bool {
	r.Helper()
	open, pids := r.a.SessionOpen(testProcSid)
	if at := r.a.Attachment(testProcSid); len(pids) != 0 || (at != nil) != open || open && (at.Kind != "tui" || at.Wrapped || at.PID != nil) {
		r.Fatalf("open %v, pids %v, attachment %+v", open, pids, at)
	}
	return open
}

// write is a write under WhileClosed; ran says whether it came to that.
func (r *testProcRig) write() (ran bool, err error) {
	err = r.a.WhileClosed(testProcSid, func() error {
		if ran = true; !r.lockedOut() {
			r.Error("a Codex could open a session while its file is written")
		}
		return nil
	})
	return ran, err
}

// agents.md §8.4: a session that another program of Codex has open is open, and is not written; when that one is gone, even
// killed, the session is free. With no lock file nobody has it, and a question makes none.
func TestProcLockOfAnotherProgram(t *testing.T) {
	r := testProcNew(t)
	if r.open() {
		t.Fatal("open without a lock file")
	}
	if left, _ := os.ReadDir(r.home); len(left) != 0 {
		t.Fatalf("a question made %v", left)
	}
	if ran, err := r.write(); !ran || err != nil {
		t.Fatalf("write in a new home: %v %v", ran, err)
	}
	for _, end := range []string{"closed", "killed"} {
		cmd, in, out := r.start("holder")
		if !out.Scan() || out.Text() != "held" {
			t.Fatalf("the other program: %q", out.Text())
		}
		if !r.open() {
			t.Fatalf("%s: not open while it is", end)
		}
		if ran, err := r.write(); ran || !contract.IsCode(err, contract.CodeOpenInTerminal) {
			t.Fatalf("%s: written while it was open: %v %v", end, ran, err)
		}
		if r.lockedOut() {
			t.Fatal("the first lock was kept")
		}
		if end == "killed" {
			_ = cmd.Process.Kill()
		} else {
			_ = in.Close()
		}
		_ = cmd.Wait()
		if r.open() {
			t.Fatalf("%s: still open", end)
		}
		if ran, err := r.write(); !ran || err != nil {
			t.Fatalf("%s: %v %v", end, ran, err)
		}
	}
	if err := r.a.WhileClosed(testProcSid, func() error { return os.ErrClosed }); err != os.ErrClosed {
		t.Fatalf("the write's own error became %v", err)
	}
}

// D-572: a Codex that opens a session while Lunafold asks waits, and never fails.
func TestProcLockFailsNoCodex(t *testing.T) {
	r := testProcNew(t)
	_, in, out := r.start("opener")
	if !out.Scan() {
		t.Fatal("no opener")
	}
	var asked atomic.Int64
	stop := make(chan struct{})
	var asking sync.WaitGroup
	for range 3 {
		asking.Go(func() {
			for {
				select {
				case <-stop:
					return
				case <-time.After(time.Millisecond):
					r.a.SessionOpen(testProcSid)
					_ = r.a.WhileClosed(testProcSid, func() error { time.Sleep(200 * time.Microsecond); return nil })
					asked.Add(2)
				}
			}
		})
	}
	r.eventually("300 questions", func() bool { return asked.Load() >= 300 })
	_ = in.Close()
	ok := out.Scan()
	close(stop)
	asking.Wait()
	if !ok || !strings.HasPrefix(out.Text(), "failed 0 of ") {
		t.Fatalf("beside %d questions the Codex says %q", asked.Load(), out.Text())
	}
}

// When the first lock cannot be had in time nothing is written, and the session counts as not open: that report guards no
// file.
func TestProcLockHeldTooLong(t *testing.T) {
	r := testProcNew(t)
	r.a.lockWait = 100 * time.Millisecond
	testProcAppend(testProcSecond(r.home, testProcSid), "")
	_, in, out := r.start("holder", "first")
	if !out.Scan() {
		t.Fatal("no holder")
	}
	if ran, err := r.write(); ran || !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("%v %v", ran, err)
	}
	if r.open() {
		t.Fatal("reported as open")
	}
	_ = in.Close()
	r.a.lockWait = 20 * time.Second
	if ran, err := r.write(); !ran || err != nil {
		t.Fatalf("after it let go: %v %v", ran, err)
	}
}

// A session of this adapter's own is not reported as open and is not written either. When its process is just ending,
// WhileClosed waits for that.
func TestProcLockOfAnOwnSession(t *testing.T) {
	r := testProcNew(t)
	r.a.exitWait = 500 * time.Millisecond
	r.begin().mustAsk("end_turn", "say hello")
	if r.open() {
		t.Fatal("an own session is reported as open in a terminal")
	}
	if ran, err := r.write(); ran || !contract.IsCode(err, contract.CodeOpenInTerminal) {
		t.Fatalf("written under an own Codex: %v %v", ran, err)
	}

	r = testProcNew(t)
	r.a.exitWait = 20 * time.Second
	run := r.begin()
	run.mustAsk("end_turn", "say hello")
	if err := run.Close(); err != nil {
		t.Fatal(err)
	}
	if ran, err := r.write(); !ran || err != nil {
		t.Fatalf("beside an ending one: %v %v", ran, err)
	}
	if raw, _ := os.ReadFile(testProcFile(r.home, testProcSid)); !strings.HasSuffix(string(raw), "{\"last\":true}\n") {
		t.Fatalf("written before Codex had written its last line: %q", raw)
	}
}

// The folder of the locks is the agent's user's, on a machine too, and no link in it leads the runner elsewhere.
func TestProcLockOnAMachine(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	owner := &contract.FileOwner{UID: os.Getuid(), GID: os.Getgid()}
	a, err := New(Options{Role: contract.DeviceMachine, Home: dir, DataDir: filepath.Join(dir, "data"), Owner: owner})
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	write := func() error { ran = true; return nil }
	if err := a.WhileClosed(testProcSid, write); err != nil || !ran {
		t.Fatalf("%v %v", ran, err)
	}
	folder := filepath.Join(dir, "data", "codex-home", "thread-writer-locks")
	if st, err := os.Stat(folder); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("%v %v", st, err)
	}
	elsewhere := t.TempDir()
	if err := errors.Join(os.RemoveAll(folder), os.Symlink(elsewhere, folder)); err != nil {
		t.Fatal(err)
	}
	ran = false
	if err := a.WhileClosed(testProcSid, write); ran || !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("through a link: %v %v", ran, err)
	}
	if err := errors.Join(os.Remove(folder), os.Mkdir(folder, 0o700), os.Symlink(filepath.Join(elsewhere, "made"), filepath.Join(folder, ".coordination.lock"))); err != nil {
		t.Fatal(err)
	}
	if err := a.WhileClosed(testProcSid, write); ran || !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("through a linked file: %v %v", ran, err)
	}
	if left, _ := os.ReadDir(elsewhere); len(left) != 0 {
		t.Fatalf("made %v outside", left)
	}
}
