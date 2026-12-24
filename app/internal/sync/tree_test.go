//go:build darwin || linux

package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The rule of state.md §9, for a record on the folder's own disk and for one on another disk.
func TestSameTree(t *testing.T) {
	dir := t.TempDir()
	here, elsewhere := filepath.Join(dir, "sync.db"), os.DevNull
	if err := os.WriteFile(here, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		t.Fatal(err)
	}
	number := fsid(&st)
	id := func(number string, ino uint64, birth int64, volume string) treeID {
		return treeID{Fsid: number, Ino: ino, Birth: birth, Volume: volume}
	}
	const birth = 1797983706745704471
	now, bare := id(number, 20, birth, "a"), id(number, 20, birth, "") // bare: the volume has no id of its own
	for _, c := range []struct {
		name            string
		was, now        treeID
		here, elsewhere bool
	}{
		{"nothing changed", now, now, true, true},
		{"the disk has another number", id("1:2", 20, birth, "a"), now, true, true},
		{"another volume", id(number, 20, birth, "b"), now, false, false},
		{"another volume and number", id("1:2", 20, birth, "b"), now, false, false},
		{"another inode", id(number, 21, birth, "a"), now, false, false},
		{"another birth", id(number, 20, birth+1, "a"), now, false, false},
		{"before D-710", bare, now, true, true},
		{"before D-710, another number", id("1:2", 20, birth, ""), now, true, false},
		{"before D-710, another inode", id(number, 21, birth, ""), now, false, false},
		{"before D-710, another birth", id(number, 20, birth+1, ""), now, false, false},
		{"no id of its own", bare, bare, true, true},
		{"no id of its own, another number", id("1:2", 20, birth, ""), bare, true, false},
		{"no id of its own at the place of one that has", now, bare, false, false},
		{"no birth times", id(number, 20, 0, "a"), id(number, 20, 0, "a"), true, true},
		{"no birth times and no id", id(number, 20, 0, ""), id(number, 20, 0, ""), true, true},
		{"no birth times, another number", id("1:2", 20, 0, "a"), id(number, 20, 0, "a"), false, false},
		{"no birth times, before D-710, another number", id("1:2", 20, 0, ""), id(number, 20, 0, "a"), false, false},
	} {
		for record, want := range map[string]bool{here: c.here, elsewhere: c.elsewhere} {
			if got := c.now.same(c.was, record); got != want {
				t.Errorf("%s, recorded in %s: %v, want %v", c.name, record, got, want)
			}
			if got := SameTree(c.was.String(), c.now.String(), record); got != want {
				t.Errorf("%s, recorded in %s as %q, now %q: %v, want %v", c.name, record, c.was, c.now, got, want)
			}
		}
	}
	for _, was := range []string{"", " ", "another"} {
		if SameTree(was, now.String(), here) || SameTree(was, was, here) {
			t.Errorf("%q names a folder", was)
		}
	}
}

// before710 makes the records what a version from before D-710 writes.
func before710(id *treeID, recs map[string]*record) {
	id.Volume = ""
	for _, r := range recs {
		r.Local.CtimeNs = 0
	}
}

