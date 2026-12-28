package keeper

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// codeLeftBehind is what a job ends with whose command left a program behind that ended with n: here the keeper is its parent.
func codeLeftBehind(n int64) *int64 { return &n }

// diskAhead is what the disk may count for a file besides its bytes: here only what it needs to find them.
const diskAhead = 1 << 20

func everybody() (pids []int) {
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

// environment is what a process was started with, as another program of its user reads it.
func environment(pid int) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	return string(b), err
}

// agentsUser is a user that nobody else in the container is, so that a limit on processes counts only its own.
const agentsUser = 41234

// onMachine is a world as a machine has it: root makes the run, and another user's agent runs the commands.
func onMachine(t *testing.T, env ...string) *world {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("only root can start another user's agent")
	}
	w := newWorld(t, env...)
	w.as = &syscall.Credential{Uid: agentsUser, Gid: agentsUser, NoSetGroups: false}
	root := filepath.Dir(w.home)
	var errs error
	for dir := root; dir != "/"; dir = filepath.Dir(dir) {
		errs = errors.Join(errs, os.Chmod(dir, 0o755))
	}
	for _, dir := range []string{w.home, filepath.Dir(w.jobs), w.work, w.tasks, root} {
		errs = errors.Join(errs, os.Chown(dir, agentsUser, agentsUser))
	}
	id := "c1"
	run, err := jobs.NewRun(filepath.Join(root, "runs"), true, contract.JobRunRecord{RunID: contract.NewID(contract.IDPrefixRun, time.Now()),
		SessionID: &id, ConversationID: &id, Agent: "claude", Jobs: w.jobs, Cwd: w.work, Space: w.work, StartedAt: time.Now().UnixMilli()})
	if err := errors.Join(errs, err); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { run.Close() })
	w.run = run
	w.say(contract.JobWordReply)
	return w
}

// asUser runs one more program as the agents' user.
func (w *world) asUser(name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	c.Env, c.Dir, c.SysProcAttr = w.env, "/", &syscall.SysProcAttr{Credential: w.as}
	out, err := c.CombinedOutput()
	return string(out), err
}

func (w *world) processes() (n int) {
	for _, pid := range everybody() {
		if st, err := os.Stat(fmt.Sprintf("/proc/%d/task", pid)); err == nil && st.Sys().(*syscall.Stat_t).Uid == w.as.Uid {
			if _, ok := lookAt(pid); ok {
				n++
			}
		}
	}
	return n
}

// saysLimit prints how many processes the command may have, once that is its hard limit too: the keeper sets this one right
// behind the start.
const saysLimit = `until [ "$(ulimit -Hu)" = "$(ulimit -u)" ]; do sleep 0.01; done; ulimit -Hu; `

func (s *started) limit() int {
	s.t.Helper()
	eventually(s.t, "the command's limit", func() bool { return strings.Contains(s.output(), "\n") })
	line, _, _ := strings.Cut(s.output(), "\n")
	n, err := strconv.Atoi(line)
	if err != nil {
		s.t.Errorf("its limit is %q", line)
	}
	return n
}

// fewPids is how many processes and threads this container may have, when that is few enough for a test to use them up, and how
// many are free now. It needs a container with such a limit: docker run --pids-limit 600.
func fewPids() (most, free int, few bool) {
	most, limited := count("pids.max")
	now, _ := count("pids.current")
	return most, most - now, limited && most <= 1000
}

