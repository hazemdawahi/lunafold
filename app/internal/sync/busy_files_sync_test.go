package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// onMissingCheck runs f after every missing check: between the hash and the send of a round.
func (d *device) onMissingCheck(f func()) {
	d.st.mu.Lock()
	d.st.onMissing = f
	d.st.mu.Unlock()
}

// unsentNames is UnsentPaths, however busy the engine is: that one waits for it only a moment.
func (d *device) unsentNames() (out []string) {
	d.onEngine(func(_ context.Context, e *engine) error { out = e.unsentNames(); return nil })
	return out
}

// onlyFlushes is a device that sends nothing between two flushes.
func onlyFlushes(c *deviceConfig) { c.debounce = time.Hour }

// A program rewrites a few files all the time, always between the hash and the send. The file saved once beside
// them goes up in the same round, and each of the others as one whole reading (D-608).
func TestAQuietFileGoesUpBesideBusyOnes(t *testing.T) {
	for _, busy := range []int{3, 8, 50} {
		t.Run(fmt.Sprint(busy), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			n := 0
			spin := func() {
				n++
				for i := range busy {
					a.write(fmt.Sprintf("cache/b%d.bin", i), strings.Repeat(fmt.Sprintf("version %d of %d\n", n, i), 20+n))
				}
			}
			spin()
			a.onMissingCheck(spin)
			a.write("notes.md", "saved once")
			a.flush()
			if got := c.remoteContent("notes.md"); got != "saved once" {
				t.Fatalf("the quiet file is %q", got)
			}
			for i := range busy {
				p := fmt.Sprintf("cache/b%d.bin", i)
				if got := c.remoteContent(p); got != strings.Repeat(fmt.Sprintf("version %d of %d\n", n, i), 20+n) {
					t.Fatalf("%s is no whole reading of version %d: %.60q", p, n, got)
				}
			}
			if checks := a.st.missingChecks(); checks > 2 {
				t.Fatalf("%d missing checks for one round", checks)
			}
			// The records say what went up, so a scan with nothing new sends nothing.
			a.onMissingCheck(nil)
			before := len(a.st.requests())
			a.flush()
			if after := len(a.st.requests()); after != before {
				t.Fatalf("%d commits of files that did not change", after-before)
			}
		})
	}
}

// The same with a watcher and no flush: nobody waits for the hourly rescan any more.
func TestAQuietFileGoesUpInTheBackgroundBesideBusyOnes(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(50*time.Millisecond))
	var mu gosync.Mutex
	n, on := 0, true
	spin := func() {
		mu.Lock()
		defer mu.Unlock()
		for i := 0; on && i < 8; i++ {
			n++
			_ = os.WriteFile(a.abs(fmt.Sprintf("b%d.bin", i)), fmt.Appendf(nil, "version %d", n), 0o644)
		}
	}
	a.onMissingCheck(spin)
	spin()
	a.write("notes.md", "saved once")
	eventually(t, 20*time.Second, "the quiet file is up", func() bool { _, ok := c.entry("notes.md"); return ok })
	mu.Lock()
	on = false
	mu.Unlock()
	eventually(t, 20*time.Second, "the busy ones are up as they are", func() bool {
		for i := range 8 {
			en, ok := c.entry(fmt.Sprintf("b%d.bin", i))
			want, _ := os.ReadFile(a.abs(fmt.Sprintf("b%d.bin", i)))
			if !ok || en.ContentID != digestBytes(want).ContentID {
				return false
			}
		}
		return true
	})
}

// An edit right after the reading that went up is one more version: the record says what was read.
func TestAnEditRightAfterTheReadingGoesUpNext(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, onlyFlushes)
	a.write("a.txt", "hashed")
	a.onMissingCheck(func() { a.onMissingCheck(nil); a.write("a.txt", "read") })
	a.st.mu.Lock()
	a.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
		if text, _ := a.read("a.txt"); text == "read" {
			if runtime.GOOS == "windows" {
				time.Sleep(20 * time.Millisecond) // it stamps files with a clock that moves in steps of up to 16 ms
			}
			a.write("a.txt", "last") // as long as "read"
		}
		return nil
	}
	a.st.mu.Unlock()
	a.flush()
	if got := c.remoteContent("a.txt"); got != "read" {
		t.Fatalf("the first round sent %q", got)
	}
	if got := a.unsentNames(); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("unsent %v", got)
	}
	a.flush()
	if got := c.remoteContent("a.txt"); got != "last" {
		t.Fatalf("the next round sent %q", got)
	}
	if got := a.unsentNames(); len(got) != 0 {
		t.Fatalf("unsent %v", got)
	}
}

