package sync

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A stand-in for a database: SQLite's first bytes, and a word that says which rows it has. Its -wal says for which database it
// was written, so a mixture shows.
func dbText(rows string) string {
	text := dbHeader + "rows " + rows + "\n"
	return text + strings.Repeat("\x00", 2*dbPageMin-len(text))
}

func walText(rows, more string) string { return "wal for " + rows + "\nand " + more + "\n" }

func rowsOf(x string) string {
	rows, _, _ := strings.Cut(strings.TrimPrefix(x, dbHeader+"rows "), "\n")
	return rows
}

// putDB writes the database rel with these rows, and a -wal with more of them ("": none), as a program that was stopped leaves
// them.
func (d *device) putDB(rel, rows, more string) {
	d.t.Helper()
	d.tick()
	d.write(rel, dbText(rows))
	if more == "" {
		_ = os.Remove(d.abs(rel + "-wal"))
		return
	}
	d.write(rel+"-wal", walText(rows, more))
	d.write(rel+"-shm", "notes about "+more)
}

// holdsDB checks that rel has these rows and this -wal.
func (d *device) holdsDB(rel, rows, more string) {
	d.t.Helper()
	d.mustRead(rel, dbText(rows))
	if wal, ok := d.read(rel + "-wal"); more == "" && wal != "" || more != "" && (!ok || wal != walText(rows, more)) {
		d.t.Fatalf("%s: the -wal of %s is %q, want the one of %s with %q", d.name, rel, wal, rows, more)
	}
}

// noMixture fails when a -wal here belongs to another version of the database beside it, or stands alone.
func (d *device) noMixture() {
	d.t.Helper()
	_ = filepath.WalkDir(d.root, func(p string, en fs.DirEntry, err error) error {
		db, ok := strings.CutSuffix(p, "-wal")
		if err != nil || !ok || strings.HasPrefix(en.Name(), tmpPrefix) {
			return nil
		}
		wal, _ := os.ReadFile(p)
		x, err := os.ReadFile(db)
		if err != nil {
			d.t.Errorf("%s: %s stands without its database", d.name, p)
		} else if len(wal) > 0 && !strings.HasPrefix(string(wal), "wal for "+rowsOf(string(x))+"\n") {
			d.t.Errorf("%s: %s is not of the database with the rows %q: %q", d.name, p, rowsOf(string(x)), wal)
		}
		return nil
	})
}

