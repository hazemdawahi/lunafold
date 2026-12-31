//go:build !windows

package starts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// The whole way with the real lunafold-sh: one command, a note without it, and the proof that its results left.
func TestAStartBecomesAJob(t *testing.T) {
	w := newWorld(t)
	defer w.cleanJobs()
	var log bytes.Buffer
	w.logTo(&log)
	w.begin()
	m := w.msg()
	m.Command = `echo ran >> "$STARTS"; echo "SECRETWORD $PWD"; exit 3`
	m.Git = &contract.GitAuthor{Name: "Mona", Email: "mona@example.com"}
	if r := w.ask(m); r.State != contract.JobStartWaits || r.Waits != files || r.StartedAt == nil {
		t.Fatalf("the answer is %+v", r)
	}
	eventually(t, "the end of the job", func() bool { s, _ := w.s.Of(m.JobID); return s.EndSeq == 9 })
	w.ran(1)
	for range 3 {
		if r := w.ask(m); r.State != contract.JobStartRuns || r.JobID != m.JobID {
			t.Fatalf("the same id again: %+v", r)
		}
	}
	if s, ok := w.s.Of(m.JobID); !ok || s.From != m.From {
		t.Fatalf("the start is %+v, %v", s, ok)
	}
	if ok, err := w.s.Cancel(context.Background(), m.JobID, contract.JobStopperOwner); ok || err != nil {
		t.Fatal("a job was ended as a start", err)
	}
	if _, ok := w.s.Said(context.Background(), m.JobID, time.Minute); ok || len(w.s.List()) != 0 || w.s.Waiting() != 0 || len(w.s.Folders()) != 0 {
		t.Fatal("the job is a start still")
	}
	list, err := w.o.Store.List(context.Background())
	if err != nil || len(list) != 1 || list[0].End == nil || *list[0].End.ExitCode != 3 || list[0].RunID != nil || list[0].Agent != nil {
		t.Fatalf("the store has %+v, %v", list, err)
	}
	w.end()
	b, err := os.ReadFile(w.s.path(m.JobID))
	must(t, err)
	st, err := os.Stat(w.s.path(m.JobID))
	must(t, err)
	for _, word := range []string{"SECRETWORD", "mona", "STARTS="} {
		if strings.Contains(string(b), word) || strings.Contains(log.String(), word) {
			t.Errorf("%s stands in the note or the log: %s\n%s", word, b, &log)
		}
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("the note has mode %v", st.Mode())
	}
}

// Everything that could be started twice comes at the same moment.
func TestTwoEqualStarts(t *testing.T) {
	for i := range 50 {
		w := newWorld(t)
		w.applied = 0
		s, err := New(w.o)
		must(t, err)
		w.s = s
		a, b := w.msg(), w.msg()
		if i%2 == 0 {
			b.JobID = a.JobID // the caller sends it again
		}
		var all sync.WaitGroup
		var r [2]contract.JobStartResult
		for i, m := range []*contract.JobStartMsg{a, b} {
			all.Go(func() { r[i], _ = w.handle(m) })
		}
		all.Wait()
		if s.Waiting() != 1 {
			t.Fatalf("%d wait", s.Waiting())
		}
		if i%2 == 0 {
			if r[0].State != contract.JobStartWaits || r[1].State != contract.JobStartWaits {
				t.Fatalf("the same id: %+v", r)
			}
			continue
		}
		if r[0].State != contract.JobStartWaits {
			r[0], r[1] = r[1], r[0]
		}
		if r[0].State != contract.JobStartWaits || r[1].Why != contract.JobStartSame || r[1].JobID != r[0].JobID || r[1].Waits != files {
			t.Fatalf("two ids: %+v", r)
		}
	}
}

