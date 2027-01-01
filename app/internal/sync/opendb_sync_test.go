package sync

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// wantStays checks contract.StaysHere, which a start and the end of a command ask: each file by its name, and each open database with
// what the others have of it, "none", "older" or "other", behind its name.
func (d *device) wantStays(want ...string) {
	d.t.Helper()
	files, dbs, whole := contract.StaysHere(d.s, testNS)
	var got []string
	for p := range files {
		got = append(got, p)
	}
	for p, f := range dbs {
		there := string(f.Router)
		if there == "" {
			there = "none"
		}
		got = append(got, fmt.Sprintf("%s %s", p, there))
	}
	slices.Sort(got)
	if !whole || !slices.Equal(got, want) {
		d.t.Errorf("%s: what stays here is %q, whole: %v, want %q", d.name, got, whole, want)
	}
}

// A database that a program has open is told apart from every other file that was not sent, once and under its own name, and with
// what the others have of it. Closed it goes home like any file (jobs.md §13.4, §13.9).
func TestAnOpenDatabaseIsToldApart(t *testing.T) {
	_, a, b := two(t, map[string]string{"shop/a.txt": "a"})
	a.putDB("shop/dev.db", "1", "2")
	closes := a.opens("shop/dev.db")
	a.flush()
	a.wantStays("shop/dev.db none")
	closes()
	a.flush()
	a.wantStays()
	b.apply()
	b.holdsDB("shop/dev.db", "1", "2")

	a.putDB("shop/dev.db", "1, 2", "3")
	a.putDB("shop/app.db", "1", "")
	closes = a.opens("shop/dev.db")
	closesApp := a.opens("shop/app.db")
	for p, text := range map[string]string{"PG_VERSION": "17", "global/pg_control": "c", "base/1/PG_VERSION": "17", "base/1/123": "rows"} {
		a.write("shop/pgdata/"+p, text)
	}
	a.flush()
	a.wantStays("shop/app.db none", "shop/dev.db older", "shop/pgdata/")

	// Another file that cannot go is on the list as before.
	a.st.mu.Lock()
	a.st.onCommit = func(contract.CommitRequest) error { return contract.NewError(contract.CodeUnavailable, "away") }
	a.st.mu.Unlock()
	a.write("shop/a.txt", "b")
	_, _ = a.s.Flush(testCtx(t), testNS)
	a.wantStays("shop/a.txt", "shop/app.db none", "shop/dev.db older", "shop/pgdata/")
	a.st.mu.Lock()
	a.st.onCommit = nil
	a.st.mu.Unlock()

	// The other computer changes its own one, which waits here for the program.
	b.putDB("shop/dev.db", "1, 2, 9", "")
	b.flush()
	a.apply()
	a.flush()
	a.wantStays("shop/app.db none", "shop/dev.db other", "shop/pgdata/")
	closes()
	closesApp()
	eventually(t, time.Minute, "both go", func() bool {
		a.flush()
		_, dbs, _ := contract.StaysHere(a.s, testNS)
		return len(dbs) == 0
	})
	a.wantStays("shop/pgdata/")
}

