package keeper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// This test's own program is lunafold-sh under that name, and with programArg the daemon, or a command of a job.
const (
	programArg = "__program"
	jobTest    = "JOBTEST_"                 // variables that change the keeper's numbers
	noWait     = "GORACE=atexit_sleep_ms=0" // else each process of a build with the race detector sleeps a second at its end
	patience   = 30 * time.Second
)

func TestMain(m *testing.M) {
	switch {
	case filepath.Base(os.Args[0]) == contract.JobShellName:
		for name, to := range map[string]*int64{"MIN_MS": &minMs, "WORKED_MS": &workedMs, "QUIET_MS": &quietMs} {
			if n, err := strconv.ParseInt(os.Getenv(jobTest+name), 10, 64); err == nil {
				*to = n
			}
		}
		code := Main(os.Args[1:])
		if file := os.Getenv(jobTest + "LEVEL"); file != "" && os.Args[1] == keepCall {
			put(file, level())
		}
		os.Exit(code)
	case len(os.Args) > 2 && os.Args[1] == programArg:
		os.Exit(programs[os.Args[2]](os.Args[3:]))
	}
	os.Exit(m.Run())
}

// level is where Windows has this process at a sign-out: it ends the highest first.
func level() string {
	var level, flags uint32
	err := windows.GetProcessShutdownParameters(&level, &flags)
	return fmt.Sprintf("%#x %v", level, err)
}

var programs map[string]func(args []string) int

func init() {
	pid := func() { fmt.Println("pid", os.Getpid()) }
	child := func(name string, args ...string) *exec.Cmd {
		c := exec.Command(os.Args[0], append([]string{programArg, name}, args...)...)
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Start(); err != nil {
			panic(err)
		}
		return c
	}
	programs = map[string]func([]string) int{
		// daemon starts the job of a file once that is there, says how that went, and stays.
		"daemon": func(args []string) int {
			var s start
			for ; ; time.Sleep(20 * time.Millisecond) {
				if b, err := os.ReadFile(args[0]); err == nil {
					if err := json.Unmarshal(b, &s); err != nil {
						panic(err)
					}
					break
				}
			}
			var out bytes.Buffer
			sh := s.sh()
			sh.Stdout = &out
			err := sh.Run()
			put(args[1], fmt.Sprintf("%s|%d|%v|%s", strings.TrimSpace(out.String()), os.Getpid(), err, around()))
			time.Sleep(time.Hour)
			return 0
		},
		"tick": func([]string) int {
			for pid(); ; time.Sleep(50 * time.Millisecond) {
				fmt.Println("tick")
			}
		},
		// works and is quiet then, as a build server that stays for the next build.
		"quiet": func([]string) int {
			pid()
			for range 40 {
				fmt.Println("tick")
				time.Sleep(50 * time.Millisecond)
			}
			time.Sleep(time.Hour)
			return 0
		},
		"exit": func(args []string) int {
			code, err := strconv.ParseUint(args[0], 10, 32)
			if err != nil {
				panic(err)
			}
			os.Exit(int(code))
			return 0
		},
		// save saves its work at the first Ctrl+C and gives up at a second.
		"save": func(args []string) int {
			hears := make(chan os.Signal, 4)
			signal.Notify(hears, os.Interrupt)
			pid()
			fmt.Println("ready")
			<-hears
			select {
			case <-hears:
				return 4
			case <-time.After(1500 * time.Millisecond): // longer than the keeper needs for its next look
			}
			put(args[0], "saved")
			return 3
		},
		"level": func([]string) int { fmt.Print(level()); return 0 },
		"stubborn": func([]string) int {
			hears := make(chan os.Signal, 4)
			signal.Notify(hears, os.Interrupt)
			pid()
			fmt.Println("ready")
			for range hears {
			}
			return 0
		},
		"parent": func([]string) int { // ends at Ctrl+C, and its child does not
			pid()
			_ = child("stubborn").Wait()
			return 0
		},
		"flood": func(args []string) int {
			line := bytes.Repeat([]byte("0123456789abcde\n"), 1<<16)
			for range 200 {
				if _, err := os.Stdout.Write(line); err != nil {
					put(args[0], err.Error())
					return 1
				}
			}
			fmt.Println("the end")
			return 0
		},
		// words says what it got, and where it runs unless that is HERE: a folder can have a short name too (RUNNER~1).
		"words": func(args []string) int {
			in, err := io.ReadAll(os.Stdin)
			dir, _ := os.Getwd()
			is, _ := os.Stat(dir)
			if want, _ := os.Stat(os.Getenv("HERE")); os.SameFile(is, want) {
				dir = "here"
			}
			fmt.Printf("%q %q %v %s", args, in, err, dir)
			return 0
		},
	}
}

