package stay

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// hide makes the keeper stand-in what a keeper is: not dumpable, so that not even root may read all of its /proc folder.
func hide() { _ = unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) }

func isKeeper(pid int) bool {
	line, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	args := bytes.Split(line, []byte{0})
	return len(args) > 1 && string(args[1]) == "__keep"
}

func TestWhatAnAgentLeftEnds(t *testing.T) {
	s := newServer(t)
	s.o.Work = func() *exec.Cmd { return program("inner", s.dir, "6") } // each one appears only when the one above it ended
	s.o.Leave = time.Second
	s.run()
	s.kill(1)
	s.until("start 2", func() bool { return lines(s.dir, "inner") == 2 })
	for _, pid := range pids(s.dir, "agents")[:6] {
		if alive(pid) { // a zombie would still be there too
			t.Errorf("process %d of the first runner is still there", pid)
		}
	}
	if keeper := pids(s.dir, "keeper")[0]; !alive(keeper) || !isKeeper(keeper) || lines(s.dir, "keeper-signalled") > 0 {
		t.Error("the keeper was touched")
	}
	if v, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0); err != nil || v != 0 {
		t.Errorf("dumpable %d, %v", v, err)
	}
	s.cancel()
	s.ends(0)
}

// Each agent ends right after the look that saw it. What it leaves behind came to this process too late for that look.
func TestAnAgentThatEndsDuringTheLook(t *testing.T) {
	s := newServer(t)
	s.o.Leave = time.Minute // only this test ends them
	r := &run{Options: s.o, ended: make(chan os.Signal, 1)}
	defer adopt(r.ended, slog.New(slog.DiscardHandler))()
	look = func() []int {
		all := children()
		for _, pid := range all {
			if slices.Contains(pids(s.dir, "agents"), pid) {
				_ = unix.Kill(pid, unix.SIGKILL)
				_ = unix.Waitid(unix.P_PID, pid, nil, unix.WEXITED|unix.WNOWAIT, nil) // ended, and still to be collected
			}
		}
		return all
	}
	defer func() { look = children }()
	spawn("agent", s.dir, "3")
	s.until("all three are there", func() bool { return lines(s.dir, "agents") == 3 })
	r.clear(t.Context())
	for _, pid := range pids(s.dir, "agents") {
		if alive(pid) {
			t.Errorf("process %d is still there", pid)
		}
	}
}

func TestNobodyCanTellAndNoKeeperIsThere(t *testing.T) {
	s := newServer(t, "exits", "6")
	s.o.Running = func(context.Context) (bool, error) { return true, errors.New("no") }
	s.run()
	s.ends(6)
}

// Orphans end all the time, and neither the inner process nor a command of Running or StopJobs loses its status to that.
func TestNoZombieAndNoLostStatus(t *testing.T) {
	s := newServer(t)
	var asks atomic.Int32
	command := func(ctx context.Context) error {
		if err := program("orphans", s.dir).Run(); err != nil {
			t.Error(err)
		}
		var ended *exec.ExitError
		if err := program("exits", "9").Run(); !errors.As(err, &ended) || ended.ExitCode() != 9 {
			t.Errorf("a command ended with %v", err)
		}
		return nil
	}
	s.o.Work = func() *exec.Cmd {
		if s.starts.Add(1)%2 == 1 {
			return program("orphans", s.dir)
		}
		return program("exits", "8")
	}
	s.o.Running = func(ctx context.Context) (bool, error) { return asks.Add(1) < 8, command(ctx) }
	s.run()
	s.ends(8)
	if n := s.starts.Load(); n != 4 {
		t.Fatalf("%d starts", n)
	}

	s = newServer(t, "exits", "3")
	s.o.StopJobs = command
	s.run()
	s.until("no child is left, also no zombie", func() bool { return s.starts.Load() == 1 && len(children()) == 0 })
	s.cancel()
	s.ends(0)
}

// A Running that does not look at its ctx goes on beside Run, and still hears how its commands end.
func TestAnAnswerThatComesTooLate(t *testing.T) {
	s := newServer(t)
	s.o.AskLimit = 10 * time.Millisecond
	late := make(chan bool, 9)
	s.o.Running = func(context.Context) (bool, error) {
		time.Sleep(20 * time.Millisecond)
		c := program("exits", "9")
		if err := c.Start(); err != nil {
			t.Error(err)
		}
		time.Sleep(300 * time.Millisecond) // it ends before anybody waits for it
		if _ = c.Wait(); c.ProcessState == nil || c.ProcessState.ExitCode() != 9 {
			t.Errorf("a command ended with %v", c.ProcessState)
		}
		late <- true
		return true, nil
	}
	s.run()
	s.kill(1)
	<-late
	<-late // asked before and after the wait
	s.until("start 2", func() bool { return lines(s.dir, "inner") == 2 })
	s.cancel()
	s.ends(0)
}

func TestAnOrphanThatEndsWhileTheRunnerWorks(t *testing.T) {
	s := newServer(t)
	s.run()
	s.until("start 1", func() bool { return lines(s.dir, "inner") == 1 })
	agents := pids(s.dir, "agents")
	for _, pid := range agents { // the one that the other left comes here
		_ = unix.Kill(pid, unix.SIGKILL)
	}
	s.until("only the inner one is left", func() bool {
		for _, pid := range children() {
			if pid != pids(s.dir, "inner")[0] {
				return false
			}
		}
		return true
	})
	s.cancel()
	s.ends(0)
}

func TestAStopAroundTheStart(t *testing.T) {
	for i := range 40 {
		wait := time.Duration(i) * 200 * time.Microsecond
		t.Run(wait.String(), func(t *testing.T) {
			s := newServer(t)
			started := make(chan bool, 1)
			work := s.o.Work
			s.o.Work = func() *exec.Cmd { started <- true; return work() }
			s.run()
			<-started
			time.Sleep(wait)
			s.cancel()
			s.ends(0)
			if a := s.asked.Load(); a != 2 {
				t.Fatalf("asked %d times", a)
			}
		})
	}
}