// Another device's version waits for the program that has a database open here: a start is not held up for good, the database is
// named by InUseIn and by nothing that refuses a start, and any other file that could not be written still is. A change of this
// device alone, however old, is no version of the others, also after a restart.
func TestInUseInNamesWhatWaitsForAProgram(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.putDB("shop/dev.db", "1", "")
	a.putDB("shop/own.db", "1", "")
	a.write("shop/shut/lib.py", "one")
	a.write("blog/a.txt", "a")
	a.flush()
	r := newRetryRigIn(t, c, "Beta", contract.DeviceMachine)
	r.d.flush()
	closes, closesOwn := r.d.opens("shop/dev.db"), r.d.opens("shop/own.db")
	r.d.write("shop/own.db-wal", walText("1", "2"))
	r.e.notify([]string{"shop/own.db-wal"}, false)
	a.putDB("shop/dev.db", "1, 2", "")
	seq := a.flush()
	r.hears()
	if got, holds := r.d.s.AppliedIn(testNS, "shop"); got >= seq || holds != "shop/dev.db" {
		t.Fatalf("%d of %d, held by %q", got, seq, holds)
	}
	r.until("the start to go on", time.Second, 2*time.Minute, func() bool {
		got, _ := r.d.s.AppliedIn(testNS, "shop")
		return got >= seq
	})
	r.advance(contract.GitLockMaxWaitMs*time.Millisecond+time.Minute, 10*time.Second) // its own change gets its warning too
	check := func(when, refused string) {
		t.Helper()
		if refused == "" {
			if got := r.d.dbWarnings(); !slices.Equal(got, []string{"shop/dev.db", "shop/own.db"}) {
				t.Fatalf("%s: warnings %q", when, got)
			}
		}
		for folder, want := range map[string]string{"": "shop/dev.db", "shop": "shop/dev.db", "blog": ""} {
			if got := strings.Join(r.d.s.InUseIn(testNS, folder), " "); got != want {
				t.Errorf("%s: in %q %q waits, want %q", when, folder, got, want)
			}
		}
		if p, rule := r.d.s.RefusedIn(testNS, "shop"); p != refused {
			t.Errorf("%s: refused %q %q, want %q", when, p, rule, refused)
		}
	}
	check("after a while", "")
	r.d.restart()
	r.e = r.d.s.engine(testNS)
	r.settle()
	check("after a restart", "")
	r.d.flush()
	r.d.wantStays("shop/dev.db other", "shop/own.db older")
	r.d.holdsDB("shop/dev.db", "1", "")

	r.d.readOnly("shop/shut")
	a.write("shop/shut/lib.py", "two")
	a.flush()
	r.hears()
	r.advance(time.Minute, 5*time.Second)
	check("beside a file that nobody may write", "shop/shut/lib.py")

	if err := setWritable(r.d.abs("shop/shut"), true); err != nil {
		t.Fatal(err)
	}
	r.d.flush()
	closes()
	closesOwn()
	r.until("both to go on, and their warnings to end", 5*time.Second, 5*time.Minute, func() bool {
		x, _ := r.d.read("shop/dev.db")
		return rowsOf(x) == "1, 2" && r.committed("shop/own.db-wal") && len(r.d.s.InUseIn(testNS, "")) == 0 && len(r.d.dbWarnings()) == 0
	})
	r.d.flush()
	r.d.wantStays()
}

// A change of this device waited for a program, and that ended while Lunafold was off: the change goes, and nothing says any more
// that the database is in use.
func TestAProgramThatEndsWhileLunafoldIsOff(t *testing.T) {
	c := newCluster(t)
	r := newRig(t, c)
	r.d.putDB("app.db", "1", "")
	r.d.flush()
	closes := r.d.opens("app.db")
	r.edit("app.db-wal", walText("1", "2"))
	r.until("the warning", 10*time.Second, 2*contract.GitLockMaxWaitMs*time.Millisecond, func() bool { return len(r.d.dbWarnings()) == 1 })
	r.d.wantStays("app.db older")
	r.d.stop()
	closes()
	r.d.start()
	r.e = r.d.s.engine(testNS)
	r.until("it to go", 5*time.Second, 5*time.Minute, func() bool { return r.committed("app.db-wal") && len(r.d.dbWarnings()) == 0 })
	r.d.flush()
	r.d.wantStays()
}

// theCopies are the conflict copies of the database rel, each without its -wal.
func (d *device) theCopies(rel string) (dbs []string) {
	for _, n := range d.conflictCopies(parentOf(rel), baseOf(rel)) {
		if !strings.HasSuffix(n, "-wal") {
			dbs = append(dbs, joinPath(parentOf(rel), n))
		}
	}
	return dbs
}

// startsOn has a command of the project in folder started on another device: the flush before it names that one (jobs.md §14.3).
func (d *device) startsOn(id, folder string) {
	d.t.Helper()
	if _, err := d.s.Flush(contract.WithFlushFor(contract.WithFlushFolder(testCtx(d.t), folder), id), testNS); err != nil {
		d.t.Fatalf("%s: Flush: %v", d.name, err)
	}
}

