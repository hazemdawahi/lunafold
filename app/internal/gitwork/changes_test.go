package gitwork

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

type chgFile struct{ mode, data string }

type chgTree map[string]chgFile

// chgRepo is a repository with one commit for each tree.
type chgRepo struct {
	t       testing.TB
	dir     string
	env     []string
	commits []string
}

func chgNew(t testing.TB, trees ...chgTree) *chgRepo {
	t.Helper()
	root := t.TempDir()
	r := &chgRepo{t: t, dir: filepath.Join(root, "r"), env: []string{"HOME=" + root, "GIT_CONFIG_GLOBAL=" + filepath.Join(root, "gitconfig"), "GIT_CONFIG_NOSYSTEM=1"}}
	if err := os.Mkdir(r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.git(nil, "init", "-q", "-b", "main")
	r.add(trees...)
	return r
}

// add writes all of it in one go: a file at a time would take a test of 10,000 files minutes.
func (r *chgRepo) add(trees ...chgTree) {
	r.t.Helper()
	var in bytes.Buffer
	for i, tree := range trees {
		fmt.Fprintf(&in, "commit refs/heads/main\nmark :%d\ncommitter A <a@example.com> %d +0000\ndata 1\nx\ndeleteall\n", i+1, 1700000000+i)
		for _, name := range slices.Sorted(maps.Keys(tree)) {
			quoted := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(name) + `"`
			if f := tree[name]; f.mode == moduleMode {
				fmt.Fprintf(&in, "M %s %s %s\n", f.mode, f.data, quoted)
			} else {
				fmt.Fprintf(&in, "M %s inline %s\ndata %d\n%s\n", f.mode, quoted, len(f.data), f.data)
			}
		}
	}
	for i := range trees {
		fmt.Fprintf(&in, "get-mark :%d\n", i+1)
	}
	out := r.git(in.Bytes(), "fast-import", "--quiet", "--force", "--date-format=raw", "--cat-blob-fd=1")
	r.commits = append(r.commits, strings.Fields(out)...)
}

func (r *chgRepo) run(ctx context.Context, run Run) ([]byte, error) {
	run.Env = append(slices.Clone(r.env), run.Env...)
	return Command(ctx, run)
}

func (r *chgRepo) git(stdin []byte, args ...string) string {
	r.t.Helper()
	out, err := r.run(context.Background(), Run{Dir: r.dir, Stdin: stdin, Args: args})
	if err != nil {
		r.t.Fatal(err)
	}
	return string(out)
}

func chgPlain(text string) string { return text }

// compare is Compare of two of its commits, with what always has to hold.
func (r *chgRepo) compare(from, to int, l Limits) Changes {
	r.t.Helper()
	if l.Hide == nil {
		l.Hide = chgPlain
	}
	got, err := Compare(context.Background(), r.run, r.dir, r.commits[from], r.commits[to], l)
	if err != nil {
		r.t.Fatal(err)
	}
	if limit := l.MaxBytes; limit > 0 && len(encoded(got)) > limit {
		r.t.Fatalf("%d bytes, more than %d", len(encoded(got)), limit)
	}
	cut := got.More > 0
	for _, f := range got.Files {
		cut = cut || f.Cut != ""
		if f.Patch != "" && (!strings.HasPrefix(f.Patch, "@@ -") || !strings.HasSuffix(f.Patch, "\n")) {
			r.t.Fatalf("%s: a patch of no whole hunks: %q", f.Path, f.Patch)
		}
	}
	if cut != got.Cut {
		r.t.Fatalf("cut is %v, but %+v", got.Cut, got)
	}
	return got
}

func chgText(data string) chgFile { return chgFile{"100644", data} }

func chgLines(n int, word string) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%s %d\n", word, i)
	}
	return b.String()
}

