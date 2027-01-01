package sync

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A person restores, moves or uploads a database and its -wal one by one, as the web app and WebDAV do, or the database alone. The
// rows in the -wal stay, at the router and on every device, whoever looks in between.
func TestDBWalByItself(t *testing.T) {
	withoutBook(t, "the page and a file app write a database and its -wal one by one")
	put := func(c *cluster, p, text string) {
		c.commitAs("web", "Web", c.fileChange(p, text, contract.BaseAbsent()))
	}
	move := func(c *cluster, from, to string) {
		c.commitAs("web", "Web", contract.Move(from, to, contract.BaseVersion(c.mustEntry(from).Version), contract.BaseAbsent()))
	}
	for _, tc := range []struct {
		name, db string
		steps    [2]func(c *cluster)
	}{
		{"restored", "app.db", [2]func(c *cluster){
			func(c *cluster) { put(c, "app.db", dbText("1")) },
			func(c *cluster) { put(c, "app.db-wal", walText("1", "2")) },
		}},
		{"moved", "old.db", [2]func(c *cluster){
			func(c *cluster) { move(c, "app.db", "old.db") },
			func(c *cluster) { move(c, "app.db-wal", "old.db-wal") },
		}},
		{"database alone deleted and restored", "app.db", [2]func(c *cluster){
			func(c *cluster) {
				c.commitAs("web", "Web", contract.Delete("app.db", contract.BaseVersion(c.mustEntry("app.db").Version), false))
			},
			func(c *cluster) { put(c, "app.db", dbText("1")) },
		}},
	} {
		for _, first := range []int{0, 1} {
			for _, looks := range []bool{false, true} {
				if first == 1 && strings.Contains(tc.name, "alone") {
					continue // there is one order
				}
				t.Run(fmt.Sprintf("%s, %s first, a look between %v", tc.name, []string{"database", "-wal"}[first], looks), func(t *testing.T) {
					c, a, b := two(t, map[string]string{"keep.txt": "k"})
					a.putDB("app.db", "1", "2") // an app that was stopped with Ctrl-C
					a.flush()
					b.apply()
					if tc.name == "restored" {
						for _, end := range []string{"", "-wal", "-shm"} {
							a.remove("app.db" + end)
						}
						a.flush()
						b.apply()
						c.noEntry("app.db-wal")
					}
					tc.steps[first](c)
					if looks {
						a.apply()
						a.flush()
					}
					tc.steps[1-first](c)
					for range 3 {
						for _, d := range []*device{a, b} {
							d.apply()
							d.flush()
						}
					}
					fresh := c.device("Gamma", contract.DeviceLaptop)
					fresh.apply()
					for _, d := range []*device{a, b, fresh} {
						d.holdsDB(tc.db, "1", "2")
						got := slices.DeleteFunc(d.names(""), func(n string) bool { return strings.HasSuffix(n, "-shm") })
						if want := slices.Sorted(slices.Values([]string{"keep.txt", tc.db, tc.db + "-wal"})); !slices.Equal(got, want) {
							t.Fatalf("%s has %q, want %q", d.name, got, want)
						}
					}
					if got := c.remoteContent(tc.db + "-wal"); got != walText("1", "2") {
						t.Fatalf("the router has the -wal %q", got)
					}
				})
			}
		}
	}

	t.Run("a commit between two requests", func(t *testing.T) {
		c := newCluster(t)
		a := c.device("Alpha", contract.DeviceLaptop)
		a.putDB("app.db", "1", "2")
		a.flush()
		r := newRetryRigIn(t, c, "Beta", contract.DeviceLaptop)
		r.d.apply()
		closes := r.d.opens("app.db")
		a.putDB("app.db", "1, 2", "3")
		a.flush()
		r.hears()
		r.until("the wait", time.Second, 2*time.Minute, func() bool { return len(r.d.dbWarnings()) == 1 })
		closes()
		asks := 0
		hook := func(fn func() error) {
			r.d.st.mu.Lock()
			r.d.st.onAsk = fn
			r.d.st.mu.Unlock()
		}
		hook(func() error {
			if asks++; asks == 2 { // between the answers about the database and about its -wal
				hook(nil)
				a.putDB("app.db", "1, 2, 3", "4")
				a.flush()
			}
			return nil
		})
		r.advance(2*time.Minute, time.Second) // no word of the new commit yet
		if asks < 2 {
			t.Fatalf("%d requests", asks)
		}
		r.d.noMixture()
		r.hears()
		r.until("the newest version", time.Second, time.Minute, func() bool { x, _ := r.d.read("app.db"); return rowsOf(x) == "1, 2, 3" })
		a.apply()
		for _, d := range []*device{a, r.d} {
			d.holdsDB("app.db", "1, 2, 3", "4")
		}
		c.sameVersion("app.db")
	})

	t.Run("the router does not answer", func(t *testing.T) {
		c, a, b := two(t, nil)
		a.putDB("app.db", "1", "2")
		a.flush()
		b.apply()
		c.commitAs("web", "Web", contract.Delete("app.db", contract.BaseVersion(c.mustEntry("app.db").Version), false))
		b.apply()
		put(c, "app.db", dbText("1"))
		b.st.FailNext("EntryAt", contract.NewError(contract.CodeUnavailable, "the router is away"))
		if _, err := b.s.Apply(testCtx(t), testNS); err == nil {
			t.Fatal("no error")
		}
		if b.exists("app.db") {
			t.Fatal("the database came without an answer about its -wal")
		}
		eventually(t, time.Minute, "the database", func() bool {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = b.s.Apply(ctx, testNS)
			return b.exists("app.db")
		})
		b.flush()
		b.holdsDB("app.db", "1", "2")
		if got := c.remoteContent("app.db-wal"); got != walText("1", "2") {
			t.Fatalf("the router has the -wal %q", got)
		}
	})
}

