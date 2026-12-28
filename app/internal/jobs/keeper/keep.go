//go:build !windows

package keeper

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// What the keeper and its reader say to each other over the one connection between them, a line each. Behind ready the keeper
// says the command's exit code.
const (
	ready      = "ready"     // the job has its lock and its place, and the command comes next
	began      = Began       // behind ready, only for a job of __start: the command runs
	stopped    = "stopped"   // in the place of ready: somebody ended the job before it began, and nothing runs
	notStarted = NotStarted  // behind ready: the system refused to start the command, and nothing runs. The next line says why
	passedOn   = "passed on" // the reader: the agent has the end, and all of the output
	heldBack   = "held back" // the reader: the agent gets the end later, or not all of the output (jobs.md §3 step 5)
)

const readerFd = 3 // that connection, in the helper and in the keeper

// launch starts the keeper in a session of its own and leaves at once. From then on the keeper is nobody's child, and no
// agent that ends its commands finds it below itself.
func launch(args []string) int {
	open, _ := os.ReadDir("/dev/fd")
	for _, e := range open { // what the agent left open must not live on in the keeper
		if fd, err := strconv.Atoi(e.Name()); err == nil && fd > readerFd {
			unix.CloseOnExec(fd)
		}
	}
	keeper, err := self(append([]string{keepCall}, args...)...)
	if err != nil {
		return failed(err)
	}
	keeper.ExtraFiles = []*os.File{os.NewFile(readerFd, "reader")}
	return failed(keeper.Start())
}

// self is this program once more, in a session of its own and with neither input nor output.
func self(args ...string) (*exec.Cmd, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return &exec.Cmd{Path: path, Args: append([]string{contract.JobShellName}, args...),
		SysProcAttr: &syscall.SysProcAttr{Setsid: true}}, nil
}

// child is a process below the keeper that has ended.
type child struct {
	pid    int
	status unix.WaitStatus
}

// code is the exit code as a shell gives it: 128 + n after signal n.
func (c *child) code() int64 {
	if c.status.Signaled() {
		return 128 + int64(c.status.Signal())
	}
	return int64(c.status.ExitStatus())
}

// keeper owns one command (jobs.md §4).
type keeper struct {
	job      *jobs.Folder
	folder   string
	out      bounded
	reader   *os.File
	said     chan string    // what the reader says, "" once it is gone
	signals  chan os.Signal // jobs.StopSignals
	oomKills int            // of the container, when the job began

	sid      int               // the command's process, which leads the session that the job is
	began    time.Time         // the command
	main     *child            // the command itself has ended
	mainAt   time.Time         // when
	noted    contract.JobMain  // what main.json says
	looks    int               // how often the keeper has looked since then for what still runs
	behind   map[int]bool      // what the command left in its session, at the last look: it keeps the job going
	behindAt time.Time         // when something of that ran last
	failed   *child            // the first of those that failed, where the system tells it
	stop     *contract.JobStop // somebody ends the job
	asked    time.Time         // since when
	passed   bool              // the command was asked to end
	kill     <-chan time.Time  // the time that it has for that is over

	workAt    time.Time // when the job is looked at for work again
	countedAt time.Time // since when the next two count
	bytes     int64
	cpu       time.Duration
}

// keep is the keeper. Nobody reads its exit code or its errors but a person who starts it by hand.
func keep(dir, id string, onMachine, begins bool) int {
	dir = hide(dir)
	renameSelf("job-keeper")
	k := &keeper{folder: filepath.Join(dir, id), reader: os.NewFile(readerFd, "reader"), said: make(chan string, 3),
		signals: make(chan os.Signal, 8)}
	for s := range jobs.StopSignals {
		signal.Notify(k.signals, s)
	}
	catch(make(chan os.Signal, 1)) // and drop: what a program ignores, everything that it starts ignores too
	unix.CloseOnExec(readerFd)
	private()
	err := threads()
	if err != nil {
		return failed(err)
	}
	if k.job, err = jobs.OpenNew(dir, id); err != nil {
		return failed(err)
	}
	l, err := k.job.Look() // before Hold: from then on a look would give the lock away
	if err != nil {
		return failed(err)
	}
	if k.out.f, err = k.job.AppendOutput(); err != nil {
		return failed(err)
	}
	if err := k.job.Hold(); err != nil {
		return failed(err)
	}
	if len(k.signals) > 0 {
		_ = k.job.Remove()
		return failed(k.say(stopped))
	}
	if k.say(ready) != nil { // nobody is there to hear it
		return failed(k.job.Remove())
	}
	if err := k.start(l.JobRecord, onMachine); err != nil {
		if errors.Is(err, unix.EAGAIN) {
			err = errors.New("this machine has reached its limit of programs for one user")
		}
		_ = k.job.Remove()
		_ = k.say(notStarted + "\n" + strings.ReplaceAll(err.Error(), "\n", " "))
		return failed(err)
	}
	if begins {
		_ = k.say(began)
	}
	go func() {
		for lines := bufio.NewScanner(k.reader); lines.Scan(); {
			k.said <- lines.Text()
		}
		k.said <- ""
	}()
	k.watch()
	return failed(k.finish())
}