func TestKeeperIsPrivate(t *testing.T) {
	w := onMachine(t, "ANTHROPIC_API_KEY=sk-ant-1")
	s := w.start("cat /proc/self/oom_score_adj; sleep 600")
	l := s.running()
	keeper := w.keeper(l.JobID)
	for _, file := range []string{"environ", "mem", "exe"} {
		if out, err := w.asUser("cat", fmt.Sprintf("/proc/%d/%s", keeper, file)); err == nil || !strings.Contains(out, "denied") {
			t.Errorf("another program of its user reads its %s: %v, %.60q", file, err, out)
		}
	}
	score := func(pid int) string {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/oom_score_adj", pid))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if score(keeper) != score(1) || s.output() != strconv.Itoa(contract.JobMemoryScore)+"\n" {
		t.Errorf("memory scores: the keeper has %q, process 1 has %q, the command has %q", score(keeper), score(1), s.output())
	}
	// `pkill lunafold` and `pkill -f lunafold` are for a daemon that hangs, not for the jobs.
	for pid, want := range map[int]string{keeper: "job-keeper", s.cmd.Process.Pid: "job-reader"} {
		name, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
		args, err2 := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err := errors.Join(err, err2); err != nil || string(name) != want+"\n" || strings.Contains(string(args), "lunafold") {
			t.Errorf("a %s is called %q, started as %q, %v", want, name, args, err)
		}
	}
}

func TestLeftNamesProgramsOfTheirOwn(t *testing.T) {
	w := newWorld(t, keepsShort)
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip(err)
	}
	s := w.start("setsid sleep 5 > /dev/null 2>&1 & sleep 0.3; echo done")
	if s.code() != 0 {
		t.Fatalf("code %d", s.code())
	}
	l := s.end()
	if len(l.End.Left) != 1 || !strings.Contains("sleep coreutils busybox", l.End.Left[0]) || *l.End.ExitCode != 0 {
		t.Errorf("%+v", l.End)
	}
	if l.End.EndedAt-l.StartedAt > 4000 {
		t.Errorf("the job waited for it: %d ms", l.End.EndedAt-l.StartedAt)
	}
	// A Stop reaches it.
	s = w.start("setsid sh -c 'echo $$; exec sleep 600' & sleep 600")
	pid := s.numbers(1)[0]
	id := s.running().JobID
	if err := w.open(id).Stop(contract.JobStopperOwner, time.Second); err != nil {
		t.Fatal(err)
	}
	if l := s.end(); l.State != contract.JobStopped || alive(pid) {
		t.Errorf("%s, alive: %v", l.State, alive(pid))
	}
}

// A command that starts processes without an end reaches its limit, and a Stop still gets through: it may have as many more as
// there are free, but for a quarter.
func TestForkBombLeavesRoomForAStop(t *testing.T) {
	more, env := 150, []string{keepsShort, jobTest + "PROCESSES=150"}
	if _, free, few := fewPids(); few {
		more, env = free/4*3, env[:1]
	}
	w := onMachine(t, env...)
	s := w.start(saysLimit + "bomb() { bomb | bomb & }; bomb; sleep 600")
	limit := s.limit()
	if limit <= more || limit > more+100 { // its reader and its keeper count too, with all their threads
		t.Errorf("its limit is %d, want a little more than %d", limit, more)
	}
	eventually(t, "a bomb at its limit", func() bool { return w.processes() >= limit*3/4 })
	for i := range 20 {
		// The keeper of the start before this one goes slowly beside a bomb, and with it all of its threads.
		eventually(t, "room for one more", func() bool { _, free, few := fewPids(); return !few || free > 80 })
		if out, err := w.asUser(w.sh, checkCall, w.jobs); err != nil || out != "ok\n" {
			t.Errorf("start %d beside it: %v %.200s", i, err, out)
		}
	}
	began := time.Now()
	if out, err := w.asUser(w.sh, stopCall, w.jobs, "owner", "500"); err != nil {
		t.Errorf("the Stop: %v %s", err, out)
	}
	t.Logf("a limit of %d, ended after %v", limit, time.Since(began).Round(time.Millisecond))
	if l := s.end(); l.State != contract.JobStopped || l.End.StoppedBy != contract.JobStopperOwner {
		t.Errorf("%s %+v", l.State, l.End)
	}
	s.code()
	eventually(t, "the end of every process", func() bool { return w.processes() == 0 })
}