// dbCopies are the conflict copies of the database at the top of the folder, each without its -wal.
func (d *device) dbCopies(name string) (dbs []string) {
	for _, n := range d.conflictCopies("", name) {
		if !strings.HasSuffix(n, "-wal") {
			dbs = append(dbs, n)
		}
	}
	return dbs
}

// A program that comes while the device looks through all processes, or between two steps of a landing: nothing is put under it, and
// what it wrote stays, in a copy of its own.
func TestDBOpenedDuringTheLook(t *testing.T) {
	const look = "the last look at all processes"
	sees := trace(t)
	for _, step := range []string{look, "remove app.db-wal", "rename app.db"} {
		for _, does := range []string{"only opens it", "writes, and has it open", "writes, and is killed"} {
			t.Run(does+" after "+step, func(t *testing.T) {
				if step == look && runtime.GOOS == "windows" {
					t.Skip("a Windows PC asks the file itself")
				}
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop)
				a.putDB("app.db", "1", "2")
				a.flush()
				r := newRetryRigIn(t, c, "Beta", contract.DeviceLaptop)
				b := r.d
				rows, came, closes := "1", false, func() {} // the rows of the database that the program finds
				var loads atomic.Int32
				if step == "rename app.db" {
					rows = "1, 2"
				}
				comes := func(at string) {
					if at != step || came {
						return
					}
					came = true
					if does != "writes, and is killed" {
						closes = b.opens("app.db")
					}
					if does != "only opens it" {
						b.write("app.db-wal", walText(rows, "own"))
					}
				}
				b.s.deps.InUse = func(context.Context, string) ([]contract.DataOpen, error) {
					if loads.Load() == 2 {
						comes(look)
					}
					return nil, nil
				}
				b.flush()
				b.holdsDB("app.db", "1", "2")
				b.st.onGetBlob = func(string) error { loads.Add(1); return nil }
				a.putDB("app.db", "1, 2", "3")
				a.flush()
				fn := func(op, p string) { comes(op + " " + p) }
				sees.Store(&fn)
				r.hears()
				sees.Store(nil)
				if !came {
					t.Fatal("no such step")
				}
				want := map[bool]string{true: "own", false: "2"}[does != "only opens it"]
				if want == "2" && step != look {
					want = "" // it was gone already, and nothing takes its place under the program
				}
				if does != "writes, and is killed" { // a killed one holds nothing any more, and the next try may land at once
					b.holdsDB("app.db", rows, want)
					r.advance(10*time.Second, time.Second)
					b.holdsDB("app.db", rows, want)
				}
				closes()
				r.until("the other version", time.Second, 2*time.Minute, func() bool {
					wal, _ := b.read("app.db-wal")
					return wal == walText("1, 2", "3")
				})
				b.holdsDB("app.db", "1, 2", "3")
				b.noMixture()
				copies := b.dbCopies("app.db")
				if does == "only opens it" {
					if len(copies) != 0 {
						t.Fatalf("copies %q", copies)
					}
					return
				}
				if len(copies) != 1 {
					t.Fatalf("copies %q of %q", copies, b.names(""))
				}
				b.holdsDB(copies[0], rows, "own")
			})
		}
	}
}

