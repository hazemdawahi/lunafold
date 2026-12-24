package sync

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

func TestSyncerConstructorAndLifecycle(t *testing.T) {
	router := fakes.NewRouter()
	st := fakes.NewStorage("dev_a", "A", nil)
	for _, deps := range []contract.SyncDeps{
		{Router: router, StateDir: t.TempDir(), Role: contract.DeviceLaptop},
		{Storage: st, StateDir: t.TempDir(), Role: contract.DeviceLaptop},
		{Storage: st, Router: router, Role: contract.DeviceLaptop},
		{Storage: st, Router: router, StateDir: t.TempDir(), Role: "phone"},
	} {
		if _, err := New(deps); !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("New(%+v) = %v, want invalid_request", deps.Role, err)
		}
	}
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	if err := a.s.Start(context.Background(), nil, contract.PathProfile{}); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("second Start = %v, want invalid_state", err)
	}
	if _, err := a.s.Flush(context.Background(), "spc_other"); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("unknown namespace: %v", err)
	}
	// A second Syncer on the same state directory cannot open the database.
	other, err := NewWithOptions(contract.SyncDeps{Storage: a.st, Router: a.router, Role: contract.DeviceLaptop, StateDir: a.stateDir}, Options{NoWatcher: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(context.Background(), []contract.LocalSpace{a.localSpace()}, contract.PathProfile{}); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("second Syncer on one state dir: %v", err)
	}
	st0 := a.s.Status()
	if len(st0) != 1 || st0[0].Namespace != testNS {
		t.Fatalf("Status = %+v", st0)
	}
	a.stop()
	if err := a.s.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	if _, err := a.s.Flush(context.Background(), testNS); err == nil {
		t.Fatal("Flush after Stop succeeded")
	}
}

func TestSyncTwoDevices(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)

	a.write("docs/readme.md", "hello")
	a.write("src/main.go", "package main\n")
	a.mkdir("empty/dir")
	a.symlink("link", "docs/readme.md")
	if err := os.Chmod(a.abs("src/main.go"), 0o755); err != nil {
		t.Fatal(err)
	}
	seq := a.flush()
	if seq == 0 || seq != c.base.Head(testNS) {
		t.Fatalf("Flush = %d, head %d", seq, c.base.Head(testNS))
	}
	if e := c.mustEntry("src/main.go"); e.Exec == (runtime.GOOS == "windows") || e.Kind != contract.EntryFile || e.DeviceID != "dev_alpha" {
		t.Fatalf("entry %+v", e)
	}
	if e := c.mustEntry("link"); e.Kind != contract.EntrySymlink || e.Target != "docs/readme.md" {
		t.Fatalf("symlink entry %+v", e)
	}
	c.mustEntry("empty/dir")
	if got := c.remoteContent("docs/readme.md"); got != "hello" {
		t.Fatalf("remote content %q", got)
	}

	if got := b.apply(); got != seq {
		t.Fatalf("Beta applied %d, want %d", got, seq)
	}
	b.mustRead("docs/readme.md", "hello")
	b.mustRead("src/main.go", "package main\n")
	if fi, err := os.Stat(b.abs("src/main.go")); err != nil || fi.Mode()&0o100 == 0 && runtime.GOOS != "windows" {
		t.Fatalf("exec bit lost: %v %v", fi.Mode(), err)
	}
	if target, err := os.Readlink(b.abs("link")); err != nil || filepath.ToSlash(target) != "docs/readme.md" {
		t.Fatalf("symlink %q %v", target, err)
	}
	if fi, err := os.Stat(b.abs("empty/dir")); err != nil || !fi.IsDir() {
		t.Fatal("empty dir not materialized")
	}
	if err := b.s.WaitApplied(testCtx(t), testNS, seq); err != nil || b.s.AppliedSeq(testNS) != seq {
		t.Fatalf("WaitApplied: %v, applied %d", err, b.s.AppliedSeq(testNS))
	}
	// Beta's first scan finds everything already in sync: nothing is committed.
	if n := len(b.st.requests()); b.flush() != seq || len(b.st.requests()) != n {
		t.Fatal("an in-sync tree produced commits")
	}

	b.write("docs/readme.md", "hello from beta")
	b.remove("src")
	seq2 := b.flush()
	c.noEntry("src/main.go")
	c.noEntry("src")
	a.apply()
	a.mustRead("docs/readme.md", "hello from beta")
	if a.exists("src") {
		t.Fatal("remote recursive delete not applied")
	}
	if a.s.AppliedSeq(testNS) != seq2 {
		t.Fatalf("Alpha applied %d, want %d", a.s.AppliedSeq(testNS), seq2)
	}
	if st := a.s.Status()[0]; st.PendingUploads != 0 || st.PendingDownloads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}

	// A restart keeps the records: nothing is re-uploaded or re-downloaded. Flush returns this
	// device's last commit (handoff.md R5), not the head.
	before := len(a.st.requests())
	a.restart()
	if got := a.flush(); got != seq || len(a.st.requests()) != before {
		t.Fatalf("after a restart: Flush = %d (want %d), new commits %+v", got, seq, a.st.requests()[before:])
	}
	if a.s.AppliedSeq(testNS) != seq2 {
		t.Fatalf("applied seq after restart %d", a.s.AppliedSeq(testNS))
	}
	a.mustRead("docs/readme.md", "hello from beta")
}