// The dev server has dev.db open and writes to it. "Run the tests on the server": they write to theirs. When the dev server stops, the one
// here still has its name and all its rows, and goes up on top of the other one. That one lies beside it, whole, under the name of the
// machine that wrote it, and the next flush says so. An empty one makes no copy: SQLite leaves one behind when a program only looks for a
// database (state.md §8.3).
func TestTheOpenDatabaseKeepsItsName(t *testing.T) {
	for _, tc := range []struct {
		name       string
		older      bool // the server has the one from before
		makes      func(b *device)
		rows, more string // of the copy; "": none is made
	}{
		{"the rows of a test", true, func(b *device) { b.putDB("shop/dev.db", "1, test", "") }, "1, test", ""},
		{"the rows of a test, some in its -wal", true, func(b *device) { b.putDB("shop/dev.db", "1, test", "2") }, "1, test", "2"},
		{"the rows of a test, all in its -wal", true, func(b *device) { b.write("shop/dev.db-wal", walText("1", "test")) }, "1", "test"},
		{"the dev server made the one here, and it was never in sync", false, func(b *device) { b.putDB("shop/dev.db", "test", "") }, "test", ""},
		{"an empty one", false, func(b *device) { b.write("shop/dev.db", "") }, "", ""},
		{"an empty one in place of the older", true, func(b *device) { b.write("shop/dev.db", "") }, "", ""},
	} {
		for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
			t.Run(fmt.Sprintf("%s, on a %s", tc.name, kind), func(t *testing.T) {
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop)
				a.write("shop/a.txt", "a")
				a.flush()
				b := c.device("Beta", kind)
				b.apply()
				if tc.older {
					a.putDB("shop/dev.db", "1", "")
					a.flush()
					b.apply()
				}
				a.putDB("shop/dev.db", "1", "my rows of the whole day")
				closes := a.opens("shop/dev.db")
				a.startsOn(b.id, "shop")
				tc.makes(b)
				b.flush()
				a.apply()
				a.flush()
				a.holdsDB("shop/dev.db", "1", "my rows of the whole day")
				if waits := a.s.InUseIn(testNS, "shop"); tc.rows == "" && len(waits) > 0 {
					t.Errorf("an empty one waits for the program: %q", waits)
				}
				a.keepsDB("shop/dev.db")
				closes()
				eventually(t, time.Minute, "the one here to go up", func() bool {
					a.flush()
					return c.remoteContent("shop/dev.db") == dbText("1") && c.remoteContent("shop/dev.db-wal") == walText("1", "my rows of the whole day")
				})
				for _, d := range []*device{a, b} {
					d.apply()
					d.holdsDB("shop/dev.db", "1", "my rows of the whole day")
					d.noMixture()
					copies := d.theCopies("shop/dev.db")
					if tc.rows == "" {
						if len(copies) != 0 {
							t.Fatalf("%s: copies %q", d.name, copies)
						}
						continue
					}
					if len(copies) != 1 || !strings.HasPrefix(copies[0], "shop/dev (conflict from Beta ") {
						t.Fatalf("%s: copies %q", d.name, copies)
					}
					d.holdsDB(copies[0], tc.rows, tc.more)
				}
				var want []contract.FlushConflict
				if tc.rows != "" {
					want = []contract.FlushConflict{{Path: "shop/dev.db", Copy: a.theCopies("shop/dev.db")[0], Kept: true}}
				}
				if got := a.s.Conflicts(testNS); !slices.Equal(got, want) {
					t.Errorf("the next flush names %+v, want %+v", got, want)
				}
				if got := a.dbWarnings(); len(got) != 0 {
					t.Errorf("warnings %q", got)
				}
			})
		}
	}
}