// put writes a file that somebody else waits for.
func put(path, text string) {
	if err := errors.Join(os.WriteFile(path+".part", []byte(text), 0o600), os.Rename(path+".part", path)); err != nil {
		panic(err)
	}
}

// start is what a daemon gets.
type start struct {
	Jobs  string
	Begin Begin
}

// sh is `lunafold-sh __start` as a daemon calls it.
func (s start) sh() *exec.Cmd {
	in, err := json.Marshal(s.Begin)
	if err != nil {
		panic(err)
	}
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return &exec.Cmd{Path: self, Args: []string{contract.JobShellName, startCall, s.Jobs}, Stdin: bytes.NewReader(in),
		Env: append(os.Environ(), "ONLY_THE_DAEMON=1"), SysProcAttr: &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}}
}

// around says in which job object this process is: the innermost one, since Windows shows no other.
func around() string {
	var in int32
	ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob").Call(uintptr(windows.CurrentProcess()), 0, uintptr(unsafe.Pointer(&in)))
	if ok == 0 {
		return err.Error()
	}
	if in == 0 {
		return "in no job object"
	}
	var l windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&l)), uint32(unsafe.Sizeof(l)), nil); err != nil {
		return err.Error()
	}
	flags := l.BasicLimitInformation.LimitFlags
	return fmt.Sprintf("in a job object with the limits %#x (ends with it: %t, lets go: %t, silently: %t)", flags,
		flags&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE != 0, flags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0,
		flags&windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK != 0)
}

// pc is a Windows PC with a workspace on it.
type pc struct {
	t          *testing.T
	dir        string
	work, jobs string
	env        []string
}

func newPC(t *testing.T, env ...string) *pc {
	t.Helper()
	dir := t.TempDir()
	p := &pc{t: t, dir: dir, work: filepath.Join(dir, "my wörk → 1"), jobs: filepath.Join(dir, ".lunafold", "jobs")}
	p.env = append(append(os.Environ(), noWait), env...)
	if err := os.MkdirAll(p.work, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := jobs.StopJobs(context.Background(), p.jobs, nil, contract.JobStopperOwner, 0); err != nil {
			t.Errorf("jobs that do not end: %v", err)
		}
	})
	return p
}

// mine is the line that runs this test's own program as a command.
func mine(program string, args ...string) string {
	line := `"` + os.Args[0] + `" ` + programArg + " " + program
	for _, a := range args {
		line += ` "` + a + `"`
	}
	return line
}

func (p *pc) a(line string, env ...string) Begin {
	now := time.Now()
	return Begin{Env: append(slices.Clone(p.env), env...), Record: contract.JobRecord{V: 1, JobID: contract.NewID(contract.IDPrefixJob, now),
		Command: line, Line: line, Cwd: p.work, StartedAt: now.UnixMilli()}}
}

// says starts a job and gives the word of __start.
func (p *pc) says(b Begin) string {
	p.t.Helper()
	sh := start{p.jobs, b}.sh()
	var errs bytes.Buffer
	sh.Stderr = &errs
	out, err := sh.Output()
	said, why, _ := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\n")
	if (said == Began) != (err == nil) || (said == NotStarted) != (why != "") || strings.Contains(why, "\n") {
		p.t.Fatalf("it says %q and ends with %v: %s", out, err, &errs)
	}
	if errs.Len() > 0 {
		p.t.Logf("%s", &errs)
	}
	if why != "" {
		p.t.Logf("%s: %s", said, why)
	}
	return said
}

func (p *pc) begins(line string, env ...string) (id string) {
	p.t.Helper()
	b := p.a(line, env...)
	if said := p.says(b); said != Began {
		p.t.Fatalf("%s: it says %q", line, said)
	}
	return b.Record.JobID
}

func (p *pc) look(id string) (contract.Job, error) {
	f, err := jobs.Open(p.jobs, id)
	if err != nil {
		return contract.Job{}, err
	}
	defer f.Close()
	return f.Look()
}

func (p *pc) output(id string) string {
	p.t.Helper()
	b, err := os.ReadFile(filepath.Join(p.jobs, id, "out.log"))
	if err != nil {
		p.t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(patience); !is(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within %s: %s", patience, what)
		}
	}
}

