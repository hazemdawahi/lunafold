//go:build darwin || linux

package sync

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What other computers send into a folder that nobody may look into here (state.md §8.1, D-706) waits beside: no warning for
// each path, nothing that counts as waiting, no request until the folder can be read, and then all of it.
func TestAVersionForAClosedFolderHoldsNothingBack(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) { closedFolder(t, kind) })
	}
}

func closedFolder(t *testing.T, kind contract.DeviceKind) {
	files := 950 // with the others one page of the index
	if kind == contract.DeviceMachine {
		files = 20
	}
	c := newCluster(t)
	name := func(i int) string { return fmt.Sprintf("data/in/f%03d.txt", i) }
	var first []contract.Change
	for i := range files {
		first = append(first, c.put(name(i), "first"))
	}
	c.commitAs("dev_beta", "Beta", first...)
	c.commitAs("dev_beta", "Beta", c.put("data/gone.txt", "x"), c.put("data/old/a.txt", "a"), c.put("beside.txt", "first"))
	d := c.device("Alpha", kind)
	d.flush()
	d.mode("data", 0)
	d.rescan()

	var next []contract.Change
	for i := range files {
		next = append(next, c.put(name(i), "second"))
	}
	c.commitAs("dev_beta", "Beta", next...)
	c.commitAs("dev_beta", "Beta", c.del("data/gone.txt"), c.del("data/old/a.txt"), c.put("data/.gitignore", "*.log\n"),
		c.put("data/new/n.txt", "new"), c.put("beside.txt", "second"))
	c.commitAs("dev_beta", "Beta", c.del("data/old"))

	var asked atomic.Int64
	d.st.mu.Lock()
	d.st.onAsk = func() error { asked.Add(1); return nil }
	d.st.mu.Unlock()
	blobs := d.countBlobReads("")
	quiet := func(when string) {
		t.Helper()
		d.mustRead("beside.txt", "second")
		st := d.s.Status()[0]
		if head := c.base.Head(testNS); st.AppliedSeq != head {
			t.Errorf("%s: the applied position is %d, the space is at %d", when, st.AppliedSeq, head)
		}
		if st.State != contract.SyncIdle || st.PendingDownloads+st.PendingUploads != 0 || st.LastError != nil {
			t.Errorf("%s: %s with %d to fetch, %d to send, error %v", when, st.State, st.PendingDownloads, st.PendingUploads, st.LastError)
		}
		if w := d.warnings(contract.WarnUnsafePath); len(w) != 0 {
			t.Errorf("%s: %d warnings about single paths, the first %v", when, len(w), w[0])
		}
		if got := d.unreadable(); fmt.Sprint(got) != "[data]" {
			t.Errorf("%s: the folder's own line names %q", when, got)
		}
	}
	d.apply()
	quiet("after the pull")
	d.rescan()
	before := asked.Load()
	d.rescan()
	each := asked.Load() - before // what a look at a quiet space asks for
	quiet("after two looks")
	if blobs.Load() != 1 { // beside.txt
		t.Errorf("%d files were fetched, one could be written", blobs.Load())
	}
	if each > 5 {
		t.Errorf("a look with a closed folder makes %d requests", each)
	}
	d.restart()
	d.rescan()
	quiet("after a restart")
	if del := d.askedDeletes(); len(del) != 0 {
		t.Errorf("it deleted %q", del)
	}

	d.mode("data", 0o755)
	d.level(nil)
	for _, i := range []int{0, files / 2, files - 1} {
		d.mustRead(name(i), "second")
	}
	if w := len(d.unreadable()) + len(d.warnings(contract.WarnUnsafePath)); w != 0 {
		t.Errorf("%d warnings are left", w)
	}
}

// A laptop's own copy of a server's rule file is not made from a file that nobody can read: it would say that nothing is ignored.
func TestARuleFileInAClosedFolder(t *testing.T) {
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"data/.gitignore": "*.log\n", "data/a.log": "ignored"}))
	c.mu.Lock()
	c.kinds["dev_server"] = contract.DeviceMachine
	c.mu.Unlock()
	d.flush()
	d.mode("data", 0)
	d.restart()
	c.commitAs("dev_server", "Server", c.put("data/.gitignore", "*.tmp\n"))
	d.apply()
	d.mode("data", 0o755)
	for range 2 {
		d.rescan()
		d.flush()
	}
	d.mustRead("data/.gitignore", "*.tmp\n")
	c.noEntry("data/a.log")
	if r := d.s.Reviews(testNS); len(r) != 1 || r[0].Path != "data/.gitignore" {
		t.Errorf("to review: %v", r)
	}
}