// restartStory restarts the computer of a after its owner worked without a network, or saved something and shut it down at once.
// A machine's changes wait for his review then, and a big delete for his yes. All of it is as he left it after the start.
func restartStory(t *testing.T, c *cluster, a *device, restart func()) {
	t.Helper()
	m := c.device("Mach", contract.DeviceMachine)
	older := a.root + ".older" // his copy of a project, from before everything that is in the workspace
	if err := errors.Join(os.Mkdir(older, 0o755), os.WriteFile(filepath.Join(older, "app.txt"), []byte("version 1"), 0o644)); err != nil {
		t.Fatal(err)
	}
	for p, content := range bulkFiles("bulk", 60) {
		a.write(p, content)
	}
	a.write("project/app.txt", "version 2")
	a.write("project/new.txt", "only in version 2")
	a.write("notes.txt", "the text of last week")
	a.write("old.txt", "not needed any more")
	a.write(".gitignore", "*.tmp\n")
	a.flush()
	m.apply()
	m.write(".vscode/tasks.json", `{"tasks":[]}`)
	m.write(".gitignore", "*.tmp\nprivate/\n")
	m.flush()
	a.apply()
	a.flush() // the scan that new rules bring is over then, and sees no half of what he deletes now
	a.remove("bulk")
	a.flush()
	reviews, held := a.s.Reviews(testNS), c.base.Guards()
	if len(reviews) != 2 || len(held) != 1 || held[0].State != contract.GuardPending {
		t.Fatalf("before the restart: reviews %+v, held deletes %+v", reviews, held)
	}
	a.stop()
	a.tick()
	a.write("notes.txt", "the text of today")
	a.setMtime("notes.txt", time.Unix(1000000000, 0)) // as a copy that keeps the times leaves it
	a.remove("old.txt")
	a.remove("project")
	if err := renameDir(older, a.abs("project")); err != nil {
		t.Fatal(err)
	}
	restart()
	a.start()
	a.flush()

	a.mustRead("notes.txt", "the text of today")
	if got := c.remoteContent("notes.txt"); got != "the text of today" {
		t.Errorf("the hub has %q", got)
	}
	if _, ok := c.entry("old.txt"); ok || a.exists("old.txt") {
		t.Error("the file that he deleted is back")
	}
	a.mustRead("project/app.txt", "version 1")
	if got := c.remoteContent("project/app.txt"); got != "version 1" || a.exists("project/new.txt") {
		t.Errorf("his older copy of the project does not stay: the hub has %q, and here is %v", got, a.names("project"))
	}
	c.noEntry("project/new.txt")
	for _, p := range append(c.remotePaths(""), a.names("")...) {
		if strings.Contains(p, "(conflict from ") {
			t.Errorf("a conflict copy that nobody caused: %s", p)
		}
	}
	if got := a.s.Reviews(testNS); !reflect.DeepEqual(got, reviews) || a.exists(".vscode/tasks.json") {
		t.Errorf("reviews %+v, before the restart %+v", got, reviews)
	}
	a.write("private/a.txt", "until he accepts the machine's rules, his own say what goes up")
	a.flush()
	c.mustEntry("private/a.txt")
	if got := c.base.Guards(); !reflect.DeepEqual(got, held) || len(a.report().Guards) != 1 || a.exists("bulk") {
		t.Errorf("held deletes %+v, before the restart %+v; reported %+v", got, held, a.report().Guards)
	}
	yes, err := c.base.ResolveGuard(held[0].ConfirmationID, true)
	if err != nil || yes.State != contract.GuardConfirmed {
		t.Fatalf("his yes to the held delete: %+v, %v", yes, err)
	}
	a.s.OnGuardResolved(contract.GuardResolvedMsg{ConfirmationID: yes.ConfirmationID, Namespace: testNS, Decision: "confirmed", Seq: yes.ResolvedSeq})
	a.flush()
	if c.noEntry("bulk/f00.txt"); a.exists("bulk") {
		t.Error("the delete that he confirmed is undone")
	}

	// A version from before D-710 that starts now finds its folder as well: it compares these three.
	type tree struct {
		Fsid  string `json:"fsid"`
		Ino   uint64 `json:"ino"`
		Birth int64  `json:"birth"`
	}
	fs, err := openRoot(a.root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	var sfs unix.Statfs_t
	var st unix.Stat_t
	if err := errors.Join(unix.Fstatfs(fs.fd, &sfs), unix.Fstat(fs.fd, &st)); err != nil {
		t.Fatal(err)
	}
	finds := tree{fmt.Sprintf("%x:%x", uint32(sfs.Fsid.Val[0]), uint32(sfs.Fsid.Val[1])), st.Ino, birthNs(fs.fd, &st)}
	a.stop()
	a.editRecords(func(id *treeID, _ map[string]*record) {
		var reads tree
		raw, err := json.Marshal(id)
		if err == nil {
			err = json.Unmarshal(raw, &reads)
		}
		if err != nil || reads != finds {
			t.Errorf("an older version reads %+v from %s and finds %+v (%v)", reads, raw, finds, err)
		}
	})
}

// The story on the disk of the tests: only its number in the record is another one.
func TestSyncAfterARestartUnderAnotherNumber(t *testing.T) {
	for name, older := range map[string]bool{"a record of this version": false, "a record from before D-710": true} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			restartStory(t, c, a, func() {
				a.editRecords(func(id *treeID, recs map[string]*record) {
					if id.Fsid = "1:2"; older {
						before710(id, recs)
					}
				})
			})
		})
	}
}

// anotherFolder starts a on what put leaves at the place of its folder. Nothing goes from the hub that is not in there, and no
// record is kept: a file in there is no change of the one that a had. The folder gets what the hub has, and the file stays beside.
func anotherFolder(t *testing.T, c *cluster, a *device, put func()) {
	t.Helper()
	lacks := fmt.Sprintf("lacks%d.txt", len(a.st.requests())) // a name of this time, which no other folder has
	a.write("a.txt", "a")
	a.write(lacks, "b")
	a.flush()
	a.stop()
	sent := len(a.st.requests())
	put()
	a.write("a.txt", "of another folder")
	a.start()
	a.flush()
	if n := countDeletes(a.st.requests()[sent:]); n != 0 {
		t.Errorf("%d deletes sent for what another folder lacks", n)
	}
	if got := c.remoteContent("a.txt"); got != "a" {
		t.Errorf("a.txt of another folder is a change of the recorded one: the hub has %q", got)
	}
	c.mustEntry(lacks)
	a.mustRead("a.txt", "a")
	a.mustRead(lacks, "b")
	if len(a.conflictCopies("", "a.txt")) == 0 {
		t.Error("the text of the other folder is gone")
	}
}

