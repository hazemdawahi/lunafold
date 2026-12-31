package sync

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func asSpelled(p string) string { return p }

func (d *dataSpace) indexOf(repo string) []byte {
	d.t.Helper()
	b, err := os.ReadFile(d.path(repo + "/.git/index"))
	if err != nil {
		d.t.Fatal(err)
	}
	return b
}

// GitTracksIn is for a list that must not call a folder ignored in doubt: a file that is no index counts as one that tracks
// something, and none as one that tracks nothing yet.
func TestGitTracksIn(t *testing.T) {
	d := newDataSpace(t)
	d.git("p", "init")
	d.git("p", "commit", "--allow-empty", "-m", "one")
	d.git("p", "init", "Libs/ui")
	d.git("p/Libs/ui", "commit", "--allow-empty", "-m", "one")
	d.write("p/web/a.ts", "x")
	index := d.path("p/.git/index")
	check := func(when string, tracks bool, unclear ...string) {
		t.Helper()
		if got, dirs := GitTracksIn(index, d.path("p"), "node_modules"); got != tracks || !slices.Equal(dirs, unclear) {
			t.Errorf("%s: %v, %q", when, got, dirs)
		}
	}
	d.git("p", "-c", "advice.addEmbeddedRepo=false", "add", ".")
	check("a submodule", false, "libs/ui/")
	d.write("p/.gitignore", "x\n")
	d.write("p/Web2/.gitignore", "!x\n")
	d.git("p", "add", ".gitignore", "Web2/.gitignore")
	d.git("p", "update-index", "--skip-worktree", ".gitignore", "Web2/.gitignore")
	check("two .gitignore files that the disk has too", false, "libs/ui/")
	for _, p := range []string{"p/.gitignore", "p/Web2/.gitignore"} {
		if err := os.Remove(d.path(p)); err != nil {
			t.Fatal(err)
		}
	}
	check("the same without the disk", false, "", "web2/", "libs/ui/")
	d.git("p", "update-index", "--no-skip-worktree", ".gitignore", "Web2/.gitignore")
	d.git("p", "rm", "-q", "--cached", ".gitignore", "Web2/.gitignore")
	d.write("p/bb/node_modules/x/a.js", "x")
	d.git("p", "add", ".")
	d.git("p", "commit", "-m", "two")
	d.git("p", "sparse-checkout", "set", "--cone", "--sparse-index", "web")
	check("a sparse index", false, "libs/ui/", "bb/")
	d.git("p", "sparse-checkout", "disable")
	d.git("p", "rm", "-r", "-f", "bb")
	d.write("p/web/node_modules/x/a.js", "x")
	d.git("p", "add", ".")
	check("a file in a node_modules", true, "libs/ui/")
	good := d.indexOf("p")
	d.write("p/.git/index", string(good[:len(good)-1]))
	check("an index cut short", true)
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	check("no index", false)
	index = ""
	check("an index that only the agent finds", true)
}