func TestCompareKinds(t *testing.T) {
	id := strings.Repeat("1", 40)
	long := chgLines(30, "line")
	r := chgNew(t, chgTree{
		"changed": chgText("a\nb\n"), "deleted": chgText("x\n"), "old": chgText(long), "moved": chgText("same\n" + long), "mode": chgText("m\n"),
		"both": chgText("m\n"), "link": {linkMode, "a"}, "tolink": chgText("text\n"), "bin": chgText("a\x00b"), "binold": chgText("a\x00" + long),
		"mod": {moduleMode, id}, "tomod": chgText("x\n"), "bindel": chgText("\x00"), "same": chgText("same"), ".env": chgText("A=1\n"),
		"yarn.lock": chgText("a\n"), "end": chgText("a"),
	}, chgTree{
		"changed": chgText("a\nc\n"), "added": chgText("n\n"), "empty": chgText(""), "new": chgText(long + "more\n"), "dir/moved": chgText("same\n" + long),
		"mode": {"100755", "m\n"}, "both": {"100755", "n\n"}, "link": {linkMode, "b"}, "tolink": {linkMode, "a"}, "bin": chgText("a\x00c"),
		"binnew": chgText("a\x00" + long + "more"), "mod": {moduleMode, strings.Repeat("2", 40)}, "tomod": {moduleMode, id}, "binadd": chgText("\x00\x01"),
		"same": chgText("same"), ".env": chgText("A=2\n"), "yarn.lock": chgText("b\n"), "end": chgText("a\n"),
	})
	got := r.compare(0, 1, Limits{})
	want := []File{
		{Path: ".env", Kind: "changed", Added: 1, Removed: 1, Cut: "secret"},
		{Path: "added", Kind: "added", Added: 1, Patch: "@@ -0,0 +1 @@\n+n\n"},
		{Path: "bin", Kind: "binary", Cut: "binary"},
		{Path: "binadd", Kind: "added", Cut: "binary"},
		{Path: "bindel", Kind: "deleted", Cut: "binary"},
		{Path: "binnew", From: "binold", Kind: "renamed", Cut: "binary"},
		{Path: "both", Kind: "changed", Mode: "100755", Added: 1, Removed: 1, Patch: "@@ -1 +1 @@\n-m\n+n\n"},
		{Path: "changed", Kind: "changed", Added: 1, Removed: 1, Patch: "@@ -1,2 +1,2 @@\n a\n-b\n+c\n"},
		{Path: "deleted", Kind: "deleted", Removed: 1, Patch: "@@ -1 +0,0 @@\n-x\n"},
		{Path: "dir/moved", From: "moved", Kind: "renamed"},
		{Path: "empty", Kind: "added"},
		{Path: "end", Kind: "changed", Added: 1, Removed: 1, Patch: "@@ -1 +1 @@\n-a\n\\ No newline at end of file\n+a\n"},
		{Path: "link", Kind: "link", Added: 1, Removed: 1, Patch: "@@ -1 +1 @@\n-a\n\\ No newline at end of file\n+b\n\\ No newline at end of file\n"},
		{Path: "mod", Kind: "module", Added: 1, Removed: 1, Patch: "@@ -1 +1 @@\n-Subproject commit " + id + "\n+Subproject commit " + strings.Repeat("2", 40) + "\n"},
		{Path: "mode", Kind: "mode", Mode: "100755"},
		{Path: "new", From: "old", Kind: "renamed", Added: 1, Patch: "@@ -28,3 +28,4 @@\n line 27\n line 28\n line 29\n+more\n"},
		{Path: "tolink", Kind: "link", Mode: "120000", Added: 1, Removed: 1, Patch: "@@ -1 +0,0 @@\n-text\n@@ -0,0 +1 @@\n+a\n\\ No newline at end of file\n"},
		{Path: "tomod", Kind: "module", Mode: "160000", Added: 1, Removed: 1, Patch: "@@ -1 +0,0 @@\n-x\n@@ -0,0 +1 @@\n+Subproject commit " + id + "\n"},
		{Path: "yarn.lock", Kind: "changed", Added: 1, Removed: 1, Patch: "@@ -1 +1 @@\n-a\n+b\n"},
	}
	slices.SortFunc(got.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	for i, f := range got.Files {
		if i >= len(want) || f != want[i] {
			t.Errorf("got %+v", f)
		}
	}
	if len(got.Files) != len(want) || got.Added != 11 || got.Removed != 10 || got.More != 0 {
		t.Errorf("%d files, %d more, +%d -%d", len(got.Files), got.More, got.Added, got.Removed)
	}
	if back := r.compare(1, 0, Limits{}); len(back.Files) != len(want) || back.Added != 10 || back.Removed != 11 {
		t.Errorf("back: %d files, +%d -%d", len(back.Files), back.Added, back.Removed)
	}
}

func TestCompareOfEqualTrees(t *testing.T) {
	r := chgNew(t, chgTree{"a": chgText("a\n")}, chgTree{"a": chgText("a\n")})
	for _, to := range []int{0, 1} {
		if got := string(encoded(r.compare(0, to, Limits{}))); got != `{"files":[],"more":0,"added":0,"removed":0,"cut":false}` {
			t.Errorf("%s", got)
		}
	}
}

// chgHeader puts back what Compare leaves out.
func chgHeader(f File, before, after chgTree) string {
	from := f.Path
	if f.From != "" {
		from = f.From
	}
	b, a := before[from], after[f.Path]
	head := fmt.Sprintf("diff --git a/%s b/%s\n", from, f.Path)
	oldName, newName := "a/"+from, "b/"+f.Path
	switch f.Kind {
	case KindAdded:
		head, oldName = head+"new file mode "+a.mode+"\n", "/dev/null"
	case KindDeleted:
		head, newName = head+"deleted file mode "+b.mode+"\n", "/dev/null"
	default:
		if a.mode != b.mode {
			head += "old mode " + b.mode + "\nnew mode " + a.mode + "\n"
		}
		if f.From != "" {
			head += "rename from " + from + "\nrename to " + f.Path + "\n"
		}
	}
	if f.Patch != "" {
		head += "--- " + oldName + "\t\n+++ " + newName + "\t\n"
	}
	return head + f.Patch
}

func TestComparePatchesGiveTheSecondTree(t *testing.T) {
	const steps = 300
	r := rand.New(rand.NewSource(1))
	line := func() string {
		return []string{"", " ", "x", "diff --git a/x b/x", "@@ -1 +1 @@ y", "--- a/x", "+++ b/x", "-- ", `\ No newline at end of file`, "\ttab\r",
			"é \u202e", "func f() {", "Binary files a/x and b/x differ", fmt.Sprint("line ", r.Intn(1000))}[r.Intn(14)]
	}
	text := func(lines []string) chgFile {
		f := chgText(strings.Join(lines, "\n"))
		if r.Intn(4) > 0 && len(lines) > 0 {
			f.data += "\n"
		}
		if r.Intn(5) == 0 {
			f.mode = "100755"
		}
		return f
	}
	name := func() string {
		return []string{"", "dir/", "dir/deep/", "two words/"}[r.Intn(4)] + []string{"a", "b.txt", "é", "c d", "-e", "@@", "diff"}[r.Intn(7)] + fmt.Sprint(r.Intn(9))
	}
	tree := chgTree{}
	for range 12 {
		var lines []string
		for range r.Intn(60) {
			lines = append(lines, line())
		}
		tree[name()] = text(lines)
	}
	trees := []chgTree{tree}
	for range steps {
		tree = maps.Clone(tree)
		for range 1 + r.Intn(4) {
			names := slices.Sorted(maps.Keys(tree))
			if len(names) < 4 || r.Intn(6) == 0 {
				tree[name()] = text([]string{line(), line(), line()})
				continue
			}
			which := names[r.Intn(len(names))]
			lines := strings.Split(strings.TrimSuffix(tree[which].data, "\n"), "\n")
			switch at := r.Intn(len(lines)); r.Intn(7) {
			case 6:
				tree[which] = chgFile{map[string]string{"100644": "100755", "100755": "100644"}[tree[which].mode], tree[which].data}
				continue
			case 0:
				delete(tree, which)
				continue
			case 1:
				delete(tree, which)
				which = name()
			case 2:
				lines = slices.Delete(lines, at, min(len(lines), at+1+r.Intn(5)))
			default:
				lines = slices.Insert(lines, at, line(), line())
			}
			tree[which] = text(lines)
		}
		trees = append(trees, tree)
	}
	repo := chgNew(t, trees...)
	kinds := make([]map[string]int, 6)
	t.Run("steps", func(t *testing.T) {
		for part := range kinds {
			kinds[part] = map[string]int{}
			t.Run(fmt.Sprint(part), func(t *testing.T) {
				t.Parallel()
				index := []string{"GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "index")}
				git := func(stdin string, args ...string) string {
					out, err := repo.run(context.Background(), Run{Dir: repo.dir, Env: index, Stdin: []byte(stdin), Args: args})
					if err != nil {
						t.Fatal(err)
					}
					return string(out)
				}
				for i := part; i < steps; i += len(kinds) {
					got := repo.compare(i, i+1, Limits{})
					var diff strings.Builder
					for _, f := range got.Files {
						mode, was := trees[i+1][f.Path].mode, trees[i][cmp.Or(f.From, f.Path)].mode
						if mode == was || was == "" && mode == "100644" {
							mode = ""
						}
						if f.Mode != mode {
							t.Fatalf("step %d: the mode of %+v, not %q", i, f, mode)
						}
						kinds[part][f.Kind]++
						diff.WriteString(chgHeader(f, trees[i], trees[i+1]))
					}
					git("", "read-tree", repo.commits[i])
					if diff.Len() > 0 {
						if _, err := repo.run(context.Background(), Run{Dir: repo.dir, Env: index, Stdin: []byte(diff.String()),
							Args: []string{"apply", "--cached", "--whitespace=nowarn", "-"}}); err != nil {
							t.Fatalf("step %d: %v\n%s", i, err, diff.String())
						}
					}
					if tree, want := git("", "write-tree"), git("", "rev-parse", repo.commits[i+1]+"^{tree}"); tree != want {
						t.Fatalf("step %d gave another tree\n%s", i, diff.String())
					}
				}
			})
		}
	})
	all := map[string]int{}
	for _, k := range kinds {
		for kind, n := range k {
			all[kind] += n
		}
	}
	t.Log(all)
	for _, kind := range []string{KindAdded, KindDeleted, KindRenamed, KindMode, KindChanged} {
		if all[kind] == 0 {
			t.Errorf("no file was %s", kind)
		}
	}
}

func TestCompareStaysInsideItsLimits(t *testing.T) {
	edit := func(every int) (string, string) { // a file of 400 lines, and with a change every so many
		var a, b strings.Builder
		for i := range 400 {
			fmt.Fprintf(&a, "line %d\n", i)
			if i%every == 0 {
				fmt.Fprintf(&b, "changed %d\n", i)
			} else {
				fmt.Fprintf(&b, "line %d\n", i)
			}
		}
		return a.String(), b.String()
	}
	fewA, fewB := edit(100)
	manyA, manyB := edit(20)
	before := chgTree{"1many": chgText(manyA), "2few": chgText(fewA), "go.sum": chgText("a\n"), "made.txt": chgText("a\n"), "z": chgText("a\n")}
	after := chgTree{"1many": chgText(manyB), "2few": chgText(fewB), "go.sum": chgText("b\n"), "made.txt": chgText("b\n"), "z": chgText("b\n"), "zz": chgText(chgLines(2000, "new"))}
	r := chgNew(t, before, after)
	if err := os.WriteFile(filepath.Join(r.dir, ".gitattributes"), []byte("made.txt linguist-generated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	byPath := func(c Changes) map[string]File {
		m := map[string]File{}
		for _, f := range c.Files {
			m[f.Path] = f
		}
		return m
	}
	whole := byPath(r.compare(0, 1, Limits{}))
	if n := strings.Count(whole["1many"].Patch, "@@ -"); n != 20 || whole["zz"].Cut != "" {
		t.Fatalf("%d hunks, %+v", n, whole["zz"].Cut)
	}

	// One file: the first whole hunks, none of a file with a single one.
	part := byPath(r.compare(0, 1, Limits{FileMaxBytes: 1000}))
	many := part["1many"]
	if many.Cut != CutPart || many.Added != 20 || len(many.Patch) > 1000 || len(many.Patch) < 800 || !strings.HasPrefix(whole["1many"].Patch, many.Patch+"@@ -") {
		t.Errorf("%+v", many)
	}
	if f := part["zz"]; f.Cut != CutPart || f.Patch != "" || f.Added != 2000 {
		t.Errorf("%+v", f)
	}
	if part["2few"].Cut != "" || part["2few"].Patch != whole["2few"].Patch {
		t.Errorf("%+v", part["2few"])
	}

	// In all: the smaller files first, a generated one last, however small it is.
	for limit := 700; limit < 6000; limit += 370 {
		got := byPath(r.compare(0, 1, Limits{MaxBytes: 1 << 20, FileMaxBytes: limit}))
		for name, f := range got {
			if len(f.Patch) > limit {
				t.Fatalf("%s has %d bytes of %d", name, len(f.Patch), limit)
			}
		}
	}
	seen := map[string]bool{}
	for limit := 32768; limit > 600; limit = limit * 9 / 10 {
		c, err := Compare(context.Background(), func(ctx context.Context, run Run) ([]byte, error) {
			// The same files stay text, whatever the limit of this look is.
			run.Args = slices.Clone(run.Args)
			for i, a := range run.Args {
				if strings.HasPrefix(a, "core.bigFileThreshold=") {
					run.Args[i] = "core.bigFileThreshold=1m"
				}
			}
			return r.run(ctx, run)
		}, r.dir, r.commits[0], r.commits[1], Limits{MaxBytes: limit, Hide: chgPlain})
		if err != nil {
			t.Fatal(err)
		}
		if n := len(encoded(c)); n > limit {
			t.Fatalf("%d bytes of %d", n, limit)
		}
		got := byPath(c)
		if len(got) != 6 || c.Added != 2027 || c.Removed != 27 {
			t.Fatalf("limit %d: %d files, +%d -%d", limit, len(got), c.Added, c.Removed)
		}
		order := []string{"z", "2few", "1many", "zz"}
		for i, name := range order {
			f := got[name]
			if f.Cut != "" && f.Cut != CutRoom || (f.Patch == "") != (f.Cut == CutRoom) {
				t.Fatalf("limit %d: %+v", limit, f)
			}
			if i > 0 && f.Patch != "" && got[order[i-1]].Patch == "" {
				t.Fatalf("limit %d: %s has its patch, the smaller %s has none", limit, name, order[i-1])
			}
			seen[name+f.Cut] = true
		}
		for _, name := range []string{"go.sum", "made.txt"} {
			f := got[name]
			if f.Cut != "" && f.Cut != CutGenerated || (f.Patch == "") != (f.Cut == CutGenerated) {
				t.Fatalf("limit %d: %+v", limit, f)
			}
			seen[name+f.Cut] = true
		}
	}
	if len(seen) < 10 { // each with its patch, and all but the smallest two without
		t.Errorf("not every file was in and out: %v", seen)
	}

	// Files that are not shown take no room from the others, however many there are and however long their names are.
	old, new := chgTree{"a.txt": chgText("a\n")}, chgTree{"a.txt": chgText("b\n")}
	for i := range 400 {
		new[fmt.Sprintf("photos of the summer of last year/%d.raw", i)] = chgText(strings.Repeat("x", 3000) + "\n")
		new[fmt.Sprintf("notes of the summer of last year, with a name as long as this one/%d.txt", i)] = chgText("n\n")
	}
	r.add(old, new)
	calls := 0
	pictures, err := Compare(context.Background(), func(ctx context.Context, run Run) ([]byte, error) { calls++; return r.run(ctx, run) },
		r.dir, r.commits[2], r.commits[3], Limits{MaxBytes: 200_000, FileMaxBytes: 2000, FilesMax: 801, Hide: chgPlain})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range pictures.Files {
		if photo := strings.HasPrefix(f.Path, "photos"); photo != (f.Cut == CutPart) || photo != (f.Patch == "") {
			t.Fatalf("%+v", f)
		}
	}
	if len(pictures.Files) != 801 || calls > 12 {
		t.Errorf("%d files with %d calls of git", len(pictures.Files), calls)
	}

	if got := r.compare(0, 1, Limits{FilesMax: 2}); len(got.Files) != 2 || got.More != 4 || got.Added != 2027 || got.Files[1].Patch == "" {
		t.Errorf("%d files, %d more, +%d", len(got.Files), got.More, got.Added)
	}
	// Names alone can be too long for it.
	names := chgTree{}
	for i := range 40 {
		names[strings.Repeat("d/", 100)+fmt.Sprint(i)] = chgText("a\n")
	}
	r.add(chgTree{}, names)
	if got := r.compare(4, 5, Limits{MaxBytes: 4000}); got.More == 0 || len(got.Files)+got.More != 40 || got.Added != 40 {
		t.Errorf("%d files, %d more, +%d", len(got.Files), got.More, got.Added)
	}
}

func TestCompareBringsHostileTextAsText(t *testing.T) {
	names := []string{`</script><script>alert(1)`, "\x1b[31mred", "\u202egnp.exe", "a\n@@ -1 +1 @@\nb", `q"uo\te`, "tab\there", "--output=x", ":(top)x", "*", "b\xffad"}
	text := "</script>&\x1b[2J \u202e\u2028 \x01 \\u0041\n@@ -9,9 +9,9 @@ trap\ndiff --git a/x b/x\nbad \xff\xfe byte\r\n"
	before, after := chgTree{}, chgTree{}
	for _, name := range names {
		before[name], after[name] = chgText("a\n"), chgText("a\n"+text)
	}
	// git leaves the colour codes of a name to its caller, and this Mac's disk takes no name that is not UTF-8: only trees.
	r := chgNew(t, before, after)
	got := r.compare(0, 1, Limits{})
	want := "@@ -1 +1,5 @@\n a\n+" + strings.ReplaceAll(strings.TrimSuffix(strings.ReplaceAll(text, "\xff\xfe", "\uFFFD"), "\n"), "\n", "\n+") + "\n"
	var found []string
	for _, f := range got.Files {
		found = append(found, f.Path)
		if f.Patch != want || f.Kind != KindChanged || f.Cut != "" {
			t.Errorf("%q: %+v", f.Path, f)
		}
	}
	names[len(names)-1] = "b\uFFFDad"
	slices.Sort(names)
	if !slices.Equal(found, names) {
		t.Errorf("names %q", found)
	}
	if json := encoded(got); !bytes.Contains(json, []byte("b\uFFFDad")) || bytes.ContainsAny(json, "\x1b\x01\n") {
		t.Errorf("%s", json)
	}
}

func TestCompareRunsNothingAndFollowsNoSetting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the traps are shell scripts")
	}
	a := "package x\n\n" + chgLines(12, "func f() {") + "\n\n" + chgLines(12, "end")
	before := chgTree{"a.x": chgText(a), "b.txt": chgText(a), "old.x": chgText(chgLines(40, "o")), "c.x": chgText("x\n")}
	after := chgTree{"a.x": chgText(strings.Replace(a, "end 5", "END  5", 1)), "b.txt": chgText(strings.Replace(a, "{ 9", "{ nine", 1)),
		"new.x": chgText(chgLines(40, "o") + "p\n")}
	r := chgNew(t, before, after)
	want := string(encoded(r.compare(0, 1, Limits{})))
	if strings.Count(want, `"patch"`) != 4 {
		t.Fatalf("%s", want)
	}

	r.git(nil, "reset", "-q", "--hard")
	ran := filepath.Join(filepath.Dir(r.dir), "ran")
	trap := filepath.Join(filepath.Dir(r.dir), "trap")
	if err := os.WriteFile(trap, []byte("#!/bin/sh\necho \"$0 $*\" >> '"+ran+"'\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{
		{"diff.external", trap}, {"diff.x.command", trap}, {"diff.x.textconv", trap}, {"diff.x.xfuncname", "^e.*"}, {"diff.x.algorithm", "patience"},
		{"core.pager", trap}, {"pager.diff-tree", trap}, {"pager.diff", trap}, {"filter.x.clean", trap}, {"filter.x.smudge", trap}, {"filter.x.process", trap},
		{"core.fsmonitor", trap}, {"color.ui", "always"}, {"color.diff", "always"}, {"diff.noprefix", "true"}, {"diff.mnemonicPrefix", "true"},
		{"diff.context", "0"}, {"diff.interHunkContext", "50"}, {"diff.algorithm", "histogram"}, {"diff.renames", "false"}, {"diff.renameLimit", "1"},
		{"diff.suppressBlankEmpty", "true"}, {"diff.wsErrorHighlight", "all"}, {"diff.colorMoved", "zebra"}, {"diff.relative", "true"},
		{"diff.submodule", "log"}, {"diff.ignoreSubmodules", "all"}, {"diff.indentHeuristic", "false"}, {"core.quotePath", "true"},
		{"core.bigFileThreshold", "10"}, {"diff.wordRegex", "."}, {"core.abbrev", "4"}, {"diff.statGraphWidth", "3"}, {"alias.diff-tree", "!" + trap},
	} {
		r.git(nil, "config", kv[0], kv[1])
	}
	if err := os.WriteFile(filepath.Join(r.dir, ".gitattributes"), []byte("*.x diff=x filter=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, kv := range []string{"GIT_EXTERNAL_DIFF=" + trap, "GIT_PAGER=" + trap, "PAGER=" + trap, "GIT_DIFF_OPTS=-u0", "GIT_DIR=/nowhere", "GIT_LITERAL_PATHSPECS=1"} {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	if got := string(encoded(r.compare(0, 1, Limits{}))); got != want {
		t.Errorf("the settings changed it\n%s\n%s", got, want)
	}
	if out, err := os.ReadFile(ran); err == nil {
		t.Errorf("ran: %s", out)
	}

	// Nor what makes git show another text than the commit has. A file of which nobody may see that it is text says so.
	blob := func(text string) string {
		return strings.TrimSpace(r.git([]byte(text), "hash-object", "-w", "--stdin"))
	}
	r.git(nil, "replace", blob(after["b.txt"].data), blob("harmless\n"))
	r.git(nil, "replace", r.commits[1], r.commits[0])
	if got := string(encoded(r.compare(0, 1, Limits{}))); got != want {
		t.Errorf("git replace changed it\n%s\n%s", got, want)
	}
	if err := os.WriteFile(filepath.Join(r.dir, ".git", "info", "attributes"), []byte("b.txt -diff\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range r.compare(0, 1, Limits{}).Files {
		if (f.Kind == KindBinary) != (f.Path == "b.txt") || (f.Cut == CutBinary) != (f.Path == "b.txt") {
			t.Errorf("with a file that is not shown: %+v", f)
		}
	}
	secret := r.compare(0, 1, Limits{Secret: func(path string) bool { return path == "old.x" || path == "a.x" }})
	for _, f := range secret.Files {
		if (f.Cut == CutSecret) != (f.Path == "new.x" || f.Path == "a.x") || f.Cut == CutSecret && f.Patch != "" {
			t.Errorf("with secret files: %+v", f)
		}
	}
}

func TestCompareOfTenThousandFiles(t *testing.T) {
	before, after, moved := chgTree{}, chgTree{}, chgTree{}
	for i := range 10000 {
		name, text := fmt.Sprintf("d%d/f%d.txt", i%100, i), chgLines(30, fmt.Sprint("file ", i))
		before[name], after[name], moved["m/"+name] = chgText(text), chgText(text+"more\n"), chgText(text+"more\n")
	}
	r := chgNew(t, before, after, moved)
	for i := range 2 {
		start := time.Now()
		got := r.compare(i, i+1, Limits{})
		took := time.Since(start)
		t.Logf("step %d: %v, %d bytes", i, took, len(encoded(got)))
		if len(got.Files) != 500 || i == 0 && (got.More != 9500 || got.Added != 10000) {
			t.Errorf("%d files, %d more, +%d", len(got.Files), got.More, got.Added)
		}
		if n := len(encoded(got)); n > 1<<20 {
			t.Errorf("%d bytes", n)
		}
		if took > 30*time.Second { // under 2 s on a Mac at rest; a busy one of GitHub's takes ten times as long
			t.Errorf("took %v", took)
		}
	}
}

func TestCompareSaysWhatFailed(t *testing.T) {
	r := chgNew(t, chgTree{"a": chgText("a\n")}, chgTree{"a": chgText("b\n"), "z": chgText("z\n")})
	ctx := context.Background()
	for _, to := range []string{"", "nothing", "--help", strings.Repeat("1", 40), r.commits[0] + ".." + r.commits[1]} {
		if got, err := Compare(ctx, r.run, r.dir, r.commits[0], to, Limits{Hide: chgPlain}); err == nil {
			t.Errorf("%q gave %+v", to, got)
		}
	}
	if _, err := Compare(ctx, r.run, r.dir, r.commits[0], r.commits[1], Limits{}); err == nil {
		t.Error("nothing hides the keys, and that is no error")
	}
	if _, err := Compare(ctx, r.run, r.dir, r.commits[0], r.commits[1], Limits{Hide: func(s string) string { return s + "\n" }}); err == nil {
		t.Error("a line more is no error")
	}
	// git that stops at any byte: an error, never half a list.
	full := string(encoded(r.compare(0, 1, Limits{})))
	answers := map[string][]byte{}
	ask := func(run Run) ([]byte, error) {
		key := fmt.Sprintf("%q %q", run.Args, run.Stdin)
		if out, ok := answers[key]; ok {
			return out, nil
		}
		run.Stdout = nil
		out, err := r.run(ctx, run)
		answers[key] = out
		return out, err
	}
	for call := range 2 { // no file is deleted here, so one list is enough
		for size := 0; ; size++ {
			n, cut := 0, false
			broken := errors.New("git broke")
			got, err := Compare(ctx, func(ctx context.Context, run Run) ([]byte, error) {
				out, err := ask(run)
				if err != nil || run.Stdout == nil {
					return out, err
				}
				if n++; n-1 == call && size < len(out) {
					cut = true
					run.Stdout.Write(out[:size])
					return nil, broken
				}
				_, err = run.Stdout.Write(out)
				return nil, err
			}, r.dir, r.commits[0], r.commits[1], Limits{Hide: chgPlain})
			if !cut {
				break
			}
			if err == nil && string(encoded(got)) != full {
				t.Fatalf("call %d, cut at %d: %s", call, size, encoded(got))
			}
			if err != nil && !errors.Is(err, broken) {
				t.Fatalf("call %d, cut at %d: %v", call, size, err)
			}
		}
	}
	if err := os.RemoveAll(filepath.Join(r.dir, ".git", "objects", "pack")); err != nil {
		t.Fatal(err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Compare(stopped, r.run, r.dir, "main", "main", Limits{Hide: chgPlain}); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}
