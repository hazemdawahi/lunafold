package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// Folders that are kept on one computer (contracts/keep-here.md).

func withKeeping() deviceOption { return func(c *deviceConfig) { c.keeping = true } }

// asking is the list of a device; before is called before each look at it.
type asking struct {
	*keephere.Store
	before func()
}

func (a asking) Look(spaceID, root string) func(rel string, dir bool) contract.KeepState {
	if a.before != nil {
		a.before()
	}
	return a.Store.Look(spaceID, root)
}

func (d *device) openKept() {
	d.t.Helper()
	s, err := keephere.Open(filepath.Join(d.stateDir, "own"))
	if err != nil {
		d.t.Fatal(err)
	}
	d.kept = s
}

// entry writes the entry of a click on p, or of another computer's row, without telling the sync.
func (d *device) entry(f keephere.Folder) keephere.Folder {
	d.t.Helper()
	f.SpaceID = testNS
	f, err := d.kept.Keep(d.root, f)
	if err != nil {
		d.t.Fatal(err)
	}
	return f
}

// keep is the click on p as far as the file sync is asked, with the router's yes.
func (d *device) keep(p string) keephere.Folder {
	d.t.Helper()
	f := d.stopping(p)
	if _, err := d.s.Settle(testCtx(d.t), testNS); err != nil {
		d.t.Fatalf("%s: Settle: %v", d.name, err)
	}
	if !d.s.AtRouter(testNS, p) {
		f.HubPath, f.Since = "", 0
	}
	f.State = contract.KeepKept
	d.entry(f)
	d.take(p, contract.KeepKept)
	return f
}

func (d *device) stopping(p string) keephere.Folder {
	d.t.Helper()
	f := d.entry(keephere.Folder{Path: p, HubPath: p, Since: time.Now().UnixMilli(), State: contract.KeepStopping})
	d.take(p, contract.KeepStopping)
	return f
}

// closed is the row of another computer.
func (d *device) closed(p string) keephere.Folder {
	d.t.Helper()
	f := d.entry(keephere.Folder{Path: p, HubPath: p, State: contract.KeepKept, By: &keephere.Holder{DeviceID: "dev_other", Name: "Other"}})
	d.take(p, contract.KeepKept)
	return f
}

func (d *device) take(p string, st contract.KeepState) {
	d.t.Helper()
	if err := d.s.Keep(testCtx(d.t), testNS, p, st); err != nil {
		d.t.Fatalf("%s: Keep: %v", d.name, err)
	}
}

// lift is "Sync again" for the entry with the id of f, as the program asks it of the file sync.
func (d *device) lift(f keephere.Folder) error {
	return d.s.Lift(testCtx(d.t), testNS, d.liftOf(f))
}

func (d *device) liftOf(f keephere.Folder) contract.Lift {
	list := d.kept.List()
	f = list[slices.IndexFunc(list, func(o keephere.Folder) bool { return o.ID == f.ID })]
	return contract.Lift{Path: f.Path, HubPath: f.HubPath, Was: f.Was, Own: f.By == nil && f.HubPath != "",
		Still: func(p string) bool {
			return slices.ContainsFunc(d.kept.List(), func(o keephere.Folder) bool {
				return o.ID != f.ID && slices.ContainsFunc(append([]string{o.Path, o.HubPath}, o.Was...), func(q string) bool { return q != "" && isUnder(p, q) })
			})
		},
		Drop: func() error { return d.kept.Drop(f.ID, d.root, f.Path) }}
}

func (d *device) mustLift(f keephere.Folder) {
	d.t.Helper()
	if err := d.lift(f); err != nil {
		d.t.Fatalf("%s: Lift: %v", d.name, err)
	}
}

// named are all paths that the device sent the router in a commit.
func (d *device) named() string {
	var b strings.Builder
	for _, r := range d.st.requests() {
		for _, c := range r.Changes {
			fmt.Fprintln(&b, c.Op, c.Path, c.From, c.To, c.MovedFrom)
			if c.ConflictOf != nil {
				fmt.Fprintln(&b, "conflict of", c.ConflictOf.Path)
			}
		}
	}
	return b.String()
}

func (d *device) neverNamed(words ...string) {
	d.t.Helper()
	for _, w := range words {
		if n := d.named(); strings.Contains(n, w) {
			d.t.Fatalf("%s sent %q to the router:\n%s", d.name, w, n)
		}
	}
}

func (c *cluster) wants(prefix string, want ...string) {
	c.t.Helper()
	if got := c.remotePaths(prefix); !slices.Equal(got, want) {
		c.t.Fatalf("the router has %q below %q, not %q", got, prefix, want)
	}
}

func (c *cluster) keepPair(files map[string]string) (a, b *device) {
	c.t.Helper()
	a = c.device("Alpha", contract.DeviceLaptop, withKeeping())
	b = c.device("Beta", contract.DeviceLaptop, withKeeping())
	for p, s := range files {
		a.write(p, s)
	}
	a.flush()
	b.apply()
	a.st.mu.Lock()
	a.st.commits = nil // named: from here on
	a.st.mu.Unlock()
	return a, b
}

func (d *device) edit(p, text string) { // as another device's sync does
	d.t.Helper()
	d.write(p, text)
	d.flush()
}

func TestKeepBeforeTheFirstRound(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withFiles(map[string]string{"diary/.git/HEAD": "x", "diary/day.txt": "secret", "work/a.txt": "a"}),
		withBefore(func(d *device) { d.entry(keephere.Folder{Path: "diary", State: contract.KeepKept}) }))
	a.write("diary/more.txt", "secret 2")
	a.flush()
	c.wants("", "work", "work/a.txt")
	a.neverNamed("diary")
	if a.st.uploaded() != 1 {
		t.Fatalf("%d bytes went up, not the one of the other project", a.st.uploaded())
	}
	if a.s.AtRouter(testNS, "diary") {
		t.Fatal("the router is said to have the folder")
	}
}

// While the click is not at its end nothing goes up and what others changed still comes; then neither.
func TestKeepStopsUpFirstThenBoth(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "1", "q/x.txt": "1"})
	f := a.stopping("p")
	a.write("p/a.txt", "mine")
	a.write("p/new.txt", "mine")
	a.write("q/x.txt", "2")
	a.flush()
	if c.remoteContent("p/a.txt") != "1" || c.remoteContent("q/x.txt") != "2" {
		t.Fatal("the folder still went up, or the other one did not")
	}
	c.noEntry("p/new.txt")
	b.edit("p/b.txt", "from beta")
	b.edit("p/c.txt", "from beta")
	a.apply()
	a.mustRead("p/b.txt", "from beta")
	a.mustRead("p/c.txt", "from beta")
	a.mustRead("p/a.txt", "mine")
	if a.s.Coming(testNS, "p") || !a.s.AtRouter(testNS, "p") {
		t.Fatal("something still comes, or the router is said to have nothing")
	}
	// Changed on both sides: both files stay, and the copy stays here.
	b.edit("p/a.txt", "theirs")
	a.apply()
	a.mustRead("p/a.txt", "theirs")
	copies := a.conflictCopies("p", "a.txt")
	if len(copies) != 1 {
		t.Fatalf("the copies of a.txt are %q", copies)
	}
	a.mustRead("p/"+copies[0], "mine")
	a.remove("p/" + copies[0])

	f.State = contract.KeepKept
	a.entry(f)
	a.take("p", contract.KeepKept)
	b.edit("p/b.txt", "later")
	b.remove("p/c.txt")
	b.flush()
	a.apply()
	a.rescan()
	a.mustRead("p/b.txt", "from beta")
	a.mustRead("p/c.txt", "from beta")
	a.neverNamed("p/")
	if n := a.names("p"); !slices.Equal(n, []string{keephere.Mark, "a.txt", "b.txt", "c.txt", "new.txt"}) {
		t.Fatalf("the folder has %q", n)
	}
	a.restart()
	a.flush()
	a.neverNamed("p/")
}