// Every form that git writes gives the same names (https://git-scm.com/docs/index-format), and each of these runs shows that
// git wrote the form it is about.
func TestGitIndexForms(t *testing.T) {
	long := strings.Repeat("a", 200)
	files := []string{"a", "a.b", "a/b", "bb/c d", "e\u00e9", long + "/" + long + "/x"}
	for _, c := range []struct {
		name    string
		init    string
		commit  bool
		cmds    [][]string
		version uint32
		has     string // an extension
		sparse  []string
		noSum   bool
	}{
		{name: "version 2", init: "sha1", cmds: [][]string{{"update-index", "--index-version", "2"}}, version: 2},
		{name: "version 3", init: "sha1", cmds: [][]string{{"add", "-N", "later"}, {"update-index", "--skip-worktree", "a"}}, version: 3},
		{name: "version 4", init: "sha1", cmds: [][]string{{"update-index", "--index-version", "4"}}, version: 4},
		{name: "sha256", init: "sha256", version: 2},
		{name: "sha256, version 4", init: "sha256", cmds: [][]string{{"update-index", "--index-version", "4"}}, version: 4},
		{name: "a tree extension", init: "sha1", commit: true, version: 2, has: "TREE"},
		{name: "an untracked cache", init: "sha1", cmds: [][]string{{"update-index", "--force-untracked-cache"}}, version: 2, has: "UNTR"},
		{name: "no checksum", init: "sha1", cmds: [][]string{{"-c", "index.skipHash=true", "update-index", "--force-write-index"}}, version: 2, noSum: true},
		{name: "sha256, no checksum", init: "sha256", cmds: [][]string{{"-c", "index.skipHash=true", "update-index", "--force-write-index"}}, version: 2, noSum: true},
		{name: "a sparse index", init: "sha1", commit: true, cmds: [][]string{{"sparse-checkout", "set", "--cone", "--sparse-index", "a"}}, version: 3, has: "sdir",
			sparse: []string{long + "/", "bb/"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDataSpace(t)
			d.git("p", "init", "--object-format="+c.init)
			want := map[string]struct{}{}
			for _, f := range files {
				if f == "a/b" && c.has != "sdir" || f == "a" && c.has == "sdir" {
					continue // one of the two: a file and a folder cannot share a name
				}
				d.write("p/"+f, "x")
				want[f] = struct{}{}
			}
			d.git("p", "add", ".")
			if c.commit {
				d.git("p", "commit", "-m", "one")
			}
			if c.version == 3 && c.has == "" {
				d.write("p/later", "x")
				want["later"] = struct{}{}
			}
			for _, args := range c.cmds {
				d.git("p", args...)
			}
			b := d.indexOf("p")
			if v := binary.BigEndian.Uint32(b[4:]); v != c.version || !bytes.Contains(b, []byte(c.has)) {
				t.Fatalf("git wrote version %d, want %d with %q", v, c.version, c.has)
			}
			if got := bytes.Equal(b[len(b)-20:], make([]byte, 20)); got != c.noSum {
				t.Fatalf("without a checksum: %v", got)
			}
			x := parseGitIndex(b, asSpelled)
			if x == nil {
				t.Fatal("not read")
			}
			for _, dir := range c.sparse {
				maps.DeleteFunc(want, func(f string, _ struct{}) bool { return strings.HasPrefix(f, dir) })
			}
			slices.Sort(x.sparse)
			if !maps.Equal(x.files, want) || !slices.Equal(x.sparse, slices.Sorted(slices.Values(c.sparse))) {
				t.Errorf("%v and %v, want %v and %v", slices.Sorted(maps.Keys(x.files)), x.sparse, slices.Sorted(maps.Keys(want)), c.sparse)
			}
			for _, dir := range c.sparse {
				if !x.tracks(dir + "any/thing") {
					t.Errorf("nothing tracked below %s", dir)
				}
			}
			if x.tracks("a.b.c") || x.tracks("bb") {
				t.Error("tracks what it does not name")
			}
		})
	}
}

// An index that does not add up says nothing: no cut and no changed byte gives a list, and neither do entries that are kept
// elsewhere or a form this reader does not know.
// Git says in its index whether something in it is in no commit yet, also after a git status wrote it anew. One that cannot be
// read counts as if there were.
func TestGitIndexStaged(t *testing.T) {
	for _, version := range []string{"2", "4"} {
		d := newDataSpace(t)
		d.write("p/a.txt", "a")
		d.write("p/dir/b.txt", "b")
		d.git("p", "init")
		d.git("p", "config", "index.version", version)
		var index []byte
		for _, step := range []struct {
			args   []string
			staged bool
		}{
			{[]string{"add", "."}, true},
			{[]string{"commit", "-m", "one"}, false},
			{[]string{"update-index", "--force-write-index"}, false},
			{[]string{"rm", "--cached", "a.txt"}, true},
			{[]string{"update-index", "--force-write-index"}, true},
			{[]string{"commit", "-m", "two"}, false},
			{[]string{"checkout", "-f", "-b", "other", "HEAD~1"}, false},
			{[]string{"rm", "dir/b.txt"}, true},
			{[]string{"reset", "--hard"}, false},
		} {
			d.git("p", step.args...)
			if index = d.indexOf("p"); indexStaged(index) != step.staged {
				t.Errorf("version %s, after git %v: something is staged: %v", version, step.args, !step.staged)
			}
		}
		tree := bytes.Index(index, []byte("TREE"))
		huge := slices.Concat(index[:tree+4], []byte{0xff, 0xff, 0xff, 0xff}, index[tree+8:])
		if indexStaged(huge) {
			t.Errorf("version %s: a size past the end hides the tree", version)
		}
		for n := range tree + 10 {
			if !indexStaged(index[:n]) {
				t.Errorf("version %s: %d of %d bytes say that nothing is staged", version, n, len(index))
			}
		}
	}
	if !indexStaged([]byte("of the PC")) {
		t.Error("what is no index says that nothing is staged")
	}
}