// What is not the recorded folder never counts as it, though it is at the same place, and on a disk that has another number only.
func TestSyncAnotherFolderAfterARestart(t *testing.T) {
	for name, put := range map[string]func(root string) error{
		"moved away, and a new one": func(root string) error {
			return errors.Join(os.Rename(root, root+".old"), os.Mkdir(root, 0o755))
		},
		"deleted, and a new one": func(root string) error { // which can have the inode number of the old one
			return errors.Join(os.RemoveAll(root), os.Mkdir(root, 0o755))
		},
		"put back from a copy": func(root string) error {
			return errors.Join(os.Mkdir(root+".copy", 0o755), os.WriteFile(root+".copy/a.txt", []byte("a"), 0o644),
				os.RemoveAll(root), os.Rename(root+".copy", root))
		},
	} {
		for by, edit := range map[string]func(*treeID, map[string]*record){"this version": func(*treeID, map[string]*record) {}, "before D-710": before710} {
			t.Run(name+", "+by, func(t *testing.T) {
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop)
				anotherFolder(t, c, a, func() {
					a.editRecords(func(id *treeID, recs map[string]*record) { id.Fsid = "1:2"; edit(id, recs) })
					if err := errors.Join(put(a.root), os.WriteFile(filepath.Join(a.root, "new.txt"), []byte("new"), 0o644)); err != nil {
						t.Fatal(err)
					}
				})
				c.mustEntry("new.txt")
			})
		}
	}
}

// The recorded folder in an older state (D-712): what the disk has at a path, or lacks, is from before its record. No program can set
// that time on a disk, so the test sets the recorded one.
func TestSyncAFolderThatWentBack(t *testing.T) {
	later := func() int64 { return time.Now().Add(time.Hour).UnixNano() }
	for name, back := range map[string]func(t *testing.T, a *device) (recorded int64){
		"without the file": func(t *testing.T, a *device) int64 {
			a.remove("sub/b.txt")
			return later()
		},
		"without the file, and its folder has the recorded time": func(t *testing.T, a *device) int64 { // a rename gives both the same one
			a.remove("sub/b.txt")
			return changed(t, a.abs("sub"))
		},
		"without its folder": func(t *testing.T, a *device) int64 {
			a.remove("sub")
			return later()
		},
		"without the file, and something is new beside its folder": func(t *testing.T, a *device) int64 {
			a.remove("sub/b.txt")
			recorded := changed(t, a.abs("sub")) + 1
			for changed(t, a.root) <= recorded { // the clock of a disk goes in steps
				a.mkdir("new")
				a.remove("new")
			}
			return recorded
		},
		"the file has its older text": func(t *testing.T, a *device) int64 {
			a.write("sub/b.txt", "older")
			return later()
		},
		"the file before it is there": func(t *testing.T, a *device) int64 { // many programs save a text as a new file
			a.write("sub/older", "older")
			if err := os.Rename(a.abs("sub/older"), a.abs("sub/b.txt")); err != nil {
				t.Fatal(err)
			}
			return later()
		},
		"the file has no text yet": func(t *testing.T, a *device) int64 {
			a.write("sub/b.txt", "")
			return changed(t, a.abs("sub/b.txt"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			a.write("sub/b.txt", "b")
			a.flush()
			anotherFolder(t, c, a, func() {
				recorded := back(t, a)
				a.editRecords(func(_ *treeID, recs map[string]*record) { recs["sub/b.txt"].Local.CtimeNs = recorded })
			})
			a.mustRead("sub/b.txt", "b")
			if got := c.remoteContent("sub/b.txt"); got != "b" {
				t.Errorf("the hub has %q", got)
			}
		})
	}
}

// The same in a folder that took the place of another one before: what was written in it since still tells, though something is new
// beside it.
func TestSyncAFolderInThePlaceOfAnotherWentBack(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("sub/b.txt", "in the folder before")
	a.flush()
	a.remove("sub")
	a.write("sub/b.txt", "b")
	a.flush()
	anotherFolder(t, c, a, func() {
		a.remove("sub/b.txt")
		recorded := changed(t, a.abs("sub"))
		a.tick()
		a.editRecords(func(_ *treeID, recs map[string]*record) { recs["sub/b.txt"].Local.CtimeNs = recorded })
	})
	a.mustRead("sub/b.txt", "b")
	if got := c.remoteContent("sub/b.txt"); got != "b" {
		t.Errorf("the hub has %q", got)
	}
}

// A machine's change of a protected file that the owner accepted is on the disk, so the refill does not ask about it again, and what he
// writes there next goes up. One that still waits is asked again, and the disk keeps his own text.
func TestSyncAFolderThatWentBackAsksOnlyWhatWaits(t *testing.T) {
	const p, mine, theirs, next = ".claude/settings.json", `{"model":"x"}`, `{"model":"y"}`, `{"model":"z"}`
	for name, accepted := range map[string]bool{"accepted": true, "waits": false} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceMachine)
			a.write("forgot.txt", "v0")
			a.write(p, mine)
			a.flush()
			b.apply()
			b.write(p, theirs)
			b.flush()
			a.apply()
			text, waits := mine, []string{p}
			if accepted {
				if err := a.s.AcceptReview(testCtx(t), testNS, p); err != nil {
					t.Fatal(err)
				}
				text, waits = theirs, nil
			}
			a.stop()
			a.remove("forgot.txt")
			a.editRecords(func(_ *treeID, recs map[string]*record) {
				recs["forgot.txt"].Local.CtimeNs = time.Now().Add(time.Hour).UnixNano()
			})
			a.start()
			a.flush()
			a.mustRead("forgot.txt", "v0")
			a.mustRead(p, text)
			if got := reviewPaths(a); !slices.Equal(got, waits) {
				t.Errorf("after the refill %q wait for a review, want %q", got, waits)
			}
			a.write(p, next)
			a.flush()
			if want := map[bool]string{true: next, false: theirs}[accepted]; c.remoteContent(p) != want {
				t.Errorf("the hub has %s, want %s", c.remoteContent(p), want)
			}
		})
	}
}

