//go:build !windows

package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
)

func there(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func TestPruneAfterKeepDays(t *testing.T) {
	keep := contract.JobKeepDays * 24 * time.Hour
	s := New(filepath.Join(t.TempDir(), "jobs"), Options{})
	started := func(ago time.Duration) contract.JobRecord {
		rec := command("npm test")
		rec.StartedAt = time.Now().Add(-ago).UnixMilli()
		return rec
	}
	ended := func(ago time.Duration) string {
		return storetest.Put(t, s.jobs, started(ago+time.Hour), "ok\n", storetest.Ended(time.Now().Add(-ago), 0))
	}
	running := storetest.Start(t, s.jobs, started(2*keep))
	old, young := ended(keep+time.Minute), ended(keep-time.Minute)
	lost, lostLately := storetest.Put(t, s.jobs, started(keep+time.Minute), "", nil), storetest.Put(t, s.jobs, started(2*keep), "", nil)
	if err := os.WriteFile(filepath.Join(s.jobs, lostLately, "worked"), nil, 0o600); err != nil { // it was heard of just now
		t.Fatal(err)
	}
	long := time.Now().Add(-keep - time.Hour)
	broken, brokenLately := ended(time.Hour), ended(time.Hour)
	for _, id := range []string{broken, brokenLately} {
		if err := os.WriteFile(filepath.Join(s.jobs, id, "job.json"), []byte(`{"v":2}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	half := filepath.Join(s.jobs, ".new-"+contract.NewID(contract.IDPrefixJob, long))
	if err := os.Mkdir(half, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{half, filepath.Join(s.jobs, broken), filepath.Join(s.jobs, running.ID)} {
		if err := os.Chtimes(path, long, long); err != nil {
			t.Fatal(err)
		}
	}

	for range 2 { // and again, when there is nothing to do
		if err := s.Clean(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]bool{running.ID: true, "open/" + running.ID: true, old: false, young: true, lost: false, lostLately: true,
		broken: false, brokenLately: true, filepath.Base(half): false} {
		if got := there(t, filepath.Join(s.jobs, name)); got != want {
			t.Errorf("%s is there: %v", name, got)
		}
	}
	running.End(0)
	if err := New(filepath.Join(s.jobs, "none"), Options{}).Clean(t.Context()); err != nil {
		t.Errorf("no jobs folder: %v", err)
	}
}

// All jobs together have a limit, and those that run count. What a keeper gave back to the disk does not.
func TestPruneTheOldestFirst(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "jobs"), Options{})
	ended := func(ago time.Duration) string {
		return storetest.Put(t, s.jobs, command("npm test"), "", storetest.Ended(time.Now().Add(-ago), 0))
	}
	running := storetest.Start(t, s.jobs, command("npm run dev"))
	oldest, middle, newest := ended(3*time.Hour), ended(2*time.Hour), ended(time.Hour)
	all := []string{running.ID, oldest, middle, newest}
	for _, id := range all {
		if err := os.Truncate(filepath.Join(s.jobs, id, "out.log"), 1<<30); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, id := range all {
		if !there(t, filepath.Join(s.jobs, id)) {
			t.Fatal("4 GB that take no room on the disk are too much")
		}
		if err := os.WriteFile(filepath.Join(s.jobs, id, "out.log"), make([]byte, 1<<20), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	defer func(was int64) { diskMaxBytes = was }(diskMaxBytes)
	diskMaxBytes = 5 << 19 // two and a half of the four
	if err := s.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{running.ID: true, oldest: false, middle: false, newest: true} {
		if got := there(t, filepath.Join(s.jobs, id)); got != want {
			t.Errorf("%s is there: %v", id, got)
		}
	}
	running.End(0)
}

// The file that the agent read goes with its job, but only that very file.
func TestTheAgentsCopyIsEmptied(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "jobs"), Options{})
	dir := t.TempDir()
	file := func(name string) (string, *contract.JobCopy) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("output"), 0o600); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		sys := st.Sys().(*syscall.Stat_t)
		return path, &contract.JobCopy{Path: path, Dev: int64(sys.Dev), Ino: int64(sys.Ino)}
	}
	rec := func(c *contract.JobCopy) contract.JobRecord {
		rec := command("npm test")
		rec.Copy, rec.AgentTaskID = c, strings.TrimSuffix(filepath.Base(c.Path), ".output")
		return rec
	}
	long := storetest.Ended(time.Now().Add(-30*24*time.Hour), 0)

	same, c := file("same.output")
	storetest.Put(t, s.jobs, rec(c), "", long)
	other, c := file("other.output")
	storetest.Put(t, s.jobs, rec(&contract.JobCopy{Path: other, Dev: c.Dev, Ino: c.Ino + 1}), "", long)
	target, c := file("target.output")
	link := filepath.Join(dir, "link.output")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	storetest.Put(t, s.jobs, rec(&contract.JobCopy{Path: link, Dev: c.Dev, Ino: c.Ino}), "", long)
	pipe := filepath.Join(dir, "pipe.output")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	storetest.Put(t, s.jobs, rec(&contract.JobCopy{Path: pipe, Dev: c.Dev, Ino: c.Ino}), "", long)
	storetest.Put(t, s.jobs, rec(&contract.JobCopy{Path: filepath.Join(dir, "gone.output"), Dev: c.Dev, Ino: c.Ino}), "", long)
	kept, c := file("kept.output")
	storetest.Put(t, s.jobs, rec(c), "", storetest.Ended(time.Now(), 0))
	// A command can write any path into its record. No agent gives a file such a name, or a second one.
	work, c := file("thesis.txt")
	storetest.Put(t, s.jobs, rec(c), "", long)
	nameless, c := file(".output")
	storetest.Put(t, s.jobs, rec(c), "", long)
	twice, c := file("twice.output")
	if err := os.Link(twice, filepath.Join(dir, "second")); err != nil {
		t.Fatal(err)
	}
	storetest.Put(t, s.jobs, rec(c), "", long)

	waits := time.AfterFunc(20*time.Second, func() { panic("somebody waits for a named pipe") })
	defer waits.Stop()
	if err := s.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{same: "", other: "output", target: "output", kept: "output", work: "output", nameless: "output", twice: "output"} {
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Errorf("%s: %q, %v", strings.TrimPrefix(path, dir), b, err)
		}
	}
	if got := list(t, s); len(got) != 1 {
		t.Errorf("jobs that are left: %+v", got)
	}
}
