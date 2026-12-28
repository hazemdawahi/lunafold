package jobs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// The keeper of a job here is this test's own process: alive names it, and no lock stands in the way.

func newJob(t *testing.T, jobs string) *Folder {
	t.Helper()
	now := time.Now()
	f, err := Create(jobs, contract.JobRecord{V: 1, JobID: contract.NewID(contract.IDPrefixJob, now), Command: "python train.py",
		Line: "python train.py", Shell: `C:\cmd.exe`, Cwd: `C:\`, StartedAt: now.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

func stateOf(t *testing.T, jobs, id string) contract.JobState {
	t.Helper()
	f, err := Open(jobs, id)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	l, err := f.Look()
	if err != nil {
		t.Fatal(err)
	}
	return l.State
}

// The whole life of a job's folder, with a reader that has it open under its first name.
func TestWindowsFolderRoundTrip(t *testing.T) {
	jobs := filepath.Join(t.TempDir(), "Jörg Müller", "jobs")
	reader := newJob(t, jobs)
	keeper, err := OpenNew(jobs, reader.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer keeper.Close()
	if _, err := Open(jobs, reader.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a job without a keeper is there: %v", err)
	}
	if err := keeper.Hold(); err != nil {
		t.Fatal(err)
	}
	if ids, err := Unended(jobs); err != nil || len(ids) != 1 || ids[0] != reader.ID {
		t.Fatalf("without an end are %v, %v", ids, err)
	}
	room, err := keeper.room.Stat() // which file it is: os.Stat asks for that later, and by its name
	if err != nil || room.Size() != roomBytes {
		t.Fatalf("the room for the end: %v, %v", room, err)
	}
	if there, err := os.Stat(filepath.Join(jobs, reader.ID, roomName)); err != nil || !os.SameFile(room, there) {
		t.Fatalf("the room is not in the job's folder: %v, %v", there, err)
	}
	out, err := keeper.AppendOutput()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(out, "one")
	other, err := Open(jobs, reader.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := errors.Join(keeper.Worked(), other.Stop(contract.JobStopperAgent, time.Second),
		other.Seen("s1", contract.JobSeen{UpTo: 2})); err != nil {
		t.Fatal(err)
	}
	if s := keeper.StopAsked(); s == nil || s.By != contract.JobStopperAgent || s.GraceMs != 1000 {
		t.Fatalf("its keeper reads %+v", s)
	}
	l, err := other.Look()
	if err != nil || l.State != contract.JobRunning || l.Bytes != 4 || l.Followed || l.Seen["s1"].UpTo != 2 || l.WorkedAt < l.StartedAt {
		t.Fatalf("%+v, %v", l, err)
	}
	if err := other.Remove(); err == nil { // the command writes into it
		t.Fatal("the folder of a job that runs was taken away")
	}
	if err := os.Truncate(out.Name(), 0); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(out, "two")
	if b, err := os.ReadFile(out.Name()); err != nil || string(b) != "two\n" {
		t.Fatalf("behind an emptied output stands %q, %v", b, err)
	}
	code := int64(3221225786)
	if err := keeper.Finish(contract.JobEnd{EndedAt: time.Now().UnixMilli(), ExitCode: &code}); err != nil {
		t.Fatal(err)
	}
	out.Close()
	if ids, err := Unended(jobs); err != nil || len(ids) != 0 {
		t.Fatalf("without an end are %v, %v", ids, err)
	}
	if end, err := os.Stat(filepath.Join(jobs, reader.ID, endName)); err != nil || !os.SameFile(room, end) {
		t.Fatalf("the end is not the room that the keeper took: %v, %v", end, err)
	}
	if err := reader.Remove(); err != nil { // it follows the folder to its name
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(jobs); err != nil || len(entries) != 1 {
		t.Fatalf("left are %v, %v", entries, err)
	}
}

// A command can put another file in the place of that room. It is no end, and the real one is written beside it.
func TestWindowsTheEndGoesIntoNoOtherFile(t *testing.T) {
	jobs := filepath.Join(t.TempDir(), "jobs")
	reader := newJob(t, jobs)
	keeper, err := OpenNew(jobs, reader.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer keeper.Close()
	if err := keeper.Hold(); err != nil {
		t.Fatal(err)
	}
	room := filepath.Join(jobs, reader.ID, roomName)
	if err := errors.Join(os.Rename(room, room+"-aside"), os.WriteFile(room, []byte("mine"), 0o600)); err != nil {
		t.Fatal(err)
	}
	code := int64(3)
	if err := keeper.Finish(contract.JobEnd{EndedAt: time.Now().UnixMilli(), ExitCode: &code}); err != nil {
		t.Fatal(err)
	}
	// Its keeper is this program, which runs on: so its state says nothing yet, and only its end is read.
	var end contract.JobEnd
	if at := reader.path(); at != filepath.Join(jobs, reader.ID) || reader.read(endName, &end) != nil || end.ExitCode == nil || *end.ExitCode != 3 {
		t.Fatalf("in %s the end is %+v, %v", at, end, reader.read(endName, &end))
	}
	if b, err := os.ReadFile(room); err != nil || string(b) != "mine" {
		t.Fatalf("the command's own file has %q, %v", b, err)
	}
}

// Nobody keeps a job whose alive names a program that ended, one that began at another time, or one of the system: after a
// restart a number belongs to somebody else.
func TestWindowsOnlyItsOwnKeeperHoldsAJob(t *testing.T) {
	me, began, err := proc.Myself()
	if err != nil {
		t.Fatal(err)
	}
	ended := exec.Command("cmd.exe", "/c", "exit")
	if err := ended.Run(); err != nil {
		t.Fatal(err)
	}
	jobs := filepath.Join(t.TempDir(), "jobs")
	for name, c := range map[string]struct {
		alive string
		want  contract.JobState
	}{
		"its keeper":                {fmt.Sprintf("%d %d\n", me, began), contract.JobRunning},
		"another program, earlier":  {fmt.Sprintf("%d %d\n", me, began+1), contract.JobLost},
		"another program, later":    {fmt.Sprintf("%d %d\n", me, began-1), contract.JobLost},
		"a program that has ended":  {fmt.Sprintf("%d %d\n", ended.Process.Pid, began), contract.JobLost},
		"a process of the system":   {fmt.Sprintf("4 %d\n", began), contract.JobLost},
		"no program at all":         {"0 0\n", contract.JobLost},
		"a word that nobody wrote":  {"keeper\n", contract.JobLost},
		"nothing, as after a reset": {"", contract.JobLost},
	} {
		t.Run(name, func(t *testing.T) {
			f := newJob(t, jobs)
			if err := f.Hold(); err != nil {
				t.Fatal(err)
			}
			if got := stateOf(t, jobs, f.ID); got != contract.JobRunning {
				t.Fatalf("while its keeper runs it is %s", got)
			}
			if err := os.WriteFile(filepath.Join(jobs, f.ID, aliveName), []byte(c.alive), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := stateOf(t, jobs, f.ID); got != c.want {
				t.Fatalf("it is %s, want %s", got, c.want)
			}
			if c.want == contract.JobLost {
				if err := StopJobs(t.Context(), jobs, []string{f.ID}, contract.JobStopperOwner, 0); err != nil || f.StopAsked() != nil {
					t.Fatalf("a stop of a job that is over: %v, %+v", err, f.StopAsked())
				}
			}
		})
	}
}

// A virus scanner opens each new file for a moment, and Windows then gives the folder no name.
func TestWindowsHoldWaitsForAFileThatIsHeld(t *testing.T) {
	jobs := filepath.Join(t.TempDir(), "jobs")
	for name, held := range map[string]time.Duration{"for 300 ms": 300 * time.Millisecond, "for good": time.Hour} {
		t.Run(name, func(t *testing.T) {
			f := newJob(t, jobs)
			first := filepath.Join(jobs, newPrefix+f.ID)
			scanner, err := os.Open(filepath.Join(first, recordName))
			if err != nil {
				t.Fatal(err)
			}
			defer scanner.Close()
			defer time.AfterFunc(held, func() { _ = scanner.Close() }).Stop()
			began := time.Now()
			err = f.Hold()
			if took := time.Since(began); (err == nil) != (held < time.Minute) || took < min(held, time.Second) {
				t.Fatalf("%v after %s", err, took)
			}
			if err == nil {
				return
			}
			if ids, err := Unended(jobs); err != nil || slices.Contains(ids, f.ID) {
				t.Fatalf("without an end are %v, %v", ids, err)
			}
			if _, err := os.Stat(first); err != nil {
				t.Fatal(err)
			}
			_ = scanner.Close()
			if err := Sweep(jobs, time.Now().Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(first); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("it is still there: %v", err)
			}
		})
	}
}

func TestWindowsOpensOnlyPlainFiles(t *testing.T) {
	dir := t.TempDir()
	jobs, elsewhere := filepath.Join(dir, "jobs"), filepath.Join(dir, "elsewhere")
	if err := os.Mkdir(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(elsewhere, "secret")
	if err := os.WriteFile(secret, []byte(`{"v":1,"by":"owner"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	junction := func(at string) error { // needs no right of its own, unlike a link
		out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", at, elsewhere).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	for name, put := range map[string]func(string) error{
		"a folder":      func(at string) error { return os.Mkdir(at, 0o700) },
		"a junction":    junction,
		"a second name": func(at string) error { return os.Link(secret, at) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newJob(t, jobs)
			at := filepath.Join(f.path(), stopName)
			if err := put(at); err != nil {
				t.Fatal(err)
			}
			defer os.Remove(at)
			if r, err := f.dir.open(stopName); !errors.Is(err, errNotPlain) {
				r.Close()
				t.Fatalf("it opens: %v", err)
			}
			if f.StopAsked() != nil {
				t.Fatal("it is read")
			}
		})
	}
	id := contract.NewID(contract.IDPrefixJob, time.Now())
	if err := junction(filepath.Join(jobs, id)); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(filepath.Join(jobs, id))
	if _, err := Open(jobs, id); err == nil {
		t.Fatal("a junction is a job's folder")
	}
}

// A program that shares a file with nobody holds it for a moment: a record behind it is not gone.
func TestWindowsReadsARecordThatWasHeld(t *testing.T) {
	jobs := filepath.Join(t.TempDir(), "jobs")
	f := newJob(t, jobs)
	if err := errors.Join(f.Hold(), f.NoteStop(contract.JobStopperOwner, time.Second)); err != nil {
		t.Fatal(err)
	}
	h, err := openAlone(filepath.Join(jobs, f.ID, stopName))
	if err != nil {
		t.Fatal(err)
	}
	defer time.AfterFunc(300*time.Millisecond, func() { _ = h.Close() }).Stop()
	if s := f.StopAsked(); s == nil || s.By != contract.JobStopperOwner {
		t.Fatalf("it reads %+v", s)
	}
}

// Where the disk has no room for the word to the keeper, the keeper is ended. Any other error is given back, and the job runs.
func TestWindowsAStopOnAFullDisk(t *testing.T) {
	for reason, ends := range map[error]bool{
		windows.ERROR_DISK_FULL:           true,
		windows.ERROR_HANDLE_DISK_FULL:    true,
		windows.ERROR_DISK_QUOTA_EXCEEDED: true,
		windows.ERROR_SHARING_VIOLATION:   false,
		windows.ERROR_ACCESS_DENIED:       false,
	} {
		t.Run(reason.Error(), func(t *testing.T) {
			ping := exec.Command("ping.exe", "-n", "600", "127.0.0.1")
			if err := ping.Start(); err != nil {
				t.Fatal(err)
			}
			over := make(chan struct{})
			go func() { _ = ping.Wait(); close(over) }()
			defer func() { _ = ping.Process.Kill(); <-over }()
			keeper, err := os.FindProcess(ping.Process.Pid) // as Stop has it
			if err != nil {
				t.Fatal(err)
			}
			defer keeper.Release()
			err = signalStop(keeper, contract.JobStopperOwner, &fs.PathError{Op: "write", Path: stopName, Err: reason})
			if !ends {
				if !errors.Is(err, reason) || !proc.Alive(ping.Process.Pid) {
					t.Fatalf("%v, it runs: %t", err, proc.Alive(ping.Process.Pid))
				}
				return
			}
			select {
			case <-over:
			case <-time.After(30 * time.Second):
				t.Error("it runs on")
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
}

func openAlone(path string) (*os.File, error) {
	h, _, err := openPath(path, windows.GENERIC_READ, 0, windows.OPEN_EXISTING)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}
