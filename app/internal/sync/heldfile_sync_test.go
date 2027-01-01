package sync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What another program on a Windows PC keeps to itself for a while (D-424), on every system: a file that
// cannot be read is not an empty one, and a delete that cannot be carried out is not forgotten.

// heldEntries are entries that another program keeps to itself.
type heldEntries struct {
	mu     gosync.Mutex
	open   map[string]*heldReads // by path
	remove map[string]bool       // by name: neither removed, nor replaced or moved
	tries  map[string]int        // how often one of those was tried, by name
}

// heldReads: of the reads from now on, those numbered from to to fail.
type heldReads struct{ n, from, to int }

// always is the last read that fails when a program does not let go.
const always = 1 << 30

// holdEntries gives the entries that every device of the test finds held.
func holdEntries(t *testing.T) *heldEntries {
	h := &heldEntries{open: map[string]*heldReads{}, remove: map[string]bool{}, tries: map[string]int{}}
	oldOpen, oldRemove, oldReplace, oldMove := openEntry, removeEntry, replaceEntry, moveEntry
	held := func(name string) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.remove[name] {
			h.tries[name]++
		}
		return h.remove[name]
	}
	openEntry = func(d dirHandle, name, rel string) (*os.File, localStat, error) {
		h.mu.Lock()
		r := h.open[rel]
		kept := false
		if r != nil {
			r.n++
			kept = r.from <= r.n && r.n <= r.to
		}
		h.mu.Unlock()
		if kept {
			return nil, localStat{}, &os.PathError{Op: "open", Path: rel, Err: errInUse}
		}
		return oldOpen(d, name, rel)
	}
	removeEntry = func(d dirHandle, name string, dir bool) error {
		if held(name) {
			return errInUse
		}
		return oldRemove(d, name, dir)
	}
	replaceEntry = func(d dirHandle, from, to string) error {
		if held(to) {
			return errInUse
		}
		return oldReplace(d, from, to)
	}
	moveEntry = func(fd dirHandle, from string, td dirHandle, to string) error {
		if held(from) {
			return errInUse
		}
		return oldMove(fd, from, td, to)
	}
	t.Cleanup(func() { openEntry, removeEntry, replaceEntry, moveEntry = oldOpen, oldRemove, oldReplace, oldMove })
	return h
}

// keep has a program keep the files at paths from being read: the reads from to to, counted from now.
func (h *heldEntries) keep(from, to int, paths ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range paths {
		h.open[p] = &heldReads{from: from, to: to}
	}
}

// reads is how often the file at path p was opened since keep.
func (h *heldEntries) reads(p string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.open[p].n
}

// tried is how often the entry name was to be removed, replaced or moved while it was held.
func (h *heldEntries) tried(name string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tries[name]
}

// stay has a program keep the entries with names from being removed, replaced and moved.
func (h *heldEntries) stay(names ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, n := range names {
		h.remove[n] = true
	}
}

// free lets go of everything.
func (h *heldEntries) free() {
	h.mu.Lock()
	defer h.mu.Unlock()
	clear(h.open)
	clear(h.remove)
}

// An ignore file that cannot be read now still says what it said: what it names stays on the PC, and the
// rest syncs on.
func TestWindowsDiskKeepsTheRulesOfAHeldIgnoreFile(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{".gitignore": "keys.txt\n", "keys.txt": "k", "a.txt": "a",
		"web/.gitignore": "private/\n", "web/private/customers.csv": "c", "web/b.txt": "b", "repo/.git/info/exclude": "local.txt\n", "repo/local.txt": "l"}))
	want := []string{".gitignore", "a.txt", "repo", "repo/.git", "repo/.git/info", "repo/.git/info/exclude", "web", "web/.gitignore", "web/b.txt"}
	if got := r.c.remotePaths(""); !slices.Equal(got, want) {
		t.Fatalf("remote paths %q", got)
	}
	r.pause()
	h.keep(1, always, ".gitignore", "web/.gitignore", "repo/.git/info/exclude")
	r.edit("a.txt", "a, edited")
	r.edit("web/b.txt", "b, edited")
	r.edit("web/private/more.csv", "m")
	r.edit("repo/local.txt", "l, edited")
	r.advance(time.Second, 100*time.Millisecond)
	r.d.rescan()
	if got := r.c.remotePaths(""); !slices.Equal(got, want) {
		t.Fatalf("remote paths %q, want %q", got, want)
	}
	if a, b := r.c.remoteContent("a.txt"), r.c.remoteContent("web/b.txt"); a != "a, edited" || b != "b, edited" {
		t.Fatalf("a.txt is %q and web/b.txt %q", a, b)
	}
}

// Its owner names one more file in it, and the program that keeps it still does: the new rule is not known
// yet, so the folder waits, and nothing in it counts as deleted. Then it goes on by itself.
func TestWindowsDiskWaitsForAHeldIgnoreFileThatChanged(t *testing.T) {
	for _, dir := range []string{"", "web/"} {
		t.Run("in "+dir, func(t *testing.T) {
			h := holdEntries(t)
			r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{dir + ".gitignore": "x\n", dir + "deep/b.txt": "b",
				dir + "gone.txt": "g", "other/o.txt": "o"}))
			before := r.c.remotePaths("")
			h.keep(1, always, dir+".gitignore")
			r.d.write(dir+".gitignore", "x\nsecret.txt\n")
			r.d.write(dir+"deep/secret.txt", "s")
			r.d.write(dir+"deep/b.txt", "b, edited")
			r.d.remove(dir + "gone.txt")
			r.d.write("other/o.txt", "o, edited")
			waits := func(when string) {
				t.Helper()
				if got := r.c.remotePaths(""); !slices.Equal(got, before) || r.c.remoteContent(dir+"deep/b.txt") != "b" {
					t.Fatalf("%s: remote paths %q, want %q; b.txt is %q", when, got, before, r.c.remoteContent(dir+"deep/b.txt"))
				}
			}
			r.e.notify([]string{dir + ".gitignore", dir + "deep/secret.txt", dir + "gone.txt", "other/o.txt"}, false)
			r.advance(time.Second, 100*time.Millisecond)
			waits("after the watcher's scan")
			r.d.rescan()
			r.advance(10*time.Second, 500*time.Millisecond)
			waits("after a full scan")
			if got, want := r.c.remoteContent("other/o.txt"), map[bool]string{true: "o", false: "o, edited"}[dir == ""]; got != want {
				t.Fatalf("other/o.txt is %q, want %q", got, want)
			}
			if got := r.d.s.PendingPaths(testNS); !slices.Equal(got, []string{dir + ".gitignore"}) {
				t.Fatalf("pending %q", got)
			}
			h.free()
			r.until("the folder to go on", 500*time.Millisecond, time.Minute, func() bool {
				return r.committed(dir+"deep/b.txt") && r.c.remoteContent(dir+"deep/b.txt") == "b, edited" && !r.committed(dir+"gone.txt")
			})
			r.c.noEntry(dir + "deep/secret.txt")
			if got := r.d.s.PendingPaths(testNS); len(got) != 0 {
				t.Fatalf("pending %q", got)
			}
		})
	}
}

