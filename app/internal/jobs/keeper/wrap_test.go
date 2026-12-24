//go:build !windows

package keeper

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

func TestSignalMeansStop(t *testing.T) {
	owner, agent := contract.JobStopperOwner, contract.JobStopperAgent
	for _, c := range []struct {
		name string
		say  func(*world)
		by   contract.JobStopper // "": it goes on
	}{
		{"rest", func(w *world) { w.say(contract.JobWordRest) }, ""},
		{"reply", func(w *world) { w.say(contract.JobWordReply) }, agent},
		{"tool", func(w *world) { w.say(contract.JobWordTool) }, agent},
		{"stop", func(w *world) { w.say(contract.JobWordStop) }, owner},
		{"leave", func(w *world) { w.say(contract.JobWordLeave) }, ""},
		{"a run that is over", func(w *world) { w.run.Close() }, ""},
		{"no run", nil, agent},
		{"the agent's own time limit", nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, keepsShort)
			switch c.name {
			case "no run":
				w.run = nil
			case "the agent's own time limit":
				w.run = w.newRun("c1", 1)
			}
			s := w.start(ticks)
			l := s.running()
			if c.say != nil {
				c.say(w)
			}
			s.signal(syscall.SIGTERM)
			if code := s.code(); code != 143 {
				t.Errorf("the reader ended with %d", code)
			}
			last := "\n[Lunafold: this file ends here. The command goes on as " + l.JobID + ": jobs_read has the rest.]\n"
			if c.by == "" {
				if !strings.HasSuffix(s.output(), last) || strings.Count(s.output(), "Lunafold") != 1 {
					t.Errorf("the agent's file ends with %q", s.output())
				}
				bytes := l.Bytes
				eventually(t, "more output", func() bool { l, _ = s.job(); return l.Bytes > bytes+20 })
				if l.State != contract.JobRunning || l.StopAsked != nil || len(l.Seen) != 0 {
					t.Errorf("it does not go on: %+v", l)
				}
				return
			}
			now := s.end()
			if now.State != contract.JobStopped || now.End.StoppedBy != c.by || *now.End.ExitCode != 143 {
				t.Errorf("%s %+v, want stopped by %s", now.State, now.End, c.by)
			}
			if strings.Contains(s.output(), "Lunafold") {
				t.Errorf("the agent reads %q", s.output())
			}
		})
	}
}

// A Stop gives a command its last words, and the agent its exit code. One that does not end holds the reader up for 1.2 s, and
// is killed when its time is over.
func TestAStopWaitsForTheLastWords(t *testing.T) {
	w := newWorld(t, keepsShort)
	w.say(contract.JobWordStop)
	s := w.start("trap 'echo saved; exit 5' TERM; echo works; while :; do sleep 0.05; done")
	s.running()
	s.signal(syscall.SIGINT)                                                      // any of the three
	if code := s.code(); code != 5 || !strings.HasSuffix(s.output(), "saved\n") { // a shell can name the sleep that was ended too
		t.Errorf("code %d, output %q", code, s.output())
	}
	if l := s.end(); l.State != contract.JobStopped || *l.End.ExitCode != 5 || !l.EndRead("c1") {
		t.Errorf("%s %+v, seen %+v", l.State, l.End, l.Seen)
	}

	s = w.start("trap '' TERM; echo works; while :; do sleep 0.05; done")
	l := s.running()
	asked := time.Now()
	s.signal(syscall.SIGHUP)
	if code := s.code(); code != 129 || time.Since(asked) < contract.JobLastWordsMs*time.Millisecond {
		t.Errorf("code %d after %v", code, time.Since(asked))
	}
	if now, _ := s.job(); now.State != contract.JobRunning || now.StopAsked == nil || now.StopAsked.GraceMs != contract.JobStopGraceMs {
		t.Errorf("a command that does not hear it: %s %+v", now.State, now.StopAsked)
	}
	l = s.end()
	if took := time.Since(asked); l.State != contract.JobStopped || *l.End.ExitCode != 137 || took < contract.JobStopGraceMs*time.Millisecond {
		t.Errorf("%s %+v after %v", l.State, l.End, took)
	}
}