// A key that is saved between the scan and the send stays on this computer (state.md §10.3).
func TestAKeySavedBeforeTheSendStaysHere(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	const key = "sk-ant-api03-0123456789abcdef0123456789abcdef"
	withKey := `{"env": {"ANTHROPIC_API_KEY": "` + key + `"}}`
	a.write("p/.claude/settings.json", `{"model": "opus"}`)
	a.write("p/notes.md", "beside it")
	a.onMissingCheck(func() { a.write("p/.claude/settings.json", withKey) })
	a.flush()
	c.noEntry("p/.claude/settings.json")
	if _, ok := c.base.Blob(contract.SHA256Hex([]byte(withKey))); ok {
		t.Fatal("the key left the computer")
	}
	c.mustEntry("p/notes.md")
	if len(a.warnings(contract.WarnSettingsContainsSecret)) == 0 {
		t.Fatal("no warning")
	}
	if got := a.unsentNames(); len(got) != 0 {
		t.Fatalf("a file that stays here is named: %v", got)
	}
	// So does one that is saved into settings that went up before.
	const clean = `{"model": "sonnet"}`
	a.onMissingCheck(nil)
	a.write("p/.claude/settings.json", clean)
	a.flush()
	a.write("p/.claude/settings.json", withKey)
	a.flush()
	if got := c.remoteContent("p/.claude/settings.json"); got != clean {
		t.Fatalf("the hub has %q", got)
	}
	if got := a.unsentNames(); len(got) != 0 {
		t.Fatalf("settings that stay here are named: %v", got)
	}
}

// A larger file that changes, one that is gone, one that a program empties to save it and a ref of git leave the round, and
// the rest goes up. What waits is named, and the status says so.
func TestWhatLeavesARoundIsNamed(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, onlyFlushes)
	big := strings.Repeat("x", 2<<20)
	a.write("big.bin", big)
	a.write("gone.txt", "soon gone")
	a.write("r/.git/HEAD", "ref: refs/heads/main\n")
	a.write("r/.git/refs/heads/main", strings.Repeat("a", 40)+"\n")
	a.write("r/"+objectPath(strings.Repeat("a", 40)), "a commit")
	a.write("r/"+objectPath(strings.Repeat("b", 40)), "the next one")
	a.write("state.json", `{"step": 1}`)
	a.write("notes.md", "saved once")
	a.onMissingCheck(func() {
		if a.onMissingCheck(nil); a.exists("gone.txt") {
			a.remove("gone.txt")
		}
		a.write("big.bin", big+"more")
		a.write("r/.git/refs/heads/main", strings.Repeat("b", 40)+"\n")
		a.write("state.json", "")
	})
	a.flush()
	c.mustEntry("notes.md")
	for _, p := range []string{"gone.txt", "big.bin", "state.json", "r/.git/refs/heads/main"} {
		c.noEntry(p)
	}
	if got := a.unsentNames(); !slices.Equal(got, []string{"big.bin", "r/.git/refs/heads/main", "state.json"}) {
		t.Fatalf("unsent %v", got)
	}
	if got := a.s.PendingPaths(testNS); !slices.Contains(got, "big.bin") {
		t.Fatalf("pending %v", got)
	}
	if r := a.report(); r.State == contract.SyncIdle {
		t.Fatalf("status %s, %d up", r.State, r.PendingUploads)
	}
	a.write("state.json", `{"step": 2}`)
	a.flush()
	if got := c.remoteContent("state.json"); got != `{"step": 2}` {
		t.Fatalf("state.json is %q", got)
	}
	if got := c.remoteContent("big.bin"); got != big+"more" {
		t.Fatalf("%d bytes of big.bin", len(got))
	}
	if got := c.remoteContent("r/.git/refs/heads/main"); got != strings.Repeat("b", 40)+"\n" {
		t.Fatalf("the ref is %q", got)
	}
	if r := a.report(); r.State != contract.SyncIdle || len(a.s.PendingPaths(testNS)) != 0 {
		t.Fatalf("status %s, pending %v", r.State, a.s.PendingPaths(testNS))
	}
}

// Bytes that broke on the way are sent again, for a small file and for a piece of a larger one.
func TestBytesThatBrokeOnTheWayAreSentAgain(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("small.txt", "small")
	a.write("large.bin", strings.Repeat("y", 3<<20))
	var mu gosync.Mutex
	broke := map[string]bool{}
	a.st.mu.Lock()
	a.st.onPutBlobs = func(_ context.Context, blobs []contract.BlobSource) error {
		mu.Lock()
		defer mu.Unlock()
		sha := blobs[0].SHA256
		if broke[sha] {
			return nil
		}
		broke[sha] = true
		return digestMismatch(sha)
	}
	a.st.mu.Unlock()
	a.flush()
	c.mustEntry("small.txt")
	c.mustEntry("large.bin")
	if len(broke) != 2 {
		t.Fatalf("%d requests broke", len(broke))
	}
}