func (p *pc) wrote(id, text string) {
	p.t.Helper()
	eventually(p.t, "the output has "+text, func() bool { return strings.Contains(p.output(id), text) })
}

func (p *pc) ended(id string) contract.Job {
	p.t.Helper()
	var l contract.Job
	eventually(p.t, "the end of "+id, func() bool {
		var err error
		l, err = p.look(id)
		return err == nil && l.State != contract.JobRunning
	})
	return l
}

// endsWith waits for the end by itself, with this exit code.
func (p *pc) endsWith(id string, code int64) {
	p.t.Helper()
	if l := p.ended(id); l.State != contract.JobEnded || l.End.ExitCode == nil || *l.End.ExitCode != code || l.End.Signal != nil {
		b, _ := json.Marshal(l)
		p.t.Errorf("it is %s, want %d\n%s", b, code, p.output(id))
	}
}

// goesOn sees the command write twice more.
func (p *pc) goesOn(id string) {
	p.t.Helper()
	for range 2 {
		was := int64(-1)
		eventually(p.t, id+" goes on", func() bool {
			l, err := p.look(id)
			if err != nil || l.State != contract.JobRunning {
				p.t.Fatalf("it does not run: %+v, %v", l, err)
			}
			if was < 0 {
				was = l.Bytes
			}
			return l.Bytes > was
		})
	}
}

// pids are the programs that said their number.
func (p *pc) pids(id string) (pids []int) {
	p.t.Helper()
	for _, line := range strings.Split(p.output(id), "\n") {
		if n, ok := strings.CutPrefix(line, "pid "); ok {
			pid, err := strconv.Atoi(n)
			if err != nil {
				p.t.Fatal(err)
			}
			pids = append(pids, pid)
		}
	}
	return pids
}

func gone(t *testing.T, pids ...int) {
	t.Helper()
	eventually(t, fmt.Sprintf("the end of %v", pids), func() bool { return !slices.ContainsFunc(pids, proc.Alive) })
}

func (p *pc) stop(id string, grace time.Duration) contract.Job {
	p.t.Helper()
	if err := jobs.StopJobs(p.t.Context(), p.jobs, []string{id}, contract.JobStopperOwner, grace); err != nil {
		p.t.Fatal(err)
	}
	l, err := p.look(id)
	if err != nil || l.State != contract.JobStopped || l.End.StoppedBy != contract.JobStopperOwner {
		p.t.Fatalf("%+v, %v", l, err)
	}
	return l
}

// ---------------------------------------------------------------------------------------------
// What a job outlives
// ---------------------------------------------------------------------------------------------

// daemonOf is a daemon of the PC. It starts its job once go is called, and go gives the job when it began.
func (p *pc) daemonOf(name string) (args []string, begin func() (id string, daemon int)) {
	in, out := filepath.Join(p.dir, name+"-in"), filepath.Join(p.dir, name+"-out")
	return []string{programArg, "daemon", in, out}, func() (string, int) {
		p.t.Helper()
		b := p.a(mine("tick"))
		text, err := json.Marshal(start{p.jobs, b})
		if err != nil {
			p.t.Fatal(err)
		}
		put(in, string(text))
		var said []byte
		eventually(p.t, "the daemon's word", func() bool { said, err = os.ReadFile(out); return err == nil })
		parts := strings.SplitN(string(said), "|", 4)
		pid, err := strconv.Atoi(parts[1])
		if parts[0] != Began || err != nil {
			p.t.Fatalf("it says %s", said)
		}
		p.t.Logf("STATUS a daemon (%s) is %s", name, parts[3])
		p.goesOn(b.Record.JobID)
		return b.Record.JobID, pid
	}
}

func jobObject(t *testing.T, limits uint32) windows.Handle {
	t.Helper()
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	l := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: limits}}
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&l)), uint32(unsafe.Sizeof(l))); err != nil {
		t.Fatal(err)
	}
	return h
}

