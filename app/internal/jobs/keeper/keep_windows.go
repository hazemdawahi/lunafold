package keeper

import (
	"bufio"
	"cmp"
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
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// On Windows a keeper has no reader (jobs.md §4): __start makes the folder, starts __keep and passes its word on. The
// commands of an agent run plainly.

var errNotHere = errors.New("an agent's commands are not kept on Windows")

func wrap(line string) int {
	c := exec.Command(shellOf(line), "-c", line)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := c.Run()
	if c.ProcessState == nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", contract.JobShellName, err)
		return 127
	}
	return c.ProcessState.ExitCode()
}

func check(string) int    { return failed(errNotHere) }
func launch([]string) int { return failed(errNotHere) }

// begin starts the keeper of a command, and says on out whether the command began, or why not. It says neither word when the
// keeper went away in between: then nobody knows.
func begin(dir string, _ bool, in io.Reader, out io.Writer) int {
	not := func(err error) int {
		fmt.Fprintf(out, "%s\n%s\n", NotStarted, inOneLine(err))
		return 1
	}
	var b Begin
	if err := json.NewDecoder(in).Decode(&b); err != nil {
		return not(fmt.Errorf("no start on the input: %w", err))
	}
	if strings.ContainsAny(b.Record.Line, "\r\n") { // cmd.exe would run its first line and leave the others out
		return not(errors.New("a command is one line here"))
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return not(err)
	}
	if b.Record.Shell == "" {
		b.Record.Shell = filepath.Join(system, "cmd.exe")
	}
	job, err := jobs.Create(dir, b.Record)
	if err != nil {
		return not(err)
	}
	defer job.Close()
	if b.First != "" {
		err = first(job, b.First)
	}
	var says *bufio.Scanner
	if err == nil {
		says, err = startKeeper(dir, b.Record.JobID, system, commandEnv(b.Env))
	}
	if err == nil {
		if word, why := hears(says, ready); word == "" { // in the place of its "ready" it says why
			err = errors.New(strings.TrimSuffix("no keeper: "+why, ": "))
		}
	}
	if err != nil {
		return not(errors.Join(err, job.Remove()))
	}
	switch word, _ := hears(says, began, notStarted); word {
	case began:
		fmt.Fprintln(out, Began)
		return 0
	case notStarted:
		says.Scan() // the keeper's next line says why
		return not(errors.New(cmp.Or(says.Text(), "Windows refused it")))
	}
	return failed(errors.New("the keeper went away, and nobody knows whether the command began"))
}

// hears waits for one of these words of the keeper, and gives none when it went away, but what else it said. The runtime of Go
// writes there too, when the command's environment asks for that (GODEBUG).
func hears(says *bufio.Scanner, words ...string) (word, other string) {
	var lines []string
	for says.Scan() {
		if slices.Contains(words, says.Text()) {
			return says.Text(), ""
		}
		lines = append(lines, says.Text())
	}
	return "", strings.Join(lines, " ")
}

// startKeeper starts __keep in the system's folder, since the one in which a program runs cannot be renamed, and gives what
// it says. The environment is the command's: the keeper hands on its own.
func startKeeper(dir, id, system string, env []string) (*bufio.Scanner, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer null.Close()
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer w.Close() // the keeper has the only other one: what it says ends with it
	p, err := proc.StartApart(self, []string{contract.JobShellName, keepCall, dir, id, beginsArg}, system, env, [3]*os.File{null, w, w})
	if err != nil {
		return nil, errors.Join(err, r.Close())
	}
	return bufio.NewScanner(r), p.Release()
}

// commandEnv is the environment of a command, out of the one that the start gives: without an agent's own keys and Lunafold's
// names. Python writes a file in the old code page of the PC unless it is told otherwise, and fails at the first arrow.
func commandEnv(given []string) []string {
	has := func(name string) func(string) bool {
		return func(kv string) bool {
			return len(kv) > len(name) && kv[len(name)] == '=' && strings.EqualFold(kv[:len(name)], name)
		}
	}
	env := slices.DeleteFunc(slices.Clone(given), func(kv string) bool {
		const ours = "LUNAFOLD_"
		return len(kv) >= len(ours) && strings.EqualFold(kv[:len(ours)], ours) ||
			slices.ContainsFunc(credentials, func(name string) bool { return has(name)(kv) })
	})
	if !slices.ContainsFunc(env, has("PYTHONIOENCODING")) && !slices.ContainsFunc(env, has("PYTHONUTF8")) {
		env = append(env, "PYTHONIOENCODING=utf-8")
	}
	return env
}

// goesFirst has Windows end the keeper before its command at a sign-out: from the highest level to the lowest, and each program
// begins at 0x280. In the other order the keeper would write down an end that the command never came to.
const goesFirst = 0x300

// quietMs is contract.JobQuietMs; tests set it lower.
var quietMs int64 = contract.JobQuietMs

