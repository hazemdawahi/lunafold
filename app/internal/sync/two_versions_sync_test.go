package sync

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// copiesOf are the names of the copies that Copies gives, "" for each file that it only counts.
func (d *device) copiesOf() (names []string) {
	c := d.s.Copies(testNS)
	if c == nil {
		return nil
	}
	for _, f := range c.Files {
		if f.Path == "" || f.Kept {
			d.c.t.Errorf("%s: %+v", d.name, f)
		}
		names = append(names, f.Copy)
	}
	for int64(len(names)) < c.Count {
		names = append(names, "")
	}
	return names
}

// Both versions of a file stay, and every machine that has them says so: the one that made the copy, the other one, one that joins
// later, and each after a restart. It ends when the person has put it right.
func TestAFileWithTwoVersionsIsKnownEverywhere(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"paper/notes.txt": "a\n", "paper/other.txt": "x\n"})
	wants := func(d *device, names ...string) {
		t.Helper()
		if got := d.copiesOf(); !slices.Equal(got, names) {
			t.Errorf("%s says %q, want %q", d.name, got, names)
		}
	}
	wants(a)
	b.write("paper/notes.txt", "a\nof Beta\n")
	b.flush()
	a.write("paper/notes.txt", "a\nof Alpha\n")
	a.flush()
	copied, _ := c.conflictCopy("paper/notes.txt", "Alpha")
	b.apply()
	late := c.device("Late", contract.DeviceLaptop)
	late.apply()
	for _, d := range []*device{a, b, late} {
		d.mustRead(copied, "a\nof Alpha\n")
		wants(d, copied)
		d.restart()
		wants(d, copied)
		if got := d.s.Copies(testNS).Files[0].Path; got != "paper/notes.txt" {
			t.Errorf("%s: it is a copy of %q", d.name, got)
		}
	}
	// The copy gets a name of its own on one computer, and then nobody speaks of it any more.
	b.rename(copied, "paper/notes of Alpha.txt")
	b.flush()
	a.apply()
	late.apply()
	for _, d := range []*device{a, b, late} {
		wants(d)
		d.mustRead("paper/notes of Alpha.txt", "a\nof Alpha\n")
	}
	if got := a.s.Copies("spc_other"); got != nil {
		t.Errorf("a space that is not here: %+v", got)
	}
}

func TestWhichNamesAreASecondVersion(t *testing.T) {
	const mark = " (conflict from Desk 2026-12-31 074450)"
	long := strings.Repeat("a", contract.SegmentMaxBytes-len(mark)-len(".txt")) + mark + ".txt"
	d := newCluster(t).device("Alpha", contract.DeviceLaptop)
	for _, tc := range []struct {
		name  string
		lies  []string
		want  []string // the copies that are said
		count int64
	}{
		{"a copy beside its file", []string{"notes.txt", "notes" + mark + ".txt"}, []string{"notes" + mark + ".txt"}, 1},
		{"two copies in one second", []string{"n", "n (conflict from My PC 2026-12-31 074450 2)", "n" + mark}, []string{"n" + mark, "n (conflict from My PC 2026-12-31 074450 2)"}, 1},
		{"a copy of a copy", []string{"n" + mark, "n" + mark + " (conflict from B 2026-12-31 080000)"}, []string{"n" + mark + " (conflict from B 2026-12-31 080000)"}, 1},
		{"a folder", []string{"docs", "docs" + mark, "docs" + mark + "/a.txt"}, []string{"docs" + mark}, 1},
		{"a name that was cut", []string{long}, []string{long}, 1},
		{"the file is gone", []string{"notes" + mark + ".txt"}, nil, 0},
		{"a kept commit of git", []string{"p/.git/refs/heads/main", "p/.git/refs/heads/main" + mark, "p/.git/refs/heads/conflict/Desk-1"}, nil, 0},
		{"a database and its -wal", []string{"app.db", "app.db-wal", "app" + mark + ".db", "app" + mark + ".db-wal"}, []string{"app" + mark + ".db"}, 1},
		{"the copy of the database has a name of its own, and its rest does not", []string{"app.db", "app.db-wal", "app of Ann.db", "app" + mark + ".db-wal", "app" + mark + ".db-shm", "app" + mark + ".db-journal"}, nil, 0},
		{"what a person named", []string{"notes.txt", "notes (conflict from Ann).txt", "talk (conflict from 1990).txt", "notes copy.txt", "notes (2).txt", "notes.txt.bak"}, nil, 0},
		{"more than three", []string{"a", "b", "c", "d", "d" + mark, "c" + mark, "b" + mark, "a" + mark}, []string{"a" + mark, "b" + mark, "c" + mark}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d.onEngine(func(_ context.Context, e *engine) error {
				for _, p := range tc.lies {
					e.setRec(p, &record{Local: localStat{Kind: kindFile}})
				}
				return nil
			})
			got := d.s.Copies(testNS)
			if got == nil {
				got = &contract.ConflictCopies{}
			}
			var names []string
			for _, f := range got.Files {
				names = append(names, f.Copy)
			}
			slices.Sort(names)
			want := slices.Sorted(slices.Values(tc.want))
			if got.Count != tc.count || !slices.Equal(names, want) {
				t.Errorf("%d copies, by name %q, want %d, %q", got.Count, names, tc.count, want)
			}
			d.onEngine(func(_ context.Context, e *engine) error {
				for _, p := range tc.lies {
					e.delRec(p)
				}
				return nil
			})
			if got := d.s.Copies(testNS); got != nil {
				t.Errorf("after they went: %+v", got)
			}
		})
	}
}