// A folder that cannot be looked into now is not one without ignore files. Its rules are looked up once those
// of another folder are not known.
func TestWindowsDiskAsksForTheRulesOfAFolderItCannotLookInto(t *testing.T) {
	var broken atomic.Bool
	old := statEntry
	statEntry = func(d dirHandle, name string) (localStat, error) {
		if broken.Load() && name == ".gitignore" {
			return localStat{}, errors.New("the process cannot access the folder")
		}
		return old(d, name)
	}
	t.Cleanup(func() { statEntry = old })
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"other/.gitignore": "x\n", "web/.gitignore": "private/\n",
		"web/private/customers.csv": "c", "web/b.txt": "b"}))
	before := r.c.remotePaths("")
	h.keep(1, always, "other/.gitignore")
	broken.Store(true)
	r.d.write("other/.gitignore", "x\ny\n")
	r.d.write("web/private/more.csv", "m")
	r.e.notify([]string{"other/.gitignore", "web/private/more.csv"}, false)
	r.advance(time.Second, 100*time.Millisecond)
	if got := r.c.remotePaths(""); !slices.Equal(got, before) {
		t.Fatalf("remote paths %q, want %q", got, before)
	}
}

// After a restart the PC has read no ignore file yet. One that it cannot read holds its folder back: what
// was edited or deleted there meanwhile goes up once it can, as if nothing had been in the way.
func TestWindowsDiskWaitsForAnIgnoreFileItNeverRead(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"web/.gitignore": "keys.txt\n", "web/keys.txt": "k",
		"web/deep/b.txt": "b", "web/gone.txt": "g", "other.txt": "o"}))
	before := r.c.remotePaths("")
	r.d.stop()
	h.keep(1, always, "web/.gitignore")
	r.d.write("web/deep/b.txt", "b, edited")
	r.d.remove("web/gone.txt")
	r.d.write("other.txt", "o, edited")
	r.d.start()
	r.e = r.d.s.engine(testNS)
	if got := r.c.remotePaths(""); !slices.Equal(got, before) || r.c.remoteContent("other.txt") != "o, edited" || r.c.remoteContent("web/deep/b.txt") != "b" {
		t.Fatalf("remote paths %q, want %q", got, before)
	}
	h.free()
	r.until("the folder to go on", 500*time.Millisecond, time.Minute, func() bool { return r.c.remoteContent("web/deep/b.txt") == "b, edited" })
	r.until("the delete", 500*time.Millisecond, time.Minute, func() bool { return !r.committed("web/gone.txt") })
	r.c.noEntry("web/keys.txt")
	if got := r.d.conflictCopies("web/deep", "b.txt"); len(got) != 0 {
		t.Fatalf("conflict copies %q", got)
	}
}

// A server changes an ignore file that the PC cannot read now. The PC's own copy, which goes on to govern its
// uploads, cannot be made yet, so the change waits: a copy that says "no rules" would last until the review.
func TestWindowsDiskKeepsItsOwnRulesOfAHeldIgnoreFile(t *testing.T) {
	for _, op := range []string{"changes", "deletes"} {
		t.Run("the server "+op+" it", func(t *testing.T) {
			h := holdEntries(t)
			r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{".gitignore": "keys.txt\n", "keys.txt": "k", "a.txt": "a"}))
			h.keep(1, always, ".gitignore")
			base := contract.BaseVersion(r.c.mustEntry(".gitignore").Version)
			change := r.c.fileChange(".gitignore", "nothing\n", base)
			if op == "deletes" {
				change = contract.Delete(".gitignore", base, false)
			}
			r.c.mu.Lock()
			r.c.kinds["dev_vm"] = contract.DeviceMachine
			r.c.mu.Unlock()
			seq := r.c.commitAs("dev_vm", "VM", change).Seq
			r.d.apply()
			r.d.mustRead(".gitignore", "keys.txt\n")
			if applied := r.d.s.AppliedSeq(testNS); applied >= seq {
				t.Fatalf("applied %d: the change at %d waits", applied, seq)
			}
			h.free()
			r.until("the change", 500*time.Millisecond, time.Minute, func() bool { return r.d.s.AppliedSeq(testNS) >= seq })
			if got, ok := r.d.read(".gitignore"); ok != (op == "changes") || ok && got != "nothing\n" {
				t.Fatalf(".gitignore is %q (exists %v)", got, ok)
			}
			r.d.restart()
			r.d.write("keys.txt", "k, edited")
			r.d.rescan()
			r.c.noEntry("keys.txt")
		})
	}
}

