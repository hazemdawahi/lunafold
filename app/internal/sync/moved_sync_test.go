package sync

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// hub is what the router makes of the commits it takes (state.md §17.2), cut down to folders with a .git: an id stays
// with its place and moves with its folder.
type hub struct {
	c       *cluster
	mu      gosync.Mutex
	at      map[string]int // place → id, also of a project that is gone
	last    int
	seq     int64
	entries map[string]contract.Entry // the index at seq
	moves   []string                  // "to <- from" of the commits since reset, those that did not count with a "stale"
}

func newHub(devices ...*device) *hub {
	h := &hub{c: devices[0].c, at: map[string]int{}, entries: map[string]contract.Entry{}}
	for _, d := range devices {
		h.listen(d)
	}
	return h
}

func (h *hub) listen(d *device) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	d.st.onCommitted = h.commit
}

func (h *hub) commit(req contract.CommitRequest, res contract.CommitResult) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if res.Seq <= h.seq {
		return // an answer given again
	}
	page, err := h.c.base.Changes(context.Background(), testNS, h.seq, contract.ChangesOptions{Limit: 1 << 20})
	if err != nil {
		h.c.t.Error(err)
	}
	fresh := func(ch contract.Change) bool {
		v := h.entries[ch.MovedFrom].Version
		return ch.MovedFrom != "" && (v == 0 || v == *ch.MovedFromVersion)
	}
	// Another folder is there by now and keeps the project, but for one whose place this commit gives to a third one
	// without a word on where it went.
	counts := func(ch contract.Change) bool {
		some := func(is func(o contract.Change) bool) bool {
			return slices.ContainsFunc(req.Changes, func(o contract.Change) bool { return fresh(o) && is(o) })
		}
		return fresh(ch) || ch.MovedFrom != "" && some(func(o contract.Change) bool { return o.Path == ch.MovedFrom }) &&
			!some(func(o contract.Change) bool { return o.MovedFrom == ch.MovedFrom })
	}
	for _, ch := range req.Changes {
		if named := ch.MovedFrom != ""; named != (ch.MovedFromVersion != nil && *ch.MovedFromVersion > 0) || named != (ch.Op == contract.OpMkdir && ch.SeenSeq != nil) {
			h.c.t.Fatalf("%s moved from %q without a version or what was seen, or one of these without a place", ch.Path, ch.MovedFrom)
		}
	}
	for _, rec := range page.Changes {
		if rec.Seq == res.Seq {
			h.follow(slices.DeleteFunc(slices.Clone(req.Changes), func(ch contract.Change) bool { return !counts(ch) }), rec.DeviceID)
			for _, ch := range req.Changes {
				if ch.MovedFrom != "" && !counts(ch) {
					h.moves = append(h.moves, ch.Path+" <- "+ch.MovedFrom+" stale")
				}
			}
		}
		for _, it := range rec.Items {
			if delete(h.entries, it.Path); it.Entry != nil {
				h.entries[it.Path] = *it.Entry
			}
		}
	}
	h.seq = res.Seq
	for _, ch := range req.Changes {
		root := ch.Path
		if git, _, ok := gitDirOf(ch.Path); ok {
			root = parentOf(git)
		}
		if h.at[root] == 0 && h.has(root) && ch.Op != contract.OpDelete {
			h.last++
			h.at[root] = h.last
		}
	}
}

// follow takes the ids along with the folders that moved, but for what another device wrote in one of them after what
// the device by had seen.
func (h *hub) follow(moves []contract.Change, by string) {
	at, won := map[string]int{}, map[string]int{}
	for root, id := range h.at {
		to, from, n := root, -1, 0
		for _, ch := range moves {
			if q := ch.MovedFrom; isUnder(root, q) && len(q) > from {
				to, from, n = ch.Path+root[len(q):], len(q), len(ch.Path)
				if en := h.entries[root]; root != q && en.Version > *ch.SeenSeq && en.DeviceID != by {
					to, n = root, 0
				}
			}
		}
		if k, ok := won[to]; !ok || n > k { // of two that come to one folder, the longest path says who is there
			at[to], won[to] = id, n
		}
	}
	h.at = at
	for _, ch := range moves {
		h.moves = append(h.moves, ch.Path+" <- "+ch.MovedFrom)
	}
}

func (h *hub) has(root string) bool { _, ok := h.c.entry(joinPath(root, ".git")); return ok }

// ids are the projects there are now, by their place.
func (h *hub) ids() map[string]int {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]int{}
	for root, id := range h.at {
		if h.has(root) {
			out[root] = id
		}
	}
	return out
}

// reset forgets the moves seen and returns them, sorted.
func (h *hub) reset() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.moves
	h.moves = nil
	slices.Sort(out)
	return out
}

// want checks the moves named since the last reset and where each project of before is now ("" for a new one).
func (h *hub) want(t *testing.T, before map[string]int, moves []string, now map[string]string) {
	t.Helper()
	if got := h.reset(); !slices.Equal(got, moves) {
		t.Errorf("moves %q, want %q", got, moves)
	}
	got, places := map[string]string{}, map[int]string{}
	for root, id := range before {
		places[id] = root
	}
	for root, id := range h.ids() {
		got[root] = places[id]
	}
	if !maps.Equal(got, now) {
		t.Errorf("projects %q, want %q", got, now)
	}
}

// repo makes a repository at p; git writes the same HEAD and config into every one, and an index of its own.
func (d *device) repo(p string) {
	d.t.Helper()
	d.write(p+"/.git/HEAD", "ref: refs/heads/main\n")
	d.write(p+"/.git/config", "[core]\n\tbare = false\n")
	d.write(p+"/.git/index", contract.NewULID(time.Now()))
	d.write(p+"/README.md", "read me\n")
	d.write(p+"/src/main.go", "package main\n")
}

func (d *device) mv(from, to string) {
	d.t.Helper()
	if err := renameDir(d.abs(from), d.abs(to)); err != nil {
		d.t.Fatal(err)
	}
}

// many makes n folders below p.
func (d *device) many(p string, n int) {
	for i := range n {
		d.mkdir(fmt.Sprintf("%s/d%d/e%d", p, i/50, i))
	}
}

// touched tells the engine of changes at paths, as the watcher does, and waits until its round is over.
func (d *device) touched(paths ...string) {
	d.t.Helper()
	e := d.s.engine(testNS)
	e.notify(paths, false)
	for taken := false; !taken; time.Sleep(5 * time.Millisecond) {
		e.mu.Lock()
		taken = len(e.dirty) == 0
		e.mu.Unlock()
	}
	for left := 1; left > 0; { // first copies let a call go before them
		if err := e.call(testCtx(d.t), func(context.Context) error { left = len(e.firsts); return nil }); err != nil {
			d.t.Fatal(err)
		}
	}
}