// No line and no permission of the owner takes a folder back into the sync.
func TestNothingTakesAKeptFolderBack(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withOverrides("p/.env"), withBefore(func(d *device) {
		d.entry(keephere.Folder{Path: "p", State: contract.KeepKept})
	}))
	a.write(".lunafoldignore", "!p\n!p/**\n!/p/a.txt\n")
	a.write(".gitignore", "!p\n!p/**\n")
	a.write("p/.lunafoldignore", "!*\n")
	a.write("p/a.txt", "a")
	a.write("p/.env", "A=1")
	a.write("p/.claude/settings.json", "{}")
	a.write("p/.git/HEAD", "ref: refs/heads/main\n")
	a.flush()
	c.wants("", ".gitignore", ".lunafoldignore")
}

// Keep returns when the commit that is on its way was answered.
func TestKeepWaitsForTheCommitOnItsWay(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	at, goOn := make(chan struct{}), make(chan struct{})
	var once gosync.Once
	a.st.mu.Lock()
	a.st.onCommit = func(contract.CommitRequest) error {
		once.Do(func() { close(at); <-goOn })
		return nil
	}
	a.st.mu.Unlock()
	a.write("p/a.txt", "a")
	flushed := make(chan error, 1)
	go func() { _, err := a.s.Flush(testCtx(t), testNS); flushed <- err }()
	<-at
	a.entry(keephere.Folder{Path: "p", HubPath: "p", State: contract.KeepStopping})
	kept := make(chan error, 1)
	go func() { kept <- a.s.Keep(testCtx(t), testNS, "p", contract.KeepStopping) }()
	select {
	case err := <-kept:
		t.Fatalf("Keep returned (%v) while a commit was on its way", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(goOn)
	if err := errors.Join(<-kept, <-flushed); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Settle(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	if !a.s.AtRouter(testNS, "p") {
		t.Fatal("the commit landed, and the router is said to have nothing")
	}
}

// A commit whose answer was lost is in the feed, and Settle finds it.
func TestSettleFindsACommitWithoutItsAnswer(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late=%v", late), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
			cut := contract.NewError(contract.CodeUnavailable, "the line was cut")
			cut.Retryable = true
			var once gosync.Once
			lands := make(chan struct{})
			a.st.mu.Lock()
			a.st.onCommitCtx = func(_ context.Context, req contract.CommitRequest) error {
				lost := false
				once.Do(func() {
					lost = true
					land := func() {
						if _, err := a.st.Storage.Commit(context.Background(), testNS, req); err != nil {
							t.Error(err)
						}
						close(lands)
					}
					if late { // it reaches the router after the next look at the feed
						time.AfterFunc(300*time.Millisecond, land)
					} else {
						land()
					}
				})
				if lost {
					return cut
				}
				return nil
			}
			a.st.mu.Unlock()
			a.write("p/a.txt", "a")
			if _, err := a.s.Flush(testCtx(t), testNS); err == nil {
				t.Fatal("the flush knows an answer that was lost")
			}
			a.stopping("p")
			if _, err := a.s.Settle(testCtx(t), testNS); err != nil {
				t.Fatal(err)
			}
			<-lands
			if !a.s.AtRouter(testNS, "p") {
				t.Fatal("Settle did not find the commit whose answer was lost")
			}
		})
	}
}

// A click ends the upload of contents, and the rest of the batch goes on.
func TestKeepEndsAnUploadOnItsWay(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	at := make(chan struct{})
	var once gosync.Once
	a.st.mu.Lock()
	a.st.onPutBlobs = func(ctx context.Context, _ []contract.BlobSource) error {
		var err error
		once.Do(func() { close(at); <-ctx.Done(); err = ctx.Err() })
		return err
	}
	a.st.mu.Unlock()
	a.write("w/p/a.txt", "private")
	a.write("w/a.txt", "open")
	flushed := make(chan error, 1)
	go func() { _, err := a.s.Flush(testCtx(t), testNS); flushed <- err }()
	<-at
	a.entry(keephere.Folder{Path: "w/p", HubPath: "w/p", State: contract.KeepStopping})
	a.take("w/p", contract.KeepStopping)
	if err := <-flushed; err != nil {
		t.Fatal(err)
	}
	c.wants("", "w", "w/a.txt")
	a.neverNamed("w/p")
}

// The click falls between any two looks at the list while a folder goes up, for the first time or with a change: no commit that
// comes after it names the folder, no content of it goes, no document of it is locked, and the files beside it are at the router.
func TestTheClickBeforeEachLook(t *testing.T) {
	for _, first := range []bool{true, false} {
		looks := 1
		for n := 1; n <= looks; n++ {
			var mu gosync.Mutex
			var click func()
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), func(cfg *deviceConfig) {
				cfg.asked = func() {
					mu.Lock()
					defer mu.Unlock()
					if click != nil {
						click()
					}
				}
			})
			if !first {
				a.write("w/p/a.txt", "one")
				a.write("w/p/b.txt", "one")
				a.flush()
			}
			locks := func() (n int) {
				list, err := c.base.Locks(testCtx(t), testNS, "")
				if err != nil {
					t.Error(err)
				}
				for _, l := range list {
					if isUnder(l.Path, "w/p") {
						n++
					}
				}
				return n
			}
			asked, before, locked := 0, -1, 0
			mu.Lock()
			click = func() {
				if asked++; asked == n {
					a.entry(keephere.Folder{Path: "w/p", HubPath: "w/p", State: contract.KeepStopping})
					before, locked = len(a.st.requests()), locks()
				}
			}
			mu.Unlock()
			a.st.mu.Lock()
			a.st.onPutBlobs = func(_ context.Context, blobs []contract.BlobSource) error {
				mu.Lock()
				defer mu.Unlock()
				if before >= 0 && slices.ContainsFunc(blobs, func(b contract.BlobSource) bool { return b.Size == int64(len("private")) }) {
					t.Errorf("first %v, look %d: a content goes up after the click", first, n)
				}
				return nil
			}
			a.st.mu.Unlock()
			a.write("w/p/a.txt", "private")
			a.write("w/p/c.txt", "private")
			a.write("w/p/doc.docx", "private")
			a.write("w/p/~$doc.docx", "")
			if !first {
				a.remove("w/p/b.txt")
			}
			a.write("w/beside.md", "open")
			a.flush()
			mu.Lock()
			looks, click = max(looks, asked), nil
			mu.Unlock()
			if before < 0 {
				continue // this time it looked less often
			}
			if got := locks(); got != locked {
				t.Errorf("first %v, look %d: %d documents were locked at the click, and now %d", first, n, locked, got)
			}
			a.take("w/p", contract.KeepStopping)
			a.flush()
			if got := locks(); got != 0 {
				t.Errorf("first %v, look %d: %d documents stay locked", first, n, got)
			}
			c.mustEntry("w/beside.md")
			for _, r := range a.st.requests()[before:] {
				for _, ch := range r.Changes {
					if isUnder(ch.Path, "w/p") {
						t.Errorf("first %v, look %d: %s %s goes after the click", first, n, ch.Op, ch.Path)
					}
				}
			}
			a.stop()
		}
		t.Logf("first %v: %d looks", first, looks)
	}
}

