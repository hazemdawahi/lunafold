package sync

import (
	"context"
	"fmt"
	"os"
	"slices"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The answer to a commit is lost, and what it brought is deleted here right after: the next commit of something else must not
// hide that, or the deleted file comes back (state.md §6, D-703). Only ordinary rounds run: a flush always reads the feed.
func TestADeleteRightAfterALostAnswer(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	lost := false
	r.d.st.mu.Lock()
	r.d.st.onCommit = func(req contract.CommitRequest) error {
		if lost {
			return nil
		}
		lost = true
		if _, err := r.d.st.Storage.Commit(context.Background(), testNS, req); err != nil {
			t.Error(err)
		}
		return routerDown() // done, but the answer never came
	}
	r.d.st.mu.Unlock()
	r.edit("x.txt", "x")
	r.until("the answer to be lost", 50*time.Millisecond, 10*time.Second, r.failed)
	r.d.remove("x.txt")
	r.e.notify([]string{"x.txt"}, false)
	r.edit("y.txt", "y")
	r.until("y.txt to go up", 100*time.Millisecond, 5*time.Minute, func() bool { return r.committed("y.txt") })
	r.advance(2*time.Minute, time.Second)
	r.d.rescan()
	r.d.flush()
	if r.d.exists("x.txt") {
		t.Error("x.txt was deleted here, and is back")
	}
	if r.committed("x.txt") {
		t.Error("x.txt was deleted here, and the space still has it")
	}
}

// lose has the hub do what the next commit asks for, and its answer go lost.
func (r *retryRig) lose() {
	r.t.Helper()
	lost := false
	r.d.onCommit(func(req contract.CommitRequest) error {
		if lost {
			return nil
		}
		lost = true
		if _, err := r.d.st.Storage.Commit(context.Background(), testNS, req); err != nil {
			r.t.Error(err)
		}
		return routerDown()
	})
}

// told does something to the files at paths and tells the engine, as the watcher does.
func (r *retryRig) told(do func(), paths ...string) {
	do()
	r.e.notify(paths, false)
}

// Whatever the lost commit was, what is done here right after it goes up as what it is, and what another computer built on it
// comes without a conflict copy.
func TestWhatFollowsALostAnswer(t *testing.T) {
	id := objectID("two")
	first := map[string]struct {
		p, was string // what it leaves behind
		do     func(r *retryRig)
	}{
		"an upload": {"x.txt", "x", func(r *retryRig) { r.edit("x.txt", "x") }},
		"an edit":   {"a.txt", "a2", func(r *retryRig) { r.edit("a.txt", "a2") }},
		"a delete": {"b.txt", "", func(r *retryRig) {
			r.told(func() { r.d.remove("b.txt") }, "b.txt")
		}},
		"a rename": {"c2.txt", "c", func(r *retryRig) {
			r.told(func() { r.d.mv("c.txt", "c2.txt") }, "c.txt", "c2.txt")
		}},
		"a branch": {".git/refs/heads/work", id + "\n", func(r *retryRig) { r.edit(".git/refs/heads/work", id+"\n") }},
	}
	for name, f := range first {
		for _, then := range []string{"nothing", "an edit", "a delete", "built on"} {
			if then == "built on" && f.was == "" || then == "a delete" && f.was == "" {
				continue
			}
			t.Run(name+"/"+then, func(t *testing.T) {
				r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"a.txt": "a", "b.txt": "b", "c.txt": "c"}))
				r.d.gitRepo(objectID("one"))
				r.d.writeObject(id)
				r.d.write("a.txt", "a")
				r.d.flush()
				r.pause()
				r.lose()
				f.do(r)
				r.until("the answer to be lost", 50*time.Millisecond, 10*time.Second, r.failed)
				want, there := f.was, f.was != ""
				switch then {
				case "an edit":
					want, there = objectID("one")+"\n", true
					r.edit(f.p, want)
				case "a delete":
					there = false
					r.told(func() { r.d.remove(f.p) }, f.p)
				case "built on":
					want = objectID("one") + "\n"
					r.c.commitAs("dev_beta", "Beta", r.c.put(f.p, want))
				}
				r.edit("y.txt", "y")
				r.until("y.txt to go up", 100*time.Millisecond, 5*time.Minute, func() bool { return r.committed("y.txt") })
				r.advance(2*time.Minute, time.Second)
				r.d.level(nil)
				if got, ok := r.d.read(f.p); ok != there || ok && got != want {
					t.Errorf("%s holds %q (%v), want %q (%v)", f.p, got, ok, want, there)
				}
				if r.committed("c.txt") && name == "a rename" {
					t.Error("the old name is back")
				}
			})
		}
	}
}

