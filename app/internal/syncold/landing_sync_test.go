package sync

import (
	"fmt"
	"path"
	"runtime"
	"slices"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A copy that is killed in the middle ends like one that was not (state.md §6, D-702).

// killedOnce has everything that the devices save get lost from the moment when lost says so: what they do then is on the
// disk, and no record says it, as after a kill. It ends with the function that it returns; no device may run then.
func killedOnce(t *testing.T, lost func() bool) (over func()) {
	saveGate = func(string) bool { return !lost() }
	over = func() { saveGate = nil }
	t.Cleanup(over)
	return over
}

func TestAFirstCopyThatIsKilledEndsRight(t *testing.T) {
	c := newCluster(t)
	name := func(i int) string { return fmt.Sprintf("app/f%02d.txt", i) }
	var files []contract.Change
	for i := range 60 {
		files = append(files, c.fileChange(name(i), fmt.Sprintf("text %d", i), contract.BaseAbsent()))
	}
	c.commitAs("dev_alpha", "Alpha", files...)
	var over func()
	d := c.device("Beta", contract.DeviceLaptop, withBefore(func(d *device) {
		over = killedOnce(t, func() bool { return d.exists(name(0)) || d.exists(name(59)) })
	}))
	d.stop()
	over()
	if n := len(d.names("app")); n != 60 {
		t.Fatalf("%d files are here, 60 were to come before the kill", n)
	}
	edited, deleted := contract.BaseVersion(c.mustEntry(name(1)).Version), contract.BaseVersion(c.mustEntry(name(2)).Version)
	c.commitAs("dev_alpha", "Alpha", c.fileChange(name(1), "edited there", edited),
		contract.Change{Op: contract.OpDelete, Path: name(2), Base: deleted})
	d.start()
	d.flush()
	d.mustRead(name(1), "edited there")
	if d.exists(name(2)) {
		t.Errorf("%s was deleted on the other computer, and is back here", name(2))
	}
	if _, ok := c.entry(name(2)); ok {
		t.Errorf("%s was deleted on the other computer, and is back in the space", name(2))
	}
	if copies := d.conflictCopies("app", "f01.txt"); len(copies) > 0 {
		t.Errorf("a conflict copy of a file that nobody edited here: %q", copies)
	}
	if n := len(d.names("app")); n != 59 {
		t.Errorf("%d files are here: %q", n, d.names("app"))
	}
}

// skipKills skips a test that ends a device in the middle, where that cannot be done inside one program.
func skipKills(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("what is ended like this leaves its folders open, and Windows then keeps them as they are")
	}
}

// killAt ends the engines like a kill does, at the nth step from now on: a step is a change of the disk, before and after it, or
// a save. Nothing that they do comes after it. dead says whether it came to that, and over ends it; no device may run then.
func killAt(t *testing.T, n int) (dead func() bool, over func()) {
	skipKills(t)
	var mu gosync.Mutex
	steps := 0
	step := func() {
		mu.Lock()
		steps++
		end := steps > n
		mu.Unlock()
		if end {
			runtime.Goexit()
		}
	}
	oldRemove, oldReplace, oldSwap, oldMove := removeEntry, replaceEntry, swapEntry, moveEntry
	removeEntry = func(d dirHandle, name string, dir bool) error { step(); return oldRemove(d, name, dir) }
	replaceEntry = func(d dirHandle, from, to string) error { step(); return oldReplace(d, from, to) }
	swapEntry = func(d dirHandle, a, b string) error { step(); return oldSwap(d, a, b) }
	moveEntry = func(fd dirHandle, from string, td dirHandle, to string) error {
		step()
		return oldMove(fd, from, td, to)
	}
	saveGate = func(string) bool { step(); return true }
	after := func(op, _ string) {
		if op != "save" && op != "syncdir" {
			step()
		}
	}
	onDisk.Store(&after)
	over = func() {
		removeEntry, replaceEntry, swapEntry, moveEntry, saveGate = oldRemove, oldReplace, oldSwap, oldMove, nil
		onDisk.Store(nil)
	}
	t.Cleanup(over)
	return func() bool { mu.Lock(); defer mu.Unlock(); return steps > n }, over
}