// A computer names the folders that were renamed or moved on its disk, and a project keeps its id by that.
func TestMovedFolders(t *testing.T) {
	type names = map[string]string
	cases := []struct {
		name  string
		repos []string // there and synced before
		more  func(d *device)
		do    func(d *device)
		moves []string
		ids   names // each project after it → its place before
	}{
		{"renamed", []string{"app"}, nil, func(d *device) { d.mv("app", "app2") },
			[]string{"app2 <- app"}, names{"app2": "app"}},
		{"renamed and worked in", []string{"app"}, nil, func(d *device) {
			d.mv("app", "app2")
			d.write("app2/README.md", "another text\n")
			d.write("app2/.git/index", "another index")
			d.remove("app2/src")
		}, []string{"app2 <- app"}, names{"app2": "app"}},
		{"moved into new folders", []string{"app"}, nil, func(d *device) {
			d.mkdir("work/deep")
			d.mv("app", "work/deep/app")
		}, []string{"work/deep/app <- app"}, names{"work/deep/app": "app"}},
		{"the folder above renamed", []string{"work/app", "work/ui"}, nil, func(d *device) { d.mv("work", "jobs") },
			[]string{"jobs <- work"}, names{"jobs/app": "work/app", "jobs/ui": "work/ui"}},
		{"two swap names", []string{"a", "b"}, nil, func(d *device) {
			d.mv("a", "t")
			d.mv("b", "a")
			d.mv("t", "b")
		}, []string{"a <- b", "b <- a"}, names{"a": "b", "b": "a"}},
		{"a new version takes the place", []string{"app", "app-new"}, nil, func(d *device) {
			d.mv("app", "app-old")
			d.mv("app-new", "app")
		}, []string{"app <- app-new", "app-old <- app"}, names{"app": "app-new", "app-old": "app"}},
		{"a new version with names in another case takes the place", []string{"app", "app-new", "app-new/lib/kit"}, func(d *device) {
			for _, p := range []string{"app/Lib/a.txt", "app/Lib/Deep/b.txt", "app-new/Readme.md", "app-new/lib/a.txt", "app-new/lib/deep/b.txt"} {
				d.write(p, p)
			}
		}, func(d *device) {
			d.remove("app-new/README.md")
			d.mv("app", "app-old")
			d.mv("app-new", "app")
		}, []string{"app <- app-new", "app-old <- app"}, names{"app": "app-new", "app/lib/kit": "app-new/lib/kit", "app-old": "app"}},
		{"moved aside and cloned again", []string{"app"}, nil, func(d *device) {
			d.mv("app", "app-old")
			d.repo("app")
		}, []string{"app-old <- app"}, names{"app-old": "app", "app": ""}},
		{"moved aside, and a folder without git in its place", []string{"app"}, nil, func(d *device) {
			d.mv("app", "app-old")
			d.write("app/README.md", "read me\n")
		}, []string{"app-old <- app"}, names{"app-old": "app"}},
		{"deleted and cloned at its place", []string{"app"}, nil, func(d *device) {
			d.remove("app")
			d.repo("app")
		}, nil, names{"app": "app"}},
		{"deleted and cloned somewhere else", []string{"app"}, nil, func(d *device) {
			d.remove("app")
			d.repo("app2")
		}, nil, names{"app2": ""}},
		{"one takes the place of a deleted one", []string{"app", "app2"}, nil, func(d *device) {
			d.remove("app")
			d.mv("app2", "app")
		}, []string{"app <- app2"}, names{"app": "app2"}},
		{"one moved out of another, which was renamed", []string{"app", "app/vendor/lib"}, nil, func(d *device) {
			d.mv("app/vendor/lib", "lib")
			d.mv("app", "shop")
		}, []string{"lib <- app/vendor/lib", "shop <- app"}, names{"lib": "app/vendor/lib", "shop": "app"}},
		{"one stays while the folder around it is another", []string{"app", "app/vendor/lib", "new"},
			func(d *device) { d.mkdir("new/vendor") }, func(d *device) {
				d.mv("app/vendor/lib", "t")
				d.mv("app", "old")
				d.mv("new", "app")
				d.mv("t", "app/vendor/lib")
			}, []string{"app <- new", "app/vendor/lib <- app/vendor/lib", "old <- app"},
			names{"app": "new", "app/vendor/lib": "app/vendor/lib", "old": "app"}},
		{"a link left at the old place", []string{"app"}, nil, func(d *device) {
			d.mkdir("work")
			d.mv("app", "work/app")
			d.symlink("app", "work/app")
		}, []string{"work/app <- app"}, names{"work/app": "app"}},
		{"in the place of a file", []string{"app"}, func(d *device) { d.write("notes", "a file") }, func(d *device) {
			d.remove("notes")
			d.mv("app", "notes")
		}, []string{"notes <- app"}, names{"notes": "app"}},
		{"another case", []string{"my app"}, nil, func(d *device) { d.mv("my app", "My App") },
			[]string{"My App <- my app"}, names{"My App": "my app"}},
		{"without git", nil, func(d *device) { d.write("notes/2026/a.md", "a") }, func(d *device) { d.mv("notes", "journal") },
			[]string{"journal <- notes"}, names{}},
		{"without a file", nil, func(d *device) { d.mkdir("notes/2026") }, func(d *device) { d.mv("notes", "journal") },
			nil, names{}},
		{"only its .git moved", []string{"app"}, func(d *device) { d.mkdir("app2") }, func(d *device) { d.mv("app/.git", "app2/.git") },
			nil, names{"app2": ""}},
		{"more folders than one commit takes", []string{"app", "app-new"}, func(d *device) { d.many("app", 1100) }, func(d *device) {
			d.mkdir("old")
			d.mv("app", "old/app")
			d.mv("app-new", "app")
		}, []string{"app <- app-new", "old/app <- app"}, names{"app": "app-new", "old/app": "app"}},
		{"another case, more folders than one commit takes", []string{"my app"}, func(d *device) { d.many("my app", 1100) },
			func(d *device) { d.mv("my app", "My App") }, []string{"My App <- my app"}, names{"My App": "my app"}},
	}
	for i := range 2 * len(cases) {
		tc, full := cases[i/2], i%2 == 0
		t.Run(fmt.Sprintf("%s/full=%v", tc.name, full), func(t *testing.T) {
			t.Parallel() // some take many commits
			c := newCluster(t)
			d := c.device("Mac", contract.DeviceLaptop)
			h := newHub(d)
			for _, p := range tc.repos {
				d.repo(p)
			}
			if tc.more != nil {
				tc.more(d)
			}
			d.flush()
			before, touched := h.ids(), d.names("")
			if moves := h.reset(); len(before) != len(tc.repos) || len(moves) > 0 {
				t.Fatalf("before: projects %v, moves %q", before, moves)
			}
			if tc.do(d); full {
				d.flush()
			} else { // as the watcher tells of it
				d.touched(append(touched, d.names("")...)...)
			}
			h.want(t, before, tc.moves, tc.ids)
			d.flush()
			if moves := h.reset(); len(moves) > 0 {
				t.Errorf("named again: %q", moves)
			}
			if here, there := d.tree(), slices.Sorted(slices.Values(c.remotePaths(""))); !slices.Equal(here, there) {
				t.Errorf("the disk has\n%q, the router\n%q", here, there)
			}
		})
	}
}

// tree lists everything on the disk.
func (d *device) tree() []string {
	var out []string
	if err := filepath.WalkDir(d.root, func(p string, _ fs.DirEntry, err error) error {
		if p != d.root {
			out = append(out, filepath.ToSlash(p[len(d.root)+1:]))
		}
		return err
	}); err != nil {
		d.t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// The scans between two full ones look at the folders that the watcher names, and may see one end of a move first.
func TestMovedSeenOneEndAtATime(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	for _, p := range []string{"app", "ui", "web"} {
		d.repo(p)
	}
	d.mkdir("x")
	d.write("notes/a.md", "a")
	d.flush()
	first := h.ids()
	h.reset()

	// A repository that is gone from its place is looked for everywhere at once.
	d.mv("app", "x/app")
	d.touched("app")
	h.want(t, first, []string{"x/app <- app"}, map[string]string{"x/app": "app", "ui": "ui", "web": "web"})

	// And so is one whose place another folder has, also when it took a deleted one's place itself.
	d.remove("ui")
	d.repo("ui")
	d.touched("ui/README.md")
	h.want(t, first, nil, map[string]string{"x/app": "app", "ui": "ui", "web": "web"})
	d.mv("ui", "x/ui")
	d.repo("ui")
	d.touched("ui/README.md")
	h.want(t, first, []string{"x/ui <- ui"}, map[string]string{"x/app": "app", "x/ui": "ui", "ui": "", "web": "web"})

	// Any other folder is known again when its new place is seen, also at the third place after the second was missed.
	d.mv("notes", "x/notes")
	d.touched("notes")
	c.noEntry("notes/a.md")
	d.mv("x/notes", "x/journal")
	d.touched("x/journal")
	h.want(t, first, []string{"x/journal <- notes"}, map[string]string{"x/app": "app", "x/ui": "ui", "ui": "", "web": "web"})

	// So is one whose place another folder took, which gets an entry of its own by that. When a repository took it, the
	// first one is looked for everywhere at once.
	d.write("ideas/a.md", "a")
	d.write("plans/a.md", "a")
	d.flush()
	taken := c.mustEntry("ideas").Version
	d.mv("ideas", "x/ideas")
	d.write("ideas/b.md", "b")
	d.touched("ideas/b.md")
	c.mustEntry("ideas/b.md")
	h.want(t, first, nil, map[string]string{"x/app": "app", "x/ui": "ui", "ui": "", "web": "web"})
	d.touched("x/ideas")
	if v := c.mustEntry("ideas").Version; v == taken {
		t.Errorf("the folder in the place of another has its entry still, version %d", v)
	}
	d.mv("plans", "x/plans")
	d.repo("plans")
	d.touched("plans/README.md")
	h.want(t, first, []string{"x/ideas <- ideas", "x/plans <- plans"}, map[string]string{"x/app": "app", "x/ui": "ui", "ui": "", "web": "web", "plans": ""})

	// A deleted one is looked for once, however long its delete has to wait (here for a lock).
	if _, err := c.base.As("dev_other", "Other").AcquireLock(testCtx(t), testNS,
		contract.CreateLockRequest{Path: "web/README.md", Depth: contract.DepthZero, Reason: contract.LockReasonUser}); err != nil {
		t.Fatal(err)
	}
	looks := 0
	d.onLook = func() { looks++ }
	d.remove("web")
	d.touched("web")
	d.write("today.txt", "x")
	d.touched("today.txt")
	d.onLook = nil
	c.mustEntry("web/README.md")
	c.mustEntry("today.txt")
	if looks != 1 {
		t.Errorf("%d looks at the whole tree for a deleted repository, want 1", looks)
	}
}

// The place that a folder left before says nothing about what another folder at that place holds later.
func TestMovedIntoAFolderThatWasThereBefore(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	d.repo("a")
	d.flush()
	d.mv("a", "d")
	d.flush()
	d.repo("a/b")
	d.flush()
	first := h.ids()
	h.reset()
	d.mv("a/b", "d/b")
	d.mv("d", "e")
	d.flush()
	h.want(t, first, []string{"e <- d", "e/b <- a/b"}, map[string]string{"e": "d", "e/b": "a/b"})
}

// Folders move while the engine is stopped, and between a commit and the next one when it stops there.
func TestMovedAcrossRestarts(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	d.repo("app")
	d.repo("big")
	d.many("big", 1100)
	d.flush()
	first := h.ids()
	h.reset()
	d.stop()
	d.mv("app", "app2")
	d.write("app2/README.md", "changed before the start\n")
	d.start()
	h.want(t, first, []string{"app2 <- app"}, map[string]string{"app2": "app", "big": "big"})

	// The router takes the first commit of a big move, then it is away until the computer started again.
	var away atomic.Bool
	n := len(d.st.requests())
	d.st.onCommit = func(contract.CommitRequest) error {
		if away.Load() || len(d.st.requests()) > n+1 {
			away.Store(true)
			return contract.NewError(contract.CodeUnavailable, "the router is away")
		}
		return nil
	}
	d.mv("big", "huge")
	if _, err := d.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("the flush went through without the router")
	}
	d.stop()
	d.mv("huge", "vast") // the last place this device knew it at counts, not one of the records left of the first
	d.st.onCommit = nil
	d.start()
	d.flush()
	h.want(t, first, []string{"huge <- big", "vast <- huge"}, map[string]string{"app2": "app", "vast": "big"})
	c.noEntry("big")
	c.noEntry("huge")
}

// away makes the router refuse every commit of this device, or take them again.
func (d *device) away(yes bool) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	d.st.onCommit = nil
	if yes {
		d.st.onCommit = func(contract.CommitRequest) error {
			return contract.NewError(contract.CodeUnavailable, "the router is away")
		}
	}
}