// A new file from another computer has no room here, so this device reads the feed from before it again after a restart, its own commits
// too. What it made, moved away and moved back meanwhile is on the disk, and its own delete of it takes nothing away (state.md §4.1).
func TestMovedBackBeforeARestart(t *testing.T) {
	for name, step := range map[string]struct{ made, from, to string }{
		"a file":   {"in/x.txt", "in/x.txt", "y.txt"},
		"a folder": {"in/x.txt", "in", "out"},
	} {
		story := func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceMachine)
			a.write("first.txt", "1")
			a.flush()
			b.apply()
			diskFull.Store(true)
			t.Cleanup(func() { diskFull.Store(false) })
			a.write("waits.txt", "no room for it")
			a.flush()
			ctx := testCtx(t)
			_, _ = b.s.Flush(ctx, testNS)
			b.write(step.made, "the only one")
			_, _ = b.s.Flush(ctx, testNS)
			b.mv(step.from, step.to)
			_, _ = b.s.Flush(ctx, testNS)
			if _, there := c.entry(step.made); there {
				t.Fatalf("%s is still at the hub", step.made)
			}
			b.stop()
			b.mv(step.to, step.from)
			b.start()
			_, _ = b.s.Flush(ctx, testNS)
			b.mustRead(step.made, "the only one")
			diskFull.Store(false)
			eventually(t, 15*time.Second, "the file that waited", func() bool { _, err := b.s.Flush(testCtx(t), testNS); return err == nil && b.exists("waits.txt") })
			a.apply()
			a.mustRead(step.made, "the only one")
			b.mustRead("waits.txt", "no room for it")
			if a.exists(step.to) || b.exists(step.to) {
				t.Errorf("%s is still there", step.to)
			}
		}
		t.Run(name, story)
		t.Run(name+", unsigned", func(t *testing.T) {
			withoutBook(t, "with one the device knows its own delete by its stamp, and neither that nor the older put comes as far as applyDelete")
			story(t)
		})
	}
}

// The hub does a delete, and the line goes before its answer. What comes back from the Trash until the line is there again stays:
// the device's own delete, read back from the feed, never removes it (state.md §4.1, §6).
func TestBackFromTheTrashAfterALostAnswer(t *testing.T) {
	files := map[string]string{"b.txt": "b", "dir/1.txt": "one", "dir/in/2.txt": "two", "dir/in/3.txt": "three"}
	for name, s := range map[string]struct {
		what string // goes to the Trash
		back func(d *device)
		gone []string
		beta string // another computer writes it before the delete is at the hub
	}{
		"a file":   {what: "b.txt", back: func(d *device) { d.mv("../trash", "b.txt") }},
		"a folder": {what: "dir", back: func(d *device) { d.mv("../trash", "dir") }},
		"a part of it": {what: "dir", back: func(d *device) {
			d.mkdir("dir")
			d.mv("../trash/in", "dir/in")
		}, gone: []string{"dir/1.txt"}},
		"a folder that another computer writes into": {what: "dir", back: func(d *device) { d.mv("../trash", "dir") }, beta: "dir/in/new.txt"},
		"nothing": {what: "dir", back: func(*device) {}, gone: []string{"dir", "dir/1.txt", "dir/in", "dir/in/2.txt", "dir/in/3.txt"}},
	} {
		for _, flush := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/flush=%v", name, flush), func(t *testing.T) {
				r := newRetryRig(t, contract.DeviceLaptop, withFiles(files))
				r.d.flush()
				r.pause()
				var deleted atomic.Int64 // the seq of the delete; the line is gone from then on
				r.d.hook(func(st *testStorage) {
					st.onAsk = func() error {
						if deleted.Load() > 0 {
							return routerDown()
						}
						return nil
					}
					st.onCommit = func(req contract.CommitRequest) error {
						if s.beta != "" {
							r.c.commitAs("dev_beta", "Beta", r.c.put(s.beta, "new"))
						}
						res, err := st.Storage.Commit(context.Background(), testNS, req)
						if err != nil && !(hasBook(t) && s.beta != "" && contract.IsCode(err, contract.CodeDirNotEmpty)) { // one path a delete: refused
							t.Error(err)
						}
						deleted.Store(max(res.Seq, 1))
						return routerDown()
					}
				})
				r.told(func() { r.d.mv(s.what, "../trash") }, s.what)
				r.until("the line to go", 50*time.Millisecond, 10*time.Second, r.failed)
				r.told(func() { s.back(r.d) }, s.what)
				r.advance(time.Minute, time.Second)
				r.d.hook(func(st *testStorage) { st.onAsk, st.onCommit = nil, nil })
				if flush {
					if seq := r.d.flush(); seq < deleted.Load() {
						t.Errorf("the flush says that all is in seq %d, and the delete was %d", seq, deleted.Load())
					}
				}
				r.edit("y.txt", "y")
				r.until("y.txt to go up", 100*time.Millisecond, 5*time.Minute, func() bool { return r.committed("y.txt") })
				r.advance(2*time.Minute, time.Second)
				if n := r.d.report().PendingUploads; n != 0 {
					t.Errorf("%d changes still wait", n)
				}
				r.d.level(s.gone)
				for p, want := range files {
					if got, ok := r.d.read(p); ok == slices.Contains(s.gone, p) || ok && got != want {
						t.Errorf("%s holds %q (%v)", p, got, ok)
					}
				}
				if s.beta != "" {
					r.d.mustRead(s.beta, "new")
				}
			})
		}
	}
}