// D-1140: a job goes on when the program that started it ends, in each way in which a daemon can.
func TestWindowsAJobOutlivesItsDaemon(t *testing.T) {
	in := func(t *testing.T, p *pc, name string, job windows.Handle) (*exec.Cmd, string) {
		args, begin := p.daemonOf(name)
		daemon := exec.Command(os.Args[0], args...)
		daemon.Env = p.env
		if err := daemon.Start(); err != nil {
			t.Fatal(err)
		}
		if job != 0 {
			h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(daemon.Process.Pid))
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(h)
			if err := windows.AssignProcessToJobObject(job, h); err != nil {
				t.Fatal(err)
			}
		}
		id, _ := begin()
		return daemon, id
	}
	goesOn := func(t *testing.T, p *pc, daemon int, id string) {
		gone(t, daemon)
		p.goesOn(id)
		pids := p.pids(id)
		p.stop(id, 5*time.Second)
		gone(t, pids...)
	}
	t.Run("it is killed", func(t *testing.T) {
		p := newPC(t)
		daemon, id := in(t, p, "killed", 0)
		_ = daemon.Process.Kill()
		_ = daemon.Wait()
		goesOn(t, p, daemon.Process.Pid, id)
	})
	t.Run("its job object ends, which lets programs go", func(t *testing.T) {
		p, job := newPC(t), jobObject(t, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE|windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK)
		defer windows.CloseHandle(job)
		daemon, id := in(t, p, "way-out", job)
		if err := windows.TerminateJobObject(job, 1); err != nil {
			t.Fatal(err)
		}
		_ = daemon.Wait()
		goesOn(t, p, daemon.Process.Pid, id)
	})
	t.Run("its job object goes, which lets nobody go", func(t *testing.T) {
		p, job := newPC(t), jobObject(t, 0)
		daemon, id := in(t, p, "no-way-out", job)
		_ = daemon.Process.Kill()
		_ = daemon.Wait()
		_ = windows.CloseHandle(job)
		goesOn(t, p, daemon.Process.Pid, id)
	})
	t.Run("its console closes", func(t *testing.T) {
		p := newPC(t)
		args, begin := p.daemonOf("console")
		c, err := proc.StartConsole(append([]string{os.Args[0]}, args...), p.dir, p.env, 80, 25)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _, _ = io.Copy(io.Discard, c) }()
		closed := make(chan struct{})
		go func() { _, _ = c.Wait(); close(closed) }()
		id, _ := begin()
		_ = c.Close()
		<-closed
		goesOn(t, p, c.Pid, id)
	})
}

// Where a job object of the daemon's lets nobody go and ends everything, its jobs end too, and say so: contracts/jobs.md §8.
func TestWindowsAJobInAnEndedJobObjectIsLost(t *testing.T) {
	p, job := newPC(t), jobObject(t, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE)
	args, begin := p.daemonOf("held")
	daemon := exec.Command(os.Args[0], args...)
	daemon.Env = p.env
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(daemon.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		t.Fatal(err)
	}
	id, _ := begin()
	pids := p.pids(id)
	_ = windows.CloseHandle(job)
	_ = daemon.Wait()
	gone(t, pids...)
	if l := p.ended(id); l.State != contract.JobLost {
		t.Fatalf("it is %s", l.State)
	}
}

// D-1140: Task Scheduler starts the daemon, and the end of its task leaves the job alone. Only on a machine that is thrown
// away: it makes a scheduled task.
func TestWindowsAJobOutlivesItsTask(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_THROWAWAY") != "1" {
		t.Skip("it makes a scheduled task")
	}
	p := newPC(t)
	args, begin := p.daemonOf("task")
	started := filepath.Join(p.dir, "started")
	bat := filepath.Join(p.dir, "daemon.cmd") // a task takes 261 characters
	put(bat, "@echo off\r\nchcp 65001 >nul\r\nset "+noWait+"\r\necho 1 >\""+started+"\"\r\n\""+os.Args[0]+"\" "+args[0]+" "+args[1]+
		" \""+args[2]+"\" \""+args[3]+"\"\r\n")
	name := "LunafoldTestJob" + strconv.Itoa(os.Getpid())
	tasks := func(args ...string) error {
		out, err := exec.Command("schtasks.exe", args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("schtasks %s: %w: %s", args[0], err, out)
		}
		return nil
	}
	if err := tasks("/create", "/tn", name, "/tr", `cmd.exe /d /c "`+bat+`"`, "/sc", "once", "/st", "00:00", "/f"); err != nil {
		t.Skip("Windows refuses this user a task:", err)
	}
	defer tasks("/delete", "/tn", name, "/f")
	if err := tasks("/run", "/tn", name); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Skip("Windows took the task and did not start it: is this user signed in at the screen?")
		}
	}
	id, pid := begin()
	daemon, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer daemon.Release()
	defer daemon.Kill()
	if err := tasks("/end", "/tn", name); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	t.Logf("STATUS after the end of its task the daemon runs: %t", proc.Alive(pid))
	p.goesOn(id)
	pids := p.pids(id)
	p.stop(id, 5*time.Second)
	gone(t, pids...)
}