// A repository is moved aside while the router is away, and the computer starts again before it is back: whatever took
// its place meanwhile, with the very files of the first one or with none, is not taken for it.
func TestMovedAsideWhileTheRouterIsAway(t *testing.T) {
	for _, tc := range []struct {
		name string
		made func(d *device)
		ids  map[string]string
	}{
		{"cloned again", func(d *device) { d.repo("app") }, map[string]string{"app-old": "app", "app": ""}},
		{"a folder with a file", func(d *device) { d.write("app/README.md", "read me\n") }, map[string]string{"app-old": "app"}},
		{"an empty folder", func(d *device) { d.mkdir("app") }, map[string]string{"app-old": "app"}},
		{"nothing", func(*device) {}, map[string]string{"app-old": "app"}},
	} {
		for _, restart := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/restart=%v", tc.name, restart), func(t *testing.T) {
				c := newCluster(t)
				d := c.device("Mac", contract.DeviceLaptop)
				h := newHub(d)
				d.repo("app")
				d.write("notes/a.md", "a")
				d.mkdir("x")
				d.flush()
				first := h.ids()
				d.mv("notes", "x/notes") // a folder without git: only its old place is seen, and this gets through
				d.touched("notes")
				c.noEntry("notes")
				d.away(true)
				d.mv("app", "app-old")
				tc.made(d)
				d.touched("app", "app-old")
				d.mv("x/notes", "journal")
				if restart {
					d.restart()
				}
				d.away(false)
				d.flush()
				h.want(t, first, []string{"app-old <- app", "journal <- notes"}, tc.ids)
			})
		}
	}
}

// Somebody goes back to an older copy of a project while the router is away: he deletes the newer one and gives its place
// to the older one. The computer looks twice, and may start again, before the router is back. What it knew at that place
// is still of the deleted one, so the older one keeps its project, and so does the repository in it.
func TestMovedOntoADeletedOneWhileTheRouterIsAway(t *testing.T) {
	for _, restart := range []bool{true, false} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			c := newCluster(t)
			d := c.device("Mac", contract.DeviceLaptop)
			h := newHub(d)
			d.write("keep.txt", "x")
			for _, p := range []string{"app-old", "app"} {
				d.repo(p)
				d.repo(p + "/vendor/lib")
				d.tick()
			}
			d.write("app/src/more.go", "package main\n")
			d.flush()
			first := h.ids()
			h.reset()
			d.away(true)
			d.remove("app")
			d.mv("app-old", "app")
			for range 2 {
				if _, err := d.s.Flush(testCtx(t), testNS); err == nil {
					t.Fatal("the flush went through without the router")
				}
				if restart {
					d.restart()
				}
			}
			d.away(false)
			d.flush()
			h.want(t, first, []string{"app <- app-old"}, map[string]string{"app": "app-old", "app/vendor/lib": "app-old/vendor/lib"})
			if here, there := d.tree(), slices.Sorted(slices.Values(c.remotePaths(""))); !slices.Equal(here, there) {
				t.Errorf("the disk has\n%q, the router\n%q", here, there)
			}
		})
	}
}

// Another device has a lock on the folder whose place an older one took. So what names the move waits, though the rest goes
// through, and what is in the folder is not taken for what stayed there.
func TestMovedOntoALockedOne(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	d.write("keep.txt", "x")
	d.repo("app-old")
	d.repo("app")
	d.flush()
	first := h.ids()
	h.reset()
	other := c.base.As("dev_other", "Other")
	l, err := other.AcquireLock(testCtx(t), testNS, contract.CreateLockRequest{Path: "app", Depth: contract.DepthZero, Reason: contract.LockReasonUser})
	if err != nil {
		t.Fatal(err)
	}
	d.remove("app")
	d.mv("app-old", "app")
	d.flush()
	if err := other.ReleaseLock(testCtx(t), testNS, l.LockID, false); err != nil {
		t.Fatal(err)
	}
	d.s.OnLockChanged(contract.LockChangedMsg{Namespace: testNS, Path: "app"})
	d.flush()
	h.want(t, first, []string{"app <- app-old"}, map[string]string{"app": "app-old"})
}

// The process is killed right after the router took the first commit of a rename, and the folder has another name by the
// next start: what was sent of it is known, and does not come back beside it with its id.
func TestMovedOnAfterAKill(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	d.repo("big") // the files in its .git go in later commits
	d.flush()
	first := h.ids()
	h.reset()
	db, killed := filepath.Join(d.stateDir, "sync.db"), []byte(nil)
	n := len(d.st.requests())
	d.st.onCommit = func(contract.CommitRequest) error {
		if len(d.st.requests()) <= n+1 {
			return nil
		}
		if killed == nil {
			var err error
			if killed, err = os.ReadFile(db); err != nil { // no write to it runs: this is the engine's own goroutine
				t.Error(err)
			}
		}
		return contract.NewError(contract.CodeUnavailable, "the router is away")
	}
	d.mv("big", "huge")
	if _, err := d.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("the flush went through without the router")
	}
	if i := commitIndexOf(d.st.requests()[n:], "huge/.git"); i != 0 { // the router sees at once what is there
		t.Errorf("the .git of the folder that moved is in commit %d after the rename, want the first", i)
	}
	d.stop()
	if err := os.WriteFile(db, killed, 0o600); err != nil {
		t.Fatal(err)
	}
	d.mv("huge", "vast")
	d.st.onCommit = nil
	d.start()
	d.flush()
	h.want(t, first, []string{"huge <- big", "vast <- huge"}, map[string]string{"vast": "big"})
	if d.exists("huge") {
		t.Error("the half sent folder came back")
	}
}

// The router takes the commit of a rename and its answer is lost. The folder has yet another name, or its old one again,
// by the time the router can be reached: it is the same folder, and nothing of the first rename comes back.
func TestMovedOnAfterALostAnswer(t *testing.T) {
	for _, name := range []string{"app3", "app"} {
		c := newCluster(t)
		d := c.device("Mac", contract.DeviceLaptop)
		h := newHub(d)
		d.write("keep.txt", "x")
		d.repo("app")
		d.flush()
		first := h.ids()
		h.reset()
		lost := false
		d.st.onCommit = func(req contract.CommitRequest) error {
			if !lost {
				lost = true
				res, err := d.st.Storage.Commit(context.Background(), testNS, req)
				if err != nil {
					t.Error(err)
				}
				h.commit(req, res)
				d.mv("app2", name) // before the engine can pull
			}
			return contract.NewError(contract.CodeUnavailable, "the connection was reset")
		}
		d.mv("app", "app2")
		if _, err := d.s.Flush(testCtx(t), testNS); err == nil {
			t.Fatal("the flush went through without the router")
		}
		d.st.onCommit = nil
		d.flush()
		moves := []string{name + " <- app2", "app2 <- app"}
		slices.Sort(moves)
		h.want(t, first, moves, map[string]string{name: "app"})
		if got := d.names(""); !slices.Equal(got, []string{name, "keep.txt"}) {
			t.Errorf("on the disk: %q", got)
		}
		for _, p := range []string{"/README.md", "/src/main.go", "/.git/HEAD"} {
			if !d.exists(name + p) {
				t.Errorf("%s is gone from the disk", name+p)
			}
			c.mustEntry(name + p)
		}
	}
}

