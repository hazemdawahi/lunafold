//go:build !windows

package keeper

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

func TestKeeperOutlivesReaderTree(t *testing.T) {
	w := newWorld(t)
	// The agent is a process with the wrapper below it. It has a pipe open that must not live on with the job.
	hears, open, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer hears.Close()
	s := w.start(ticks, func(c *exec.Cmd) {
		c.Args[2] = c.Args[2] + "; true" // so that this shell stays, as the agent does
		c.ExtraFiles = []*os.File{nil, nil, open}
	})
	open.Close()
	l := s.running()
	keeper := w.keeper(l.JobID)
	below := tree(s.cmd.Process.Pid)
	if len(below) < 2 || slices.Contains(below, keeper) {
		t.Fatalf("the agent %d has %v below it, the keeper is %d", s.cmd.Process.Pid, below, keeper)
	}
	for _, pid := range append(below, -s.cmd.Process.Pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	if s.code() != 137 {
		t.Fatalf("the agent ended with %d", s.code())
	}
	closed := make(chan error, 1)
	go func() { _, err := io.ReadAll(hears); closed <- err }()
	select {
	case <-closed:
	case <-time.After(patience):
		t.Error("something of the agent is still open in the job")
	}
	if up := parent(keeper); up != 1 && (up == os.Getpid() || slices.Contains(below, up)) {
		t.Errorf("the keeper is the child of %d", up)
	}
	bytes, read := l.Bytes, s.output()
	eventually(t, "output after the end of the agent", func() bool { l, _ = s.job(); return l.Bytes > bytes+20 })
	if l.State != contract.JobRunning || l.Followed || s.output() != read {
		t.Errorf("after the end of the agent: %+v", l)
	}
}

func TestKeepsBothStreamsAndCode(t *testing.T) {
	w := newWorld(t, keepsShort)
	for _, c := range []struct {
		command, output string
		code            int64
		signal          int64
	}{
		{"echo one; echo two >&2; echo three", "one\ntwo\nthree\n", 0, 0},
		{"for i in 1 2 3 4 5 6 7 8 9; do echo out $i; echo err $i >&2; done | cat; exit 7", "", 7, 0},
		{"printf 'no end of line'", "no end of line", 0, 0},
		{"cat; echo no input", "no input\n", 0, 0},
		{"echo a; kill -9 $$; echo b", "a\n", 137, 9},
		// A signal that the keeper takes for itself is not ignored in the command.
		{"kill -PIPE $$; echo ignored", "", 128 + int64(syscall.SIGPIPE), int64(syscall.SIGPIPE)},
		{"kill -HUP $$; echo ignored", "", 129, 1},
		{"kill -INT $$; echo ignored", "", 130, 2},
		{"no-such-program-here", "", 127, 0},
	} {
		s := w.start(c.command)
		if code := s.code(); code != int(c.code) {
			t.Errorf("%s: code %d, want %d", c.command, code, c.code)
		}
		out := s.output()
		l := s.end()
		if c.output != "" && out != c.output || strings.Contains(out, "ignored") {
			t.Errorf("%s: output %q, want %q", c.command, out, c.output)
		}
		if kept := w.read(l.JobID); kept != out {
			t.Errorf("%s: kept %q, the agent read %q", c.command, kept, out)
		}
		if l.State != contract.JobEnded || l.Command != c.command || l.End.ExitCode == nil || *l.End.ExitCode != c.code ||
			c.signal != 0 && (l.End.Signal == nil || *l.End.Signal != c.signal) || c.signal == 0 && l.End.Signal != nil {
			t.Errorf("%s: %s %+v", c.command, l.State, l.End)
		}
		if seen := l.SeenBy("c1"); !l.EndRead("c1") || seen.UpTo != int64(len(out)) {
			t.Errorf("%s: the session has read %+v of %d bytes", c.command, seen, len(out))
		}
	}
}

// What a command leaves behind with & keeps the job going, and its output is kept. The agent hears of the command's end at once,
// and that is not the job's: a training that fails hours later must not count as read, nor as one that ended well.
func TestWhatACommandLeavesBehind(t *testing.T) {
	code := func(n int64) *int64 { return &n }
	w := newWorld(t, jobTest+"MIN_MS=600")
	for _, c := range []struct {
		command string
		main    int64
		end     *int64
		behind  bool
	}{
		{"(sleep 1.5; echo late; exit 6) & echo first", 0, codeLeftBehind(6), true},
		{"(sleep 1.5; echo late) & echo first", 0, codeLeftBehind(0), true},
		{"(sleep 1.5; echo late; exit 6) & echo first; exit 3", 3, code(3), true}, // the command's own failure counts
		{"(sleep 1.2; exit 6) & (sleep 1.5; echo late) & echo first", 0, codeLeftBehind(6), true},
		{"sleep 0.7; (sleep 0.1; echo late; exit 6) & echo first", 0, code(0), false}, // a helper that was just ending
	} {
		s := w.start(c.command)
		if code := s.code(); int64(code) != c.main || !strings.HasPrefix(s.output(), "first\n") {
			t.Errorf("%s: code %d, output %q", c.command, code, s.output())
		}
		if l, _ := s.job(); c.behind && (l.State != contract.JobRunning || l.Main == nil || l.Main.ExitCode != c.main) {
			t.Errorf("%s: while it runs: %s, %+v", c.command, l.State, l.Main)
		}
		l := s.end()
		if w.read(l.JobID) != "first\nlate\n" || c.behind && l.End.EndedAt-l.Main.EndedAt < 1000 {
			t.Errorf("%s: output %q, the command ended at %d, the job at %d", c.command, w.read(l.JobID), l.Main.EndedAt, l.End.EndedAt)
		}
		if l.Main.ExitCode != c.main || l.Main.Behind != c.behind || l.EndRead("c1") == c.behind || !l.SeenBy("c1").Main {
			t.Errorf("%s: main.json says %+v, the session has read %+v", c.command, l.Main, l.Seen)
		}
		if got := l.End.ExitCode; (got == nil) != (c.end == nil) || got != nil && *got != *c.end {
			t.Errorf("%s: %+v, want the code %v", c.command, l.End, c.end)
		}
	}
}

// On a full disk the end cannot be written. The keeper tries again until it is: else a job whose end was known would be lost.
func TestAnEndWaitsForTheDisk(t *testing.T) {
	w := newWorld(t, keepsShort)
	s := w.start("echo works; until [ -e go ]; do sleep 0.02; done; exit 4")
	l := s.running()
	closed(t, filepath.Join(w.jobs, l.JobID))
	if err := os.WriteFile(filepath.Join(w.work, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := s.code(); code != 4 {
		t.Errorf("code %d", code)
	}
	time.Sleep(time.Second)
	if l, _ = s.job(); l.State != contract.JobRunning || l.Main != nil {
		t.Errorf("before the disk has room: %s %+v", l.State, l.Main)
	}
	if err := os.Chmod(filepath.Join(w.jobs, l.JobID), 0o700); err != nil {
		t.Fatal(err)
	}
	if l = s.end(); l.State != contract.JobEnded || *l.End.ExitCode != 4 || l.Main == nil {
		t.Errorf("then: %s %+v %+v", l.State, l.End, l.Main)
	}
}

// What a command does to its own folder with rm, mv or ln neither loses the job nor keeps it from its end.
func TestACommandThatTouchesItsFolder(t *testing.T) {
	w := newWorld(t, keepsShort)
	w.say(contract.JobWordLeave)
	for _, does := range []string{`rm "$LUNAFOLD_JOB/alive"`, `ln "$LUNAFOLD_JOB/alive" "$LUNAFOLD_JOB/second"`,
		`mv "$LUNAFOLD_JOB/alive" "$LUNAFOLD_JOB/aside"; touch "$LUNAFOLD_JOB/alive"`} {
		s := w.start(does + "; echo $$; exec sleep 600")
		pid := s.numbers(1)[0]
		s.signal(syscall.SIGTERM) // only its reader goes
		s.code()
		eventually(t, "a running job after "+does, func() bool { l, _ := s.job(); return l.State == contract.JobRunning })
		l, _ := s.job()
		if err := jobs.StopJobs(t.Context(), w.jobs, []string{l.JobID}, contract.JobStopperOwner, time.Second); err != nil {
			t.Errorf("%s: %v", does, err)
		}
		if l = s.end(); l.State != contract.JobStopped || alive(pid) {
			t.Errorf("%s: %s, its command is alive: %v", does, l.State, alive(pid))
		}
	}
	// Without its folder nobody could ever end it.
	s := w.start(`echo $$; rm -rf "$LUNAFOLD_JOB"; exec sleep 600`)
	pid := s.numbers(1)[0]
	eventually(t, "the end of a command that has taken its folder away", func() bool { return !alive(pid) })
	s.code()
}

// A keeper that somebody has suspended goes on at a Stop.
func TestASuspendedKeeperHearsAStop(t *testing.T) {
	w := newWorld(t, keepsShort)
	s := w.start("trap 'sleep 1; exit 0' TERM; echo works; while :; do sleep 0.05; done")
	l := s.running()
	keeper := w.keeper(l.JobID)
	again := time.AfterFunc(300*time.Millisecond, func() { _ = syscall.Kill(keeper, syscall.SIGSTOP) }) // and once more while it ends
	defer again.Stop()
	if err := errors.Join(syscall.Kill(keeper, syscall.SIGSTOP),
		jobs.StopJobs(t.Context(), w.jobs, nil, contract.JobStopperOwner, 5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if l, _ = s.job(); l.State != contract.JobStopped || l.End.StoppedBy != contract.JobStopperOwner {
		t.Errorf("%s %+v", l.State, l.End)
	}
}

// The command sees what it saw without the wrapper, but for the two keys and Lunafold's names.
func TestTheCommandSeesWhatItSawBefore(t *testing.T) {
	const look = "umask; ulimit -a; pwd; echo $0; echo $-; ls -l /dev/fd | wc -l; ps -o nice= -p $$ 2>/dev/null; env | sort"
	w := newWorld(t, "ANTHROPIC_API_KEY=sk-ant-1", "LUNAFOLD_OTHER=x", "MINE=a b", "LUNAFOLD_JOB=", "SHELL=/bin/bash")
	see := func(shell string) []string {
		s := w.begin(w.line(look), func(c *exec.Cmd) {
			c.Args[2] = "umask 027; ulimit -n 1000; nice -n 3 " + strings.Replace(c.Args[2], quote(w.sh), shell, 1)
		})
		if s.code() != 0 {
			t.Fatalf("%s: %d\n%s", shell, s.code(), s.output())
		}
		return strings.Split(s.output(), "\n")
	}
	before, now := see("/bin/bash -c"), see(quote(w.sh))
	folder := regexp.MustCompile(`^LUNAFOLD_JOB=` + regexp.QuoteMeta(w.jobs) + `/job_[0-9a-z]{26}$`)
	var differs []string
	for _, l := range before {
		if !slices.Contains(now, l) {
			differs = append(differs, "- "+l)
		}
	}
	for _, l := range now {
		switch {
		case folder.MatchString(l):
			differs = append(differs, "+ LUNAFOLD_JOB")
		case !slices.Contains(before, l):
			differs = append(differs, "+ "+l)
		}
	}
	want := []string{"- ANTHROPIC_API_KEY=sk-ant-1", "- LUNAFOLD_JOB=", "- LUNAFOLD_OTHER=x", "- LUNAFOLD_RUN=" + w.run.File(),
		"+ LUNAFOLD_JOB"}
	if !slices.Equal(differs, want) {
		t.Errorf("it differs in\n%s\nwant\n%s\n\nbefore\n%s", strings.Join(differs, "\n"), strings.Join(want, "\n"), strings.Join(before, "\n"))
	}
}

// A machine that goes down signals every program at the same moment, in an order that nobody knows, and ends them all soon after.
func TestTheMachineGoesDown(t *testing.T) {
	// without starts a command whose reader went long ago, with everything of it that a signal reaches: from the inside out, the
	// keeper last. Each is another command: the same one again would not be started.
	var rounds atomic.Int32
	without := func(w *world, command string, n int) (*started, []int) {
		s := w.start(fmt.Sprintf(": %d; %s", rounds.Add(1), command))
		inner := s.numbers(n)
		l := s.running()
		s.signal(syscall.SIGKILL)
		s.code()
		return s, append(inner, w.keeper(l.JobID))
	}
	signal := func(pids []int, n syscall.Signal) {
		for _, pid := range pids {
			_ = syscall.Kill(pid, n)
		}
	}
	for _, order := range []string{"the newest first", "the oldest first"} {
		t.Run(order, func(t *testing.T) {
			w := newWorld(t, keepsShort)
			w.say(contract.JobWordRest)
			atOnce(many(100), 10, func(i int) {
				s, pids := without(w, "sleep 600 & echo $!; echo $$; wait; true", 2)
				if order == "the oldest first" {
					slices.Reverse(pids)
				}
				signal(pids, syscall.SIGTERM)
				if l := s.end(); l.State != contract.JobStopped || l.End.StoppedBy != contract.JobStopperMachine {
					t.Errorf("%d: %s %+v", i, l.State, l.End)
				}
			})
		})
	}
	t.Run("while it saves", func(t *testing.T) {
		w := newWorld(t, keepsShort)
		w.say(contract.JobWordRest)
		atOnce(many(12), 4, func(i int) {
			s, pids := without(w, `bash -c 'trap "sleep 2; exit 0" TERM; while :; do sleep 0.1; done' & echo $!; echo $$; wait; true`, 2)
			signal(pids, syscall.SIGTERM)
			eventually(t, "the machine's word on the disk", func() bool { l, ok := s.job(); return ok && l.StopAsked != nil })
			session, _ := processes(pids[1])
			signal(append(session, pids[2]), syscall.SIGKILL)
			l := s.end()
			if l.State != contract.JobLost && (l.State != contract.JobStopped || l.End.StoppedBy != contract.JobStopperMachine) ||
				l.StopAsked == nil || l.StopAsked.By != contract.JobStopperMachine {
				t.Errorf("%d: %s %+v %+v", i, l.State, l.End, l.StopAsked)
			}
		})
	})
	t.Run("after it has saved", func(t *testing.T) {
		w := newWorld(t, keepsShort)
		w.say(contract.JobWordRest)
		atOnce(many(100), 10, func(i int) {
			s, pids := without(w, "trap 'exit 0' TERM; echo $$; while :; do sleep 0.02; done", 1) // the number says that the trap is set
			signal(pids, syscall.SIGTERM)
			if l := s.end(); l.State != contract.JobStopped || l.End.StoppedBy != contract.JobStopperMachine || *l.End.ExitCode != 0 {
				t.Errorf("%d: %s %+v, code %d", i, l.State, l.End, *l.End.ExitCode)
			}
		})
	})
	// A program that saves its work at the first SIGTERM may give up at a second one.
	t.Run("one signal is enough", func(t *testing.T) {
		w := newWorld(t, keepsShort)
		w.say(contract.JobWordRest)
		s, pids := without(w, "n=0; trap 'echo SIGTERM; n=$((n + 1)); [ $n = 1 ] || exit 4' TERM; echo $$; while :; do sleep 0.02; done", 1)
		signal(pids, syscall.SIGTERM)
		time.Sleep(time.Second)
		l, _ := s.job()
		if got := strings.Count(w.read(l.JobID), "SIGTERM"); got != 1 || l.State != contract.JobRunning || l.StopAsked == nil {
			t.Errorf("the command got SIGTERM %d times: %+v", got, l)
		}
		signal(pids[1:], syscall.SIGTERM) // somebody who wants the job to end, on a disk that takes no word of it
		if l = s.end(); *l.End.ExitCode != 4 || l.End.StoppedBy != contract.JobStopperMachine {
			t.Errorf("after one more: %+v", l.End)
		}
	})
	// Its reader takes the machine's signal for the agent's Stop, and passes that on. The machine's own word counts.
	t.Run("with an agent that works", func(t *testing.T) {
		w := newWorld(t, keepsShort)
		w.say(contract.JobWordTool)
		atOnce(many(100), 10, func(i int) {
			s := w.start(fmt.Sprintf(": %d; echo $$; exec sleep 600", rounds.Add(1)))
			pids := append(s.numbers(1), s.cmd.Process.Pid, w.keeper(s.running().JobID))
			rand.Shuffle(len(pids), func(a, b int) { pids[a], pids[b] = pids[b], pids[a] })
			signal(pids, syscall.SIGTERM)
			if l := s.end(); l.State != contract.JobStopped || l.End.StoppedBy != contract.JobStopperMachine || l.EndRead("c1") {
				t.Errorf("%d: %s %+v, read: %+v", i, l.State, l.End, l.Seen)
			}
		})
	})
	t.Run("somebody else ended the command", func(t *testing.T) {
		w := newWorld(t, keepsShort)
		s, pids := without(w, "echo $$; exec sleep 600", 1)
		signal(pids[:1], syscall.SIGTERM)
		if l := s.end(); l.State != contract.JobEnded || *l.End.ExitCode != 143 || l.StopAsked != nil {
			t.Errorf("%s %+v %+v", l.State, l.End, l.StopAsked)
		}
	})
}

// A command can write its own stop.json. What the owner ends is still ended by the owner, and never starts again after a restart.
func TestAForgedStopSaysNothing(t *testing.T) {
	w := newWorld(t, keepsShort)
	for _, by := range []contract.JobStopper{contract.JobStopperOwner, contract.JobStopperAgent} {
		s := w.start(`echo '{"v":1,"by":"machine","graceMs":9000,"at":1}' > "$LUNAFOLD_JOB/stop.json"; echo up; exec sleep 600`)
		if err := w.open(s.running().JobID).Stop(by, time.Second); err != nil {
			t.Fatal(err)
		}
		if l := s.end(); l.State != contract.JobStopped || l.End.StoppedBy != by {
			t.Errorf("ended by the %s: %s %+v", by, l.State, l.End)
		}
	}
}

// pkill and pgrep find what they find without the wrapper: the reader is no shell above the command, and it was started with the
// command's whole line.
func TestNobodyFindsTheReader(t *testing.T) {
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip(err)
	}
	w := newWorld(t)
	name := "x-" + contract.NewULID(time.Now())
	command := "set -- $(pgrep -f " + name + "); echo $# found; pkill -f " + name + "; echo next"
	plain := w.begin(w.line(command), func(c *exec.Cmd) { c.Args[2] = strings.Replace(c.Args[2], quote(w.sh), "/bin/bash -c", 1) })
	code := plain.code()
	if kept := w.start(command); kept.code() != code || kept.output() != plain.output() {
		t.Errorf("code %d, output %q; without the wrapper %d, %q", kept.code(), kept.output(), code, plain.output())
	}
}

// Only somebody's kill -9 gets here. The command goes on, and nobody will know its end.
func TestAKeeperThatIsKilled(t *testing.T) {
	w := newWorld(t)
	s := w.start("echo $$; exec sleep 600")
	command := s.numbers(1)[0]
	l := s.running()
	if err := syscall.Kill(w.keeper(l.JobID), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if code := s.code(); code != 1 || !strings.Contains(s.output(), l.JobID+" was ended. Nobody knows whether the command finished") {
		t.Errorf("code %d, output %q", code, s.output())
	}
	if l, _ = s.job(); l.State != contract.JobLost || !alive(command) {
		t.Errorf("%s, the command is alive: %v", l.State, alive(command))
	}
	_ = syscall.Kill(command, syscall.SIGKILL)
}

func TestNoFolderForAShortCommand(t *testing.T) {
	w := newWorld(t)
	for _, command := range []string{"true", "echo one; exit 4", "kill -9 $$"} {
		w.start(command).code()
		w.empty()
	}
	// What a command leaves behind is nothing that its reader has passed on.
	w = newWorld(t, jobTest+"MIN_MS=300")
	s := w.start("(until [ -e go ]; do sleep 0.02; done; echo late) & echo first")
	s.code()
	eventually(t, "a job that goes on without its command", func() bool { l, ok := s.job(); return ok && l.Main != nil && l.Main.Behind })
	if err := os.WriteFile(filepath.Join(w.work, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if l := s.end(); w.read(l.JobID) != "first\nlate\n" {
		t.Errorf("%+v", l)
	}
}

func TestReadAcrossTheMissingMiddle(t *testing.T) {
	const size, line = 1 << 30, "0123456789abcde\n" // 16 bytes, so each position says what must stand there
	w := newWorld(t, keepsShort)
	if err := os.WriteFile(filepath.Join(w.work, "part"), bytes.Repeat([]byte(line), 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	// The reader sleeps meanwhile and finds the middle gone.
	s := w.start("echo begins.; until [ -e go ]; do sleep 0.02; done; for i in {1..64}; do cat part; done; echo; echo ends")
	l := s.running()
	s.signal(syscall.SIGSTOP)
	if err := os.WriteFile(filepath.Join(w.work, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.end()
	s.signal(syscall.SIGCONT)
	if code := s.code(); code != 0 {
		t.Errorf("code %d", code)
	}
	begin, end := int64(len("begins.\n")), int64(len("\nends\n"))
	out, err := w.open(l.JobID).Output()
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	st, err := out.Stat()
	if err != nil {
		t.Fatal(err)
	}
	gone := jobs.Gone(out)
	if gone == nil || gone.From != contract.JobOutputHeadBytes || st.Size() != begin+size+end {
		t.Fatalf("%d bytes, gone: %+v", st.Size(), gone)
	}
	kept, onDisk := st.Size()-(gone.To-gone.From), st.Sys().(*syscall.Stat_t).Blocks*512
	if kept > contract.JobOutputMaxBytes || kept <= contract.JobOutputMaxBytes-stepBytes ||
		onDisk > contract.JobOutputMaxBytes+diskAhead || onDisk < contract.JobOutputMaxBytes/2 {
		t.Errorf("%d bytes are kept, and the disk counts %d", kept, onDisk)
	}
	at := func(pos int64) string {
		b := make([]byte, 16)
		if _, err := out.ReadAt(b, pos); err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if at(0) != "begins.\n01234567" || at(gone.From-16) != line[8:]+line[:8] || at(gone.To) != line[8:]+line[:8] || at(st.Size()-16) != "6789abcde\n\nends\n" {
		t.Errorf("at the positions of old: %q %q %q %q", at(0), at(gone.From-16), at(gone.To), at(st.Size()-16))
	}
	read := s.output()
	missing := fmt.Sprintf("\n[Lunafold: bytes %d to %d of the output are missing here: only its first and its newest part are kept]\n", gone.From, gone.To)
	first, newest, ok := strings.Cut(read, missing)
	if !ok || int64(len(first)) != gone.From || !strings.HasPrefix(first, "begins.\n0123") || !strings.HasPrefix(newest, line[8:]) ||
		int64(len(newest)) != st.Size()-gone.To || !strings.HasSuffix(newest, line+"\nends\n") {
		t.Errorf("the agent reads %d bytes, of the missing part: %v, %d in front of it, %d behind it", len(read), ok, len(first), len(newest))
	}
}

// A disk that frees no middle: the file begins anew at its limit.
func TestAnOutputThatWasEmptied(t *testing.T) {
	from := filepath.Join(t.TempDir(), "out.log")
	out, err := os.OpenFile(from, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	var read bytes.Buffer
	s := shower{id: "job_x", from: out, to: &read}
	for _, part := range []string{"one\n", "two"} {
		fmt.Fprint(out, part)
		if !s.show() || s.show() {
			t.Errorf("%q: nothing new, or twice", part)
		}
	}
	if err := out.Truncate(0); err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(out, "3\n")
	s.show()
	if want := "one\ntwo\n[Lunafold: the output was emptied here and goes on]\n3\n"; read.String() != want || s.pos != 2 {
		t.Errorf("%q, want %q, at %d", read.String(), want, s.pos)
	}

	// On Linux `> /dev/stderr` empties it too, and more can be written than there was before anybody looks.
	read.Reset()
	if err := out.Truncate(0); err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(out, "no database\n")
	s.show()
	if want := "[Lunafold: the output was emptied here and goes on]\nno database\n"; read.String() != want || s.pos != 12 {
		t.Errorf("%q, want %q, at %d", read.String(), want, s.pos)
	}
}

// smallDisk has room for so many more bytes.
type smallDisk struct {
	has  []byte
	room int
}

func (d *smallDisk) Write(b []byte) (int, error) {
	n := min(len(b), d.room)
	d.has, d.room = append(d.has, b[:n]...), d.room-n
	if n < len(b) {
		return n, syscall.ENOSPC
	}
	return n, nil
}

// What the agent's own file has no room for is not lost: the agent hears where it is as soon as there is some again.
func TestTheAgentsFileOnAFullDisk(t *testing.T) {
	from := filepath.Join(t.TempDir(), "out.log")
	if err := os.WriteFile(from, []byte("0123456789\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	disk := &smallDisk{room: 4}
	s := shower{id: "job_x", from: out, to: disk}
	s.show()
	if string(disk.has) != "0123" || s.pos != 4 || !s.over || !s.unsaid {
		t.Errorf("%q, at %d, over %v, unsaid %v", disk.has, s.pos, s.over, s.unsaid)
	}
	disk.room = 1000
	s.rest()
	if want := "0123\n[Lunafold: the rest is in job_x: jobs_read gives any part.]\n"; string(disk.has) != want || s.unsaid {
		t.Errorf("%q, want %q", disk.has, want)
	}
}

func TestKeeperHoldsNoKey(t *testing.T) {
	const key, token = "sk-ant-a-key-of-the-agent", "sk-ant-oat-a-token-of-the-agent"
	w := newWorld(t, "ANTHROPIC_API_KEY="+key, "CLAUDE_CODE_OAUTH_TOKEN="+token, "MINE=stays")
	s := w.start("env; echo end; sleep 600")
	l := s.running()
	eventually(t, "its environment", func() bool { return strings.HasSuffix(s.output(), "end\n") })
	if env := s.output(); strings.Contains(env, "sk-ant") || !strings.Contains(env, "MINE=stays\n") {
		t.Errorf("the command has\n%s", env)
	}
	if env, err := environment(w.keeper(l.JobID)); err == nil && (strings.Contains(env, "sk-ant") || !strings.Contains(env, "MINE=stays")) {
		t.Errorf("its keeper has\n%s", env)
	}
	if b, err := os.ReadFile(filepath.Join(w.jobs, l.JobID, "job.json")); err != nil || strings.Contains(string(b), "sk-ant") {
		t.Errorf("%v, the record is %s", err, b)
	}
}

func TestWorkIsNoted(t *testing.T) {
	w := newWorld(t, jobTest+"WORKED_MS=200")
	worked := func(s *started) bool {
		l, _ := s.job()
		_, err := os.Stat(filepath.Join(w.jobs, l.JobID, "worked"))
		return err == nil
	}
	quiet := w.start("exec sleep 600")
	busy := w.start("while :; do :; done")
	writes := w.start(ticks)
	eventually(t, "the work of a silent command", func() bool { _, ok := busy.job(); return ok && worked(busy) })
	eventually(t, "the work of one that writes", func() bool { return worked(writes) })
	if _, ok := quiet.job(); !ok || worked(quiet) {
		t.Errorf("a command that sleeps works: %v", ok)
	}
}

func TestStopAll(t *testing.T) {
	w := newWorld(t, keepsShort)
	hears := w.start("trap 'echo saved; exit 0' TERM; echo works; while :; do sleep 0.05; done")
	deaf := w.start("trap '' TERM; echo works; while :; do sleep 0.05; done")
	hears.running()
	deaf.running()
	for _, wrong := range [][]string{{w.jobs, "nobody", "500"}, {w.jobs, "owner", "-1"}, {w.jobs, "owner", "soon"}} {
		c := exec.Command(w.sh, append([]string{stopCall}, wrong...)...)
		c.Env = w.env
		if err := c.Run(); err == nil {
			t.Errorf("%v: no error", wrong)
		}
	}
	began := time.Now()
	c := exec.Command(w.sh, stopCall, w.jobs, "machine", "500")
	c.Env = w.env
	if out, err := c.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("%v: %s", err, out)
	}
	if took := time.Since(began); took < 500*time.Millisecond {
		t.Errorf("it returned after %v", took)
	}
	for s, code := range map[*started]int64{hears: 0, deaf: 137} {
		if l, _ := s.job(); l.State != contract.JobStopped || l.End.StoppedBy != contract.JobStopperMachine || *l.End.ExitCode != code {
			t.Errorf("%s: %s %+v", l.Command, l.State, l.End)
		}
	}
}

// Behind the line that nothing runs the keeper says why, for whoever has no agent's shell to try it again.
func TestWhyACommandDidNotStart(t *testing.T) {
	w := newWorld(t)
	lines := w.keeperSays("/no/such/shell", nil, func(func() int) {})
	if len(lines) != 3 || lines[0] != ready || lines[1] != notStarted || !strings.Contains(lines[2], "/no/such/shell") {
		t.Errorf("the keeper says %q", lines)
	}
	w.empty()
}