// A long scan lies between a look at the list and a word to the router, or a wait for its answer: the lock of a document and an
// old version that goes back up ask the list once more.
func TestTheClickAfterTheScan(t *testing.T) {
	c := newCluster(t)
	a, _ := c.keepPair(map[string]string{"p/doc.docx": "1", "p/a.txt": "1"})
	was := c.mustEntry("p/a.txt").Version
	a.write("p/~$doc.docx", "")
	e := a.s.engine(testNS)
	if err := e.callFirst(testCtx(t), func(ctx context.Context) error {
		out, err := e.scan(ctx, true, nil)
		if err != nil {
			return err
		}
		if len(out.owners) != 1 {
			t.Errorf("the scan met no document that is open: %v", out.owners)
		}
		a.entry(keephere.Folder{Path: "p", HubPath: "p", State: contract.KeepStopping})
		e.syncOwnerLocks(ctx, out)
		if err := e.restoreVersion(ctx, "p/a.txt", e.recs["p/a.txt"], contract.BaseVersion(was)); !errors.Is(err, errKeptNow) {
			t.Errorf("an old version goes back up: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if locks, err := c.base.Locks(testCtx(t), testNS, ""); err != nil || len(locks) != 0 {
		t.Errorf("the locks are %+v, %v", locks, err)
	}
	if v := c.mustEntry("p/a.txt").Version; v != was {
		t.Errorf("the router has version %d, not %d", v, was)
	}
}

// The rule holds while the space is paused and while no router answers.
func TestKeepWhilePausedAndWithoutARouter(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withFiles(map[string]string{"p/a.txt": "a"}))
	away := contract.NewError(contract.CodeUnavailable, "no router")
	away.Retryable = true
	a.st.mu.Lock()
	a.st.onAsk = func() error { return away }
	a.st.mu.Unlock()
	a.s.Pause(testNS, string(contract.SyncPauseUser), time.Time{})
	a.write("p/b.txt", "b")
	a.stopping("p")
	if _, err := a.s.Settle(testCtx(t), testNS); err == nil {
		t.Fatal("Settle knows what the router has while nobody answers")
	}
	a.s.Resume(testNS)
	if _, err := a.s.Settle(testCtx(t), testNS); err == nil {
		t.Fatal("Settle knows what the router has while nobody answers")
	}
	a.st.mu.Lock()
	a.st.onAsk = nil
	a.st.mu.Unlock()
	a.write("q.txt", "q")
	a.flush()
	c.wants("", "p", "p/a.txt", "q.txt")
	a.neverNamed("b.txt")
}

// The click comes in the middle of a first copy that comes down: what is missing here still comes.
func TestKeepInTheMiddleOfAFirstCopyDown(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	for i := range 30 {
		a.write(fmt.Sprintf("p/f%02d.txt", i), fmt.Sprint("text ", i))
	}
	a.flush()
	n := 0
	reached, goOn := make(chan struct{}), make(chan struct{})
	d := c.device("Delta", contract.DeviceLaptop, withKeeping())
	d.stop()
	d.stateDir, d.root = t.TempDir(), filepath.Join(t.TempDir(), "again")
	d.mkdir("")
	d.openKept()
	var mu gosync.Mutex
	d.st.mu.Lock()
	d.st.onGetBlob = func(string) error {
		mu.Lock()
		n++
		first := n == 10
		mu.Unlock()
		if first {
			close(reached)
			<-goOn
		}
		return nil
	}
	d.st.mu.Unlock()
	d.begin()
	<-reached
	d.entry(keephere.Folder{Path: "p", HubPath: "p", State: contract.KeepStopping})
	d.take("p", contract.KeepStopping)
	d.write("p/own.txt", "mine")
	close(goOn)
	if _, err := d.s.Settle(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	if d.s.Coming(testNS, "p") {
		t.Fatal("the folder is still on its way")
	}
	for i := range 30 {
		d.mustRead(fmt.Sprintf("p/f%02d.txt", i), fmt.Sprint("text ", i))
	}
	d.flush()
	d.neverNamed("p/")
}

// A kept folder that is renamed, with the program running, off, or together with the folder around it.
func TestAKeptFolderIsRenamed(t *testing.T) {
	for _, off := range []bool{false, true} {
		t.Run(fmt.Sprintf("off=%v", off), func(t *testing.T) {
			c := newCluster(t)
			a, b := c.keepPair(map[string]string{"p/.git/HEAD": "ref: refs/heads/main\n", "p/a.txt": "1", "out/in/x.txt": "1", "out/y.txt": "1", "out/.git/HEAD": "ref: refs/heads/main\n"})
			a.write("only/x", "1")
			a.keep("only") // the router never has it
			a.keep("p")
			a.keep("out/in")
			move := func(from, to string) {
				if err := renameDir(a.abs(from), a.abs(to)); err != nil {
					t.Fatal(err)
				}
			}
			if off {
				a.stop()
			}
			move("p", "secretname")
			move("out", "moved")
			move("only", "other")
			if off {
				a.start()
			}
			a.rescan()
			a.flush()
			a.neverNamed("secretname", "moved/in", "only", "other")
			var paths []string
			for _, f := range a.kept.List() {
				paths = append(paths, f.Path+"<"+f.HubPath)
			}
			if !slices.Equal(paths, []string{"other<", "secretname<p", "moved/in<out/in"}) {
				t.Fatalf("the list says %q", paths)
			}
			c.mustEntry("p/a.txt")
			c.mustEntry("out/in/x.txt")
			c.mustEntry("moved/y.txt")
			c.noEntry("out/y.txt")
			b.apply()
			b.mustRead("p/a.txt", "1")
			b.mustRead("out/in/x.txt", "1")
			if a.exists("p") || a.exists("out") {
				t.Fatalf("a folder came back: %q", a.names(""))
			}
		})
	}
}

// The mark of a folder that has no .git goes with git clean of the project around it. The path keeps it, and so does the list
// when that project is renamed before anybody looked.
func TestAKeptFolderWithoutItsMarkMovesWithTheProjectAroundIt(t *testing.T) {
	c := newCluster(t)
	a, _ := c.keepPair(map[string]string{"out/.git/HEAD": "ref: refs/heads/main\n", "out/y.txt": "1", "out/z.txt": "2"})
	a.write("out/in/x.txt", "private")
	a.keep("out/in")
	a.stop()
	a.remove("out/in/" + keephere.Mark)
	if err := renameDir(a.abs("out"), a.abs("moved")); err != nil {
		t.Fatal(err)
	}
	a.start()
	a.flush()
	a.neverNamed("/in")
	if !a.exists("moved/in/" + keephere.Mark) {
		t.Fatal("the mark was not written again")
	}
	if p := a.kept.List()[0].Path; p != "moved/in" {
		t.Fatalf("the list says %q", p)
	}
	c.mustEntry("moved/y.txt")
}

// A copy stays here as well, also while a program still makes it and the mark comes last.
func TestACopyOfAKeptFolder(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withFiles(nil))
	a.write("p/a.txt", "private")
	a.write("p/sub/b.txt", "private too")
	a.keep("p")
	c.wants("")
	a.mkdir("copy")
	a.rescan()
	a.write("copy/a.txt", "priv")
	a.rescan()
	a.write("copy/a.txt", "private")
	a.write("copy/sub/b.txt", "private too")
	a.flush()
	a.neverNamed("copy")
	data, err := os.ReadFile(a.abs("p/" + keephere.MarkID))
	if err != nil {
		t.Fatal(err)
	}
	a.write("copy/"+keephere.MarkID, string(data))
	a.write("new/a.txt", "a text of its own")
	a.write("new/c.txt", "another project")
	a.flush()
	a.neverNamed("copy")
	c.mustEntry("new/c.txt")
	list := a.kept.List()
	if len(list) != 2 || list[1].Path != "copy" || list[1].ID == list[0].ID || list[1].HubPath != "" || list[1].State != contract.KeepKept {
		t.Fatalf("the list says %+v", list)
	}
}

// One file that a kept folder has too makes a new folder wait for the mark: a program may write the others under names of its own,
// and somebody may have put a note there. A repository is no copy for what git writes into every one, and nothing waits for long:
// a folder in which nothing was written for a minute is a project like any other.
func TestOneFileTellsACopy(t *testing.T) {
	was := busyFileSync
	t.Cleanup(func() { busyFileSync = was })
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withFiles(nil))
	// In each copy the file that tells it comes first: the click's own next look can fall between any two of these.
	git := func(dir, index string) {
		a.write(dir+"/.git/index", index)
		a.write(dir+"/.git/HEAD", "ref: refs/heads/main\n")
		a.write(dir+"/.git/config", "[core]\n\tbare = false\n")
	}
	a.write("p/a.txt", "private")
	a.write("p/b.txt", "private too")
	a.write("p/empty.txt", "")
	git("p", "the index of p")
	a.keep("p")
	a.write("rsync/a.txt", "private")
	a.write("rsync/.b.txt.Xy12Zq", "priv")
	a.write("noted/b.txt", "private too")
	a.write("noted/note.txt", "a copy of p")
	git("inner", "the index of p")
	a.write("inner/lib/c.txt", "1")
	git("other", "the index of another one")
	a.write("other/empty.txt", "")
	a.write("other/a.txt", "of another one")
	a.flush()
	c.wants("", "other", "other/.git", "other/.git/HEAD", "other/.git/config", "other/.git/index", "other/a.txt", "other/empty.txt")
	a.neverNamed("rsync", "noted", "inner")
	data, err := os.ReadFile(a.abs("p/.git/" + keephere.GitMark))
	if err != nil {
		t.Fatal(err)
	}
	a.write("inner/.git/"+keephere.GitMark, string(data))
	a.write("rsync/"+keephere.MarkID, string(data))
	busyFileSync = time.Nanosecond // the minute is over
	a.flush()
	a.neverNamed("rsync", "inner")
	c.mustEntry("noted/b.txt")
}

// What another machine does with the folder around a kept one leaves that one where it is.
func TestTheFolderAroundAKeptOneGoesOnAnotherMachine(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"out/y.txt": "1", "out/in/x.txt": "1", "far/y.txt": "1", "far/in/x.txt": "1"})
	a.write("far/in/own.txt", "2")
	a.keep("far/in")
	a.keep("out/in")
	a.write("out/in/x.txt", "mine")
	b.remove("out")
	b.flush()
	if err := renameDir(b.abs("far"), b.abs("near")); err != nil {
		t.Fatal(err)
	}
	b.flush()
	a.apply()
	a.flush()
	a.mustRead("out/in/x.txt", "mine")
	a.mustRead("far/in/x.txt", "1")
	a.mustRead("far/in/own.txt", "2")
	a.mustRead("near/y.txt", "1")
	if a.exists("out/y.txt") || a.exists("far/y.txt") {
		t.Fatal("the folder around it did not go")
	}
	a.neverNamed("/in")
	for _, w := range a.s.Warnings() {
		if s := fmt.Sprint(w); strings.Contains(s, "in/") {
			t.Fatalf("a warning names the folder: %s", s)
		}
	}
	for _, f := range a.kept.List() {
		a.mustLift(f)
	}
	a.flush()
	if c.remoteContent("out/in/x.txt") != "mine" || c.remoteContent("far/in/own.txt") != "2" {
		t.Fatal("the folders did not go up again")
	}
}