// The system counts a user's programs on the whole host, so those of other containers count as well. With more of them than three
// quarters of what this container may have, a command is kept all the same. It needs a container: docker run --pids-limit 600.
func TestACommandBesideManyPrograms(t *testing.T) {
	const others = 460
	most, _, few := fewPids()
	if !few || most > others*4/3 {
		t.Skip("no limit on the processes that is small enough")
	}
	w := onMachine(t)
	many := exec.Command("/bin/sh", "-c", fmt.Sprintf("i=0; while [ $i -lt %d ]; do sleep 600 & i=$((i + 1)); done; wait", others))
	many.SysProcAttr = &syscall.SysProcAttr{Credential: w.as, Setpgid: true}
	if err := many.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-many.Process.Pid, syscall.SIGKILL); _ = many.Wait() })
	eventually(t, "the other programs", func() bool { return w.processes() > others })
	_, free, _ := fewPids()
	s := w.start(saysLimit + "sleep 600")
	id := s.running().JobID
	if limit := s.limit(); limit <= others+free/2 || limit >= others+free {
		t.Errorf("%d programs and room for %d more: its limit is %d", others, free, limit)
	}
	if err := jobs.StopJobs(t.Context(), w.jobs, []string{id}, contract.JobStopperOwner, time.Second); err != nil {
		t.Error(err)
	}
	s.code()
}

// A command that the system starts neither with our limit nor without it: whoever asked hears why.
func TestNoProgramIsLeftForTheCommand(t *testing.T) {
	w := onMachine(t)
	// The keeper cannot say ready before somebody reads: until then it is told that it has reached its limit.
	lines := w.keeperSays("/bin/sh", w.as, func(keeper func() int) {
		pid := 0
		eventually(t, "a keeper", func() bool { pid = keeper(); return pid > 0 })
		if out, err := w.asUser("prlimit", "--nproc=1:1", "--pid", strconv.Itoa(pid)); err != nil { // root in a container may not
			t.Fatal(err, out)
		}
	})
	if want := []string{ready, notStarted, "this machine has reached its limit of programs for one user"}; !slices.Equal(lines, want) {
		t.Errorf("the keeper says %q, want %q", lines, want)
	}
	w.empty()
}

// Where the wrapper has no room for its threads the command alone still has some, and runs. It needs a container with a limit
// on its processes: docker run --pids-limit 3000.
func TestFewProcessesLeft(t *testing.T) {
	most, limited := count("pids.max")
	if !limited || most > 4096 {
		t.Skip("no small limit on the processes")
	}
	w := newWorld(t)
	var there, end sync.WaitGroup
	end.Add(1)
	defer end.Done()
	for _, left := range []int{60, 40, 30, 20, 15} {
		eventually(t, "the end of the keeper before", func() bool {
			entries, _ := os.ReadDir(w.jobs)
			return len(entries) < 2 // the folder open is there
		})
		time.Sleep(50 * time.Millisecond) // for its process
		now, _ := count("pids.current")
		for range most - now - left {
			there.Add(1)
			go func() {
				runtime.LockOSThread() // for good, so its thread ends with it
				there.Done()
				end.Wait()
			}()
		}
		there.Wait()
		if s := w.start("echo out; echo err >&2; exit 5"); s.code() != 5 || s.output() != "out\nerr\n" {
			t.Errorf("with room for %d: code %d, output %.200q", left, s.code(), s.output())
		}
	}
}

// It needs a container with a limit on its memory: docker run -m 300m --oom-score-adj -1000.
func TestOutOfMemory(t *testing.T) {
	b, _ := os.ReadFile("/sys/fs/cgroup/memory.max")
	if limit, err := strconv.Atoi(strings.TrimSpace(string(b))); err != nil || limit > 1<<30 {
		t.Skip("no small limit on the memory")
	}
	w := onMachine(t, keepsShort)
	for i := range 20 {
		// tail keeps a line without an end in its memory.
		s := w.start("echo eats; tail /dev/zero")
		if s.code() != 137 {
			t.Errorf("%d: code %d, output %q", i, s.code(), s.output())
		}
		if l := s.end(); l.State != contract.JobEnded || !l.End.OutOfMemory || *l.End.ExitCode != 137 {
			t.Errorf("%d: %s %+v", i, l.State, l.End)
		}
	}
	if s := w.start("kill -9 $$"); s.code() != 137 || s.end().End.OutOfMemory {
		t.Errorf("a command that was killed: %+v", s.end().End)
	}
}

