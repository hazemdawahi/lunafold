//go:build !windows

package needs

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// Each table has the versions in its first line, then a range and, for each version, 1 where it fits.
var (
	//go:embed testdata/npm-ranges.txt
	npmRanges string // the answers of npm's own semver 7.7.2: validRange and satisfies
	//go:embed testdata/python-ranges.txt
	pythonRanges string // the answers of packaging 21.0, the library of pip: SpecifierSet.contains
)

func TestRanges(t *testing.T) {
	for lang, text := range map[Language]string{Node: npmRanges, Python: pythonRanges} {
		first, rest, _ := strings.Cut(text, "\n")
		versions, n := strings.Fields(first), 0
		for line := range strings.Lines(rest) {
			asked, want, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
			if !ok {
				t.Fatalf("no answer in %q", line)
			}
			n++
			got := ""
			for _, v := range versions {
				fits, read := Fits(lang, asked, v)
				switch {
				case !read:
					got = "not read"
				case fits:
					got += "1"
				default:
					got += "0"
				}
			}
			if got != want {
				t.Errorf("%s %q:\n got %s\nwant %s", lang, asked, got, want)
			}
		}
		if n < 28 {
			t.Errorf("%s has only %d ranges", lang, n)
		}
	}
}

func TestFits(t *testing.T) {
	for _, c := range []struct {
		lang           Language
		asked, version string
		fits, read     bool
	}{
		// What Python's own ranges do not have.
		{Python, "3.12", "3.12.7", true, true}, {Python, "3.12", "3.13.0", false, true}, {Python, "3", "3.14.0", true, true},
		{Python, "3.12.4", "3.12.5", false, true}, {Python, "3.12.*", "3.12.5", true, true}, {Python, "*", "3.12.5", true, true},
		{Python, "^3.11", "3.14.1", true, true}, {Python, "^3.11", "4.0.0", false, true}, {Python, "~3.11", "3.12.0", false, true},
		{Python, "~3.11", "3.11.9", true, true}, {Python, ">=3.8,<3.10 || >=3.12", "3.11.0", false, true}, {Python, ">=3.8,<3.10 || >=3.12", "3.12.0", true, true},
		{Python, "pypy3.10", "3.10.0", false, false}, {Python, "===3.12.1", "3.12.1", false, false}, {Python, "3.12.1.2", "3.12.1", false, false},
		{Go, "", "1.27.5", true, true}, {Go, "1.27.5", "1.27.5", true, true}, {Go, "1.27.5", "1.27.4", false, true}, {Go, "1.9", "1.27.0", true, true},
		{Go, "1.27.5", "", false, true}, {Go, "1.28rc1", "1.27.9", false, true}, {Go, "latest", "1.27.9", false, false}, {Go, "1.27", "x", false, true},
		{Node, ">=22", "23.0.0-rc.1", false, true}, {Node, ">=22", "v23.0.0", false, true}, {Node, ">=22", "", false, true},
		{Node, strings.Repeat("1", 300), "1.0.0", false, false}, {Node, "99999999999999999999", "1.0.0", false, false},
	} {
		if fits, read := Fits(c.lang, c.asked, c.version); fits != c.fits || read != c.read {
			t.Errorf("%s %q %s: %v %v", c.lang, c.asked, c.version, fits, read)
		}
	}
}

func FuzzFits(f *testing.F) {
	for _, s := range []string{"^1.2.3 || 4 - 5", ">=3.9,!=3.10.*", "1.27.5", ">*", "~=3", "^0.0.x"} {
		f.Add(s, "1.2.3")
	}
	f.Fuzz(func(t *testing.T, asked, version string) {
		for _, lang := range []Language{Node, Python, Go} {
			if fits, read := Fits(lang, asked, version); fits && !read {
				t.Errorf("%s fits a range that was not read: %q", version, asked)
			}
		}
	})
}

func TestTOML(t *testing.T) {
	const text = `# top
a.b = "x\u0041\n" # c
"q.r" = 'raw\n'
n = 1_000
when = 2026-01-02T03:04:05Z
long = """
one \
   two "quoted""""
lit = '''it's'''
list = [ "a", ["b"], # c
  { k = "v" }, ]
[t.u]
x = {a = "1", b.c = "2"}
[[l]]
k = "0"
[[l]]
k = "1"
`
	got, ok := ReadTOML([]byte(text))
	if !ok {
		t.Fatal("not read")
	}
	for path, want := range map[string]string{"a.b": "xA\n", "n": "1_000", "when": "2026-01-02T03:04:05Z", "long": `one two "quoted"`, "lit": "it's", "list.0": "a",
		"list.1.0": "b", "list.2.k": "v", "t.u.x.a": "1", "t.u.x.b.c": "2", "l.0.k": "0", "l.1.k": "1"} {
		if v := got.Get(strings.Split(path, ".")...); v != want {
			t.Errorf("%s is %q, want %q", path, v, want)
		}
	}
	if got.Get("q.r") != `raw\n` || !got.Has("t") || !got.Has("t", "u") || got.Has("q") {
		t.Errorf("%q", got)
	}
	for _, bad := range []string{"a", "a =", "a = \"x", "a = 1 2", "[a", "[[a]", "a = [1", "a = {b = 1", "a = 1\na = 2", "= 1", "a = \"\\q\"", "a = \"\\u00\"", "a = '''x", "a = \"\n\"",
		"a = " + strings.Repeat("[", 100), "a = \xff", "a.b = 1 # ok\n]", "a = \"\\"} {
		if _, ok := ReadTOML([]byte(bad)); ok {
			t.Errorf("read %q", bad)
		}
	}
}

func FuzzReaders(f *testing.F) {
	for _, s := range []string{"a = [1, {b = \"\"\"x\"\"\"}]\n[[t]]\n", "a:\n  - b: c\n    d: [e, {f: g}]\n  - |\n    x\n", "A='b\nc'\nD=e", "a: &b\n- c\n- - d\n", "{a: [b, 'c'], \"d\": }", "---\n? a\n: b"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		ReadTOML(b)
		readYAML(b)
		readObject(b)
		readEnv(b)
		parseAddress(string(b))
		imageOf(string(b))
		firstLine(b)
		takesIn(append(pnpmPackages(b), string(b)), "a/b")
	})
}

// Whatever a project's files hold, Look ends, and what it says for the agent has only plain names in it.
func FuzzLook(f *testing.F) {
	f.Add([]byte("services:\n  db:\n    image: postgres\n    ports: ['${P:-5432}:5432']\n    environment: {A: $$b}\n"), []byte("P=1\nDATABASE_URL=postgres://${A}:b@localhost/c"), []byte("[project]\nname='a'"), []byte(`{"workspaces":[]}`))
	dir := tree(f, map[string]string{"web/": ""}) // one for all: a new folder each time costs more than the look
	f.Fuzz(func(t *testing.T, compose, env, pyproject, pkg []byte) {
		for name, b := range map[string][]byte{"compose.yaml": compose, ".env": env, "pyproject.toml": pyproject, "package.json": pkg, "web/.env.example": env} {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		n := lookIn(t, dir)
		for _, s := range n.Services {
			if s.Port < 1 || s.Port > 65535 || s.Kind != Postgres && s.Kind != Redis {
				t.Errorf("a service %s at %d", s.Kind, s.Port)
			}
		}
		for _, o := range n.Other {
			if strings.ContainsAny(o.What+o.In, "\n\r\x00`<>$") {
				t.Errorf("said %q", o)
			}
		}
		if len(n.Missing) > machine.ProjectNamesMax {
			t.Error("too many names")
		}
	})
}