// keeper owns one command (jobs.md §4). It looks at everything once a second or more often, and nobody sends it anything but
// Windows, when the session of the person ends.
type keeper struct {
	job     *jobs.Folder
	folder  string
	out     bounded
	command *proc.Kept
	signals chan os.Signal

	main   *int64 // the exit code of the command itself, once it has ended
	mainAt time.Time
	noted  contract.JobMain // what main.json says
	behind bool             // something that the command started was there after it
	left   []string         // what of that lives on without the keeper

	stop   *contract.JobStop // somebody ends the job
	passed bool              // Ctrl+C was pressed, or Windows itself tells every program

	lookedAt time.Time     // when now was asked last
	slept    time.Duration // what now leaves out

	// By now, and never written down.
	killAt    time.Time // the time that the job has for its end is over
	workAt    time.Time // when the job is looked at for work again
	countedAt time.Time // since when the next two count
	bytes     int64
	cpu       time.Duration
	workedAt  time.Time // when it last worked, or its command ended
}

// now is the clock by which a job was quiet and has its time to save. The one of Windows goes on while the PC sleeps, and a
// program does not: between two looks only as much counts as two looks can take.
func (k *keeper) now() time.Time {
	now := time.Now()
	k.slept += max(0, now.Sub(k.lookedAt)-2*rarest)
	k.lookedAt = now
	return now.Add(-k.slept)
}

// keep is the keeper. Nobody reads its exit code or its errors but a person who starts it by hand.
func keep(dir, id string, _, _ bool) int {
	k := &keeper{folder: filepath.Join(dir, id), signals: make(chan os.Signal, 8), lookedAt: time.Now()}
	if err := proc.HearCtrlC(); err != nil {
		return failed(err)
	}
	signal.Notify(k.signals, os.Interrupt, syscall.SIGTERM) // else its own Ctrl+C ends the keeper, and the command with it
	_ = proc.SpeakUTF8()                                    // without it some letters of a command's output are wrong
	_ = windows.SetProcessShutdownParameters(goesFirst, 0)
	var err error
	if k.job, err = jobs.OpenNew(dir, id); err != nil {
		return failed(err)
	}
	l, err := k.job.Look()
	if err != nil {
		return failed(err)
	}
	if err := k.job.Hold(); err != nil {
		return failed(err)
	}
	if k.out.f, err = k.job.AppendOutput(); err == nil {
		err = k.say(ready)
	}
	if err != nil { // the second: nobody is there to hear it
		return failed(errors.Join(err, k.remove()))
	}
	if err := k.start(l.JobRecord); err != nil {
		return failed(errors.Join(err, k.remove(), k.say(notStarted+"\n"+inOneLine(err))))
	}
	_ = k.say(began)
	os.Stdout.Close()
	k.watch()
	return failed(k.finish())
}

func (k *keeper) say(line string) error {
	_, err := fmt.Println(line)
	return err
}

func (k *keeper) remove() error {
	k.out.f.Close() // nil is no harm
	return k.job.Remove()
}

