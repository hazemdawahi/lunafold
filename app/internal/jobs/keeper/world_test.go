//go:build !windows

package keeper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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

// The wrapper and the keeper are processes of their own: this test's own program, started through a link with their name, as an
// agent starts it. The variables that begin with jobTest change its numbers.
const jobTest = "JOBTEST_"

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) != contract.JobShellName {
		for fd := 3; fd < 256; fd++ { // what the program that runs the tests left open is no part of them
			syscall.CloseOnExec(fd)
		}
		os.Exit(m.Run())
	}
	number := func(name string, change func(int64)) {
		if n, err := strconv.ParseInt(os.Getenv(jobTest+name), 10, 64); err == nil {
			change(n)
		}
	}
	number("MIN_MS", func(n int64) { minMs = n })
	number("WORKED_MS", func(n int64) { workedMs = n })
	number("RUNNING", func(n int64) { runningMax = int(n) })
	number("PROCESSES", func(n int64) { processesMax = uint64(n) })
	if len(os.Args) > 2 && os.Args[1] == os.Getenv(jobTest+"FAILS") { // one of the wrapper's own two steps does not work
		os.Exit(1)
	}
	os.Exit(Main(os.Args[1:]))
}

// world is a computer with an agent on it: its folders, and one run of the agent.
type world struct {
	t     testing.TB
	home  string
	work  string // where commands run
	tasks string // the agent's own output files
	jobs  string
	sh    string // lunafold-sh
	env   []string
	run   *jobs.Run
	as    *syscall.Credential // another user than this test's, which only root can have

	mu  sync.Mutex
	all []*started
}

// newWorld is a world whose run says reply.
func newWorld(t testing.TB, env ...string) *world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, home: filepath.Join(root, "home"), work: filepath.Join(root, "work"), tasks: filepath.Join(root, "tasks"),
		sh: filepath.Join(root, contract.JobShellName)}
	w.jobs = filepath.Join(w.home, ".lunafold", "jobs")
	for _, dir := range []string{w.work, w.tasks, filepath.Dir(w.jobs)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, w.sh); err != nil {
		t.Fatal(err)
	}
	w.env = append([]string{"HOME=" + w.home, "PATH=" + w.home + "/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "TMPDIR=" + root,
		"GORACE=atexit_sleep_ms=0"}, env...) // else each process of a build with the race detector sleeps a second at its end
	t.Cleanup(func() { // its runs are over by now
		var err error
		for end := time.Now().Add(patience); ; {
			if err = jobs.StopJobs(context.Background(), w.jobs, nil, contract.JobStopperOwner, 0); err == nil || time.Now().After(end) {
				break
			}
		}
		if err != nil {
			t.Errorf("jobs that do not end: %v", err)
		}
		for _, s := range w.all {
			s.code()
		}
	})
	w.run = w.newRun("c1", 0)
	return w
}

const keepsShort = jobTest + "MIN_MS=0" // the folder of a short command stays

func (w *world) newRun(conversation string, limitMs int64) *jobs.Run {
	w.t.Helper()
	run, err := jobs.NewRun(filepath.Join(filepath.Dir(w.home), "runs"), false, contract.JobRunRecord{
		RunID: contract.NewID(contract.IDPrefixRun, time.Now()), SessionID: &conversation, ConversationID: &conversation,
		Agent: "claude", Jobs: w.jobs, Cwd: w.work, Space: w.work, LimitMs: limitMs, StartedAt: time.Now().UnixMilli()})
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { run.Close() })
	w.sayTo(run, contract.JobWordReply)
	return run
}

func (w *world) sayTo(run *jobs.Run, word contract.JobWord) {
	w.t.Helper()
	if err := run.Say(word); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) say(word contract.JobWord) { w.t.Helper(); w.sayTo(w.run, word) }

// line is what the agent gives its shell for a command (testdata/claude-lines.json has recorded ones).
func (w *world) line(command string) string {
	return "source " + w.home + "/.claude/shell-snapshots/snapshot-bash-1790000000000-abc123.sh 2>/dev/null || true && " +
		`{ \builtin shopt -u extglob; } >/dev/null 2>&1 || true && eval ` + quote(command) +
		" < /dev/null && pwd -P >| " + filepath.Dir(w.home) + "/claude-b6d3-cwd"
}

// started is a command that the agent has started.
type started struct {
	*world
	cmd  *exec.Cmd
	id   string // the agent's own
	file string
	done chan struct{}
}

