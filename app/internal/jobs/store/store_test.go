//go:build !windows

package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
)

func TestMain(m *testing.M) {
	storetest.Main()
	helpMain()
	os.Exit(m.Run())
}

func command(text string) contract.JobRecord {
	return contract.JobRecord{Command: text, Cwd: "/work/shop"}
}

func list(t *testing.T, s *Store) []contract.Job {
	t.Helper()
	all, err := s.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// job is what the store says of one job.
func job(t *testing.T, s *Store, id string) contract.Job {
	t.Helper()
	for _, j := range list(t, s) {
		if j.JobID == id {
			return j
		}
	}
	t.Fatalf("%s is not in the list", id)
	return contract.Job{}
}

func TestList(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jobs")
	var log bytes.Buffer
	s := New(dir, Options{Log: slog.New(slog.NewTextHandler(&log, nil))})
	if got := list(t, s); len(got) != 0 {
		t.Errorf("without a folder: %+v", got)
	}
	ago := func(d time.Duration) contract.JobRecord {
		rec := command("npm test")
		rec.StartedAt = time.Now().Add(-d).UnixMilli()
		return rec
	}
	lost := storetest.Put(t, dir, ago(5*time.Hour), "one\ntwo", nil)
	ended := storetest.Put(t, dir, ago(4*time.Hour), "ok 1\nnot ok 2\nok 3\nFAILED\n", storetest.Ended(time.Now(), 1))
	broken := storetest.Put(t, dir, ago(3*time.Hour), "", nil)
	if err := os.WriteFile(filepath.Join(dir, broken, "job.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	running := storetest.Start(t, dir, ago(2*time.Hour))
	running.Print("ok 1\nok")

	got := list(t, s)
	ids := []string{}
	for _, j := range got {
		ids = append(ids, j.JobID)
	}
	if want := []string{running.ID, ended, lost}; !slices.Equal(ids, want) {
		t.Fatalf("jobs %v, want %v", ids, want)
	}
	if j := got[0]; j.State != contract.JobRunning || j.Bytes != 7 || j.Lines != 1 || j.Failed || len(j.FailLines) != 0 {
		t.Errorf("the one that runs: %+v", j)
	}
	if j := got[1]; j.State != contract.JobEnded || !j.Failed || j.Lines != 4 || !slices.Equal(j.FailLines, []int64{2, 4}) || j.FailEnd != 26 {
		t.Errorf("the one that ended: %+v", j)
	}
	if j := got[2]; j.State != contract.JobLost || j.Failed || j.Lines != 2 {
		t.Errorf("the one that was lost: %+v", j)
	}

	running.Print(" 2\n")
	if j := job(t, s, running.ID); j.Lines != 2 || j.Bytes != 10 {
		t.Errorf("after one more line: %+v", j)
	}
	running.End(0)
	if j := job(t, s, running.ID); j.State != contract.JobEnded || j.Lines != 2 || j.Failed {
		t.Errorf("after its end: %+v", j)
	}
	if n := strings.Count(log.String(), "does not count"); n != 1 || !strings.Contains(log.String(), broken) {
		t.Errorf("the folder that does not count is in the log %d times:\n%s", n, &log)
	}
}

// An exit code of 0 is only the one of the last filter, so the output has the word (jobs.md §5).
func TestFailedBehindATail(t *testing.T) {
	s := New(t.TempDir(), Options{})
	good, bad := "10 passed\n", "x\n  1 failed, 9 passed\n"
	for _, c := range []struct {
		command, output string
		code            int64
		failed          bool
	}{
		{"npm test 2>&1 | tail -20", bad, 0, true},
		{"npm test 2>&1 | tail -20", good, 0, false},
		{"npm test | grep -v ok | tee out.txt", bad, 0, true},
		{"npm test | sort", bad, 0, false},
		{"npm test", bad, 0, false},
		{"npm test", good, 1, true},
	} {
		id := storetest.Put(t, s.jobs, command(c.command), c.output, storetest.Ended(time.Now(), c.code))
		if j := job(t, s, id); j.Failed != c.failed {
			t.Errorf("%s, exit code %d, %q: failed %v", c.command, c.code, c.output, j.Failed)
		}
	}
	n := int64(9)
	id := storetest.Put(t, s.jobs, command("train"), "", &contract.JobEnd{EndedAt: 1, Signal: &n})
	if j := job(t, s, id); !j.Failed {
		t.Errorf("a signal and no known exit code: %+v", j)
	}
	// Nobody knows the exit code of what ran on behind a command on a Mac: the output has the word then.
	for output, want := range map[string]bool{bad: true, good: false} {
		id := storetest.Put(t, s.jobs, command("train &"), output, &contract.JobEnd{EndedAt: 1})
		if j := job(t, s, id); j.Failed != want {
			t.Errorf("no known exit code and %q: failed %v", output, j.Failed)
		}
	}
}

// Whoever asks for the list gets no more than it takes to name the jobs, whatever the records say.
func TestTheListIsShort(t *testing.T) {
	s := New(t.TempDir(), Options{})
	long := strings.Repeat("a", 200_000)
	id := storetest.Put(t, s.jobs, command("echo "+long+" | tail -1"), "1 failed\n", storetest.Ended(time.Now(), 0))
	if j := job(t, s, id); j.Line != "" || len(j.Command) != contract.JobToolChars || j.Filter != "tail" || !j.Failed {
		t.Errorf("a line of %d bytes, a command of %d, filter %q, failed %v", len(j.Line), len(j.Command), j.Filter, j.Failed)
	}
	storetest.Put(t, s.jobs, contract.JobRecord{Command: "echo", Cwd: "/" + long + long}, "", storetest.Ended(time.Now(), 0))
	if all := list(t, s); len(all) != 1 {
		t.Errorf("a folder with a name of 400 KB counts: %d jobs", len(all))
	}
}

func TestReadNamesNoOtherFile(t *testing.T) {
	s := New(t.TempDir(), Options{})
	for _, id := range []string{"job_../../x", contract.NewID(contract.IDPrefixJob, time.Now()), ""} {
		if _, err := s.Read(t.Context(), id, contract.JobRead{}); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("%q: %v", id, err)
		}
		if err := s.Seen(t.Context(), id, "s1", contract.JobSeen{UpTo: 1}); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("seen %q: %v", id, err)
		}
	}
}

func TestStop(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "jobs"), Options{})
	one, two := storetest.Start(t, s.jobs, command("npm run dev")), storetest.Start(t, s.jobs, command("npm test"))
	if err := s.Stop(t.Context(), []string{one.ID}, contract.JobStopperOwner, time.Second); err != nil {
		t.Fatal(err)
	}
	if j := job(t, s, one.ID); j.State != contract.JobStopped || j.End.StoppedBy != contract.JobStopperOwner || j.StopAsked == nil {
		t.Errorf("the one that was meant: %+v", j)
	}
	if j := job(t, s, two.ID); j.State != contract.JobRunning {
		t.Errorf("the other one: %+v", j)
	}
	if err := s.Stop(t.Context(), nil, contract.JobStopperMachine, time.Second); err != nil {
		t.Fatal(err)
	}
	if j := job(t, s, two.ID); j.State != contract.JobStopped || j.End.StoppedBy != contract.JobStopperMachine {
		t.Errorf("all that run: %+v", j)
	}
}