// One file with many versions is one file, and says how many there are. A database says what belongs to it, and a name that was cut that
// it was.
func TestWhatIsSaidOfASecondVersion(t *testing.T) {
	d := newCluster(t).device("Alpha", contract.DeviceLaptop)
	mark := func(n int) string { return fmt.Sprintf(" (conflict from Desk 2026-12-31 07445%d)", n) }
	long := strings.Repeat("a", contract.SegmentMaxBytes-len(mark(0))-len(".txt")) + mark(0) + ".txt"
	d.onEngine(func(_ context.Context, e *engine) error {
		for _, p := range []string{"b.txt", "b" + mark(0) + ".txt", "b" + mark(1) + ".txt", "b" + mark(2) + ".txt", "b" + mark(3) + ".txt",
			"c.db", "c.db-wal", "c" + mark(0) + ".db", "d.txt", "d" + mark(0) + ".txt", long, "z.txt", "z" + mark(0) + ".txt"} {
			e.setRec(p, &record{Local: localStat{Kind: kindFile}})
		}
		return nil
	})
	want := &contract.ConflictCopies{Count: 5, Files: []contract.FlushConflict{
		{Path: originalOf(long), Copy: long, Cut: true},
		{Path: "b.txt", Copy: "b" + mark(0) + ".txt", Versions: 5}, {Path: "b.txt", Copy: "b" + mark(1) + ".txt", Versions: 5}, {Path: "b.txt", Copy: "b" + mark(2) + ".txt", Versions: 5},
		{Path: "c.db", Copy: "c" + mark(0) + ".db", With: "-wal"},
	}}
	if got := d.s.Copies(testNS); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// Two names that differ only in capitals are one file with two versions: every machine says so, by the name that stayed.
func TestTwoNamesInCapitalsAreTwoVersions(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	a.write("one/README.md", "large")
	a.write("one/readme.md", "small")
	if len(a.names("one")) < 2 {
		t.Skip("this disk has one name for the two")
	}
	a.flush()
	b.apply()
	a.write("two/Plan.md", "of Alpha")
	b.write("two/plan.md", "of Beta")
	a.flush()
	b.flush()
	b.apply()
	a.apply()
	for _, d := range []*device{a, b} {
		got := d.s.Copies(testNS)
		if got == nil || got.Count != 2 || len(got.Files) != 2 {
			t.Fatalf("%s says %+v of %q and %q", d.name, got, d.names("one"), d.names("two"))
		}
		for _, f := range got.Files {
			if !d.exists(f.Path) || !d.exists(f.Copy) {
				t.Errorf("%s: %+v names what is not there: %q, %q", d.name, f, d.names("one"), d.names("two"))
			}
		}
	}
}

// What a project had before it was kept on one computer ends with it: nothing there syncs, so nothing there is a second version for anybody.
func TestSecondVersionsInAPrivateProject(t *testing.T) {
	const copied = "diary/day (conflict from Desk 2026-12-31 074450).txt"
	d := newCluster(t).device("Alpha", contract.DeviceLaptop, withKeeping())
	d.write("diary/day.txt", "one")
	d.write(copied, "two")
	d.write("notes.txt", "n")
	d.flush()
	if got := d.copiesOf(); !slices.Equal(got, []string{copied}) {
		t.Fatalf("%q", got)
	}
	d.keep("diary")
	d.remove(copied)
	d.rescan()
	if got := d.s.Copies(testNS); got != nil {
		t.Errorf("%+v", got)
	}
}

// A result takes the name of a file of this computer that git ignores. The file stays beside it, and the line says where, also after a
// restart, until it is gone.
func TestAResultLeavesASecondVersion(t *testing.T) {
	_, box, mac := resultHome(t)
	mac.write("p/outputs/score.txt", "mine")
	mac.write("p/outputs/other.txt", "mine too")
	mac.flush()
	box.write("p/outputs/score.txt", "one")
	box.write("p/outputs/model.bin", "one")
	box.results("p/outputs")
	mac.land()
	copies := mac.conflictCopies("p/outputs", "score")
	if len(copies) != 1 {
		t.Fatalf("copies %v", copies)
	}
	at := "p/outputs/" + copies[0]
	mac.mustRead(at, "mine")
	want := []contract.FlushConflict{{Path: "p/outputs/score.txt", Copy: at}}
	for _, when := range []string{"now", "after a restart"} {
		if got := mac.s.Copies(testNS); got == nil || got.Count != 1 || !slices.Equal(got.Files, want) {
			t.Fatalf("%s: %+v", when, got)
		}
		if when == "now" {
			mac.restart()
		}
	}
	mac.remove(at)
	if got := mac.s.Copies(testNS); got != nil {
		t.Errorf("it is gone: %+v", got)
	}
}

// BenchmarkCopiesOf200k is what one question of `lunafold status` costs in a folder of 200,000 files, of which 20 have two versions.
//
//	go test -run '^$' -bench CopiesOf200k ./internal/sync/
func BenchmarkCopiesOf200k(b *testing.B) {
	d := newCluster(b).device("Bench", contract.DeviceLaptop)
	d.settle()
	put := func(e *engine, from, to int) {
		for i := from; i < to; i++ {
			e.setRec(fmt.Sprintf("d%03d/a file with a name %06d.txt", i%400, i), &record{Local: localStat{Kind: kindFile, Ino: uint64(i + 1)}})
		}
	}
	d.onEngine(func(_ context.Context, e *engine) error {
		put(e, 0, 200_000)
		for i := range 20 {
			e.setRec(fmt.Sprintf("d%03d/a file with a name %06d (conflict from Desk 2026-12-31 074450).txt", i, i), &record{Local: localStat{Kind: kindFile}})
		}
		return nil
	})
	b.Run("question", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if c := d.s.Copies(testNS); c == nil || c.Count != 20 {
				b.Fatalf("%+v", c)
			}
		}
	})
	b.Run("a name comes", func(b *testing.B) { // what each change of the index pays for it
		b.ReportAllocs()
		r := &record{Local: localStat{Kind: kindFile}}
		d.onEngine(func(_ context.Context, e *engine) error {
			for b.Loop() {
				e.noteCopyAt("d001/a file with a name 000001.txt", r)
			}
			return nil
		})
	})
}