// D-1140: when its keeper is ended nothing of the command runs on, where nobody could stop it.
func TestWindowsAKeeperThatIsKilled(t *testing.T) {
	p := newPC(t)
	id := p.begins(mine("parent"))
	p.wrote(id, "ready")
	pids := p.pids(id)
	f, err := jobs.Open(p.jobs, id)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pid, held, err := f.Keeper()
	if err != nil || !held {
		t.Fatal(held, err)
	}
	keeper, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer keeper.Release()
	began := time.Now()
	if err := keeper.Kill(); err != nil {
		t.Fatal(err)
	}
	gone(t, append(pids, pid)...)
	took := time.Since(began)
	t.Logf("STATUS a command is gone %s after its keeper", took.Round(time.Millisecond))
	if len(pids) != 2 || took > 5*time.Second { // most often it takes milliseconds
		t.Errorf("%v are gone after %s", pids, took)
	}
	if l := p.ended(id); l.State != contract.JobLost {
		t.Errorf("it is %s", l.State)
	}
}

// ---------------------------------------------------------------------------------------------
// The command
// ---------------------------------------------------------------------------------------------

func TestWindowsManyStartsAtOnce(t *testing.T) {
	p := newPC(t)
	ids := make([]string, 20)
	var all sync.WaitGroup
	for i := range ids {
		b := p.a(fmt.Sprintf("echo job %d& exit %d", i, i))
		ids[i] = b.Record.JobID
		all.Go(func() {
			sh := start{p.jobs, b}.sh()
			if out, err := sh.Output(); err != nil || string(out) != Began+"\n" {
				t.Errorf("job %d: %q, %v", i, out, err)
			}
		})
	}
	all.Wait()
	for i, id := range ids {
		p.endsWith(id, int64(i))
		if got := p.output(id); got != fmt.Sprintf("job %d\n", i) {
			t.Errorf("job %d wrote %q", i, got)
		}
	}
	if left, err := jobs.Unended(p.jobs); err != nil || len(left) != 0 {
		t.Errorf("without an end are %v, %v", left, err)
	}
}

func TestWindowsCommands(t *testing.T) {
	long := strings.Repeat("x", 8000-len("echo "))
	for name, c := range map[string]struct {
		line, want string
		code       int64
	}{
		"nothing to do":             {"exit 0", "", 0},
		"an error":                  {"exit 1", "", 1},
		"255":                       {mine("exit", "255"), "", 255},
		"32 bits":                   {mine("exit", "3221225786"), "", 3221225786},
		"8,000 characters":          {"echo " + long, long + "\n", 0},
		"two commands":              {"echo one&& echo two", "one\ntwo\n", 0},
		"both streams":              {"(echo one& echo two>&2& echo three)", "one\ntwo\nthree\n", 0},
		"other letters":             {"echo Größe → 1", "Größe → 1\n", 0},
		"quotes, and its own input": {mine("words", "a b", `c\d`, "100%"), `["a b" "c\\d" "100%"] "" <nil> here`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPC(t)
			id := p.begins(c.line, "HERE="+p.work)
			p.endsWith(id, c.code)
			got := p.output(id)
			if name == "32 bits" { // the code of a program that Ctrl+C ended: cmd.exe can say so
				t.Logf("STATUS behind a program with the exit code %#x stands %q", c.code, got)
				got = strings.TrimSuffix(strings.TrimSpace(got), "^C")
			}
			if got != c.want {
				t.Errorf("it wrote %.300q, want %.300q", got, c.want)
			}
		})
	}
	t.Run("a program that is not there", func(t *testing.T) {
		p := newPC(t)
		id := p.begins("lunafold-no-such-program --train")
		p.endsWith(id, 1)
		if got := p.output(id); !strings.Contains(got, "lunafold-no-such-program") {
			t.Errorf("it wrote %q", got)
		}
	})
}