// Whether a Claude settings file holds a key is not known while it cannot be read, so it waits. An
// .mcp.json syncs either way, once this device could tell its owner what is in it.
func TestWindowsDiskHoldsBackWhatItCannotCheckForSecrets(t *testing.T) {
	const settings, mcp = ".claude/settings.json", ".mcp.json"
	h := holdEntries(t)
	h.keep(2, 2, settings, mcp) // the hash reads the file, the check cannot, and the upload could
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"a.txt": "a",
		settings: `{"env": {"ANTHROPIC_API_KEY": "not a real one"}}`, mcp: `{"env": {"API_TOKEN": "not a real one"}}`}))
	r.c.mustEntry("a.txt")
	r.c.noEntry(settings)
	r.d.rescan()
	r.c.mustEntry(mcp)
	if s, p := r.d.warnings(contract.WarnSettingsContainsSecret), r.d.warnings(contract.WarnProjectFileSecret); len(s) != 1 || len(p) != 1 {
		t.Fatalf("warnings %+v and %+v", s, p)
	}
	r.c.noEntry(settings)

	// What waited for the check goes up by itself.
	h.keep(2, 2, mcp)
	r.edit(mcp, `{}`)
	r.advance(time.Second, 100*time.Millisecond)
	if got := r.c.remoteContent(mcp); got == `{}` {
		t.Fatal("it went up unchecked")
	}
	r.until("the file that may sync", 500*time.Millisecond, time.Minute, func() bool { return r.c.remoteContent(mcp) == `{}` })
	if p := r.d.warnings(contract.WarnProjectFileSecret); len(p) != 0 {
		t.Fatalf("warnings %+v", p)
	}

	// The same doubt keeps it from becoming a conflict copy, which would go up under its new name.
	r.c.mu.Lock()
	r.c.kinds["dev_mac"] = contract.DeviceLaptop
	r.c.mu.Unlock()
	h.keep(1, always, settings)
	r.c.commitAs("dev_mac", "Mac", r.c.fileChange(settings, "{}", contract.BaseAbsent()))
	r.d.apply()
	if got := r.d.refusals(); !slices.Equal(got, []string{settings + " kept_local"}) {
		t.Fatalf("warnings %q", got)
	}
	h.free()
	r.d.flush()
	if got := r.c.remotePaths(".claude"); !slices.Equal(got, []string{".claude", settings}) {
		t.Fatalf("remote paths %q", got)
	}
	if got, _ := r.d.read(settings); !strings.Contains(got, "ANTHROPIC_API_KEY") {
		t.Fatalf("the PC's file is %q", got)
	}
}

// A folder that a program has as its current one cannot be removed, nor can a folder while a file in it
// waits. The remote delete waits with them; a folder that was forgotten would come back on every device.
func TestWindowsDiskWaitsWithAFolderInUse(t *testing.T) {
	for _, held := range []string{"build", "out.js", "desktop.ini"} {
		t.Run(held, func(t *testing.T) {
			h := holdEntries(t)
			r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"web/build/out.js": "o", "web/build/desktop.ini": "d", "a.txt": "a"}))
			h.stay(held)
			seq := r.c.commitAs("dev_mac", "Mac", contract.Delete("web", contract.BaseVersion(r.c.mustEntry("web").Version), true)).Seq
			r.d.apply()
			r.advance(10*time.Second, 500*time.Millisecond)
			r.d.rescan()
			if got := r.c.remotePaths(""); !slices.Equal(got, []string{"a.txt"}) {
				t.Fatalf("remote paths %q: the folder came back", got)
			}
			if !r.d.exists("web/build") || r.d.s.AppliedSeq(testNS) >= seq {
				t.Fatalf("applied %d with web/build on the disk %v; the delete at %d waits", r.d.s.AppliedSeq(testNS), r.d.exists("web/build"), seq)
			}
			h.free()
			r.until("the folder to go", 500*time.Millisecond, time.Minute, func() bool { return !r.d.exists("web") && r.d.s.AppliedSeq(testNS) >= seq })
			r.d.rescan()
			if got := r.c.remotePaths(""); !slices.Equal(got, []string{"a.txt"}) {
				t.Fatalf("remote paths %q", got)
			}
		})
	}
	// What stays in the folder for good still keeps it, on this disk only as on every system: that is not waited for.
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"web/a.txt": "a", "web/node_modules/m.js": "ignored"}))
	seq := r.c.commitAs("dev_mac", "Mac", contract.Delete("web", contract.BaseVersion(r.c.mustEntry("web").Version), true)).Seq
	r.d.apply()
	r.d.rescan()
	if got := r.c.remotePaths(""); len(got) != 0 || !r.d.exists("web/node_modules/m.js") || r.d.s.AppliedSeq(testNS) < seq {
		t.Fatalf("remote paths %q, web/node_modules/m.js here %v, applied %d of %d", got, r.d.exists("web/node_modules/m.js"), r.d.s.AppliedSeq(testNS), seq)
	}
}

// The PC and the Mac both moved a branch, and the Mac's git has the say. The PC's commit is kept as a
// conflict branch, which waits while the ref cannot be read: else nothing would name that commit any more.
func TestWindowsDiskKeepsALosingRefItCannotRead(t *testing.T) {
	const ref = ".git/refs/heads/main"
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk())
	r.d.gitRepo(objectID("x"))
	r.d.flush()
	r.c.mu.Lock()
	r.c.gitAuth = "dev_mac"
	r.c.mu.Unlock()
	macs, pcs := objectID("the Mac's work"), objectID("the PC's work")
	r.c.commitAs("dev_mac", "Mac", r.c.fileChange(objectPath(macs), "an object", contract.BaseAbsent()),
		r.c.fileChange(ref, macs+"\n", contract.BaseVersion(r.c.mustEntry(ref).Version)))
	r.d.writeObject(pcs)
	r.d.st.mu.Lock()
	r.d.st.onCommit = func(req contract.CommitRequest) error {
		if slices.Contains(requestPaths(req), ref) {
			h.keep(1, always, ref)
		}
		return nil
	}
	r.d.st.mu.Unlock()
	r.edit(ref, pcs+"\n")
	kept := ".git/" + keptRef("refs/heads/main", "Alpha", pcs, keptDigits, time.Time{})
	branch := func() string {
		if slices.Contains(r.c.remotePaths(".git/refs/heads"), kept) {
			return kept
		}
		return ""
	}
	r.advance(10*time.Second, 500*time.Millisecond)
	if got, _ := r.d.read(ref); got != pcs+"\n" || branch() != "" {
		t.Fatalf("the PC's ref is %q, its conflict branch %q", got, branch())
	}
	r.d.st.mu.Lock()
	r.d.st.onCommit = nil
	r.d.st.mu.Unlock()
	h.free()
	r.until("the conflict branch", 500*time.Millisecond, time.Minute, func() bool { return branch() != "" })
	if got := r.c.remoteContent(branch()); got != pcs+"\n" {
		t.Fatalf("the conflict branch names %q", got)
	}
	r.until("the Mac's ref", 500*time.Millisecond, time.Minute, func() bool { got, _ := r.d.read(ref); return got == macs+"\n" })
}

// Files that another program takes for itself between their hash and their upload stay behind, however many
// they are, and the rest goes up in the same round: a computer that goes to sleep has only the one.
func TestWindowsDiskFlushesPastBusyFiles(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk())
	var busy []string
	for i := range 6 {
		p := fmt.Sprintf("obj/%d.o", i)
		r.d.write(p, "object "+p)
		busy = append(busy, p)
	}
	r.d.write("src/main.go", "package main\n")
	h.keep(2, always, busy...) // the hash can still read them
	r.d.flush()
	r.c.mustEntry("src/main.go")
	for _, p := range busy {
		r.c.noEntry(p)
	}
	h.free()
	r.until("the others", 500*time.Millisecond, time.Minute, func() bool { return r.committed("obj/5.o") })
}

