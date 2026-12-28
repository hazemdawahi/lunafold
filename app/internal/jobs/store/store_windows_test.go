package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
)

func TestMain(m *testing.M) {
	storetest.Main()
	os.Exit(m.Run())
}

// stateOf is the job as the list has it, nil without it.
func stateOf(t *testing.T, s *Store, id string) *contract.Job {
	t.Helper()
	all, err := s.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i := range all {
		if all[i].JobID == id {
			return &all[i]
		}
	}
	return nil
}

// The store looks at a folder again only when its time has changed. NTFS moves that for a new name in it, and so for each
// record, but not for what a command writes.
func TestWindowsListFollowsAJob(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jobs")
	s := New(dir, Options{})
	rec := contract.JobRecord{Command: `cd /d D:\shop && .venv\Scripts\python train.py`, Cwd: t.TempDir()}
	ends, stops, lost := storetest.Start(t, dir, rec), storetest.Start(t, dir, rec), storetest.Start(t, dir, rec)
	for _, j := range []*storetest.Job{ends, stops, lost} {
		j.Print("one\n")
		if l := stateOf(t, s, j.ID); l == nil || l.State != contract.JobRunning || l.Bytes != 4 || l.Name != ".venv/Scripts/python train.py" {
			t.Fatalf("%+v", l)
		}
	}
	ends.Print("two\n")
	if l := stateOf(t, s, ends.ID); l.Bytes != 8 {
		t.Errorf("its output has %d bytes", l.Bytes)
	}
	ends.End(3221225786)
	lost.Lose()
	if err := s.Stop(t.Context(), []string{stops.ID}, contract.JobStopperOwner, time.Second); err != nil {
		t.Fatal(err)
	}
	if l := stateOf(t, s, ends.ID); l.State != contract.JobEnded || *l.End.ExitCode != 3221225786 || !l.Failed {
		t.Errorf("ended: %+v", l)
	}
	if l := stateOf(t, s, lost.ID); l.State != contract.JobLost {
		t.Errorf("lost: %+v", l)
	}
	if l := stateOf(t, s, stops.ID); l.State != contract.JobStopped {
		t.Errorf("stopped: %+v", l)
	}
	time.Sleep((contract.JobScanMs + 500) * time.Millisecond) // from now on the folder's time says it all
	stateOf(t, s, ends.ID)
	if err := s.Seen(t.Context(), ends.ID, "s1", contract.JobSeen{UpTo: 8, End: true}); err != nil {
		t.Fatal(err)
	}
	if l := stateOf(t, s, ends.ID); !l.Seen["s1"].End {
		t.Errorf("read: %+v", l.Seen)
	}
}

// The clean-up leaves a folder in which somebody has a file open for the next time.
func TestWindowsCleanLeavesWhatIsOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jobs")
	s := New(dir, Options{})
	long := time.Now().Add(-2 * contract.JobKeepDays * 24 * time.Hour)
	id := storetest.Put(t, dir, contract.JobRecord{Command: "npm test", StartedAt: long.UnixMilli()}, "ok\n", storetest.Ended(long, 0))
	reader, err := os.Open(filepath.Join(dir, id, "out.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := s.Clean(t.Context()); err == nil {
		t.Error("it says nothing of a folder that it cannot take away")
	}
	if stateOf(t, s, id) == nil {
		t.Fatal("the job is gone")
	}
	reader.Close()
	if err := s.Clean(t.Context()); err != nil || stateOf(t, s, id) != nil {
		t.Errorf("it is still there: %v", err)
	}
}

// What an environment file calls secret is masked, from the folder of the command up to its space, however Windows writes
// that folder, and also when it is gone.
func TestWindowsMasksTheEnvironmentFiles(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir()) // which writes a short name out
	if err != nil {
		t.Fatal(err)
	}
	space := filepath.Join(dir, "Space")
	app := filepath.Join(space, "App")
	if err := errors.Join(os.MkdirAll(app, 0o700),
		os.WriteFile(filepath.Join(space, ".env"), []byte("API_TOKEN=secret-of-the-space\r\n"), 0o600),
		os.WriteFile(filepath.Join(app, ".env"), []byte("API_TOKEN=\"secret-of-the-app\"\r\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	s := New(filepath.Join(space, "jobs"), Options{Spaces: []string{strings.ToUpper(space)}})
	text := "secret-of-the-space secret-of-the-app"
	for cwd, want := range map[string]string{
		app:                                     "[redacted] [redacted]",
		strings.ToLower(app):                    "[redacted] [redacted]",
		filepath.Join(space, "app", "gone"):     "[redacted] [redacted]",
		filepath.Join(filepath.Dir(space), "x"): text,
	} {
		got := make(chan string, 1)
		go func() {
			got <- s.Mask(contract.Job{JobRecord: contract.JobRecord{Command: "npm test", Cwd: cwd}}, text)
		}()
		select {
		case got := <-got:
			if got != want {
				t.Errorf("%s: %s", cwd, got)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: it never ends", cwd)
		}
	}
}