func (k *keeper) say(line string) error {
	_, err := fmt.Fprintln(k.reader, line)
	return err
}

// start starts the command as the agent would have done it, but for its place in a session of its own.
func (k *keeper) start(rec contract.JobRecord, onMachine bool) error {
	argv := shellArgs(rec.Shell, rec.Line)
	c := exec.Command(argv[0], argv[1:]...)
	c.Dir, c.Stdout, c.Stderr = rec.Cwd, k.out.f, k.out.f
	c.Env = append(os.Environ(), contract.JobEnv+"="+k.folder)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	k.oomKills = oomKills()
	if err := startLower(c, onMachine); err != nil {
		return err
	}
	k.sid = c.Process.Pid
	k.began = time.Now()
	k.countedAt = k.began
	k.workAt = k.began.Add(time.Duration(workedMs) * time.Millisecond)
	return nil
}

// reap gives every child that has ended until there is none: the command and, where the keeper takes orphans over, what it
// left behind.
func reap(ended chan<- child) {
	defer close(ended)
	for {
		var c child
		var err error
		if c.pid, err = unix.Wait4(-1, &c.status, 0, nil); err == nil {
			ended <- c
		} else if err != unix.EINTR {
			return
		}
	}
}

// How often the keeper looks at the output while it grows, and at what is just ending; and at both when nothing happens.
const (
	oftenest = 100 * time.Millisecond
	soon     = 50 * time.Millisecond
	rarest   = time.Second
)

// watch returns when nothing of the job runs any more.
func (k *keeper) watch() {
	ended := make(chan child, 16)
	go reap(ended)
	output, outputIn := time.NewTimer(oftenest), oftenest
	look, lookIn := time.NewTimer(rarest), soon // for what still runs; it counts once the command itself has ended
	lookNow := func() {
		look.Reset(0)
		lookIn = soon
	}
	for {
		select {
		case c, ok := <-ended:
			switch {
			case !ok: // on a Mac at once, since what the command leaves behind goes to process 1 there
				if ended = nil; len(k.behind) == 0 {
					continue
				}
			case c.pid == k.sid:
				// A machine that goes down signals the command and this keeper in one moment. What this one was told comes to the disk
				// before the end does: when it is killed between the two, the command seems to have ended by itself.
				if len(k.signals) > 0 {
					k.stopNow(jobs.StopSignals[<-k.signals])
				}
				k.mainEnded(&c)
			case k.behind[c.pid]:
				k.behindAt = time.Now()
				if k.failed == nil && c.code() != 0 {
					k.failed = &c
				}
			default:
				continue
			}
			lookNow()
		case <-look.C:
			if k.main == nil {
				continue
			}
			if k.over() {
				return
			}
			k.noteMain(k.ranOn())
			look.Reset(lookIn)
			lookIn = min(2*lookIn, rarest)
		case <-output.C:
			if outputIn = min(2*outputIn, rarest); k.out.keep() {
				outputIn = oftenest
			}
			k.noteWork()
			output.Reset(outputIn)
			if !k.job.Guard() && !k.passed { // the command has taken the job's folder away
				k.noteStop(contract.JobStopperAgent)
				k.passOn()
				lookNow()
			}
		case s := <-k.signals:
			k.stopNow(jobs.StopSignals[s])
			lookNow()
		case <-k.kill:
			if k.passed {
				k.killAll()
				k.kill = time.After(rarest) // again, until nothing is left
			} else {
				k.passOn()
				k.kill = time.After(grace(k.stop))
			}
			lookNow()
		}
	}
}