// The dev server only restarts, as with every file that is saved: closed for a moment, and open again before the other version is here.
// Nothing it had is gone, and what waited lies beside its database.
func TestTheDevServerRestarts(t *testing.T) {
	c := newCluster(t)
	b := c.device("Box", contract.DeviceMachine)
	b.putDB("shop/dev.db", "1", "")
	b.flush()
	r := newRetryRigIn(t, c, "Mac", contract.DeviceLaptop)
	r.d.flush()
	r.d.putDB("shop/dev.db", "1", "my rows of the whole day")
	closes := r.d.opens("shop/dev.db")
	r.d.startsOn(b.id, "shop")
	b.putDB("shop/dev.db", "test", "")
	b.flush()
	r.hears()
	r.advance(2*time.Minute, time.Second)
	if got := r.d.s.InUseIn(testNS, "shop"); !slices.Equal(got, []string{"shop/dev.db"}) {
		t.Fatalf("%q waits", got)
	}
	r.d.st.mu.Lock()
	r.d.st.onGetBlob = func(string) error { closes = r.d.opens("shop/dev.db"); return nil }
	r.d.st.mu.Unlock()
	closes()
	r.until("the copy", time.Second, 2*time.Minute, func() bool { return len(r.d.theCopies("shop/dev.db")) == 1 })
	r.d.holdsDB("shop/dev.db", "1", "my rows of the whole day")
	r.advance(2*time.Minute, time.Second)
	r.d.holdsDB("shop/dev.db", "1", "my rows of the whole day")
	if got := r.d.s.InUseIn(testNS, "shop"); len(got) != 0 {
		t.Errorf("%q still waits", got)
	}
	copies := r.d.theCopies("shop/dev.db")
	if len(copies) != 1 || c.remoteContent("shop/dev.db") != dbText("test") {
		t.Fatalf("copies %q, and the hub has %q", copies, rowsOf(c.remoteContent("shop/dev.db")))
	}
	r.d.holdsDB(copies[0], "test", "")
	closes()
	r.until("the one here to go up", time.Second, 2*time.Minute, func() bool { return c.remoteContent("shop/dev.db") == dbText("1") })
	c.sameVersion("shop/dev.db")
}

// That a command was started is known after a restart too: the dev server ended while Lunafold was off, right after the other version came.
func TestTheDevServerEndsWhileLunafoldIsOff(t *testing.T) {
	c := newCluster(t)
	r := newRig(t, c)
	r.d.putDB("dev.db", "1", "")
	r.d.flush()
	closes := r.d.opens("dev.db")
	r.d.write("dev.db-wal", walText("1", "own"))
	r.d.startsOn("dev_other", "")
	c.commitAs("dev_other", "Other", c.fileChange("dev.db", dbText("1, other"), contract.BaseVersion(c.mustEntry("dev.db").Version)))
	r.hears()
	r.d.stop()
	closes()
	r.d.start()
	r.e = r.d.s.engine(testNS)
	r.until("the one here to go up", time.Second, 5*time.Minute, func() bool { return r.committed("dev.db-wal") })
	r.d.holdsDB("dev.db", "1", "own")
	copies := r.d.theCopies("dev.db")
	if len(copies) != 1 || !strings.HasPrefix(copies[0], "dev (conflict from Other ") {
		t.Fatalf("copies %q", copies)
	}
	r.d.holdsDB(copies[0], "1, other", "")
}

// Which versions are a command's: those of the device on which it was started, in its project, from then on for a day. A second command on
// the first day makes that longer, and one long after begins anew.
func TestTheVersionsOfACommand(t *testing.T) {
	c := newCluster(t)
	r := newRig(t, c)
	hour := time.Hour.Milliseconds()
	is := func(when string, device, db string, at int64, want bool) {
		t.Helper()
		if got := r.e.ofCommand(db, &contract.Entry{DeviceID: device, CommittedAt: at}); got != want {
			t.Errorf("%s: %s of %s is a command's: %v", when, db, device, got)
		}
	}
	r.d.startsOn("dev_box", "shop")
	r.d.startsOn(r.d.id, "shop")
	from := r.e.s.id.now().UnixMilli()
	is("at its start", "dev_box", "shop/data/dev.db", from, true)
	is("the project's own folder", "dev_box", "shop", from, true)
	is("in the evening", "dev_box", "shop/dev.db", from+10*hour, true)
	is("another project", "dev_box", "shop2/dev.db", from, false)
	is("another machine", "dev_pc", "shop/dev.db", from, false)
	is("this computer", r.d.id, "shop/dev.db", from, false)
	is("before it", "dev_box", "shop/dev.db", from-1, false)
	is("two days later", "dev_box", "shop/dev.db", from+48*hour, false)
	r.advance(20*time.Hour, time.Hour)
	r.d.startsOn("dev_box", "shop")
	is("after a second one", "dev_box", "shop/dev.db", from+40*hour, true)
	is("between the two", "dev_box", "shop/dev.db", from+hour, true)
	r.advance(72*time.Hour, 6*time.Hour)
	r.d.startsOn("dev_box", "shop")
	is("days after the first two", "dev_box", "shop/dev.db", from+hour, false)
	is("days after the first two", "dev_box", "shop/dev.db", from+93*hour, true)
}