// A folder leaves the space, another one takes its place, and the first one comes back under another name: the one that
// was there last keeps the id, also when it goes somewhere else in the same moment. With nothing in its place, the first
// one is itself again.
func TestMovedBackFromOutside(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	out := t.TempDir()
	places := []string{"app", "notes", "site", "web"}
	for _, p := range places {
		d.repo(p)
	}
	d.remove("notes/.git") // a folder without git
	d.write("keep.txt", "the space is never empty")
	d.flush()
	first := h.ids()
	h.reset()
	for _, p := range places {
		if err := renameDir(d.abs(p), filepath.Join(out, p)); err != nil {
			t.Fatal(err)
		}
	}
	d.touched(places...)
	d.repo("app")
	d.write("notes/README.md", "read me\n")
	d.repo("web")
	d.touched("app", "notes", "web")
	h.want(t, first, nil, map[string]string{"app": "app", "web": "web"})
	d.mv("web", "web-z")
	for _, p := range places {
		if err := renameDir(filepath.Join(out, p), d.abs(p+"-before")); err != nil {
			t.Fatal(err)
		}
	}
	d.touched("app-before", "notes-before", "site-before", "web", "web-z", "web-before")
	h.want(t, first, []string{"app-before <- app stale", "notes-before <- notes stale", "site-before <- site", "web-before <- web stale", "web-z <- web"},
		map[string]string{"app": "app", "app-before": "", "site-before": "site", "web-z": "web", "web-before": ""})

	// Folders without git took the places in the same moment. Of `work`, which held a repository, the first one was looked
	// for everywhere, so the router knows the other one by now. Of `ideas` nobody looked: the one that is back takes its
	// own along, and not what was made in the other since.
	d.repo("work/old")
	d.write("ideas/a.md", "a")
	d.flush()
	for _, p := range []string{"work", "ideas"} {
		if err := renameDir(d.abs(p), filepath.Join(out, p)); err != nil {
			t.Fatal(err)
		}
		d.write(p+"/b.md", "b")
		d.touched(p)
		d.repo(p + "/new")
		d.touched(p, p+"/new")
	}
	made := h.ids()
	h.reset()
	for _, p := range []string{"work", "ideas"} {
		if err := renameDir(filepath.Join(out, p), d.abs(p+"-before")); err != nil {
			t.Fatal(err)
		}
	}
	d.touched("work-before", "ideas-before")
	want := map[string]string{"work-before/old": ""}
	for p := range made {
		want[p] = p
	}
	h.want(t, made, []string{"ideas-before <- ideas", "ideas/new <- ideas/new", "work-before <- work stale"}, want)
}

// Another computer deletes, renames or replaces a folder while this one, which did not hear of it, gave its place to
// another folder. Neither loses its project, and no computer loses a file.
func TestMovedWhileAnotherComputerMovesToo(t *testing.T) {
	type names = map[string]string
	for _, tc := range []struct {
		name         string
		mac, pc      func(d *device)
		moves        []string
		ids          names
		tree, repeat []string // the folders everyone has in the end, and those that hold a whole repository
	}{
		{"it deletes the one that was moved aside here", func(d *device) {
			d.mv("app", "app-old")
			d.mv("app-new", "app")
		}, func(d *device) { d.remove("app") },
			[]string{"app <- app-new", "app-old <- app"}, names{"app": "app-new", "app-old": "app"}, []string{"app", "app-old"}, []string{"app", "app-old"}},
		{"it renames that one", func(d *device) {
			d.mv("app", "app-old")
			d.mv("app-new", "app")
		}, func(d *device) { d.mv("app", "app-pc") },
			[]string{"app <- app-new", "app-old <- app", "app-pc <- app"}, names{"app": "app-new", "app-old": "", "app-pc": "app"}, []string{"app", "app-old", "app-pc"}, []string{"app", "app-old", "app-pc"}},
		{"both delete one, and here another takes its place", func(d *device) {
			d.remove("app")
			d.mv("app-new", "app")
		}, func(d *device) { d.remove("app") },
			[]string{"app <- app-new"}, names{"app": "app-new"}, []string{"app"}, []string{"app"}},
		{"the same, and here it is looked at while the router is away", func(d *device) {
			d.away(true)
			d.remove("app")
			d.mv("app-new", "app")
			_, _ = d.s.Flush(testCtx(d.t), testNS)
			d.away(false)
		}, func(d *device) { d.remove("app") },
			[]string{"app <- app-new"}, names{"app": "app-new"}, []string{"app"}, []string{"app"}},
		{"it deletes a folder in one, and here that was made again with one more file, and looked at while the router was away", func(d *device) {
			d.away(true)
			// Made beside the old one: in its place, a disk of Linux can give it the old one's inode, and it counts as that one.
			d.write("app/src-2/main.go", "package main\n")
			d.write("app/src-2/more.go", "package main\n\nvar more int\n")
			d.remove("app/src")
			d.mv("app/src-2", "app/src")
			_, _ = d.s.Flush(testCtx(d.t), testNS)
			d.away(false)
		}, func(d *device) { d.remove("app/src") },
			nil, names{"app": "app", "app-new": "app-new"}, []string{"app", "app-new"}, []string{"app", "app-new"}},
		{"it moves one aside and clones it again, and here it is renamed", func(d *device) { d.mv("app", "app-mac") }, func(d *device) {
			d.mv("app", "app-old")
			d.repo("app")
		}, []string{"app-mac <- app stale", "app-old <- app"}, names{"app": "", "app-mac": "", "app-new": "app-new", "app-old": "app"},
			[]string{"app", "app-mac", "app-new", "app-old"}, []string{"app", "app-mac", "app-new", "app-old"}},
		{"it moves one aside for a folder without git, and here it is deleted", func(d *device) { d.remove("app") }, func(d *device) {
			d.mv("app", "app-old")
			d.write("app/README.md", "read me\n")
		}, []string{"app-old <- app"}, names{"app-new": "app-new", "app-old": "app"}, []string{"app", "app-new", "app-old"}, []string{"app-new", "app-old"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			mac, pc := c.device("Mac", contract.DeviceLaptop), c.device("PC", contract.DeviceLaptop)
			h := newHub(mac, pc)
			mac.repo("app")
			mac.repo("app-new")
			mac.write("keep.txt", "x")
			mac.flush()
			pc.flush()
			first := h.ids()
			tc.mac(mac)
			tc.pc(pc)
			pc.flush()
			for range 2 {
				mac.flush()
				pc.flush()
			}
			h.want(t, first, tc.moves, tc.ids)
			for _, d := range []*device{mac, pc} {
				if here, there := d.tree(), slices.Sorted(slices.Values(c.remotePaths(""))); !slices.Equal(here, there) {
					t.Errorf("%s has\n%q, the router\n%q", d.name, here, there)
				}
				if got := slices.DeleteFunc(d.names(""), func(n string) bool { return n == "keep.txt" }); !slices.Equal(got, tc.tree) {
					t.Errorf("%s has %q, want %q", d.name, got, tc.tree)
				}
				for _, p := range tc.repeat {
					for _, f := range []string{"/.git/HEAD", "/.git/config", "/.git/index", "/README.md", "/src/main.go"} {
						if !d.exists(p + f) {
							t.Errorf("%s has no %s", d.name, p+f)
						}
					}
				}
			}
		})
	}
}

// Another computer puts a repository into a folder, or another one in the place of one in it, while this one looks at that
// folder under its new name: it does not have them, so they stay, with their projects.
func TestMovedWithoutWhatAnotherComputerPutInIt(t *testing.T) {
	c := newCluster(t)
	mac, pc := c.device("Mac", contract.DeviceLaptop), c.device("PC", contract.DeviceLaptop)
	h := newHub(mac, pc)
	for _, p := range []string{"app", "work", "work/lib"} {
		mac.repo(p)
	}
	mac.flush()
	pc.flush()
	first := h.ids()
	h.reset()
	lib, looks := 0, 0
	mac.onLook = func() {
		if looks++; looks == 1 {
			pc.mv("app", "work/app")
			pc.mv("work/lib", "lib-old")
			pc.repo("work/lib")
			pc.flush()
			lib = h.ids()["work/lib"]
		}
	}
	mac.mv("work", "jobs")
	mac.touched("work", "jobs")
	mac.onLook = nil
	pc.flush()
	h.want(t, first, []string{"jobs <- work", "lib-old <- work/lib", "work/app <- app"},
		map[string]string{"jobs": "work", "jobs/lib": "", "lib-old": "work/lib", "work/app": "app", "work/lib": ""})
	if got := h.ids()["work/lib"]; got != lib || lib == 0 {
		t.Errorf("work/lib was project %d and is %d", lib, got)
	}
}

// Two big folders swap names and move on, one of them back, before the router got the files of the first move.
func TestMovedOnBeforeTheFilesWentOut(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	for _, p := range []string{"a", "b"} { // no file of one is in the other
		d.write(p+"/.git/index", "index of "+p)
		d.write(p+"/text", "text of "+p)
		d.many(p+"/"+p, 600)
	}
	d.flush()
	first := h.ids()
	h.reset()
	d.mv("a", "t")
	d.mv("b", "a")
	d.mv("t", "b")
	n := len(d.st.requests())
	d.st.onCommit = func(contract.CommitRequest) error {
		if len(d.st.requests()) > n+1 {
			return contract.NewError(contract.CodeUnavailable, "the router is away")
		}
		return nil
	}
	if _, err := d.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("the flush went through without the router")
	}
	h.want(t, first, []string{"a <- b", "b <- a"}, map[string]string{"a": "b", "b": "a"})
	d.st.onCommit = nil
	d.mv("a", "c")
	d.mv("b", "a")
	d.flush()
	h.want(t, first, []string{"a <- b", "c <- a"}, map[string]string{"a": "a", "c": "b"})
}