// Bytes that break every time end the round, and the one after the backoff sends them, with no new write.
func TestBytesThatBreakEveryTimeAreSentLater(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	tries := 0
	r.d.st.mu.Lock()
	r.d.st.onPutBlobs = func(_ context.Context, blobs []contract.BlobSource) error {
		if tries++; tries <= contract.BlobSendTries {
			return digestMismatch(blobs[0].SHA256)
		}
		return nil
	}
	r.d.st.mu.Unlock()
	r.edit("small.txt", "small")
	r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
	if tries != contract.BlobSendTries || r.committed("small.txt") {
		t.Fatalf("%d tries, up %v", tries, r.committed("small.txt"))
	}
	r.until("the next round", 100*time.Millisecond, 5*time.Minute, func() bool { return r.committed("small.txt") })
}

// Right before it is sent, a small file is taken as it is by then. One whose bytes say something about others, or that were
// decided on, waits when they changed: a ref or an index of git, the answer to a rule, a file that is empty all of a sudden.
func TestWhatIsNotTakenOnceItChanged(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, onlyFlushes)
	for _, tc := range []struct {
		path, message, was, is string
		ok                     bool
	}{
		{"a.txt", "", "one", "two", true},
		{"a.txt", "", "one", "", false},
		{"a.txt", "", "", "", true},
		{"a.txt", "takes back 7", "one", "two", false},
		{"a.txt", "takes back 7", "one", "one", true},
		{"r/.git/HEAD", "", "ref: refs/heads/a\n", "ref: refs/heads/b\n", false},
		{"r/.git/index", "", "one", "two", false},
		{"r/.git/index", "", "one", "one", true},
	} {
		a.write(tc.path, tc.was)
		a.onEngine(func(_ context.Context, e *engine) error {
			d, st, err := e.hashFile(tc.path)
			if err != nil {
				return err
			}
			a.write(tc.path, tc.is)
			got, data, ok := e.reread(change{path: tc.path, name: tc.path, op: contract.OpPut, kind: contract.EntryFile, digest: d, st: st, message: tc.message})
			if ok != tc.ok || ok && (string(data) != tc.is || got.digest.ContentID != digestBytes([]byte(tc.is)).ContentID) {
				t.Errorf("%s %q, %q before, %q now: taken %v as %q", tc.path, tc.message, tc.was, tc.is, ok, data)
			}
			return nil
		})
	}
}

// A small file that a program writes just while it is read is read again: one whole reading of it goes up far more often than
// one look alone gets.
func TestAFileWrittenWhileItIsReadIsReadAgain(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, onlyFlushes)
	a.write("log.bin", strings.Repeat("x", 900<<10))
	f, err := os.OpenFile(a.abs("log.bin"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	every := 5 * time.Millisecond // or four times as long as one reading takes on this machine
	a.onEngine(func(_ context.Context, e *engine) error {
		for range 3 {
			start := time.Now()
			if _, _, err := e.readWhole("log.bin"); err != nil {
				return err
			}
			every = max(every, 4*time.Since(start))
		}
		return nil
	})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for i := byte(0); ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(every):
				_, _ = f.WriteAt([]byte{i}, 0)
			}
		}
	}()
	met, gaveUp := 0, 0
	a.onEngine(func(_ context.Context, e *engine) error {
		for end := time.Now().Add(30 * time.Second); met < 30 && time.Now().Before(end); {
			if _, _, err := e.readWhole("log.bin"); errors.Is(err, errFileChanged) {
				met++
			}
			if _, _, ok := e.reread(change{path: "log.bin", name: "log.bin", op: contract.OpPut, kind: contract.EntryFile}); !ok {
				gaveUp++
			}
		}
		return nil
	})
	close(stop)
	<-done
	t.Logf("%d single readings met a write, reread gave up %d times", met, gaveUp)
	if gaveUp > met/2 {
		t.Fatalf("reread gave up %d times, a single reading %d times", gaveUp, met)
	}
}

