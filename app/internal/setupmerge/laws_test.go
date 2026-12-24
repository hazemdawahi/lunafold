package setupmerge

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// What must hold for any files (contracts/state.md §13.7): the fuzz tests try it on many.

// testSpec has one of each kind. A text that starts with "own" stays here, and so does a set's element or a unit with
// one in it, but for a unit's inner objects.
func testSpec() Spec {
	return Spec{
		Sets: map[string]func(any) string{
			"/allow":           nil,
			"/projects/*/list": nil,
			"/hooks/*": func(e any) string {
				m, _ := e.(map[string]any)
				s, _ := m["on"].(string)
				return s
			},
		},
		Units: map[string]func(any, any) bool{
			"/servers/*": nil,
			"/plugins/*": func(mine, theirs any) bool { return version(mine) > version(theirs) },
		},
		Own: func(path []string, v any) bool {
			_, list := v.([]any)
			switch {
			case list && (path[0] == "allow" && len(path) == 1 || path[0] == "hooks" && len(path) == 2 || path[0] == "projects" && len(path) == 3 && path[2] == "list"):
				return false // a set: its elements are asked for
			case path[len(path)-1] == "*" && path[0] != "servers":
				return hasOwn(v)
			case path[0] == "servers" && len(path) == 2:
				m, ok := v.(map[string]any)
				if !ok {
					return hasOwn(v)
				}
				for _, x := range m {
					if _, inner := x.(map[string]any); !inner && hasOwn(x) {
						return true
					}
				}
				return false
			case path[0] == "plugins" && len(path) == 2:
				return hasOwn(v)
			}
			if _, object := v.(map[string]any); object {
				return false
			}
			return hasOwn(v)
		},
	}
}

// version orders any two values, so that no two different ones are equally new.
func version(v any) string {
	m, _ := v.(map[string]any)
	all, _ := json.Marshal(v)
	return fmt.Sprint(m["version"], string(all))
}

func hasOwn(v any) bool {
	switch v := v.(type) {
	case string:
		return strings.HasPrefix(v, "own")
	case []any:
		return slices.ContainsFunc(v, hasOwn)
	case map[string]any:
		for _, x := range v {
			if hasOwn(x) {
				return true
			}
		}
	}
	return false
}

func mustParse(t testing.TB, b []byte, s Spec) *node {
	t.Helper()
	d, err := parse("the test", b, s.rules())
	if err != nil {
		t.Fatalf("%v in %q", err, b)
	}
	return d.root
}

func says(t testing.TB, a, b []byte, s Spec) bool {
	t.Helper()
	if s.Text {
		return sameLines(a, b)
	}
	return equal(mustParse(t, a, s), mustParse(t, b, s))
}

func must[T any](t testing.TB) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func merge(t testing.TB, b Base, mine, theirs []byte, s Spec) ([]byte, []Clash) {
	t.Helper()
	merged, clashes, err := Merge(b, mine, theirs, s)
	if err != nil {
		t.Fatalf("Merge: %v\nbase %q\nmine %q\ntheirs %q", err, b, mine, theirs)
	}
	return merged, clashes
}

// ownValues are the values of a file that stay, with their text, in order.
func ownValues(n *node, s Spec) []string {
	k := keeper{own: s.Own}
	var list []string
	var walk func(path []string, n *node)
	walk = func(path []string, n *node) {
		if !n.isObject() && !n.isSet() {
			return
		}
		for _, it := range n.items {
			below := append(slices.Clone(path), it.name)
			if n.isSet() {
				below[len(path)] = "*"
			}
			if k.stays(below, it.val) {
				list = append(list, pointer(below)+" "+string(it.val.raw))
			} else {
				walk(below, it.val)
			}
		}
	}
	walk(nil, n)
	return list
}