// noConflictCopies fails when the hub or the folder of a has one: nobody caused it.
func noConflictCopies(t *testing.T, c *cluster, a *device) {
	t.Helper()
	for _, p := range append(c.remotePaths(""), a.names("")...) {
		if strings.Contains(p, "(conflict from ") {
			t.Errorf("a conflict copy that nobody caused: %s", p)
		}
	}
}

// Times that look older and tell of no loss. The folder stays the recorded one: what its owner did while Lunafold did not run goes up,
// and nothing comes back.
func TestSyncAFolderThatLostNothing(t *testing.T) {
	for name, edit := range map[string]func(t *testing.T, a *device, recs map[string]*record){
		"after a power cut the file has the time from before its rename": func(_ *testing.T, _ *device, recs map[string]*record) {
			recs["sub/b.txt"].Local.CtimeNs += int64(time.Hour)
		},
		"the clock was ahead when the folder was recorded": func(_ *testing.T, _ *device, recs map[string]*record) {
			recs["sub"].Local.CtimeNs += int64(time.Hour)
		},
		"the file was saved twice in one step of the clock": func(t *testing.T, a *device, recs map[string]*record) {
			a.write("sub/b.txt", "today")
			recs["sub/b.txt"].Local.CtimeNs = changed(t, a.abs("sub/b.txt"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			for _, p := range []string{"sub/b.txt", "notes.txt", "old.txt"} {
				a.write(p, "b")
			}
			a.flush()
			a.stop()
			a.tick()
			a.write("notes.txt", "today")
			a.remove("old.txt")
			a.editRecords(func(_ *treeID, recs map[string]*record) { edit(t, a, recs) })
			a.start()
			a.flush()
			here, _ := a.read("sub/b.txt")
			if notes, b := c.remoteContent("notes.txt"), c.remoteContent("sub/b.txt"); notes != "today" || b != here {
				t.Errorf("the hub has %q and %q, want what is here: %q and %q", notes, b, "today", here)
			}
			c.noEntry("old.txt")
			noConflictCopies(t, c, a)
		})
	}
}

// A record from before D-712 gets its time at the next start: a disk that goes back later is found by a file that nobody changed since.
func TestSyncARecordFromBeforeGetsItsTime(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("sub/b.txt", "b")
	a.symlink("link", "sub/b.txt")
	a.flush()
	a.stop()
	a.editRecords(before710)
	a.start()
	a.stop()
	a.editRecords(func(_ *treeID, recs map[string]*record) {
		for _, p := range []string{"sub", "sub/b.txt", "link"} {
			if got, want := recs[p].Local.CtimeNs, changed(t, a.abs(p)); got != want {
				t.Errorf("%s is recorded with the time %d, want %d", p, got, want)
			}
		}
	})
}

// Files that are written at once have one time. Two of them that swapped places before a restart are no older state of the disk,
// also when the one that is shorter stands where the longer one was.
func TestSyncFilesOfOneMomentThatSwapped(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("one/who.txt", "the longer text")
	a.write("two/who.txt", "short")
	a.flush()
	a.stop()
	a.mv("one", "aside")
	a.mv("two", "one")
	a.mv("aside", "two")
	a.editRecords(func(_ *treeID, recs map[string]*record) {
		recs["one/who.txt"].Local.CtimeNs = changed(t, a.abs("one/who.txt"))
	})
	a.start()
	a.flush()
	for p, text := range map[string]string{"one/who.txt": "short", "two/who.txt": "the longer text"} {
		a.mustRead(p, text)
		if got := c.remoteContent(p); got != text {
			t.Errorf("the hub has %q at %s, want %q", got, p, text)
		}
	}
	noConflictCopies(t, c, a)
}

// Somebody goes back to an older copy of a project, and his computer starts again before all of that went up: what only the newer one
// had waits for his yes, or the network went after the first commit. The older one has older times than what is recorded at its place,
// and still no disk went back: what he wrote goes up, and what he deleted stays deleted.
func TestSyncAnOlderProjectTookThePlaceOfANewerOne(t *testing.T) {
	for name, back := range map[string]func(t *testing.T, c *cluster, a *device){
		"what it lacks waits for his yes": func(t *testing.T, c *cluster, a *device) {
			a.remove("app")
			a.mv("app-old", "app")
			for range 3 { // the newer one is forgotten by then (dropFormer)
				a.flush()
			}
			if held := c.base.Guards(); len(held) != 1 || held[0].State != contract.GuardPending {
				t.Fatalf("held deletes %+v, want one that waits", held)
			}
			c.commitAs("dev_pc", "PC", contract.Mkdir("app/src", contract.BaseVersion(c.mustEntry("app/src").Version), 1))
			a.flush()
		},
		"the network went after the first commit": func(t *testing.T, _ *cluster, a *device) {
			a.mv("app", "app-new")
			a.mv("app-old", "app")
			n := len(a.st.requests())
			a.st.onCommit = func(contract.CommitRequest) error {
				if len(a.st.requests()) > n+1 {
					return contract.NewError(contract.CodeUnavailable, "the network is gone")
				}
				return nil
			}
			if _, err := a.s.Flush(testCtx(t), testNS); err == nil {
				t.Fatal("the flush went through without the network")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			a.write("old.txt", "old")
			a.repo("app-old")
			a.tick()
			a.repo("app")
			for p, text := range bulkFiles("app/src", 60) {
				a.write(p, text)
			}
			a.flush()
			back(t, c, a)
			a.stop()
			a.write("other.txt", "written before the start")
			a.remove("old.txt")
			a.start()
			a.away(false)
			a.flush()
			if got := a.names("app/src"); !slices.Equal(got, []string{"main.go"}) {
				t.Errorf("app/src has %d files, want the one of the older project", len(got))
			}
			if got := c.remoteContent("other.txt"); got != "written before the start" {
				t.Errorf("the hub has %q", got)
			}
			if c.noEntry("old.txt"); a.exists("old.txt") {
				t.Error("the file that he deleted is back")
			}
			noConflictCopies(t, c, a)
		})
	}
}

// A first copy that is cut in the middle, and the refill of a folder that is, lie in the folder of then. When another one is there at
// the next start, nobody deleted what that one lacks, and its older text is no change.
func TestSyncACopyThatWasCut(t *testing.T) {
	story := func(t *testing.T) (c *cluster, b *device, cut func(d *device)) {
		c = newCluster(t)
		b = c.device("Beta", contract.DeviceLaptop)
		bulk := map[string]bool{}
		for p, text := range bulkFiles("bulk", 30) {
			b.write(p, text)
			bulk[contract.SHA256Hex([]byte(text))] = true
		}
		b.write("a-plan.txt", "the plan of last week")
		b.flush()
		return c, b, func(d *device) { // starts d, which gets 10 of the 30 files and no more
			t.Helper()
			var reads atomic.Int64
			d.st.onGetBlob = func(sha string) error {
				if bulk[sha] && reads.Add(1) > 10 {
					return contract.NewError(contract.CodeUnavailable, "the network is gone")
				}
				return nil
			}
			d.start()
			d.stop()
			d.st.onGetBlob = nil
			if !d.exists("a-plan.txt") || len(d.names("bulk")) == 30 {
				t.Fatalf("the copy was not cut in the middle: %v", d.names(""))
			}
		}
	}
	t.Run("a server whose folder moves", func(t *testing.T) { // D-337, or its container is made anew
		c, _, cut := story(t)
		m := c.device("Mach", contract.DeviceMachine)
		m.stop()
		m.stateDir, m.root = t.TempDir(), filepath.Join(t.TempDir(), "work")
		m.mkdir("")
		cut(m)
		sent := len(m.st.requests())
		m.root = filepath.Join(t.TempDir(), "dev")
		m.mkdir("")
		m.start()
		m.flush()
		if n := countDeletes(m.st.requests()[sent:]); n != 0 || len(m.names("bulk")) != 30 {
			t.Errorf("%d deletes sent, and %d of 30 files are here", n, len(m.names("bulk")))
		}
	})
	t.Run("a drive that comes back", func(t *testing.T) {
		c, b, cut := story(t)
		a := c.device("Alpha", contract.DeviceLaptop)
		a.flush()
		a.stop()
		drive := a.root + ".drive"
		if err := errors.Join(renameDir(a.root, drive), os.Mkdir(a.root, 0o755)); err != nil {
			t.Fatal(err)
		}
		b.write("a-plan.txt", "the plan of today")
		b.write("a-new.txt", "made today")
		b.flush()
		sent := len(a.st.requests())
		cut(a)
		a.mustRead("a-new.txt", "made today")
		if err := errors.Join(renameDir(a.root, a.root+".ordinary"), renameDir(drive, a.root)); err != nil {
			t.Fatal(err)
		}
		a.start()
		a.flush()
		if n := countDeletes(a.st.requests()[sent:]); n != 0 {
			t.Errorf("%d deletes sent for what the drive did not have yet", n)
		}
		a.mustRead("a-new.txt", "made today")
		a.mustRead("a-plan.txt", "the plan of today")
		if got := c.remoteContent("a-plan.txt"); got != "the plan of today" {
			t.Errorf("the older text went over the newer one: %q", got)
		}
	})
	t.Run("a disk that went back, and the power is cut", func(t *testing.T) {
		c, _, _ := story(t)
		a := c.device("Alpha", contract.DeviceLaptop)
		a.flush()
		a.stop()
		a.remove("bulk")
		a.editRecords(func(_ *treeID, recs map[string]*record) {
			for p, r := range recs {
				if strings.HasPrefix(p, "bulk/") {
					r.Local.CtimeNs = time.Now().Add(time.Hour).UnixNano()
				}
			}
		})
		file := filepath.Join(a.stateDir, "sync.db")
		var reading atomic.Bool
		var left []byte
		a.st.onGetBlob = func(string) error {
			if reading.CompareAndSwap(false, true) {
				left, _ = os.ReadFile(file) // what a cut leaves in the middle of the refill
			}
			return contract.NewError(contract.CodeUnavailable, "the network is gone")
		}
		a.start()
		a.stop()
		a.st.onGetBlob = nil
		if len(left) == 0 {
			t.Fatal("no refill began")
		}
		if err := os.WriteFile(file, left, 0o600); err != nil {
			t.Fatal(err)
		}
		sent := len(a.st.requests())
		a.start()
		a.flush()
		if n := countDeletes(a.st.requests()[sent:]); n != 0 || len(a.names("bulk")) != 30 {
			t.Errorf("%d deletes sent, and %d of 30 files are here", n, len(a.names("bulk")))
		}
	})
}

// A drive that is mounted inside the workspace goes and comes, while Lunafold runs and while it does not. What is on it is not deleted
// when it goes, nor is what it covers, and its older text does not go over a newer one when it is back.
func TestSyncADriveInsideTheWorkspaceGoesAndComes(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	drive := newInsideDrive(a, "drive", true)
	for p, text := range map[string]string{"a.txt": "a", "drive/b.txt": "last week", "drive/sub/c.txt": "c", "drive/old.txt": "old"} {
		a.write(p, text)
	}
	a.flush()
	a.remove("drive/old.txt")
	a.flush()
	c.noEntry("drive/old.txt") // its owner deleted that one, on the drive

	sent := len(a.st.requests())
	drive.now(func(*engine) { drive.swap() })
	a.write("new.txt", "beside the drive, after it went")
	a.flush()
	a.restart()
	a.write("newer.txt", "and after another start")
	a.flush()
	b.apply()
	b.mustRead("drive/sub/c.txt", "c")
	b.write("drive/b.txt", "today")
	b.flush()
	a.apply()
	a.flush()
	var back string
	drive.now(func(e *engine) {
		e.volumes = drive.list
		drive.swap()
		back, _ = a.read("drive/b.txt")
	})
	if back != "last week" {
		t.Fatalf("the drive came back with %q", back)
	}
	a.flush() // it is seen: what is written on it from now on is a change made here
	a.write("drive/sub/c.txt", "c, changed on the drive")
	a.flush()
	a.flush()
	if n := countDeletes(a.st.requests()[sent:]); n != 0 {
		t.Errorf("%d deletes sent for what is on the drive", n)
	}
	if b, sub := c.remoteContent("drive/b.txt"), c.remoteContent("drive/sub/c.txt"); b != "today" || sub != "c, changed on the drive" {
		t.Errorf("the hub has %q and %q", b, sub)
	}
	a.mustRead("drive/b.txt", "today")
	if n := len(a.conflictCopies("drive", "b.txt")); n != 1 || len(a.conflictCopies("drive/sub", "c.txt")) != 0 {
		t.Errorf("%d copies of the older text, want 1; the folder has %v", n, a.names("drive"))
	}
}

// A drive comes while the network is gone, with a file that the folder below it has too. What its owner deletes on it then is deleted.
func TestSyncADriveComesWithoutTheNetwork(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	drive := newInsideDrive(a, "drive", false)
	a.write("drive/b.txt", "b")
	a.flush()
	if err := os.WriteFile(filepath.Join(a.root+".drive", "b.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	drive.now(func(*engine) { drive.swap() })
	a.away(true)
	a.write("new.txt", "beside the drive")
	if _, err := a.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("the flush went through without the network")
	}
	a.remove("drive/b.txt")
	a.away(false)
	a.flush()
	c.noEntry("drive/b.txt")
}

// A project whose folder is a drive stays the project it is when the drive goes and comes back. The folder that the drive covers is not
// another one in its place, nor is the drive's own, and the looks after that do not take them for one either.
func TestSyncADriveKeepsItsProject(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	h := newHub(a)
	drive := newInsideDrive(a, "drive", true)
	a.gitIn("drive", "init", "-q", "-b", "main")
	a.commitIn("drive", "one")
	a.flush()
	project, sent := h.ids(), len(a.st.requests())
	for range 4 {
		drive.now(func(*engine) { drive.swap() })
		a.flush()
		drive.now(func(e *engine) { e.fullDue = true })
		a.flush()
	}
	if got := h.ids(); len(project) != 1 || !reflect.DeepEqual(got, project) {
		t.Errorf("the hub has the projects %v, before the drive went %v", got, project)
	}
	if n := len(a.st.requests()) - sent; n != 0 {
		t.Errorf("%d commits for a drive that went and came back", n)
	}
}

// A drive with a repository is pulled while Lunafold runs, forgets what it had only in memory, and comes back. Nobody made its older
// state: the text and the branch of before do not go over the newer ones, a file that it forgot is not deleted, and what only the newer
// rules keep here stays.
func TestSyncADriveInsideTheWorkspaceComesBackOlder(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	drive := newInsideDrive(a, "drive", true)
	a.gitIn("drive", "init", "-q", "-b", "main")
	a.write("drive/a.txt", "yesterday")
	a.write("drive/.gitignore", "build/\n")
	a.commitIn("drive", "one")
	a.flush()
	yesterday := filepath.Join(t.TempDir(), "drive")
	if err := os.CopyFS(yesterday, os.DirFS(a.abs("drive"))); err != nil {
		t.Fatal(err)
	}
	a.write("drive/a.txt", "today")
	a.write("drive/.gitignore", "build/\nprivate/\n")
	commit := a.commitIn("drive", "two")
	a.flush()
	sent := len(a.st.requests())
	drive.now(func(*engine) { drive.swap() })
	a.flush()

	away := a.root + ".drive"
	if err := errors.Join(os.RemoveAll(away), os.Rename(yesterday, away), os.Mkdir(filepath.Join(away, "private"), 0o755),
		os.WriteFile(filepath.Join(away, "private", "notes.txt"), []byte(privateNotes), 0o644)); err != nil {
		t.Fatal(err)
	}
	drive.now(func(e *engine) {
		drive.swap()
		for p, r := range e.recs { // no program can set back when a disk changed something, so the records are later
			if isUnder(p, "drive") {
				r.Local.CtimeNs = time.Now().Add(time.Hour).UnixNano()
			}
		}
	})
	a.flush()
	a.flush()
	for p, text := range map[string]string{"drive/a.txt": "today", "drive/.gitignore": "build/\nprivate/\n", "drive/one.txt": "one\n",
		"drive/two.txt": "two\n", "drive/.git/refs/heads/main": commit + "\n"} {
		a.mustRead(p, text)
		if got := c.remoteContent(p); got != text {
			t.Errorf("the hub has %q at %s, want %q", got, p, text)
		}
	}
	if got := a.gitIn("drive", "for-each-ref", "--format=%(refname)"); got != "refs/heads/main" {
		t.Errorf("the repository has %s", got)
	}
	neverUploaded(c, privateNotes)
	if n := countDeletes(a.st.requests()[sent:]); n != 0 {
		t.Errorf("%d deletes sent for what the drive forgot", n)
	}
	if n := len(a.conflictCopies("drive", "a.txt")); n != 1 {
		t.Errorf("%d copies of the older text, want 1; the folder has %v", n, a.names("drive"))
	}
}

// A server loses its power seconds after an agent wrote files that the hub has already. Its disk had only their names, so they are
// empty at the next start. The text comes back from the hub, and no copy of an empty file is made: there is nothing in it to keep.
func TestSyncAPowerCutLeavesNoEmptyCopies(t *testing.T) {
	c := newCluster(t)
	l, m := c.device("Laptop", contract.DeviceLaptop), c.device("Mach", contract.DeviceMachine)
	m.write("old.txt", "on the disk for long")
	m.write("proj/half.txt", "the first half and the second half")
	m.write("proj/none.txt", "written seconds ago")
	m.write("proj/meant.txt", "") // an empty file that the agent wanted
	m.flush()
	m.stop()
	m.write("proj/half.txt", "the first half")
	m.write("proj/none.txt", "")
	m.editRecords(func(_ *treeID, recs map[string]*record) {
		for _, p := range []string{"proj/half.txt", "proj/none.txt"} {
			recs[p].Local.CtimeNs = time.Now().Add(time.Hour).UnixNano() // the disk went back
		}
	})
	m.start()
	m.flush()
	m.flush()
	l.apply()
	for _, d := range []*device{m, l} {
		for p, text := range map[string]string{"old.txt": "on the disk for long", "proj/half.txt": "the first half and the second half",
			"proj/none.txt": "written seconds ago", "proj/meant.txt": ""} {
			d.mustRead(p, text)
		}
		if n := len(d.conflictCopies("proj", "none.txt")); n != 0 {
			t.Errorf("%s has %d copies of an empty file: %v", d.name, n, d.names("proj"))
		}
		if n := len(d.conflictCopies("proj", "half.txt")); n != 1 {
			t.Errorf("%s has %d copies of the text that did reach the disk, want 1: %v", d.name, n, d.names("proj"))
		}
	}
}

// A folder of the workspace becomes a volume of its own, with the files that are in it, as a container can get it. What its owner deletes
// there is deleted, and what is there when the volume goes is not.
func TestSyncAFolderThatBecomesAVolume(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	volume := newInsideDrive(a, "data", false)
	a.write("data/a.txt", "a")
	a.write("data/b.txt", "b")
	a.flush()
	volume.now(func(*engine) { volume.there = true })
	a.flush()
	a.remove("data/a.txt")
	a.flush()
	c.noEntry("data/a.txt")
	volume.now(func(*engine) { volume.swap() })
	a.flush()
	c.mustEntry("data/b.txt")
}

// driveInsideStory is the same with a real drive or volume, which mount puts on a folder and unmount takes away. It is away at two starts,
// the second one with something new beside it, which gives the folder it lies in a later time than anything on the drive has.
func driveInsideStory(t *testing.T, mount func(on string), unmount func()) {
	t.Helper()
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("a.txt", "a")
	mount(a.abs("drive"))
	a.write("drive/b.txt", "b")
	a.write("drive/sub/c.txt", "c")
	a.flush()
	a.stop()
	unmount()
	sent := len(a.st.requests())
	a.start()
	a.flush()
	a.stop()
	a.write("new.txt", "new")
	a.start()
	a.flush()
	c.mustEntry("new.txt")
	a.stop()
	mount(a.abs("drive"))
	a.write("drive/b.txt", "changed on the drive")
	a.start()
	a.flush()
	if n := countDeletes(a.st.requests()[sent:]); n != 0 {
		t.Errorf("%d deletes sent for what is on the drive", n)
	}
	c.mustEntry("drive/sub/c.txt")
	if got := c.remoteContent("drive/b.txt"); got != "changed on the drive" {
		t.Errorf("the hub has %q", got)
	}
	noConflictCopies(t, c, a)
	if got := a.names("drive"); slices.ContainsFunc(got, func(n string) bool { return strings.Contains(n, "(conflict from ") }) {
		t.Errorf("a conflict copy that nobody caused: %v", got)
	}
}

// The drive goes, or comes, while a scan looks. What that scan did not find is not deleted.
func TestSyncADriveInsideTheWorkspaceDuringAScan(t *testing.T) {
	for name, there := range map[string]bool{"it goes": true, "it comes and covers a folder": false} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			drive := newInsideDrive(a, "drive", there)
			a.write("a.txt", "a")
			a.write("drive/b.txt", "b")
			a.flush()
			sent := len(a.st.requests())
			drive.now(func(e *engine) {
				drive.next = drive.swap // the engine asks right before the scan
				if _, err := e.flush(testCtx(t), nil); !errors.Is(err, errRootMissing) {
					t.Errorf("the scan that a drive ran away from said %v", err)
				}
			})
			a.flush()
			if n := countDeletes(a.st.requests()[sent:]); n != 0 {
				t.Errorf("%d deletes sent for what is out of sight", n)
			}
			c.mustEntry("drive/b.txt")
			drive.now(func(*engine) { drive.swap() })
			done := len(a.st.requests())
			a.flush()
			if n := len(a.st.requests()) - done; n != 0 {
				t.Errorf("%d commits for a file that is as it was", n)
			}
			a.mustRead("drive/b.txt", "b")
		})
	}
}