// A release's flush meets a file that a running command still writes: it is up as one reading, or it has a name.
func TestAFlushNamesAFileThatIsBeingWritten(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(50*time.Millisecond))
	f, err := os.Create(a.abs("out.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Repeat("0123456789abcdef", 4<<20/16)); err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = f.WriteString("one more row\n")
				time.Sleep(200 * time.Microsecond)
			}
		}
	}()
	_, err = a.s.Flush(testCtx(t), testNS, "out.csv")
	pending, unsent := a.s.PendingPaths(testNS), a.s.UnsentPaths(testNS)
	close(stop)
	<-done
	if err != nil || !slices.Contains(pending, "out.csv") || !slices.Contains(unsent, "out.csv") {
		t.Fatalf("err %v, pending %v, unsent %v", err, pending, unsent)
	}
	// It stands still now: the second flush has all of it, though the program holds it open.
	if _, err := a.s.FlushRest(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	if want, _ := os.ReadFile(a.abs("out.csv")); c.mustEntry("out.csv").ContentID != digestBytes(want).ContentID {
		t.Fatal("the second flush left rows behind")
	}
	// The system can tell of the last row a moment after the flush, and the file is looked at once more then.
	eventually(t, 20*time.Second, "nothing pending", func() bool { return len(a.s.PendingPaths(testNS)) == 0 })
}

// Whoever asks right after a flush hears of a file that changed while it went up, also when the engine has no time to answer and
// nobody told of the change: a command that ends would say else that all of its files went.
func TestABusyEngineNamesWhatChangedOnItsWay(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, onlyFlushes)
	a.write("log.txt", "1")
	n := 1
	a.st.mu.Lock()
	a.st.onAsk = func() error {
		n++
		return os.WriteFile(a.abs("log.txt"), []byte(strings.Repeat("x", n)), 0o644)
	}
	a.st.mu.Unlock()
	busy := func(ask func()) {
		t.Helper()
		began, over, ended := make(chan bool), make(chan bool), make(chan error, 1)
		go func() {
			ended <- a.s.engine(testNS).call(testCtx(t), func(context.Context) error { close(began); <-over; return nil })
		}()
		<-began
		ask()
		close(over)
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
	}
	a.flush()
	busy(func() { a.wantStays("log.txt") })
	a.st.mu.Lock()
	a.st.onAsk = nil
	a.st.mu.Unlock()
	a.flush()
	busy(func() { a.wantStays() })
}