// over reports whether nothing of the job runs any more. A program that is just ending is still there for a moment, so what
// is there at the first look is left behind only when it is there at the second.
func (k *keeper) over() bool {
	session, below := processes(k.sid)
	if len(session) == 0 && (k.stop == nil || len(below) == 0) {
		return true
	}
	if k.looks++; k.looks > 1 && len(session) > 0 {
		k.behind, k.behindAt = map[int]bool{}, time.Now()
		for _, pid := range session {
			k.behind[pid] = true
		}
	}
	return false
}

// mainEnded notes that the command itself has ended and then tells the reader. In the other order the same command, sent again
// at once, meets a job that seems to run.
func (k *keeper) mainEnded(c *child) {
	k.main, k.mainAt = c, time.Now()
	k.noteMain(false)
	_ = k.say(strconv.FormatInt(c.code(), 10))
}

// ranOn reports whether something that the command left behind has run on for so long that the job's end is one of its own.
func (k *keeper) ranOn() bool {
	return k.behindAt.Sub(k.mainAt) >= time.Duration(minMs)*time.Millisecond
}

// noteMain writes main.json when it does not say this yet. It is tried again at each look, since the disk can be full.
func (k *keeper) noteMain(behind bool) {
	now := contract.JobMain{V: 1, ExitCode: k.main.code(), EndedAt: k.mainAt.UnixMilli(), Behind: behind}
	if now != k.noted && k.job.MainEnded(now) == nil {
		k.noted = now
	}
}

// grace is the time that a job has between SIGTERM and SIGKILL. A job can write its own stop.json, so it is never more than
// what Lunafold itself gives.
func grace(s *contract.JobStop) time.Duration {
	return time.Duration(min(max(s.GraceMs, 0), contract.MachineJobsStopS*1000)) * time.Millisecond
}

// hear gives who ends the job with a signal: of several within this time the one whose word counts most (jobs.Outranks), and
// at once one that counts as much as enough. by is who has done it already.
func (k *keeper) hear(by, enough contract.JobStopper, within time.Duration) contract.JobStopper {
	for end := time.Now().Add(within); jobs.Outranks(enough, by) && (len(k.signals) > 0 || time.Now().Before(end)); {
		select {
		case s := <-k.signals:
			if who := jobs.StopSignals[s]; jobs.Outranks(who, by) {
				by = who
			}
		case <-time.After(time.Until(end)):
		}
	}
	return by
}

// noteStop writes down who ends the job, the first one or one whose word counts more. A machine that goes down ends its
// agent's readers in the same moment, and they pass that on as the agent's Stop. One that goes down later changes nothing in
// what the agent has ended.
func (k *keeper) noteStop(by contract.JobStopper) {
	switch {
	case k.stop == nil:
		k.stop, k.asked = &contract.JobStop{By: by, GraceMs: contract.JobStopGraceMs}, time.Now()
		if s := k.job.StopAsked(); s != nil {
			k.stop.GraceMs = s.GraceMs
		}
		k.kill = time.After(grace(k.stop))
	case !jobs.Outranks(by, k.stop.By):
		return
	case by == contract.JobStopperMachine && time.Since(k.asked) > contract.JobSignalWaitMs*time.Millisecond:
		return
	default:
		k.stop.By = by
	}
	_ = k.job.NoteStop(by, grace(k.stop))
}

// stopNow carries a signal out. Whoever ends a job through its folder has written it down before. A machine that goes down has
// not, but it signals every program itself: one that saves its work at the first SIGTERM may give up at a second, so then the
// command gets none from here before its time is over, unless the keeper is signalled once more.
func (k *keeper) stopNow(by contract.JobStopper) {
	by = k.hear(by, contract.JobStopperOwner, soon)
	pass := k.stop != nil && by != contract.JobStopperAgent
	if k.stop == nil {
		s := k.job.StopAsked()
		pass = by != contract.JobStopperMachine || s != nil && s.By == by
	}
	k.noteStop(by)
	if pass {
		k.passOn()
	}
}

// passOn asks everything that runs below the keeper to end, once: the command's own group in one call, since a shell whose
// program ends first would go on to its next one.
func (k *keeper) passOn() {
	if k.passed {
		return
	}
	k.passed = true
	session, below := processes(k.sid)
	_ = unix.Kill(-k.sid, unix.SIGTERM)
	for _, pid := range append(session, below...) {
		if group, err := unix.Getpgid(pid); err == nil && group != k.sid {
			_ = unix.Kill(pid, unix.SIGTERM)
		}
	}
}

