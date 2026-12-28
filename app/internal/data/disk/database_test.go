package disk

import (
	stdcontext "context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// sqlite runs lines of its shell on a database.
func sqlite(t testing.TB, db string, lines ...string) string {
	t.Helper()
	run := exec.Command("sqlite3", "-batch", db)
	run.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	out, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %s", lines, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Lost 4: a database came home beside the -wal of the one before it, and the next program wrote the old pages over the new ones.
func TestADatabaseAndItsPartsAreOneThing(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("no sqlite3 here")
	}
	cp := map[bool]string{false: "cp", true: "copy"}[runtime.GOOS == "windows"]
	for _, kind := range []contract.DeviceKind{laptop, machine} {
		src := newDevice(t, "mac-a", machine, 0)
		must(t, os.MkdirAll(src.abs("data"), 0o755))
		sqlite(t, src.abs("data/dev.db"), "create table t(x); insert into t values('home');")
		src.touch("data/dev.db")
		one := src.settle("data/dev.db", 1)
		d := newDevice(t, map[contract.DeviceKind]string{laptop: "lap-c", machine: "mac-b"}[kind], kind, 0)
		d.get(src, one)

		// The program here was killed: its last row is only in the -wal.
		sqlite(t, d.abs("data/dev.db"), "pragma journal_mode=wal;")
		d.touch("data/dev.db")
		d.settle("data/dev.db", 1)
		sqlite(t, d.abs("data/dev.db"), "pragma wal_autocheckpoint=0;", "insert into t values('mine');", ".shell "+cp+" "+d.abs("data/dev.db-wal")+" "+d.abs("wal"))
		must(t, os.Rename(d.abs("wal"), d.abs("data/dev.db-wal")))
		d.settle("data/dev.db", 1)

		sqlite(t, src.abs("data/dev.db"), "insert into t values('agent');")
		src.touch("data/dev.db")
		two := src.settle("data/dev.db", 2)
		if _, err := d.pull(src, two, -1); err != nil {
			t.Fatal(err)
		}
		before := d.tree()
		wantCode(t, d.s.Place(ctx, two), contract.CodeLocked)
		diff(t, "while changes are in the -wal", d.tree(), before)

		// The -wal is empty again, as after a checkpoint: the version comes, and what belonged to the old one goes with it.
		must(t, os.Truncate(d.abs("data/dev.db-wal"), 0))
		d.write("data/dev.db-shm", make([]byte, 32768))
		must(t, d.s.Place(ctx, two))
		for _, end := range []string{"-wal", "-shm"} {
			if _, err := os.Lstat(d.abs("data/dev.db" + end)); err == nil {
				t.Errorf("%s: the old %s lies beside the new database", kind, end)
			}
		}
		if got := sqlite(t, d.abs("data/dev.db"), "pragma integrity_check; select group_concat(x) from t;"); got != "ok\nhome,agent" {
			t.Errorf("%s: %s", kind, got)
		}
	}
}

// A database that comes where only the -wal of one that is gone lies does not read it: that one gets another name.
func TestADatabaseComesToTheWalOfAnother(t *testing.T) {
	src, d := newDevice(t, "mac-a", machine, 0), newDevice(t, "lap-c", laptop, 0)
	src.write("data/dev.db", []byte("new"))
	d.write("data/dev.db-wal", []byte("changes of another one"))
	d.get(src, src.settle("data/dev.db", 1))
	if got := d.read("data/dev.db"); got != "new" {
		t.Error(got)
	}
	if _, there := d.tree()["data/dev.db-wal"]; there {
		t.Error("the old -wal lies beside the new database")
	}
	old, _ := filepath.Glob(d.abs("data/dev (conflict*.db-wal"))
	if len(old) != 1 {
		t.Fatalf("the old -wal is not there under another name: %v", d.tree())
	}
	if b, _ := os.ReadFile(old[0]); string(b) != "changes of another one" {
		t.Errorf("the old -wal has %q", b)
	}
}

// While a program has a database open, none takes its place, also when nobody knows the one here yet.
func TestADatabaseThatIsOpenStays(t *testing.T) {
	src, d := newDevice(t, "mac-a", machine, 0), newDevice(t, "lap-c", laptop, 0)
	src.write("data/dev.db", []byte("new"))
	set := src.settle("data/dev.db", 1)
	d.write("data/dev.db", []byte("mine"))
	d.write("data/dev.db-wal", nil)
	d.s.o.Use = func(stdcontext.Context, string) ([]contract.DataOpen, error) {
		return []contract.DataOpen{{Path: d.abs("data/dev.db"), Writing: true}}, nil
	}
	if _, err := d.pull(src, set, -1); err != nil {
		t.Fatal(err)
	}
	wantCode(t, d.s.Place(ctx, set), contract.CodeLocked)
	if d.read("data/dev.db") != "mine" {
		t.Error("the open database was moved")
	}
}

// In its default mode SQLite leaves nothing beside a database while nobody writes, so only its first bytes tell what a program has
// open. It stays until it is closed, also where no version was before. No other file causes a look at what is open, but on a PC, which
// asks for each one.
func TestAnOpenDatabaseWithNothingBesideItStays(t *testing.T) {
	for _, kind := range []contract.DeviceKind{laptop, machine} {
		for _, known := range []bool{false, true} {
			for _, is := range []bool{true, false} {
				head := map[bool]string{true: contract.DatabaseHeader, false: "a table of numbers"}[is]
				src := newDevice(t, "mac-a", machine, 0)
				d := newDevice(t, map[contract.DeviceKind]string{laptop: "lap-c", machine: "mac-b"}[kind], kind, 0)
				version := int64(1)
				if known {
					src.write("data/dev.db", []byte(head+"from before"))
					d.get(src, src.settle("data/dev.db", version))
					version++
				}
				src.write("data/dev.db", []byte(head+"rows of a test"))
				set := src.settle("data/dev.db", version)
				d.write("data/dev.db", []byte(head+"my rows"))
				if _, err := d.pull(src, set, -1); err != nil {
					t.Fatal(err)
				}
				what := fmt.Sprintf("%s, a version was here: %v, a database: %v", kind, known, is)
				d.asked, d.open = 0, []contract.DataOpen{{Path: d.abs("data/dev.db"), Writing: true}}
				if is || known || onPC {
					wantCode(t, d.s.Place(ctx, set), contract.CodeLocked)
					if got := d.read("data/dev.db"); got != head+"my rows" {
						t.Errorf("%s: it was moved away under its program: %q", what, got)
					}
					if d.asked != 1 {
						t.Errorf("%s: %d looks at what is open", what, d.asked)
					}
					d.open = nil
				}
				must(t, d.s.Place(ctx, set))
				if copies, _ := filepath.Glob(d.abs("data/dev (conflict*")); d.read("data/dev.db") != head+"rows of a test" || len(copies) != 1 {
					t.Errorf("%s, closed: %q, copies %q", what, d.read("data/dev.db"), copies)
				}
				if !is && !known && !onPC && d.asked != 0 {
					t.Errorf("%s: %d looks at what is open", what, d.asked)
				}
			}
		}
	}
}

// SQLite writes into its file in place. The version from before, which the hub knows, can still be sent then: a kept one is a file of its
// own, also where the disk has only links. So a start elsewhere gets it, and so does a folder of small files with a database in it.
func TestTheVersionBeforeAnOpenDatabaseCanBeSent(t *testing.T) {
	old, now := []byte(contract.DatabaseHeader+"from yesterday"), []byte(contract.DatabaseHeader+"rows of today")
	for name, by := range map[string]keeping{"clones": byClone, "links": byLink} {
		t.Run(name, func(t *testing.T) {
			if onPC {
				t.Skip("a PC keeps one copy only")
			}
			if by == byClone && !clones(t) {
				t.Skip("this disk has no clones")
			}
			src, other, d := newDevice(t, "lap-a", laptop, by), newDevice(t, "lap-c", laptop, by), newDevice(t, "mac-b", machine, 0)
			src.write("data/dev.db", old)
			src.write("runs/a.txt", []byte("one"))
			src.write("runs/dev.db", old)
			one, folder := src.settle("data/dev.db", 1), src.settle("runs", 1, "runs/a.txt", "runs/dev.db")
			other.get(src, one)
			src.overwrite("data/dev.db", now)
			src.overwrite("runs/dev.db", now)
			other.overwrite("data/dev.db", now)
			d.get(src, folder)
			if d.read("runs/dev.db") != string(old) {
				t.Errorf("the folder has %q", d.read("runs/dev.db"))
			}
			d.get(other, one) // where it came from elsewhere
			must(t, os.Remove(d.abs("data/dev.db")))
			again := newDevice(t, "mac-d", machine, 0)
			again.get(src, one) // and where it was made
			for _, x := range []*device{src, other} {
				if x.read("data/dev.db") != string(now) {
					t.Errorf("the program has %q", x.read("data/dev.db"))
				}
			}
		})
	}
}

// A command that starts here waits for no open database, so the disk has to tell one from every other file that is in use. In its
// default mode SQLite leaves nothing beside the file while nobody writes.
func TestWhichFileIsAnOpenDatabase(t *testing.T) {
	db := contract.DatabaseHeader + "rows"
	for name, c := range map[string]struct {
		file, wal string
		open      bool
		is, waits bool // a database, and a newer version waits
		killed    bool
	}{
		"open":                           {file: db, open: true, is: true, waits: true},
		"closed":                         {file: db, is: true},
		"with changes beside it":         {file: db, wal: "rows", open: true, is: true, waits: true},
		"left in the middle of a change": {file: db, wal: "rows", is: true, waits: true, killed: true},
		"an open file of another kind":   {file: "a film", open: true},
		"an empty one":                   {open: true},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDevice(t, "lap-c", laptop, 0)
			d.write("data/dev.db", []byte(c.file))
			d.write("data/dev.db-wal", []byte(c.wal))
			d.s.o.Use = func(stdcontext.Context, string) ([]contract.DataOpen, error) {
				if !c.open {
					return nil, nil
				}
				return []contract.DataOpen{{Path: d.abs("data/dev.db"), Writing: true}}, nil
			}
			want := contract.UnsentFile{Path: "data/dev.db", Database: c.is, Unfinished: c.killed}
			if f, waits := d.s.OpenDatabase(ctx, spaceID, "data/dev.db"); f != want || waits != c.waits {
				t.Errorf("%+v, and a newer version waits: %v", f, waits)
			}
			if f, waits := d.s.OpenDatabase(ctx, spaceID, "data/other.db"); f.Database || waits {
				t.Error("it knows a file that is not there")
			}
		})
	}
}
