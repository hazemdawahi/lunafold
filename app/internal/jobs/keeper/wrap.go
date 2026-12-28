//go:build !windows

package keeper

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// wrap runs one line of the agent in the agent's place for it, and returns the exit code of its command (jobs.md §3).
func wrap(line string) int {
	line = hide(line) // before anything starts that could look for it
	signals := make(chan os.Signal, 2)
	catch(signals)
	command, ok := commandOf(line)
	if !ok || command == unnamed && !noInput(os.Stdin) || insideJob() {
		return plain(line, signals)
	}
	r := &reader{signals: signals, began: time.Now()}
	rec := contract.JobRecord{V: 1, JobID: contract.NewID(contract.IDPrefixJob, r.began), Command: command, Line: line,
		Shell: shellOf(line)}
	dir, err := r.caller(&rec)
	if err != nil {
		return plain(line, signals)
	}
	ids, err := jobs.Unended(dir)
	if err != nil {
		return plain(line, signals)
	}
	if answer := again(dir, ids, rec, r.awaitStopped); answer != "" {
		fmt.Print(answer)
		return contract.JobNotStarted
	}
	select {
	case s := <-signals:
		return died(s)
	default:
	}
	if tooMany(dir, ids) {
		return plain(line, signals)
	}
	rec.StartedAt = time.Now().UnixMilli()
	switch err := r.start(dir, rec, r.run != nil && r.run.OnMachine()); {
	case errors.Is(err, errStopped):
		return died(unix.SIGTERM)
	case err != nil:
		return plain(line, signals)
	}
	return r.follow()
}

// hide takes a text out of this process's own arguments and gives a copy of it. `pkill -f <text>; <more>` would find the line in
// the command's own reader, which is no shell above it any more, and end the command with it; `pgrep -f` would always find one.
func hide(arg string) string {
	text := strings.Clone(arg)
	clear(unsafe.Slice(unsafe.StringData(arg), len(arg)))
	return text
}

// renameSelf gives this process a name of its own in the place of the program's: a person who ends a daemon that hangs with
// `pkill lunafold` must not end the jobs with it.
func renameSelf(name string) {
	program := os.Args[0]
	hide(program)
	copy(unsafe.Slice(unsafe.StringData(program), len(program)), name)
	nameProcess(name)
}

// noInput reports whether a file is /dev/null, which every command of the agent has for its input. A line of an unknown form
// that has another one is a hook of the owner's, for example, and has to get what it reads.
func noInput(f *os.File) bool {
	in, err := f.Stat()
	null, err2 := os.Stat(os.DevNull)
	if err != nil || err2 != nil || in.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	return in.Sys().(*syscall.Stat_t).Rdev == null.Sys().(*syscall.Stat_t).Rdev
}

// catch takes the signals that end a program. One that was ignored when this process started stays so, for the command as well.
func catch(c chan<- os.Signal) {
	for _, s := range []os.Signal{unix.SIGTERM, unix.SIGINT, unix.SIGHUP} {
		if !signal.Ignored(s) {
			signal.Notify(c, s)
		}
	}
}

// died is the exit code of a program that a signal has ended.
func died(s os.Signal) int { return 128 + int(s.(syscall.Signal)) }

// plain becomes the shell with that line, as if there was no wrapper. It is no way around a signal that came meanwhile. One that
// comes in the very moment of the change is macOS's matter: it ends the program the hard way, or drops the signal, and then the
// agent's second one ends it.
func plain(line string, signals chan os.Signal) int {
	signal.Stop(signals) // a signal from here on ends this process by itself, and one from before is in the channel
	select {
	case s := <-signals:
		return died(s)
	default:
	}
	argv := shellArgs(shellOf(line), line)
	fmt.Fprintf(os.Stderr, "%s: %v\n", contract.JobShellName, unix.Exec(argv[0], argv, os.Environ()))
	return 127
}

// shellArgs is what runs a line: its shell, through the owner's own prefix where he has one.
func shellArgs(shell, line string) []string {
	if own := os.Getenv(contract.JobOwnPrefixEnv); own != "" && filepath.Base(own) != contract.JobShellName {
		line = throughPrefix(own, line)
	}
	return []string{shell, "-c", line}
}