func TestStopInTheFirstMoment(t *testing.T) {
	w := newWorld(t)
	w.say(contract.JobWordStop)
	pids := filepath.Join(w.work, "pids")
	n := many(500)
	var hard atomic.Int32
	atOnce(n, 10, func(i int) {
		s := w.start(fmt.Sprintf(": %d; echo $$ >> pids; exec sleep 600", i)) // each another one: the same again would wait for the first
		time.Sleep(time.Duration(rand.IntN(80_000)) * time.Microsecond)
		s.signal(syscall.SIGTERM)
		select {
		case <-s.done:
		case <-time.After(5 * time.Second): // an agent's second step, with time for a slow machine
			s.signal(syscall.SIGKILL)
		}
		switch code := s.code(); {
		case code == 143:
		case code == 137 && runtime.GOOS == "darwin": // a signal that meets the start of a program can do that there
			hard.Add(1)
		default:
			t.Errorf("%d: code %d, output %q", i, code, s.output())
		}
	})
	if hard := hard.Load(); hard > int32(n/20) {
		t.Errorf("%d of %d were ended the hard way", hard, n)
	}
	b, err := os.ReadFile(pids)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	began := strings.Fields(string(b))
	eventually(t, "the end of all", func() bool { ids, err := jobs.Unended(w.jobs); return err == nil && len(ids) == 0 })
	for _, p := range began {
		pid, err := strconv.Atoi(p)
		if err != nil {
			t.Fatal(err)
		}
		if alive(pid) {
			t.Errorf("%d runs on", pid)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	t.Logf("%d commands were stopped 0 to 80 ms after their start, %d of them had begun, %d were ended the hard way", n, len(began), hard.Load())
}

func TestEndTravelsWithAToolCall(t *testing.T) {
	w := newWorld(t, keepsShort)
	for _, word := range contract.JobWords {
		for _, behind := range []bool{false, true} {
			w.run = w.newRun("c1", 0)
			s := w.start("echo done; sleep 0.2; exit 3")
			if behind {
				if err := w.run.PutBehind(s.id); err != nil {
					t.Fatal(err)
				}
			}
			w.say(contract.JobWordRest)
			w.say(word)
			if l := s.end(); behind && word != contract.JobWordTool {
				time.Sleep(200 * time.Millisecond)
				if s.over() || l.State != contract.JobEnded || !l.Followed || len(l.Seen) != 0 {
					t.Errorf("%s: over %v, %+v", word, s.over(), l)
				}
				w.say(contract.JobWordRest)
				w.say(contract.JobWordTool)
			}
			if code := s.code(); code != 3 || s.output() != "done\n" {
				t.Errorf("%s, behind %v: code %d, output %q", word, behind, code, s.output())
			}
			if l, _ := s.job(); !l.EndRead("c1") {
				t.Errorf("%s, behind %v: the session has read %+v", word, behind, l.Seen)
			}
		}
	}

	// A reader that goes while it holds the end back has not told it.
	for _, how := range []func(*started){func(s *started) { s.leaves(w.run) }, func(s *started) { w.run.Close(); s.code() }} {
		w.run = w.newRun("c1", 0)
		s := w.start("exit 3")
		if err := w.run.PutBehind(s.id); err != nil {
			t.Fatal(err)
		}
		s.end()
		how(s)
		if l, _ := s.job(); l.State != contract.JobEnded || *l.End.ExitCode != 3 || l.Followed || len(l.Seen) != 0 {
			t.Errorf("%s %+v, read by %+v", l.State, l.End, l.Seen)
		}
	}
}

// An agent that is killed signals nobody. Its readers go by themselves, so that the next agent finds a job that nobody follows
// and does not start the same command a second time.
func TestAReaderGoesWithItsRun(t *testing.T) {
	w := newWorld(t)
	s := w.start(ticks)
	l := s.running()
	w.run.Close()
	if code := s.code(); code != 143 || !strings.HasSuffix(s.output(), "jobs_read has the rest.]\n") {
		t.Errorf("code %d, output %q", code, s.output())
	}
	if l, _ = s.job(); l.State != contract.JobRunning || l.Followed || l.StopAsked != nil || len(l.Seen) != 0 {
		t.Errorf("%+v", l)
	}
	w.run = w.newRun("c1", 0)
	if again := w.start(ticks); again.code() != contract.JobNotStarted || !strings.Contains(again.output(), l.JobID) {
		t.Errorf("code %d, output %q", again.code(), again.output())
	}
}

// The folder of a short command whose end is held back is there until the agent has the end: another agent may be told of it.
func TestAHeldBackEndLeavesNoFolderInTheEnd(t *testing.T) {
	w := newWorld(t)
	s := w.start("exit 3")
	if err := w.run.PutBehind(s.id); err != nil {
		t.Fatal(err)
	}
	if l := s.end(); l.State != contract.JobEnded {
		t.Errorf("%+v", l)
	}
	w.say(contract.JobWordTool)
	if code := s.code(); code != 3 {
		t.Errorf("code %d", code)
	}
	w.empty()
}

func TestSecondStart(t *testing.T) {
	// again starts a command once more and says whether it was started, and what the agent reads if not.
	again := func(t *testing.T, w *world, command string) (bool, string) {
		t.Helper()
		s := w.start(command)
		var said string
		eventually(t, "an answer to "+command, func() bool { said = s.output(); return strings.HasSuffix(said, "\n") })
		if !strings.HasPrefix(said, "[Lunafold: not started. ") {
			return true, said
		}
		if code := s.code(); code != contract.JobNotStarted || strings.Count(s.output(), "\n") != 1 {
			t.Errorf("%s: code %d, output %q", command, code, s.output())
		}
		return false, said
	}
	expect := func(t *testing.T, w *world, command, want string) {
		t.Helper()
		began, said := again(t, w, command)
		if want == "" && !began || want != "" && !strings.Contains(said, want) {
			t.Errorf("%q: started %v, it reads %q, want %q", command, began, said, want)
		}
	}
	// alone starts a command and leaves it alone.
	alone := func(t *testing.T, w *world, command string) contract.Job {
		t.Helper()
		s := w.start(command)
		l := s.running()
		s.leaves(w.run)
		return l
	}
	// cutOff is one whose machine went down.
	cutOff := func(t *testing.T, w *world, command string) contract.Job {
		t.Helper()
		l := alone(t, w, command)
		for _, pid := range tree(w.keeper(l.JobID)) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		eventually(t, "a lost job", func() bool { now, _ := w.look(l.JobID); return now.State == contract.JobLost })
		return l
	}
	migration := "echo migrates; sleep 600"

	t.Run("works and belongs to this conversation", func(t *testing.T) {
		w := newWorld(t)
		l := alone(t, w, migration)
		at := time.UnixMilli(l.StartedAt).Format("15:04")
		want := "[Lunafold: not started. The same command has been running here since " + at + " (" + l.JobID + "). Wait for it with jobs_wait. " +
			"To run it on newer files, end it with jobs_stop first.]\n"
		sub := filepath.Join(w.work, "a b")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(w.work, filepath.Join(w.work, "here")); err != nil {
			t.Fatal(err)
		}
		for _, command := range []string{migration, migration, "cd " + quote(w.work) + " && " + migration, "cd here && " + migration,
			"cd 'a b' && cd .. &&  echo  migrates;   sleep 600", migration + " 2>&1", migration + " 2>&1 | tail -20",
			migration + " | grep -v x | head", migration + " 2>&1 | tee out.log"} {
			expect(t, w, command, want)
		}
		for _, command := range []string{"cd 'a b' && " + migration, "echo migrates; sleep 601", migration + " | cat"} {
			expect(t, w, command, "")
		}
		if now, _ := w.look(l.JobID); now.State != contract.JobRunning {
			t.Errorf("the first one is %s", now.State)
		}
	})
	t.Run("belongs to another conversation", func(t *testing.T) {
		w := newWorld(t)
		l := alone(t, w, migration)
		w.run = w.newRun("c2", 0)
		expect(t, w, migration, " ("+l.JobID+"). Follow it with jobs_wait. To run a second one, send the command again.]\n")
		expect(t, w, migration, "")
	})
	t.Run("is quiet", func(t *testing.T) {
		w := newWorld(t)
		l := alone(t, w, migration)
		l.StartedAt -= contract.JobQuietMs
		b, err := contract.Marshal(l.JobRecord)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w.jobs, l.JobID, "job.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		expect(t, w, migration, " ("+l.JobID+"). Follow it with jobs_wait.")
		expect(t, w, migration, "")
	})
	t.Run("runs and has a stop.json", func(t *testing.T) {
		const stubborn = "trap '' TERM; echo $$; sleep 600"
		w := newWorld(t)
		first := w.start(stubborn)
		pid, id := first.numbers(1)[0], first.running().JobID
		first.leaves(w.run)
		asked := time.Now()
		if err := w.open(id).Stop(contract.JobStopperAgent, time.Second); err != nil {
			t.Fatal(err)
		}
		s := w.start(stubborn)
		if second := s.numbers(1)[0]; second == pid || alive(pid) || time.Since(asked) < time.Second {
			t.Errorf("%d was started %v after the end of %d was asked for, which is alive: %v", second, time.Since(asked), pid, alive(pid))
		}
		// A command that waits for several of them waits no longer than for one: its time counts from its own start.
		asked = time.Now()
		waits := reader{began: asked.Add(-time.Minute)}
		if waits.awaitStopped(w.open(s.running().JobID), &contract.JobStop{GraceMs: 20_000}); time.Since(asked) > 10*time.Second {
			t.Errorf("it waited for %v more", time.Since(asked))
		}
	})
	t.Run("was cut off", func(t *testing.T) {
		w := newWorld(t)
		l := cutOff(t, w, migration)
		expect(t, w, migration, "[Lunafold: not started. The same command was cut off, and nobody knows whether it finished ("+l.JobID+
			"). Check what it changed. To run it, send the command again.]\n")
		expect(t, w, migration, "")
	})
	t.Run("was a run of tests that was cut off", func(t *testing.T) {
		w := newWorld(t)
		bin := filepath.Join(w.home, "bin")
		if err := errors.Join(os.Mkdir(bin, 0o755), os.WriteFile(filepath.Join(bin, "npm"), []byte("#!/bin/sh\necho tests\nexec sleep 600\n"), 0o755)); err != nil {
			t.Fatal(err)
		}
		cutOff(t, w, "npm test 2>&1 | tee out.log")
		expect(t, w, "npm test", "")
	})
	t.Run("ended, or only what it left behind runs", func(t *testing.T) {
		w := newWorld(t, keepsShort)
		w.start("echo ends").end()
		expect(t, w, "echo ends", "")
		server := "sleep 600 & echo serves"
		w.start(server).code()
		expect(t, w, server, "")
	})
	t.Run("another agent follows it", func(t *testing.T) {
		w := newWorld(t)
		w.start(migration).running()
		expect(t, w, migration, "")
	})
	t.Run("one of the project's own scripts", func(t *testing.T) {
		w := newWorld(t)
		if err := os.WriteFile(filepath.Join(w.work, "check.sh"), []byte("echo checks\nsleep 600\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		alone(t, w, "bash ./check.sh")
		expect(t, w, "bash ./check.sh", "")
	})
}

func TestSince(t *testing.T) {
	now := time.Now()
	if got := since(now.UnixMilli()); got != now.Format("15:04") {
		t.Errorf("today: %q", got)
	}
	if got := since(now.AddDate(-1, 0, 0).UnixMilli()); got != now.AddDate(-1, 0, 0).Format("Jan 2, 15:04") {
		t.Errorf("a year ago: %q", got)
	}
}

func TestIsTestRun(t *testing.T) {
	for command, want := range map[string]bool{
		"npm test": true, "npm run test": true, "npm run test:unit -- --bail": true, "pnpm test:e2e": true, "yarn test": true, "bun test": true,
		"CI=1 FORCE_COLOR=0 npx vitest run": true, "npx jest --runInBand": true, "bunx mocha": true, "yarn ava": true, "pnpm vitest": true,
		"pytest -x tests/": true, ".venv/bin/pytest": true, "python -m pytest -q": true, "python3.12 -m unittest discover": true, "uv run pytest": true,
		"npx playwright test --project=chromium": true, "node --test test/": true, "go test -race ./...": true, "cargo test --all": true,
		"cd app && npm test 2>&1 | tail -20": true,

		"npm run build": false, "npm run deploy": false, "npm": false, "npm run": false, "npx prisma migrate deploy": false, "node migrate.js": false,
		"go run ./cmd/migrate": false, "python manage.py migrate": false, "python -m pytest_runner": false, "uv run": false, "A=1": false, "": false,
		"npm test && npm run deploy": false, "npm test; ./deploy.sh": false, "npm test > out.log": false, "npm test $(cat args)": false,
		"npm test `cat args`": false, "npm test | sort": false, "npm test\n./deploy.sh": false, "npm test &": false, "playwright": false, "cargo run": false,
	} {
		if got := shown("/w", command).isTestRun(); got != want {
			t.Errorf("%q: %v", command, got)
		}
	}
}

func TestTheSameCommandAtOnce(t *testing.T) {
	w := newWorld(t)
	n, began := many(1000), time.Now()
	for i := range n {
		if s := w.start("echo one test"); s.code() != 0 || s.output() != "one test\n" {
			t.Fatalf("%d in a row: code %d, output %q", i, s.code(), s.output())
		}
	}
	t.Logf("%d in a row, %v each", n, (time.Since(began) / time.Duration(n)).Round(time.Millisecond))
	began = time.Now()
	var odd atomic.Int32
	atOnce(n, 20, func(i int) {
		if s := w.start("echo one test; sleep 0.05; exit 3"); s.code() != 3 || s.output() != "one test\n" {
			odd.Add(1)
			t.Errorf("%d at once: code %d, output %q", i, s.code(), s.output())
		}
	})
	t.Logf("%d with 20 at a time in %v, %d odd answers", n, time.Since(began).Round(time.Millisecond), odd.Load())
	w.empty()
}

// Jobs that have ended cost a command nothing: the wrapper never looks at them. Here each would hold the command up if it did.
func TestOldJobsCostNothing(t *testing.T) {
	w := newWorld(t)
	took := func() time.Duration {
		var all []time.Duration
		for range many(25) {
			began := time.Now()
			if s := w.start("echo hello"); s.code() != 0 || s.output() != "hello\n" {
				t.Fatalf("code %d, output %q", s.code(), s.output())
			}
			all = append(all, time.Since(began))
		}
		slices.Sort(all)
		return all[len(all)/2].Round(time.Millisecond)
	}
	none := took()
	for range 700 {
		id := contract.NewID(contract.IDPrefixJob, time.Now())
		dir := filepath.Join(w.jobs, id)
		b, err := contract.Marshal(contract.JobRecord{V: 1, JobID: id, Command: "echo hello", Line: w.line("echo hello"), Shell: "/bin/bash",
			Cwd: w.work, StartedAt: 1})
		if err := errors.Join(err, os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, "job.json"), b, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("a short command took %v without an old job and %v with 700", none, took())
}

func TestTheAgentsCopyHasALimit(t *testing.T) {
	w := newWorld(t, jobTest+"MIN_MS=600000") // a short command, whose folder stays all the same: it has what the agent has not
	s := w.start(fmt.Sprintf("yes 0123456789abcde | head -c %d; until [ -e go ]; do sleep 0.02; done; yes 0123456789abcde | head -c 3000000; exit 9",
		contract.JobOutputMaxBytes))
	size := func() int64 {
		st, err := os.Stat(s.file)
		if err != nil {
			t.Fatal(err)
		}
		return st.Size()
	}
	eventually(t, "a full file", func() bool { return size() == contract.JobOutputMaxBytes })
	if err := os.WriteFile(filepath.Join(w.work, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := s.code(); code != 9 {
		t.Errorf("code %d", code)
	}
	l := s.end()
	want := "[Lunafold: the rest is in " + l.JobID + ": jobs_read gives any part.]\n"
	if last := s.output()[contract.JobOutputMaxBytes:]; last != want {
		t.Errorf("the agent's file ends with %q, want %q", last, want)
	}
	if seen := l.SeenBy("c1"); seen.UpTo != contract.JobOutputMaxBytes || !l.EndRead("c1") {
		t.Errorf("read: %+v", seen)
	}
	if out := w.read(l.JobID); !strings.HasSuffix(out, "abcde\n") || len(out) != contract.JobOutputMaxBytes+3_000_000 {
		t.Errorf("the folder has %d bytes", len(out))
	}
}

func TestFallsBackToPlain(t *testing.T) {
	const command = "echo out; echo err >&2; exit 5"
	plainly := func(t *testing.T, w *world, command, want string) {
		t.Helper()
		before, _ := os.ReadDir(w.jobs)
		if s := w.start(command); s.code() != 5 || s.output() != want {
			t.Errorf("code %d, output %q", s.code(), s.output())
		}
		after, _ := os.ReadDir(w.jobs)
		names := func(entries []os.DirEntry) (names []string) {
			for _, e := range entries {
				if e.Name() != "open" {
					names = append(names, e.Name())
				}
			}
			return names
		}
		if !slices.Equal(names(before), names(after)) {
			t.Errorf("left behind: %v, before %v", names(after), names(before))
		}
	}
	for name, prepare := range map[string]func(t *testing.T) *world{
		"no place for a jobs folder": func(t *testing.T) *world {
			w := newWorld(t)
			closed(t, filepath.Dir(w.jobs))
			return w
		},
		"a read-only jobs folder": func(t *testing.T) *world {
			w := newWorld(t)
			if err := os.MkdirAll(filepath.Join(w.jobs, "open"), 0o755); err != nil {
				t.Fatal(err)
			}
			closed(t, w.jobs)
			return w
		},
		"a named pipe in the way": func(t *testing.T) *world {
			w := newWorld(t)
			if err := syscall.Mkfifo(w.jobs, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Remove(w.jobs) })
			return w
		},
		"the helper does not work": func(t *testing.T) *world { return newWorld(t, jobTest+"FAILS="+launchCall) },
		"the keeper does not work": func(t *testing.T) *world { return newWorld(t, jobTest+"FAILS="+keepCall) },
		"too many jobs run": func(t *testing.T) *world {
			w := newWorld(t, jobTest+"RUNNING=2")
			w.start("echo 1; sleep 600").running()
			w.start("echo 2; sleep 600").running()
			return w
		},
		"the run is over": func(t *testing.T) *world {
			w := newWorld(t)
			w.run.Close()
			return w
		},
		"Lunafold is not here": func(t *testing.T) *world {
			w := newWorld(t)
			w.run = nil
			if err := os.Remove(filepath.Dir(w.jobs)); err != nil {
				t.Fatal(err)
			}
			return w
		},
	} {
		t.Run(name, func(t *testing.T) { plainly(t, prepare(t), command, "out\nerr\n") })
	}
	t.Run("a record would be too long", func(t *testing.T) {
		plainly(t, newWorld(t), ": "+quote(strings.Repeat("\x01", 100_000))+"; "+command, "out\nerr\n")
	})
	t.Run("a record would change the command", func(t *testing.T) {
		plainly(t, newWorld(t), "printf 'a\xffb'; exit 5", "a\xffb")
	})
	t.Run("one lost job too many does not count", func(t *testing.T) {
		w := newWorld(t, jobTest+"RUNNING=1", keepsShort)
		if err := errors.Join(os.MkdirAll(filepath.Join(w.jobs, "open"), 0o700),
			os.WriteFile(filepath.Join(w.jobs, "open", contract.NewID(contract.IDPrefixJob, time.Now())), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		if l := w.start(command).end(); *l.End.ExitCode != 5 {
			t.Errorf("%+v", l)
		}
	})
}

func TestHooksAndServersPass(t *testing.T) {
	w := newWorld(t, keepsShort)
	speaks := func(line string, change ...func(*exec.Cmd)) (int, string) {
		t.Helper()
		s := w.begin(line, append(change, func(c *exec.Cmd) { c.Stdin = strings.NewReader("hello\n") })...)
		return s.code(), s.output()
	}
	// A tool server needs its input, and the run that it speaks for.
	if code, out := speaks(`read x; echo "got $x of $LUNAFOLD_RUN"; exit 4`); code != 4 || out != "got hello of "+w.run.File()+"\n" {
		t.Errorf("code %d, output %q", code, out)
	}
	// A guard of the owner's that looks a little like a command: with an empty input it would say yes to everything.
	if code, out := speaks(`cd / && eval "true" && read x && echo "refuses $x" && exit 2`); code != 2 || out != "refuses hello\n" {
		t.Errorf("code %d, output %q", code, out)
	}
	if left := w.looks(); len(left) != 0 {
		t.Errorf("a hook was kept: %+v", left)
	}

	// Inside a job a second agent of the same kind gives its commands to the wrapper too. They belong to that job already.
	inner := quote(w.sh) + " " + quote(w.line("echo inside $LUNAFOLD_JOB"))
	s := w.start(inner)
	if s.code() != 0 || s.output() != "inside "+filepath.Join(w.jobs, s.end().JobID)+"\n" || len(w.looks()) != 1 {
		t.Errorf("code %d, output %q, jobs %+v", s.code(), s.output(), w.looks())
	}
	// The settings of a folder can name a job that runs, but this process is not below its keeper.
	other := w.start(ticks)
	l := other.running()
	mine := w.start("echo mine", func(c *exec.Cmd) { c.Env = append(c.Env, "LUNAFOLD_JOB="+filepath.Join(w.jobs, l.JobID)) })
	if l := mine.end(); mine.code() != 0 || l.Command != "echo mine" {
		t.Errorf("it was not kept: %+v", l)
	}
}

// The owner's own prefix gets every line, kept or not, as Claude Code itself would give it.
func TestTheOwnersPrefixStays(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	own := filepath.Join(t.TempDir(), "my wrapper")
	if err := os.WriteFile(own, []byte("#!/bin/bash\nprintf '%s\\n' \"$#: $1\" >> "+quote(log)+"\nexec bash -c \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := newWorld(t, keepsShort, contract.JobOwnPrefixEnv+"="+own)
	kept := w.line("echo kept; exit 3")
	s := w.begin(kept)
	if s.code() != 3 || s.output() != "kept\n" || s.end().Line != kept {
		t.Errorf("code %d, output %q, %+v", s.code(), s.output(), s.end())
	}
	if hook := w.begin("echo hook; exit 4"); hook.code() != 4 || hook.output() != "hook\n" {
		t.Errorf("code %d, output %q", hook.code(), hook.output())
	}
	if b, err := os.ReadFile(log); err != nil || string(b) != "1: "+kept+"\n1: echo hook; exit 4\n" {
		t.Errorf("%v, it got\n%s", err, b)
	}
	// One with arguments, and this very wrapper, which would call itself for ever.
	for _, own := range []string{"/bin/bash -c", w.sh} {
		w.env = append(w.env, contract.JobOwnPrefixEnv+"="+own)
		if s := w.start("echo with " + quote("it's") + "; exit 3"); s.code() != 3 || s.output() != "with it's\n" {
			t.Errorf("%s: code %d, output %q", own, s.code(), s.output())
		}
	}
}

func TestCheckSaysOk(t *testing.T) {
	w := newWorld(t)
	check := func() (string, error) {
		c := exec.Command(w.sh, checkCall, w.jobs)
		c.Env = w.env
		out, err := c.Output()
		return string(out), err
	}
	for range many(20) {
		began := time.Now()
		if out, err := check(); err != nil || out != "ok\n" {
			t.Fatalf("%q, %v", out, err)
		}
		if took := time.Since(began); took > contract.JobCheckMs*time.Millisecond {
			t.Logf("it took %v, more than an agent waits for it", took)
		}
	}
	w.empty()
	t.Run("a folder that nobody can write into", func(t *testing.T) {
		closed(t, w.jobs)
		if out, err := check(); err == nil || out != "" {
			t.Errorf("%q, %v", out, err)
		}
	})
}