func TestRefused(t *testing.T) {
	outside := t.TempDir()
	for name, c := range map[string]struct {
		change func(*world, *contract.JobStartMsg)
		why    contract.JobStartWhy
	}{
		"off here":           {func(w *world, _ *contract.JobStartMsg) { w.allowed = false }, contract.JobStartOffHere},
		"no such space":      {func(_ *world, m *contract.JobStartMsg) { m.SpaceID = "spc_01m4ct3ve8hmpcbsmmqz5y9jya" }, contract.JobStartSpace},
		"above the space":    {func(_ *world, m *contract.JobStartMsg) { m.Cwd = "../dev" }, contract.JobStartFolder},
		"an absolute folder": {func(_ *world, m *contract.JobStartMsg) { m.Cwd = "/tmp" }, contract.JobStartFolder},
		"a file as the folder": {func(w *world, m *contract.JobStartMsg) {
			m.Cwd = "f"
			_ = os.WriteFile(filepath.Join(w.space, "f"), nil, 0o644)
		}, contract.JobStartFolder},
		"a link that leads out": {func(w *world, m *contract.JobStartMsg) {
			m.Cwd = "out"
			_ = os.Symlink(outside, filepath.Join(w.space, "out"))
		}, contract.JobStartFolder},
		"a folder below that link": {func(w *world, m *contract.JobStartMsg) {
			m.Cwd = "out/x"
			_ = os.Symlink(outside, filepath.Join(w.space, "out"))
		}, contract.JobStartFolder},
		"no command":             {func(_ *world, m *contract.JobStartMsg) { m.Command = " \n" }, contract.JobStartCommand},
		"a command with escapes": {func(_ *world, m *contract.JobStartMsg) { m.Command = "echo \x1b[2J" }, contract.JobStartCommand},
		"a long command": {func(_ *world, m *contract.JobStartMsg) {
			m.Command = strings.Repeat("ö", contract.RunCommandMaxChars+1)
		}, contract.JobStartCommand},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s, err := New(w.o)
			must(t, err)
			w.s = s
			m := w.msg()
			c.change(w, m)
			if r := w.ask(m); r.State != contract.JobStartRefused || r.Why != c.why || r.StartedAt != nil {
				t.Fatalf("the answer is %+v", r)
			}
			// Only its id is left, on the disk too, and it starts nothing any more.
			b, err := os.ReadFile(s.path(m.JobID))
			if left, _ := os.ReadDir(w.notes); err != nil || len(left) != 1 || s.Waiting() != 0 || len(s.List()) != 0 || len(s.Folders()) != 0 ||
				!strings.Contains(string(b), `"by":"`+laptop+`"`) || strings.Contains(string(b), "echo") || len(b) > 1000 {
				t.Fatalf("left are %v, and the note is %s, %v", left, b, err)
			}
		})
	}
	t.Run("a command that is no text", func(t *testing.T) { // nobody can sign one, and a text with it in it is changed
		w := newWorld(t)
		s, err := New(w.o)
		must(t, err)
		w.s = s
		m := w.sign(w.msg())
		m.Signed.Text = strings.Replace(m.Signed.Text, "echo", "echo \xff", 1)
		if _, err := s.Handle(context.Background(), m); !contract.IsCode(err, contract.CodeForbidden) || runs("echo \xff") {
			t.Fatal(err)
		}
	})
	t.Run("jobs that cannot be read", func(t *testing.T) { // that is no refusal: nobody could note it for certain
		w := newWorld(t)
		s, err := New(w.o)
		must(t, err)
		w.s = s
		must(t, os.RemoveAll(w.jobs))
		must(t, os.WriteFile(w.jobs, nil, 0o600))
		if r, err := w.handle(w.msg()); !contract.IsCode(err, contract.CodeUnavailable) || s.Waiting() != 0 {
			t.Fatalf("the answer is %+v, %v", r, err)
		}
		if left, _ := os.ReadDir(w.notes); len(left) != 0 {
			t.Fatalf("something is left: %v", left)
		}
	})
	t.Run("a longest command and a folder that is not there yet", func(t *testing.T) {
		w := newWorld(t)
		s, err := New(w.o)
		must(t, err)
		w.s = s
		m := w.msg()
		m.Command, m.Cwd = "a\tb\n"+strings.Repeat("ö", contract.RunCommandMaxChars-4), "later/on"
		if r := w.ask(m); r.State != contract.JobStartWaits {
			t.Fatalf("the answer is %+v", r)
		}
	})
	t.Run("too many", func(t *testing.T) {
		w := newWorld(t)
		s, err := New(w.o)
		must(t, err)
		w.s = s
		for i := range contract.RunsWaitingMax + 1 {
			m := w.msg()
			m.Command += strings.Repeat(" ", i)
			r := w.ask(m)
			if i < contract.RunsWaitingMax && r.State != contract.JobStartWaits || i == contract.RunsWaitingMax && r.Why != contract.JobStartFull {
				t.Fatalf("the answer %d is %+v", i, r)
			}
		}
	})
	t.Run("an id that is none", func(t *testing.T) {
		w := newWorld(t)
		s, err := New(w.o)
		must(t, err)
		w.s = s
		m := w.msg()
		m.JobID = "../../x"
		if _, err := w.handle(m); contract.CodeOf(err) != contract.CodeForbidden {
			t.Fatal(err)
		}
	})
	t.Run("a note that cannot be read", func(t *testing.T) {
		w := newWorld(t)
		m := w.msg()
		must(t, os.MkdirAll(w.notes, 0o700))
		must(t, os.WriteFile(filepath.Join(w.notes, m.JobID+".json"), []byte("{"), 0o600))
		must(t, os.WriteFile(filepath.Join(w.notes, m.JobID+".json"+newNote), []byte("{"), 0o600))
		s, err := New(w.o)
		must(t, err)
		w.s = s
		if _, err := w.handle(m); contract.CodeOf(err) != contract.CodeUnavailable {
			t.Fatal(err)
		}
		if left, _ := os.ReadDir(w.notes); len(left) != 1 {
			t.Fatalf("the half of a write stays: %v", left)
		}
	})
}