// holdsLock is a program of its own that has the file at path open, with SQLite's lock on n bytes from start (n 0: none).
func holdsLock(t testing.TB, path string, start, n int64) (letGo func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDBProgram$")
	cmd.Env = append(os.Environ(), "LUNAFOLD_TEST_DB="+path, fmt.Sprintf("LUNAFOLD_TEST_DB_LOCK=%d %d", start, n))
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for r := bufio.NewReader(out); ; {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("the program that opens %s: %v", path, err)
		}
		if strings.HasPrefix(line, "open") {
			break
		}
	}
	done := false
	letGo = func() {
		if !done { // killed, as a program that a person ends in the middle
			done = true
			_ = cmd.Process.Kill()
			_ = in.Close()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(letGo)
	return letGo
}

// opens is an app that has the database rel open in WAL mode, and is idle.
func (d *device) opens(rel string) (closes func()) {
	d.t.Helper()
	if !d.exists(rel + "-shm") {
		d.write(rel+"-shm", "notes")
	}
	if runtime.GOOS == "windows" {
		return holdsLock(d.t, d.abs(rel), 0, 0)
	}
	return holdsLock(d.t, d.abs(rel+"-shm"), 128, 1)
}

// TestDBProgram is the program of holdsLock.
func TestDBProgram(t *testing.T) {
	path := os.Getenv("LUNAFOLD_TEST_DB")
	if path == "" {
		t.Skip("started by other tests")
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var start, n int64
	fmt.Sscan(os.Getenv("LUNAFOLD_TEST_DB_LOCK"), &start, &n)
	if n > 0 {
		if err := takeLock(f, start, n); err != nil {
			t.Fatal(err)
		}
	}
	fmt.Println("open")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func (c *cluster) sameVersion(db string) int64 {
	c.t.Helper()
	x, w := c.mustEntry(db), c.mustEntry(db+"-wal")
	if x.Version != w.Version {
		c.t.Fatalf("%s has version %d and its -wal %d", db, x.Version, w.Version)
	}
	return x.Version
}

// two are two computers with the same folder, level.
func two(t *testing.T, files map[string]string, opts ...deviceOption) (c *cluster, a, b *device) {
	t.Helper()
	c = newCluster(t)
	a = c.device("Alpha", contract.DeviceLaptop, append(opts, withFiles(files))...)
	a.flush()
	b = c.device("Beta", contract.DeviceLaptop, opts...)
	b.apply()
	b.flush()
	a.apply()
	return c, a, b
}

func TestDBOneCommit(t *testing.T) {
	c, a, b := two(t, map[string]string{"shop/readme.txt": "r", "shop/notes-wal": "an ordinary file", "shop/x-shm": "another"})
	a.putDB("shop/app.db", "1", "2")
	a.write("shop/app.db-journal", "\x00\x00\x00\x00\x00\x00\x00\x00 a change that is finished")
	n := len(a.st.requests())
	a.flush()
	if got := a.st.requests()[n:]; len(got) != 1 || !slices.Equal(requestPaths(got[0]), []string{"shop/app.db", "shop/app.db-wal"}) {
		t.Fatalf("sent %d commits: %+v", len(got), got)
	}
	v := c.sameVersion("shop/app.db")
	b.apply()
	b.holdsDB("shop/app.db", "1", "2")
	if got := b.names("shop"); !slices.Equal(got, []string{"app.db", "app.db-wal", "notes-wal", "readme.txt", "x-shm"}) {
		t.Fatalf("Beta has %q", got)
	}

	a.tick()
	a.write("shop/app.db-wal", walText("1", "2, 3")) // one of the two changed
	a.flush()
	if now := c.sameVersion("shop/app.db"); now == v {
		t.Fatal("the change of the -wal did not go up")
	}
	b.apply()
	b.holdsDB("shop/app.db", "1", "2, 3")

	n = len(a.st.requests())
	a.putDB("shop/app.db", "1, 2, 3", "")
	a.write("shop/app.db-wal", "") // Apple's SQLite leaves an empty one
	a.flush()
	if got := a.st.requests()[n:]; len(got) != 1 || !slices.Equal(requestPaths(got[0]), []string{"shop/app.db", "shop/app.db-wal"}) {
		t.Fatalf("sent %d commits: %+v", len(got), got)
	}
	c.noEntry("shop/app.db-wal")
	b.apply()
	b.holdsDB("shop/app.db", "1, 2, 3", "")
	n = len(a.st.requests()) + len(b.st.requests())
	a.rescan()
	b.rescan()
	if now := len(a.st.requests()) + len(b.st.requests()); now != n {
		t.Fatalf("%d commits while nothing changed", now-n)
	}
	a.remove("shop/app.db")
	a.remove("shop/app.db-wal")
	a.remove("shop/app.db-shm")
	a.remove("shop/app.db-journal")
	b.write("shop/app.db-shm", "left behind")
	a.flush()
	b.apply()
	b.rescan()
	if got := b.names("shop"); !slices.Equal(got, []string{"notes-wal", "readme.txt", "x-shm"}) {
		t.Fatalf("after the delete Beta has %q", got)
	}
}

// A Flush that names one of the two takes both along, before the rest.
func TestDBFlushFirst(t *testing.T) {
	db, other := []string{"shop/app.db", "shop/app.db-wal"}, []string{"shop/readme.txt"}
	for first, want := range map[string][][]string{db[0]: {db, other}, db[1]: {db, other}, other[0]: {other, db}} {
		t.Run(first, func(t *testing.T) {
			_, a, _ := two(t, map[string]string{other[0]: "r"})
			a.putDB(db[0], "1", "2")
			a.write(other[0], "another")
			n := len(a.st.requests())
			if _, err := a.s.Flush(testCtx(t), testNS, first); err != nil {
				t.Fatal(err)
			}
			var got [][]string
			for _, commit := range a.st.requests()[n:] {
				got = append(got, requestPaths(commit))
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("sent %q, want %q", got, want)
			}
		})
	}
}

// No limit of a commit parts a database from its -wal, also with 200 MB, and neither does the halving of one that is too large.
func TestDBBig(t *testing.T) {
	put := func(p string, size int64) change {
		return change{path: p, op: contract.OpPut, kind: contract.EntryFile, digest: Digest{Size: size}}
	}
	for _, big := range []int64{1, 200 << 20} {
		for ahead := range 4 {
			var list []change
			for i := range contract.CommitMaxChanges - 2 + ahead {
				list = append(list, put(fmt.Sprintf("a/%05d", i), 1))
			}
			list = append(list, put("b/app.db", big), put("b/app.db-journal2", 1), put("b/app.db-wal", big), put("c", 1))
			n := 0
			for _, b := range cutBatches(list) {
				if n += len(b); len(b) > contract.CommitMaxChanges {
					t.Errorf("a commit with %d changes", len(b))
				}
				x := slices.IndexFunc(b, func(c change) bool { return c.path == "b/app.db" })
				if w := slices.IndexFunc(b, func(c change) bool { return c.path == "b/app.db-wal" }); (x < 0) != (w < 0) {
					t.Errorf("%d ahead, %d bytes: a commit parts the database from its -wal", ahead, big)
				}
			}
			if n != len(list) {
				t.Errorf("%d of %d changes", n, len(list))
			}
		}
	}
	pair := []change{put("app.db", 1), put("app.db-wal", 1)}
	if halfOf(pair) != 0 || halfOf(append(pair, put("b", 1))) != 2 || halfOf([]change{put("a", 1), put("b", 1)}) != 1 {
		t.Error("the halving parts a database from its -wal")
	}

	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.st.mu.Lock()
	a.st.onCommit = func(req contract.CommitRequest) error {
		if len(req.Changes) > 2 {
			return contract.NewError(contract.CodeTooLarge, "too large")
		}
		return nil
	}
	a.st.mu.Unlock()
	for _, p := range []string{"a.txt", "app.db-a", "b.txt", "c.txt", "d.txt"} {
		a.write(p, p)
	}
	a.putDB("app.db", "1", "2")
	a.flush()
	c.sameVersion("app.db")
}

func TestDBInUseUp(t *testing.T) {
	c, a, b := two(t, nil)
	a.putDB("app.db", "1", "2")
	closes := a.opens("app.db")
	a.write("other.txt", "goes on")
	a.flush()
	c.noEntry("app.db")
	c.noEntry("app.db-wal")
	c.mustEntry("other.txt")
	if got := a.s.PendingPaths(testNS); !slices.Contains(got, "app.db") {
		t.Fatalf("pending: %q", got)
	}
	closes()
	a.flush()
	c.sameVersion("app.db")
	if got := a.s.PendingPaths(testNS); len(got) != 0 {
		t.Fatalf("pending: %q", got)
	}
	b.apply()
	b.holdsDB("app.db", "1", "2")

	// A change that is not finished: a program was killed in the middle.
	a.putDB("app.db", "1, half", "")
	a.write("app.db-journal", dbJournalMagic+"how it was")
	a.flush()
	if got := c.remoteContent("app.db"); got != dbText("1") {
		t.Fatalf("sent %q", rowsOf(got))
	}
	a.remove("app.db-journal")
	a.flush()
	c.noEntry("app.db-wal")

	// Opened, or written, between the look and the commit.
	for _, how := range []string{"opened", "written"} {
		a.putDB("app.db", how, "more")
		closes := func() {}
		done := false
		a.st.mu.Lock()
		a.st.onMissing = func() {
			if done {
				return
			}
			if done = true; how == "opened" {
				closes = a.opens("app.db")
				return
			}
			a.write("app.db-wal", walText(how, "more and more"))
		}
		a.st.mu.Unlock()
		n := len(a.st.requests())
		a.flush()
		for _, req := range a.st.requests()[n:] {
			if got := requestPaths(req); len(got) != 2 {
				t.Fatalf("%s: sent %q", how, got)
			}
		}
		if how == "opened" && len(a.st.requests()) != n {
			t.Fatal("it was sent while a program had it open")
		}
		closes()
		a.flush()
		c.sameVersion("app.db")
		if got := c.remoteContent("app.db"); got != dbText(how) {
			t.Fatalf("%s: the router has %q", how, rowsOf(got))
		}
	}
}

// What waits because a program has a database open says so: a start on another machine goes on without it, as without no other file.
func TestDBUnsentSaysSo(t *testing.T) {
	_, a, _ := two(t, nil)
	a.putDB("app.db", "1", "2")
	closes := a.opens("app.db")
	a.flush()
	a.wantUnsent("app.db 1024 moving database, app.db-wal 16 moving database")
	closes()
	a.flush()
	a.wantUnsent("")

	a.putDB("app.db", "2", "3")
	a.onMissingCheck(func() { a.onMissingCheck(nil); closes = a.opens("app.db") }) // between the look and the commit
	a.flush()
	a.wantUnsent("app.db 1024 moving database, app.db-wal 16 moving database")
	closes()
	a.flush()
	a.wantUnsent("")

	a.putDB("app.db", "3", "4")
	closes = a.opens("app.db")
	e := a.s.engine(testNS)
	if err := e.call(testCtx(t), func(context.Context) error { // between the look and the changes that come of it
		if got := e.wholeSets([]change{*e.putOf("app.db", "app.db"), *e.putOf("app.db-wal", "app.db-wal")}); len(got) != 0 {
			t.Errorf("sent %+v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.wantUnsent("app.db 1024 moving database, app.db-wal 16 moving database")
	closes()
}

func TestDBInUseDown(t *testing.T) {
	_, a, b := two(t, nil)
	a.putDB("app.db", "1", "2")
	a.flush()
	b.apply()
	closes := b.opens("app.db")
	a.putDB("app.db", "1, 2", "3")
	a.write("other.txt", "arrives")
	a.flush()
	b.apply()
	b.holdsDB("app.db", "1", "2")
	b.mustRead("other.txt", "arrives")
	closes()
	eventually(t, time.Minute, "the version that waited", func() bool {
		b.apply()
		x, _ := b.read("app.db")
		return rowsOf(x) == "1, 2"
	})
	b.holdsDB("app.db", "1, 2", "3")

	closes = b.opens("app.db")
	a.remove("app.db")
	a.remove("app.db-wal")
	a.remove("app.db-shm")
	a.flush()
	b.apply()
	b.holdsDB("app.db", "1, 2", "3")
	closes()
	eventually(t, time.Minute, "the delete that waited", func() bool { b.apply(); return !b.exists("app.db") })
	b.rescan()
	if got := b.names(""); !slices.Equal(got, []string{"other.txt"}) {
		t.Fatalf("Beta has %q", got)
	}
	a.apply()
	if a.exists("app.db") {
		t.Fatal("the deleted database came back")
	}
}

// dbWarnings are the warnings about databases, which have the word that the page needs.
func (d *device) dbWarnings() (out []string) {
	d.t.Helper()
	for _, w := range d.warnings(contract.WarnUnsafePath) {
		if w.Details["rule"] != "in_use" || w.Details["database"] != true {
			d.t.Fatalf("a warning %+v", w)
		}
		out = append(out, w.Details["path"].(string))
	}
	slices.Sort(out)
	return out
}

func (r *retryRig) applied() (applied, feed int64) {
	r.t.Helper()
	if err := r.e.call(r.ctx, func(context.Context) error { applied, feed = r.e.appliedSeq(), r.e.feedPos; return nil }); err != nil {
		r.t.Fatal(err)
	}
	return applied, feed
}

// tells brings the head of the router to the device.
func (r *retryRig) hears() { r.d.s.OnHead(testNS, r.c.base.Head(testNS)); r.settle() }

// The app stays open: the position moves on after the fifth try, a put and a delete alike, and it comes when the app closes,
// also after a restart.
func TestDBAppStaysOpen(t *testing.T) {
	for _, tc := range []struct {
		name    string
		restart bool
		delete  bool
		leftOut bool
	}{{name: "put"}, {name: "put, restart", restart: true}, {name: "delete", delete: true}, {name: "delete, restart", restart: true, delete: true},
		{name: "a rule leaves it out", leftOut: true}} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			a.putDB("app.db", "1", "2")
			a.flush()
			r := newRetryRigIn(t, c, "Beta", contract.DeviceLaptop)
			r.d.flush()
			r.d.holdsDB("app.db", "1", "2")
			closes := r.d.opens("app.db")
			if tc.delete {
				a.remove("app.db")
				a.remove("app.db-wal")
			} else {
				a.putDB("app.db", "1, 2", "") // an ordinary close: a new database, and the delete of its -wal
			}
			a.flush()
			r.hears()
			r.advance(5*time.Second, time.Second)
			if applied, feed := r.applied(); applied >= feed || len(r.d.dbWarnings()) != 0 {
				t.Fatalf("after 5 seconds: applied %d of %d, warnings %q", applied, feed, r.d.dbWarnings())
			}
			a.write("other.txt", "arrives")
			a.flush()
			r.hears()
			r.until("the other file", time.Second, time.Minute, func() bool { return r.d.exists("other.txt") })
			r.until("the position", time.Second, 2*time.Minute, func() bool { applied, feed := r.applied(); return applied == feed })
			if got := r.d.dbWarnings(); !slices.Equal(got, []string{"app.db"}) {
				t.Fatalf("warnings %q", got)
			}
			r.d.holdsDB("app.db", "1", "2")
			if tc.restart {
				r.d.restart()
				r.e = r.d.s.engine(testNS)
				r.advance(3*time.Minute, 10*time.Second)
				if got := r.d.dbWarnings(); !slices.Equal(got, []string{"app.db"}) {
					t.Fatalf("after the restart: warnings %q", got)
				}
				r.d.holdsDB("app.db", "1", "2")
			}
			if tc.leftOut {
				r.edit(".lunafoldignore", "app.db\n")
				r.advance(2*time.Minute, 5*time.Second)
				if got, waits := r.d.dbWarnings(), r.d.s.PendingPaths(testNS); len(got)+len(waits) != 0 {
					t.Fatalf("left out: warnings %q, pending %q", got, waits)
				}
				closes()
				r.advance(2*time.Minute, 5*time.Second)
				r.d.holdsDB("app.db", "1", "2")
				return
			}
			closes()
			r.until("the change that waited", 5*time.Second, contract.RootLookIntervalMs*time.Millisecond+20*time.Second, func() bool {
				x, ok := r.d.read("app.db")
				return tc.delete && !ok || !tc.delete && rowsOf(x) == "1, 2"
			})
			r.settle()
			if got := r.d.dbWarnings(); len(got) != 0 {
				t.Fatalf("warnings %q", got)
			}
			if !tc.delete {
				r.d.holdsDB("app.db", "1, 2", "")
			}
			r.d.noMixture()
			if got := r.d.conflictCopies("", "app.db"); len(got) != 0 {
				t.Fatalf("copies %q", got)
			}
		})
	}
}

// A program that was killed changed no file: its database still goes within a minute, in both directions.
func TestDBFreeAgain(t *testing.T) {
	c := newCluster(t)
	r := newRig(t, c)
	r.d.putDB("app.db", "1", "2")
	closes := r.d.opens("app.db")
	r.e.notify([]string{"app.db", "app.db-wal"}, false)
	r.advance(3*time.Minute, 5*time.Second)
	c.noEntry("app.db")
	closes()
	r.until("it to go up", 5*time.Second, 70*time.Second, func() bool { return r.committed("app.db") })
	c.sameVersion("app.db")

	closes = r.d.opens("app.db")
	c.commitAs("dev_other", "Other", c.fileChange("app.db", dbText("3"), contract.BaseVersion(c.mustEntry("app.db").Version)),
		c.fileChange("app.db-wal", walText("3", "4"), contract.BaseVersion(c.mustEntry("app.db").Version)))
	r.hears()
	r.advance(3*time.Minute, 5*time.Second)
	r.d.holdsDB("app.db", "1", "2")
	closes()
	r.until("it to come", 5*time.Second, 70*time.Second, func() bool { x, _ := r.d.read("app.db"); return rowsOf(x) == "3" })
	r.d.holdsDB("app.db", "3", "4")
}

// An app that opens and closes the database all day has it open at every last look. That costs a download a minute, no more, and
// holds nothing else up. What the app writes is not sent meanwhile, for the router would refuse it, and is one copy at the end.
func TestDBAppComesAndGoes(t *testing.T) {
	c := newCluster(t)
	r := newRig(t, c)
	r.d.putDB("app.db", "1", "")
	r.d.flush()
	version, sent := c.mustEntry("app.db").Version, len(r.d.st.requests())
	var downloads atomic.Int64
	r.d.st.mu.Lock()
	r.d.st.onGetBlob = func(string) error {
		downloads.Add(1)
		r.d.write("app.db-journal", dbJournalMagic+"a change that the app began")
		return nil
	}
	r.d.st.mu.Unlock()
	c.commitAs("dev_other", "Other", c.fileChange("app.db", dbText("2"), contract.BaseVersion(version)))
	r.hears()
	last := ""
	for i := range 10 * 60 {
		if r.d.exists("app.db-journal") {
			r.settle() // the change that began while the version was on its way was seen
			last = fmt.Sprintf("1, app %d", i)
			r.d.write("app.db", dbText(last))
			r.d.remove("app.db-journal")
			r.e.notify([]string{"app.db", "app.db-journal"}, false)
		}
		if r.advance(time.Second, time.Second); i == 60 {
			if applied, feed := r.applied(); applied != feed {
				t.Fatalf("after a minute: applied %d of %d", applied, feed)
			}
		}
	}
	if n := downloads.Load(); n < 5 || n > 20 {
		t.Errorf("%d downloads in 10 minutes", n)
	}
	if n := len(r.d.st.requests()); n != sent {
		t.Errorf("%d commits that the router refuses", n-sent)
	}
	if got := r.d.dbWarnings(); !slices.Equal(got, []string{"app.db"}) {
		t.Errorf("warnings %q", got)
	}
	r.d.st.mu.Lock()
	r.d.st.onGetBlob = nil
	r.d.st.mu.Unlock()
	r.until("the version that waited", time.Second, 70*time.Second, func() bool { x, _ := r.d.read("app.db"); return rowsOf(x) == "2" })
	copies := r.d.conflictCopies("", "app.db")
	if len(copies) != 1 {
		t.Fatalf("copies %q", copies)
	}
	r.d.holdsDB(copies[0], last, "")
	r.until("the copy to go up", time.Second, 10*time.Second, func() bool { return r.committed(copies[0]) })
	if got := r.d.dbWarnings(); len(got) != 0 {
		t.Fatalf("warnings %q", got)
	}
}

func newRig(t *testing.T, c *cluster) *retryRig {
	return newRetryRigIn(t, c, "Alpha", contract.DeviceLaptop)
}

// An hour with an app that is open, and a change on each side: one warning, no request, and no loop that spins.
func TestDBLockedForAnHour(t *testing.T) {
	c := newCluster(t)
	r := newRig(t, c)
	r.d.putDB("app.db", "1", "")
	r.d.putDB("own.db", "1", "")
	r.d.flush()
	closes, closesOwn := r.d.opens("app.db"), r.d.opens("own.db")
	r.d.write("own.db-wal", walText("1", "2"))
	r.e.notify([]string{"own.db-wal"}, false)
	c.commitAs("dev_other", "Other", c.fileChange("app.db", dbText("3"), contract.BaseVersion(c.mustEntry("app.db").Version)))
	r.hears()
	r.advance(5*time.Minute, 5*time.Second)
	if got := r.d.dbWarnings(); !slices.Equal(got, []string{"app.db"}) {
		t.Fatalf("after five minutes: warnings %q", got)
	}
	asked := 0
	r.d.st.mu.Lock()
	r.d.st.onAsk = func() error { asked++; return nil }
	r.d.st.mu.Unlock()
	turns := 0
	r.d.onLook = func() { turns++ }
	r.advance(50*time.Minute, 5*time.Second)
	if got := r.d.dbWarnings(); !slices.Equal(got, []string{"app.db", "own.db"}) {
		t.Fatalf("after an hour: warnings %q", got)
	}
	if asked != 0 || turns > 1 {
		t.Fatalf("%d requests and %d looks at the whole tree in 50 minutes", asked, turns)
	}
	r.edit("other.txt", "syncs on")
	r.until("the other file", time.Second, time.Minute, func() bool { return r.committed("other.txt") })
	closes()
	closesOwn()
	r.until("both", 5*time.Second, 80*time.Second, func() bool {
		x, _ := r.d.read("app.db")
		return rowsOf(x) == "3" && r.committed("own.db-wal")
	})
	c.sameVersion("own.db")
	if got := r.d.dbWarnings(); len(got) != 0 {
		t.Fatalf("warnings %q", got)
	}
}

// A landing that is cut off after each of its steps: the folder and what the device knows are kept as they are right then,
// the device reaches the router no more, and when it starts from there it ends where the others do.
func TestDBKilledInALanding(t *testing.T) {
	for _, tc := range []struct{ own, command bool }{{}, {own: true}, {own: true, command: true}} {
		t.Run(fmt.Sprintf("own change %v, the other version is a command's %v", tc.own, tc.command), func(t *testing.T) {
			steps := 1
			for i := 0; i < steps; i++ {
				t.Run(fmt.Sprintf("step %d", i), func(t *testing.T) { steps = max(steps, killedAt(t, i, tc.own, tc.command)) })
			}
			if steps < 4 {
				t.Fatalf("only %d steps", steps)
			}
		})
	}
}

// killedAt cuts a landing off after its step at (0 is the first) and returns how many steps it took. own: this device changed the
// database too. command: it started the command that made the other version, so the one here keeps its name.
func killedAt(t *testing.T, at int, own, command bool) (steps int) {
	sees := trace(t)
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.putDB("app.db", "1", "2")
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop)
	b.flush()
	if command {
		b.startsOn(a.id, "")
	}
	a.putDB("app.db", "1, 2", "3")
	a.flush()
	a.stop() // what it does would count, too
	if own {
		b.putDB("app.db", "1, 2, own", "own more")
	}
	cut, step := t.TempDir(), ""
	files, state := filepath.Join(cut, "files"), filepath.Join(cut, "state")
	var mu gosync.Mutex // the downloads run side by side
	look := func(op, p string) {
		if op != "rename" && op != "remove" && op != "save" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if steps++; steps == at+1 {
			step = op + " " + p
			linkFiles(t, b.root, files)
			if err := os.CopyFS(state, os.DirFS(b.stateDir)); err != nil {
				t.Error(err)
			}
			b.st.mu.Lock()
			b.st.onAsk = routerDown
			b.st.mu.Unlock()
		}
	}
	sees.Store(&look)
	ctx, cancel := context.WithTimeout(testCtx(t), 5*time.Second)
	defer cancel()
	_, _ = b.s.Apply(ctx, testNS)
	b.stop()
	sees.Store(nil)
	if step == "" {
		t.Skipf("%d steps in this run", steps)
	}
	t.Logf("after %s", step)

	d := b
	for _, p := range d.names("") {
		if err := os.Remove(d.abs(p)); err != nil {
			t.Fatal(err)
		}
	}
	linkFiles(t, files, d.root)
	d.stateDir, d.stopped = state, false
	d.st.mu.Lock()
	d.st.onAsk = nil
	d.st.mu.Unlock()
	d.noMixtureOrGone(own && !command)
	x0, _ := d.read("app.db")
	w0, _ := d.read("app.db-wal")
	t.Logf("names %q, rows %q, -wal %q", d.names(""), rowsOf(x0), w0)
	d.start()
	defer d.stop()
	d.apply()
	d.flush()
	d.rescan()
	d.noMixture()
	mine, theirs, writer := [2]string{"1, 2, own", "own more"}, [2]string{"1, 2", "3"}, "Beta"
	if command {
		mine, theirs, writer = theirs, mine, "Alpha" // theirs is what has the name in the end, and mine lies beside it
	}
	d.holdsDB("app.db", theirs[0], theirs[1])
	copies := slices.DeleteFunc(d.names(""), func(n string) bool { return !strings.Contains(n, "(conflict from") })
	if want := map[bool]int{false: 0, true: 2}[own]; len(copies) != want {
		x, _ := d.read(copies[0])
		w, _ := d.read(copies[len(copies)-1])
		t.Fatalf("copies %q: %q and %q", copies, rowsOf(x), w)
	}
	if own {
		d.holdsDB(copies[0], mine[0], mine[1])
		if !strings.Contains(copies[0], "(conflict from "+writer+" ") {
			t.Errorf("the copy is %q", copies[0])
		}
	}
	a.start()
	a.apply()
	a.holdsDB("app.db", theirs[0], theirs[1])
	if a.noMixture(); own {
		a.holdsDB(copies[0], mine[0], mine[1])
	}
	return steps
}

// noMixtureOrGone is noMixture for the moment of a kill: with a change of its own the conflict copy may have only its database yet.
func (d *device) noMixtureOrGone(own bool) {
	d.t.Helper()
	if x, ok := d.read("app.db"); ok {
		if wal, _ := d.read("app.db-wal"); wal != "" && !strings.HasPrefix(wal, "wal for "+rowsOf(x)+"\n") {
			d.t.Errorf("a new database beside an old -wal: %q and %q", rowsOf(x), wal)
		}
	} else if !own {
		d.t.Error("the database was gone for a moment")
	}
}

// trace returns a switch for what sees what the engines do on the disk. It is called before any device starts.
func trace(t *testing.T) *atomic.Pointer[func(op, p string)] {
	t.Helper()
	fn := &atomic.Pointer[func(op, p string)]{}
	fsTrace = func(op, p string) {
		if fn := fn.Load(); fn != nil {
			(*fn)(op, p)
		}
	}
	t.Cleanup(func() { fsTrace = nil }) // after the devices stopped
	return fn
}

// linkFiles gives each file of folder from the same name in folder to: the very file, which stays as it is when another one takes
// its place in from.
func linkFiles(t *testing.T, from, to string) {
	t.Helper()
	list, err := os.ReadDir(from)
	if err := errors.Join(err, os.MkdirAll(to, 0o755)); err != nil {
		t.Fatal(err)
	}
	for _, en := range list {
		if err := os.Link(filepath.Join(from, en.Name()), filepath.Join(to, en.Name())); err != nil && !strings.HasPrefix(en.Name(), tmpPrefix) {
			t.Error(err) // a temporary file can be gone by now
		}
	}
}

// Somebody restores an older version of the database in the web app: it stands beside a -wal of another one there. No device writes
// that -wal, and it goes, so a rename of the folder cannot bring the two together.
func TestDBRestored(t *testing.T) {
	withoutBook(t, "a restore on the page")
	c, a, b := two(t, nil)
	a.putDB("shop/app.db", "1", "")
	a.flush()
	a.putDB("shop/app.db", "1, 2", "3")
	a.flush()
	b.apply()
	b.holdsDB("shop/app.db", "1, 2", "3")
	c.commitAs("web", "Web", c.fileChange("shop/app.db", dbText("1"), contract.BaseVersion(c.mustEntry("shop/app.db").Version)))

	fresh := c.device("Gamma", contract.DeviceLaptop) // before one of the others looked
	fresh.apply()
	fresh.noMixture()
	fresh.holdsDB("shop/app.db", "1", "")
	fresh.flush()
	c.noEntry("shop/app.db-wal")
	for _, d := range []*device{a, b} {
		d.apply()
		d.holdsDB("shop/app.db", "1", "")
		d.flush()
		d.flush()
		d.holdsDB("shop/app.db", "1", "")
		if got := d.conflictCopies("shop", "app.db"); len(got) != 0 {
			t.Fatalf("%s: copies %q", d.name, got)
		}
	}
	fresh.mv("shop", "store")
	fresh.flush()
	last := c.device("Delta", contract.DeviceLaptop)
	for _, d := range []*device{a, b, last} {
		d.apply()
		d.holdsDB("store/app.db", "1", "")
		d.noMixture()
	}
}

func TestDBBothChanged(t *testing.T) {
	for _, name := range []string{"app.db", "history", strings.Repeat("n", 200) + ".sqlite3"} {
		for _, wals := range [][2]string{{"a more", "b more"}, {"a more", ""}, {"", "b more"}} {
			for _, first := range []string{"apply", "flush", "commit"} { // b hears of it before its own scan, or from the answer to its commit
				t.Run(fmt.Sprintf("%.8s %q %s", name, wals, first), func(t *testing.T) {
					c, a, b := two(t, nil)
					a.putDB(name, "1", "2")
					a.flush()
					b.apply()
					a.putDB(name, "from a", wals[0])
					b.putDB(name, "from b", wals[1])
					b.keepsDB(name)
					b.st.mu.Lock()
					b.st.onCommit = func(contract.CommitRequest) error { a.flush(); return nil }
					b.st.mu.Unlock()
					if first != "commit" {
						a.flush()
					}
					if first == "apply" {
						b.apply()
					}
					b.flush()
					b.flush()
					b.holdsDB(name, "from a", wals[0])
					for _, d := range []*device{a, b} {
						d.apply()
						d.holdsDB(name, "from a", wals[0])
						d.noMixture()
						var copies []string
						for _, n := range d.names("") {
							if strings.Contains(n, "(conflict from") && !strings.HasSuffix(n, "-wal") {
								copies = append(copies, n)
							}
						}
						if len(copies) != 1 {
							t.Fatalf("%s: copies %q of %q", d.name, copies, d.names(""))
						}
						d.holdsDB(copies[0], "from b", wals[1])
						if got, want := b.s.Conflicts(testNS), (contract.FlushConflict{Path: name, Copy: copies[0]}); len(got) != 1 || got[0] != want {
							t.Fatalf("the next flush names %+v, want %+v", got, want)
						}
					}
					if got := append(b.warnings(contract.WarnUnsafePath), b.warnings(contract.WarnDeleteKept)...); len(got) != 0 {
						t.Fatalf("warnings %+v", got)
					}
					_ = c
				})
			}
		}
	}
}

// keepsDB fails the test when the database rel is not here while something is on its way: an app that finds none makes an empty one.
func (d *device) keepsDB(rel string) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	d.st.onGetBlob = func(string) error {
		if !d.exists(rel) {
			d.t.Errorf("%s: %s is not here during a download", d.name, rel)
		}
		return nil
	}
}

// An app opens the new version in the moment before its -wal is there, and writes one of its own. What it wrote is on half of that
// version: it becomes a copy, and the version comes whole.
func TestDBOpenedTooEarly(t *testing.T) {
	sees := trace(t)
	_, a, b := two(t, nil)
	a.putDB("app.db", "1", "2")
	a.flush()
	b.apply()
	a.putDB("app.db", "1, 2", "3")
	a.flush()
	a.stop() // it would count, too
	b.keepsDB("app.db")
	opened := false
	open := func(op, p string) {
		if x, _ := b.read("app.db"); op == "rename" && !opened && rowsOf(x) == "1, 2" {
			opened = true
			b.write("app.db-wal", walText("1, 2", "of the app"))
		}
	}
	sees.Store(&open)
	b.apply()
	sees.Store(nil)
	if !opened {
		t.Fatal("the new version did not come")
	}
	eventually(t, time.Minute, "the whole version", func() bool {
		b.flush()
		wal, _ := b.read("app.db-wal")
		return wal == walText("1, 2", "3")
	})
	b.holdsDB("app.db", "1, 2", "3")
	b.noMixture()
	copies := slices.DeleteFunc(b.names(""), func(n string) bool { return !strings.Contains(n, "(conflict from") })
	if len(copies) != 2 {
		t.Fatalf("copies %q", copies)
	}
	b.holdsDB(copies[0], "1, 2", "of the app")
	a.start()
	a.apply()
	a.holdsDB("app.db", "1, 2", "3")
	a.holdsDB(copies[0], "1, 2", "of the app")
}

// The router has a -wal and no database: somebody deleted that one alone. The -wal of a new database takes its place.
func TestDBWalAlone(t *testing.T) {
	withoutBook(t, "the page writes a -wal by itself")
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	c.commitAs("web", "Web", c.fileChange("app.db-wal", walText("0", "left behind"), contract.BaseAbsent()))
	a.putDB("app.db", "1", "2")
	asked := 0
	a.st.mu.Lock()
	a.st.onAsk = func() error { asked++; return nil }
	a.st.mu.Unlock()
	for range 3 {
		a.flush()
	}
	c.sameVersion("app.db")
	if got := c.remoteContent("app.db-wal"); got != walText("1", "2") {
		t.Fatalf("the router has %q", got)
	}
	a.holdsDB("app.db", "1", "2")
	if n := len(a.names("")); n != 3 || asked > 20 { // app.db, -wal, -shm
		t.Fatalf("%d files, %d requests", n, asked)
	}
}

// Only the -wal changed on one side: still the whole set is one version.
func TestDBOneHalfChangedOnEachSide(t *testing.T) {
	_, a, b := two(t, nil)
	a.putDB("app.db", "1", "2")
	a.flush()
	b.apply()
	a.tick()
	a.write("app.db-wal", walText("1", "2, from a"))
	b.write("app.db-wal", walText("1", "2, from b"))
	a.flush()
	b.flush()
	b.flush()
	b.holdsDB("app.db", "1", "2, from a")
	copies := slices.DeleteFunc(b.names(""), func(n string) bool { return !strings.Contains(n, "(conflict from") })
	if len(copies) != 2 {
		t.Fatalf("copies %q", copies)
	}
	b.holdsDB(copies[0], "1", "2, from b")
	b.noMixture()
}

// A device that has the database without a record, as after a restore of the computer, makes no copy of what is the same.
func TestDBSameOnBoth(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.putDB("app.db", "1", "2")
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop, withFiles(map[string]string{"app.db": dbText("1"), "app.db-wal": walText("1", "2")}))
	b.flush()
	if got := b.names(""); !slices.Equal(got, []string{"app.db", "app.db-wal"}) {
		t.Fatalf("Beta has %q", got)
	}
}

func TestDBServerFolder(t *testing.T) {
	c, a, b := two(t, nil)
	stays := map[string]string{
		"shop/pgdata/PG_VERSION": "17", "shop/pgdata/global/pg_control": "c", "shop/pgdata/base/1/PG_VERSION": "17", "shop/pgdata/base/1/123": "rows",
		"shop/pgdata/postgresql.conf": "conf", "shop/mysql/ibdata1": "i", "shop/mysql/shop/items.ibd": "rows",
		"shop/mongo/WiredTiger": "w", "shop/mongo/WiredTiger.wt": "w", "shop/mongo/collection-0.wt": "rows",
		"shop/redis/appendonlydir/appendonly.aof.manifest": "file appendonly.aof.1.incr.aof seq 1 type i", "shop/redis/appendonlydir/appendonly.aof.1.incr.aof": "rows",
		"here/WiredTiger": "w", "here/WiredTiger.wt": "w", "here/main.py": "mongod --dbpath .",
	}
	goes := map[string]string{ // the same names, and no server
		"tool/.git/HEAD": "ref: refs/heads/main\n", "tool/PG_VERSION": "17", "tool/global/pg_control": "a test of a tool",
		"ibdata1": "in the linked folder itself", "shop/redis/dump.rdb": "a whole copy",
		"infra/PG_VERSION": "18.1", "infra/base/kustomization.yaml": "resources: []", "infra/README.md": "r",
		"notes/WiredTiger/how.md": "how it works", "notes/WiredTiger.wt": "w", "notes/main.go": "package main",
		"tools/ibdata1/README.md": "a reader for it", "tools/a.go": "package a", "tools/appendonlydir/a.go": "package appendonlydir",
	}
	for p, text := range stays {
		a.write(p, text)
	}
	for p, text := range goes {
		a.write(p, text)
	}
	a.flush()
	b.apply()
	for p, text := range goes {
		b.mustRead(p, text)
	}
	for p := range stays {
		c.noEntry(p)
	}
	a.wantUnsent("here/ 0 held database, shop/mongo/ 0 held database, shop/mysql/ 0 held database, shop/pgdata/ 0 held database, " +
		"shop/redis/appendonlydir/ 0 held database")
	n := len(a.st.requests())
	a.write("shop/pgdata/base/1/123", "more rows") // the watcher names a file deep in it
	a.s.engine(testNS).notify([]string{"shop/pgdata/base/1/123", "shop/pgdata/base/1"}, false)
	a.write("shop/new.txt", "n")
	a.flush()
	c.mustEntry("shop/new.txt")
	for _, req := range a.st.requests()[n:] { // the round of the watcher may have seen the new file already
		if got := requestPaths(req); !slices.Equal(got, []string{"shop/new.txt"}) {
			t.Fatalf("sent %q", got)
		}
	}

	// A folder becomes one while it syncs: it stops, and nothing is deleted anywhere.
	a.write("data/readme.txt", "r")
	a.write("data/base/x", "x")
	a.flush()
	b.apply()
	a.write("data/PG_VERSION", "17")
	a.write("data/global/pg_control", "c")
	a.write("data/base/x", "x, changed")
	a.flush()
	a.rescan()
	b.apply()
	b.mustRead("data/readme.txt", "r")
	b.mustRead("data/base/x", "x")
	b.write("data/readme.txt", "r, from b")
	b.flush()
	a.restart()
	a.apply()
	a.mustRead("data/readme.txt", "r")
	if len(a.conflictCopies("data", "readme.txt")) != 0 {
		t.Fatal("a copy in the folder of a server")
	}
	a.remove("data/PG_VERSION")
	a.flush()
	a.flush()
	a.mustRead("data/readme.txt", "r, from b")
	if got := a.conflictCopies("data/base", "x"); len(got) != 1 || c.remoteContent("data/base/"+got[0]) != "x, changed" { // as after a line of .gitignore that went
		t.Fatalf("it does not sync again: %q", got)
	}
}

// What another computer did meanwhile is here before the first look after a start. Nothing of it is written into the folder of a server or
// deleted there, neither in one that was known before nor in one where the server began while Lunafold was off.
func TestDBServerFolderBeforeTheFirstLook(t *testing.T) {
	_, a, b := two(t, map[string]string{"known/readme.txt": "r", "known/base/x": "x", "new/readme.txt": "r", "new/base/x": "x"})
	serves := func(dir string) {
		a.write(dir+"/PG_VERSION", "17")
		a.write(dir+"/global/pg_control", "c")
	}
	serves("known")
	a.flush()
	a.stop()
	serves("new")
	for _, dir := range []string{"known", "new"} {
		b.write(dir+"/readme.txt", "r, from b")
		b.write(dir+"/base/y", "y, from b")
		b.remove(dir + "/base/x")
	}
	welcome, _ := a.router.Welcome()
	welcome.Heads = map[string]int64{testNS: b.flush()}
	a.router.SetWelcome(welcome)
	a.begin()
	a.apply()
	for _, dir := range []string{"known", "new"} {
		a.mustRead(dir+"/readme.txt", "r")
		a.mustRead(dir+"/base/x", "x")
		if a.exists(dir+"/base/y") || len(a.conflictCopies(dir, "readme.txt")) != 0 {
			t.Errorf("%s: a file of another computer in the folder of a server", dir)
		}
	}
	a.flush()
	a.wantUnsent("known/ 0 held database, new/ 0 held database")
	b.apply()
	b.mustRead("new/readme.txt", "r, from b")
	b.mustRead("known/base/y", "y, from b")
}

// A repository can hold the folder of a server as test data. It syncs like the rest of it, else git would say on every other computer that
// the files were deleted.
func TestDBServerFolderInGit(t *testing.T) {
	_, a, b := two(t, nil)
	files := []string{"pg/PG_VERSION", "pg/global/pg_control", "pg/base/1/1259", "mysql/ibdata1", "mysql/load.sql", "mongo/WiredTiger", "mongo/WiredTiger.wt",
		"redis/appendonlydir/appendonly.aof.manifest", "redis/appendonlydir/appendonly.aof.1.incr.aof"}
	for _, p := range files {
		a.write("shop/testdata/"+p, p)
	}
	a.gitIn("shop", "init", "-q", "-b", "main")
	a.gitIn("shop", "add", "-A")
	a.write("shop/live/ibdata1", "nobody added this one")
	a.flush()
	b.apply()
	b.flush()
	for _, p := range files {
		b.mustRead("shop/testdata/"+p, p)
	}
	a.wantUnsent("shop/live/ 0 held database")
	b.wantUnsent("")
}

// A -wal that a line in .gitignore leaves out: half a database is not sent.
func TestDBWalLeftOut(t *testing.T) {
	c, a, _ := two(t, map[string]string{".gitignore": "*.db-wal\n"})
	a.putDB("app.db", "1", "2")
	a.flush()
	c.noEntry("app.db")
	a.putDB("app.db", "1, 2", "")
	a.flush()
	c.mustEntry("app.db")
	a.write(".gitignore", "*.db\n")
	a.flush()
	a.putDB("two.db", "1", "2")
	a.rescan() // the line that went
	a.flush()
	c.noEntry("two.db")
	c.noEntry("two.db-wal")
}

// A -wal went up before a line of .gitignore leaves it out. What an app writes afterwards is no conflict, and a database that did not
// change waits for nothing, for a start on another machine asks for what waits.
func TestDBWalIgnoredLater(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.putDB("app.db", "1", "2")
	a.flush()
	c.sameVersion("app.db")
	a.write(".gitignore", "*.db-wal\n")
	a.flush()
	closes := a.opens("app.db")
	a.tick()
	a.write("app.db-wal", walText("1", "2, 3"))
	a.flush()
	if got, whole := a.s.Unsent(testNS); len(got) != 0 || !whole || len(a.s.PendingPaths(testNS)) != 0 {
		t.Fatalf("unsent %+v, %v, pending %q", got, whole, a.s.PendingPaths(testNS))
	}
	closes()
	for _, rows := range []string{"1, 2, 3", "1, 2, 3, 4"} {
		a.putDB("app.db", rows, "") // it closes, and its -wal goes
		a.flush()
		a.flush()
		a.holdsDB("app.db", rows, "")
		if got := c.remoteContent("app.db"); got != dbText(rows) {
			t.Fatalf("the router has %q, want %q", rowsOf(got), rows)
		}
		c.noEntry("app.db-wal")
	}
	if got := a.conflictCopies("", "app.db"); len(got) != 0 {
		t.Fatalf("copies %q", got)
	}
	a.putDB("app.db", "1, 2, 3, 4, 5", "6") // half a database is not sent
	a.flush()
	if got := c.remoteContent("app.db"); got != dbText("1, 2, 3, 4") || !slices.Equal(a.s.PendingPaths(testNS), []string{"app.db"}) {
		t.Fatalf("the router has %q, pending %q", rowsOf(got), a.s.PendingPaths(testNS))
	}
}

// Many .gitignore files name the database and none of its parts. The three stay with it: the -wal of one computer beside the database
// of another one replaces its rows.
func TestDBLeftOutAsAWhole(t *testing.T) {
	c, a, b := two(t, map[string]string{".gitignore": "*.sqlite\n*.log\n"})
	b.putDB("db.sqlite", "of b", "")
	b.flush()
	a.putDB("db.sqlite", "of a", "more of a")
	a.write("db.sqlite-journal", dbJournalMagic+"how it was")
	a.write("notes.log", "an ordinary file")
	a.write("notes.log-wal", "and another")
	a.flush()
	if got := c.remotePaths(""); !slices.Equal(got, []string{".gitignore", "notes.log-wal"}) {
		t.Fatalf("the router has %q", got)
	}
	b.apply()
	b.holdsDB("db.sqlite", "of b", "")

	// The line comes later: what the others have stays as it is, also when the app here closed the database before the next look.
	for _, looks := range []bool{true, false} {
		db := fmt.Sprintf("later %v.db", looks)
		a.putDB(db, "1", "2")
		a.flush()
		b.apply()
		b.flush()
		a.write(".gitignore", "*.sqlite\n*.log\n*.db\n")
		if looks {
			a.flush()
		}
		a.putDB(db, "1, 2, 3", "")
		a.flush()
		c.sameVersion(db)
		b.apply()
		b.holdsDB(db, "1", "2")
		a.keepsDB(db)
		a.write(".gitignore", "*.sqlite\n*.log\n") // the line goes again: what was written meanwhile is a copy
		for end := time.Now().Add(10 * time.Second); len(a.conflictCopies("", db)) == 0 && time.Now().Before(end); {
			a.flush() // the older line counts until the file stood still
		}
		a.holdsDB(db, "1", "2")
		copies := a.conflictCopies("", db)
		if len(copies) != 1 {
			t.Fatalf("copies %q of %q", copies, a.names(""))
		}
		a.holdsDB(copies[0], "1, 2, 3", "")
	}
}

// Two folders that a scan never saw as databases, and names that only look like one.
func TestDBNames(t *testing.T) {
	for p, want := range map[string]struct {
		db   string
		part dbPart
	}{"a/x.db": {"a/x.db", dbMain}, "a/x.db-wal": {"a/x.db", dbWal}, "x-shm": {"x", dbShm}, "x-journal": {"x", dbJournal}, "-wal": {"-wal", dbMain}, "a/-wal": {"a/-wal", dbMain}, "x-wal/y": {"x-wal/y", dbMain}} {
		if db, part := dbOf(p); db != want.db || part != want.part {
			t.Errorf("dbOf(%q) = %q, %d", p, db, part)
		}
	}
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"notes": "text", "notes-wal": "text", "notes-shm": "text", "notes-journal": "text",
		"zero.db": "", "zero.db-wal": "rows"}))
	a.flush()
	if got := c.remotePaths(""); !slices.Equal(got, []string{"notes", "notes-journal", "notes-shm", "notes-wal", "zero.db", "zero.db-wal"}) {
		t.Fatalf("the router has %q", got)
	}
	b := c.device("Beta", contract.DeviceLaptop)
	b.flush()
	if got := b.names(""); len(got) != 6 {
		t.Fatalf("Beta has %q", got)
	}
	c.sameVersion("zero.db")

	named := []string{"daily-wal", "my-journal", "state-shm"} // databases whose own names end like one of the parts
	for _, db := range named {
		a.putDB(db, "1", "2")
	}
	a.flush()
	b.apply()
	for _, db := range named {
		c.sameVersion(db)
		b.holdsDB(db, "1", "2")
	}
}