// checkWritten: after merged is written over file, there is nothing to send and nothing to write.
func checkWritten(t testing.TB, file, merged []byte, s Spec) []byte {
	t.Helper()
	if merged == nil {
		if got := must[[]byte](t)(WriteBack(file, nil, s)); !bytes.Equal(got, file) {
			t.Fatalf("nothing is stored, and %q became %q", file, got)
		}
		return file
	}
	w := must[[]byte](t)(WriteBack(file, merged, s))
	again := must[[]byte](t)(WriteBack(w, merged, s))
	if !bytes.Equal(w, again) {
		t.Fatalf("written twice\nfile   %q\nmerged %q\nfirst  %q\nsecond %q", file, merged, w, again)
	}
	b := Base{Disk: must[[]byte](t)(Shared(w, Base{}, s)), Stored: merged}
	form := must[[]byte](t)(Shared(w, b, s))
	if !bytes.Equal(form, b.Disk) {
		t.Fatalf("the form %q of %q is not its base %q", form, w, b.Disk)
	}
	got, clashes := merge(t, b, form, merged, s)
	if !bytes.Equal(got, merged) || len(clashes) > 0 {
		t.Fatalf("an echo\nfile    %q\nwritten %q\nmerged  %q\nthen    %q, clashes %v", file, w, merged, got, clashes)
	}
	if s.Text {
		if !sameLines(w, merged) {
			t.Fatalf("WriteBack(%q, %q) = %q", file, merged, w)
		}
		return w
	}
	if a, b := ownValues(mustParse(t, file, s), s), ownValues(mustParse(t, w, s), s); !slices.Equal(a, b) {
		t.Fatalf("what stays is not as it was\nfile   %q\nmerged %q\ngot    %q\nbefore %q\nafter  %q", file, merged, w, a, b)
	}
	if bytes.Contains(b.Disk, []byte(`"own`)) {
		t.Fatalf("the form %q of %q has a value that stays", b.Disk, w)
	}
	open := s
	open.Own = nil
	w = must[[]byte](t)(WriteBack(file, merged, open))
	if form := must[[]byte](t)(Shared(w, Base{}, open)); !says(t, form, merged, open) {
		t.Fatalf("Shared(WriteBack(%q, %q)) = %q", file, merged, form)
	}
	return w
}

// checkMerge holds for a merge of any two sides.
func checkMerge(t testing.TB, base, mine, theirs []byte, s Spec) {
	t.Helper()
	b := Base{Disk: base, Stored: base}
	fail := func(what string, merged []byte, clashes []Clash) {
		t.Helper()
		t.Fatalf("%s\nbase   %q\nmine   %q\ntheirs %q\nmerged %q\nclashes %v", what, base, mine, theirs, merged, clashes)
	}
	merged, clashes := merge(t, b, mine, theirs, s)
	if says(t, merged, theirs, s) && !bytes.Equal(merged, theirs) {
		fail("the same as theirs, in other bytes", merged, clashes)
	}
	if got, c := merge(t, b, base, theirs, s); base != nil && (!bytes.Equal(got, theirs) || len(c) > 0) {
		fail("nothing changed here", got, c)
	}
	if got, c := merge(t, b, mine, base, s); base != nil && (!says(t, got, mine, s) || len(c) > 0) {
		fail("nothing changed there", got, c)
	}
	swapped, back := merge(t, b, theirs, mine, s)
	if s.Text {
		checkLines(t, base, mine, theirs, merged, clashes, fail)
		if len(clashes) != len(back) || len(clashes) == 0 && !slices.Equal(lineSet(merged), lineSet(swapped)) {
			fail(fmt.Sprintf("swapped: %q %v", swapped, back), merged, clashes)
		}
		return
	}
	if again, _ := merge(t, b, mine, merged, s); !bytes.Equal(again, merged) {
		fail(fmt.Sprintf("merged again: %q", again), merged, clashes)
	}
	if !slices.Equal(places(clashes), places(back)) || len(clashes) == 0 && !says(t, merged, swapped, s) {
		fail(fmt.Sprintf("swapped: %q %v", swapped, back), merged, clashes)
	}
	named := map[string]string{} // the place that a clash would have, where it is another
	in := func(b []byte) map[string]string { return leaves(mustParse(t, b, s), named) }
	inBase, inMine, inTheirs, inMerged := in(base), in(mine), in(theirs), in(merged)
	for p, v := range inMine {
		if inMerged[p] == v || strings.HasPrefix(p, "/plugins/") {
			continue
		}
		at := cmp.Or(named[p], p)
		named := slices.ContainsFunc(clashes, func(c Clash) bool { return at == c.Path || strings.HasPrefix(at, c.Path+"/") })
		if !named && (inBase[p] != v || inTheirs[p] == v) {
			fail("lost without a clash: "+p+" "+v, merged, clashes)
		}
	}
	for p, v := range inMerged {
		if inMine[p] != v && inTheirs[p] != v {
			fail("from nowhere: "+p+" "+v, merged, clashes)
		}
	}
}