// A big folder is renamed and gets its old name back before the router got more than the first of it.
func TestMovedBackBeforeTheDeletesWentOut(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	d.repo("app")
	d.many("app", 1100)
	d.flush()
	first := h.ids()
	h.reset()
	n := len(d.st.requests())
	d.st.onCommit = func(contract.CommitRequest) error {
		if len(d.st.requests()) > n+1 {
			return contract.NewError(contract.CodeUnavailable, "the router is away")
		}
		return nil
	}
	d.mv("app", "app2")
	if _, err := d.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("the flush went through without the router")
	}
	d.st.onCommit = nil
	d.mv("app2", "app")
	d.flush()
	h.want(t, first, []string{"app <- app2", "app2 <- app"}, map[string]string{"app": "app"})
}

// Folders that move while the engine looks at the tree: it looks until two looks agree, so all are named in one commit.
func TestMovedDuringALook(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	for _, p := range []string{"a", "b", "c"} {
		d.repo(p)
	}
	d.flush()
	first := h.ids()
	h.reset()
	n, looks := len(d.st.requests()), 0
	d.onLook = func() {
		if looks++; looks == 1 {
			d.mv("b", "a")
			d.mv("t", "b")
		} else if looks == 2 {
			d.mv("c", "d")
		}
	}
	d.mv("a", "t")
	d.touched("a", "t")
	d.onLook = nil
	h.want(t, first, []string{"a <- b", "b <- a", "d <- c"}, map[string]string{"a": "b", "b": "a", "d": "c"})
	named := 0
	for _, r := range d.st.requests()[n:] {
		if slices.ContainsFunc(r.Changes, func(ch contract.Change) bool { return ch.MovedFrom != "" }) {
			named++
		}
	}
	if named != 1 || looks != 3 { // the third one agrees with the second
		t.Errorf("%d commits name a move after %d looks at the whole tree, want 1 after 3", named, looks)
	}
}

// Folders keep moving during all looks of a scan, and the last look sees a repository nowhere: that one waits for the next
// scan, which comes by itself, and what is around it waits with it. When it was deleted it does not come back, and else it
// keeps its project.
func TestMovedWhileOthersKeepMoving(t *testing.T) {
	type names = map[string]string
	for _, tc := range []struct {
		name  string
		do    func(d *device)
		back  string // where the next scan sees it
		moves []string
		ids   names
	}{
		{"deleted with the folder around it", func(d *device) { d.remove("work") }, "", []string{"deep/z5 <- deep/z0"}, names{"deep/z5": "deep/z0"}},
		{"deleted, and the folder around it renamed", func(d *device) {
			d.remove("work/lib")
			d.mv("work", "deep/jobs")
		}, "", []string{"deep/jobs <- work", "deep/z5 <- deep/z0"}, names{"deep/z5": "deep/z0"}},
		{"moved out of a folder that is renamed", func(d *device) {
			d.mv("work/lib", "lib")
			d.mv("work", "deep/jobs")
		}, "kit", []string{"deep/jobs <- work", "deep/z5 <- deep/z0", "kit <- work/lib"}, names{"deep/z5": "deep/z0", "kit": "work/lib"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			d := c.device("Mac", contract.DeviceLaptop)
			h := newHub(d)
			d.write("keep.txt", "x")
			d.write("work/list.txt", "eggs")
			d.repo("work/lib")
			d.repo("deep/z0")
			d.flush()
			first := h.ids()
			h.reset()
			looks, between := 0, filepath.Join(t.TempDir(), "between")
			d.onLook = func() {
				var err error
				if looks++; looks <= contract.MovedLooksMax {
					d.mv(fmt.Sprintf("deep/z%d", looks-1), fmt.Sprintf("deep/z%d", looks))
				}
				if looks == contract.MovedLooksMax && tc.back != "" {
					err = os.Rename(d.abs("lib"), between) // from ahead of the look to behind it
				} else if looks == contract.MovedLooksMax+1 && tc.back != "" {
					err = os.Rename(between, d.abs(tc.back))
				}
				if err != nil {
					t.Error(err)
				}
			}
			tc.do(d)
			d.flush()
			eventually(t, 10*time.Second, "the next scan", func() bool {
				_, work := c.entry("work")
				h.mu.Lock()
				defer h.mu.Unlock()
				return !work && len(h.moves) == len(tc.moves)
			})
			d.flush()
			h.want(t, first, tc.moves, tc.ids)
			if here, there := d.tree(), slices.Sorted(slices.Values(c.remotePaths(""))); !slices.Equal(here, there) {
				t.Errorf("the disk has\n%q, the router\n%q", here, there)
			}
		})
	}
}

// The moves wait for a known repository that may have left one of the folders, and for nothing else.
func TestMovedWaitsForARepositoryOnly(t *testing.T) {
	e, out := &engine{recs: map[string]*record{}}, newScanOut(true)
	for _, p := range []string{"work/.git", "work/lib/.git", "work/tmp", "lib/.git", "workshop/lib/.git"} {
		e.recs[p] = &record{Kind: contract.EntryDir, Version: 1, Local: localStat{Kind: kindDir, Ino: 1}}
	}
	out.moved["jobs"] = origin{"work", 1}
	for p, want := range map[string]bool{"work/lib": true, "jobs/lib": true, "work": false, "jobs": false, "work/tmp": false,
		"jobs/tmp": false, "jobs/new": false, "lib": false, "workshop/lib": false} {
		if out.torn = []string{p}; e.oneLeft(out) != want {
			t.Errorf("%s holds the moves back: %v, want %v", p, !want, want)
		}
	}
}

// Another look at the whole tree has its price in a folder that holds every project. It is paid when a project may have
// moved, once for each move, and not for the folders inside of a repository that an agent renames all day.
func TestMovedLooksAgainForProjectsOnly(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	d.repo("app")
	d.write("app/lib/old/a.go", "a")
	d.repo("app/kit")
	d.write("notes/2026/a.md", "a")
	d.flush()
	h.reset()
	looks := 0
	d.onLook = func() { looks++ }
	check := func(what string, want int, moves ...string) {
		t.Helper()
		if got := h.reset(); looks != want || !slices.Equal(got, moves) {
			t.Errorf("%s: %d looks at the whole tree and moves %q, want %d and %q", what, looks, got, want, moves)
		}
		looks = 0
	}
	d.mv("app/lib/old", "app/lib/new")
	d.touched("app/lib/old", "app/lib/new")
	check("a folder in a repository", 0, "app/lib/new <- app/lib/old")
	d.mv("app/kit", "app/lib/kit")
	d.touched("app/kit", "app/lib/kit")
	check("a repository in a repository", 1, "app/lib/kit <- app/kit")
	d.mv("notes/2026", "notes/2027")
	d.touched("notes/2026", "notes/2027")
	check("a folder outside of one", 1, "notes/2027 <- notes/2026")

	d.away(true)
	d.mv("app", "shop")
	d.touched("app", "shop")
	check("a repository, with the router away", 1)
	d.touched("app", "shop") // the rounds after it find the same
	check("the same again", 0)
	d.away(false)
	d.flush()
	check("a flush, which looks once at everything", 1, "shop <- app")
	if n, git := commitIndexOf(d.st.requests(), "shop"), commitIndexOf(d.st.requests(), "shop/lib/kit/.git"); n < 0 || n != git {
		t.Errorf("the folder that moved is in commit %d, the .git in it in %d", n, git)
	}
}