// The mark comes while the contents of a new folder are on their way: no commit names it.
func TestAMarkThatComesDuringTheUpload(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	a.write("w/.git/HEAD", "ref: refs/heads/main\n")
	a.write("w/a.txt", "open")
	a.write("w/copy/x.txt", "private")
	var once gosync.Once
	a.st.mu.Lock()
	a.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
		once.Do(func() { a.write("w/copy/"+keephere.MarkID, "kep_somebody\ndev_other\n") })
		return nil
	}
	a.st.mu.Unlock()
	a.flush()
	a.neverNamed("copy")
	c.mustEntry("w/a.txt")
	a.flush()
	a.neverNamed("copy")
	if l := a.kept.List(); len(l) != 1 || l[0].Path != "w/copy" || l[0].By == nil {
		t.Fatalf("the list says %+v", l)
	}
}

// The owner deletes the folder around a kept one here: the router keeps what it has of the kept one.
func TestTheFolderAroundAKeptOneGoesHere(t *testing.T) {
	c := newCluster(t)
	a, _ := c.keepPair(map[string]string{"q.txt": "1", "out/y.txt": "1", "out/sub/z.txt": "1", "out/in/x.txt": "1"})
	f := a.keep("out/in")
	a.remove("out")
	a.flush()
	c.wants("out", "out", "out/in", "out/in/x.txt")
	a.write("out", "a file now")
	a.flush()
	c.wants("out", "out", "out/in", "out/in/x.txt")
	a.remove("out")
	// Moved out of the linked folder, and in again.
	a.write("out/y.txt", "2")
	a.flush()
	if err := renameDir(a.abs("out"), a.root+".away"); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if err := renameDir(a.root+".away", a.abs("out")); err != nil {
		t.Fatal(err)
	}
	a.flush()
	c.wants("out", "out", "out/in", "out/in/x.txt", "out/y.txt")
	a.remove("out")
	a.flush()
	a.mustLift(f) // the whole folder is away: it comes again
	a.flush()
	a.mustRead("out/in/x.txt", "1")
	c.wants("out", "out", "out/in", "out/in/x.txt")
}

// close is a router that has closed p, before the device heard of it.
func (d *device) close(p string) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	d.st.onCommit = func(req contract.CommitRequest) error { return lockedAt(req, p, d.id) }
}

// lockedAt is the hub's answer to a commit into the folder p, which the device by keeps.
func lockedAt(req contract.CommitRequest, p, by string) error {
	for _, ch := range req.Changes {
		if isUnder(ch.Path, p) || ch.Op == contract.OpDelete && ch.Recursive != nil && *ch.Recursive && isUnder(p, ch.Path) {
			return contract.NewError(contract.CodeLocked, "closed").WithDetails(map[string]any{"path": ch.Path, "lock": contract.Lock{
				LockID: "kep_x", Path: p, Depth: contract.DepthInfinity, Kept: true, Reason: contract.LockReasonUser,
				Holder: contract.LockHolder{Kind: contract.HolderDevice, ID: by}, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}})
		}
	}
	return nil
}

// A folder that the router has closed and this device has not heard of: the rest of the commit arrives, and no copy is made.
func TestAClosedFolderThatIsNewsHere(t *testing.T) {
	c := newCluster(t)
	a, _ := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "1", "q/x.txt": "1"})
	a.close("p") // the lock of a computer of one's own counts too
	a.write("p/a.txt", "2")
	a.write("q/x.txt", "2")
	a.flush()
	if c.remoteContent("q/x.txt") != "2" || c.remoteContent("p/a.txt") != "1" {
		t.Fatal("one folder held the other back, or the closed one took a change")
	}
	if n := a.names("p"); !slices.Equal(n, []string{"a.txt", "b.txt"}) {
		t.Fatalf("a copy was made: %q", n)
	}
	a.remove("p")
	a.write("q/y.txt", "1")
	a.flush()
	c.mustEntry("q/y.txt")
	c.mustEntry("p/b.txt")
	a.closed("p") // the list arrives
	if p := a.s.PendingPaths(testNS); len(p) != 0 {
		t.Fatalf("%q still waits", p)
	}
}