// "Train the model on my desktop", said on the laptop, whose dev server sends each of its changes in SQLite's default mode while it runs.
// The training has its dev.db open and writes a row, or somebody left a dev server open there. The one that the person works with keeps
// its name on both, and the other rows lie beside it.
func TestTheOtherComputerTakesNoName(t *testing.T) {
	for name, command := range map[string]bool{"a training that was started here": true, "a dev server that was left open there": false} {
		for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
			t.Run(fmt.Sprintf("%s, a %s", name, kind), func(t *testing.T) {
				c := newCluster(t)
				mac := c.device("Mac", contract.DeviceLaptop)
				mac.putDB("shop/dev.db", "1", "")
				mac.flush()
				pc := c.device("Desktop", kind)
				pc.apply()
				pc.flush()
				if command {
					mac.startsOn(pc.id, "shop")
				}
				closes := pc.opens("shop/dev.db")
				pc.putDB("shop/dev.db", "1, there", "")
				for _, rows := range []string{"1, my rows", "1, my rows of the day"} {
					mac.putDB("shop/dev.db", rows, "")
					mac.flush()
					pc.apply()
					pc.flush()
				}
				closes()
				takesOldName(t, "shop/dev.db", "1, my rows of the day", "1, there", pc, mac)
			})
		}
	}
}

// A program comes in the middle of a landing and writes into what lies there: a half of the version, or a new database, since it found none.
// That takes the name from no whole version, also not from one of a command, which would not take it from the person's own.
func TestAHalfTakesNoName(t *testing.T) {
	sees := trace(t)
	for _, tc := range []struct {
		name, step string
		comes      func(b *device)
	}{
		{"the older one without its last rows", "remove app.db-wal", func(b *device) { b.write("app.db-wal", walText("1", "own")) }},
		{"the new one without its last rows", "rename app.db", func(b *device) { b.write("app.db-wal", walText("1, 2", "own")) }},
		{"a new one with empty tables", "remove app.db", func(b *device) { b.putDB("app.db", "empty tables", "") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			a.putDB("app.db", "1", "2")
			a.flush()
			r := newRetryRigIn(t, c, "Beta", contract.DeviceLaptop)
			b := r.d
			b.flush()
			makes := strings.HasPrefix(tc.name, "a new one")
			if makes {
				b.putDB("app.db", "1, own", "") // so the one here makes room as a copy
			} else {
				b.startsOn(a.id, "")
			}
			a.putDB("app.db", "1, 2", "3")
			a.flush()
			came := false
			fn := func(op, p string) {
				if came || op+" "+p != tc.step && !(makes && op == "rename" && p == "app.db") || makes && b.exists("app.db") {
					return
				}
				came = true
				tc.comes(b)
			}
			sees.Store(&fn)
			r.hears()
			if makes {
				b.startsOn(a.id, "") // from here on every version of Alpha counts as a command's
			}
			sees.Store(nil)
			if !came {
				t.Fatal("no such step")
			}
			r.advance(3*time.Minute, time.Second)
			b.flush()
			a.apply()
			a.flush()
			for _, d := range []*device{a, b} {
				d.holdsDB("app.db", "1, 2", "3")
				d.noMixture()
			}
			if len(b.theCopies("app.db")) == 0 {
				t.Error("what the program wrote is nowhere")
			}
		})
	}
}

// Nobody has the database open. One that is empty never takes the place of one that has rows and changed here, and makes no copy. One
// that did not change here goes with every newer version, also with an empty one.
func TestAnEmptyDatabaseGivesWay(t *testing.T) {
	for _, changed := range []bool{true, false} {
		t.Run(fmt.Sprintf("changed here %v", changed), func(t *testing.T) {
			c, a, b := two(t, nil)
			a.putDB("app.db", "1", "")
			a.flush()
			b.apply()
			if changed {
				a.putDB("app.db", "1", "own")
			}
			b.write("app.db", "")
			b.flush()
			a.apply()
			a.flush()
			want := ""
			if changed {
				want = dbText("1")
				a.holdsDB("app.db", "1", "own")
			}
			a.mustRead("app.db", want)
			if got := c.remoteContent("app.db"); got != want {
				t.Errorf("the hub has %q", got)
			}
			b.apply()
			b.mustRead("app.db", want)
			if copies := a.theCopies("app.db"); len(copies) != 0 {
				t.Errorf("copies %q", copies)
			}
		})
	}
}