// A folder is listed, and gone before it is read: a build, a test and git itself do that all day in a repository. Only
// where a project can be in it does the engine look at the whole tree again.
func TestMovedGoneBeforeItWasRead(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.repo("app")
	d.write("app/lib/a.go", "a")
	d.repo("app/kit")
	d.write("notes/a.md", "a")
	d.flush()
	d.write("app/tmp/a", "x")
	d.write("app/.git/rebase-merge/done", "x")
	for _, tc := range []struct {
		what, gone string
		was, moves string // where it was ahead of the look, and what goes after it, when these are other places
		again      []string
	}{
		{"a new folder in a repository", "app/tmp", "", "", nil},
		{"a folder in a .git", "app/.git/rebase-merge", "", "", nil},
		{"a folder of a repository", "app/lib", "", "", nil},
		{"one with its repository", "app/lib", "", "app", []string{"app"}},
		{"one that was outside of it", "app/notes", "notes", "", []string{"app/notes"}},
		{"a repository in a repository", "app/kit", "", "", []string{"app/kit"}},
		{"its .git", "app/kit/.git", "", "", []string{"app/kit/.git"}},
		{"a folder outside of a repository", "notes", "", "", []string{"notes"}},
	} {
		e := d.s.engine(testNS)
		if err := e.call(testCtx(t), func(context.Context) error {
			if tc.was != "" {
				d.mv(tc.was, tc.gone)
			}
			out, err := e.look(true, nil)
			if err != nil {
				return err
			}
			moves := cmp.Or(tc.moves, tc.gone)
			d.mv(moves, "away")
			out.gone[tc.gone] = true
			e.findMoved(out)
			if got := slices.Sorted(maps.Keys(out.unclear)); !slices.Equal(got, tc.again) {
				t.Errorf("%s: looks again for %q, want %q", tc.what, got, tc.again)
			}
			d.mv("away", cmp.Or(tc.was, moves))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// Volumes are mounted in the space, and their folders have the numbers of others: nothing moved, and nothing is gone.
func TestMovedKeepsVolumesApart(t *testing.T) {
	e, out := &engine{recs: map[string]*record{}}, newScanOut(true)
	for dev, disk := range []string{"", "disk", "disk/usb"} {
		for ino, p := range []string{"app", "app/.git", "app/src", "web"} {
			p, st := joinPath(disk, p), localStat{Kind: kindDir, Ino: uint64(10 + ino), Dev: uint64(dev)}
			e.recs[p] = &record{Kind: contract.EntryDir, Version: 1, Local: st}
			out.items[p] = &localItem{path: p, name: p, st: st}
		}
	}
	if e.findMoved(out); len(out.moved)+len(out.unclear)+len(out.left) > 0 {
		t.Errorf("moved %v, unclear %v, left %v", out.moved, out.unclear, out.left)
	}
}

// Linux gives the number of a deleted folder to the next one, often at once. When a repository's folders were made says that they
// are others.
func TestAnotherFolderWithTheNumberOfTheDeletedOne(t *testing.T) {
	object := "shop/.git/objects/ab/" + strings.Repeat("c", 38)
	for what, tc := range map[string]struct {
		shop, git int64 // when the two here were made; those before were made at 1
		object    bool  // the one before had it, and it is here too
		want      []string
	}{
		"the same":                            {1, 1, true, nil},
		"the same, after a git gc":            {1, 1, false, nil},
		"cloned again":                        {2, 2, false, []string{"shop", "shop/.git"}},
		"a copy of the one before":            {2, 2, true, []string{"shop"}},
		"a new repository in the same folder": {1, 2, false, []string{"shop/.git"}},
		"a disk that does not tell":           {0, 0, false, nil},
	} {
		e, out := &engine{recs: map[string]*record{}}, newScanOut(true)
		dir := func(ino uint64, at int64) localStat { return localStat{Kind: kindDir, Ino: ino, BirthNs: at} }
		for p, st := range map[string]localStat{"shop": dir(10, 1), "shop/.git": dir(11, 1), object: {Kind: kindFile, Ino: 12, Size: 5}} {
			e.recs[p] = &record{Kind: entryKindOf(st.Kind), Version: 1, Local: st}
			if p != object || tc.object {
				out.items[p] = &localItem{path: p, name: p, st: st}
			}
		}
		out.items["shop"].st.BirthNs, out.items["shop/.git"].st.BirthNs = tc.shop, tc.git
		e.findMoved(out)
		if got := slices.Sorted(maps.Keys(out.left)); !slices.Equal(got, tc.want) || len(out.moved) > 0 {
			t.Errorf("%s: %q are others, want %q; moved %v", what, got, tc.want, out.moved)
		}
	}
}

// The disk goes away between two looks: nothing is deleted, as when a full scan finds the folder suddenly empty.
func TestMovedThenRootEmpty(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.repo("app")
	d.write("notes.txt", "keep")
	d.flush()
	away := filepath.Join(t.TempDir(), "away")
	d.onLook = func() {
		d.onLook = nil
		if err := os.Mkdir(away, 0o755); err != nil {
			t.Error(err)
		}
		for _, n := range d.names("") {
			if err := renameDir(d.abs(n), filepath.Join(away, n)); err != nil {
				t.Error(err)
			}
		}
	}
	d.mv("app", "app2")
	d.touched("app", "app2")
	c.mustEntry("app/README.md")
	c.mustEntry("notes.txt")
	if st := d.report().State; st != contract.SyncPausedRootMissing {
		t.Errorf("state %q", st)
	}
}

// A repository is renamed while its first upload runs.
func TestMovedDuringItsFirstUpload(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	d.repo("big")
	d.many("big", 1100)
	n := 0
	d.st.onCommit = func(contract.CommitRequest) error {
		if n++; n == 2 {
			d.mv("big", "huge")
		}
		return nil
	}
	_, _ = d.s.Flush(testCtx(t), testNS)
	d.st.onCommit = nil
	first := h.ids()
	d.flush()
	h.want(t, first, []string{"huge <- big"}, map[string]string{"huge": "big"})
}

// A repository is renamed during the first upload of many, after the commit of its folders and before that of its files.
// While this computer syncs, the files still go to the old place, and the next round brings all of it to the new one.
func TestMovedDuringTheUploadOfOthers(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		t.Run(fmt.Sprintf("stopped %v", stopped), func(t *testing.T) {
			c := newCluster(t)
			d := c.device("Mac", contract.DeviceLaptop)
			h := newHub(d)
			d.repo("a")
			for i := range 2 * contract.CommitMaxChanges {
				d.write(fmt.Sprintf("a/src/f%d", i), "x")
			}
			d.repo("z/app")
			d.many("z/app", contract.CommitMaxChanges)
			for i := range 5 {
				d.write(fmt.Sprintf("z/app/src/f%d", i), fmt.Sprintf("only here: %d", i))
			}
			d.setMtime("a/src/f0", time.Now().Add(time.Hour)) // the other one goes first
			folders := false                                  // of z/app are sent
			d.st.onCommit = func(req contract.CommitRequest) error {
				if folders && stopped {
					return contract.NewError(contract.CodeUnavailable, "the router is away")
				} else if folders && d.exists("z/app") {
					d.mv("z/app", "z/new")
				}
				folders = slices.Contains(requestPaths(req), "z/app")
				return nil
			}
			if _, err := d.s.Flush(testCtx(t), testNS); (err != nil) != stopped {
				t.Fatalf("the flush: %v", err)
			}
			if !stopped && d.exists("z/app") {
				t.Fatal("nothing was renamed")
			}
			if stopped {
				d.stop()
				d.mv("z/app", "z/new")
			}
			d.st.onCommit = nil
			first := h.ids()
			if stopped {
				d.start()
			}
			d.flush()
			h.want(t, first, []string{"z/new <- z/app"}, map[string]string{"a": "a", "z/new": "z/app"})
		})
	}
}

// Another computer works in the folder that this one renamed: its files stay at the old place, and when a .git is among
// them the router looks at what is there now.
func TestMovedWhileAnotherComputerWorksInIt(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	d.repo("app")
	d.repo("shop")
	d.flush()
	first := h.ids()
	h.reset()
	d.mv("app", "app2")
	d.mv("shop", "shop2")
	index := contract.BaseVersion(c.mustEntry("shop/.git/index").Version)
	c.commitAs("dev_pc", "PC", c.fileChange("app/new.txt", "from the PC", contract.BaseAbsent()),
		c.fileChange("shop/new.txt", "from the PC", contract.BaseAbsent()), c.fileChange("shop/.git/index", "of the PC", index))
	n := len(d.st.requests())
	d.flush()
	h.want(t, first, []string{"app2 <- app", "shop2 <- shop"}, map[string]string{"app2": "app", "shop2": "shop", "shop": ""})
	for _, p := range []string{"app", "shop"} {
		d.mustRead(p+"/new.txt", "from the PC")
		c.mustEntry(p + "/new.txt")
		c.noEntry(p + "/README.md")
	}
	var again []contract.Change
	for _, r := range d.st.requests()[n:] {
		for _, ch := range r.Changes {
			if ch.Op == contract.OpMkdir && (ch.Path == "app" || ch.Path == "shop") {
				again = append(again, ch)
			}
		}
	}
	if len(again) != 1 || again[0].Path != "shop" || again[0].MovedFrom != "" {
		t.Errorf("written again: %+v, want shop only", again)
	}
}

// What takes a place, or one below it, while the folder that was there goes somewhere else: a repository with the very
// files of the one before is found, also when the engine stops before the deletes, and a folder without git is none at
// any time, however many commits the move takes.
func TestMovedLeavesItsPlaceToAnother(t *testing.T) {
	for _, n := range []int{0, 1100} { // more folders than one commit takes
		c := newCluster(t)
		d := c.device("Mac", contract.DeviceLaptop)
		h := newHub(d)
		init := func(p string) { // two `git init` write the same
			d.write(p+"/.git/HEAD", "ref: refs/heads/main\n")
			d.write(p+"/README.md", "read me\n")
		}
		init("app")
		init("app/vendor/lib")
		init("shop")
		init("web")
		d.many("shop", n)
		d.flush()
		first, made := h.ids(), h.last
		h.reset()
		own := map[string]int64{} // each folder there now has an entry of its own, made once
		check := func(again bool) {
			for _, p := range []string{"app", "app/vendor", "shop"} {
				if v := c.mustEntry(p).Version; own[p] != 0 && (v != own[p]) != again {
					t.Errorf("%d folders: %s was at version %d and is at %d", n, p, own[p], v)
				}
				own[p] = c.mustEntry(p).Version
			}
		}
		check(false)
		d.mv("app", "old")
		init("app/vendor/lib")
		d.mv("shop", "store")
		d.write("shop/list.txt", "eggs")
		d.flush()
		check(true)
		d.flush()
		check(false)
		h.want(t, first, []string{"old <- app", "store <- shop"},
			map[string]string{"old": "app", "old/vendor/lib": "app/vendor/lib", "app/vendor/lib": "", "store": "shop", "web": "web"})
		if h.last != made+1 {
			t.Errorf("%d folders: %d new projects, want 1", n, h.last-made)
		}

		sent := len(d.st.requests())
		d.st.onCommit = func(contract.CommitRequest) error {
			if len(d.st.requests()) > sent+1 {
				return contract.NewError(contract.CodeUnavailable, "the router is away")
			}
			return nil
		}
		d.mv("web", "site")
		if _, err := d.s.Flush(testCtx(t), testNS); err == nil {
			t.Fatal("the flush went through without the router")
		}
		d.stop()
		init("web")
		d.st.onCommit = nil
		d.start()
		d.flush()
		h.want(t, first, []string{"site <- web"},
			map[string]string{"old": "app", "old/vendor/lib": "app/vendor/lib", "app/vendor/lib": "", "store": "shop", "site": "web", "web": ""})
	}
}

// While the router is away a project moves into a new one, or to the place of a new one that never went up, and another
// takes its old place. New projects go up after everything else: a move that waited for one was told too late, and the
// project that came to the old place was taken for the one that had left it (D-994).
func TestMovedIntoANewOneAndAnotherTakesItsPlace(t *testing.T) {
	cases := []struct {
		name  string
		steps func(d *device, look func())
		moves []string
		now   map[string]string
	}{
		{"into a new repository", func(d *device, look func()) {
			d.mv("app", "aside")
			d.mv("web", "app")
			look()
			d.repo("mono")
			d.mv("aside", "mono/app")
		}, []string{"app <- web", "mono/app <- app"}, map[string]string{"mono": "", "mono/app": "app", "app": "web", "all/one": "all/one", "all/two": "all/two"}},
		{"with two new folders around it", func(d *device, look func()) {
			d.repo("mono")
			d.mkdir("mono/packages")
			d.mv("app", "mono/packages/app")
			look()
			d.mv("web", "app")
		}, []string{"app <- web", "mono/packages/app <- app"}, map[string]string{"mono": "", "mono/packages/app": "app", "app": "web", "all/one": "all/one", "all/two": "all/two"}},
		{"a folder of projects", func(d *device, look func()) {
			d.repo("mono")
			d.mv("all", "mono/all")
			d.mv("web", "all")
			look()
		}, []string{"all <- web", "mono/all <- all"}, map[string]string{"mono": "", "mono/all/one": "all/one", "mono/all/two": "all/two", "all": "web", "app": "app"}},
		{"a folder without git", func(d *device, look func()) {
			d.repo("mono")
			d.mv("notes", "mono/notes")
			look()
			d.mv("web", "notes")
		}, []string{"mono/notes <- notes", "notes <- web"}, map[string]string{"mono": "", "notes": "web", "app": "app", "all/one": "all/one", "all/two": "all/two"}},
		{"to the place of a new one that never went up", func(d *device, look func()) {
			d.repo("fresh")
			look()
			d.remove("fresh")
			d.mv("app", "fresh")
			d.mv("web", "app")
		}, []string{"app <- web", "fresh <- app"}, map[string]string{"fresh": "app", "app": "web", "all/one": "all/one", "all/two": "all/two"}},
		{"and out of it again", func(d *device, look func()) {
			d.repo("mono")
			d.mv("app", "mono/app")
			d.mv("web", "app")
			look()
			d.mv("mono/app", "last")
			look()
			d.repo("mono/app")
		}, []string{"app <- web", "last <- app"}, map[string]string{"mono": "", "mono/app": "", "last": "app", "app": "web", "all/one": "all/one", "all/two": "all/two"}},
	}
	for _, tc := range cases {
		for _, again := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, restarts %v", tc.name, again), func(t *testing.T) {
				d := newCluster(t).device("Mac", contract.DeviceLaptop)
				h := newHub(d)
				for _, p := range []string{"app", "web", "all/one", "all/two"} {
					d.repo(p)
				}
				d.write("notes/today.md", "a folder without git")
				d.flush()
				first := h.ids()
				h.reset()
				d.away(true)
				look := func() {
					t.Helper()
					if _, err := d.s.Flush(testCtx(t), testNS); err == nil {
						t.Fatal("the flush went through without the router")
					}
					if again {
						d.restart()
					}
				}
				tc.steps(d, look)
				look()
				d.away(false)
				d.flush()
				h.want(t, first, tc.moves, tc.now)
			})
		}
	}
}