func places(clashes []Clash) []string {
	var list []string
	for _, c := range clashes {
		list = append(list, c.Path)
	}
	slices.Sort(list)
	return list
}

// leaves are the values of a file by place. An element of a set has its content as its place, and a unit's own values
// are one.
func leaves(root *node, named map[string]string) map[string]string {
	out := map[string]string{}
	var walk func(path []string, n *node)
	walk = func(path []string, n *node) {
		switch {
		case n.isObject():
			var rest []item
			for _, it := range n.items {
				if n.isUnit() && !it.val.isObject() {
					rest = append(rest, it)
					continue
				}
				walk(append(path, it.name), it.val)
			}
			if n.isUnit() {
				out[pointer(path)+"/(rest)"] = string(canon(nil, &node{kind: '{', items: rest}))
			}
		case n.isSet():
			for i, id := range identify(n)[0].ids {
				content := string(canon(nil, n.items[i].val))
				at := pointer(append(path, "content "+content))
				out[at] = content
				if id[0] == 'n' {
					named[at] = pointer(append(path, id[1:]))
				}
			}
		default:
			out[pointer(path)] = string(canon(nil, n))
		}
	}
	walk(nil, root)
	return out
}

func lineSet(text []byte) []string {
	list := lines(text)
	slices.Sort(list)
	return slices.Compact(list)
}

func checkLines(t testing.TB, base, mine, theirs, merged []byte, clashes []Clash, fail func(string, []byte, []Clash)) {
	t.Helper()
	for _, line := range lines(merged) {
		if !slices.Contains(lines(mine), line) && !slices.Contains(lines(theirs), line) {
			fail("a line from nowhere, such as a conflict mark", merged, clashes)
		}
	}
	inBase, inTheirs, inMerged := lineSet(base), lineSet(theirs), lineSet(merged)
	// Of a line that a text has more than once, each side can have deleted another one.
	often := map[string]bool{}
	for _, text := range [][]byte{base, mine, theirs} {
		seen := map[string]bool{}
		for _, line := range lines(text) {
			often[line] = often[line] || seen[line]
			seen[line] = true
		}
	}
	for i, line := range lines(mine) {
		if _, ok := slices.BinarySearch(inMerged, line); ok {
			continue
		}
		if slices.ContainsFunc(clashes, func(c Clash) bool { return c.To == 0 || c.From <= i+1 && i+1 <= c.To }) {
			continue
		}
		_, was := slices.BinarySearch(inBase, line)
		if _, there := slices.BinarySearch(inTheirs, line); !was || there && !often[line] {
			fail(fmt.Sprintf("line %d is lost without a clash", i+1), merged, clashes)
		}
	}
	for _, line := range lines(theirs) {
		if _, ok := slices.BinarySearch(inMerged, line); !ok && !slices.Contains(inBase, line) {
			fail("a line of theirs is lost", merged, clashes)
		}
	}
	for _, c := range clashes {
		if c.Path != "" || c.From > c.To {
			fail("a wrong clash", merged, clashes)
		}
	}
}