// The table of "Sync again", on the computer that keeps the folder and on another one.
func TestLift(t *testing.T) {
	files := map[string]string{"q.txt": "1", "p/same.txt": "1", "p/newer.txt": "1", "p/both.txt": "1", "p/lost.txt": "1", "p/gone.txt": "1", "p/edited.txt": "1", "p/d/deep.txt": "1"}
	for _, own := range []bool{true, false} {
		for _, away := range []bool{false, true} {
			t.Run(fmt.Sprintf("own=%v,away=%v", own, away), func(t *testing.T) {
				c := newCluster(t)
				a, b := c.keepPair(files)
				var f keephere.Folder
				if own {
					f = a.keep("p")
				} else {
					f = a.closed("p")
				}
				// What the router got right before it closed the folder, and this device never heard.
				b.write("p/newer.txt", "2")
				b.write("p/both.txt", "theirs")
				b.write("p/new.txt", "theirs")
				b.remove("p/lost.txt")
				b.flush()
				a.write("p/both.txt", "mine")
				a.write("p/edited.txt", "mine")
				a.remove("p/gone.txt")
				if away {
					a.remove("p")
				}
				a.rescan()
				a.mustLift(f)
				a.flush()
				b.apply()
				for _, d := range []*device{a, b} {
					d.mustRead("p/same.txt", "1")
					d.mustRead("p/newer.txt", "2")
					d.mustRead("p/new.txt", "theirs")
					d.mustRead("p/d/deep.txt", "1")
					if want := !own || away; d.exists("p/gone.txt") != want {
						t.Fatalf("%s: gone.txt is there: %v", d.name, !want)
					}
					if d.exists("p/lost.txt") {
						t.Fatalf("%s: what was deleted at the router is still there", d.name)
					}
					copies := d.conflictCopies("p", "both.txt")
					if want := !away; (len(copies) == 1) != want {
						t.Fatalf("%s: the copies of both.txt are %q", d.name, copies)
					}
					if away {
						d.mustRead("p/edited.txt", "1")
					} else {
						d.mustRead("p/edited.txt", "mine")
					}
				}
				if a.exists("p/" + keephere.Mark) {
					t.Fatal("the mark is still there")
				}
				if len(a.conflictCopies("p", "edited.txt")) > 0 {
					t.Fatal("a plain edit made a copy")
				}
			})
		}
	}
}

// A folder that never went up goes up like a new one.
func TestLiftOfAFolderThatNeverWentUp(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	a.write("p/.git/HEAD", "ref: refs/heads/main\n")
	a.write("p/a.txt", "1")
	f := a.keep("p")
	a.write("p/b.txt", "2")
	a.flush()
	c.wants("")
	a.mustLift(f)
	a.flush()
	c.wants("p", "p", "p/.git", "p/.git/HEAD", "p/a.txt", "p/b.txt")
}

// Taken back while it is stopping: nothing is compared, and nothing was lost.
func TestLiftWhileStopping(t *testing.T) {
	c := newCluster(t)
	a, _ := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "1"})
	f := a.stopping("p")
	a.write("p/a.txt", "2")
	a.remove("p/b.txt")
	a.flush()
	n := a.st.indexCalls()
	a.mustLift(f)
	if a.st.indexCalls() != n {
		t.Fatal("the router's index was asked for a click that is taken back")
	}
	a.flush()
	c.wants("p", "p", "p/a.txt")
	if c.remoteContent("p/a.txt") != "2" {
		t.Fatal("the edit did not go up")
	}
}

// One entry goes, and another one keeps the same folder, or one inside.
func TestLiftLeavesWhatAnotherEntryKeeps(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"p/a.txt": "1", "p/in/x.txt": "1", "q/a.txt": "1"})
	in, p := a.keep("p/in"), a.closed("p")
	q, q2 := a.keep("q"), a.closed("q")
	b.write("p/a.txt", "2")
	b.write("p/in/x.txt", "2")
	b.edit("q/a.txt", "2")
	a.remove("p/in/x.txt")
	a.mustLift(p)
	a.mustLift(q2)
	a.flush()
	a.mustRead("p/a.txt", "2")
	a.mustRead("q/a.txt", "1")
	if a.exists("p/in/x.txt") {
		t.Fatal("a file came into the folder that is still kept")
	}
	if c.remoteContent("p/in/x.txt") != "2" {
		t.Fatal("the folder that is still kept went up")
	}
	a.neverNamed("p/in")
	a.mustLift(in)
	a.mustLift(q)
	a.flush()
	a.mustRead("q/a.txt", "2")
	if a.exists("p/in/x.txt") != (c.remotePaths("p/in/x.txt") != nil) {
		t.Fatal("the two sides differ")
	}
}

// Whatever ends a Lift before its end: the folder stays kept, only what was deleted at the router leaves the disk, no delete
// goes up, and the next one does the whole work.
func TestLiftIsCutAtEachStep(t *testing.T) {
	cut := errors.New("cut")
	for _, step := range []string{"index", "content", "drop", "crash"} {
		t.Run(step, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "1", "p/c.txt": "1", "p/d.txt": "1"})
			f := a.closed("p")
			b.write("p/a.txt", "theirs")
			b.remove("p/d.txt")
			b.flush()
			a.write("p/b.txt", "mine")
			a.remove("p/c.txt") // cleared away: it has to come again, and must never count as a delete
			drop := func() error { return a.kept.Drop(f.ID, a.root) }
			switch step {
			case "index":
				a.st.FailNext("Index", cut)
			case "content":
				a.st.onGetBlob = func(string) error {
					return &contract.Error{Code: contract.CodeUnavailable, Message: "cut", Retryable: true}
				}
			case "drop", "crash":
				drop = func() error { return cut }
			}
			err := a.s.Lift(testCtx(t), testNS, contract.Lift{Path: "p", HubPath: "p", Still: func(string) bool { return false }, Drop: drop})
			if err == nil {
				t.Fatal("Lift did not say that it was cut")
			}
			a.st.mu.Lock()
			a.st.onGetBlob = nil
			a.st.mu.Unlock()
			if step == "crash" {
				a.restart()
			}
			a.flush()
			if _, ok := a.kept.At(testNS, a.root, "p"); !ok {
				t.Fatal("the folder is not kept any more")
			}
			c.wants("p", "p", "p/a.txt", "p/b.txt", "p/c.txt")
			a.neverNamed("p/b.txt", "p/c.txt")
			a.mustRead("p/b.txt", "mine")
			a.mustLift(f)
			a.flush()
			a.mustRead("p/a.txt", "theirs")
			a.mustRead("p/c.txt", "1")
			if a.exists("p/d.txt") {
				t.Fatal("what was deleted at the router is still there")
			}
			c.wants("p", "p", "p/a.txt", "p/b.txt", "p/c.txt")
			if c.remoteContent("p/b.txt") != "mine" || len(a.conflictCopies("p", "b.txt")) > 0 {
				t.Fatal("the edit is not a plain edit")
			}
		})
	}
}