// The entry at the new place changes between the scan and the commit: the move is sent again over the new version.
func TestMovedOntoAChangedEntry(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	d.repo("app")
	d.repo("app-new")
	d.flush()
	first := h.ids()
	h.reset()
	d.mv("app", "app-old")
	d.mv("app-new", "app")
	var once gosync.Once
	d.st.onCommit = func(contract.CommitRequest) error {
		once.Do(func() {
			c.commitAs("dev_pc", "PC", contract.Mkdir("app", contract.BaseVersion(c.mustEntry("app").Version), 1))
		})
		return nil
	}
	d.flush()
	h.want(t, first, []string{"app <- app-new", "app-old <- app"}, map[string]string{"app": "app-new", "app-old": "app"})
}

// A big folder that holds most files of the space is renamed long after its upload. It takes more than one commit, and
// the router's guard counts its deletes as the moves they are, since the puts came before them.
func TestMovedBigFolderIsNoMassDelete(t *testing.T) {
	c := newCluster(t)
	var later atomic.Int64
	c.base = fakes.NewStorage("dev_seed", "Seed", func() time.Time { return time.Now().Add(time.Duration(later.Load())) })
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	d.repo("big")
	d.many("big", 1000)
	for i := range 100 {
		d.write(fmt.Sprintf("big/f%d.txt", i), fmt.Sprintf("file %d", i))
	}
	d.flush()
	first := h.ids()
	h.reset()
	later.Store(int64(2 * contract.MassDeleteWindowMs * time.Millisecond))
	d.mv("big", "huge")
	d.flush()
	if g := c.base.Guards(); len(g) > 0 {
		t.Errorf("held for the owner: %+v", g)
	}
	h.want(t, first, []string{"huge <- big"}, map[string]string{"huge": "big"})
	c.noEntry("big")
}

// The content of its files alone can be too much for one commit (commitContentMaxBytes): what names the move goes ahead of
// them then too, in a commit of its own, and the deletes at the old place come last.
func TestMovedWithMoreContentThanACommitHolds(t *testing.T) {
	file := func(p string, size int64) change {
		return change{path: p, op: contract.OpPut, kind: contract.EntryFile, digest: Digest{Size: size}}
	}
	list := []change{
		{path: "new", op: contract.OpMkdir, movedFrom: origin{"old", 1}, turn: turnFirst},
		{path: "new/.git", op: contract.OpMkdir, turn: turnGit},
		file("new/a.mov", contract.CommitContentMaxBytes), file("new/b.mov", 1),
		{path: "old", op: contract.OpDelete, recursive: true, turn: turnLast},
	}
	var got []string
	for _, batch := range splitBatches(list) {
		var paths []string
		for _, c := range batch {
			paths = append(paths, c.path)
		}
		got = append(got, strings.Join(paths, " "))
	}
	if want := []string{"new new/.git", "new/a.mov", "new/b.mov old"}; !slices.Equal(got, want) {
		t.Errorf("commits %q, want %q", got, want)
	}
}

// A handoff sends the session's folder first; folders that moved go ahead of it, all in one commit.
func TestMovedGoesAheadOfTheSessionsFolder(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	h := newHub(d)
	for _, p := range []string{"app", "app-new", "other"} {
		d.repo(p)
	}
	d.write("notes", "a file")
	d.flush()
	first := h.ids()
	h.reset()
	d.mv("app", "app-old")
	d.mv("app-new", "app")
	d.remove("notes")
	d.mv("other", "notes")
	d.write("app/today.txt", "x")
	n := len(d.st.requests())
	if _, err := d.s.Flush(testCtx(t), testNS, "app"); err != nil {
		t.Fatal(err)
	}
	h.want(t, first, []string{"app <- app-new", "app-old <- app", "notes <- other"},
		map[string]string{"app": "app-new", "app-old": "app", "notes": "other"})
	reqs := d.st.requests()[n:]
	if at, last := commitIndexOf(reqs, "app/today.txt"), commitIndexOf(reqs, "app-old/README.md"); at < 0 || at >= last {
		t.Errorf("the session's folder is in commit %d, the others start at %d", at, last)
	}
}

// What names a folder: its inode together with a file that is still the one seen in it.
func TestMovedIsKnownByAFile(t *testing.T) {
	type tree = map[string]localStat
	dir := func(ino uint64) localStat { return localStat{Kind: kindDir, Ino: ino} }
	file := func(ino uint64, mtime int64) localStat {
		return localStat{Kind: kindFile, Ino: ino, Size: 5, MtimeNs: mtime}
	}
	object := "/.git/objects/ab/" + strings.Repeat("c", 38)
	cases := []struct {
		name     string
		was, now tree
		want     string
	}{
		{"the same file", tree{"app": dir(10), "app/a": file(11, 1)}, tree{"new": dir(10), "new/a": file(11, 1)}, "app"},
		{"a deleted folder's inodes used again", tree{"app": dir(10), "app/a": file(11, 1)}, tree{"new": dir(10), "new/a": file(11, 2)}, ""},
		{"and a clone that shares the objects", tree{"app": dir(10), "app/.git": dir(12), "app" + object: file(13, 1)},
			tree{"new": dir(10), "new/.git": dir(12), "new" + object: file(13, 1)}, ""},
		{"a copy that shares the files", tree{"app": dir(10), "app/a": file(11, 1)}, tree{"new": dir(20), "new/a": file(11, 1)}, ""},
		{"no file in it", tree{"app": dir(10)}, tree{"new": dir(10)}, ""},
	}
	for _, tc := range cases {
		e, out := &engine{recs: map[string]*record{}}, newScanOut(true)
		for p, st := range tc.was {
			e.recs[p] = &record{Kind: entryKindOf(st.Kind), Version: 1, Local: st}
		}
		for p, st := range tc.now {
			out.items[p] = &localItem{path: p, name: p, st: st}
		}
		if e.findMoved(out); out.moved["new"].path != tc.want || len(out.unclear) > 0 {
			t.Errorf("%s: moved %v, unclear %v, want new from %q", tc.name, out.moved, out.unclear, tc.want)
		}
	}
}