// The same command that runs here already is not started beside itself, also when nobody of us started it.
func TestTheSameCommandRuns(t *testing.T) {
	w := newWorld(t)
	defer w.cleanJobs()
	w.begin()
	defer w.end()
	m := w.msg()
	m.Command = `echo ran >> "$STARTS"; sleep 1000; ` + strings.Repeat("ö", contract.JobToolChars/2)
	if r := w.ask(m); r.State != contract.JobStartWaits {
		t.Fatalf("the answer is %+v", r)
	}
	eventually(t, "the job", func() bool { return w.note(m.JobID).State == started })
	w.again()
	n := w.msg()
	n.Command = m.Command
	if r := w.ask(n); r.Why != contract.JobStartSame || r.JobID != m.JobID || r.Waits != "" {
		t.Fatalf("the answer is %+v", r)
	}
	n.JobID, n.Cwd = contract.NewID(contract.IDPrefixJob, time.Now()), "search-model/src" // the other id was refused for good
	if r := w.ask(n); r.State != contract.JobStartWaits {
		t.Fatalf("in another folder: %+v", r)
	}
	eventually(t, "the other job", func() bool { return w.note(n.JobID).State == started })
	if f := w.s.Folders(); len(f) != 2 {
		t.Fatalf("they work in %v", f)
	}
	w.ran(2)
	w.cleanJobs()
	eventually(t, "the end of both", func() bool { return len(w.s.Folders()) == 0 })
	n = w.msg()
	n.Command = m.Command
	if r := w.ask(n); r.State != contract.JobStartWaits {
		t.Fatalf("after its end: %+v", r)
	}
	eventually(t, "the last job", func() bool { return w.note(n.JobID).State == started })
	w.ran(3)
}