// A session leaves the PC while a program keeps a changed file and a new one from being read, at the first look or once
// they are to be sent. Both flushes go through and bring up the rest. The two are named as files whose latest bytes are
// only here, the space is not idle, and they are looked at a few times, not over and over. Free, they go up by themselves
// (state.md §4.1, D-424).
func TestWindowsDiskNamesAHeldFileAsUnsent(t *testing.T) {
	for from := range 2 {
		h := holdEntries(t)
		r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"report.docx": "one", "notes.md": "one"}))
		held := []string{"new.docx", "report.docx"}
		h.keep(from+1, always, held...)
		r.edit("report.docx", "two, by an editor")
		r.edit("new.docx", "by an editor, too")
		r.edit("notes.md", "two")
		r.d.flush()
		check := func(when string, unsent []string, state contract.SyncState, up int64) {
			t.Helper()
			if got := r.d.s.UnsentPaths(testNS); !slices.Equal(got, unsent) {
				t.Fatalf("read %d fails, %s: unsent %q, want %q", from+1, when, got, unsent)
			}
			if got := r.d.s.PendingPaths(testNS); !slices.Equal(got, unsent) {
				t.Fatalf("read %d fails, %s: pending %q, want %q", from+1, when, got, unsent)
			}
			if st := r.d.report(); st.State != state || st.PendingUploads != up {
				t.Fatalf("read %d fails, %s: status %s, %d up", from+1, when, st.State, st.PendingUploads)
			}
		}
		check("after the flush", held, contract.SyncSyncing, 2)
		if got := r.c.remoteContent("notes.md"); got != "two" {
			t.Fatalf("the file beside it is %q", got)
		}
		r.d.write("notes.md", "three")
		if _, err := r.d.s.FlushRest(r.ctx, testNS); err != nil {
			t.Fatalf("read %d fails: the second flush: %v", from+1, err)
		}
		check("after the second flush", held, contract.SyncSyncing, 2)
		if got := r.c.remoteContent("notes.md"); got != "three" {
			t.Fatalf("the file beside it is %q", got)
		}
		n := h.reads("report.docx")
		r.advance(4*time.Minute, time.Second)
		if n > 5 || h.reads("report.docx")-n > 9 {
			t.Fatalf("read %d fails: %d reads in the flushes, %d in four minutes", from+1, n, h.reads("report.docx")-n)
		}
		h.free()
		r.until("both files", time.Second, 10*time.Minute, func() bool {
			return r.committed("new.docx") && r.c.remoteContent("report.docx") == "two, by an editor"
		})
		r.settle()
		check("at the end", nil, contract.SyncIdle, 0)
		r.d.stop()
	}
}

// A changed file, a new one and an ignore file that a program keeps to itself for longer than a save takes: each is named with its reason,
// and none of them once the program let go (state.md §8.1).
func TestWindowsDiskNamesWhatCannotGoUp(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"report.docx": "one", "web/.gitignore": "x\n", "web/a.txt": "a"}))
	named := func() (out []string) {
		for _, w := range r.d.warnings(contract.WarnInvalidName) {
			out = append(out, fmt.Sprintf("%s %s", w.Details["path"], w.Details["rule"]))
		}
		slices.Sort(out)
		return out
	}
	h.keep(1, always, "report.docx", "new.docx", "web/.gitignore")
	r.edit("report.docx", "two, by an editor")
	r.edit("new.docx", "by an editor, too")
	r.edit("web/.gitignore", "x\ny\n")
	r.edit("web/a.txt", "a, edited")
	r.advance(5*time.Second, 500*time.Millisecond)
	if got := named(); len(got) != 0 {
		t.Fatalf("named at once, while a program may just be saving: %q", got)
	}
	r.advance(2*time.Minute, time.Second)
	if got, want := named(), []string{"new.docx in_use", "report.docx in_use", "web/.gitignore in_use"}; !slices.Equal(got, want) {
		t.Fatalf("named %q, want %q", got, want)
	}
	h.free()
	r.until("all of them", time.Second, 10*time.Minute, func() bool {
		return r.committed("new.docx") && r.c.remoteContent("report.docx") == "two, by an editor" && r.c.remoteContent("web/a.txt") == "a, edited"
	})
	r.settle()
	if got := named(); len(got) != 0 {
		t.Fatalf("still named: %q", got)
	}
}

// A release waits only a moment for the file sync. While that works on something long, as on the slow disk of a busy PC,
// it still names the file that a program holds, and the one that never stood still (handoff.md §2.1).
func TestWindowsDiskNamesAHeldFileWhileTheSyncWorks(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"report.docx": "one", "notes.md": "one"}))
	h.keep(1, always, "report.docx")
	big := strings.Repeat("x", contract.BlobBatchItemMaxBytes+1)
	r.d.onMissingCheck(func() { big += "x"; r.d.write("model.bin", big) })
	r.edit("report.docx", "two, by an editor")
	r.edit("model.bin", big)
	r.edit("notes.md", "two")
	r.d.flush()
	works, over := make(chan struct{}), make(chan struct{})
	r.e.post(func(context.Context) { close(works); <-over })
	<-works
	unsent, pending := r.d.s.UnsentPaths(testNS), r.d.s.PendingPaths(testNS)
	close(over)
	if want := []string{"model.bin", "report.docx"}; !slices.Equal(unsent, want) || !slices.Equal(pending, want) {
		t.Fatalf("unsent %q, pending %q, want %q", unsent, pending, want)
	}
}

// Another device's version of a file could not be written over the one that a program holds: the file here is as it was
// synced, so nothing is missing at the hub, and a handoff names it as old, not as unsent.
func TestWindowsDiskHasSentWhatItCannotReplace(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"data.db": "one"}))
	h.stay("data.db")
	r.c.commitAs("dev_mac", "Mac", r.c.fileChange("data.db", "two", contract.BaseVersion(r.c.mustEntry("data.db").Version)))
	r.d.apply()
	r.until("the warning", 500*time.Millisecond, time.Minute, func() bool { return len(r.d.refusals()) > 0 })
	if unsent, pending := r.d.s.UnsentPaths(testNS), r.d.s.PendingPaths(testNS); len(unsent) != 0 || !slices.Equal(pending, []string{"data.db"}) {
		t.Fatalf("unsent %q, pending %q", unsent, pending)
	}
}