// everyKill runs the story once for each step at which its device can be killed, until one run comes to its end alive. The story
// calls kill when the steps begin to count.
func everyKill(t *testing.T, story func(t *testing.T, kill func() (dead func() bool, over func())) (died bool)) {
	everyKillOf(t, 8, story)
}

// everyKillOf is everyKill for a story with at least so many steps.
func everyKillOf(t *testing.T, least int, story func(t *testing.T, kill func() (dead func() bool, over func())) (died bool)) {
	skipKills(t)
	for n := 0; ; n++ {
		died := false
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			died = story(t, func() (func() bool, func()) { return killAt(t, n) })
		})
		if t.Failed() {
			return // the first step that goes wrong says it
		}
		if !died {
			if n < least {
				t.Fatalf("only %d steps: nothing was killed in the middle", n)
			}
			return
		}
	}
}

// smallPages has pages of n files.
func smallPages(t *testing.T, n int) {
	was := landPage
	landPage = n
	t.Cleanup(func() { landPage = was })
}

// base is the version of p that the space has now.
func (c *cluster) baseOf(p string) *contract.Base {
	if en, ok := c.entry(p); ok {
		return contract.BaseVersion(en.Version)
	}
	return contract.BaseAbsent()
}

func (c *cluster) put(p, text string) contract.Change { return c.fileChange(p, text, c.baseOf(p)) }

func (c *cluster) del(p string) contract.Change { return contract.Delete(p, c.baseOf(p), false) }

// repository are the entries of a small one in the folder at, whose branches are at the commit what.
func (c *cluster) repository(at, what string) []contract.Change {
	id := objectID(what)
	return []contract.Change{c.put(at+"/"+objectPath(id), "zlib bytes of "+id), c.put(at+"/.git/HEAD", "ref: refs/heads/main\n"),
		c.put(at+"/.git/refs/heads/main", id+"\n"), c.put(at+"/.git/refs/heads/work", id+"\n")}
}

// aChange is what one commit of Alpha brings: files, a folder, a link and a repository.
func (c *cluster) aChange() {
	now := time.Now().UnixMilli()
	c.commitAs("dev_alpha", "Alpha", append([]contract.Change{c.put("app/edit.txt", "first"), c.put("app/go.txt", "goes"), c.put("app/from.txt", "moves"),
		c.put("app/in/deep.txt", "deep"), c.put("app/same.txt", "same"), c.put("app/mine.txt", "theirs"),
		contract.PutSymlink("app/link", c.baseOf("app/link"), "same.txt", now), contract.Mkdir("app/empty", c.baseOf("app/empty"), now)},
		c.repository("repo", "one")...)...)
}

// goOn is what Alpha does next: an edit, a rename and deletes. It returns the paths that are gone.
func (c *cluster) goOn() []string {
	c.commitAs("dev_alpha", "Alpha", c.put("app/edit.txt", "edited there"), c.del("app/go.txt"), c.del("app/from.txt"), c.put("app/to.txt", "moves"),
		c.del("app/link"), c.del("app/empty"), c.del("repo/.git/refs/heads/work"))
	return []string{"app/go.txt", "app/from.txt", "app/link", "app/empty", "repo/.git/refs/heads/work"}
}

// level has d finish, and fails when its folder and the space differ, when something of gone is back, or when there are other
// conflict copies than want, each named by the path that it is a copy of.
func (d *device) level(gone []string, want ...string) {
	d.t.Helper()
	for range 2 {
		d.flush()
		d.rescan()
	}
	d.flush()
	here, there := d.onDisk(), d.c.inRouter()
	if wrong := unlike(d.name, there, here); wrong != "" {
		d.t.Errorf("the folder is not what the space is:%s", wrong)
	}
	for _, p := range gone {
		if _, ok := there[p]; ok {
			d.t.Errorf("%s was deleted, and is back", p)
		}
	}
	var copies []string
	for _, p := range d.c.remotePaths("") {
		if of := copiedFrom(p, d.name); of != "" {
			copies = append(copies, of)
		}
		if IsTemp(path.Base(p)) {
			d.t.Errorf("%s is in the space", p)
		}
	}
	if slices.Sort(copies); !slices.Equal(copies, want) {
		d.t.Errorf("conflict copies of %q, want those of %q", copies, want)
	}
}