// A folder that stays while the one around it is another keeps its own path, and a file says here, too, that it is the same
// one: a clone in the place of a deleted folder can get the inodes of the folders that were in that one.
func TestStayedIsKnownByAFile(t *testing.T) {
	type tree = map[string]localStat
	dir := func(ino uint64) localStat { return localStat{Kind: kindDir, Ino: ino} }
	file := func(ino uint64, mtime int64) localStat {
		return localStat{Kind: kindFile, Ino: ino, Size: 5, MtimeNs: mtime}
	}
	object := "/.git/objects/ab/" + strings.Repeat("c", 38)
	was := tree{"app": dir(10), "app/a": file(11, 1), "app/.git": dir(15), "app/lib": dir(12), "app/lib/src": dir(13), "app/lib/src/b": file(14, 1),
		"app/lib/.git": dir(17), "app/lib/.git/HEAD": file(18, 1), "app/lib" + object: file(16, 1), "new": dir(30), "new/c": file(31, 1)}
	cases := []struct {
		name string
		now  tree
		want map[string]string
	}{
		{"it stays, and another folder comes around it", tree{"app": dir(30), "app/c": file(31, 1), "app/lib": dir(12), "app/lib/src": dir(13),
			"app/lib/src/b": file(14, 1)}, map[string]string{"app": "new", "app/lib": "app/lib"}},
		{"it stays, and its git says so", tree{"app": dir(30), "app/c": file(31, 1), "app/lib": dir(12), "app/lib/.git": dir(17), "app/lib/.git/HEAD": file(18, 1)},
			map[string]string{"app": "new", "app/lib": "app/lib"}},
		{"cloned at its place, with the inodes of the folders in it", tree{"app": dir(15), "app/a": file(21, 2), "app/.git": dir(20), "app/lib": dir(12),
			"app/lib/src": dir(13), "app/lib/src/b": file(14, 2), "new": dir(30), "new/c": file(31, 1)}, map[string]string{}},
		{"and with an object of git that it shares", tree{"app": dir(15), "app/a": file(21, 2), "app/lib": dir(12), "app/lib/.git": dir(17),
			"app/lib/.git/HEAD": file(18, 2), "app/lib" + object: file(16, 1), "new": dir(30), "new/c": file(31, 1)}, map[string]string{}},
	}
	for _, tc := range cases {
		e, out := &engine{recs: map[string]*record{}}, newScanOut(true)
		for p, st := range was {
			e.recs[p] = &record{Kind: entryKindOf(st.Kind), Version: 1, Local: st}
		}
		for p, st := range tc.now {
			out.items[p] = &localItem{path: p, name: p, st: st}
		}
		e.findMoved(out)
		got := map[string]string{}
		for p, from := range out.moved {
			got[p] = from.path
		}
		if !maps.Equal(got, tc.want) {
			t.Errorf("%s: moved %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Folders are renamed, moved, swapped, replaced, deleted, taken out of the space and brought back at random while the
// engine syncs them; now and then the router is away and the engine starts again meanwhile. A repository keeps its id for
// good, wherever it goes in the space.
func TestMovedRandom(t *testing.T) {
	seed, bursts := time.Now().UnixNano(), 40
	if s := os.Getenv("LUNAFOLD_SYNC_TEST_SEED"); s != "" { // "<seed> <bursts>": one long run, or a failed one again
		if _, err := fmt.Sscan(s, &seed, &bursts); err != nil {
			t.Fatal(err)
		}
	}
	r := rand.New(rand.NewSource(seed))
	c := newCluster(t)
	var clock atomic.Int64 // each burst is alone in the guard's window, and small beside the ballast
	c.base = fakes.NewStorage("dev_seed", "Seed", func() time.Time { return time.Now().Add(time.Duration(clock.Load())) })
	ballast := map[string]string{}
	for i := range 400 {
		ballast[fmt.Sprintf("src/f%d", i)] = "x"
	}
	d := c.device("Mac", contract.DeviceLaptop, withWatcher(50*time.Millisecond), withFiles(ballast), func(c *deviceConfig) {
		c.settings.MassDeleteMinFiles = 1 << 30
	})
	h := newHub(d)
	ids, number, checked := map[string]int{}, 0, 0
	folders := func() []string {
		var list []string
		_ = filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
			if err == nil && e.IsDir() && p != d.root {
				if e.Name() == ".git" || e.Name() == "src" {
					return filepath.SkipDir
				}
				list = append(list, filepath.ToSlash(p[len(d.root)+1:]))
			}
			return nil
		})
		return list
	}
	place := func(fs []string) string {
		p := string(rune('a' + r.Intn(5)))
		if len(fs) > 0 && r.Intn(3) == 0 {
			if q := fs[r.Intn(len(fs))]; strings.Count(q, "/") < 2 {
				return q + "/" + p
			}
		}
		return p
	}
	outside := filepath.Join(t.TempDir(), "outside")
	var log []string
	for burst := range bursts {
		clock.Add(int64(2 * contract.MassDeleteWindowMs * time.Millisecond))
		log = append(log[max(len(log)-40, 0):], fmt.Sprintf("burst %d", burst))
		mv := func(a, b string) {
			if os.Rename(d.abs(a), d.abs(b)) == nil {
				log = append(log, "mv "+a+" "+b)
			}
		}
		make := func(p string) {
			number++
			log = append(log, fmt.Sprintf("new %s (%d)", p, number))
			d.write(p+"/.id", strconv.Itoa(number))
			if r.Intn(4) > 0 {
				d.repo(p)
			}
		}
		away := r.Intn(3) == 0
		if d.away(away); away {
			log = append(log, "the router is away")
		}
		for range 1 + r.Intn(5) {
			fs := folders()
			var a, b string
			if len(fs) > 0 {
				a, b = fs[r.Intn(len(fs))], fs[r.Intn(len(fs))]
			}
			apart := !isUnder(a, b) && !isUnder(b, a)
			switch op, p := r.Intn(10), place(fs); {
			case op < 2 || len(fs) < 2:
				if !d.exists(p) {
					make(p)
				}
			case op < 5:
				if !d.exists(p) {
					mv(a, p)
				}
			case op == 5 && apart: // swap, or a new version takes the place
				t := fmt.Sprintf("t%d", burst)
				mv(a, t)
				mv(b, a)
				if r.Intn(2) == 0 {
					mv(t, b)
				}
			case op == 6:
				d.remove(a)
				log = append(log, "rm "+a)
			case op == 7 && apart: // one takes the place of another, which is deleted
				d.remove(b)
				log = append(log, "rm "+b)
				mv(a, b)
			case op == 8: // out of the space, where it may lose its id, and maybe another one in its place
				for _, q := range fs {
					if n, _ := d.read(q + "/.id"); isUnder(q, a) {
						delete(ids, n)
					}
				}
				if _, err := os.Lstat(outside); err != nil && os.Rename(d.abs(a), outside) == nil {
					if log = append(log, "mv "+a+" outside"); r.Intn(2) == 0 {
						make(a)
					}
				}
			case op == 9: // and back
				if !d.exists(p) && os.Rename(outside, d.abs(p)) == nil {
					log = append(log, "mv outside "+p)
				}
			}
			if away && r.Intn(6) == 0 {
				time.Sleep(150 * time.Millisecond) // it looks, and does not get through
				d.restart()
				log = append(log, "restart")
			}
			switch r.Intn(4) {
			case 0: // the engine looks in between
				time.Sleep(time.Duration(r.Intn(120)) * time.Millisecond)
				log = append(log, "wait")
			case 1: // the next one comes just when it looks
				time.Sleep(48*time.Millisecond + time.Duration(r.Intn(12000))*time.Microsecond)
				log = append(log, "wait for the look")
			}
		}
		if r.Intn(8) == 0 {
			d.restart()
			log = append(log, "restart")
		}
		d.away(false)
		if _, err := d.s.Flush(testCtx(t), testNS); err != nil {
			t.Fatalf("seed %d, burst %d: %v\n%s", seed, burst, err, strings.Join(log, "\n"))
		}
		at := h.ids()
		for _, p := range folders() {
			if n, ok := d.read(p + "/.id"); ok && d.exists(p+"/.git") {
				checked++
				if at[p] == 0 || ids[n] != 0 && ids[n] != at[p] {
					t.Fatalf("seed %d, burst %d: folder %s, now at %s, was project %d and is %d\n%s\nnamed: %q",
						seed, burst, n, p, ids[n], at[p], strings.Join(log, "\n"), h.reset())
				}
				ids[n] = at[p]
			}
		}
		h.reset()
	}
	t.Logf("%d bursts, %d ids checked", bursts, checked)
}