// A database that is being made: nothing of it is sent before its first rows are in it.
func TestDBBegun(t *testing.T) {
	for name, journal := range map[string]string{"empty": "", "no magic yet": strings.Repeat("\x00", 512), "written": dbJournalMagic + strings.Repeat("\x00", 504)} {
		t.Run(name, func(t *testing.T) {
			c, a, _ := two(t, nil)
			a.write("app.db", "")
			a.write("app.db-journal", journal)
			a.flush()
			c.noEntry("app.db-journal")
			a.putDB("app.db", "1", "")
			a.remove("app.db-journal")
			a.flush()
			if got := c.remotePaths(""); !slices.Equal(got, []string{"app.db"}) {
				t.Fatalf("the router has %q", got)
			}
		})
	}
}

// Nearly every file has a size that no database has. None of those is opened to see whether it is one, when another device
// changed or deleted it.
func TestDBToldBySize(t *testing.T) {
	var mu gosync.Mutex
	var opened []string
	open := openEntry
	openEntry = func(d dirHandle, name, rel string) (*os.File, localStat, error) {
		// A PC also opens a file to see whether it is still the one that was put there.
		frames := runtime.CallersFrames(callers(12))
		for more := true; more; {
			var f runtime.Frame
			if f, more = frames.Next(); strings.HasSuffix(f.Function, ".dbHead") {
				mu.Lock()
				opened = append(opened, rel)
				mu.Unlock()
			}
		}
		return open(d, name, rel)
	}
	t.Cleanup(func() { openEntry = open })
	_, a, b := two(t, map[string]string{"changed.txt": strings.Repeat("a", 700), "gone.txt": strings.Repeat("a", 700), "pages.bin": strings.Repeat("a", 2*dbPageMin)})
	a.write("changed.txt", strings.Repeat("b", 701))
	a.write("pages.bin", strings.Repeat("b", 2*dbPageMin))
	a.remove("gone.txt")
	a.flush()
	mu.Lock()
	opened = nil
	mu.Unlock()
	b.apply()
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(opened)
	if got := slices.Compact(opened); !slices.Equal(got, []string{"pages.bin"}) {
		t.Fatalf("Beta opened %q", got)
	}
}

// callers are the functions, at most n, that called the one which asks.
func callers(n int) []uintptr {
	pc := make([]uintptr, n)
	return pc[:runtime.Callers(2, pc)]
}

// BenchmarkScanDatabases is a full scan of a folder with 300 databases, each with a -wal and a -shm.
func BenchmarkScanDatabases(b *testing.B) {
	files := map[string]string{}
	for i := range 300 {
		db := fmt.Sprintf("shop/%03d.db", i)
		files[db], files[db+"-wal"], files[db+"-shm"] = dbText("1"), walText("1", "2"), "notes"
	}
	c := newCluster(b)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
	a.flush()
	for b.Loop() {
		a.rescan()
	}
}