// askedDeletes are the paths that d asked the hub to delete.
func (d *device) askedDeletes() (paths []string) {
	for _, req := range d.st.requests() {
		for _, ch := range req.Changes {
			if ch.Op == contract.OpDelete {
				paths = append(paths, ch.Path)
			}
		}
	}
	return paths
}

// The folder of the computer that joins has a file with the same text already, and one that differs.
func TestAFirstCopyKilledAtEachStep(t *testing.T) {
	smallPages(t, 3)
	everyKill(t, func(t *testing.T, kill func() (func() bool, func())) bool {
		c := newCluster(t)
		c.aChange()
		var dead func() bool
		var over func()
		d := c.device("Beta", contract.DeviceLaptop, withFiles(map[string]string{"app/same.txt": "same", "app/mine.txt": "mine"}),
			withBefore(func(*device) { dead, over = kill() }))
		d.stop()
		over()
		gone := c.goOn()
		d.start()
		d.level(gone, "app/mine.txt")
		if del := d.askedDeletes(); len(del) > 0 {
			t.Errorf("it deleted %q", del)
		}
		return dead()
	})
}

func TestAPullThatIsKilledEndsRight(t *testing.T) {
	smallPages(t, 3)
	everyKill(t, func(t *testing.T, kill func() (func() bool, func())) bool {
		c := newCluster(t)
		c.commitAs("dev_alpha", "Alpha", append([]contract.Change{c.put("app/edit.txt", "old"), c.put("app/go.txt", "old"), c.put("app/mine.txt", "old"),
			c.put("app/link", "a file"), c.put("was/a.txt", "a")}, c.repository("repo", "zero")...)...)
		d := c.device("Beta", contract.DeviceLaptop)
		d.flush()
		d.write("app/mine.txt", "mine, not sent yet")
		c.aChange()
		c.commitAs("dev_alpha", "Alpha", c.del("was/a.txt"), c.del("was"))
		dead, over := kill()
		_, _ = d.s.Apply(testCtx(t), testNS)
		d.stop()
		over()
		gone := append(c.goOn(), "was", "was/a.txt")
		d.start()
		d.level(gone, "app/mine.txt")
		for _, p := range d.askedDeletes() { // one that Alpha deleted, and that went from here right before the kill, may be sent again
			if !slices.Contains(gone, p) {
				t.Errorf("it deleted %s", p)
			}
		}
		return dead()
	})
}

func TestAFirstCopyThatIsKilledThreeTimes(t *testing.T) {
	smallPages(t, 4)
	c := newCluster(t)
	var files []contract.Change
	for i := range 40 {
		files = append(files, c.put(fmt.Sprintf("many/f%02d.txt", i), fmt.Sprint(i)))
	}
	c.commitAs("dev_alpha", "Alpha", files...)
	c.aChange()
	var over func()
	d := c.device("Beta", contract.DeviceLaptop, withBefore(func(*device) { _, over = killAt(t, 15) }))
	d.stop()
	over()
	for i, n := range []int{20, 25} {
		c.commitAs("dev_alpha", "Alpha", c.del(fmt.Sprintf("many/f%02d.txt", i)), c.put(fmt.Sprintf("many/f%02d.txt", i+10), "again"))
		dead, over := killAt(t, n)
		d.start()
		d.stop()
		if over(); !dead() {
			t.Fatal("it was not killed")
		}
	}
	gone := c.goOn()
	d.start()
	d.level(append(gone, "many/f00.txt", "many/f01.txt"))
}