// Another computer makes the same file right after the feed was read here, and its version cannot be fetched in that moment. The
// feed brings it a little later: from then on nothing waits to be fetched, and a delete is a delete (state.md §6, D-702).
func TestADeleteOfWhatTheFeedBrought(t *testing.T) {
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop)
	d.write("a.txt", "mine")
	var once gosync.Once
	var sent atomic.Bool
	d.hook(func(st *testStorage) {
		st.onChanges = func() { once.Do(func() { c.commitAs("dev_beta", "Beta", c.put("a.txt", "theirs")) }) }
		st.onCommit = func(contract.CommitRequest) error { sent.Store(true); return nil }
		st.onAsk = func() error {
			if sent.Load() {
				return routerDown()
			}
			return nil
		}
	})
	if err := d.s.Rescan(testCtx(t), testNS); err == nil {
		t.Fatal("the line was not cut")
	}
	d.hook(func(st *testStorage) { st.onChanges, st.onCommit, st.onAsk = nil, nil, nil })
	d.apply()
	d.mustRead("a.txt", "theirs")
	d.remove("a.txt")
	d.level([]string{"a.txt"}, "a.txt")
}

// A commit that never reached the hub is sent again under its key once the feed was read, and one that did is not sent twice.
func TestALostAnswerAndTheSameBatchAgain(t *testing.T) {
	for _, landed := range []bool{true, false} {
		r := newRetryRig(t, contract.DeviceLaptop)
		if landed {
			r.lose()
		} else {
			r.d.st.Storage.FailNext("Commit", routerDown())
		}
		r.edit("x.txt", "x")
		r.until("the commit to fail", 50*time.Millisecond, 10*time.Second, r.failed)
		r.until("x.txt to go up", 100*time.Millisecond, 5*time.Minute, func() bool { return r.committed("x.txt") && !r.failed() })
		r.advance(2*time.Minute, time.Second)
		reqs := r.d.st.requests()
		if landed && len(reqs) != 1 {
			t.Errorf("a commit that the feed shows was sent %d times", len(reqs))
		}
		if !landed && (len(reqs) != 2 || reqs[0].IdempotencyKey != reqs[1].IdempotencyKey) {
			t.Errorf("sent again under another key, or not once: %d requests", len(reqs))
		}
		r.d.level(nil)
	}
}

// A computer whose disk was set back to a backup reads its own later commits. What they brought is not on its disk, and that is
// no delete of its own.
func TestAComputerThatCameBackFromABackup(t *testing.T) {
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop)
	d.write("a.txt", "a")
	d.write("b.txt", "b")
	d.flush()
	d.stop()
	backup := t.TempDir()
	if err := os.CopyFS(backup, os.DirFS(d.stateDir)); err != nil {
		t.Fatal(err)
	}
	d.start()
	d.write("later.txt", "later")
	d.write("c/later.txt", "later")
	d.flush()
	d.stop()
	d.remove("later.txt")
	d.remove("c")
	d.remove("a.txt")
	d.write("a.txt", "a")
	if err := os.RemoveAll(d.stateDir); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(d.stateDir, os.DirFS(backup)); err != nil {
		t.Fatal(err)
	}
	sent := len(d.askedDeletes())
	d.start()
	d.level(nil)
	if del := d.askedDeletes()[sent:]; len(del) > 0 {
		t.Errorf("it deleted %q", del)
	}
	d.mustRead("later.txt", "later")
	d.mustRead("c/later.txt", "later")
}