// takesOldName checks that the version that came has the name of the database rel on all of them, and that what changed on the first one
// lies beside it, whole, under that one's name: the rule for both sides changed (D-1076).
func takesOldName(t *testing.T, rel, rows, aside string, devices ...*device) {
	t.Helper()
	own := devices[0]
	eventually(t, time.Minute, "the copy", func() bool { own.flush(); return len(own.theCopies(rel)) > 0 })
	own.flush()
	for _, d := range devices {
		d.apply()
		d.flush()
		d.holdsDB(rel, rows, "")
		copies := d.theCopies(rel)
		if len(copies) != 1 || !strings.Contains(copies[0], " (conflict from "+own.name+" ") {
			t.Fatalf("%s: copies %q", d.name, copies)
		}
		d.holdsDB(copies[0], aside, "")
	}
	if got, want := own.s.Conflicts(testNS), []contract.FlushConflict{{Path: rel, Copy: own.theCopies(rel)[0]}}; !slices.Equal(got, want) {
		t.Errorf("the next flush names %+v, want %+v", got, want)
	}
}

// The tests on the server have their dev.db open when the next one of the laptop comes: in SQLite's default mode the dev server's
// changes go up while it runs. The rows of the tests never take the name, neither there nor on the laptop.
func TestTheTestsOnAServerTakeNoName(t *testing.T) {
	c := newCluster(t)
	mac := c.device("Mac", contract.DeviceLaptop)
	mac.putDB("shop/dev.db", "1", "")
	mac.flush()
	box := c.device("Box", contract.DeviceMachine)
	box.apply()
	box.flush()
	box.holdsDB("shop/dev.db", "1", "")

	mac.startsOn(box.id, "shop")
	closes := box.opens("shop/dev.db")
	box.putDB("shop/dev.db", "1, test", "")
	mac.putDB("shop/dev.db", "1, my rows", "")
	mac.flush()
	box.apply()
	box.flush()
	closes()
	takesOldName(t, "shop/dev.db", "1, my rows", "1, test", box, mac)
}

// A computer that joins brings an old copy of the project, and its dev server runs. Its database takes no name from the one that the
// others work with, and neither does one that was never in sync here because a program always had it open.
func TestADatabaseThatNeverSyncedTakesNoName(t *testing.T) {
	for name, joins := range map[string]bool{"a computer that joins": true, "one that was here all the time": false} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			mac := c.device("Mac", contract.DeviceLaptop)
			mac.write("a.txt", "a")
			if joins {
				mac.putDB("dev.db", "1, all my rows of the year", "")
			}
			mac.flush()
			var closes func()
			opens := func(d *device) { d.putDB("dev.db", "old", ""); closes = d.opens("dev.db") }
			var other *device
			if joins {
				other = c.device("Other", contract.DeviceLaptop, withBefore(opens))
			} else {
				other = c.device("Other", contract.DeviceLaptop)
				other.apply()
				opens(other)
			}
			other.flush()
			mac.putDB("dev.db", "1, all my rows of the year", "")
			mac.flush()
			other.apply()
			other.holdsDB("dev.db", "old", "")
			closes()
			takesOldName(t, "dev.db", "1, all my rows of the year", "old", other, mac)
		})
	}
}

// A rule would keep the copy's name on this computer although the database itself syncs: the rows of the other one would be nowhere on
// its own disk. So its version gets the name, and what changed here lies beside it.
func TestNoCopyThatARuleKeepsHere(t *testing.T) {
	c := newCluster(t)
	mac := c.device("Mac", contract.DeviceLaptop)
	mac.write("shop/.gitignore", "*.db\n!dev.db\n")
	mac.putDB("shop/dev.db", "1", "")
	mac.flush()
	box := c.device("Box", contract.DeviceMachine)
	box.apply()
	box.flush()
	box.holdsDB("shop/dev.db", "1", "")

	closes := mac.opens("shop/dev.db")
	mac.putDB("shop/dev.db", "1, my rows", "")
	mac.startsOn(box.id, "shop")
	box.putDB("shop/dev.db", "1, test", "")
	box.flush()
	mac.apply()
	mac.flush()
	mac.holdsDB("shop/dev.db", "1, my rows", "")
	closes()
	takesOldName(t, "shop/dev.db", "1, test", "1, my rows", mac)
	box.apply()
	box.holdsDB("shop/dev.db", "1, test", "")
}