// The feed no longer goes back to where this device was: the index is compared, and the kept folder left out of it.
func TestTheFeedEndsWhileAFolderIsKept(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "1", "q/a.txt": "1"})
	f := a.closed("p")
	b.remove("p/b.txt")
	b.write("p/a.txt", "2")
	b.write("p/n.txt", "2")
	b.edit("q/a.txt", "2")
	a.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "too old"))
	a.apply()
	a.mustRead("q/a.txt", "2")
	a.mustRead("p/a.txt", "1")
	a.mustRead("p/b.txt", "1")
	if a.exists("p/n.txt") {
		t.Fatal("a file came into a kept folder")
	}
	a.mustLift(f)
	a.flush()
	a.mustRead("p/a.txt", "2")
	if a.exists("p/b.txt") {
		t.Fatal("what was deleted at the router is still there")
	}
	c.wants("p", "p", "p/a.txt", "p/n.txt")
}

// Nothing that the device tells names a kept folder: the counts, the warnings, the problems, what waits, an app's lock.
func TestNothingToldNamesAKeptFolder(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"p/a.txt": "1", "p/doc.docx": "1", "q/doc.docx": "1", "out/in/x.txt": "1", "out/y.txt": "1"})
	name, _ := badName()
	if err := os.WriteFile(a.abs("p/"+name), nil, 0o644); err != nil && runtime.GOOS != "windows" {
		t.Log("no bad name on this disk:", err)
	}
	a.write("p/.claude/settings.json", "{ not json")
	a.write("p/bad.txt", "refused")
	lift := a.refuseFile("p/bad.txt")
	_ = a.s.Rescan(testCtx(t), testNS)
	told := func() string {
		unsent, _ := a.s.Unsent(testNS)
		b, err := json.Marshal([]any{a.s.Status(), a.s.Warnings(), a.s.Guards(), a.s.Report(), a.s.Reviews(testNS), a.s.PendingPaths(testNS), a.s.UnsentPaths(testNS), unsent, a.s.Units(testNS)})
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), a.root, "")
	}
	names := func(when string) {
		t.Helper()
		for _, w := range []string{"p/", "out/in", `"p"`} {
			if got := told(); strings.Contains(got, w) {
				t.Fatalf("%s: %q is in what the device tells: %s", when, w, got)
			}
		}
	}
	unsent, _ := a.s.Unsent(testNS)
	if st := a.s.Status()[0]; len(a.s.Warnings()) == 0 || st.LastError == nil || len(st.Problems) == 0 || len(a.s.PendingPaths(testNS)) == 0 || len(unsent) == 0 {
		t.Fatalf("before the click it tells only %s", told())
	}
	a.entry(keephere.Folder{Path: "p", HubPath: "p", Since: time.Now().UnixMilli(), State: contract.KeepStopping})
	names("before the file sync is asked")
	lift()
	a.take("p", contract.KeepStopping)
	a.keep("out/in")
	a.write("p/~$doc.docx", "")
	a.write("q/~$doc.docx", "")
	a.write("p/a.txt", "2")
	b.remove("out")
	b.flush()
	a.flush()
	locks, err := c.base.Locks(testCtx(t), testNS, "")
	if err != nil || len(locks) != 1 || locks[0].Path != "q/doc.docx" {
		t.Fatalf("the locks are %+v, %v", locks, err)
	}
	names("after the click")
	if st := a.s.Status()[0]; st.PendingUploads != 0 || st.State != contract.SyncIdle {
		t.Fatalf("the kept folder counts: %+v", st)
	}
}

// An agent on a server changed a file that waits for the owner's yes, and the click on the folder has to wait for his answer: his
// own list shows it, and no message names it. "Keep mine" sends nothing of the folder, and "Sync again" asks once more.
func TestAReviewInAFolderThatIsStopping(t *testing.T) {
	for _, deleted := range []bool{false, true} {
		t.Run(fmt.Sprintf("deleted=%v", deleted), func(t *testing.T) {
			c := newCluster(t)
			a, _ := c.keepPair(map[string]string{"p/a.txt": "1", "p/.mcp.json": "mine", "q/.mcp.json": "mine"})
			m := c.device("Box", contract.DeviceMachine)
			m.apply()
			if deleted {
				m.remove("p/.mcp.json")
				m.flush()
			} else {
				m.edit("p/.mcp.json", "of the server")
			}
			a.apply()
			f := a.stopping("p")
			if !a.s.ReviewIn(testNS, "p") || a.s.ReviewIn(testNS, "q") {
				t.Fatal("the click does not hear of the review, or of one that is not there")
			}
			if got := a.toReview(); !slices.Equal(got, []string{"p/.mcp.json"}) {
				t.Fatalf("the owner's list has %q", got)
			}
			if told := fmt.Sprint(a.s.Status(), a.s.Warnings()); strings.Contains(told, ".mcp.json") {
				t.Fatalf("a message names it: %s", told)
			}
			head := c.base.Head(testNS)
			if err := a.s.RejectReview(testCtx(t), testNS, "p/.mcp.json"); err != nil {
				t.Fatal(err)
			}
			a.flush()
			a.mustRead("p/.mcp.json", "mine")
			if a.s.ReviewIn(testNS, "p") || c.base.Head(testNS) != head {
				t.Fatal("the answer did not count, or it went to the router")
			}
			f.State = contract.KeepKept
			a.entry(f)
			a.take("p", contract.KeepKept)
			a.mustLift(f)
			a.flush()
			if got := a.toReview(); !slices.Equal(got, []string{"p/.mcp.json"}) {
				t.Fatalf("after Sync again the owner's list has %q", got)
			}
			a.mustRead("p/.mcp.json", "mine")
			if err := a.s.AcceptReview(testCtx(t), testNS, "p/.mcp.json"); err != nil {
				t.Fatal(err)
			}
			if text, _ := a.read("p/.mcp.json"); a.exists("p/.mcp.json") == deleted || !deleted && text != "of the server" {
				t.Fatalf("after the yes the file holds %q", text)
			}
		})
	}
}

// A computer that syncs for the first time asks the router for no file before the welcome, which brings the list of closed folders.
func TestTheFirstCopyWaitsForTheList(t *testing.T) {
	c := newCluster(t)
	b := c.device("Beta", contract.DeviceLaptop, withKeeping())
	b.stop()
	b.stateDir = t.TempDir()
	b.openKept()
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"p/a.txt": "1", "q/a.txt": "1"}))
	a.flush()
	welcome := b.comesBack()
	b.start()
	b.st.mu.Lock()
	asked := len(b.st.prefixes)
	b.st.mu.Unlock()
	if n := b.names(""); len(n) > 0 || asked > 0 {
		t.Fatalf("before the welcome it asked %d times and has %q", asked, n)
	}
	b.entry(keephere.Folder{Path: "p", HubPath: "p", State: contract.KeepKept, By: &keephere.Holder{DeviceID: a.id}})
	welcome()
	b.apply()
	b.has(map[string]string{"q/a.txt": "1"}, "")
}