// The folder can be read again, and the program is killed at any step of the pull that brings what waited: the list of what is to
// be fetched is saved before the first of it is written, and stays as it is while the pull runs (state.md §6, D-702).
func TestAKillWhileAnOpenedFolderFillsUp(t *testing.T) {
	smallPages(t, 2)
	everyKill(t, func(t *testing.T, kill func() (func() bool, func())) bool {
		c := newCluster(t)
		c.commitAs("dev_alpha", "Alpha", c.put("data/a.txt", "a"), c.put("beside.txt", "b"))
		d := c.device("Beta", contract.DeviceLaptop)
		d.flush()
		d.mode("data", 0)
		d.rescan()
		late := []contract.Change{c.put("data/a.txt", "a2")}
		for i := range 5 {
			late = append(late, c.put(fmt.Sprintf("data/new%d.txt", i), fmt.Sprint("new ", i)))
		}
		c.commitAs("dev_alpha", "Alpha", late...)
		d.apply()
		d.mode("data", 0o755)
		dead, over := kill()
		_, _ = d.s.Flush(testCtx(t), testNS)
		_ = d.s.Rescan(testCtx(t), testNS)
		d.stop()
		over()
		d.start()
		d.level(nil)
		return dead()
	})
}

// What others saved in a closed folder never came here. So a delete or a rename of that folder, once it is open, does not take
// it along (state.md §4.1); what the person saw goes. The pull can be the first that meets the closed folder (told), and then only
// what the watcher names is looked at.
func TestAClosedFolderGoesBeforeWhatWaitedCame(t *testing.T) {
	ways := map[string]func(d *device){
		"deleted":              func(d *device) { d.remove("data") },
		"renamed":              func(d *device) { d.mv("data", "data2") },
		"one file deleted":     func(d *device) { d.remove("data/x.txt") },
		"deleted when stopped": func(d *device) { d.stop(); d.remove("data"); d.start() },
		"deleted when it came": func(d *device) { d.flush(); d.remove("data") },
	}
	for how, do := range ways {
		for _, told := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, told %v", how, told), func(t *testing.T) {
				c := newCluster(t)
				c.commitAs("dev_beta", "Beta", c.put("data/x.txt", "x"), c.put("data/y.txt", "y"), c.put("data/in/z.txt", "z"), c.put("beside.txt", "b"))
				d := c.device("Alpha", contract.DeviceLaptop)
				d.flush()
				d.mode("data", 0)
				if !told {
					d.rescan()
				}
				c.commitAs("dev_beta", "Beta", c.put("data/x.txt", "x of Beta"), c.put("data/new.txt", "new of Beta"))
				d.apply()
				d.mode("data", 0o755)
				if do(d); told {
					d.touched("data", "data2")
				}
				d.level(nil)
				there, saw := slices.Collect(maps.Values(c.inRouter())), how == "deleted when it came"
				for _, text := range []string{"x of Beta", "new of Beta"} {
					if has := slices.Contains(there, text); has == saw {
						t.Errorf("%q is in the space: %v, and the person saw it before: %v", text, has, saw)
					}
				}
				if has := slices.Contains(there, "y"); has == strings.HasPrefix(how, "deleted") {
					t.Errorf("data/y.txt is in the space: %v", has)
				}
			})
		}
	}
}

// A closed folder can get another name here, and nobody can say what is in it: none of it is deleted for the others, whatever
// they do below its old name before or after that, and whatever is saved beside it (state.md §8.1, D-706). Its own line stays.
// It goes along when the folder is opened.
func TestAClosedFolderGetsAnotherName(t *testing.T) {
	theirs := map[string]func(c *cluster) contract.Change{
		"an edit":    func(c *cluster) contract.Change { return c.put("top/data/x.txt", "x2") },
		"a new file": func(c *cluster) contract.Change { return c.put("top/data/n.txt", "n") },
		"a delete":   func(c *cluster) contract.Change { return c.del("top/data/x.txt") },
	}
	texts := map[string][]string{"an edit": {"x2", "y", "z"}, "a new file": {"n", "x", "y", "z"}, "a delete": {"y", "z"}}
	for what, change := range theirs {
		for _, when := range []string{"before", "after", "before a stop"} {
			for _, place := range [][3]string{{"top/data", "top/data2", "top/data2"}, {"top", "top2", "top2/data"}} { // from, to, the folder then
				for _, told := range []bool{false, true} { // the watcher names what was saved, and only that is looked at
					from, to, closed := place[0], place[1], place[2]
					t.Run(fmt.Sprintf("%s %s, %s, told %v", what, when, from, told), func(t *testing.T) {
						c := newCluster(t)
						c.commitAs("dev_beta", "Beta", c.put("top/data/x.txt", "x"), c.put("top/data/y.txt", "y"), c.put("top/data/in/z.txt", "z"), c.put("top/o.txt", "o"))
						d := c.device("Alpha", contract.DeviceLaptop)
						t.Cleanup(func() { _ = setClosed(d.abs(closed), false) })
						d.flush()
						d.mode("top/data", 0)
						look := func() {
							if beside := parentOf(closed) + "/o.txt"; told {
								d.touched(from, to)
								d.write(beside, "saved")
								d.touched(beside)
							} else {
								d.flush()
								d.rescan()
							}
						}
						d.rescan()
						if when == "after" {
							d.mv(from, to)
							look()
						}
						c.commitAs("dev_beta", "Beta", change(c))
						d.apply()
						switch when {
						case "before":
							d.mv(from, to)
						case "before a stop":
							d.stop()
							d.mv(from, to)
							d.start()
						}
						look()
						look()
						nothingGone := func(when string) {
							t.Helper()
							there := slices.Collect(maps.Values(c.inRouter()))
							for _, text := range texts[what] {
								if !slices.Contains(there, text) {
									t.Errorf("%s: %q is gone from the space, and nobody deleted it", when, text)
								}
							}
						}
						nothingGone("closed")
						if got := d.unreadable(); !slices.Equal(got, []string{closed}) {
							t.Errorf("the lines about closed folders name %q, want %s", got, closed)
						}
						d.mode(closed, 0o755)
						d.level(nil)
						nothingGone("opened")
					})
				}
			}
		}
	}
}