func (k *keeper) start(rec contract.JobRecord) error {
	if k.job.StopAsked() != nil {
		return errors.New("ended before it began")
	}
	if strings.HasPrefix(rec.Cwd, `\\`) { // cmd.exe goes to the folder of Windows then, and runs the command there
		return fmt.Errorf("cmd.exe does not run in %s", rec.Cwd)
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer null.Close()
	k.command, err = proc.StartKept(rec.Shell, `"`+rec.Shell+`" /d /s /c "`+rec.Line+`"`, rec.Cwd,
		append(os.Environ(), contract.JobEnv+"="+k.folder), null, k.out.f)
	now := k.now()
	k.countedAt, k.workedAt, k.workAt = now, now, now.Add(time.Duration(workedMs)*time.Millisecond)
	return err
}

// watch returns when nothing of the job runs any more, or when it was let go.
func (k *keeper) watch() {
	ended := make(chan int64, 1)
	go func() {
		code, err := k.command.Exit()
		if err != nil {
			code = 1<<32 - 1
		}
		ended <- int64(code)
	}()
	wait := soon
	for look := time.NewTimer(wait); ; look.Reset(wait) {
		wait = min(2*wait, rarest)
		select {
		case code := <-ended:
			k.main, k.mainAt, k.workedAt = &code, time.Now(), k.now()
			wait = soon
		case s := <-k.signals:
			if s == syscall.SIGTERM {
				k.sessionEnds()
			}
		case <-look.C:
		}
		if k.over() { // before the output is emptied: its last lines say how the command ended
			putBack(k.out)
			return
		}
		if k.out.keep() {
			wait = min(wait, oftenest)
		}
	}
}

// over looks at the job once, does what is due, and reports whether it is over.
func (k *keeper) over() bool {
	now := k.now()
	running, cpu, err := k.command.Look()
	if k.main != nil {
		if err == nil && running == 0 {
			return true
		}
		k.behind = true
		k.noteMain(k.ranOn(time.Now()))
	}
	if err == nil {
		k.noteWork(now, cpu)
	}
	k.stopNow(now)
	if k.stop != nil {
		if !now.Before(k.killAt) {
			_ = k.command.Kill() // again at each look, until nothing is left
		}
		return false
	}
	if k.main == nil || now.Sub(k.workedAt) < time.Duration(quietMs)*time.Millisecond {
		return false
	}
	names := k.command.Names()
	if k.command.LetGo() != nil {
		return false
	}
	k.left = names
	return true
}

// ranOn reports whether something that the command left behind has run on for so long that the job's end is one of its own.
func (k *keeper) ranOn(now time.Time) bool {
	return k.behind && now.Sub(k.mainAt) >= time.Duration(minMs)*time.Millisecond
}

// noteMain writes main.json when it does not say this yet. It is tried again at each look, since the disk can be full.
func (k *keeper) noteMain(behind bool) {
	now := contract.JobMain{V: 1, ExitCode: *k.main, EndedAt: k.mainAt.UnixMilli(), Behind: behind}
	if now != k.noted && k.job.MainEnded(now) == nil {
		k.noted = now
	}
}

// stopNow does what stop.json asks for: one Ctrl+C, and the end of everything when the time is over. There is never a
// second one: a program that saves its work at the first may give up at the second.
func (k *keeper) stopNow(now time.Time) {
	s := k.job.StopAsked()
	switch {
	case s == nil:
		return
	case k.stop == nil:
		k.stop, k.killAt = s, now.Add(grace(s))
	case jobs.Outranks(s.By, k.stop.By):
		k.stop.By = s.By
	}
	if !k.passed {
		k.passed = true
		_ = proc.CtrlC() // when Windows refuses it, the job still ends in time
	}
}

// sessionEnds notes that the person signs out or the PC goes down. Windows tells that to services, and ends other programs
// without a word: then the job is lost (goesFirst). Where it does tell, every program on this console hears it.
func (k *keeper) sessionEnds() {
	k.passed = true
	if k.stop == nil {
		k.stop = &contract.JobStop{By: contract.JobStopperMachine, GraceMs: contract.JobStopGraceMs}
		k.killAt = k.now().Add(grace(k.stop))
		_ = k.job.NoteStop(k.stop.By, grace(k.stop))
	}
}

// noteWork notes, at most once per workedMs, that the job works: it wrote something, or it used processor time (jobs.md §5).
func (k *keeper) noteWork(now time.Time, cpu time.Duration) {
	if now.Before(k.workAt) {
		return
	}
	k.workAt = now.Add(time.Duration(workedMs) * time.Millisecond)
	works := k.out.size != k.bytes || cpu-k.cpu >= contract.JobWorkCpuMs*time.Millisecond
	if works {
		k.workedAt = now
		_ = k.job.Worked()
	}
	if works || now.Sub(k.countedAt) >= contract.JobQuietMs*time.Millisecond { // a little processor time adds up until then
		k.countedAt, k.bytes, k.cpu = now, k.out.size, cpu
	}
}

// finish writes the end. A PC that goes down ends the command and its keeper at about the same moment: so an end that nobody
// asked for is not written down before Windows had its time to say so.
func (k *keeper) finish() error {
	endedAt := k.mainAt
	if k.behind {
		endedAt = time.Now()
	}
	wait := time.After(contract.JobSignalWaitMs * time.Millisecond)
	for waited := false; k.stop == nil && !waited; {
		select {
		case s := <-k.signals:
			if s == syscall.SIGTERM {
				k.sessionEnds()
			}
		case <-wait:
			waited = true
		}
	}
	end := contract.JobEnd{EndedAt: endedAt.UnixMilli(), ExitCode: k.main, Left: k.left}
	if k.stop != nil {
		end.StoppedBy = k.stop.By
	}
	for { // on a full disk it goes on: else the job would be lost for ever, although it is known how it ended
		k.noteMain(k.ranOn(endedAt))
		err := k.job.Finish(end)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(rarest)
	}
}

// punch: NTFS gives the middle of a file back only where the file was made for it, so an output is emptied at its limit.
func punch(*os.File, int64, int64) error { return errors.ErrUnsupported }

// empty empties the output by its name: the handle that the command has too can only write at the end. Nobody can have put
// another file there, since that handle keeps it in its place.
func empty(f *os.File) error { return os.Truncate(f.Name(), 0) }

// putBack gives an output that was emptied in the last moment of the command its last lines again.
func putBack(b bounded) {
	if st, err := b.f.Stat(); err != nil || st.Size() > 0 || len(b.last) == 0 {
		return
	}
	f, err := os.OpenFile(b.f.Name(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(b.last)
}