// maker makes files from the bytes of a fuzz test.
type maker struct{ data []byte }

func (g *maker) n(n int) int {
	if len(g.data) == 0 {
		return 0
	}
	b := int(g.data[0])
	g.data = g.data[1:]
	return b % n
}

func (g *maker) pick(list ...string) string { return list[g.n(len(list))] }

func (g *maker) object(key, value func() any) map[string]any {
	m := map[string]any{}
	for range g.n(4) {
		m[key().(string)] = value()
	}
	return m
}

func (g *maker) list(value func() any) []any {
	l := []any{}
	for range g.n(4) {
		l = append(l, value())
	}
	return l
}

func (g *maker) scalar() any {
	return []any{"x", "y", "z", "own x", "own y", json.Number("1"), json.Number("1.0"), json.Number("2e3"), json.Number("2000"), true, nil}[g.n(11)]
}

func (g *maker) value() any {
	switch g.n(6) {
	case 0:
		return g.list(g.scalar)
	case 1, 2:
		return g.object(g.key, g.value)
	}
	return g.scalar()
}

func (g *maker) key() any { return g.pick("a", "b", "c", "*", `d/~."é`, "") }

func (g *maker) file() any {
	file := map[string]any{}
	odd := func(v any) any {
		if g.n(12) == 11 {
			return g.scalar()
		}
		return v
	}
	for range g.n(8) {
		switch g.n(6) {
		case 0:
			file[g.key().(string)] = g.value()
		case 1:
			file["allow"] = odd(g.list(g.scalar))
		case 2:
			file["hooks"] = odd(g.object(g.key, func() any {
				return odd(g.list(func() any { return map[string]any{"on": g.pick("p", "q", ""), "do": g.scalar()} }))
			}))
		case 3:
			file["servers"] = odd(g.object(g.key, func() any {
				server := map[string]any{"run": g.scalar()}
				if g.n(2) == 1 {
					server["args"] = g.list(g.scalar)
				}
				if g.n(3) > 0 {
					server["env"] = odd(g.object(g.key, g.scalar))
				}
				return odd(server)
			}))
		case 4:
			file["projects"] = g.object(g.key, func() any { return map[string]any{"list": g.list(g.scalar), "ok": g.scalar()} })
		case 5:
			file["plugins"] = g.object(g.key, func() any {
				entry := map[string]any{"version": g.pick("1", "2", "3")}
				if g.n(2) == 1 {
					return []any{entry}
				}
				return entry
			})
		}
	}
	return file
}

// change changes some values of v.
func (g *maker) change(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		if l, ok := v.([]any); ok && g.n(2) == 1 && len(l) > 0 {
			return append(slices.Clone(l[1:]), l[0])
		}
		return g.scalar()
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := map[string]any{}
	for _, k := range keys {
		switch g.n(5) {
		case 0:
			out[k] = g.change(m[k])
		case 1:
		default:
			out[k] = m[k]
		}
	}
	return out
}

// text writes v in one of several styles.
func (g *maker) text(v any) []byte {
	style := g.n(5)
	var b []byte
	if style == 0 {
		b, _ = json.Marshal(v)
		return b
	}
	b, _ = json.MarshalIndent(v, "", []string{"", "  ", "\t", "    ", " "}[style])
	b = append(b, '\n')
	if g.n(3) == 2 {
		b = bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n"))
	}
	return b
}

// noise are the same n bytes for the same seed.
func noise(seed, n int) []byte {
	data := make([]byte, n)
	r := rand.New(rand.NewPCG(uint64(seed), 1))
	for i := range data {
		data[i] = byte(r.Uint32())
	}
	return data
}