// begin starts a line as the agent does: through its shell and lunafold-sh, in a session of its own, output and errors into one
// file.
func (w *world) begin(line string, change ...func(*exec.Cmd)) *started {
	w.t.Helper()
	s := &started{world: w, done: make(chan struct{})}
	w.mu.Lock()
	s.id = fmt.Sprintf("b%04d", len(w.all))
	w.all = append(w.all, s)
	w.mu.Unlock()
	s.file = filepath.Join(w.tasks, s.id+".output")
	out, err := os.OpenFile(s.file, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		w.t.Fatal(err)
	}
	defer out.Close()
	s.cmd = exec.Command("/bin/bash", "-c", quote(w.sh)+" "+quote(line))
	s.cmd.Stdout, s.cmd.Stderr, s.cmd.Dir = out, out, w.work
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Credential: w.as}
	s.cmd.Env = slices.Clone(w.env)
	if w.run != nil {
		s.cmd.Env = append(s.cmd.Env, contract.JobRunEnv+"="+w.run.File())
	}
	if w.as != nil {
		if err := os.Chown(s.file, int(w.as.Uid), int(w.as.Gid)); err != nil {
			w.t.Fatal(err)
		}
	}
	for _, c := range change {
		c(s.cmd)
	}
	err = s.cmd.Start()
	go func() {
		_ = s.cmd.Wait()
		close(s.done)
	}()
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (w *world) start(command string, change ...func(*exec.Cmd)) *started {
	w.t.Helper()
	return w.begin(w.line(command), change...)
}

// patience is for a busy computer: whatever a test waits for comes much sooner.
const patience = time.Minute

// code waits for the end of what the agent started: the exit code, 128 + n after signal n.
func (s *started) code() int {
	s.t.Helper()
	select {
	case <-s.done:
	case <-time.After(patience):
		s.t.Fatalf("%s still runs, output:\n%s", s.id, s.output())
	}
	if ws := s.cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return s.cmd.ProcessState.ExitCode()
}

func (s *started) over() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *started) output() string {
	b, err := os.ReadFile(s.file)
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

// signal goes to the group of the command, as the agent sends it. Nothing happens to one that has ended: macOS says EPERM for it
// as long as nobody has waited for it.
func (s *started) signal(n syscall.Signal) {
	if err := syscall.Kill(-s.cmd.Process.Pid, n); err != nil && err != syscall.ESRCH && err != syscall.EPERM {
		s.t.Fatal(err)
	}
}

// eventually waits until a thing is so.
func eventually(t testing.TB, what string, so func() bool) {
	t.Helper()
	for end := time.Now().Add(patience); !so(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within %v: %s", patience, what)
		}
	}
}

// looks are the jobs of the world as anybody sees them, the newest first.
func (w *world) looks() (looks []contract.Job) {
	w.t.Helper()
	ids, err := jobs.All(w.jobs)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, id := range ids {
		if f, err := jobs.Open(w.jobs, id); err == nil {
			if l, err := f.Look(); err == nil {
				looks = append(looks, l)
			}
			f.Close()
		}
	}
	return looks
}

// job is the job of a command that the agent started; ok is false while there is none.
func (s *started) job() (l contract.Job, ok bool) {
	s.t.Helper()
	looks := s.looks()
	i := slices.IndexFunc(looks, func(l contract.Job) bool { return l.AgentTaskID == s.id })
	if i < 0 {
		return l, false
	}
	return looks[i], true
}

// running waits until the command writes, and gives its job.
func (s *started) running() contract.Job {
	s.t.Helper()
	eventually(s.t, "output of "+s.id, func() bool { return s.output() != "" })
	l, ok := s.job()
	if !ok || l.State != contract.JobRunning {
		s.t.Fatalf("%s is no running job: %+v, output:\n%s", s.id, l, s.output())
	}
	return l
}

// end waits for the end of the job.
func (s *started) end() contract.Job {
	s.t.Helper()
	var l contract.Job
	eventually(s.t, "the end of the job of "+s.id, func() bool {
		var ok bool
		l, ok = s.job()
		return ok && l.State != contract.JobRunning
	})
	return l
}

func (w *world) open(id string) *jobs.Folder {
	w.t.Helper()
	f, err := jobs.Open(w.jobs, id)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(f.Close)
	return f
}

// keeper is the process that keeps a job.
func (w *world) keeper(id string) int {
	w.t.Helper()
	pid, held, err := w.open(id).Keeper()
	if err != nil || !held || pid <= 0 {
		w.t.Fatalf("%s has no keeper: %d %v %v", id, pid, held, err)
	}
	return pid
}

// leaves makes the reader go while its command goes on, as a closed agent does.
func (s *started) leaves(run *jobs.Run) {
	s.t.Helper()
	s.sayTo(run, contract.JobWordLeave)
	s.signal(syscall.SIGTERM)
	s.code()
	s.sayTo(run, contract.JobWordRest)
	s.sayTo(run, contract.JobWordReply)
}

func alive(pid int) bool { return syscall.Kill(pid, 0) != syscall.ESRCH }

