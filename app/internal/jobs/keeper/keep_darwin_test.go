package keeper

import (
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// codeLeftBehind is what a job ends with whose command left a program behind that ended with n: nobody but its parent, process
// 1, hears that here.
func codeLeftBehind(int64) *int64 { return nil }

// diskAhead is what the disk may count for a file besides its bytes. APFS keeps room behind the end of one that grows fast,
// whoever writes it, and it stays there: up to 16 MiB in every trial, for 256 MB as for 4 GB.
const diskAhead = 16 << 20

func everybody() (pids []int) {
	all, _ := unix.SysctlKinfoProcSlice("kern.proc.all")
	for i := range all {
		pids = append(pids, int(all[i].Proc.P_pid))
	}
	return pids
}

// environment is what a process was started with, as another program of its user reads it.
func environment(pid int) (string, error) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	return string(b), err
}

// Most people here have zsh. The line says so, and the command runs in it.
func TestACommandOfZsh(t *testing.T) {
	w := newWorld(t, keepsShort)
	s := w.begin(strings.Replace(w.line("print -r -- $ZSH_NAME '$HOME'; exit 3"), "snapshot-bash-", "snapshot-zsh-", 1))
	if s.code() != 3 || s.output() != "zsh $HOME\n" {
		t.Errorf("code %d, output %q", s.code(), s.output())
	}
	if l := s.end(); l.Shell != "/bin/zsh" || l.Command != "print -r -- $ZSH_NAME '$HOME'; exit 3" {
		t.Errorf("%+v", l.JobRecord)
	}
}

// The time that the kernel gives for a process is in units of its own.
func TestCPUTime(t *testing.T) {
	self := []int{unix.Getpid()}
	before := cpuTime(self)
	var u unix.Rusage
	used := func() time.Duration {
		if err := unix.Getrusage(unix.RUSAGE_SELF, &u); err != nil {
			t.Fatal(err)
		}
		return time.Duration(u.Utime.Nano() + u.Stime.Nano())
	}
	start := used()
	for used()-start < 300*time.Millisecond {
	}
	if got, want := cpuTime(self)-before, used()-start; got < want*8/10 || got > want*12/10 {
		t.Errorf("%v of %v", got, want)
	}
}