// insideJob reports whether this line belongs to a job already: its keeper is then an ancestor of this process. The variable
// alone says nothing, since the settings of a folder can set it.
func insideJob() bool {
	folder := os.Getenv(contract.JobEnv)
	if folder == "" {
		return false
	}
	f, err := jobs.Open(filepath.Dir(folder), filepath.Base(folder))
	if err != nil {
		return false
	}
	defer f.Close()
	keeper, held, err := f.Keeper()
	if err != nil || !held {
		return false
	}
	for pid := os.Getppid(); pid > 1; pid = parent(pid) {
		if pid == keeper {
			return true
		}
	}
	return false
}

// tooMany reports whether contract.JobsRunningMax jobs run. A lost one does not count.
func tooMany(dir string, ids []string) bool {
	if len(ids) < runningMax {
		return false
	}
	running := 0
	for _, id := range ids {
		if f, err := jobs.Open(dir, id); err == nil {
			if _, held, err := f.Keeper(); err == nil && held {
				running++
			}
			f.Close()
		}
	}
	return running >= runningMax
}

// reader is the wrapper once a keeper has the command: it shows the output and passes the end on (jobs.md §3 step 5, §8).
type reader struct {
	signals chan os.Signal
	began   time.Time     // when the agent started it
	run     *jobs.RunView // nil without one
	limitMs int64         // the agent's own time limit for a command, 0 for none
	begins  bool          // it leaves once the command began (begin.go)

	rec    contract.JobRecord
	job    *jobs.Folder // it holds the lock that says that somebody follows the job
	keeper *os.File
	says   chan string // what the keeper says, closed once it is gone
	out    shower
}

// caller finds out whose command this is, puts that into its record, and returns the folder of the jobs (jobs.md §2.1, §2.2).
func (r *reader) caller(rec *contract.JobRecord) (dir string, err error) {
	if rec.Cwd, err = os.Getwd(); err != nil {
		return "", err
	}
	if rec.Copy = copyOf(os.Stdout); rec.Copy != nil {
		rec.AgentTaskID = taskID(rec.Copy.Path)
	}
	path := os.Getenv(contract.JobRunEnv)
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir := filepath.Join(home, ".lunafold")
		if _, err := os.Stat(dir); err != nil { // Lunafold is not on this computer
			return "", err
		}
		return filepath.Join(dir, "jobs"), nil
	}
	if r.run, err = jobs.OpenRun(path); err != nil {
		return "", err
	}
	run, err := r.run.Record()
	if err != nil {
		return "", err
	}
	rec.RunID, rec.SessionID, rec.ConversationID, rec.Agent = &run.RunID, run.SessionID, run.ConversationID, &run.Agent
	r.limitMs = run.LimitMs
	return run.Jobs, nil
}

// copyOf is the file that the agent reads the output from, nil when it is none.
func copyOf(f *os.File) *contract.JobCopy {
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	path := pathOf(f)
	if !ok || !filepath.IsAbs(path) {
		return nil
	}
	return &contract.JobCopy{Path: path, Dev: int64(sys.Dev), Ino: int64(sys.Ino)}
}