// A link into a kept folder stays here with it: its target is the name of that folder. It goes up after "Sync again".
func TestALinkIntoAKeptFolder(t *testing.T) {
	c := newCluster(t)
	a, _ := c.keepPair(map[string]string{"q/a.txt": "1"})
	a.write("secret/docs/plan.txt", "private")
	f := a.keep("secret")
	links := map[string]string{"q/docs": "../secret/docs", "q/whole": filepath.ToSlash(a.abs("secret")), "q/own": "a.txt", "q/out": "../../elsewhere"}
	for p, to := range links {
		a.symlink(p, to)
	}
	a.flush()
	c.wants("q", "q", "q/a.txt", "q/out", "q/own")
	for _, r := range a.st.requests() {
		if text := fmt.Sprintf("%+v", r.Changes); strings.Contains(text, "secret") {
			t.Fatalf("a change names the folder: %s", text)
		}
	}
	a.mustLift(f)
	a.flush()
	up := []string{"q", "q/a.txt", "q/docs", "q/out", "q/own", "q/whole"}
	if runtime.GOOS == "windows" {
		up = up[:5] // a link that names a drive never leaves a PC (state.md §8.1)
	}
	c.wants("q", up...)
	if to := c.remoteLink("q/docs"); to != links["q/docs"] {
		t.Fatalf("the link leads to %q", to)
	}
}

// Another computer makes a project with the name of a kept folder: nothing of it comes, and this device knows of it without a
// question to the router, after a restart too, until that project goes or the folder here syncs again.
func TestAProjectOfTheSameNameElsewhere(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"q.txt": "1"})
	a.write("diary/day.txt", "private")
	a.write("notes/day.txt", "private too")
	f := a.keep("diary")
	a.keep("notes")
	same := func(want bool) {
		t.Helper()
		if a.s.SameName(testNS, "diary") != want || a.s.SameName(testNS, "notes") {
			t.Fatalf("the others are said to have diary: %v, notes: %v", a.s.SameName(testNS, "diary"), a.s.SameName(testNS, "notes"))
		}
	}
	same(false)
	b.edit("diary/mine.txt", "of beta")
	a.apply()
	same(true)
	a.restart()
	same(true)
	a.has(map[string]string{"diary/day.txt": "private"}, "diary")
	b.remove("diary")
	b.flush()
	a.apply()
	same(false)
	b.edit("diary/mine.txt", "of beta again")
	a.apply()
	same(true)
	a.st.mu.Lock()
	asked := fmt.Sprint(a.st.prefixes)
	a.st.mu.Unlock()
	if strings.Contains(asked, "diary") {
		t.Fatalf("the router was asked for the name: %s", asked)
	}
	a.mustLift(f)
	everywhere(a, b)
	same(false)
	for _, d := range []*device{a, b} {
		d.has(map[string]string{"diary/day.txt": "private", "diary/mine.txt": "of beta again"}, "diary")
	}
}

// Files that leave a kept folder sync, and nothing says where they were.
func TestAFileLeavesAKeptFolder(t *testing.T) {
	c := newCluster(t)
	a, _ := c.keepPair(map[string]string{"q/x.txt": "1"})
	a.write("p/sub/.git/HEAD", "ref: refs/heads/main\n")
	a.write("p/sub/a.txt", "text")
	a.write("p/sub/b.txt", "text b")
	a.rescan()
	a.keep("p")
	if err := renameDir(a.abs("p/sub"), a.abs("free")); err != nil {
		t.Fatal(err)
	}
	n := len(a.st.requests())
	a.flush()
	c.mustEntry("free/a.txt")
	for _, r := range a.st.requests()[n:] {
		for _, ch := range r.Changes {
			if s := fmt.Sprintf("%+v", ch); strings.Contains(s, "p/sub") {
				t.Fatalf("a change says where it was: %s", s)
			}
		}
	}
	c.mustEntry("p/sub/a.txt") // no delete of it either
}

// Names as the disk has them, and what becomes of the marks.
func TestMarksAndNames(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	a.write("Do\u0308ner/x.txt", "1") // made from two code points, as an older program on a Mac writes it
	a.write("late/x.txt", "1")
	a.write("repo/.git/HEAD", "ref: refs/heads/main\n")
	a.write("repo/x.txt", "1")
	for _, p := range []string{"Do\u0308ner", "late", "repo"} {
		a.entry(keephere.Folder{Path: nfc(p), State: contract.KeepKept})
	}
	a.stop()
	a.write("late/.git/HEAD", "ref: refs/heads/main\n") // git init, and then renamed
	if err := renameDir(a.abs("late"), a.abs("renamed")); err != nil {
		t.Fatal(err)
	}
	a.remove("repo/.git") // and made anew
	a.write("repo/.git/HEAD", "ref: refs/heads/other\n")
	a.setMtime("repo", time.Now().Add(-time.Hour)) // else a program may be deleting it
	a.setMtime("repo/.git", time.Now().Add(-time.Hour))
	a.start()
	a.flush()
	c.wants("")
	if !a.exists("repo/.git/" + keephere.GitMark) {
		t.Fatal("the mark was not written again")
	}
	a.stop()
	for _, to := range []string{"REPO", "Repo two"} { // on a disk that folds names the first is the same folder
		if err := renameDir(a.abs(a.kept.List()[2].Path), a.abs(to)); err != nil {
			t.Fatal(err)
		}
		a.start()
		a.flush()
		c.wants("")
		if p := a.kept.List()[2].Path; p != to {
			t.Fatalf("the list says %q, not %q", p, to)
		}
		a.stop()
	}
}

func TestAWorktreeOfAKeptRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false", "-C", a.abs("repo")}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	a.mkdir("repo")
	git("init", "-q")
	a.entry(keephere.Folder{Path: "repo", State: contract.KeepKept})
	a.write("repo/x.txt", "1")
	git("add", "x.txt")
	git("commit", "-q", "-m", "one")
	git("worktree", "add", "-q", "../beside")
	a.flush()
	c.wants("")
}

// A list that was lost is made again from the marks.
func TestTheListIsLost(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	a.mkdir("p/.git")
	a.mkdir("p2")
	for _, p := range []string{"p", "p2"} {
		a.entry(keephere.Folder{Path: p, State: contract.KeepKept})
	}
	a.write("p/.git/HEAD", "ref: refs/heads/main\n")
	a.write("p/deep/in/x.txt", "1")
	a.write("p2/x.txt", "1")
	a.stop()
	if err := os.RemoveAll(filepath.Join(a.stateDir, "own")); err != nil {
		t.Fatal(err)
	}
	a.openKept()
	a.start()
	a.flush()
	c.wants("")
	if n := len(a.kept.List()); n != 2 {
		t.Fatalf("%d entries were made again, not 2", n)
	}
}

// A folder on a drive that is not connected does not sync again before the drive is back: what is not there is no delete.
func TestLiftWithoutTheDrive(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	v := newInsideDrive(a, "drive", true)
	a.write("drive/a.txt", "1")
	a.rescan()
	a.flush()
	f := a.closed("drive")
	v.now(func(*engine) { v.swap() })
	a.rescan()
	if err := a.lift(f); err == nil {
		t.Fatal("the rule was taken away without the drive")
	}
	a.flush()
	c.mustEntry("drive/a.txt")
	v.now(func(*engine) { v.swap() })
	a.rescan()
	a.mustLift(f)
	a.flush()
	a.mustRead("drive/a.txt", "1")
	c.mustEntry("drive/a.txt")
}

// A lost lease of a session in a kept folder changes nothing there.
func TestALostLeaseInAKeptFolder(t *testing.T) {
	c := newCluster(t)
	a, _ := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "1", "out/in/x.txt": "1", "out/y.txt": "1"})
	a.keep("p")
	a.keep("out/in")
	a.tick()
	before := time.Now()
	time.Sleep(20 * time.Millisecond)
	a.write("p/a.txt", "2")
	a.remove("p/b.txt")
	a.write("out/in/x.txt", "2")
	n := a.st.entriesAt()
	a.lost("p", before, time.Now())
	a.lostOf("b session", "out", before, time.Now())
	a.rescan()
	a.flush()
	a.mustRead("p/a.txt", "2")
	a.mustRead("out/in/x.txt", "2")
	if a.exists("p/b.txt") || len(a.conflictCopies("p", "a.txt")) > 0 || len(a.conflictCopies("out/in", "x.txt")) > 0 {
		t.Fatal("the lost lease changed the kept folder")
	}
	if a.st.entriesAt() != n {
		t.Fatal("the router was asked about a file of a kept folder")
	}
}