// The command has the environment of the start: without Lunafold's names and an agent's keys, in any letters. Python hears
// that it writes UTF-8, unless somebody has said something else.
func TestWindowsEnvironment(t *testing.T) {
	p := newPC(t)
	show := "echo %GIVEN%,%ONLY_THE_DAEMON%,%LUNAFOLD_X%,%Lunafold_y%,%ANTHROPIC_API_KEY%,%PYTHONIOENCODING%,%" + contract.JobEnv + "%"
	b := p.a(show, "GIVEN=yes = really", "LUNAFOLD_X=1", "Lunafold_y=1", "anthropic_api_key=sk")
	b.Env = slices.DeleteFunc(b.Env, func(kv string) bool { return strings.HasPrefix(strings.ToUpper(kv), "PYTHON") })
	b.First = "[a line of ours]"
	if said := p.says(b); said != Began {
		t.Fatal(said)
	}
	p.endsWith(b.Record.JobID, 0)
	want := "[a line of ours]\nyes = really,%ONLY_THE_DAEMON%,%LUNAFOLD_X%,%Lunafold_y%,%ANTHROPIC_API_KEY%,utf-8," +
		filepath.Join(p.jobs, b.Record.JobID) + "\n"
	if got := p.output(b.Record.JobID); got != want {
		t.Errorf("it wrote\n%s\nwant\n%s", got, want)
	}
	for _, own := range []string{"PythonIOEncoding=latin-1", "PYTHONUTF8=1"} {
		if env := commandEnv([]string{"A=1", own}); !slices.Equal(env, []string{"A=1", own}) {
			t.Errorf("%q", env)
		}
	}
}

// What the runtime of Go writes in a keeper, since the command's environment asks for it, is none of the keeper's words.
func TestWindowsAKeeperThatSaysMore(t *testing.T) {
	p := newPC(t)
	b := p.a("echo %GODEBUG%")
	b.Env = slices.DeleteFunc(b.Env, func(kv string) bool { return strings.HasPrefix(strings.ToUpper(kv), "GODEBUG=") })
	b.Env = append(b.Env, "GODEBUG=inittrace=1")
	if said := p.says(b); said != Began {
		t.Fatal(said)
	}
	p.endsWith(b.Record.JobID, 0)
	if got := p.output(b.Record.JobID); got != "inittrace=1\n" {
		t.Errorf("it wrote %q", got)
	}
}

func TestWindowsAStartSaysWhenNothingRuns(t *testing.T) {
	for name, change := range map[string]func(p *pc, b *Begin){
		"a folder that is gone":        func(p *pc, b *Begin) { b.Record.Cwd = filepath.Join(p.dir, "gone") },
		"a folder on another computer": func(_ *pc, b *Begin) { b.Record.Cwd = `\\localhost\C$` },
		"a shell that is not there":    func(_ *pc, b *Begin) { b.Record.Shell = `C:\nowhere\cmd.exe` },
		"an id that is none":           func(_ *pc, b *Begin) { b.Record.JobID = `..\job` },
		"two lines":                    func(_ *pc, b *Begin) { b.Record.Line += "\necho two" },
		"its folder never gets its name": func(p *pc, b *Begin) { // another one stands there, with something in it
			if err := os.MkdirAll(filepath.Join(p.jobs, b.Record.JobID, "x"), 0o700); err != nil {
				p.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPC(t)
			ran := filepath.Join(p.dir, "ran")
			b := p.a(`echo 1 >"` + ran + `"`)
			change(p, &b)
			if said := p.says(b); said != NotStarted {
				t.Fatalf("it says %q", said)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("the command ran")
			}
			entries, err := os.ReadDir(p.jobs)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.Name() != "open" && e.Name() != b.Record.JobID {
					t.Errorf("left is %s", e.Name())
				}
			}
			if ids, err := jobs.Unended(p.jobs); err != nil || len(ids) != 0 {
				t.Errorf("without an end are %v, %v", ids, err)
			}
		})
	}
}

// A stop that is there before the command: it never runs.
func TestWindowsAStopBeforeTheCommand(t *testing.T) {
	p := newPC(t)
	ran := filepath.Join(p.dir, "ran")
	b := p.a(`echo 1 >"` + ran + `"`)
	b.Record.Shell = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	job, err := jobs.Create(p.jobs, b.Record)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	if err := job.NoteStop(contract.JobStopperOwner, time.Second); err != nil {
		t.Fatal(err)
	}
	says, err := startKeeper(p.jobs, job.ID, os.TempDir(), p.env)
	if err != nil {
		t.Fatal(err)
	}
	if word, why := hears(says, ready); word != ready {
		t.Fatalf("no keeper: %s", why)
	}
	word, other := hears(says, began, notStarted)
	if says.Scan(); word != notStarted || says.Text() != "ended before it began" {
		t.Errorf("it says %q, %q, %q", word, says.Text(), other)
	}
	hears(says) // until it is gone
	if _, err := os.Stat(ran); err == nil {
		t.Error("the command ran")
	}
	if ids, err := jobs.All(p.jobs); err != nil || len(ids) != 0 {
		t.Errorf("left are %v, %v", ids, err)
	}
}