// The same for a folder that a Windows PC cannot look into now (D-424): a save beside it is no look into it.
func TestWindowsDiskKeepsARenamedFolderItCannotLookInto(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"top/data/x.txt": "x", "top/data/in/y.txt": "y", "top/o.txt": "o"}))
	t.Cleanup(func() { _ = setClosed(r.d.abs("top/data2"), false) })
	r.d.mode("top/data", 0)
	r.told(func() { r.d.mv("top/data", "top/data2") }, "top/data", "top/data2")
	r.advance(2*time.Second, 100*time.Millisecond)
	for i := range 3 {
		r.edit("top/o.txt", fmt.Sprint("saved ", i))
		r.advance(2*time.Second, 100*time.Millisecond)
	}
	if del := r.d.askedDeletes(); len(del) > 0 || !r.committed("top/data/x.txt") || !r.committed("top/data/in/y.txt") {
		t.Fatalf("it deleted %q, and nobody could look into the folder", del)
	}
	r.d.mode("top/data2", 0o755)
	r.until("the new name", time.Second, 10*time.Minute, func() bool { return r.committed("top/data2/in/y.txt") && !r.committed("top/data") })
	r.d.level([]string{"top/data"})
}

// The folder is open again, and an ordinary pull brings a newer version of a file that waited, before any look at the folder. The
// file is here then, and nothing waits for it: a delete after that is a delete, also when the line is cut right then.
func TestADeleteOfWhatWaitedAndCameByAPull(t *testing.T) {
	for _, file := range []string{"data/a.txt", "repo/.git/refs/heads/work"} {
		t.Run(file, func(t *testing.T) {
			c := newCluster(t)
			c.commitAs("dev_beta", "Beta", append(c.repository("repo", "one"), c.put("data/a.txt", "a"))...)
			r := newRetryRigIn(t, c, "Alpha", contract.DeviceLaptop)
			r.d.flush()
			r.d.mode(parentOf(file), 0)
			r.d.rescan()
			c.commitAs("dev_beta", "Beta", c.put(file, "second"))
			r.d.apply()
			r.d.mode(parentOf(file), 0o755)
			c.commitAs("dev_beta", "Beta", c.put(file, "third"))
			r.d.apply()
			r.d.mustRead(file, "third")
			cut := true
			r.d.onCommit(func(contract.CommitRequest) error {
				if cut {
					cut = false
					return routerDown()
				}
				return nil
			})
			r.told(func() { r.d.remove(file) }, parentOf(file), file)
			r.until("the commit to fail", 50*time.Millisecond, 10*time.Second, r.failed)
			r.until("the delete", time.Second, 5*time.Minute, func() bool { return !c.exists(file) })
			r.d.level([]string{file})
		})
	}
}

// The folder is opened: what waited for it comes with the look that finds it open, not with the full one of each hour, so an
// edit there meets no older text (state.md §8.1, D-706).
func TestWhatWaitedComesWhenTheFolderIsOpened(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) {
			r := newRetryRig(t, kind, withWatcher(20*time.Millisecond), withFiles(map[string]string{"p/data/a.txt": "one", "p/x.txt": "x"}))
			r.d.flush()
			r.d.mode("p/data", 0)
			r.d.rescan()
			r.c.commitAs("dev_beta", "Beta", r.c.put("p/data/a.txt", "two"), r.c.put("p/data/new.txt", "new"))
			r.d.apply()
			r.advance(10*time.Minute, 10*time.Second)
			r.d.mode("p/data", 0o755)
			eventually(t, 30*time.Second, "word of the open folder", func() bool {
				r.e.mu.Lock()
				defer r.e.mu.Unlock()
				return len(r.e.dirty) > 0
			})
			r.until("what waited", 100*time.Millisecond, 10*time.Second, func() bool {
				return r.d.reads("p/data/a.txt", "two") && r.d.reads("p/data/new.txt", "new")
			})
			r.d.write("p/data/a.txt", "two and mine")
			r.d.level(nil)
			if got := r.c.remoteContent("p/data/a.txt"); got != "two and mine" {
				t.Errorf("the space has %q", got)
			}
		})
	}
}