// Two answers of one tool server at the same moment: neither takes back what the other one noted.
func TestSeenAtOnce(t *testing.T) {
	s := New(t.TempDir(), Options{})
	id := storetest.Put(t, s.jobs, command("npm test"), "ok\n", storetest.Ended(time.Now(), 0))
	var calls sync.WaitGroup
	for i := range int64(200) {
		for _, end := range []bool{true, false} {
			calls.Go(func() {
				if err := s.Seen(t.Context(), id, fmt.Sprint("s", i%10), contract.JobSeen{UpTo: i, End: end, Main: !end}); err != nil {
					t.Error(err)
				}
			})
		}
	}
	calls.Wait()
	j := job(t, s, id)
	for i := range int64(10) {
		if got, want := j.SeenBy(fmt.Sprint("s", i)), (contract.JobSeen{V: 1, UpTo: 190 + i, End: true, Main: true}); got != want {
			t.Errorf("s%d has read %+v, want %+v", i, got, want)
		}
	}
}

func TestWatch(t *testing.T) {
	now := time.Now()
	var mu sync.Mutex
	s := New(filepath.Join(t.TempDir(), "jobs"), Options{Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }})
	changes := make(chan bool, 100)
	done := make(chan error)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { done <- s.Watch(ctx, func() { changes <- true }) }()
	next := func(what string) {
		t.Helper()
		select {
		case <-changes:
		case <-time.After(20 * time.Second):
			t.Fatalf("nobody heard: %s", what)
		}
	}
	j := storetest.Start(t, s.jobs, command("npm test"))
	next("a job started")
	j.Print("ok 1\n") // output alone is no news
	mu.Lock()
	now = time.Now().Add(contract.JobQuietMs * time.Millisecond)
	mu.Unlock()
	next("it went quiet")
	if err := s.Seen(t.Context(), j.ID, "s1", contract.JobSeen{UpTo: 5}); err != nil {
		t.Fatal(err)
	}
	next("a session read it")
	f, err := s.open(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.MainEnded(contract.JobMain{ExitCode: 1, EndedAt: now.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	next("the command itself ended, and what it left behind runs on")
	j.End(0)
	next("it ended")
	if n := len(changes); n != 0 {
		t.Errorf("%d more changes than there were", n)
	}
	cancel()
	if err := <-done; !errors.Is(err, ctx.Err()) {
		t.Errorf("the watch ends with %v", err)
	}
}

// How far a job is stands in the list, and a watch says so once for each whole percent, not for each line.
func TestCount(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "jobs"), Options{})
	j := storetest.Start(t, s.jobs, command("API=1 python3 train.py --lr 3"))
	steps := func(from, to int) {
		for i := from; i <= to; i++ {
			j.Print(fmt.Sprintf("step %d/10000 loss 0.5\n", i))
		}
	}
	steps(1, 200)
	if got := job(t, s, j.ID); got.Name != "python3 train.py" || got.Done != 200 || got.Total != 10000 || got.Tests {
		t.Fatalf("%q, %d of %d, tests %v", got.Name, got.Done, got.Total, got.Tests)
	}
	changes := make(chan bool, 100)
	go func() { _ = s.Watch(t.Context(), func() { changes <- true }) }()
	<-changes // what is there when it begins
	steps(201, 299)
	select {
	case <-changes:
		t.Error("half a percent is no news")
	case <-time.After(3 * contract.JobScanMs * time.Millisecond):
	}
	steps(300, 300)
	<-changes
	if err := s.Stop(t.Context(), []string{j.ID}, contract.JobStopperOwner, time.Second); err != nil {
		t.Fatal(err)
	}
	if got := job(t, s, j.ID); got.Done != 300 || got.State != contract.JobStopped {
		t.Errorf("behind the end: %+v", got)
	}
}