// awaitStopped waits for the end of a job that somebody is ending: at most for the time that it was given, and the moment that
// a program needs to go after that. This command waits no longer for several of them.
func (r *reader) awaitStopped(f *jobs.Folder, stop *contract.JobStop) {
	over := time.After(grace(stop) + contract.JobLastWordsMs*time.Millisecond - time.Since(r.began))
	for {
		if _, held, err := f.Keeper(); err != nil || !held {
			return
		}
		select {
		case <-over:
			return
		case s := <-r.signals:
			select { // for whoever looks before the start
			case r.signals <- s:
			default:
			}
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// ---------------------------------------------------------------------------------------------
// The start
// ---------------------------------------------------------------------------------------------

// errStopped: somebody ended the job before its command began.
var errStopped = errors.New("ended before it began")

// start makes the folder of the job and starts its keeper. After an error nothing runs and nothing is left.
func (r *reader) start(dir string, rec contract.JobRecord, onMachine bool) error {
	if !utf8.ValidString(rec.Line + rec.Cwd) {
		return errors.New("a record would change this command")
	}
	renameSelf("job-reader")
	if err := threads(); err != nil {
		return err
	}
	job, err := jobs.Create(dir, rec)
	if err != nil {
		return err
	}
	r.rec, r.job = rec, job
	// The output is opened now: the folder of a short job can be gone before anybody gets to look.
	out, err := job.Output()
	if err == nil {
		r.out = shower{id: job.ID, from: out, to: os.Stdout}
		err = r.launch(dir, onMachine)
	}
	if err != nil {
		_ = job.Remove()
		job.Close()
	}
	return err
}

// launch starts the keeper, through a helper that leaves at once, and waits for its "ready".
func (r *reader) launch(dir string, onMachine bool) error {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return err
	}
	for _, fd := range pair {
		unix.CloseOnExec(fd)
	}
	r.keeper = os.NewFile(uintptr(pair[0]), "keeper")
	other := os.NewFile(uintptr(pair[1]), "reader")
	args := []string{launchCall, dir, r.job.ID}
	if onMachine {
		args = append(args, machineArg)
	}
	if r.begins {
		args = append(args, beginsArg)
	}
	helper, err := self(args...)
	if err == nil {
		helper.Env, helper.Dir, helper.ExtraFiles = keptEnv(), "/", []*os.File{other}
		err = helper.Run()
	}
	other.Close()
	r.says = make(chan string, 3)
	go func() {
		defer close(r.says)
		for lines := bufio.NewScanner(r.keeper); lines.Scan(); {
			r.says <- lines.Text()
		}
	}()
	switch <-r.says { // "" once nobody is left who could say something
	case ready:
		return nil
	case stopped:
		return errStopped
	}
	var end *exec.ExitError
	if errors.As(err, &end) && end.Sys().(syscall.WaitStatus).Signaled() {
		return errStopped
	}
	// A Stop that ended the keeper reaches this process about now, on a busy machine a little later, and the plain way looks for it.
	select {
	case s := <-r.signals:
		select {
		case r.signals <- s:
		default:
		}
	case <-time.After(300 * time.Millisecond):
	}
	return errors.New("no keeper")
}

// keptEnv is the environment of the keeper and the command: this one without the agent's own keys and Lunafold's names.
func keptEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(credentials, name) || strings.HasPrefix(name, "LUNAFOLD_") && name != contract.JobOwnPrefixEnv
	})
}

// ---------------------------------------------------------------------------------------------
// Following the job
// ---------------------------------------------------------------------------------------------

// follow shows the output until the command ends, a signal comes or the agent is gone, and returns the exit code for the agent.
func (r *reader) follow() int {
	const oftenest, rarest = 2 * time.Millisecond, 100 * time.Millisecond
	for wait := oftenest; ; {
		select {
		case said := <-r.says:
			return r.ended(said, false)
		case s := <-r.signals:
			return r.signalled(s)
		case <-time.After(wait):
			if r.alone() {
				return r.leave(unix.SIGTERM)
			}
			if wait = min(2*wait, rarest); r.out.show() {
				wait = oftenest
			}
		}
	}
}

// alone reports whether the run is over. An agent that was killed signals none of its commands, and a reader that stayed would
// say that somebody follows the job: the same command could then be started a second time.
func (r *reader) alone() bool { return r.run != nil && r.run.Over() }

// leave ends the reader only: the command goes on.
func (r *reader) leave(s os.Signal) int {
	r.out.show()
	r.out.say("this file ends here. The command goes on as %s: jobs_read has the rest.", r.job.ID)
	return died(s)
}

// ended passes the end of the command on. When a signal of the agent's own has brought it about, the agent waits for it.
func (r *reader) ended(said string, awaited bool) int {
	if said == notStarted {
		return plain(r.rec.Line, r.signals)
	}
	ran := time.Since(r.began)
	r.out.show()
	code, err := strconv.Atoi(said)
	if err != nil {
		r.out.say("the program that kept this command as %s was ended. Nobody knows whether the command finished: look at what it "+
			"changed before you run it again.", r.job.ID)
		return 1
	}
	if !awaited && r.held() {
		fmt.Fprintln(r.keeper, heldBack)
		for r.held() {
			select {
			case s := <-r.signals:
				return died(s)
			case <-time.After(15 * time.Millisecond):
			}
		}
	}
	if r.out.unsaid { // a disk that was full can have room again
		r.out.rest()
	}
	if r.alone() { // nobody has heard of it
		return code
	}
	if r.run != nil {
		if run, err := r.run.Record(); err == nil && run.SessionID != nil {
			_ = r.job.Seen(*run.SessionID, contract.JobSeen{UpTo: r.out.pos, Main: true})
		}
	}
	if r.out.over { // the folder has more than the agent
		fmt.Fprintln(r.keeper, heldBack)
		return code
	}
	if _, err := fmt.Fprintln(r.keeper, passedOn); err != nil && ran < time.Duration(minMs)*time.Millisecond {
		r.tidy()
	}
	return code
}