// homeOnASmallDisk is a home folder on a disk of its own, and fill leaves no more than so many bytes free there. It needs that
// disk: docker run --tmpfs /small:size=1m,mode=1777.
func homeOnASmallDisk(t *testing.T) (home string, fill func(but int64)) {
	t.Helper()
	const small = "/small"
	var disk syscall.Statfs_t
	if err := syscall.Statfs(small, &disk); err != nil || disk.Blocks*uint64(disk.Bsize) > 1<<20 {
		t.Skip("no small disk")
	}
	home = filepath.Join(small, "home")
	if err := os.MkdirAll(filepath.Join(home, ".lunafold", "jobs", "open"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	return home, func(but int64) {
		t.Helper()
		fills := filepath.Join(home, "fills")
		if b := make([]byte, 2<<20); os.WriteFile(fills, b, 0o600) == nil {
			t.Fatal("the disk is not full")
		}
		if st, err := os.Stat(fills); err != nil || os.Truncate(fills, st.Size()-but) != nil {
			t.Fatal("no room was given back", err)
		}
	}
}

func TestAFullDisk(t *testing.T) {
	home, fill := homeOnASmallDisk(t)
	w := newWorld(t)
	fill(0)
	w.run, w.env = nil, append(w.env, "HOME="+home)
	if s := w.start("echo out; echo err >&2; exit 5"); s.code() != 5 || s.output() != "out\nerr\n" {
		t.Errorf("code %d, output %q", s.code(), s.output())
	}
	if left, err := filepath.Glob(filepath.Join(home, ".lunafold", "jobs", "*", "*")); err != nil || len(left) != 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
	if left, err := filepath.Glob(filepath.Join(home, ".lunafold", "jobs", ".*")); err != nil || len(left) != 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
}

// The end of a job has its room on the disk from the start. Where there was none, the machine that goes down does not wait for it.
func TestTheMachineStopsOnAFullDisk(t *testing.T) {
	home, fill := homeOnASmallDisk(t)
	w := newWorld(t, "HOME="+home, keepsShort)
	w.run, w.jobs = nil, filepath.Join(home, ".lunafold", "jobs")
	for _, c := range []struct {
		name   string
		before int64 // so many bytes are free when the job starts, as much as there is with -1
		want   contract.JobState
	}{{"room for the end", -1, contract.JobStopped}, {"room for the record alone", int64(os.Getpagesize()), contract.JobLost}} {
		if c.before >= 0 {
			fill(c.before)
		}
		up := filepath.Join(w.work, "up")
		s := w.start("trap 'exit 3' TERM; touch " + up + "; while :; do sleep 0.05; done")
		eventually(t, c.name+": the command", func() bool { _, err := os.Stat(up); return err == nil })
		l, ok := s.job()
		if !ok || l.State != contract.JobRunning {
			t.Fatalf("%s: no running job: %+v", c.name, l)
		}
		keeper := w.keeper(l.JobID)
		fill(0)
		began := time.Now()
		stop := exec.Command(w.sh, stopCall, w.jobs, "machine", strconv.Itoa(contract.MachineJobsStopS*1000))
		stop.Env = w.env
		if out, err := stop.CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", c.name, err, out)
		}
		took := time.Since(began).Round(time.Millisecond)
		if t.Logf("%s: over after %v", c.name, took); took > 10*time.Second || alive(keeper) {
			t.Errorf("%s: %v, and the keeper is there: %v", c.name, took, alive(keeper))
		}
		l, _ = s.job()
		if l.State != c.want || c.want == contract.JobStopped && (l.End.StoppedBy != contract.JobStopperMachine || *l.End.ExitCode != 3 || l.Main != nil) {
			t.Errorf("%s: %s %+v, main.json %+v", c.name, l.State, l.End, l.Main)
		}
		s.code()
		if err := os.Remove(up); err != nil {
			t.Fatal(err)
		}
	}
}