// What the person did between the kill and the start: an edit is kept, a deleted file that nobody knew yet comes again.
func TestAnEditRightAfterAKill(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_alpha", "Alpha", c.put("a.txt", "a"), c.put("b.txt", "b"), c.put("c.txt", "c"))
	var over func()
	d := c.device("Beta", contract.DeviceLaptop, withBefore(func(d *device) {
		over = killedOnce(t, func() bool { return d.exists("a.txt") || d.exists("b.txt") || d.exists("c.txt") })
	}))
	d.stop()
	over()
	d.write("a.txt", "mine")
	d.remove("b.txt")
	d.start()
	d.level(nil, "a.txt")
	d.mustRead("a.txt", "a")
	d.mustRead("b.txt", "b")
	if copies := d.conflictCopies("", "a.txt"); len(copies) != 1 {
		t.Fatalf("copies %q", copies)
	} else {
		d.mustRead(copies[0], "mine")
	}
}

// Files that were deleted here and changed there come back (their deletes are refused), and a branch that is the other
// computer's: a kill in the middle is no second delete of them. That the list itself is kept says
// TestAKillWhileAnOpenedFolderFillsUp: here the records alone would bring them back.
func TestAKillKeepsWhatWasToBeFetched(t *testing.T) {
	smallPages(t, 1)
	everyKill(t, func(t *testing.T, kill func() (func() bool, func())) bool {
		c := newCluster(t)
		c.gitAuth = "dev_alpha"
		c.commitAs("dev_alpha", "Alpha", append(c.repository("repo", "one"), c.put("a.txt", "a"), c.put("b.txt", "b"), c.put("c.txt", "c"))...)
		d := c.device("Beta", contract.DeviceLaptop)
		d.flush()
		two := objectID("two")
		var once gosync.Once
		d.st.mu.Lock()
		d.st.onCommit = func(contract.CommitRequest) error { // after the pull of the round that sends the deletes
			once.Do(func() {
				c.commitAs("dev_alpha", "Alpha", c.put("a.txt", "a2"), c.put("b.txt", "b2"), c.put("c.txt", "c2"),
					c.put("repo/"+objectPath(two), "zlib bytes of "+two), c.put("repo/.git/refs/heads/work", two+"\n"))
			})
			return nil
		}
		d.st.mu.Unlock()
		for _, p := range []string{"a.txt", "b.txt", "c.txt", "repo/.git/refs/heads/work"} {
			d.remove(p)
		}
		dead, over := kill()
		_, _ = d.s.Flush(testCtx(t), testNS)
		d.stop()
		over()
		d.start()
		d.level(nil)
		want := map[string]string{"a.txt": "a2", "b.txt": "b2", "c.txt": "c2", "repo/.git/refs/heads/work": two + "\n"}
		for p, text := range want {
			if _, there := c.entry(p); !there {
				t.Errorf("%s is deleted, and another computer had changed it", p)
			} else {
				d.mustRead(p, text)
			}
		}
		return dead()
	})
}

// Files that were deleted here and changed there wait to be fetched, and the program is killed at any step of the start that
// fetches them. What came and has its record is the person's again: a delete, an edit and a rename while the program is off
// count, and no list brings the file back (state.md §6, D-702).
func TestWhatCameBeforeAKillIsFetchedNoMore(t *testing.T) {
	t.Run("files", func(t *testing.T) { cameBeforeAKill(t, "") })
	t.Run("branches", func(t *testing.T) { cameBeforeAKill(t, "repo/.git/refs/heads/") })
}

