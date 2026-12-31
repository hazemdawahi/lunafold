package starts

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
)

func device() bool { return false }

func keepsDevice() bool { return false }

const (
	aLine     = `echo ran>>"%STARTS%"`
	moves     = "echo 1 > result.txt & move moved.txt new.txt >nul"
	beganName = "starts-began"
)

// beginsAt is a lunafold-sh that writes a line and says that a command began: this program under another name.
func beginsAt(ctx context.Context, log string) *exec.Cmd {
	self, _ := os.Executable()
	c := exec.CommandContext(ctx, self, log)
	c.Args[0] = beganName
	return c
}

func beganHere() bool {
	if os.Args[0] != beganName {
		return false
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	f, err := os.OpenFile(os.Args[1], os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return true
	}
	defer f.Close()
	fmt.Fprintln(f, "x")
	fmt.Println(keeper.Began)
	return true
}

// noNoteIsWritten keeps the note of a start as it is until writes is called: somebody else has it open for himself. A folder
// without the right to write keeps nobody out here.
func noNoteIsWritten(w *world, id string) (writes func()) {
	h := alone(w, id)
	return sync.OnceFunc(func() { must(w.t, windows.CloseHandle(h)) })
}

// alone opens the note of a start as a scanner can, which leaves it to nobody else.
func alone(w *world, id string) windows.Handle {
	w.t.Helper()
	name, err := windows.UTF16PtrFromString(filepath.Join(w.notes, id+".json"))
	must(w.t, err)
	for try := 1; ; try++ {
		h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			return h
		}
		if try == 200 {
			w.t.Fatalf("the note is not for this test alone: %v", err)
		}
		windows.SleepEx(50, false) // a true one, also where the test has a clock of its own
	}
}

// comes waits for the command of a start, and says why when none came.
func (w *world) comes(id string) {
	w.t.Helper()
	eventually(w.t, "the command", func() bool { n := w.note(id); return n.State == started || n.EndedAt != 0 })
	w.began(id)
}

func pc(t *testing.T) *world {
	w := newWorld(t)
	w.o.PC = true
	w.o.Place.Look = func(context.Context, string, string) error { return nil }
	t.Cleanup(w.cleanJobs)
	return w
}

// The note is whole on the disk when the answer comes, and the command runs once through the real keeper.
func TestWindowsAStartBecomesAJob(t *testing.T) {
	w := pc(t)
	w.applied = 0
	w.begin()
	defer w.end()
	id := w.starts()
	if b, err := os.ReadFile(filepath.Join(w.notes, id+".json")); err != nil || !strings.Contains(string(b), `"state":"waits"`) {
		t.Fatalf("the note is %q, %v", b, err)
	}
	set(w, &w.applied, 7)
	w.comes(id)
	w.ran(1)
	eventually(t, "the proof of its end", func() bool { return w.note(id).EndSeq != 0 })
	w.spans()
}

// Windows finds a folder by other letters too. The note, the job and the project have those of the disk.
func TestWindowsAFolderInOtherLetters(t *testing.T) {
	w := pc(t)
	w.begin()
	defer w.end()
	m := w.msg()
	m.Cwd, m.Command = "SEARCH-Model/SRC", "ping -n 30 127.0.0.1 >nul"
	if r := w.ask(m); r.State != contract.JobStartWaits {
		t.Fatalf("%+v", r)
	}
	w.comes(m.JobID)
	list, err := w.o.Store.List(t.Context())
	if err != nil || len(list) != 1 || list[0].Cwd != filepath.Join(w.space, "search-model", "src") || w.note(m.JobID).Cwd != "search-model/src" {
		t.Fatalf("%+v %v, the note has %q", list, err, w.note(m.JobID).Cwd)
	}
	if got := w.s.Spans(); len(got) != 1 || got[0].State != datasync.JobRuns || !strings.HasPrefix("search-model/src/", got[0].Root+"/") {
		t.Fatalf("%+v", got)
	}
	same := *m
	same.JobID, same.Cwd = contract.NewID(contract.IDPrefixJob, time.Now()), "search-model/src"
	if r := w.ask(&same); r.Why != contract.JobStartSame || r.JobID != m.JobID {
		t.Fatalf("the same command: %+v", r)
	}
	// A folder that comes later gets its letters then.
	if got := w.s.spelled(w.space, "Search-Model/new"); got != "Search-Model/new" {
		t.Fatalf("a folder that is not there is %q", got)
	}
}