func TestGitIndexUnsure(t *testing.T) {
	d := newDataSpace(t)
	d.git("p", "init")
	for i := range 5 {
		d.write(fmt.Sprintf("p/dir/file%d", i), "x")
	}
	d.git("p", "add", ".")
	good := d.indexOf("p")
	if parseGitIndex(good, asSpelled) == nil {
		t.Fatal("the index itself is not read")
	}
	for n := range len(good) {
		if parseGitIndex(good[:n], asSpelled) != nil {
			t.Fatalf("read after a cut at %d of %d", n, len(good))
		}
		b := bytes.Clone(good)
		b[n] ^= 0x10
		if parseGitIndex(b, asSpelled) != nil {
			t.Fatalf("read with a wrong byte at %d", n)
		}
	}
	// signed is good with a change and a right checksum; zero, with the zeros of index.skipHash.
	signed := func(change func(b []byte) []byte, zero bool) []byte {
		b := change(bytes.Clone(good[:len(good)-sha1.Size]))
		if zero {
			return append(b, make([]byte, sha1.Size)...)
		}
		sum := sha1.Sum(b)
		return append(b, sum[:]...)
	}
	extension := func(name string, size uint32, content string) func([]byte) []byte {
		return func(b []byte) []byte {
			return append(binary.BigEndian.AppendUint32(append(b, name...), size), content...)
		}
	}
	for name, c := range map[string]struct {
		change func([]byte) []byte
		ok     bool
	}{
		"nothing changed":                    {func(b []byte) []byte { return b }, true},
		"version 5":                          {func(b []byte) []byte { b[7] = 5; return b }, false},
		"version 1":                          {func(b []byte) []byte { b[7] = 1; return b }, false},
		"another signature":                  {func(b []byte) []byte { b[0] = 'X'; return b }, false},
		"more entries than there are":        {func(b []byte) []byte { b[11]++; return b }, false},
		"fewer entries than there are":       {func(b []byte) []byte { b[11]--; return b }, false},
		"a billion entries":                  {func(b []byte) []byte { b[8] = 0x40; return b }, false},
		"a name of another length":           {func(b []byte) []byte { b[12+61]--; return b }, false},
		"an unknown kind of file":            {func(b []byte) []byte { b[12+24+2] = 0x10; return b }, false},
		"an extended entry in version 2":     {func(b []byte) []byte { b[12+60] |= 0x40; return b }, false},
		"a split index":                      {extension("link", 4, "base"), false},
		"a new extension that is needed":     {extension("abcd", 0, ""), false},
		"a new extension that is not":        {extension("ABCD", 3, "abc"), true},
		"sparse folders are allowed":         {extension("sdir", 0, ""), true},
		"an extension longer than the file":  {extension("ABCD", 9, "abc"), false},
		"an extension without its length":    {func(b []byte) []byte { return append(b, "ABC"...) }, false},
		"zeros after the entries":            {func(b []byte) []byte { return append(b, 0, 0, 0, 0, 0, 0, 0, 0) }, false},
		"a stripped length in a new version": {func(b []byte) []byte { b[7] = 4; return b }, false},
	} {
		for _, zero := range []bool{false, true} {
			if got := parseGitIndex(signed(c.change, zero), asSpelled) != nil; got != c.ok {
				t.Errorf("%s (no checksum: %v): read %v, want %v", name, zero, got, c.ok)
			}
		}
	}
}

// In version 4 a name is the one before it and some letters more. Names that no path can have make the index unsure, before a small
// file of them takes all memory.
func TestGitIndexNamesThatGrow(t *testing.T) {
	index := func(names int) []byte {
		b := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32([]byte("DIRC"), 4), uint32(names))
		for n := range names {
			entry := make([]byte, 60)
			binary.BigEndian.PutUint32(entry[24:], 0o100644)
			entry = binary.BigEndian.AppendUint16(entry, uint16(min(n+1, 0xfff)))
			b = append(append(b, entry...), 0, 'a', 0) // nothing goes, and one letter comes
		}
		return append(b, make([]byte, sha1.Size)...)
	}
	if x := parseGitIndex(index(contract.PathMaxBytes), asSpelled); x == nil || !x.tracks(strings.Repeat("a", contract.PathMaxBytes)) {
		t.Error("the longest path is not read")
	}
	if parseGitIndex(index(contract.PathMaxBytes+1), asSpelled) != nil {
		t.Error("a name that is no path is read")
	}
}

// On a disk that folds names a file is git's under any spelling the disk opens it by.
func TestGitIndexFolded(t *testing.T) {
	d := newDataSpace(t)
	d.git("p", "init")
	d.write("p/Data/Caf\u00e9.bin", "x")
	d.git("p", "add", ".")
	tree, err := OpenDataTree(d.o)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	x := parseGitIndex(d.indexOf("p"), tree.Key)
	other := "dATA/CAFE\u0301.BIN"
	if runtime.GOOS == "windows" {
		other = "dATA/CAF\u00c9.BIN" // NTFS keeps the two forms of a letter apart
	}
	_, err = os.Lstat(d.path("p/" + other))
	if got, want := x.tracks(tree.Key(other)), err == nil; got != want {
		t.Errorf("tracked %v, the disk opens it %v", got, want)
	}
	if !x.tracks(tree.Key("Data/Cafe\u0301.bin")) {
		t.Error("the NFD name of a tracked file is not tracked")
	}
}