// A program keeps a file from being replaced: the Mac's version is tried five times, each wait twice the one
// before, then reported with its reason and tried once per full rescan. What a handoff names holds it, and it
// arrives once the program lets go.
func TestWindowsDiskReportsAFileInUse(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"data.db": "one", "b.txt": "b"}))
	h.stay("data.db")
	seq := r.c.commitAs("dev_mac", "Mac", r.c.fileChange("data.db", "two", contract.BaseVersion(r.c.mustEntry("data.db").Version))).Seq
	r.d.apply()
	if r.d.s.AppliedSeq(testNS) >= seq || len(r.d.refusals()) != 0 {
		t.Fatalf("applied %d of %d, warnings %q: the first tries are quiet", r.d.s.AppliedSeq(testNS), seq, r.d.refusals())
	}
	r.advance(25*time.Second, 500*time.Millisecond) // tries at 2, 6, 14 and 30 s
	if n := h.tried("data.db"); n != 4 || len(r.d.refusals()) != 0 {
		t.Fatalf("%d tries in 25 s, warnings %q", n, r.d.refusals())
	}
	r.until("the warning", 500*time.Millisecond, 10*time.Second, func() bool {
		return slices.Equal(r.d.refusals(), []string{"data.db in_use"})
	})
	if applied, n := r.d.s.AppliedSeq(testNS), h.tried("data.db"); applied < seq || n != applyTriesMax {
		t.Fatalf("applied %d of %d after %d tries", applied, seq, n)
	}
	if got := r.d.s.PendingPaths(testNS); !slices.Equal(got, []string{"data.db"}) {
		t.Fatalf("pending %q", got)
	}
	r.advance(time.Minute, time.Second)
	if n := h.tried("data.db"); n != applyTriesMax {
		t.Fatalf("%d tries before a full rescan", n)
	}
	r.d.rescan()
	if n := h.tried("data.db"); n != applyTriesMax+1 {
		t.Fatalf("%d tries after a full rescan", n)
	}
	r.d.restart()
	r.e = r.d.s.engine(testNS)
	if got := r.d.refusals(); !slices.Equal(got, []string{"data.db in_use"}) {
		t.Fatalf("warnings %q after a restart", got)
	}
	r.d.mustRead("data.db", "one")
	if got := r.c.remoteContent("data.db"); got != "two" {
		t.Fatalf("the space has %q", got)
	}
	h.free()
	r.d.rescan()
	r.d.mustRead("data.db", "two")
	if got, pending := r.d.refusals(), r.d.s.PendingPaths(testNS); len(got) != 0 || len(pending) != 0 {
		t.Fatalf("warnings %q, pending %q", got, pending)
	}
}

// Both computers changed a file, and the PC's program holds it. Neither version is lost: the PC's becomes a
// conflict copy once the program lets go, and until then the PC does not ask the router over and over.
func TestWindowsDiskKeepsBothVersionsOfAFileInUse(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"data.db": "one"}))
	h.stay("data.db")
	r.c.commitAs("dev_mac", "Mac", r.c.fileChange("data.db", "the Mac's", contract.BaseVersion(r.c.mustEntry("data.db").Version)))
	r.edit("data.db", "the PC's")
	r.advance(5*time.Minute, time.Second)
	r.d.mustRead("data.db", "the PC's")
	if got := r.c.remoteContent("data.db"); got != "the Mac's" {
		t.Fatalf("the space has %q", got)
	}
	if n := len(r.d.st.requests()); n > 4 {
		t.Fatalf("%d commits in five minutes", n)
	}
	if got := r.d.refusals(); !slices.Equal(got, []string{"data.db in_use"}) {
		t.Fatalf("warnings %q", got)
	}
	h.free()
	r.d.rescan()
	r.d.flush()
	r.d.mustRead("data.db", "the Mac's")
	copies := r.d.conflictCopies("", "data.db")
	if len(copies) != 1 || r.c.remoteContent(copies[0]) != "the PC's" {
		t.Fatalf("conflict copies %q", copies)
	}
}

// A file that its program keeps from being read is looked at again after a pause that doubles, not with every
// debounce. A handoff names it, and it goes up once the program lets go. Nothing about it counts as deleted.
func TestWindowsDiskLooksAtAHeldFileLessAndLess(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"data.db": "one", "b.txt": "b"}))
	h.keep(1, always, "data.db")
	r.edit("data.db", "two")
	r.advance(4*time.Minute, time.Second)
	if n := h.reads("data.db"); n < 5 || n > 9 { // at 0, 2, 6, 14, 30, 62, 126 s, and the watcher's own scan
		t.Fatalf("%d reads in four minutes", n)
	}
	if got := r.d.s.PendingPaths(testNS); !slices.Equal(got, []string{"data.db"}) {
		t.Fatalf("pending %q", got)
	}
	if got := r.c.remoteContent("data.db"); got != "one" {
		t.Fatalf("the space has %q", got)
	}
	h.free()
	r.until("the file", time.Second, 10*time.Minute, func() bool { return r.c.remoteContent("data.db") == "two" })
	if got := r.d.s.PendingPaths(testNS); len(got) != 0 {
		t.Fatalf("pending %q", got)
	}
	// One that goes while it is held is a delete like any other, and nothing is looked at after that.
	h.keep(1, always, "b.txt")
	r.edit("b.txt", "b, edited")
	r.advance(5*time.Second, time.Second)
	r.d.remove("b.txt")
	r.e.notify([]string{"b.txt"}, false)
	r.until("the delete", time.Second, time.Minute, func() bool { return !r.committed("b.txt") })
	if got := r.d.s.PendingPaths(testNS); len(got) != 0 {
		t.Fatalf("pending %q", got)
	}
}