// 200 MB, far more than an output keeps, while somebody reads it all the time: nothing disturbs the command, the file stays
// small, and its end is there.
func TestWindowsAFloodWhileSomebodyReads(t *testing.T) {
	p := newPC(t)
	failed := filepath.Join(p.dir, "failed")
	id := p.begins(mine("flood", failed))
	var most int64
	over, read := make(chan struct{}), make(chan error, 1)
	go func() {
		buf := make([]byte, 1<<20)
		for {
			select {
			case <-over:
				read <- nil
				return
			default:
			}
			f, err := jobs.Open(p.jobs, id)
			if err != nil {
				read <- err
				return
			}
			out, err := f.Output()
			f.Close()
			if err != nil {
				read <- err
				return
			}
			st, _ := out.Stat()
			most = max(most, st.Size())
			for at := int64(0); at < st.Size(); at += int64(len(buf)) {
				_, _ = out.ReadAt(buf, at)
			}
			out.Close()
		}
	}()
	p.endsWith(id, 0)
	close(over)
	if err := <-read; err != nil {
		t.Error(err)
	}
	if text, err := os.ReadFile(failed); err == nil {
		t.Errorf("a write failed: %s", text)
	}
	st, err := os.Stat(filepath.Join(p.jobs, id, "out.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("STATUS 200 MB of output: at most %d MB on the disk, %d MB at the end", most>>20, st.Size()>>20)
	if got := p.output(id); !strings.HasSuffix(got, "\nthe end\n") && got != "the end\n" {
		t.Errorf("it ends with %q", got[max(0, len(got)-100):])
	}
}

// ---------------------------------------------------------------------------------------------
// The end
// ---------------------------------------------------------------------------------------------

// D-1142: one Ctrl+C, a time to save, then the end of all of it, and of nothing else.
func TestWindowsStop(t *testing.T) {
	for name, c := range map[string]struct {
		program string
		grace   time.Duration
		saves   bool
	}{
		"a program that saves":              {"save", 20 * time.Second, true},
		"one that does not care":            {"stubborn", time.Second, false},
		"one whose child does not care":     {"parent", time.Second, false},
		"one that nobody gives any time to": {"save", 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPC(t)
			saved := filepath.Join(p.dir, "saved")
			other := p.begins(mine("tick"))
			id := p.begins(mine(c.program, saved))
			p.wrote(id, "ready")
			pids := p.pids(id)
			began := time.Now()
			l := p.stop(id, c.grace)
			took := time.Since(began)
			gone(t, pids...)
			_, err := os.Stat(saved)
			if (err == nil) != c.saves || took < c.grace && !c.saves || took > 15*time.Second {
				t.Errorf("it saved: %t, after %s\n%s", err == nil, took, p.output(id))
			}
			t.Logf("STATUS stopped: %s, %s, exit code %d", name, took.Round(time.Millisecond), *l.End.ExitCode)
			p.goesOn(other)
		})
	}
}

// The programs that trainings and servers are written in hear it too.
func TestWindowsStopOfPythonAndNode(t *testing.T) {
	for name, c := range map[string]struct{ file, text string }{
		"python": {"train.py", `import sys, time
print("Größe → ready")
sys.stdout.flush()
try:
    while True:
        time.sleep(0.1)
except KeyboardInterrupt:
    time.sleep(1.5)
    open("saved", "w").write("saved")
    sys.exit(3)
`},
		"node": {"train.js", `process.on("SIGINT", () => setTimeout(() => { require("fs").writeFileSync("saved", "saved"); process.exit(3) }, 1500))
setInterval(() => {}, 1000)
console.log("Größe → ready")
`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := exec.LookPath(name); err != nil {
				t.Skip(err)
			}
			p := newPC(t)
			if err := os.WriteFile(filepath.Join(p.work, c.file), []byte(c.text), 0o600); err != nil {
				t.Fatal(err)
			}
			id := p.begins(name + " " + c.file)
			p.wrote(id, "Größe → ready")
			l := p.stop(id, 20*time.Second)
			if _, err := os.Stat(filepath.Join(p.work, "saved")); err != nil {
				t.Errorf("it did not save: %s", p.output(id))
			}
			t.Logf("STATUS %s stopped with exit code %d", name, *l.End.ExitCode)
		})
	}
}