func checkMade(t *testing.T, data []byte) {
	g := maker{data: data}
	s := testSpec()
	file := g.file()
	base, mine, theirs := g.text(file), g.text(g.change(file)), g.text(g.change(g.change(file)))
	other := g.text(g.file())
	checkMerge(t, base, mine, theirs, s)
	checkMerge(t, nil, mine, other, s)
	checkMerge(t, other, mine, theirs, s)
	for _, pair := range [][2][]byte{{mine, theirs}, {other, mine}, {mine, other}, {nil, other}, {other, []byte(`{}`)}} {
		checkWritten(t, pair[0], pair[1], s)
	}
	checkLoop(t, [][]byte{base, mine, theirs, other}, s)
}

func TestManyFiles(t *testing.T) {
	for seed := range 1000 {
		checkMade(t, noise(seed, 400))
	}
}

func TestManyTexts(t *testing.T) {
	for seed := range 5000 {
		data := noise(seed, 60)
		text := func() []byte {
			b := []byte{} // not nil, which is no text
			for range data[0] % 12 {
				b = append(b, []string{"a", "b", "c", "d", "", "e\r"}[data[1]%6]...)
				b = append(b, '\n')
				data = data[1:]
			}
			data = data[1:]
			return b
		}
		checkTexts(t, text(), text(), text())
	}
}

// Edits of a text of which the merge was stored and, since the file changed again, not written: merged once more against
// the old base, no line is there twice.
func TestStoredAndNotWritten(t *testing.T) {
	for seed := range 5000 {
		g := maker{data: noise(seed, 100)}
		var base []string
		for i := range 3 + g.n(6) {
			base = append(base, fmt.Sprint("line ", i))
		}
		edit := func(who string) []byte {
			var out []string
			for i, line := range base {
				switch g.n(8) {
				case 0:
					out = append(out, fmt.Sprint(who, " changed ", i))
				case 1:
				case 2:
					out = append(out, line, fmt.Sprint(who, " added ", i))
				default:
					out = append(out, line)
				}
			}
			return []byte(strings.Join(out, "\n") + "\n")
		}
		old, s := []byte(strings.Join(base, "\n")+"\n"), Spec{Text: true}
		mine, theirs := edit("mine"), edit("theirs")
		checkTexts(t, old, mine, theirs)
		merged, _ := merge(t, Base{old, old}, mine, theirs, s)
		if again, _ := merge(t, Base{old, old}, mine, merged, s); !bytes.Equal(again, merged) {
			t.Fatalf("base   %q\nmine   %q\ntheirs %q\nonce   %q\ntwice  %q", old, mine, theirs, merged, again)
		}
	}
}

func FuzzJSON(f *testing.F) {
	for seed := range 20 {
		f.Add(noise(seed, 400))
	}
	f.Fuzz(checkMade)
}