// A small file that a program holds open and goes on writing after it went up, a moment ago or long ago: macOS names it only
// when it is closed, so nothing tells of it here.
func TestTheSecondFlushSeesAnOpenFile(t *testing.T) {
	was := busyFileSync
	c := newCluster(t)
	t.Cleanup(func() { busyFileSync = was })
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(time.Hour))
	f, err := os.Create(a.abs("run.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, _ = f.WriteString("one\n")
	a.flush()
	want := "one\n"
	rest := func() {
		t.Helper()
		if _, err := a.s.FlushRest(testCtx(t), testNS); err != nil {
			t.Fatal(err)
		}
		if got := c.remoteContent("run.log"); got != want {
			t.Fatalf("the log is %q", got)
		}
	}
	rest()
	for _, busyFileSync = range []time.Duration{was, time.Nanosecond} {
		a.flush() // the first one of a release: the log stands still
		want += "more\n"
		_, _ = f.WriteString("more\n")
		a.onEngine(func(_ context.Context, e *engine) error {
			e.mu.Lock()
			clear(e.dirty) // what the watcher of another system says
			e.mu.Unlock()
			return nil
		})
		if got := a.unsentNames(); !slices.Equal(got, []string{"run.log"}) {
			t.Fatalf("unsent %v", got)
		}
		rest()
	}
}

// The second flush looks again at what waited, though no event names it: what a lock held back, what left a round, and what
// was too busy.
func TestTheSecondFlushLooksAtWhatWaited(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(time.Hour))
	a.write("r/.git/HEAD", "ref: refs/heads/main\n")
	a.write("r/.git/index.lock", "")
	a.write("left/x/a.txt", "one")
	a.write("busy/x/b.txt", "one")
	a.flush()
	c.noEntry("r/.git/HEAD")
	a.remove("r/.git/index.lock")
	a.write("left/x/a.txt", "two")
	a.write("busy/x/b.txt", "two")
	waitCaughtUp(t, a)
	a.onEngine(func(_ context.Context, e *engine) error {
		e.left["left/x/a.txt"], e.busy["busy/x/b.txt"] = true, true
		clear(e.wentUp) // else they are looked at anyway
		e.mu.Lock()
		clear(e.dirty)
		e.mu.Unlock()
		return nil
	})
	if _, err := a.s.FlushRest(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	c.mustEntry("r/.git/HEAD")
	for _, p := range []string{"left/x/a.txt", "busy/x/b.txt"} {
		if got := c.remoteContent(p); got != "two" {
			t.Errorf("%s is %q", p, got)
		}
	}
	if r := a.report(); r.State != contract.SyncIdle || len(a.s.PendingPaths(testNS)) != 0 {
		t.Fatalf("status %s, pending %v", r.State, a.s.PendingPaths(testNS))
	}
}

// A round that looks at a few paths keeps what waits elsewhere: here a commit is running while a flush meets a conflict, whose
// copy makes it look once more. Whoever goes on hears of the branch, and it goes up once git is done.
func TestARoundKeepsWhatItDidNotLookAt(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("r/.git/HEAD", "ref: refs/heads/main\n")
	a.write("r/.git/refs/heads/main", strings.Repeat("a", 40)+"\n")
	a.write("r/"+objectPath(strings.Repeat("a", 40)), "a commit")
	a.write("r/"+objectPath(strings.Repeat("b", 40)), "the next one")
	a.write("notes.md", "one")
	a.flush()
	first := c.mustEntry("notes.md")
	a.write("r/.git/index.lock", "")
	a.write("r/.git/refs/heads/b2", strings.Repeat("b", 40)+"\n")
	a.write("notes.md", "mine")
	c.commitAs("dev_2", "Beta", c.fileChange("notes.md", "theirs", &contract.Base{Version: &first.Version}))
	a.flush()
	if got := a.s.PendingPaths(testNS); !slices.Contains(got, "r/.git/refs/heads/b2") {
		t.Fatalf("pending %v", got)
	}
	if r := a.report(); r.State != contract.SyncSyncing {
		t.Fatalf("status %s", r.State)
	}
	a.remove("r/.git/index.lock")
	eventually(t, 20*time.Second, "the branch is up", func() bool { _, ok := c.entry("r/.git/refs/heads/b2"); return ok })
	eventually(t, 5*time.Second, "idle", func() bool {
		return a.report().State == contract.SyncIdle && len(a.s.PendingPaths(testNS)) == 0
	})
}

// A file that this user may not read, as a container's root leaves behind, waits for nothing: the folder is idle and no
// release names it. It goes up once he may read it.
func TestAFileNobodyMayReadDoesNotWait(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(50*time.Millisecond))
	a.write("data/base.bin", "of root")
	if err := os.Chmod(a.abs("data/base.bin"), 0); err != nil {
		t.Fatal(err)
	}
	a.write("notes.md", "beside it")
	a.flush()
	c.mustEntry("notes.md")
	waitCaughtUp(t, a)
	eventually(t, 10*time.Second, "idle", func() bool { return a.report().State == contract.SyncIdle && len(a.unsentNames()) == 0 })
	time.Sleep(300 * time.Millisecond) // some debounces: it is not looked at again and again
	if r, names := a.report(), a.unsentNames(); r.State != contract.SyncIdle || len(names) != 0 {
		t.Fatalf("status %s, %d up, unsent %v", r.State, r.PendingUploads, names)
	}
	if err := os.Chmod(a.abs("data/base.bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "the file is up", func() bool { _, ok := c.entry("data/base.bin"); return ok })
}

// The lease of a session was lost, and nobody knows yet who had it since: its folder sends nothing. What was written there is
// named, a new file too, and the status says that something waits.
func TestAFolderThatLostItsLeaseNamesItsFiles(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(50*time.Millisecond))
	a.write("proj/run.log", "one")
	a.write("notes.md", "one")
	a.flush()
	waitCaughtUp(t, a)
	lost := contract.LostLease{SessionID: "s", Epoch: 3, SpaceID: testNS, Cwd: "proj", LastAck: time.Now()}
	time.Sleep(20 * time.Millisecond)
	a.s.OnLeaseLost(lost)
	a.write("proj/run.log", "two, and longer")
	a.write("proj/new.md", "new")
	a.write("notes.md", "two")
	eventually(t, 10*time.Second, "the file beside it is up", func() bool { return c.remoteContent("notes.md") == "two" })
	want := []string{"proj/new.md", "proj/run.log"}
	eventually(t, 10*time.Second, "both have a name", func() bool { return slices.Equal(a.s.UnsentPaths(testNS), want) })
	if r := a.report(); r.State != contract.SyncSyncing || c.remoteContent("proj/run.log") != "one" {
		t.Fatalf("status %s, run.log %q", r.State, c.remoteContent("proj/run.log"))
	}
	a.s.SettleLoss("s", 3, true)
	lost.Until = time.Now()
	a.s.OnLeaseLost(lost)
	a.flush()
	if got := a.unsentNames(); len(got) != 0 || c.remoteContent("proj/run.log") != "two, and longer" {
		t.Fatalf("unsent %v, run.log %q", got, c.remoteContent("proj/run.log"))
	}
}

// A file that grew over maxFileBytes stays here, and the hub keeps the version from before: that one is old.
func TestAFileThatGrewTooLargeIsNamed(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("ckpt.bin", "small")
	a.write("notes.md", "one")
	a.flush()
	if err := grow(a.abs("ckpt.bin"), contract.MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.abs("new.bin"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := grow(a.abs("new.bin"), contract.MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if got := a.unsentNames(); !slices.Equal(got, []string{"ckpt.bin"}) || c.remoteContent("ckpt.bin") != "small" {
		t.Fatalf("unsent %v, the hub has %q", got, c.remoteContent("ckpt.bin"))
	}
}

// waitCaughtUp returns once the watcher has told of all that was written so far.
func waitCaughtUp(t *testing.T, a *device) {
	t.Helper()
	eventually(t, 20*time.Second, "the watcher", func() (told bool) {
		a.onEngine(func(ctx context.Context, e *engine) error { told = e.caughtUp(ctx); return nil })
		return told
	})
}

// deaf is a watcher that tells nothing.
type deaf struct{}

func (deaf) Close() error { return nil }

// A watcher that does not tell in time, or that lost events, leaves the second flush no choice: it looks at everything.
func TestTheSecondFlushWithAWatcherThatFails(t *testing.T) {
	was := markerWait
	c := newCluster(t)
	t.Cleanup(func() { markerWait = was })
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(time.Hour))
	a.write("w/a.txt", "one")
	a.flush()
	rest := func(want string) {
		t.Helper()
		if _, err := a.s.FlushRest(testCtx(t), testNS); err != nil {
			t.Fatal(err)
		}
		if got := c.remoteContent("w/new.txt"); got != want {
			t.Fatalf("the hub has %q, want %q", got, want)
		}
	}
	a.write("w/new.txt", "one")
	waitCaughtUp(t, a)
	a.onEngine(func(_ context.Context, e *engine) error {
		e.mu.Lock()
		clear(e.dirty)
		e.mu.Unlock()
		e.notify(nil, true)
		return nil
	})
	rest("one")

	markerWait = 50 * time.Millisecond
	a.onEngine(func(_ context.Context, e *engine) error {
		e.watch.Close()
		e.watch = deaf{}
		return nil
	})
	a.remove("w/new.txt")
	a.write("w/new.txt", "two")
	a.onEngine(func(_ context.Context, e *engine) error { clear(e.wentUp); return nil }) // else it is looked at again anyway
	rest("two")
}

// A very busy system drops file events and says only that it did. Everything is looked at then, and not at the next full scan,
// which can be an hour away.
func TestLostEventsAreMadeUpForAtOnce(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(50*time.Millisecond))
	a.write("w/a.txt", "one")
	a.flush()
	a.onEngine(func(_ context.Context, e *engine) error {
		e.watch.Close()
		e.watch = deaf{}
		return nil
	})
	eventually(t, 10*time.Second, "what the watcher told before is done", func() (quiet bool) {
		a.onEngine(func(_ context.Context, e *engine) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			quiet = len(e.dirty) == 0 && e.debounceAt.IsZero()
			return nil
		})
		return quiet
	})
	a.write("w/new.txt", "one")
	a.onEngine(func(_ context.Context, e *engine) error { e.notify(nil, true); return nil })
	eventually(t, 10*time.Second, "the new file goes up", func() bool { _, ok := c.entry("w/new.txt"); return ok })
}

// While a round runs, the files it took are not up yet: they are named until it ends.
func TestWhatARunningRoundTookIsNamed(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(time.Hour))
	a.flush()
	n := 0
	eventually(t, 10*time.Second, "the watcher names the file", func() bool {
		n++
		a.write("late.md", fmt.Sprint("edit ", n))
		time.Sleep(100 * time.Millisecond)
		return slices.Contains(a.unsentNames(), "late.md")
	})
	sending, goOn, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	a.onMissingCheck(func() { a.onMissingCheck(nil); close(sending); <-goOn })
	go func() {
		defer close(done)
		_, _ = a.s.FlushRest(testCtx(t), testNS)
	}()
	<-sending
	got := a.s.UnsentPaths(testNS)
	close(goOn)
	<-done
	if !slices.Contains(got, "late.md") {
		t.Fatalf("unsent %v", got)
	}
	if got := a.unsentNames(); len(got) != 0 {
		t.Fatalf("unsent %v after the round", got)
	}
}

