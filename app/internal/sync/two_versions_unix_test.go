//go:build !windows

package sync

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// walProgram adds a row to a database in the way that many programs do, and ends without closing it: the row is only in the -wal.
const walProgram = `
import os, sqlite3, sys
con = sqlite3.connect(sys.argv[1], isolation_level=None)
con.execute("PRAGMA journal_mode=" + sys.argv[3])
con.execute("CREATE TABLE IF NOT EXISTS item(who TEXT, n INTEGER)")
con.execute("INSERT INTO item(who, n) VALUES(?, 1)", (sys.argv[2],))
if sys.argv[3] == "delete":
    con.close()
os._exit(0)
`

// A real database with two versions: the line says that the -wal goes with it, and whoever does what it says has all rows of both. A -wal
// has no line of its own, also when only the database got another name: deleting it would empty a database.
func TestTwoVersionsOfARealDatabase(t *testing.T) {
	python := pythons(t)[0]
	_, a, b := syncedPair(t, map[string]string{"paper/notes.txt": "n"})
	adds := func(d *device, who, mode string) {
		t.Helper()
		if out, err := exec.Command(python, "-I", "-c", walProgram, d.abs("paper/app.db"), who, mode).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	rows := func(d *device, p string) []string {
		t.Helper()
		raw, err := exec.Command(python, "-I", "-c", dbCheck, d.abs(p)).Output()
		var is struct {
			Integrity string           `json:"integrity"`
			Rows      map[string][]int `json:"rows"`
		}
		if err != nil || json.Unmarshal(raw, &is) != nil || is.Integrity != "ok" {
			t.Fatalf("%s: %v, %s", p, err, raw)
		}
		var who []string
		for w := range is.Rows {
			who = append(who, w)
		}
		slices.Sort(who)
		return who
	}
	adds(a, "both", "delete")
	a.flush()
	b.apply()
	adds(b, "Beta", "wal")
	adds(a, "Alpha", "wal")
	b.flush()
	a.flush()
	b.apply()
	for _, d := range []*device{a, b} {
		c := d.s.Copies(testNS)
		if c == nil || c.Count != 1 || len(c.Files) != 1 || c.Files[0].Path != "paper/app.db" || c.Files[0].With != "-wal" {
			t.Fatalf("%s: %+v of %q", d.name, c, d.names("paper"))
		}
	}
	copied := b.s.Copies(testNS).Files[0].Copy
	if text, there := b.read(copied + "-wal"); !there || text == "" {
		t.Fatalf("no -wal beside %s: %q", copied, b.names("paper"))
	}
	// Only the database gets another name: nothing sends the person to delete what is left of it.
	if err := os.Rename(b.abs(copied), b.abs("paper/theirs.db")); err != nil {
		t.Fatal(err)
	}
	b.flush()
	if c := b.s.Copies(testNS); c != nil {
		t.Errorf("half of it: %+v", c)
	}
	// Both, as the line says.
	if err := os.Rename(b.abs(copied+"-wal"), b.abs("paper/theirs.db-wal")); err != nil {
		t.Fatal(err)
	}
	b.flush()
	if got := strings.Join(rows(b, "paper/theirs.db"), " ") + "; " + strings.Join(rows(b, "paper/app.db"), " "); got != "Alpha both; Beta both" {
		t.Errorf("rows: %s", got)
	}
	if c := b.s.Copies(testNS); c != nil {
		t.Errorf("both have names of their own: %+v", c)
	}
}
