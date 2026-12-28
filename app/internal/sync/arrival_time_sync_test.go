package sync

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The time of a file that arrives (state.md §5.4, D-707): what takes the place of another one has the present time, so that a
// build tool and an editor see that it changed. What is new here keeps the time of the computer that wrote it.
func TestTheTimeOfAFileThatArrives(t *testing.T) {
	began, ago := time.Now().Add(-10*time.Second), time.Now().Add(-2*time.Hour)
	old := func(ch contract.Change) contract.Change {
		ch.MtimeMs = new(ago.UnixMilli())
		return ch
	}
	at := func(d *device, p string) time.Time {
		st, err := os.Stat(d.abs(p))
		if err != nil {
			t.Fatal(err)
		}
		return st.ModTime()
	}
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop)
	d.write("a.txt", "first")
	d.write("both.txt", "first")
	d.flush()
	a, both := contract.BaseVersion(c.mustEntry("a.txt").Version), contract.BaseVersion(c.mustEntry("both.txt").Version)
	d.write("both.txt", "mine")
	c.commitAs("dev_beta", "Beta", old(c.fileChange("a.txt", "theirs", a)), old(c.fileChange("both.txt", "theirs", both)),
		old(c.fileChange("new.txt", "theirs", contract.BaseAbsent())))
	d.apply()
	for _, p := range []string{"a.txt", "both.txt"} {
		d.mustRead(p, "theirs")
		if got := at(d, p); got.Before(began) {
			t.Errorf("%s took the place of another version and has the time %v, two hours ago", p, got)
		}
		if got := c.mustEntry(p).MtimeMs; got != ago.UnixMilli() {
			t.Errorf("the space has the time %d of %s, not the writer's", got, p)
		}
	}
	if len(d.conflictCopies("", "both.txt")) != 1 {
		t.Error("the text of this computer has no conflict copy")
	}
	if got := at(d, "new.txt"); got.UnixMilli() != ago.UnixMilli() {
		t.Errorf("new.txt is new here and has the time %v, not the writer's", got)
	}
	d.rescan()
	d.flush()
	if c.mustEntry("a.txt").DeviceID != "dev_beta" {
		t.Error("the new time alone went up as a change")
	}
}

// timeOf is the time of the entry p itself on the disk of d.
func (d *device) timeOf(p string) time.Time {
	d.t.Helper()
	st, err := os.Lstat(d.abs(p))
	if err != nil {
		d.t.Fatal(err)
	}
	return st.ModTime()
}

// writtenAt is a change that was made at a time.
func writtenAt(at time.Time, ch contract.Change) contract.Change {
	ch.MtimeMs = new(at.UnixMilli())
	return ch
}

// An older version that somebody restored, and one of a computer whose clock is behind: each is newer here than the file that
// stood there, which can be one that was saved a moment ago.
func TestTheTimeIsNewerThanWhatStoodThere(t *testing.T) {
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop)
	d.write("a.txt", "first")
	d.flush()
	then := d.timeOf("a.txt")
	d.write("a.txt", "second")
	d.flush()
	for text, at := range map[string]time.Time{"first": then, "third": time.Now().Add(-time.Hour)} {
		was := d.timeOf("a.txt")
		d.tick()
		c.commitAs("dev_beta", "Beta", writtenAt(at, c.put("a.txt", text)))
		d.apply()
		d.mustRead("a.txt", text)
		if got := d.timeOf("a.txt"); !got.After(was) {
			t.Errorf("%q has the time %v, and what stood there had %v", text, got, was)
		}
	}
	d.rescan()
	d.flush()
	if c.mustEntry("a.txt").DeviceID != "dev_beta" {
		t.Error("the new time alone went up as a change")
	}
}

// The copy that went aside, and then the line that was cut: the version that comes later still took the place of another one.
func TestTheTimeAfterACutLine(t *testing.T) {
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop)
	d.write("a.txt", "first")
	d.flush()
	d.write("a.txt", "mine")
	ago := time.Now().Add(-2 * time.Hour)
	c.commitAs("dev_beta", "Beta", writtenAt(ago, c.put("a.txt", "theirs")))
	d.onGetBlob(func(string) error { return routerDown() })
	if _, err := d.s.Apply(testCtx(t), testNS); err == nil {
		t.Fatal("the line was not cut")
	}
	if d.exists("a.txt") {
		t.Fatal("the copy did not go aside first, so this proves nothing")
	}
	d.onGetBlob(nil)
	d.apply()
	d.mustRead("a.txt", "theirs")
	if got := d.timeOf("a.txt"); got.Before(ago.Add(time.Hour)) {
		t.Errorf("a.txt has the time %v, two hours ago", got)
	}
}