// The second flush of a large folder reads what changed and does not walk the folder, and what it could not look at
// again keeps its name: the conflict copy of the first one.
func TestTheSecondFlushReadsOnlyWhatChanged(t *testing.T) {
	files := 5_000
	if n, err := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_MANY_FILES")); err == nil { // 100000 takes minutes to go up first
		files = max(n, files)
	}
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(50*time.Millisecond))
	for i := range files {
		if i%1000 == 0 {
			a.mkdir(fmt.Sprintf("d%d", i/1000))
		}
		if err := os.WriteFile(a.abs(fmt.Sprintf("d%d/f%d", i/1000, i)), fmt.Append(nil, i), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a.flush()
	if _, err := c.base.As("dev_other", "Other").AcquireLock(testCtx(t), testNS, contract.CreateLockRequest{Path: "locked.txt", Reason: contract.LockReasonUser}); err != nil {
		t.Fatal(err)
	}
	a.write("locked.txt", "mine")
	start := time.Now()
	a.flush()
	first := time.Since(start)
	// The system can tell late that the flush itself took the file away: until then its name is on the list too.
	var copies []string
	eventually(t, 20*time.Second, "the conflict copy alone", func() bool { copies = a.s.PendingPaths(testNS); return len(copies) == 1 })
	scans := a.scans()
	before := len(a.st.requests())
	a.write("d3/late.txt", "written while the agent stopped")
	a.write("d4/f4000", "changed")
	start = time.Now()
	if _, err := a.s.FlushRest(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d files: the whole flush took %v, the second one %v", files, first, time.Since(start))
	if got := a.scans(); got != scans {
		t.Fatalf("%d looks at the whole folder", got-scans)
	}
	c.mustEntry("d3/late.txt")
	if got := c.remoteContent("d4/f4000"); got != "changed" {
		t.Fatalf("d4/f4000 is %q", got)
	}
	// Each of the two goes up once, and nothing else does. That can be two commits: the system tells of each file when it likes.
	var sent []string
	for _, r := range a.st.requests()[before:] {
		for _, ch := range r.Changes {
			sent = append(sent, string(ch.Op)+" "+ch.Path)
		}
	}
	if slices.Sort(sent); !slices.Equal(sent, []string{"put d3/late.txt", "put d4/f4000"}) {
		t.Fatalf("sent %v", sent)
	}
	if got := a.s.PendingPaths(testNS); !slices.Equal(got, copies) {
		t.Fatalf("pending %v, before %v", got, copies)
	}
}

// Without a watcher the second flush looks at everything.
func TestTheSecondFlushWithoutAWatcher(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.flush()
	a.write("deep/er/late.txt", "late")
	if _, err := a.s.FlushRest(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	c.mustEntry("deep/er/late.txt")
}

func TestNoIgnoredNameIsMissing(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(time.Hour))
	a.write(".gitignore", "dist/\n")
	a.flush()
	for _, p := range []string{"dist/app.js", "node_modules/x/index.js", ".env", ".lunafold-tmp-0011", "src/a.go"} {
		a.write(p, "x")
	}
	n := 0
	eventually(t, 10*time.Second, "the watcher names the file", func() bool {
		n++ // the watcher's first look at the folder may have sent what was there
		a.write("src/a.go", fmt.Sprint("edit ", n))
		time.Sleep(100 * time.Millisecond)
		return len(a.unsentNames()) > 0
	})
	time.Sleep(200 * time.Millisecond)
	for _, p := range a.unsentNames() {
		if !isUnder(p, "src") {
			t.Errorf("%s is named", p)
		}
	}
}

// A file of 5 GB that grows all the time: a flush ends, the quiet file beside it is up, and the large one has a name.
func TestAHugeFileThatGrows(t *testing.T) {
	if testing.Short() {
		t.Skip("hashes 5 GB")
	}
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceMachine, withWatcher(time.Hour))
	f, err := os.Create(a.abs("model.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(contract.MaxFileBytes - 64<<20); err != nil { // sparse: it takes no room, and grows for an hour before it is too large
		t.Fatal(err)
	}
	var stop atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for !stop.Load() {
			_, _ = f.WriteAt([]byte("step\n"), 0)
			st, _ := f.Stat()
			_ = f.Truncate(st.Size() + 100)
			time.Sleep(5 * time.Millisecond)
		}
	}()
	a.write("notes.md", "saved once")
	start := time.Now()
	a.flush()
	took := time.Since(start)
	unsent, status := a.s.UnsentPaths(testNS), a.report()
	stop.Store(true)
	<-done
	t.Logf("the flush took %v and sent %d bytes", took, a.st.uploaded())
	if status.State != contract.SyncSyncing || status.PendingUploads != 1 {
		t.Errorf("status %s, %d up, while the large file waits", status.State, status.PendingUploads)
	}
	c.mustEntry("notes.md")
	if !slices.Contains(unsent, "model.bin") || a.st.uploaded() > 1<<20 {
		t.Fatalf("unsent %v, %d bytes sent", unsent, a.st.uploaded())
	}
}

// A file that never stands still goes up once in busyFileSyncMs, one that stands still at once, and a flush asks for none of
// that. When the writing ends, the last version goes up (state.md §4.1).
func TestABusyFileGoesUpOnceInAWhile(t *testing.T) {
	const step, soon = 500 * time.Millisecond, 25 * time.Second // a round comes 10 debounces after the first change at the latest
	r := newRetryRig(t, contract.DeviceLaptop, func(c *deviceConfig) { c.debounce = contract.FileSyncDebounceMs * time.Millisecond })
	r.advance(time.Minute, time.Second) // the first look is over
	start, n := r.clk.Now(), 0
	save := func() string { // what the program does all the time
		n++
		text := fmt.Sprint("row ", n)
		r.d.write("busy.db", text)
		r.d.setMtime("busy.db", r.clk.Now())
		r.e.notify([]string{"busy.db"}, false)
		return text
	}
	var ups []time.Duration
	last, quiet := "", map[string]time.Duration{}
	for at := time.Duration(0); at < 3*busyFileSync; at = r.clk.Now().Sub(start) {
		save()
		for i, when := range []time.Duration{30 * time.Second, 100 * time.Second} { // beside it, a file that is saved twice
			if text := fmt.Sprint("edit ", i); at == when {
				r.d.write("quiet.md", text)
				r.d.setMtime("quiet.md", r.clk.Now())
				r.e.notify([]string{"quiet.md"}, false)
				quiet[text] = 0
			} else if at > when && quiet[text] == 0 && r.committed("quiet.md") && r.c.remoteContent("quiet.md") == text {
				quiet[text] = at - when
			}
		}
		r.advance(step, step)
		if r.committed("busy.db") && r.c.remoteContent("busy.db") != last {
			last = r.c.remoteContent("busy.db")
			ups = append(ups, r.clk.Now().Sub(start))
		}
		since := at // when it went up last, or began
		if len(ups) > 0 {
			since -= ups[len(ups)-1]
		}
		if s := r.d.report(); since > 2*contract.FileSyncDebounceMs*time.Millisecond+step && (s.State == contract.SyncIdle || s.PendingUploads == 0) {
			t.Fatalf("%s, %d up after %v, while the busy file waits", s.State, s.PendingUploads, at)
		}
	}
	if len(ups) != 3 || ups[0] > soon {
		t.Fatalf("the busy file went up at %v", ups)
	}
	for i := 1; i < len(ups); i++ {
		if gap := ups[i] - ups[i-1]; gap < busyFileSync || gap > busyFileSync+soon {
			t.Errorf("the busy file went up at %v", ups)
		}
	}
	for text, took := range quiet {
		if took == 0 || took > soon {
			t.Errorf("%q of the quiet file took %v", text, took)
		}
	}
	for range 3 {
		if text := save(); r.d.flush() == 0 || r.c.remoteContent("busy.db") != text {
			t.Errorf("a flush left %q here", text)
		}
		r.clk.Advance(step)
	}
	text := save()
	r.until("its last version", step, busyFileSync+soon, func() bool { return r.c.remoteContent("busy.db") == text })
	r.settle()
	if s := r.d.report(); s.State != contract.SyncIdle {
		t.Errorf("status %s, %d up", s.State, s.PendingUploads)
	}
}

// A build before D-608 recorded a download as written while its folder went away. A full scan fetches it again, and leaves
// alone what this device does not keep.
func TestAFullScanFetchesWhatWasNeverWritten(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.write("b/README.md", "of b")
	a.write("b/src/main.go", "package main")
	a.flush()
	b.apply()
	e := b.s.engine(testNS)
	if err := e.call(testCtx(t), func(context.Context) error {
		if err := os.Remove(b.abs("b/README.md")); err != nil {
			return err
		}
		r := *e.recs["b/README.md"]
		r.Local = localStat{}
		e.setRec("b/README.md", &r)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b.flush()
	b.mustRead("b/README.md", "of b")
	c.mustEntry("b/README.md")
	calls := b.st.indexCalls()
	b.flush()
	if got := b.st.indexCalls(); got != calls {
		t.Fatalf("%d more index requests with nothing missing", got-calls)
	}
}

func (d *device) scans() (n int) {
	d.t.Helper()
	e := d.s.engine(testNS)
	if err := e.call(testCtx(d.t), func(context.Context) error { n = e.scans; return nil }); err != nil {
		d.t.Fatal(err)
	}
	return n
}