// checkLoop lets two computers and a hub go through edits, some of them made between the commit and the write. An edit of
// one computer alone never meets an older one of its own. In the end both have nothing to send, and what stays on one of
// them never reached the hub.
func checkLoop(t testing.TB, edits [][]byte, s Spec) {
	t.Helper()
	type computer struct {
		file []byte
		base Base
	}
	var hub []byte
	refill := func(c *computer) (made bool) {
		file, places, err := Refill(c.file, c.base, s)
		if err != nil {
			t.Fatal(err)
		}
		c.file = file
		return places != nil
	}
	pass := func(c *computer, late []byte) bool {
		refill(c)
		mine := must[[]byte](t)(Shared(c.file, c.base, s))
		merged, _ := merge(t, c.base, mine, hub, s)
		sent := !bytes.Equal(merged, hub)
		if s.Own != nil && bytes.Contains(merged, []byte(`"own`)) {
			t.Fatalf("a value that stays reached the hub: %q", merged)
		}
		hub = merged
		if late != nil { // the file changed before it was written
			c.file, c.base = late, Base{Disk: mine, Stored: mine}
			return sent
		}
		next := must[[]byte](t)(WriteBack(c.file, merged, s))
		wrote := !bytes.Equal(next, c.file)
		c.file, c.base = next, Base{Disk: must[[]byte](t)(Shared(next, Base{}, s)), Stored: merged}
		return sent || wrote
	}
	alone := computer{file: edits[0]}
	pass(&alone, nil)
	alone.file = edits[1]
	pass(&alone, edits[2])
	if !refill(&alone) {
		mine := must[[]byte](t)(Shared(alone.file, alone.base, s))
		if merged, clashes := merge(t, alone.base, mine, hub, s); len(clashes) > 0 || !says(t, merged, mine, s) {
			t.Fatalf("his own edit of before is in the way\nedits %q\nhub %q\nmerged %q, clashes %v", edits, hub, merged, clashes)
		}
	}

	hub = nil
	both := [2]computer{{file: edits[0]}, {file: edits[1]}}
	pass(&both[0], nil)
	pass(&both[1], edits[2])
	pass(&both[0], edits[3])
	for range 3 {
		pass(&both[0], nil)
		pass(&both[1], nil)
	}
	for i := range both {
		if pass(&both[i], nil) {
			t.Fatalf("computer %d is not at rest\nedits %q\nhub %q\nfile %q", i, edits, hub, both[i].file)
		}
	}
}

// FuzzBytes takes any bytes: an error, or everything holds.
func FuzzBytes(f *testing.F) {
	for _, seed := range [][3]string{
		{`{}`, ``, `{"a": 1}`},
		{`{"a":{"b":[1,2,{"c":null}]},"allow":["x","x"]}`, `{"allow":["own","x"],"a":1.0}`, "{\r\n\t\"a\": {}\r\n}\r\n"},
		{`{"servers":{"s":{"run":"x","env":{"K":"own"}}}}`, `{"servers":{"s":{"run":"y","env":{"L":"z"}}}}`, `{"servers":{}}`},
		{`{"hooks":{"a":[{"on":"p","do":"own"},{"on":"p","do":"x"}]}}`, `{"hooks":{"a":[{"on":"p","do":"y"}]}}`, `{"hooks":{"a":[]}}`},
		{`{"\ud83d":1,"\ud83e":2}`, `{"a\/b":"\u0041"}`, `{"a/b":"A"}`},
	} {
		f.Add([]byte(seed[0]), []byte(seed[1]), []byte(seed[2]))
	}
	f.Fuzz(func(t *testing.T, a, b, c []byte) {
		s := testSpec()
		for _, x := range [][]byte{a, b, c} {
			if _, err := parse("it", x, s.rules()); err != nil {
				return
			}
		}
		checkMerge(t, a, b, c, s)
		checkMerge(t, nil, b, c, s)
		checkWritten(t, a, b, s)
		checkWritten(t, b, c, s)
		checkLoop(t, [][]byte{a, b, c, a}, s)
	})
}

func FuzzLines(f *testing.F) {
	for _, seed := range [][3]string{
		{"a\nb\nc\n", "a\nx\nc\n", "a\nb\nc\nd\n"},
		{"a\n\nb", "a\r\n\r\nb\r\nc", "\na\n\nb\n\nd\n"},
		{"", "a\n\nb\n", "c\n\nb\n"},
		{"a\nb\na\nb\n", "b\na\nb\na\n", "a\na\nb\nb\n"},
	} {
		f.Add([]byte(seed[0]), []byte(seed[1]), []byte(seed[2]))
	}
	f.Fuzz(checkTexts)
}

func checkTexts(t *testing.T, a, b, c []byte) {
	s := Spec{Text: true}
	if checkText("it", a) != nil || checkText("it", b) != nil || checkText("it", c) != nil {
		return
	}
	checkMerge(t, a, b, c, s)
	checkMerge(t, nil, b, c, s)
	checkWritten(t, a, b, s)
	checkWritten(t, b, c, s)
	checkLoop(t, [][]byte{a, b, c, a}, s)
}