// No junction leads a command out of the workspace.
func TestWindowsAJunctionThatLeadsOut(t *testing.T) {
	w := pc(t)
	out := t.TempDir()
	if b, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", filepath.Join(w.space, "out"), out).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, b)
	}
	w.begin()
	defer w.end()
	m := w.msg()
	m.Cwd = "out"
	if r := w.ask(m); r.State != contract.JobStartRefused || r.Why != contract.JobStartFolder {
		t.Fatalf("%+v", r)
	}
	w.ran(0)
}

// A daemon that was cut off while it started a command finds the job's folder, also while a scanner has it open.
func TestWindowsAFolderThatAScannerHolds(t *testing.T) {
	w := pc(t)
	w.o.Shell = func(ctx context.Context, _ io.Reader, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "cmd.exe", "/d", "/c", "exit 1")
	}
	m := w.msg()
	dir := filepath.Join(w.jobs, m.JobID)
	must(t, os.Mkdir(dir, 0o700))
	name, err := windows.UTF16PtrFromString(dir)
	must(t, err)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	must(t, err)
	defer windows.CloseHandle(h)
	w.begin()
	defer w.end()
	w.ask(m)
	eventually(t, "its state", func() bool { return w.note(m.JobID).State != waits && w.note(m.JobID).State != launching })
	if n := w.note(m.JobID); n.State != started {
		t.Fatalf("it is %s %s %q", n.State, n.Why, n.Text)
	}
}

// A note that a scanner has for itself when the daemon starts is read a moment later.
func TestWindowsANoteThatAScannerHolds(t *testing.T) {
	w := pc(t)
	w.applied = 0
	w.begin()
	id := w.starts()
	w.end()
	h := alone(w, id)
	time.AfterFunc(500*time.Millisecond, func() { _ = windows.CloseHandle(h) })
	w.begin()
	defer w.end()
	if n := w.note(id); n.State != waits {
		t.Fatalf("the note is %+v", n)
	}
}

// The disk says when a file changed, also when its last write is an old one.
func TestWindowsWhenAFileChanged(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a")
	must(t, os.WriteFile(file, []byte("x"), 0o600))
	now := time.Now()
	old := now.Add(-48 * time.Hour)
	must(t, os.Chtimes(file, old, old))
	written, changed, err := timesOf(file)
	if err != nil || written != old.UnixMilli() || changed < now.Add(-time.Minute).UnixMilli() || changed > time.Now().Add(time.Minute).UnixMilli() {
		t.Fatalf("it was written at %d and changed at %d, %v", written, changed, err)
	}
	if _, _, err := timesOf(file + "-gone"); err == nil {
		t.Fatal("a file that is not there")
	}
}

// A program has a file of the project open, so the newer one cannot take its place: the command does not run with the old one. Once the
// program let go, the next start runs.
func TestWindowsAFileThatAProgramHolds(t *testing.T) {
	w := pc(t)
	file := filepath.Join(w.space, "search-model", "config.yaml")
	must(t, os.WriteFile(file, []byte("old"), 0o600))
	name, err := windows.UTF16PtrFromString(file)
	must(t, err)
	open := func(access, share uint32) (windows.Handle, error) {
		return windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, 0, 0)
	}
	w.refused = func(string) (path, rule string) { // as the file sync finds out: the file cannot give its name away
		h, err := open(windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
		if err == nil {
			windows.CloseHandle(h)
			return "", ""
		}
		return "search-model/config.yaml", "in_use"
	}
	holder, err := open(windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	must(t, err)
	w.begin()
	defer w.end()
	id := w.starts()
	eventually(t, "the start ends", func() bool { return w.note(id).State == ended })
	w.notStarted(id, files, "gpu-box could not write config.yaml, so it has an older one. A program there has it open. Close that, then run it again.")
	must(t, windows.CloseHandle(holder))
	w.comes(w.starts())
	w.ran(1)
}