// git on the PC makes a script and a small file for a link, and a program keeps git's index from being read
// just then. Neither goes up as an ordinary file: both wait for what the index says.
func TestWindowsDiskWaitsForAHeldIndex(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"AGENTS.md": "rules\n",
		".git/index": string(gitIndexOf(2, map[string]uint32{"AGENTS.md": 0o100644}))}))
	h.keep(1, always, ".git/index")
	r.d.write(".git/index", string(gitIndexOf(2, map[string]uint32{"AGENTS.md": 0o100644, "CLAUDE.md": gitLink, "run.sh": gitExec})))
	r.edit("CLAUDE.md", "AGENTS.md")
	r.edit("run.sh", "#!/bin/sh\n")
	r.advance(10*time.Second, time.Second)
	r.c.noEntry("CLAUDE.md")
	r.c.noEntry("run.sh")
	h.free()
	r.until("both", time.Second, 2*time.Minute, func() bool { return r.committed("CLAUDE.md") && r.committed("run.sh") })
	if got := r.c.remoteLink("CLAUDE.md"); got != "AGENTS.md" || !r.c.mustEntry("run.sh").Exec {
		t.Fatalf("CLAUDE.md points to %q, run.sh is %+v", got, r.c.mustEntry("run.sh"))
	}
	for _, req := range r.d.st.requests() {
		for _, ch := range req.Changes {
			if ch.Path == "CLAUDE.md" && ch.Kind != contract.EntrySymlink || ch.Path == "run.sh" && (ch.Exec == nil || !*ch.Exec) {
				t.Fatalf("%s went up as %+v", ch.Path, ch)
			}
		}
	}
}

// An entry that is listed and cannot be looked at now is not known, as a deleted file that a program still has
// open: it is no delete, nothing about it is forgotten, and the rest syncs on. The Mac's delete of it waits; a
// file that counted as gone meanwhile would come back from here on every device.
func TestWindowsDiskWaitsForWhatItCannotLookAt(t *testing.T) {
	var broken atomic.Bool
	old := statEntry
	statEntry = func(d dirHandle, name string) (localStat, error) {
		if broken.Load() && (name == "gone" || name == "f.txt") {
			return localStat{}, errInUse
		}
		return old(d, name)
	}
	t.Cleanup(func() { statEntry = old })
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"gone/a.txt": "a", "gone/sub/b.txt": "b", "f.txt": "f", "o.txt": "o"}))
	before := r.c.remotePaths("gone")
	broken.Store(true)
	r.c.commitAs("dev_mac", "Mac", contract.Delete("f.txt", contract.BaseVersion(r.c.mustEntry("f.txt").Version), false))
	r.d.write("o.txt", "o, edited")
	r.e.notify([]string{"f.txt", "gone", "o.txt"}, false)
	r.advance(time.Second, 100*time.Millisecond)
	r.d.rescan()
	if got := r.c.remotePaths("gone"); !slices.Equal(got, before) || r.c.remoteContent("o.txt") != "o, edited" {
		t.Fatalf("remote paths %q, want %q; o.txt is %q", got, before, r.c.remoteContent("o.txt"))
	}
	if got := r.d.s.PendingPaths(testNS); !slices.Contains(got, "f.txt") || !slices.Contains(got, "gone") || len(r.d.refusals()) != 0 {
		t.Fatalf("pending %q, warnings %q", got, r.d.refusals())
	}
	r.until("the warnings", time.Second, 5*time.Minute, func() bool {
		return slices.Equal(r.d.refusals(), []string{"f.txt not_syncable", "gone not_syncable"})
	})
	commits := len(r.d.st.requests())
	broken.Store(false)
	r.until("the Mac's delete", time.Second, 5*time.Minute, func() bool { _, there := r.d.read("f.txt"); return !there })
	r.until("the end of the wait", time.Second, 10*time.Minute, func() bool { return len(r.d.refusals()) == 0 && len(r.d.s.PendingPaths(testNS)) == 0 })
	r.c.noEntry("f.txt")
	if got := r.d.st.requests()[commits:]; len(got) != 0 {
		t.Fatalf("commits %+v", got)
	}
}

// The owner names one more file in an ignore file, and one look at that file, or at its folder, fails. The file it
// names stays here, and the ignore file goes up as he wrote it.
func TestWindowsDiskFollowsARuleAfterAFailedLook(t *testing.T) {
	var at, left atomic.Int64
	var broken string
	old := statEntry
	statEntry = func(d dirHandle, name string) (localStat, error) {
		if at.Load() > 0 && name == broken && left.Add(-1) == 0 {
			return localStat{}, errInUse
		}
		return old(d, name)
	}
	t.Cleanup(func() { statEntry = old })
	for _, broken = range []string{".gitignore", "web"} {
		for n := range int64(8) {
			at.Store(0)
			r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"web/.gitignore": "x\n", "web/deep/b.txt": "b", "o.txt": "o"}))
			left.Store(n + 1)
			at.Store(1)
			r.d.write("web/.gitignore", "x\nsecret.txt\n")
			r.d.write("web/deep/secret.txt", "s")
			r.e.notify([]string{"web/.gitignore", "web/deep/secret.txt"}, false)
			r.advance(time.Second, 100*time.Millisecond)
			r.d.rescan()
			r.advance(20*time.Second, time.Second)
			r.c.noEntry("web/deep/secret.txt")
			if got := r.c.remoteContent("web/.gitignore"); got != "x\nsecret.txt\n" || len(r.d.conflictCopies("web", ".gitignore")) != 0 {
				t.Errorf("look %d at %s fails: the hub has %q, on the PC %q", n+1, broken, got, r.d.names("web"))
			}
			r.d.stop()
		}
	}
}

// commitOf is the number of the last commit that put p, or deleted it, -1 without one.
func (r *retryRig) commitOf(op contract.CommitOp, p string) int {
	n := -1
	for i, req := range r.d.st.requests() {
		if slices.ContainsFunc(req.Changes, func(ch contract.Change) bool { return ch.Op == op && ch.Path == p }) {
			n = i
		}
	}
	return n
}

// twoCommits is what git writes for two commits of a file: the objects of each by path, with those of the ids that have a name here,
// and a pack of all of them (its path without the end, and its files by the end).
type twoCommits struct {
	first, second, tree, pack string // tree: that of the second commit
	of1, of2, packed          map[string]string
}

func newTwoCommits(t *testing.T) (w twoCommits) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git here")
	}
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "core.autocrlf=false", "-c", "gc.auto=0"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	commit := func(text string) (id string, objects map[string]string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", ".")
		run("commit", "-q", "-m", text)
		objects = map[string]string{}
		for _, of := range []string{"HEAD", "HEAD^{tree}", "HEAD:a.txt"} {
			p := objectPath(run("rev-parse", of))
			objects[p] = read(p)
		}
		return run("rev-parse", "HEAD"), objects
	}
	run("init", "-q", "-b", "main")
	w.first, w.of1 = commit("a")
	w.second, w.of2 = commit("a, edited")
	w.tree = run("rev-parse", "HEAD^{tree}")
	run("repack", "-a", "-d", "-q")
	found, err := filepath.Glob(filepath.Join(dir, ".git", "objects", "pack", "*.pack"))
	if err != nil || len(found) != 1 {
		t.Fatalf("the packs are %q, %v", found, err)
	}
	w.pack = ".git/objects/pack/" + strings.TrimSuffix(filepath.Base(found[0]), ".pack")
	w.packed = map[string]string{".pack": read(w.pack + ".pack"), ".idx": read(w.pack + ".idx")}
	return w
}