func TestShortAndStrangeCommands(t *testing.T) {
	t.Run("one of a few milliseconds", func(t *testing.T) {
		w := newWorld(t)
		w.begin()
		defer w.end()
		id := w.starts()
		eventually(t, "its end", func() bool { return w.note(id).EndSeq > 0 })
		w.ran(1)
	})
	t.Run("one that takes its own folder away", func(t *testing.T) {
		w := newWorld(t)
		w.begin()
		defer w.end()
		m := w.msg()
		m.Command = `echo ran >> "$STARTS"; rm -rf "$` + contract.JobEnv + `"`
		w.ask(m)
		eventually(t, "a lost job", func() bool { l := w.s.List(); return len(l) == 1 && l[0].Lost })
		if r := w.ask(m); r.State != contract.JobStartRuns {
			t.Fatalf("the same id again: %+v", r)
		}
		if s, _ := w.s.Of(m.JobID); s.EndSeq != 0 {
			t.Fatal("somebody proved the end of a job that nobody saw")
		}
		w.again()
		time.Sleep(3 * time.Second)
		w.ran(1)
	})
	for _, look := range []int{1, 2} {
		t.Run(fmt.Sprintf("one whose folder is just going at look %d", look), func(t *testing.T) {
			w := newWorld(t)
			m := w.msg()
			m.Command = `echo ran >> "$STARTS"; sleep 300`
			w.o.Store = &noLockStore{JobStore: w.o.Store, dir: filepath.Join(w.jobs, m.JobID), looks: look, then: os.RemoveAll}
			w.begin()
			defer w.end()
			w.ask(m)
			eventually(t, "a lost job", func() bool { l := w.s.List(); return len(l) == 1 && l[0].Lost })
			w.ran(1)
		})
	}
	t.Run("one that deletes only the lock of its keeper", func(t *testing.T) {
		w := newWorld(t)
		m := w.msg()
		m.Command = `echo ran >> "$STARTS"; sleep 4`
		w.o.Store = &noLockStore{JobStore: w.o.Store, dir: filepath.Join(w.jobs, m.JobID), looks: 1, then: func(string) error { return nil }}
		w.begin()
		defer w.end()
		w.ask(m)
		eventually(t, "its end", func() bool { return w.note(m.JobID).EndSeq > 0 })
		if n := w.note(m.JobID); n.Lost {
			t.Fatalf("it ended, and its note says lost: %+v", n)
		}
		w.ran(1)
	})
	for name, change := range map[string]func(*world){
		"a folder that goes at the last moment": func(w *world) {
			env := w.o.Place.Env
			w.o.Place.Env = func(ctx context.Context, s Start) ([]string, string, error) {
				must(t, os.RemoveAll(s.Dir))
				return env(ctx, s)
			}
		},
		"no lunafold-sh": func(w *world) {
			w.o.Shell = func(ctx context.Context, _ io.Reader, _ ...string) *exec.Cmd {
				return exec.CommandContext(ctx, "/nowhere/lunafold-sh")
			}
		},
		"a refusal with its reason": func(w *world) {
			w.o.Shell = func(ctx context.Context, _ io.Reader, _ ...string) *exec.Cmd {
				return exec.CommandContext(ctx, "/bin/sh", "-c", "echo '"+keeper.NotStarted+"'; echo 'fork/exec /bin/zsh: argument list too long'; exit 1")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			change(w)
			w.begin()
			defer w.end()
			id := w.starts()
			eventually(t, "its end", func() bool { return w.note(id).State == ended })
			text, why := "gpu-box could not start the command.", target
			switch {
			case strings.HasPrefix(name, "a folder"):
				text, why = "The folder search-model is not on gpu-box.", files
			case strings.HasPrefix(name, "a refusal"):
				text = "gpu-box could not start the command: fork/exec /bin/zsh: argument list too long."
			}
			w.notStarted(id, why, text)
		})
	}
	t.Run("a lunafold-sh that dies without a word", func(t *testing.T) {
		w := newWorld(t)
		w.o.Shell = func(ctx context.Context, _ io.Reader, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "/bin/sh", "-c", "exit 1")
		}
		w.begin()
		defer w.end()
		id := w.starts()
		eventually(t, "its end", func() bool { return w.note(id).State == ended })
		w.notStarted(id, unknown, "Nobody knows whether the command began: gpu-box was cut off while it started it.")
	})
}

// A job that writes much and ends at once: its results are proved last, once, after two tries that failed and a restart. What
// another job goes on writing does not count.
func TestTheProofOfTheEnd(t *testing.T) {
	t.Setenv("LUNAFOLD_TEST_HOOKS", "1")
	t.Setenv(testQuietEnv, "300")
	w := newWorld(t)
	defer w.cleanJobs()
	big := filepath.Join(w.space, "search-model", "model.bin")
	other := filepath.Join(w.space, "search-model", "other.log")
	var mu sync.Mutex
	var flushes []time.Time
	w.flush = func() (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		if flushes = append(flushes, time.Now()); len(flushes) <= 2 {
			return 0, errors.New("no connection")
		}
		return int64(len(flushes)), nil
	}
	w.fresh = func() (all []contract.FreshFile, err error) { // what changed in the last second is not told yet
		for _, p := range []string{big, other} {
			if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) < time.Second {
				all = append(all, contract.FreshFile{Path: p, Size: st.Size(), ChangedAt: st.ModTime().UnixMilli()})
			}
		}
		return all, nil
	}
	w.begin()
	m := w.msg()
	m.Command = `while :; do echo x >> other.log; sleep 0.1; done`
	w.ask(m)
	eventually(t, "the job that goes on", func() bool { return w.note(m.JobID).State == started })
	id := w.msg()
	id.Command = `echo ran >> "$STARTS"; head -c 200000000 /dev/zero > model.bin`
	w.ask(id)
	eventually(t, "two tries", func() bool { mu.Lock(); defer mu.Unlock(); return len(flushes) >= 2 })
	if s, _ := w.s.Of(id.JobID); s.EndSeq != 0 {
		t.Fatal("proved without a flush")
	}
	w.again()
	eventually(t, "the proof", func() bool { s, _ := w.s.Of(id.JobID); return s.EndSeq != 0 })
	st, err := os.Stat(big)
	must(t, err)
	if since := time.Since(st.ModTime()); since < time.Second || st.Size() != 200000000 {
		t.Fatalf("proved %s after the last byte of %d", since, st.Size())
	}
	mu.Lock()
	tries := len(flushes)
	mu.Unlock()
	w.again()
	time.Sleep(2 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	if len(flushes) != tries {
		t.Fatal("it is proved a second time")
	}
	if n := w.note(id.JobID); n.EndSeq != int64(tries) {
		t.Fatalf("the proof is %d after %d tries", n.EndSeq, tries)
	}
	w.end()
}

