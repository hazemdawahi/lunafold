package disk

import (
	stdcontext "context"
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