// What is new here keeps the time that it has today, and so does what is in a .git, whose own rules look at it.
func TestTheTimeOfWhatIsNewHere(t *testing.T) {
	c := newCluster(t)
	ago := time.Now().Add(-48 * time.Hour).Truncate(time.Millisecond)
	head := "repo/.git/refs/heads/main"
	var all []contract.Change
	for _, ch := range append(c.repository("repo", "one"), c.put("doc.txt", "text")) {
		all = append(all, writtenAt(ago, ch))
	}
	c.commitAs("dev_beta", "Beta", all...)
	d := c.device("Alpha", contract.DeviceLaptop)
	d.flush()
	for _, p := range []string{"doc.txt", head} {
		if got := d.timeOf(p); !got.Equal(ago) {
			t.Errorf("%s is new here and has the time %v, want %v", p, got, ago)
		}
	}
	two := objectID("two")
	c.commitAs("dev_beta", "Beta", writtenAt(ago, c.put("repo/"+objectPath(two), "zlib bytes of "+two)), writtenAt(ago, c.put(head, two+"\n")))
	d.apply()
	d.mustRead(head, two+"\n")
	if got := d.timeOf(head); !got.Equal(ago) {
		t.Errorf("a branch has the time %v, want the writer's %v", got, ago)
	}
	if got := d.timeOf("repo/" + objectPath(two)); got.Before(ago.Add(24 * time.Hour)) {
		t.Errorf("an object has the time %v, not the present one", got)
	}
	d.rescan()
	d.flush()
	if n := len(d.st.requests()); n != 0 {
		t.Errorf("%d commits from a computer where nothing changed", n)
	}
}

// A program that sets the time of a file back after it wrote as many bytes as before (D-705): its text is kept. A changed
// permission alone moves the same time of the disk and is no edit.
func TestAnEditWithTheOldTime(t *testing.T) {
	for _, op := range []string{"a version", "a delete"} {
		t.Run(op, func(t *testing.T) {
			c := newCluster(t)
			d := c.device("Alpha", contract.DeviceLaptop)
			d.write("a.txt", "port 3000")
			d.write("same.txt", "port 3000")
			d.flush()
			was := d.timeOf("a.txt")
			d.tick()
			d.write("a.txt", "port 3001")
			d.setMtime("a.txt", was)
			d.setMtime("same.txt", d.timeOf("same.txt"))
			next := func(p string) contract.Change {
				if op == "a delete" {
					return c.del(p)
				}
				return c.put(p, "theirs")
			}
			c.commitAs("dev_beta", "Beta", next("a.txt"), next("same.txt"))
			d.apply()
			d.flush()
			d.rescan()
			here, there := d.onDisk(), c.inRouter()
			for what, tree := range map[string]map[string]string{"here": here, "in the space": there} {
				n := 0
				for p, text := range tree {
					if text == "port 3001" {
						n++
					}
					if text == "port 3000" || strings.HasPrefix(p, "same (") {
						t.Errorf("%s: %s is a copy that nobody needs", what, p)
					}
				}
				if n != 1 {
					t.Errorf("%s: the edit is there %d times: %q", what, n, tree)
				}
			}
		})
	}
}

// The same edit while the new version is on its way: the last look before it takes the place sees it too. A file that was only
// touched then has no copy.
func TestAnEditWithTheOldTimeWhileItComes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such time of the disk here")
	}
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop)
	d.write("a.txt", "port 3000")
	d.write("same.txt", "port 3000")
	d.flush()
	was, touched := d.timeOf("a.txt"), d.timeOf("same.txt")
	d.tick()
	c.commitAs("dev_beta", "Beta", c.put("a.txt", "theirs"), c.put("same.txt", "theirs"))
	var once gosync.Once
	d.onGetBlob(func(string) error { // both were looked at, and neither is here
		once.Do(func() {
			if err := errors.Join(os.WriteFile(d.abs("a.txt"), []byte("port 3001"), 0o644), os.Chtimes(d.abs("a.txt"), was, was),
				os.Chtimes(d.abs("same.txt"), touched, touched)); err != nil {
				t.Error(err)
			}
		})
		return nil
	})
	d.apply()
	d.mustRead("a.txt", "theirs")
	d.mustRead("same.txt", "theirs")
	d.level(nil, "a.txt")
	if copies := d.conflictCopies("", "a.txt"); len(copies) != 1 {
		t.Errorf("copies of the edit: %q", copies)
	} else {
		d.mustRead(copies[0], "port 3001")
	}
}