// killAll ends what is left. Everything is stopped first, until no new process shows up: a program that starts others all the
// time would be faster than its end.
func (k *keeper) killAll() {
	seen := map[int]bool{}
	for fresh, tries := true, 0; fresh && tries < 100; tries++ {
		fresh = false
		session, below := processes(k.sid)
		for _, pid := range append(session, below...) {
			if !seen[pid] {
				seen[pid], fresh = true, true
				_ = unix.Kill(pid, unix.SIGSTOP)
			}
		}
	}
	for pid := range seen {
		_ = unix.Kill(pid, unix.SIGKILL)
	}
}

// noteWork notes, at most once per workedMs, that the job works: it wrote something, or it used processor time (jobs.md §5).
func (k *keeper) noteWork() {
	now := time.Now()
	if now.Before(k.workAt) {
		return
	}
	k.workAt = now.Add(time.Duration(workedMs) * time.Millisecond)
	session, _ := processes(k.sid)
	cpu := cpuTime(session)
	works := k.out.size != k.bytes || cpu-k.cpu >= contract.JobWorkCpuMs*time.Millisecond
	if works {
		_ = k.job.Worked()
	}
	// A little processor time adds up until jobQuietMs is over. The sum gets smaller when a process takes its own along.
	if works || cpu < k.cpu || now.Sub(k.countedAt) >= contract.JobQuietMs*time.Millisecond {
		k.countedAt, k.bytes, k.cpu = now, k.out.size, cpu
	}
}

// finish writes the end, or takes the folder of a short command away whose reader has passed everything on.
func (k *keeper) finish() error {
	_, below := processes(k.sid)
	short := k.mainAt.Sub(k.began) < time.Duration(minMs)*time.Millisecond
	if short && len(k.behind) == 0 && len(below) == 0 && k.passedOn() {
		return k.job.Remove()
	}
	last, endedAt, ranOn := k.main, k.mainAt, k.ranOn()
	if len(k.behind) > 0 {
		endedAt = time.Now()
	}
	// The command's own failure counts, whatever its helpers say behind it. Else what ran on is the job, such as a training
	// with an & behind it.
	if ranOn && last.code() == 0 && (k.failed != nil || !tellsAll) {
		last = k.failed
	}
	k.lastSignal()
	k.out.keep()
	end := contract.JobEnd{EndedAt: endedAt.UnixMilli(), Left: names(below)}
	if last != nil {
		code := last.code()
		end.ExitCode = &code
		if last.status.Signaled() {
			n := int64(last.status.Signal())
			end.Signal = &n
		}
		end.OutOfMemory = k.stop == nil && code != 0 && oomKills() > k.oomKills
	}
	if k.stop != nil {
		end.StoppedBy = k.stop.By
	}
	for { // on a full disk it goes on, with its lock: else the job would be lost for ever, although it is known how it ended
		k.noteMain(ranOn)
		err := k.job.Finish(end)
		if err == nil || errors.Is(err, fs.ErrNotExist) || end.StoppedBy == contract.JobStopperMachine {
			return err // somebody took the folder away, or the machine goes down and waits for this keeper
		}
		select {
		case <-k.signals:
			return k.job.Finish(end)
		case <-time.After(rarest):
		}
	}
}

// passedOn waits for the reader to say whether the agent has the end and the output. One that cannot say it holds up nobody
// for longer than a short command takes. Whoever asks for the end now asks too late: it had come by itself. But the machine
// signals the command as well as its keeper.
func (k *keeper) passedOn() bool {
	for over := time.After(time.Duration(minMs) * time.Millisecond); ; {
		select {
		case line := <-k.said:
			return line == passedOn
		case s := <-k.signals:
			if by := jobs.StopSignals[s]; by == contract.JobStopperMachine {
				k.noteStop(by)
				return false
			}
		case <-over:
			return false
		}
	}
}

// lastSignal finds out whether the machine has ended the job. One that goes down signals every program at the same moment, and
// the command can be the first to go: with any exit code, since it may have saved its work, or a shell went on behind a
// program that was gone. So nothing is written down before the keeper's own signal had its time to come.
func (k *keeper) lastSignal() {
	wait := contract.JobSignalWaitMs * time.Millisecond
	if k.stop != nil {
		if k.stop.By != contract.JobStopperAgent {
			return
		}
		wait -= time.Since(k.asked)
	}
	if by := k.hear("", contract.JobStopperMachine, wait); by == contract.JobStopperMachine {
		k.noteStop(by)
	}
}