// A person puts an older version of the database back on the web page while the dev server runs, and restarts the dev server for it: it
// finds that version.
func TestARestoreOnThePageTakesTheName(t *testing.T) {
	withoutBook(t, "a restore on the page")
	c := newCluster(t)
	mac := c.device("Mac", contract.DeviceLaptop)
	mac.putDB("shop/dev.db", "good", "")
	mac.flush()
	mac.putDB("shop/dev.db", "broken", "")
	mac.flush()
	closes := mac.opens("shop/dev.db")
	mac.putDB("shop/dev.db", "broken, and more of it", "")
	mac.startsOn("dev_box", "shop")
	c.commitAs("wss_owner", "Web", c.fileChange("shop/dev.db", dbText("good"), contract.BaseVersion(c.mustEntry("shop/dev.db").Version)))
	mac.apply()
	mac.holdsDB("shop/dev.db", "broken, and more of it", "")
	closes()
	takesOldName(t, "shop/dev.db", "good", "broken, and more of it", mac)
}

// A command that is stopped or killed in the middle of a change leaves its -journal beside the database, and nobody has that one open. It
// is told apart from a database that a program has open, and goes up when the next program has put the change right. A filled -wal that
// a rule keeps here is the same.
func TestTheCommandWasKilledInAChange(t *testing.T) {
	journal := dbJournalMagic + " the pages from before"
	for name, rest := range map[string]string{"its -journal is left": "-journal", "its -wal is left, and does not sync": "-wal"} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			r := newRetryRigIn(t, c, "Box", contract.DeviceMachine)
			r.d.write("shop/.gitignore", "*.db-wal\n*.db-shm\n")
			r.d.flush()
			r.d.putDB("shop/results.db", "1", "")
			r.d.write("shop/results.db"+rest, map[string]string{"-journal": journal, "-wal": walText("1", "2")}[rest])
			is := func(when string, unfinished bool) {
				t.Helper()
				r.d.flush()
				_, dbs, whole := contract.StaysHere(r.d.s, testNS)
				if f, there := dbs["shop/results.db"]; !whole || !there || len(dbs) != 1 || f.Unfinished != unfinished {
					t.Errorf("%s: %+v", when, dbs)
				}
			}
			is("nobody has it open", true)
			r.advance(12*time.Hour, 10*time.Minute)
			is("half a day later", true)
			closes := r.d.opens("shop/results.db")
			is("a program has it open", false)
			closes()
			is("that one was killed too", true)
			r.d.remove("shop/results.db" + rest) // the next one ended the change and closed the database
			r.d.flush()
			if _, dbs, _ := contract.StaysHere(r.d.s, testNS); len(dbs) != 0 || c.remoteContent("shop/results.db") != dbText("1") {
				t.Errorf("it did not go up: %+v", dbs)
			}
		})
	}
}

// A file that was a database once, and is an ordinary one now that a program writes to, is waited for like any other.
func TestAFormerDatabaseIsWaitedFor(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.putDB("shop/results.db", "1", "")
	a.write("shop/results.db-shm", "notes")
	a.flush()
	a.remove("shop/results.db-shm")
	a.tick()
	n := 1
	a.st.mu.Lock()
	a.st.onAsk = func() error { // it changes while each commit of it is on its way, from the first one on
		n++
		return os.WriteFile(a.abs("shop/results.db"), []byte("an ordinary file, "+strings.Repeat("x", n)), 0o644)
	}
	a.st.mu.Unlock()
	a.write("shop/results.db", "an ordinary file, 1") // such as a pickle under the same name
	a.flush()
	begun, last := time.Now(), ""
	for time.Since(begun) < 6*time.Second {
		files, dbs, whole := contract.StaysHere(a.s, testNS)
		if now := fmt.Sprint(len(files), len(dbs), whole); now != last {
			fmt.Printf("ZZ %v: %s (n %d)\n", time.Since(begun).Round(time.Millisecond), now, n)
			last = now
		}
		time.Sleep(time.Millisecond)
	}
	a.st.mu.Lock()
	a.st.onAsk = nil
	a.st.mu.Unlock()
	a.flush()
	a.wantStays()
}
