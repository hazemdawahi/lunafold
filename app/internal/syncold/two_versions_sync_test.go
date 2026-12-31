package sync

import (
	"context"
	"fmt"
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
		{"two copies in one second", []string{"n", "n (conflict from My PC 2026-12-31 074450 2)", "n" + mark}, []string{"n" + mark, "n (conflict from My PC 2026-12-31 074450 2)"}, 2},
		{"a copy of a copy", []string{"n" + mark, "n" + mark + " (conflict from B 2026-12-31 080000)"}, []string{"n" + mark + " (conflict from B 2026-12-31 080000)"}, 1},
		{"a folder", []string{"docs", "docs" + mark, "docs" + mark + "/a.txt"}, []string{"docs" + mark}, 1},
		{"a name that was cut", []string{long}, []string{long}, 1},
		{"the file is gone", []string{"notes" + mark + ".txt"}, nil, 0},
		{"a kept commit of git", []string{"p/.git/refs/heads/main", "p/.git/refs/heads/main" + mark, "p/.git/refs/heads/conflict/Desk-1"}, nil, 0},
		{"a database and its -wal", []string{"app.db", "app.db-wal", "app" + mark + ".db", "app" + mark + ".db-wal"}, []string{"app" + mark + ".db"}, 1},
		{"a file that only ends in -wal", []string{"sea-wal", "sea.my-wal", "sea" + mark + ".my-wal"}, []string{"sea" + mark + ".my-wal"}, 1},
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