// The drive that the whole workspace is on goes while a scan looks. The folder is still open then, and what was in it is no longer there.
func TestSyncTheDriveOfTheWorkspaceGoesDuringAScan(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("a.txt", "a")
	a.write("sub/b.txt", "b")
	a.flush()
	sent := len(a.st.requests())
	drive, e := a.root+".drive", a.s.engine(testNS)
	if err := e.call(testCtx(t), func(ctx context.Context) error {
		e.volumes = func(string) []volume { // the engine asks right before the scan
			e.volumes = func(string) []volume { return nil }
			if err := errors.Join(renameDir(a.abs("sub"), drive+".sub"), renameDir(a.root, drive), os.Mkdir(a.root, 0o755)); err != nil {
				t.Error(err)
			}
			return nil
		}
		_, err := e.flush(ctx, nil)
		return err
	}); !errors.Is(err, errRootMissing) {
		t.Errorf("the scan that lost its drive said %v", err)
	}
	if err := errors.Join(os.Remove(a.root), renameDir(drive, a.root), renameDir(drive+".sub", a.abs("sub"))); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if n := countDeletes(a.st.requests()[sent:]); n != 0 {
		t.Errorf("%d deletes sent for what is on the drive", n)
	}
	c.mustEntry("sub/b.txt")
}