// numbers are those that a command has written, one a line.
func (s *started) numbers(n int) []int {
	s.t.Helper()
	var all []int
	eventually(s.t, fmt.Sprintf("%d numbers from %s", n, s.id), func() bool {
		all = nil
		for _, f := range strings.Fields(s.output()) {
			v, err := strconv.Atoi(f)
			if err != nil {
				s.t.Fatalf("%s wrote %q", s.id, s.output())
			}
			all = append(all, v)
		}
		return len(all) >= n && strings.HasSuffix(s.output(), "\n")
	})
	return all
}

const ticks = "while :; do echo tick; sleep 0.1; done"

// tree is a process and everything below it.
func tree(pid int) []int {
	all := []int{pid}
	pids := everybody()
	for i := 0; i < len(all); i++ {
		for _, p := range pids {
			if parent(p) == all[i] {
				all = append(all, p)
			}
		}
	}
	return all
}

// read is the whole output of a job.
func (w *world) read(id string) string {
	w.t.Helper()
	out, err := w.open(id).Output()
	if err != nil {
		w.t.Fatal(err)
	}
	defer out.Close()
	b, err := io.ReadAll(out)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(b)
}

// empty waits until nothing is left in the folder of the jobs.
func (w *world) empty() {
	w.t.Helper()
	var left []string
	eventually(w.t, "an empty jobs folder", func() bool {
		left = nil
		for _, dir := range []string{w.jobs, filepath.Join(w.jobs, "open")} {
			entries, err := os.ReadDir(dir)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				w.t.Fatal(err)
			}
			for _, e := range entries {
				if e.Name() != "open" {
					left = append(left, e.Name())
				}
			}
		}
		return len(left) == 0
	})
}

// keeperSays is what a keeper says to its reader, line by line, of a command that this shell would run. It can say nothing before
// first is over; keeper is the process, 0 while there is none.
func (w *world) keeperSays(shell string, as *syscall.Credential, first func(keeper func() int)) (lines []string) {
	w.t.Helper()
	rec := contract.JobRecord{V: 1, JobID: contract.NewID(contract.IDPrefixJob, time.Now()), Command: "true", Line: "true", Shell: shell,
		Cwd: "/", StartedAt: time.Now().UnixMilli()}
	reader, err := jobs.Create(w.jobs, rec)
	if err != nil {
		w.t.Fatal(err)
	}
	defer reader.Close()
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	hears, says := os.NewFile(uintptr(pair[0]), "keeper"), os.NewFile(uintptr(pair[1]), "reader")
	defer hears.Close()
	const full = "nobody has read yet\n" // its end of the connection takes no more
	if err := syscall.SetNonblock(pair[1], true); err != nil {
		w.t.Fatal(err)
	}
	for err == nil {
		_, err = syscall.Write(pair[1], []byte(full))
	}
	if err := errors.Join(syscall.SetNonblock(pair[1], false), w.give(filepath.Dir(w.jobs), as)); err != nil {
		w.t.Fatal(err)
	}
	c := exec.Command(w.sh, keepCall, w.jobs, rec.JobID, machineArg)
	c.Env, c.ExtraFiles, c.SysProcAttr = w.env, []*os.File{says}, &syscall.SysProcAttr{Setsid: true, Credential: as}
	if err := c.Start(); err != nil {
		w.t.Fatal(err)
	}
	says.Close()
	first(func() int {
		if f, err := jobs.Open(w.jobs, rec.JobID); err == nil {
			defer f.Close()
			pid, _, _ := f.Keeper()
			return pid
		}
		return 0
	})
	all, err := io.ReadAll(hears)
	_ = c.Wait()
	if err != nil {
		w.t.Fatal(err)
	}
	text := strings.ReplaceAll(string(all), full, "")
	if i := strings.Index(text, ready); i >= 0 {
		text = text[i:] // behind what is left of a line that only half went in
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// give gives a folder and all that is in it to another user.
func (w *world) give(dir string, to *syscall.Credential) error {
	if to == nil {
		return nil
	}
	return filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		return errors.Join(err, os.Lchown(path, int(to.Uid), int(to.Gid)))
	})
}

func (w *world) look(id string) (contract.Job, error) {
	f, err := jobs.Open(w.jobs, id)
	if err != nil {
		return contract.Job{}, err
	}
	defer f.Close()
	return f.Look()
}

// atOnce calls do with 0 to n-1, so many at a time.
func atOnce(n, many int, do func(int)) {
	var all sync.WaitGroup
	places := make(chan bool, many)
	for i := range n {
		places <- true
		all.Go(func() {
			defer func() { <-places }()
			do(i)
		})
	}
	all.Wait()
}

// closed takes the right to write away from a folder until the end of the test.
func closed(t *testing.T, dir string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}