// An ordinary file that the hub did not take, such as when it is full, keeps the proof back.
func TestAFileThatStaysHere(t *testing.T) {
	t.Setenv("LUNAFOLD_TEST_HOOKS", "1")
	t.Setenv(testQuietEnv, "200")
	w := newWorld(t)
	w.pending = []string{"elsewhere/a.txt", "search-model/result.txt", "search-model/deleted.txt"}
	w.begin()
	defer w.end()
	m := w.msg()
	m.Command = "echo 1 > result.txt"
	w.ask(m)
	eventually(t, "its end", func() bool { return w.note(m.JobID).EndedAt != 0 })
	time.Sleep(time.Second)
	if w.note(m.JobID).EndSeq != 0 {
		t.Fatal("proved although a file stays")
	}
	set(w, &w.pending, []string{"elsewhere/a.txt", "search-model/deleted.txt"})
	eventually(t, "the proof", func() bool { return w.note(m.JobID).EndSeq != 0 })
}

// What a program of the project printed can hold a value of its .env files.
func TestNoSecretInAText(t *testing.T) {
	w := newWorld(t)
	must(t, os.WriteFile(filepath.Join(w.space, "search-model", ".env"), []byte("API_KEY=supersecretvalue123\n"), 0o600))
	w.setup = func(_ context.Context, _ Start, say func(State)) ([]string, error) {
		say(State{Text: "installing with supersecretvalue123"})
		return nil, &Ended{Why: setup, Text: "setup.sh failed: supersecretvalue123 is wrong."}
	}
	w.begin()
	defer w.end()
	m := w.msg()
	m.Command = "supersecretvalue123 run"
	w.ask(m)
	eventually(t, "its end", func() bool { return w.note(m.JobID).State == ended })
	b, err := json.Marshal([]any{w.note(m.JobID), w.s.List()})
	must(t, err)
	if strings.Contains(string(b), "supersecret") || !strings.Contains(string(b), "setup.sh failed") {
		t.Fatalf("it says %s", b)
	}
}