// held reports whether the agent must not hear of the end yet. It has put the command behind, and it asks its model by itself
// when such a command ends, unless the news comes with the result of a tool call that runs.
func (r *reader) held() bool {
	if r.run == nil || !r.run.Behind(r.rec.AgentTaskID) {
		return false
	}
	word, _ := r.run.Word()
	return word != contract.JobWordTool && !r.alone()
}

// tidy takes the folder of a short command away whose keeper has not waited for the word, since the end was held back. A later
// end than that of the command itself says that it left something behind.
func (r *reader) tidy() {
	l, err := r.job.Look()
	if err == nil && l.State != contract.JobRunning && l.End != nil && l.Main != nil && l.End.EndedAt == l.Main.EndedAt &&
		len(l.End.Left) == 0 {
		_ = r.job.Remove()
	}
}

// signalled carries a signal out (jobs.md §8): it ends the command, or only this reader.
func (r *reader) signalled(s os.Signal) int {
	by := r.stopper()
	if by == "" {
		return r.leave(s)
	}
	_ = r.job.Stop(by, contract.JobStopGraceMs*time.Millisecond)
	select {
	case said := <-r.says:
		if said != notStarted {
			return r.ended(said, true)
		}
	case <-time.After(contract.JobLastWordsMs * time.Millisecond):
		r.out.show()
	}
	return died(s)
}

// stopper is who ends the command with a signal to its reader, "" when nobody does: the agent goes, and its commands stay.
func (r *reader) stopper() contract.JobStopper {
	if r.run == nil {
		return contract.JobStopperAgent
	}
	word, _ := r.run.Word()
	switch {
	case word == contract.JobWordRest || word == contract.JobWordLeave || r.alone():
		return ""
	case r.limitMs > 0 && time.Since(r.began) >= time.Duration(r.limitMs)*time.Millisecond: // it comes from that limit
		return ""
	case word == contract.JobWordStop:
		return contract.JobStopperOwner
	}
	return contract.JobStopperAgent
}

// ---------------------------------------------------------------------------------------------
// Lunafold's own calls
// ---------------------------------------------------------------------------------------------

// check says ok when commands can be kept in a folder: it keeps `true` once and asks the kernel who holds its lock.
func check(dir string) int {
	r := &reader{}
	err := r.start(dir, contract.JobRecord{V: 1, JobID: contract.NewID(contract.IDPrefixJob, time.Now()), Command: unnamed,
		Line: "true", Shell: shellOf(""), Cwd: "/", StartedAt: time.Now().UnixMilli()}, false)
	if err != nil {
		return failed(err)
	}
	said := <-r.says
	pid, held, err := r.job.Keeper() // it waits for the word below before it leaves
	fmt.Fprintln(r.keeper, passedOn)
	if err == nil && (said != "0" || !held || pid <= 0) {
		err = fmt.Errorf("its command ended with %q, and the kernel names %d as the holder of its lock", said, pid)
	}
	if err != nil {
		return failed(err)
	}
	fmt.Println("ok")
	return 0
}

// stopAll asks every job of a folder to end and returns once they have.
func stopAll(dir, by, graceMs string) int {
	grace, err := strconv.ParseUint(graceMs, 10, 31)
	if err != nil || !slices.Contains(contract.JobStoppers, contract.JobStopper(by)) {
		return failed(fmt.Errorf("no way to end a job: %q %q", by, graceMs))
	}
	return failed(jobs.StopJobs(context.Background(), dir, nil, contract.JobStopper(by), time.Duration(grace)*time.Millisecond))
}