// At a sign-out Windows ends the keeper before the command: then nobody writes down an end that was none.
func TestWindowsTheKeeperGoesFirst(t *testing.T) {
	p := newPC(t)
	file := filepath.Join(p.dir, "level")
	id := p.begins(mine("level"), jobTest+"LEVEL="+file)
	p.endsWith(id, 0)
	var keeper []byte
	eventually(t, "the keeper's level", func() (ok bool) {
		var err error
		keeper, err = os.ReadFile(file)
		return err == nil
	})
	if command := p.output(id); string(keeper) != "0x300 <nil>" || command != "0x280 <nil>" {
		t.Errorf("the keeper is at %s, its command at %s", keeper, command)
	}
}

// left is a keeper in this very process, whose command has just ended and left a program behind.
func left(t *testing.T) *keeper {
	t.Helper()
	p := newPC(t)
	job, err := jobs.Create(p.jobs, p.a("start stubborn").Record)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(job.Close)
	k := &keeper{job: job, lookedAt: time.Now(), passed: true} // else its Ctrl+C reached the tests too
	if k.out.f, err = job.AppendOutput(); err != nil {
		t.Fatal(err)
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if k.command, err = proc.StartKept(os.Args[0], mine("stubborn"), p.dir, p.env, null, k.out.f); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = k.command.Kill()
		gone(t, k.command.Pid)
		k.out.f.Close()
	})
	code, now := int64(0), k.now()
	k.main, k.mainAt, k.countedAt, k.workedAt, k.workAt = &code, time.Now(), now, now, now
	return k
}

// passes lets time go by for the keeper: every moment that it remembers is that much older.
func (k *keeper) passes(d time.Duration) {
	for _, at := range []*time.Time{&k.lookedAt, &k.mainAt, &k.killAt, &k.workAt, &k.countedAt, &k.workedAt} {
		*at = at.Add(-d)
	}
}

// looks has it look once a second for so many seconds, and reports whether the job was over.
func (k *keeper) looks(seconds int) bool {
	for range seconds {
		if k.passes(time.Second); k.over() {
			return true
		}
	}
	return false
}

func (k *keeper) runs() int {
	running, _, _ := k.command.Look()
	return running
}

// The clock of Windows goes on while the PC sleeps. That time is no quiet one, after which the keeper lets go of what the
// command left behind, and it is not part of what the job has for saving its work.
func TestWindowsASleepOfThePC(t *testing.T) {
	const night = 8 * time.Hour
	t.Run("while a program is quiet", func(t *testing.T) {
		quietMs = 60_000
		defer func() { quietMs = contract.JobQuietMs }()
		k := left(t)
		before := k.looks(20)
		k.passes(night)
		if before || k.looks(20) {
			t.Fatal("it was let go after 42 of its 60 seconds")
		}
		if ago := time.Since(time.UnixMilli(k.noted.EndedAt)); ago < night {
			t.Errorf("by its record the command ended %s ago", ago)
		}
		if !k.looks(60) || k.runs() != 1 {
			t.Errorf("%d programs live on after a quiet minute", k.runs())
		}
	})
	t.Run("while a program saves", func(t *testing.T) {
		k := left(t)
		if err := k.job.NoteStop(contract.JobStopperOwner, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		k.over()
		k.looks(1)
		k.passes(night)
		k.looks(1)
		time.Sleep(time.Second) // an end takes a moment
		if k.runs() != 1 {
			t.Fatal("it was ended after 3 of its 10 seconds")
		}
		k.looks(10)
		eventually(t, "its end", func() bool { return k.runs() == 0 })
	})
}

// What a command leaves behind keeps its job going for as long as it works. Then the job is over, and that program lives on.
func TestWindowsWhatACommandLeavesBehind(t *testing.T) {
	p := newPC(t, jobTest+"QUIET_MS=1500", jobTest+"WORKED_MS=200", jobTest+"MIN_MS=500")
	id := p.begins(`start /b "" ` + mine("quiet") + "& exit 5")
	p.goesOn(id)
	l := p.ended(id)
	pids := p.pids(id)
	if len(pids) != 1 {
		t.Fatalf("%v ran", pids)
	}
	left, err := os.FindProcess(pids[0])
	if err != nil {
		t.Fatalf("it ended with its job: %v", err)
	}
	defer gone(t, pids...) // the output is free then
	defer left.Release()
	defer left.Kill()
	if l.State != contract.JobEnded || *l.End.ExitCode != 5 || !slices.Equal(l.End.Left, []string{filepath.Base(os.Args[0])}) ||
		!l.Main.Behind || l.End.EndedAt-l.Main.EndedAt < 1500 {
		b, _ := json.Marshal(l)
		t.Errorf("%s", b)
	}
	time.Sleep(time.Second)
	if !proc.Alive(pids[0]) {
		t.Error("it did not live on")
	}
}