// Watch looks once a second, for months: a job that is over is opened again only when something new is in its folder.
func TestOldJobsAreNotOpenedAgain(t *testing.T) {
	s := New(t.TempDir(), Options{})
	const many = 100
	var ids []string
	for range many {
		ids = append(ids, storetest.Put(t, s.jobs, command("npm test"), "ok 1\nnot ok 2\n", storetest.Ended(time.Now(), 1)))
	}
	long := time.Now().Add(-time.Hour) // a folder that changed just now is looked at once more
	for _, id := range ids {
		if err := os.Chtimes(filepath.Join(s.jobs, id), long, long); err != nil {
			t.Fatal(err)
		}
	}
	began := time.Now()
	list(t, s)
	first := time.Since(began)
	for _, id := range ids { // no new name in the folder, so its time stays
		if err := os.WriteFile(filepath.Join(s.jobs, id, "job.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	began = time.Now()
	if got := list(t, s); len(got) != many || got[0].FailLines[0] != 2 {
		t.Errorf("%d jobs of %d: the others were opened again", len(got), many)
	}
	t.Logf("%d jobs that are over: the first look took %v, the next one %v", many, first, time.Since(began))
	if err := s.Seen(t.Context(), ids[0], "s1", contract.JobSeen{UpTo: 3, End: true}); err != nil {
		t.Fatal(err)
	}
	if got := list(t, s); len(got) != many-1 {
		t.Errorf("a folder with a new file was not opened again: %d jobs", len(got))
	}
}

// The counts of an output are noted when the job is over and all of it was read, and once by each program: the command of a job
// whose keeper is gone can go on for days, and then they are old at each look.
func TestWhenCountsAreWritten(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "jobs"), Options{})
	j := storetest.Start(t, s.jobs, command("python3 train.py"))
	folder := filepath.Join(s.jobs, j.ID)
	counts := func() string { b, _ := os.ReadFile(filepath.Join(folder, "counts.json")); return string(b) }
	text := strings.Repeat("a line of a log\n", 1000)
	j.Print(text)
	if job(t, s, j.ID); counts() != "" {
		t.Errorf("the job runs: %s", counts())
	}
	j.Lose()
	hurry, over := context.WithCancel(t.Context())
	over()
	if _, err := New(s.jobs, Options{}).List(hurry); err == nil || counts() != "" {
		t.Errorf("nobody has read all of it: %v %s", err, counts())
	}
	first := job(t, s, j.ID)
	was := counts()
	if first.State != contract.JobLost || first.Lines != 1000 || !strings.Contains(was, `"lines":1000,`) {
		t.Fatalf("%+v, counts %q", first, was)
	}
	out, err := os.OpenFile(filepath.Join(folder, "out.log"), os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		_, err = out.WriteString(text)
		err = errors.Join(err, out.Close(), os.Chtimes(folder, time.Now(), time.Now()))
	}
	if err != nil {
		t.Fatal(err)
	}
	if next := job(t, s, j.ID); next.Lines != 2000 || counts() != was {
		t.Errorf("%d lines, counts %s", next.Lines, counts())
	}
	if next := job(t, New(s.jobs, Options{}), j.ID); next.Lines != 2000 || !strings.Contains(counts(), `"lines":2000,`) {
		t.Errorf("another program says %d lines, counts %s", next.Lines, counts())
	}
}

// A folder that fails for a moment, as with too many open files, is looked at again; its job does not go from the list for
// good.
func TestAPassingFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens every folder")
	}
	s := New(t.TempDir(), Options{})
	id := storetest.Put(t, s.jobs, command("npm test"), "ok\n", storetest.Ended(time.Now(), 0))
	folder := filepath.Join(s.jobs, id)
	if err := os.Chmod(folder, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(folder, 0o700)
	if got := list(t, s); len(got) != 0 {
		t.Fatalf("a folder that nobody can open: %+v", got)
	}
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	job(t, s, id)

	// One that runs would be over for that moment, and nothing would hold the computer for it.
	runs := storetest.Start(t, s.jobs, command("npm test"))
	job(t, s, runs.ID)
	at := filepath.Join(s.jobs, runs.ID)
	defer os.Chmod(at, 0o700)
	if err := os.Chmod(at, 0); err != nil {
		t.Fatal(err)
	}
	if j := job(t, s, runs.ID); j.State != contract.JobRunning {
		t.Errorf("nobody can read it now, and it is %s", j.State)
	}
	if err := os.Chmod(at, 0o700); err != nil {
		t.Fatal(err)
	}
	runs.End(0)
	if j := job(t, s, runs.ID); j.State != contract.JobEnded {
		t.Errorf("it ended, and is %s", j.State)
	}
}