func TestSyncOnHeadPullsInBackground(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	a.write("note.txt", "v1")
	seq := a.flush()
	b.s.OnHead(testNS, seq)
	if err := b.s.WaitApplied(testCtx(t), testNS, seq); err != nil {
		t.Fatal(err)
	}
	b.mustRead("note.txt", "v1")
}

func TestSyncPeriodicRescan(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withRescan(200*time.Millisecond))
	a.write("later.txt", "found by the interval scan")
	eventually(t, 10*time.Second, "the interval rescan to upload later.txt", func() bool {
		_, ok := c.entry("later.txt")
		return ok
	})
	if got := c.remoteContent("later.txt"); got != "found by the interval scan" {
		t.Fatalf("content %q", got)
	}
	a.write("explicit.txt", "x")
	a.rescan()
	c.mustEntry("explicit.txt")
}

// The machine starts its Syncer after its first welcome, so the welcome's heads (commits that
// landed while it was away, or one it was applying when it died) reach no engine through OnHead.
// The engine takes them from the welcome and pulls without waiting for another commit (state.md §6).
func TestSyncPullsTheWelcomeHeadsAtStart(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	a.write("early.txt", "before Beta stopped")
	a.flush()
	b.apply()
	b.mustRead("early.txt", "before Beta stopped")
	b.stop()
	a.write("late.txt", "while Beta was away")
	seq := a.flush()
	w, _ := b.router.Welcome()
	w.ServerTime, w.Heads = time.Now().UnixMilli(), contract.SeqMap{testNS: seq}
	b.router.SetWelcome(w)
	b.begin()
	eventually(t, 10*time.Second, "Beta to pull late.txt with no new commit", func() bool {
		got, ok := b.read("late.txt")
		return ok && got == "while Beta was away"
	})
}

// A laptop starts its Syncer before the router's welcome, which commits need. When its first scan
// finds the changes made while it was down before the welcome came, they wait for it and are
// committed once it came, with no other local change to wake the engine (CI run 50180244913: a
// daemon killed mid-upload and started again left the file uncommitted until the next test wrote).
func TestSyncCommitsWhatItFoundBeforeTheWelcome(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.stop()
	a.write("down/while-down.txt", "written while the daemon was down")
	w, _ := a.router.Welcome()
	a.router = fakes.NewRouter() // the new process has no welcome yet
	a.begin()
	eventually(t, 10*time.Second, "the first scan to find down/while-down.txt waiting for the welcome", func() bool {
		for _, st := range a.s.Status() {
			if st.Namespace == testNS && st.PendingUploads > 0 {
				return true
			}
		}
		return false
	})
	w.ServerTime = time.Now().UnixMilli()
	a.router.SetWelcome(w)
	eventually(t, 10*time.Second, "down/while-down.txt committed once the welcome came", func() bool {
		_, ok := c.entry("down/while-down.txt")
		return ok
	})
	if got := c.remoteContent("down/while-down.txt"); got != "written while the daemon was down" {
		t.Fatalf("remote content %q", got)
	}
}

func TestSyncWatcherDebounce(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(400*time.Millisecond))
	time.Sleep(300 * time.Millisecond) // let the watcher start
	for i := 0; i < 8; i++ {
		a.write("burst.txt", "version "+strings.Repeat("x", i))
		time.Sleep(30 * time.Millisecond)
	}
	eventually(t, 15*time.Second, "the watcher to upload burst.txt", func() bool {
		_, ok := c.entry("burst.txt")
		return ok && c.remoteContent("burst.txt") == "version xxxxxxx"
	})
	n := 0
	for _, p := range a.st.committedPaths() {
		if p == "burst.txt" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("burst.txt committed %d times, want 1 after the debounce", n)
	}
	a.write("sub/new.txt", "new dir")
	eventually(t, 15*time.Second, "the watcher to upload sub/new.txt", func() bool {
		_, ok := c.entry("sub/new.txt")
		return ok
	})
}