func cameBeforeAKill(t *testing.T, dir string) {
	smallPages(t, 1)
	everyKill(t, func(t *testing.T, kill func() (func() bool, func())) bool {
		c := newCluster(t)
		names := []string{dir + "a.txt", dir + "b.txt", dir + "c.txt", dir + "d.txt"}
		all := func(text string) (changes []contract.Change) {
			for _, p := range names {
				changes = append(changes, c.put(p, text))
			}
			return changes
		}
		c.commitAs("dev_alpha", "Alpha", append(c.repository("repo", "one"), append(all("first"), c.put("beside.txt", "b"))...)...)
		d := c.device("Beta", contract.DeviceLaptop)
		d.flush()
		for _, p := range names {
			d.remove(p)
		}
		var once gosync.Once
		d.onCommit(func(contract.CommitRequest) error {
			once.Do(func() { c.commitAs("dev_alpha", "Alpha", all("second")...) })
			return nil
		})
		d.onGetBlob(func(string) error { return routerDown() })
		_, _ = d.s.Flush(testCtx(t), testNS)
		d.stop()
		d.onGetBlob(nil)
		dead, over := kill()
		d.start()
		d.stop()
		over()
		var came, gone []string
		d.editRecords(func(_ *treeID, recs map[string]*record) {
			for _, p := range names {
				if text, _ := d.read(p); text == "second" && recs[p].observed() {
					came = append(came, p)
				}
			}
		})
		for i, p := range came {
			switch i % 3 {
			case 0:
				d.remove(p)
				gone = append(gone, p)
			case 1:
				d.write(p, "mine")
			case 2:
				d.mv(p, dir+"new-"+path.Base(p))
				gone = append(gone, p)
			}
		}
		d.start()
		d.level(gone)
		if len(came) > 1 {
			d.mustRead(came[1], "mine")
		}
		return dead()
	})
}

// The same without a kill: two deletes are refused, the first of the two files is back, and the line goes. The person deletes it
// again: that counts when the line is there again, and the other file comes.
func TestADeleteWhileTheOtherFileIsFetched(t *testing.T) {
	for what, names := range map[string][2]string{"files": {"a.txt", "b.txt"}, "branches": {"repo/.git/refs/heads/a", "repo/.git/refs/heads/b"}} {
		t.Run(what, func(t *testing.T) {
			c := newCluster(t)
			c.commitAs("dev_beta", "Beta", append(c.repository("repo", "one"), c.put(names[0], "a"), c.put(names[1], "b"))...)
			r := newRetryRigIn(t, c, "Alpha", contract.DeviceLaptop)
			r.d.flush()
			var once gosync.Once
			r.d.onCommit(func(contract.CommitRequest) error {
				once.Do(func() { c.commitAs("dev_beta", "Beta", c.put(names[0], "a2"), c.put(names[1], "b2")) })
				return nil
			})
			var came atomic.Int64
			var cut atomic.Bool
			r.d.onGetBlob(func(string) error {
				if came.Add(1) > 1 {
					cut.Store(true)
				}
				if cut.Load() {
					return routerDown()
				}
				return nil
			})
			r.d.hook(func(st *testStorage) {
				st.onAsk = func() error {
					if cut.Load() {
						return routerDown()
					}
					return nil
				}
			})
			r.d.remove(names[0])
			r.d.remove(names[1])
			_, _ = r.d.s.Flush(r.ctx, testNS)
			back, other := names[0], names[1]
			if r.d.exists(other) {
				back, other = other, back
			}
			if !r.d.exists(back) || r.d.exists(other) {
				t.Fatalf("one of the two was to be back, and there is %q", r.d.names(""))
			}
			r.told(func() { r.d.remove(back) }, back)
			r.advance(time.Minute, time.Second)
			cut.Store(false)
			came.Store(-100)
			r.until(other+" to come", time.Second, 10*time.Minute, func() bool { return r.d.exists(other) })
			r.d.level([]string{back})
		})
	}
}

// The folder that the notes speak of is another one by now: its files count as what they are.
func TestAnotherFolderAfterAKill(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_alpha", "Alpha", c.put("a.txt", "a"), c.put("b.txt", "b"))
	var over func()
	d := c.device("Beta", contract.DeviceLaptop, withBefore(func(d *device) {
		over = killedOnce(t, func() bool { return d.exists("a.txt") || d.exists("b.txt") })
	}))
	d.stop()
	over()
	if err := renameDir(d.root, d.root+".old"); err != nil {
		t.Fatal(err)
	}
	d.write("b.txt", "of the new folder")
	d.start()
	d.level(nil, "b.txt")
	if del := d.askedDeletes(); len(del) > 0 {
		t.Errorf("it deleted %q", del)
	}
}