// An edit with the old time in a file that nobody may read here: what it holds cannot be seen, so it counts as an edit. It goes
// aside as it is when a version comes, and stays when a delete comes.
func TestAnEditInAFileThatCannotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("it takes a file that this user may replace and not read")
	}
	for _, op := range []string{"a version", "a delete"} {
		t.Run(op, func(t *testing.T) {
			c := newCluster(t)
			d := c.device("Alpha", contract.DeviceLaptop)
			d.write("a.txt", "port 3000")
			d.flush()
			was := d.timeOf("a.txt")
			d.tick()
			d.write("a.txt", "port 3001")
			d.setMtime("a.txt", was)
			d.chmod("a.txt", 0)
			kept, copies := "a.txt", []string(nil)
			if op == "a version" {
				c.commitAs("dev_beta", "Beta", c.put("a.txt", "theirs"))
				d.apply()
				d.mustRead("a.txt", "theirs")
				if copies = d.conflictCopies("", "a.txt"); len(copies) != 1 {
					t.Fatalf("copies %q", copies)
				}
				kept, copies = copies[0], []string{"a.txt"}
			} else {
				c.commitAs("dev_beta", "Beta", c.del("a.txt"))
				d.apply()
			}
			d.chmod(kept, 0o644)
			d.mustRead(kept, "port 3001")
			d.level(nil, copies...)
		})
	}
}

// Files that come in one page and take the place of others keep the order in which they were written (state.md §5.4, D-707), in
// whole seconds, since a make may see no less: so it still sees that an output which syncs too is older than its source. One that
// was edited here while it came keeps its place in that order.
func TestAPageKeepsTheOrderOfItsFiles(t *testing.T) {
	const files = 70 // more seconds than there are in a minute
	name := func(i int) string { return fmt.Sprintf("many/f%02d.txt", i) }
	for _, what := range []string{"source and output", "the output edited here", "many seconds"} {
		t.Run(what, func(t *testing.T) {
			c := newCluster(t)
			d := c.device("Alpha", contract.DeviceLaptop)
			order, copies := []string{"p/main.o", "p/main.c"}, []string(nil)
			if what == "many seconds" {
				order = nil
				for i := range files {
					order = append(order, name(i))
				}
			}
			for _, p := range order {
				d.write(p, "first")
			}
			d.flush()
			var next []contract.Change
			for i, p := range order {
				next = append(next, writtenAt(time.Now().Add(time.Duration(i-len(order))*10*time.Minute), c.put(p, "second")))
			}
			slices.Reverse(next) // the order in the page is another one
			c.commitAs("dev_beta", "Beta", next...)
			if what == "the output edited here" {
				copies = []string{"p/main.o"}
				var once gosync.Once
				d.onGetBlob(func(string) error {
					once.Do(func() {
						if err := os.WriteFile(d.abs("p/main.o"), []byte("built here"), 0o644); err != nil {
							t.Error(err)
						}
					})
					return nil
				})
			}
			began := time.Now()
			d.apply()
			for i, p := range order {
				d.mustRead(p, "second")
				at := d.timeOf(p)
				if at.Before(began.Add(-contract.ArrivalOrderMaxS*time.Second - time.Second)) {
					t.Errorf("%s has the time %v, more than a minute ago", p, at)
				}
				if i == 0 {
					continue
				}
				if was := d.timeOf(order[i-1]); !was.Before(at) || len(order) == 2 && was.Unix() >= at.Unix() {
					t.Errorf("%s was written after %s, and they have the times %v and %v", p, order[i-1], at, was)
				}
			}
			d.level(nil, copies...)
			if c.mustEntry(order[0]).DeviceID != "dev_beta" {
				t.Error("the new time alone went up as a change")
			}
		})
	}
}