// git on the PC makes a commit, or packs what the other devices know as single objects, while a program keeps one of
// the new objects from being read: at the first look, or once it is to be sent. The other objects go up, and the
// branch, the index and the deletes wait for that one: no other device gets a branch whose commit it does not have.
func TestWindowsDiskSendsARepositoryAfterItsObjects(t *testing.T) {
	w := newTwoCommits(t)
	first, commit, tree, pack, ref := w.first, w.second, w.tree, w.pack, ".git/refs/heads/main"
	for from := range 2 {
		h := holdEntries(t)
		files := map[string]string{".git/HEAD": "ref: refs/heads/main\n", ref: first + "\n", ".git/index": string(gitIndexOf(2, nil)), "a.txt": "a"}
		maps.Copy(files, w.of1)
		r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(files))
		r.pause()
		h.keep(from+1, always, objectPath(tree))
		for p, content := range w.of2 {
			r.edit(p, content)
		}
		r.edit(ref, commit+"\n")
		r.edit("a.txt", "a, edited")
		r.advance(10*time.Second, 500*time.Millisecond)
		if !r.committed(objectPath(commit)) || r.committed(objectPath(tree)) || r.c.remoteContent("a.txt") != "a, edited" || r.c.remoteContent(ref) != first+"\n" {
			t.Fatalf("read %d fails: the hub has %q, and its branch is at %q", from+1, r.c.remotePaths(".git"), r.c.remoteContent(ref))
		}
		if got := r.d.s.PendingPaths(testNS); !slices.Contains(got, objectPath(tree)) || !slices.Contains(got, ref) {
			t.Fatalf("read %d fails: pending %q", from+1, got)
		}
		h.free()
		r.until("the branch", time.Second, 10*time.Minute, func() bool { return r.c.remoteContent(ref) == commit+"\n" })
		if o, b := r.commitOf(contract.OpPut, objectPath(tree)), r.commitOf(contract.OpPut, ref); o < 0 || o > b {
			t.Fatalf("the object went up in commit %d and the branch in commit %d", o, b)
		}

		h.keep(from+1, always, pack+".pack")
		r.edit(pack+".pack", w.packed[".pack"])
		r.edit(pack+".idx", w.packed[".idx"])
		for _, objects := range []map[string]string{w.of1, w.of2} {
			for p := range objects {
				r.d.remove(p)
				r.e.notify([]string{p}, false)
			}
		}
		r.advance(10*time.Second, 500*time.Millisecond)
		for _, id := range []string{first, commit, tree} {
			r.c.mustEntry(objectPath(id))
		}
		h.free()
		r.until("the deletes", time.Second, 10*time.Minute, func() bool { return !r.committed(objectPath(first)) && !r.committed(objectPath(tree)) })
		if p, d := r.commitOf(contract.OpPut, pack+".pack"), r.commitOf(contract.OpDelete, objectPath(first)); p < 0 || p >= d {
			t.Fatalf("the pack went up in commit %d, and what is in it was deleted in commit %d", p, d)
		}
		if got := r.d.s.PendingPaths(testNS); len(got) != 0 {
			t.Fatalf("pending %q", got)
		}
		r.d.stop()
	}
}

// A file, a folder and a repository get another name on the PC, and a program keeps a file from being read under the
// new one. Until it lets go, the other devices have it under the old name, and not under none; the repository stays
// whole there. The files that can be read go at once.
func TestWindowsDiskRenamesWhatItCannotReadLater(t *testing.T) {
	h := holdEntries(t)
	head := strings.Repeat("1a", 20)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"notes.txt": "n", "docs/a.txt": "a", "docs/sub/b.txt": "b",
		"proj/.git/HEAD": "ref: refs/heads/main\n", "proj/.git/refs/heads/main": head + "\n", "proj/" + objectPath(head): "a commit", "proj/main.go": "m"}))
	old := r.c.remotePaths("proj/.git")
	h.keep(1, always, "renamed.txt", "papers/a.txt", "work/"+objectPath(head))
	for from, to := range map[string]string{"notes.txt": "renamed.txt", "docs": "papers", "proj": "work"} {
		if err := os.Rename(r.d.abs(from), r.d.abs(to)); err != nil {
			t.Fatal(err)
		}
		r.e.notify([]string{from, to}, false)
	}
	r.advance(10*time.Second, 500*time.Millisecond)
	for _, p := range []string{"notes.txt", "docs/a.txt", "papers/sub/b.txt", "work/main.go"} {
		r.c.mustEntry(p)
	}
	r.c.noEntry("docs/sub")
	r.c.noEntry("proj/main.go")
	r.c.noEntry("work/.git/HEAD")
	if got := r.c.remotePaths("proj/.git"); !slices.Equal(got, old) {
		t.Fatalf("the hub's proj/.git has %q, want %q", got, old)
	}
	h.free()
	want := []string{"papers", "papers/a.txt", "papers/sub", "papers/sub/b.txt", "renamed.txt", "work"}
	for _, p := range old {
		want = append(want, "work"+strings.TrimPrefix(p, "proj"))
	}
	want = append(want, "work/main.go")
	slices.Sort(want)
	r.until("the new names", time.Second, 10*time.Minute, func() bool { return slices.Equal(r.c.remotePaths(""), want) })
	if got := r.d.s.PendingPaths(testNS); len(got) != 0 {
		t.Fatalf("pending %q", got)
	}
}

