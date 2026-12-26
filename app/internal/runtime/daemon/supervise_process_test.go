package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
)

// superviseIn is `lunafold daemon --supervise` as a program of its own. Its daemon and tray are those of supervised.
func superviseIn(dir string) {
	o := SuperviseOptions{Paths: config.PathsIn(filepath.Join(dir, ".lunafold")), Program: os.Args[0], Tray: true, Env: os.Environ()}
	switch err := Supervise(context.Background(), o); {
	case contract.IsCode(err, contract.CodeAlreadyExists):
		os.Exit(ExitAlreadyRunning)
	case err != nil:
		panic(err)
	}
	os.Exit(0)
}

// Somebody ends the programs in the Task Manager (D-427): a daemon that was ended runs again, and after the supervisor
// was ended too, the next start runs exactly one of each.
func TestSupervisorThatWasEndedStartsAgain(t *testing.T) {
	dir := t.TempDir()
	runs := func(name string) []int { return pidsIn(filepath.Join(dir, name)) }
	alive := func(name string) (pids []int) {
		for _, r := range runsIn(filepath.Join(dir, name)) {
			if r.alive() {
				pids = append(pids, r.pid)
			}
		}
		return pids
	}
	kill := func(pid int) {
		t.Helper()
		p, err := os.FindProcess(pid)
		if err == nil {
			err = p.Kill()
		}
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return !proc.Alive(pid) })
	}
	supervisor := func() (*exec.Cmd, chan error) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "supervise")
		cmd.Env = append(os.Environ(), programEnv+"="+dir)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait() }()
		return cmd, ended
	}
	t.Cleanup(func() { // what a failed test leaves
		for _, pid := range slices.Concat(alive("daemon"), alive("tray")) {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
			}
		}
	})
	last := func(pids []int) int { return pids[len(pids)-1] }

	first, firstEnded := supervisor()
	defer first.Process.Kill()
	waitFor(t, func() bool { return len(runs("daemon")) == 2 && len(runs("tray")) == 2 }) // each crashed once
	kill(last(runs("daemon")))
	waitFor(t, func() bool { return len(runs("daemon")) == 3 })

	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-firstEnded
	kill(last(runs("daemon")))
	if runtime.GOOS == "windows" { // the tray ends with the supervisor, or a second icon would come (D-869)
		waitFor(t, func() bool { return len(alive("tray")) == 0 })
	} else {
		kill(last(runs("tray")))
	}

	second, ended := supervisor()
	defer second.Process.Kill()
	waitFor(t, func() bool { return len(runs("daemon")) == 4 && len(runs("tray")) == 3 })
	third, thirdEnded := supervisor()
	defer third.Process.Kill()
	select {
	case <-thirdEnded:
	case <-time.After(20 * time.Second):
		t.Fatal("two supervisors run")
	}
	if code := third.ProcessState.ExitCode(); code != ExitAlreadyRunning || len(alive("daemon")) != 1 || len(alive("tray")) != 1 {
		t.Fatalf("the third supervisor: status %d; daemons %v, trays %v", code, alive("daemon"), alive("tray"))
	}
	if err := os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the supervisor outlives the daemon")
	}
	if len(alive("daemon"))+len(alive("tray")) != 0 {
		t.Fatalf("daemons %v and trays %v run on", alive("daemon"), alive("tray"))
	}
}

// D-867: a PC's own budget for a sign-out, unless the owner set one, and a release that leaves half of a short budget.
func TestWindowsTiming(t *testing.T) {
	if got := windowsTiming(engine.Timing{}); !got.HalfMargin || got.ShutdownBudget != contract.WindowsShutdownBudgetMs*time.Millisecond || got.SleepBudget != 1500*time.Millisecond {
		t.Fatalf("%+v", got)
	}
	if got := windowsTiming(engine.Timing{ShutdownBudget: time.Second, SleepBudget: 3 * time.Second}); got.ShutdownBudget != time.Second || got.SleepBudget != 3*time.Second {
		t.Fatalf("%+v", got)
	}
}