// A walk for big files goes by the same rule.
func TestAWalkForBigFilesLeavesKeptFoldersOut(t *testing.T) {
	root := t.TempDir()
	s, err := keephere.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"p/data/m.bin", "s/data/m.bin", "s/data/old.bin", "q/data/m.bin"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Truncate(64<<20), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	for p, st := range map[string]contract.KeepState{"p": contract.KeepKept, "s": contract.KeepStopping} {
		if _, err := s.Keep(root, keephere.Folder{SpaceID: testNS, Path: p, State: st}); err != nil {
			t.Fatal(err)
		}
	}
	o := DataTreeOptions{Root: root, Kept: contract.LocalSpace{SpaceID: testNS, Path: root, Kept: s}.Look, Leaves: func(string, int64) bool { return true }}
	tree, err := OpenDataTree(o)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	var got []string
	if err := tree.Walk(testCtx(t), func(p string) bool { return p == "s/data/old.bin" }, func(e DataEntry) error {
		got = append(got, e.Path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"q/data/m.bin", "s/data/old.bin"}) {
		t.Fatalf("the walk names %q", got)
	}
	r, err := OpenOwnRules(testCtx(t), o)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for p, want := range map[string]bool{"p/data/m.bin": false, "q/data/m.bin": true} {
		if takes, err := r.Takes(p, 64<<20); err != nil || takes != want {
			t.Fatalf("%s: %v, %v", p, takes, err)
		}
	}
}

// The big files of a new folder that can be a copy of a kept one wait as its other files do: a program copies there, and the mark can
// come last (keep-here.md §3).
func TestAWalkForBigFilesLetsACopyWait(t *testing.T) {
	root := t.TempDir()
	s, err := keephere.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(p, text string) {
		t.Helper()
		p = filepath.Join(root, p)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	private, other := strings.Repeat("private ", 1000), strings.Repeat("another ", 900)
	put(".gitignore", "data/\n")
	put("p/data/m.bin", private)
	put("copy/data/m.bin", private[:6000]) // the program is still at it
	put("in/a/new/one/data/m.bin", private)
	put("same names/data/m.bin", other)
	put("longer/data/m.bin", private+private)
	put("known/data/m.bin", private)
	if _, err := s.Keep(root, keephere.Folder{SpaceID: testNS, Path: "p", State: contract.KeepKept}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tree, err := OpenDataTree(DataTreeOptions{Root: root, Kept: contract.LocalSpace{SpaceID: testNS, Path: root, Kept: s}.Look,
		KeptHere: func() []string { return s.Folders(testNS) }, New: func(p string) bool { return !isUnder(p, "known") }, Now: func() time.Time { return now },
		Leaves: func(string, int64) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	walk := func(in ...string) (files, waits []string) {
		t.Helper()
		hears := func(e DataEntry) error {
			if e.Waits.IsZero() {
				files = append(files, e.Path)
			} else if waits = append(waits, e.Path); !e.Unknown || !e.Waits.After(now) || e.Waits.After(now.Add(busyFileSync+time.Minute)) {
				t.Errorf("%+v", e)
			}
			return nil
		}
		known := func(string) bool { return false }
		err := tree.Walk(testCtx(t), known, hears)
		if in != nil {
			files, waits = nil, nil
			err = tree.WalkIn(testCtx(t), in, known, hears)
		}
		if err != nil {
			t.Fatal(err)
		}
		return files, waits
	}
	free := []string{"known/data/m.bin", "longer/data/m.bin", "same names/data/m.bin"}
	if files, waits := walk(); !slices.Equal(files, free) || !slices.Equal(waits, []string{"copy", "in/a/new/one"}) {
		t.Fatalf("the walk names %q, and %q wait", files, waits)
	}
	if files, waits := walk("copy/data/m.bin", "known/data/m.bin"); !slices.Equal(files, free[:1]) || !slices.Equal(waits, []string{"copy"}) {
		t.Fatalf("the walk to two of them names %q, and %q wait", files, waits)
	}
	fd, err := tree.fs.openDir("copy/data", false)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir(fd)
	in, err := dataFileAt(fd, "m.bin", tree.dev)
	if err != nil {
		t.Fatal(err)
	}
	if gone, err := tree.Gone("before.bin", in.stat); gone || err == nil {
		t.Fatalf("a file that somebody moved into the copy counts as gone: %v, %v", gone, err)
	}
	now = now.Add(busyFileSync + time.Minute) // nobody wrote there meanwhile
	if files, waits := walk(); len(files) != 5 || waits != nil {
		t.Fatalf("a minute later the walk names %q, and %q wait", files, waits)
	}
}

func TestUnits(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	a.write("code/one/.git/HEAD", "ref: refs/heads/main\n")
	a.write("code/one/sub/.git/HEAD", "ref: refs/heads/main\n")
	a.write("code/two/.git/HEAD", "ref: refs/heads/main\n")
	a.write("plain/deep/x.txt", "1")
	a.write("top.txt", "1")
	a.flush()
	a.keep("code/two")
	var got []string
	for _, u := range a.s.Units(testNS) {
		if u.Coming || u.UsedAt == 0 {
			t.Fatalf("%+v", u)
		}
		got = append(got, u.Path)
	}
	if !slices.Equal(got, []string{"code/one", "plain"}) {
		t.Fatalf("the projects are %q", got)
	}
}

// A worktree is offered as its repository, also one of a bare repository. In a linked folder that is a repository itself only the
// other repositories are projects: its own folders and worktrees cannot be kept apart from it.
func TestUnitsOfWorktrees(t *testing.T) {
	for _, linked := range []bool{false, true} {
		t.Run(fmt.Sprintf("the linked folder is a repository=%v", linked), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
			worktree := func(store, name string) {
				a.write(store+"/worktrees/"+name+"/gitdir", filepath.Join(a.abs(name), ".git")+"\n")
				a.write(name+"/.git", "gitdir: "+filepath.ToSlash(a.abs(store+"/worktrees/"+name))+"\n")
				a.write(name+"/a.txt", "1")
			}
			a.write("code/one/.git/HEAD", "ref: refs/heads/main\n")
			a.write("code/one/a.txt", "1")
			worktree("code/one/.git", "fix")
			newest := time.Now().Add(time.Hour).Truncate(time.Second)
			a.setMtime("fix/a.txt", newest)
			for _, name := range []string{"HEAD", "objects/x", "refs/x"} {
				a.write("bare.git/"+name, "1")
			}
			worktree("bare.git", "ofbare")
			a.write("plain/x.txt", "1")
			want := []string{"bare.git", "code/one", "plain"}
			if linked {
				a.write(".git/HEAD", "ref: refs/heads/main\n")
				worktree(".git", "own")
				want = []string{"bare.git", "code/one"}
			}
			a.flush()
			var got []string
			for _, u := range a.s.Units(testNS) {
				got = append(got, u.Path)
				if u.Coming || (u.UsedAt == newest.UnixMilli()) != (u.Path == "code/one") {
					t.Errorf("the work in a worktree counts for its repository: %+v", u)
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("the projects are %q, not %q", got, want)
			}
		})
	}
}