// A program that locks a part of a file lets it be opened, and the read fails: that is a held file like any other.
func TestWindowsDiskTakesAFailedReadForAHeldFile(t *testing.T) {
	var on atomic.Bool
	var reads atomic.Int64
	old := openEntry
	openEntry = func(d dirHandle, name, rel string) (*os.File, localStat, error) {
		f, st, err := old(d, name, rel)
		if on.Load() && rel == "data.db" && err == nil {
			reads.Add(1)
			f.Close()
		}
		return f, st, err
	}
	t.Cleanup(func() { openEntry = old })
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"data.db": "one"}))
	on.Store(true)
	r.edit("data.db", "two")
	r.advance(4*time.Minute, time.Second)
	if n := reads.Load(); n < 5 || n > 9 {
		t.Fatalf("%d reads in four minutes", n)
	}
	if got := r.d.s.PendingPaths(testNS); !slices.Equal(got, []string{"data.db"}) {
		t.Fatalf("pending %q", got)
	}
	on.Store(false)
	r.until("the file", time.Second, 10*time.Minute, func() bool { return r.c.remoteContent("data.db") == "two" })
}

// A folder that nobody can look into now waits with all that is in it. The rest syncs on, also in a full scan, and a
// handoff names it.
func TestWindowsDiskGoesOnPastAFolderItCannotList(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a mode keeps nobody out of a folder there")
	}
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"web/a.txt": "a", "locked/x.txt": "x"}))
	if err := os.Chmod(r.d.abs("locked"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(r.d.abs("locked"), 0o700) })
	r.d.write("web/b.txt", "b")
	r.d.rescan()
	r.c.mustEntry("web/b.txt")
	r.c.mustEntry("locked/x.txt")
	if got := r.d.s.PendingPaths(testNS); !slices.Equal(got, []string{"locked"}) {
		t.Fatalf("pending %q", got)
	}
	if err := os.Chmod(r.d.abs("locked"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.d.write("locked/y.txt", "y")
	r.until("the folder", time.Second, 10*time.Minute, func() bool { return r.committed("locked/y.txt") && len(r.d.s.PendingPaths(testNS)) == 0 })
}

// What Syncer.Unsent says on a Windows PC: a changed file that a program holds goes up by itself later, a name that Windows
// refuses never does, and while a folder is left out nobody knows whether the list is whole.
func TestWindowsDiskListsWhatIsNotSent(t *testing.T) {
	h := holdEntries(t)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"app.db": "1"}))
	r.d.write("app.db", "12")
	refused := ""
	if runtime.GOOS != "windows" { // it makes no such file
		r.d.write("a:b/c.txt", "123")
		refused = "a:b/ 0 held"
	}
	h.keep(1, always, "app.db", "web/.gitignore")
	r.d.flush()
	r.d.wantUnsent(strings.TrimPrefix(refused+", app.db 2 moving", ", "))
	r.d.write("web/.gitignore", "*.log\n")
	r.d.write("web/a.txt", "1")
	r.d.flush()
	r.d.wantUnsent(strings.TrimPrefix(refused+", app.db 2 moving, not whole", ", "))
	h.free()
	r.d.flush()
	r.d.wantUnsent(refused)
}

// A run on the PC goes on after its session went to another device, and a program holds what it wrote when that is put
// aside: it cannot be read, or it cannot be moved. That file waits alone, also over a restart, and becomes a conflict
// copy once the program lets go; it never goes up as an ordinary change. While it is a rule file, its folder waits.
func TestWindowsDiskPutsWhatALostRunWroteAsideLater(t *testing.T) {
	for _, c := range []struct{ name, file, text string }{
		{"cannot be read", "proj/agent.go", "late"},
		{"cannot be moved", "proj/agent.go", "late"},
		{"cannot be read", "proj/.gitignore", "\n"},
		{"cannot be moved", "proj/.gitignore", "\n"},
	} {
		t.Run(c.file+" "+c.name, func(t *testing.T) {
			h := holdEntries(t)
			r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk())
			files := map[string]string{"proj/agent.go": "v0", "proj/hand.go": "v0", "proj/.gitignore": "secret.txt\n", "proj/secret.txt": "s", "proj/other/x.go": "v0"}
			for p, text := range files {
				r.d.write(p, text)
			}
			r.d.flush()
			r.settle() // the round after the rule file scans everything again: it must not take what the run writes now
			lastAck := tick()
			r.d.write(c.file, c.text)
			r.d.write("proj/other/x.go", "late, too")
			until := tick()
			if c.name == "cannot be read" {
				h.keep(1, always, c.file)
			} else {
				h.stay(baseOf(c.file))
			}
			r.d.s.OnLeaseLost(contract.LostLease{SessionID: "s1", Epoch: 4, SpaceID: testNS, Cwd: "proj", LastAck: lastAck, Until: until})
			r.d.s.SettleLoss("s1", 4, false)
			r.advance(10*time.Second, 500*time.Millisecond)
			tick()
			r.edit("proj/hand.go", "a person's")
			r.edit("proj/new.go", "a person's")
			r.advance(10*time.Second, 500*time.Millisecond)
			alone := !isRuleFile(c.file)
			hand, x := r.c.remoteContent("proj/hand.go"), r.c.remoteContent("proj/other/x.go")
			if alone && (hand != "a person's" || x != "v0" || len(r.d.conflictCopies("proj/other", "x.go")) != 1) {
				t.Fatalf("the rest of the folder waits too: the hub has hand.go %q and x.go %q, here are %q, pending %q",
					hand, x, r.d.names("proj/other"), r.d.s.PendingPaths(testNS))
			}
			if got := r.d.s.PendingPaths(testNS); alone && !slices.Contains(got, c.file) || !alone && len(got) == 0 {
				t.Fatalf("pending %q", got)
			}
			r.d.restart()
			r.e = r.d.s.engine(testNS)
			r.advance(10*time.Second, 500*time.Millisecond)
			h.free()
			r.until("the copy", time.Second, 10*time.Minute, func() bool { return len(r.d.conflictCopies("proj", baseOf(c.file))) == 1 && r.committed("proj/new.go") })
			r.d.rescan()
			r.d.mustRead(c.file, files[c.file])
			if got := r.c.remoteContent(c.file); got != files[c.file] || r.committed("proj/secret.txt") {
				t.Fatalf("the hub has %q, and secret.txt: %v", got, r.committed("proj/secret.txt"))
			}
			if n := r.commitOf(contract.OpPut, "proj/secret.txt"); n >= 0 {
				t.Fatalf("secret.txt went up in commit %d", n)
			}
			if copies := r.d.conflictCopies("proj", baseOf(c.file)); len(copies) != 1 || r.c.remoteContent("proj/"+copies[0]) != c.text {
				t.Fatalf("conflict copies %q", copies)
			}
			if got := r.d.s.PendingPaths(testNS); len(got) != 0 {
				t.Fatalf("pending %q", got)
			}
		})
	}
}