// A program that comes while the conflict copy is made keeps what it writes, and the copy never gets the -wal of another database.
func TestDBOpenedDuringTheCopy(t *testing.T) {
	sees := trace(t)
	for _, tc := range []struct {
		name, more string // more: the rows in the -wal here
		steps      []string
		comes      func(b *device) (closes func())
		copies     [][2]string
	}{
		{"writes into the empty -wal", "", []string{"remove app.db-shm"}, func(b *device) func() {
			b.write("app.db-wal", walText("1, own", "late"))
			return func() {}
		}, [][2]string{{"1, own", "late"}}},
		{"opens it while the notes are saved", "more", []string{"remove app.db-shm", "syncdir "}, func(b *device) func() {
			closes := b.opens("app.db")
			return func() {
				b.holdsDB("app.db", "1, own", "more")
				if copies := b.dbCopies("app.db"); len(copies) != 0 {
					t.Errorf("copies %q under the program", copies)
				}
				closes()
			}
		}, [][2]string{{"1, own", "more"}}},
		{"finds none, and makes a new one", "more", []string{"remove app.db"}, func(b *device) func() {
			b.putDB("app.db", "new", "late") // SQLite deletes the -wal that it finds beside no database
			return func() {}
		}, [][2]string{{"1, own", ""}, {"new", "late"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			a.putDB("app.db", "1", "")
			a.flush()
			r := newRetryRigIn(t, c, "Beta", contract.DeviceLaptop)
			b := r.d
			b.flush()
			a.putDB("app.db", "1, 2", "")
			a.flush()
			b.putDB("app.db", "1, own", "x")
			b.write("app.db-wal", map[bool]string{true: walText("1, own", tc.more)}[tc.more != ""])
			steps, closes := tc.steps, func() {}
			fn := func(op, p string) {
				if len(steps) > 0 && op+" "+p == steps[0] {
					if steps = steps[1:]; len(steps) == 0 {
						closes = tc.comes(b)
					}
				}
			}
			sees.Store(&fn)
			r.hears()
			sees.Store(nil)
			if len(steps) > 0 {
				t.Fatalf("no step %q", steps[0])
			}
			closes()
			r.until("the other version", time.Second, 2*time.Minute, func() bool {
				x, _ := b.read("app.db")
				return x == dbText("1, 2")
			})
			b.holdsDB("app.db", "1, 2", "")
			b.noMixture()
			copies := b.dbCopies("app.db")
			if len(copies) != len(tc.copies) {
				t.Fatalf("copies %q, want %d", copies, len(tc.copies))
			}
			for i, want := range tc.copies {
				b.holdsDB(copies[i], want[0], want[1])
			}
		})
	}
}

// What a program writes in the moment after a new file got its name is a change, and goes up.
func TestDBWrittenRightAfter(t *testing.T) {
	sees := trace(t)
	for _, tc := range []struct{ step, more, file, text string }{
		{"rename app.db", "", "app.db", dbText("1, 2, own")},
		{"rename app.db-wal", "3", "app.db-wal", walText("1, 2", "3, own")},
	} {
		t.Run(tc.step, func(t *testing.T) {
			c, a, b := two(t, nil)
			a.putDB("app.db", "1", "")
			a.flush()
			b.apply()
			a.putDB("app.db", "1, 2", tc.more)
			a.flush()
			fn := func(op, p string) {
				if op+" "+p == tc.step {
					b.write(tc.file, tc.text)
				}
			}
			sees.Store(&fn)
			b.apply()
			sees.Store(nil)
			b.mustRead(tc.file, tc.text)
			b.rescan()
			b.flush()
			if got := c.remoteContent(tc.file); got != tc.text {
				t.Fatalf("the router has %q", got)
			}
			a.apply()
			a.mustRead(tc.file, tc.text)
			if got := b.conflictCopies("", "app.db"); len(got) != 0 {
				t.Fatalf("copies %q", got)
			}
		})
	}
}

// The record of a database that landed has the time of its last change on the disk, as that of any other file (D-712).
func TestDBLandedTime(t *testing.T) {
	_, a, b := two(t, nil)
	a.putDB("app.db", "1", "2")
	a.flush()
	b.apply()
	e := b.s.engine(testNS)
	if err := e.call(testCtx(t), func(context.Context) error {
		for _, p := range []string{"app.db", "app.db-wal"} {
			if st, err := e.fs.lstat(p); err != nil || st.CtimeNs != e.recs[p].Local.CtimeNs {
				t.Errorf("%s: recorded %d, the disk has %d (%v)", p, e.recs[p].Local.CtimeNs, st.CtimeNs, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// All databases of a commit are downloaded first, and then one look at all processes serves them: it takes up to a second.
func TestDBManyInOneCommit(t *testing.T) {
	const many = 30
	name := func(i int) string { return fmt.Sprintf("shop/data%02d.sqlite", i) }
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	for i := range many {
		a.putDB(name(i), "1", "")
	}
	a.flush()
	r := newRetryRigIn(t, c, "Beta", contract.DeviceLaptop)
	root, err := filepath.EvalSymlinks(r.d.root)
	if err != nil {
		t.Fatal(err)
	}
	var mu gosync.Mutex
	looks, open := 0, []contract.DataOpen(nil)
	r.d.s.deps.InUse = func(context.Context, string) ([]contract.DataOpen, error) {
		mu.Lock()
		defer mu.Unlock()
		looks++
		return open, nil
	}
	counted := func() (n int) {
		mu.Lock()
		defer mu.Unlock()
		n, looks = looks, 0
		return n
	}
	r.d.flush()
	if n := counted(); n != 0 {
		t.Fatalf("%d looks for a first copy, where nothing can be open", n)
	}

	change := func(rows string) {
		for i := range many {
			a.putDB(name(i), rows, "")
		}
		a.flush()
		r.hears()
	}
	change("2")
	for i := range many {
		r.d.holdsDB(name(i), "2", "")
	}
	if n := counted(); n != 1 && runtime.GOOS != "windows" {
		t.Fatalf("%d looks for %d databases", n, many)
	}

	if runtime.GOOS != "windows" {
		mu.Lock()
		open = []contract.DataOpen{{Path: filepath.Join(root, name(7))}} // an idle app without a -wal
		mu.Unlock()
		change("3")
		for i := range many {
			r.d.holdsDB(name(i), map[bool]string{true: "2", false: "3"}[i == 7], "")
		}
		if n := counted(); n != 1 {
			t.Fatalf("%d looks for %d databases, one of them open", n, many)
		}
		r.advance(2*time.Second, time.Second)
		if n := counted(); n != 1 {
			t.Fatalf("%d looks for the one that waits", n)
		}
		mu.Lock()
		open = nil
		mu.Unlock()
		r.until("the one that waited", time.Second, time.Minute, func() bool { x, _ := r.d.read(name(7)); return rowsOf(x) == "3" })
		counted()
	}

	for i := range many {
		a.remove(name(i))
	}
	a.flush()
	r.hears()
	if got := r.d.names("shop"); len(got) != 0 {
		t.Fatalf("Beta still has %q", got)
	}
	if n := counted(); n != 1 && runtime.GOOS != "windows" {
		t.Fatalf("%d looks for %d deletes", n, many)
	}
}

// A rule that names only the database leaves its -wal out too: beside a database that stays on its device nothing is written, and
// nothing is taken away. A computer that does not have the database gets no -wal alone.
func TestDBLeftOutComes(t *testing.T) { asThePage(t, testDBLeftOutComes) }

func testDBLeftOutComes(t *testing.T, web string) {
	put := func(c *cluster, p, text string) contract.Change {
		base := contract.BaseAbsent()
		if e, ok := c.entry(p); ok {
			base = contract.BaseVersion(e.Version)
		}
		return c.fileChange(p, text, base)
	}
	walGoes := func(c *cluster) contract.Change {
		return contract.Delete("app.db-wal", contract.BaseVersion(c.mustEntry("app.db-wal").Version), false)
	}
	for _, tc := range []struct {
		name   string
		kind   contract.DeviceKind // on a server a rule from elsewhere counts at once, a laptop has not looked again yet
		synced bool                // Beta's database synced before the rule came
		come   func(c *cluster) []contract.Change
	}{
		{"a -wal alone", contract.DeviceMachine, false, func(c *cluster) []contract.Change {
			return []contract.Change{put(c, "app.db-wal", walText("other", "rows"))}
		}},
		{"a new version of both", contract.DeviceMachine, true, func(c *cluster) []contract.Change {
			return []contract.Change{put(c, "app.db", dbText("9")), put(c, "app.db-wal", walText("9", "10"))}
		}},
		{"a new -wal", contract.DeviceMachine, true, func(c *cluster) []contract.Change {
			return []contract.Change{put(c, "app.db-wal", walText("1", "2, 3"))}
		}},
		{"closed elsewhere", contract.DeviceMachine, true, func(c *cluster) []contract.Change {
			return []contract.Change{put(c, "app.db", dbText("1, 2, 3")), walGoes(c)}
		}},
		{"closed elsewhere, where the rule holds too", contract.DeviceLaptop, true, func(c *cluster) []contract.Change {
			return []contract.Change{walGoes(c)}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			b := c.device("Beta", tc.kind)
			more := "2"
			if tc.synced {
				b.putDB("app.db", "1", more)
				b.flush()
			}
			c.commitAs(web, "Web", put(c, ".gitignore", "app.db\n"))
			b.apply()
			if !tc.synced {
				more = ""
				b.putDB("app.db", "1", more)
				b.flush()
			}
			g := c.device("Gamma", contract.DeviceLaptop, withFiles(map[string]string{".gitignore": "app.db\n"}))
			g.flush()
			c.commitAs(web, "Web", tc.come(c)...)
			for range 2 {
				b.apply()
				b.holdsDB("app.db", "1", more)
				b.rescan()
				b.flush()
			}
			b.holdsDB("app.db", "1", more)
			if got := b.conflictCopies("", "app.db"); len(got) != 0 {
				t.Fatalf("copies %q", got)
			}
			g.flush()
			if tc.synced && (g.exists("app.db") || g.exists("app.db-wal")) {
				t.Fatalf("Gamma has %q", g.names(""))
			}
		})
	}
}

// roomFor is a download on a disk with room for that many bytes.
type roomFor struct {
	io.Writer
	left int64
}

func (r *roomFor) Write(b []byte) (int, error) {
	if r.left -= int64(len(b)); r.left < 0 {
		return 0, &os.PathError{Op: "write", Path: "tmp", Err: syscall.ENOSPC}
	}
	return r.Writer.Write(b)
}

// The disk has room for the database and not for its -wal: neither lands without the other, however long that takes.
func TestDBFullDisk(t *testing.T) {
	var room atomic.Int64
	free, writer := diskFree, downloadWriter
	t.Cleanup(func() { diskFree, downloadWriter = free, writer }) // after the devices stopped
	diskFree = func(*localFS) (int64, error) { return room.Load(), nil }
	downloadWriter = func(w io.Writer) io.Writer { return &roomFor{w, room.Load()} }
	more := strings.Repeat("3", 5000)
	for _, tc := range []string{"new here", "a newer version", "both changed", "both changed, and this device sends first", "deleted here, and this device sends first"} {
		t.Run(tc, func(t *testing.T) {
			room.Store(1 << 40)
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			if strings.HasPrefix(tc, "deleted") {
				a.write("notes", "other files")
				a.putDB("app.db", "1", "") // Beta hears of a -wal for the first time
			} else if tc != "new here" {
				a.putDB("app.db", "1", "2")
			}
			a.flush()
			r := newRetryRigIn(t, c, "Beta", contract.DeviceLaptop)
			r.d.flush()
			comes := gosync.OnceFunc(func() {
				a.putDB("app.db", "1, 2", more)
				a.flush()
				room.Store(2000)
			})
			own := strings.HasPrefix(tc, "both changed")
			if own {
				r.d.putDB("app.db", "1, own", "own")
			} else if strings.HasPrefix(tc, "deleted") {
				r.d.remove("app.db")
			}
			if strings.HasSuffix(tc, "sends first") {
				r.d.st.onCommit = func(contract.CommitRequest) error { comes(); return nil }
			} else {
				comes()
			}
			_, _ = r.d.s.Flush(testCtx(t), testNS) // says that the disk is full
			landed := func() bool {
				x, _ := r.d.read("app.db")
				w, _ := r.d.read("app.db-wal")
				if rowsOf(x) == "1, 2" && w != walText("1, 2", more) {
					t.Fatalf("the database is here, and its -wal has %d bytes", len(w))
				}
				return rowsOf(x) == "1, 2"
			}
			for range 300 {
				if landed() {
					t.Fatal("it fits all of a sudden")
				}
				r.advance(time.Second, time.Second)
			}
			room.Store(1 << 40)
			r.until("the new version", time.Second, 2*time.Minute, landed)
			if copies := r.d.dbCopies("app.db"); own != (len(copies) == 1) {
				t.Fatalf("Beta has %q", r.d.names(""))
			} else if own {
				r.d.holdsDB(copies[0], "1, own", "own")
			}
		})
	}
}

// An app that opens its database, writes and closes it twice a second. A version of another device lands between two of its writes,
// with one conflict copy, and the app finds its database there every time.
func TestDBAppWritesAllTheTime(t *testing.T) {
	start := func(t *testing.T, during func(r *retryRig)) (c *cluster, a *device, r *retryRig, loads *atomic.Int32) {
		c, loads = newCluster(t), &atomic.Int32{}
		a = c.device("Alpha", contract.DeviceLaptop)
		a.putDB("app.db", "1", "")
		a.flush()
		r = newRetryRigIn(t, c, "Beta", contract.DeviceLaptop)
		r.d.flush()
		r.d.st.mu.Lock()
		r.d.st.onGetBlob = func(string) error { loads.Add(1); during(r); return nil }
		r.d.st.mu.Unlock()
		return c, a, r, loads
	}
	between := func(r *retryRig, fn func()) { // two turns of the engine, never in the middle of a landing
		r.t.Helper()
		if err := r.e.call(r.ctx, func(context.Context) error { fn(); return nil }); err != nil {
			r.t.Fatal(err)
		}
	}
	comes := func(r *retryRig, rows string) {
		r.t.Helper()
		r.d.st.mu.Lock()
		r.d.st.onGetBlob = nil
		r.d.st.mu.Unlock()
		r.until("the newest version", time.Second, 2*time.Minute, func() bool {
			x, _ := r.d.read("app.db")
			return rowsOf(x) == rows
		})
		if got := r.d.dbWarnings(); len(got) != 0 {
			r.t.Errorf("warnings %+v", got)
		}
	}

	t.Run("it also writes during each download", func(t *testing.T) {
		wrote := 0
		writes := func(r *retryRig) {
			x, _ := r.d.read("app.db")
			if !strings.HasPrefix(x, dbHeader) {
				t.Errorf("the app finds no database: %q", r.d.names(""))
			}
			wrote++
			rows, _, _ := strings.Cut(rowsOf(x), ", own")
			r.edit("app.db", dbText(fmt.Sprintf("%s, own %d", rows, wrote)))
		}
		c, a, r, loads := start(t, writes)
		for i := range 120 { // a minute
			between(r, func() { writes(r) })
			if i == 20 {
				a.apply()
				a.putDB("app.db", "1, 2", "")
				a.flush()
				r.d.s.OnHead(testNS, c.base.Head(testNS))
			}
			if r.advance(500*time.Millisecond, 500*time.Millisecond); t.Failed() {
				return
			}
		}
		comes(r, fmt.Sprintf("1, 2, own %d", wrote))
		if n := loads.Load(); n > 5 {
			t.Errorf("%d downloads of one version", n)
		}
		copies := r.d.dbCopies("app.db")
		if len(copies) != 1 {
			t.Fatalf("copies %q", copies)
		}
		if x, _ := r.d.read(copies[0]); !strings.HasPrefix(rowsOf(x), "1, own ") {
			t.Fatalf("the copy has the rows %q", rowsOf(x))
		}
	})

	// Nothing is taken from under it, and a version that waits costs one download a minute, not one for each that another device sends.
	t.Run("it is in the middle of a write at every last look", func(t *testing.T) {
		_, a, r, loads := start(t, func(r *retryRig) { r.d.write("app.db-journal", dbJournalMagic+strings.Repeat("\x00", 504)) })
		rows := ""
		for i := range 60 { // a new version every ten seconds
			rows = fmt.Sprintf("1, from Alpha %d", i)
			a.putDB("app.db", rows, "")
			a.flush()
			r.hears()
			for range 10 {
				between(r, func() { _ = os.Remove(r.d.abs("app.db-journal")) })
				r.advance(time.Second, time.Second)
				r.d.holdsDB("app.db", "1", "")
			}
		}
		if n := loads.Load(); n < 5 || n > 20 {
			t.Errorf("%d downloads in ten minutes", n)
		}
		between(r, func() { _ = os.Remove(r.d.abs("app.db-journal")) })
		comes(r, rows)
		if copies := r.d.dbCopies("app.db"); len(copies) != 0 {
			t.Errorf("copies %q", copies)
		}
	})
}

// A folder with the name of a -wal is a folder: the database beside it lands.
func TestDBWalIsAFolder(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	r := newRetryRigIn(t, c, "Beta", contract.DeviceLaptop)
	a.write("app.db-wal/readme.txt", "a folder")
	a.putDB("app.db", "1", "")
	a.flush()
	r.hears()
	a.putDB("app.db", "1, 2", "")
	a.flush()
	r.hears()
	r.advance(5*time.Second, time.Second)
	r.d.mustRead("app.db", dbText("1, 2"))
	r.d.mustRead("app.db-wal/readme.txt", "a folder")
	if applied, feed := r.applied(); applied != feed {
		t.Fatalf("applied %d of %d", applied, feed)
	}
}

// A text beside an archive that only has the name of a -wal: both are ordinary files, and each changes by itself.
func TestDBOrdinaryWal(t *testing.T) {
	const tar, text = "shop/notes.tar", "shop/notes.tar-wal"
	blocks := func(s string) string { return s + strings.Repeat("\x00", 2*dbPageMin-len(s)) } // as a tar: a number of blocks of 512
	for _, tc := range []struct {
		name          string
		alpha, beta   func(d *device)
		archive, note string
	}{
		{"a new archive", func(d *device) { d.write(tar, blocks("two")) }, func(*device) {}, "two", "text"},
		{"a new archive, and a new text here", func(d *device) { d.write(tar, blocks("two")) }, func(d *device) { d.write(text, "new text") }, "two", "new text"},
		{"both are new", func(d *device) { d.write(tar, blocks("two")); d.write(text, "new text") }, func(*device) {}, "two", "new text"},
		{"a new archive, and the text is gone", func(d *device) { d.write(tar, blocks("two")); d.remove(text) }, func(*device) {}, "two", ""},
		{"a new text, and the archive is gone here", func(d *device) { d.write(text, "new text") }, func(d *device) { d.remove(tar) }, "", "new text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, a, b := two(t, map[string]string{tar: blocks("one"), text: "text"})
			tc.alpha(a)
			a.flush()
			tc.beta(b)
			b.apply()
			b.flush()
			a.apply()
			b.rescan()
			for _, d := range []*device{a, b} {
				x, _ := d.read(tar)
				w, _ := d.read(text)
				if strings.TrimRight(x, "\x00") != tc.archive || w != tc.note {
					t.Errorf("%s has the archive %.9q and the text %q: %q", d.name, x, w, d.names("shop"))
				}
			}
			want := []string{"shop"}
			for _, f := range []struct{ p, has string }{{tar, tc.archive}, {text, tc.note}} {
				if f.has != "" {
					want = append(want, f.p)
				}
			}
			if got := c.remotePaths("shop"); !slices.Equal(got, want) {
				t.Errorf("the router has %q", got)
			}
		})
	}
}

// A version of another computer waits since a program here has the database open. Its delete comes before the wait is over, and is not
// forgotten: at the end only the copy of what was made here is left.
func TestADeleteBehindAVersionThatWaits(t *testing.T) {
	c := newCluster(t)
	r := newRig(t, c)
	b := c.device("Beta", contract.DeviceLaptop)
	r.d.putDB("app.db", "of Alpha", "")
	closes := r.d.opens("app.db")
	b.write("other.txt", "stays")
	b.putDB("app.db", "of Beta", "")
	b.flush()
	r.hears()
	b.remove("app.db")
	b.flush()
	r.hears()
	r.d.mustRead("app.db", dbText("of Alpha"))
	closes()
	r.advance(3*time.Minute, 5*time.Second)
	if x, there := r.d.read("app.db"); there {
		t.Errorf("the deleted database is here with the rows %q: %q", rowsOf(x), r.d.names(""))
	}
	copies := slices.DeleteFunc(r.d.conflictCopies("", "app.db"), func(n string) bool { return !strings.HasSuffix(n, ".db") })
	if len(copies) != 1 {
		t.Fatalf("it has %q", r.d.names(""))
	}
	r.d.mustRead(copies[0], dbText("of Alpha"))
}

// An apply took a version and the later changes behind it from what waits, and ended early: what did not land waits on. K says what that
// is, also when the version itself landed in this very apply.
func TestWhatComesAfterAVersionWaitsOn(t *testing.T) {
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop)
	d.write("a.txt", "here")
	d.flush()
	e := d.s.engine(testNS)
	en := c.mustEntry("a.txt")
	for _, tc := range []struct {
		name               string
		got, lands, unread bool // unread: it was to be fetched again, and that did not come
		then               int
		want               string
	}{
		{"it was here before", false, false, false, 2, "delete 1"},
		{"it landed now", true, false, false, 2, "delete 1"},
		{"what comes after it landed too", true, true, false, 1, ""},
		{"nothing comes after it", false, false, false, 0, ""},
		{"it was to be fetched again", false, false, true, 1, "put 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := e.call(testCtx(t), func(context.Context) error {
				k, err := e.stamps.at("a.txt")
				if err != nil || !k.is() {
					t.Fatalf("K is %+v: %v", k, err)
				}
				it := applyItem{seq: en.Version, path: "a.txt", op: contract.OpPut, entry: &en, refetch: tc.unread, signedItem: signedItem{k: k}}
				if tc.lands {
					it.k.Sum = "the one before"
				}
				for i := range tc.then {
					it.then = append(it.then, applyItem{seq: en.Version + int64(i) + 1, path: "a.txt", op: contract.OpDelete, block: true})
				}
				e.got = map[string]bool{"a.txt": tc.got}
				e.keepWaiting([]applyItem{it})
				got := ""
				if w, waits := e.deferred["a.txt"]; waits {
					got = fmt.Sprint(w.op, " ", len(w.then))
				}
				delete(e.deferred, "a.txt")
				if got != tc.want {
					t.Errorf("%q waits, want %q", got, tc.want)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