func TestTheHandler(t *testing.T) {
	w := newWorld(t)
	w.applied = 0
	s, err := New(w.o)
	must(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the connection is gone
	res, err := s.Take(ctx, w.sign(w.msg()))
	must(t, err)
	if r, err := res.(*wsclient.Deferred).Wait(context.Background()); err != nil || !strings.Contains(r.(contract.SignedAnswer).Answer.Text, `"state":"waits"`) {
		t.Fatal(r, err)
	}
	if _, err := s.Take(context.Background(), &contract.AckMsg{}); contract.CodeOf(err) != contract.CodeInvalidMessage {
		t.Fatal(err)
	}
	// A message that lay in the connection while this computer slept: the caller said long ago that nobody knows.
	for took, takes := range map[time.Duration]bool{contract.RunAskMs * time.Millisecond: true, contract.RunAskMs*time.Millisecond + 1: false, 9 * time.Hour: false} {
		m := w.msg()
		m.Command = took.String()
		res, err := s.Take(wsclient.WithOnWay(context.Background(), took), w.sign(m))
		if !takes {
			if contract.CodeOf(err) != contract.CodeUnavailable || s.Waiting() > 2 { // the first one, and the one in time
				t.Fatalf("after %v: %v, %v", took, res, err)
			}
			continue
		}
		must(t, err)
		if r, err := res.(*wsclient.Deferred).Wait(context.Background()); err != nil || !strings.Contains(r.(contract.SignedAnswer).Answer.Text, `"state":"waits"`) {
			t.Fatal(took, r, err)
		}
	}
}

// Who stops a start hears "stopped" only when no later program can begin it: the disk has its end, or nothing of it.
func TestAStopWithABadDisk(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	asleep := func(w *world) { w.missing = lacks(contract.DataWhyAsleep, 9) }
	comes := func(w *world) {
		set(w, &w.missing, func() (contract.DataMissing, error) { return contract.DataMissing{}, nil })
	}
	stop := func(w *world, id string) (bool, error) {
		return w.s.Cancel(context.Background(), id, contract.JobStopperOwner)
	}
	t.Run("it takes nothing at all", func(t *testing.T) {
		in(t, asleep, func(t *testing.T, w *world) {
			id := w.starts()
			after(time.Minute)
			must(t, errors.Join(os.Chmod(w.s.path(id), 0o400), os.Chmod(w.notes, 0o500)))
			defer os.Chmod(w.notes, 0o700)
			if ok, err := stop(w, id); ok || contract.CodeOf(err) != contract.CodeUnavailable {
				t.Fatalf("it says %v, %v", ok, err)
			}
			must(t, os.Chmod(w.notes, 0o700))
			if ok, err := stop(w, id); !ok || err != nil {
				t.Fatalf("with a good disk it says %v, %v", ok, err)
			}
			comes(w)
			w.again()
			after(time.Minute)
			w.notStarted(id, target, "It was stopped before it began.")
		})
	})
	full := func(t *testing.T, w *world, id string) (room func()) { // nothing new can be written, and what is there can go
		must(t, os.MkdirAll(filepath.Join(w.notes, id+".json"+newNote, "x"), 0o700))
		return func() { must(t, os.RemoveAll(filepath.Join(w.notes, id+".json"+newNote))) }
	}
	t.Run("it is full", func(t *testing.T) {
		in(t, asleep, func(t *testing.T, w *world) {
			id := w.starts()
			after(time.Minute)
			room := full(t, w, id)
			if ok, err := stop(w, id); !ok || err != nil {
				t.Fatalf("it says %v, %v", ok, err)
			}
			w.notStarted(id, target, "It was stopped before it began.")
			w.end()
			room()
			comes(w)
			w.begin()
			after(time.Minute)
			w.ran(0)
			if n := w.note(id); n.State != refused || n.Why != string(contract.JobStartOver) { // it still knows the id
				t.Fatalf("it is %s %s", n.State, n.Why)
			}
		})
	})
	t.Run("it is full, and has room again", func(t *testing.T) {
		in(t, asleep, func(t *testing.T, w *world) {
			id := w.starts()
			after(time.Minute)
			room := full(t, w, id)
			if ok, err := stop(w, id); !ok || err != nil {
				t.Fatalf("it says %v, %v", ok, err)
			}
			room()
			after(2 * time.Minute)
			w.again()
			w.notStarted(id, target, "It was stopped before it began.") // the next program knows why
		})
	})
	t.Run("it is full when the command would begin", func(t *testing.T) {
		in(t, nil, func(t *testing.T, w *world) {
			hold := make(chan struct{})
			w.s.o.Place.Env = func(context.Context, Start) ([]string, string, error) { <-hold; return nil, "", nil }
			id := w.starts()
			after(5 * time.Second)
			room := full(t, w, id)
			defer room()
			w.s.o.At = func(_, step string) {
				if step == launching {
					go func() {
						if ok, err := stop(w, id); !ok || err != nil {
							t.Errorf("it says %v, %v", ok, err)
						}
					}()
				}
			}
			close(hold)
			after(time.Hour)
			w.notStarted(id, target, "It was stopped before it began.")
		})
	})
}

func TestTheNameOfACommand(t *testing.T) {
	for command, want := range map[string]string{"python -u train.py --lr 3": "python", "cd x && FOO=1 pytest tests/a.py": "pytest tests/a.py", "npm run test": "npm run test",
		"curl https://a.b": "curl", "'x y'": "", "echo hi > out": "echo hi"} {
		if got := nameOf(command); got != want {
			t.Errorf("%q is %q, want %q", command, got, want)
		}
	}
}
