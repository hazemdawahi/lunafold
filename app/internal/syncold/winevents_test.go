package sync

import (
	"encoding/binary"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// notifyBuffer is what Windows would write for events: each record starts at a multiple of four.
func notifyBuffer(events ...changedName) []byte {
	var buf []byte
	for i, ev := range events {
		name := utf16.Encode([]rune(ev.name))
		size := 12 + 2*len(name)
		next := (size + 3) &^ 3
		rec := make([]byte, next)
		if i < len(events)-1 {
			binary.LittleEndian.PutUint32(rec, uint32(next))
		}
		binary.LittleEndian.PutUint32(rec[4:], ev.action)
		binary.LittleEndian.PutUint32(rec[8:], uint32(2*len(name)))
		for j, u := range name {
			binary.LittleEndian.PutUint16(rec[12+2*j:], u)
		}
		buf = append(buf, rec...)
	}
	return buf
}

func TestChangedNames(t *testing.T) {
	want := []changedName{{"a.txt", 1}, {`src\main.go`, entryModified}, {`src\old`, entryRenamedOld}, {`src\new`, 5}, {`日本\café 😀.md`, entryRemoved}}
	buf := notifyBuffer(want...)
	if got := changedNames(buf); !slices.Equal(got, want) {
		t.Fatalf("read %v", got)
	}
	second := int(binary.LittleEndian.Uint32(buf))
	for what, damage := range map[string]func(b []byte) []byte{
		"nothing":                    func(b []byte) []byte { return nil },
		"cut":                        func(b []byte) []byte { return b[:len(b)-8] },
		"a name past the end":        func(b []byte) []byte { binary.LittleEndian.PutUint32(b[second+8:], 1<<31); return b },
		"half a letter":              func(b []byte) []byte { binary.LittleEndian.PutUint32(b[second+8:], 5); return b },
		"no name":                    func(b []byte) []byte { binary.LittleEndian.PutUint32(b[second+8:], 0); return b },
		"the next one in this one":   func(b []byte) []byte { binary.LittleEndian.PutUint32(b[second:], 4); return b },
		"the next one past the end":  func(b []byte) []byte { binary.LittleEndian.PutUint32(b[second:], 1<<31); return b },
		"the next one at the end":    func(b []byte) []byte { binary.LittleEndian.PutUint32(b[second:], uint32(len(b)-second)); return b },
		"less than a record is left": func(b []byte) []byte { binary.LittleEndian.PutUint32(b[second:], uint32(len(b)-second-4)); return b },
	} {
		if got := changedNames(damage(slices.Clone(buf))); got != nil {
			t.Errorf("%s: %v", what, got)
		}
	}
}

func FuzzChangedNames(f *testing.F) {
	f.Add(notifyBuffer(changedName{`a\b`, 1}, changedName{"c", 2}))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, buf []byte) {
		for _, ev := range changedNames(buf) {
			if ev.name == "" {
				t.Fatal("an event without a name")
			}
		}
	})
}

func TestToldPaths(t *testing.T) {
	const added, renamedNew = 1, 5
	names := map[string]string{`LONGFO~1`: `long folder name`, `LONGFO~1\LONGFI~1.TXT`: `long folder name\long file name.txt`,
		`long folder name\LONGFI~1.TXT`: `long folder name\long file name.txt`, `OWN~1.TXT`: `OWN~1.TXT`, `NODE_M~1\x.js`: `node_modules\x.js`}
	asked := 0
	long := func(p string) (string, bool) { asked++; l, ok := names[p]; return l, ok }
	isDir := func(p string) bool { return p == "src" || p == "long folder name" }
	skip := func(rel string) bool { return rel == "node_modules" || strings.HasSuffix(rel, "/node_modules") }
	for _, tc := range []struct {
		what   string
		events []changedName
		want   []string
		asked  int
	}{
		{"separators", []changedName{{`src\a\b.go`, added}, {"c.go", entryModified}}, []string{"src/a/b.go", "c.go"}, 0},
		{"both names of a rename", []changedName{{`src\old.go`, entryRenamedOld}, {`src\new.go`, renamedNew}}, []string{"src/old.go", "src/new.go"}, 0},
		{"each once", []changedName{{"a", added}, {"a", entryModified}, {"a", entryModified}}, []string{"a"}, 0},
		{"the times of a folder", []changedName{{`src\a.go`, added}, {"src", entryModified}}, []string{"src/a.go"}, 0},
		{"a new folder", []changedName{{"src", added}}, []string{"src"}, 0},
		{"a short name", []changedName{{`LONGFO~1\LONGFI~1.TXT`, entryModified}}, []string{"long folder name/long file name.txt"}, 1},
		{"a file that is really named so", []changedName{{`OWN~1.TXT`, entryModified}}, []string{"OWN~1.TXT"}, 1},
		{"a short name that nobody knows", []changedName{{`src\GONE~1.TXT`, entryModified}}, []string{"src"}, 1},
		{"in a folder with a short name", []changedName{{`LONGFO~1\GONE~1.TXT`, entryModified}}, []string{"long folder name"}, 2},
		{"a deleted short name is not asked for", []changedName{{`src\LONGFI~1.TXT`, entryRemoved}, {`LONGFI~1.TXT`, entryRenamedOld}}, []string{"src", ""}, 0},
		{"deleted in a folder with a short name", []changedName{{`LONGFO~1\LONGFI~1.TXT`, entryRemoved}}, []string{"long folder name"}, 1},
		{"all of it gone", []changedName{{`GONE~1\GONE~2\a.txt`, entryRemoved}}, []string{""}, 3},
		{"a tilde alone is no short name", []changedName{{`~$letter.docx`, entryRemoved}, {"notes.txt~", added}}, []string{"~$letter.docx", "notes.txt~"}, 0},
		{"what is left out", []changedName{{"node_modules", added}, {`node_modules\x\a.js`, added}, {`web\node_modules\b.js`, added}, {`NODE_M~1\x.js`, added},
			{`web\c.js`, added}}, []string{"node_modules", "web/c.js"}, 1},
	} {
		asked = 0
		if got := toldPaths(tc.events, long, isDir, skip); !slices.Equal(got, tc.want) || asked != tc.asked {
			t.Errorf("%s: told %q after asking for %d long names, want %q after %d", tc.what, got, asked, tc.want, tc.asked)
		}
	}
	if got := toldPaths([]changedName{{`node_modules\a`, added}}, long, isDir, nil); !slices.Equal(got, []string{"node_modules/a"}) {
		t.Errorf("nothing is left out: %q", got)
	}
	for _, tc := range [][3]string{{`C:\Users\runneradmin\space\long folder name\f`, `LONGFO~1\f`, `long folder name\f`}, {`C:\s\a b`, "A~1", "a b"}, {"x", `a\b`, "x"}} {
		if got := lastNames(tc[0], tc[1]); got != tc[2] {
			t.Errorf("the end of %s for %s is %s", tc[0], tc[1], got)
		}
	}
}
