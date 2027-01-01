package contract

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// TestPathRulesIn: in a case-insensitive space the lists compare folded (webdav.md §1); the same cases run in TS
// (contracts/ts/test/files-service.test.ts).
func TestPathRulesIn(t *testing.T) {
	for _, c := range []struct {
		path                         string
		neverSynced, pro             bool // case-sensitive namespace
		neverSyncedFolded, proFolded bool // case-insensitive namespace
	}{
		{".ENV", false, false, true, false},
		{"app/.Env.Local", false, false, true, false},
		{".ENV.Example", false, false, false, false},
		{"x/.GIT/HOOKS/pre-commit", false, false, true, true},
		{".VSCODE/tasks.json", false, false, false, true},
		{"proj/.Claude/settings.json", false, false, false, true},
		{".claude/AGENT-MEMORY/x/m.md", false, true, false, false},
		{".claude/agents/x/MEMORY/m.md", false, true, false, true},
		{".git/head", false, true, false, false},
		{".git/Objects/ab/cdef", false, true, false, false},
		{"Keys/Server.PEM", false, false, true, false},
		{"Notes/README.md", false, false, false, false},
		{".env", true, false, true, false},
		{".git/config", false, true, false, true},
	} {
		if got := IsNeverSyncedIn(c.path, false); got != c.neverSynced {
			t.Errorf("%s: IsNeverSyncedIn(case-sensitive) = %v", c.path, got)
		}
		if got := IsProtectedIn(c.path, false); got != c.pro {
			t.Errorf("%s: IsProtectedIn(case-sensitive) = %v", c.path, got)
		}
		if got := IsNeverSyncedIn(c.path, true); got != c.neverSyncedFolded {
			t.Errorf("%s: IsNeverSyncedIn(case-insensitive) = %v", c.path, got)
		}
		if got := IsProtectedIn(c.path, true); got != c.proFolded {
			t.Errorf("%s: IsProtectedIn(case-insensitive) = %v", c.path, got)
		}
	}
}

// The rules know the files of every agent with a profile, also of one that is not shown yet: a workspace can come from a
// computer where the person runs that agent himself.
func TestPathRulesOfAgents(t *testing.T) {
	for _, p := range AgentProfiles() {
		for _, pat := range p.ProjectFiles.Protect {
			if !slices.Contains(ProtectedPatterns, pat) {
				t.Errorf("%s: %s is not protected", p.Kind, pat)
			}
		}
		for _, file := range p.Home.CredentialFiles {
			file = "old home/" + strings.ReplaceAll(strings.TrimPrefix(file, "~/"), "*", "-wal")
			if !IsNeverSynced(file) || !IsNeverSyncedIn(strings.ToUpper(file), true) {
				t.Errorf("%s: %s would sync", p.Kind, file)
			}
		}
	}
	if IsForceIncluded(".mcp.json", false) || IsForceIncluded(".mcp.json", true) || HoldsForceIncluded(".codex") {
		t.Error("what git ignores syncs in the launch")
	}
	IgnoredAgentFiles = true
	defer func() { IgnoredAgentFiles = false }()
	for p, want := range map[string][2]bool{ // itself, folded
		"CLAUDE.md": {true, true}, "a/CLAUDE.local.md": {true, true}, ".mcp.json": {true, true}, "AGENTS.md": {true, true}, "app/GEMINI.md": {true, true}, "agents.md": {false, true}, ".claude": {true, true}, "a/.claude/b/c": {true, true},
		"a/.codex/hooks.json": {true, true}, ".codex": {false, false}, ".codex/sessions/x": {false, false}, "opencode.json": {false, false},
	} {
		if got := [2]bool{IsForceIncluded(p, false), IsForceIncluded(strings.ToLower(p), true)}; got != want {
			t.Errorf("IsForceIncluded(%q) = %v, want %v", p, got, want)
		}
	}
	if !HoldsForceIncluded("a/.codex") || HoldsForceIncluded(".claude") || HoldsForceIncluded("") || HoldsForceIncluded("a/.codex/x") {
		t.Error("only .codex has files that sync while the rest of it does not")
	}
}

// TestCopiesOfListedNames: whatever made the copy of a listed name (a conflict, Finder, Explorer, a browser, curl, an
// editor, a person), it is listed under every fold, so no ending carries a secret to a machine (D-561). The same runs
// in TS.
func TestCopiesOfListedNames(t *testing.T) {
	goesOn := regexp.MustCompile(`\b\*$`) // the star of id_rsa*, not that of .env.*
	for _, pat := range NeverSyncedPatterns {
		name := strings.ReplaceAll(goesOn.ReplaceAllString(strings.TrimSuffix(pat, "/"), ""), "*", "x")
		ext := len(name)
		if dot := strings.LastIndexByte(name, '.'); dot > strings.LastIndexByte(name, '/')+1 {
			ext = dot
		}
		for _, e := range []string{" (conflict from MacBook 2026-12-21 101010 3)", " copy", " copy 2", " - Copy", " - Copy (2)",
			" (1)", " (copy)", " 2", ".bak", ".BAK", ".old", ".orig", ".backup", "~", ".~2~", "(1)", "-2", "_2", ".1", ".save",
			".save.1", "-old", " - old", "_backup", ".copy", ".2026-12-21_101010.bak"} {
			for _, p := range []string{name[:ext] + e + name[ext:], name + e, name + e + e} {
				if !IsNeverSynced(p) || !IsNeverSyncedIn(p, true) || !IsNeverSyncedIn(strings.ToUpper(p), true) ||
					!IsNeverSyncedFold(p, FoldAPFS) || !IsNeverSyncedFold(p, FoldWide) || !IsNeverSyncedHere(p) {
					t.Errorf("%s, a copy of %s, is not listed", p, name)
				}
			}
		}
	}
	long := "cat " + strings.Repeat("x", SegmentMaxBytes) + " .env copy"
	if WithoutCopyEnding(long) != long {
		t.Error("a text longer than a name was taken for one")
	}
}

// TestCopyNames: the table that TypeScript runs too, under every fold.
func TestCopyNames(t *testing.T) {
	data, err := os.ReadFile(contractsDir + "/examples/state/CopyNames.json")
	if err != nil {
		t.Fatal(err)
	}
	var table CopyNames
	if err := json.Unmarshal(data, &table); err != nil {
		t.Fatal(err)
	}
	for _, c := range table.Cases {
		for how, got := range map[string]bool{"as spelled": IsNeverSynced(c.Path), "in capitals": IsNeverSyncedIn(strings.ToUpper(c.Path), true),
			"on a Mac": IsNeverSyncedFold(c.Path, FoldAPFS), "on another disk": IsNeverSyncedFold(c.Path, FoldWide), "here": IsNeverSyncedHere(c.Path)} {
			if got != c.NeverSynced {
				t.Errorf("%s, %q, %s: never synced = %v, want %v", c.From, c.Path, how, got, c.NeverSynced)
			}
		}
	}
}

// TestMayBeCopy: the quick look before CopyEnding leaves out no name that it matches.
func TestMayBeCopy(t *testing.T) {
	parts := strings.Split("a|x.|.json| |.|_|-| - | — |copy|Kopie|копия|Копия|のコピー|副本|拷貝|複製|复制|복사본|BAK|backup|Old|orig|save|1|23|(4)| (b c)|~|.~5~", "|")
	rng, copies := rand.New(rand.NewPCG(1, 1)), 0
	for range 20_000 {
		s := ""
		for range 1 + rng.IntN(5) {
			s += parts[rng.IntN(len(parts))]
		}
		if copyEnding.MatchString(s) {
			copies++
			if !mayBeCopy(s) {
				t.Errorf("%q is a copy, and mayBeCopy says no", s)
			}
		}
	}
	if copies < 1000 {
		t.Errorf("only %d of the names were copies", copies)
	}
}

// TestPathRulesDoNotAllocate: A1 runs the never-synced check on every file of a rescan (A1 report, issue 18).
func TestPathRulesDoNotAllocate(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		IsNeverSynced("src/internal/deep/dir/file.go")
		IsProtected("pkg/.claude/agents/x/memory/m.md")
		IsNeverSyncedIn("src/internal/deep/dir/file.go", true)
		IsProtectedIn(".git/objects/ab/cdef", true)
		IsNeverSyncedFold("src/internal/deep/dir/file.go", FoldAPFS)
		IsProtectedFold(".git/objects/ab/cdef", FoldAPFS)
		IsNeverSyncedFold("src/internal/deep/dir/file.go", FoldWide)
		IsProtectedFold(".git/objects/ab/cdef", FoldWide)
		IsNeverSyncedFold("notes/caf\U000000e9/r\U000000e9sum\U000000e9.md", FoldAPFS)
		IsNeverSyncedHere("src/internal/deep/dir/file.go")
	})
	if allocs != 0 {
		t.Errorf("path rules allocate %v times per call set", allocs)
	}
}

// apfsMeasured: whether a case-insensitive APFS volume (macOS 27.0.1, the Data volume) opens b when a
// file named a exists, measured by creating a and opening b (DECISIONS D-112).
var apfsMeasured = []struct {
	what, a, b string
	same       bool
}{
	{"long s", ".mcp.j\U0000017fon", ".mcp.json", true},
	{"long s and case", ".mcp.j\U0000017fon", ".MCP.JSON", true},
	{"long s in a folder", ".v\U0000017fcode/tasks.json", ".vscode/tasks.json", true},
	{"long s alone", "\U0000017f", "S", true},
	{"long s and s", "\U0000017fs", "\U000000df", true},
	{"fi ligature", ".git/con\U0000fb01g", ".git/config", true},
	{"fi ligature and case", ".git/con\U0000fb01g", ".GIT/CONFIG", true},
	{"ff ligature", "\U0000fb00", "ff", true},
	{"fl ligature", "\U0000fb02", "fl", true},
	{"ffi ligature", "\U0000fb03", "ffi", true},
	{"ffi and ff ligatures", "\U0000fb03", "\U0000fb00i", true},
	{"ffl ligature", "\U0000fb04", "ffl", true},
	{"long s t ligature", "\U0000fb05", "st", true},
	{"st ligature", "\U0000fb06", "st", true},
	{"ij digraph", "\U00000133", "ij", false},
	{"ij digraph case", "\U00000133", "\U00000132", true},
	{"oe ligature", "\U00000153", "oe", false},
	{"ae ligature", "\U000000e6", "ae", false},
	{"n preceded by apostrophe", "\U00000149", "\U000002bcn", true},
	{"Kelvin sign", "\U0000212a", "k", true},
	{"Kelvin sign in a folder", ".\U0000212aube/config", ".kube/config", true},
	{"Angstrom sign", "\U0000212b", "\U000000e5", true},
	{"Angstrom sign and NFD", "\U0000212b", "a\U0000030a", true},
	{"Ohm sign", "\U00002126", "\U000003c9", true},
	{"sharp s", "\U000000df", "ss", true},
	{"sharp s and case", "\U000000df", "SS", true},
	{"capital sharp s", "\U00001e9e", "ss", true},
	{"sharp s cases", "\U000000df", "\U00001e9e", true},
	{"sharp s in a word", "Stra\U000000dfe.md", "STRASSE.md", true},
	{"Greek final sigma", "\U000003c2", "\U000003c3", true},
	{"Greek final sigma and capital", "\U000003c2", "\U000003a3", true},
	{"Greek beta symbol", "\U000003d0", "\U000003b2", true},
	{"Greek theta symbol", "\U000003d1", "\U000003b8", true},
	{"Greek kappa symbol", "\U000003f0", "\U000003ba", true},
	{"Greek prosgegrammeni", "\U00001fbe", "\U000003b9", true},
	{"combining ypogegrammeni", "a\U00000345b", "a\U000003b9b", true},
	{"alpha with ypogegrammeni", "\U00001fb3", "\U000003b1\U000003b9", true},
	{"iota with dialytika and tonos", "\U00000390", "\U000003b9\U00000308\U00000301", true},
	{"dotless i", "\U00000131", "i", false},
	{"dotless i and I", "\U00000131", "I", false},
	{"dotless i in .git", ".g\U00000131t/config", ".git/config", false},
	{"dotted capital I", "\U00000130", "i", false},
	{"dotted capital I and I", "\U00000130", "I", false},
	{"dotted capital I and i with dot above", "\U00000130", "i\U00000307", true},
	{"dotted capital I in .git", ".g\U00000130t/config", ".git/config", false},
	{"ASCII I", "I", "i", true},
	{"NFC and NFD", "\U000000e9", "e\U00000301", true},
	{"NFC and NFD capital", "\U000000e9", "E\U00000301", true},
	{"Hangul syllable and jamo", "\U0000d55c", "\U00001112\U00001161\U000011ab", true},
	{"j with caron", "\U000001f0", "J\U0000030c", true},
	{"title-case digraph", "\U000001c5", "\U000001c6", true},
	{"title-case digraph and capital", "\U000001c5", "\U000001c4", true},
	{"fullwidth s", "\U0000ff53", "s", false},
	{"fullwidth j", ".mcp.\U0000ff4ason", ".mcp.json", false},
	{"fullwidth A", "\U0000ff21", "a", false},
	{"fullwidth case", "\U0000ff21", "\U0000ff41", true},
	{"Cherokee", "\U000013a0", "\U0000ab70", true},
	{"Georgian Mtavruli (Unicode 11)", "\U00001c90", "\U000010d0", true},
	{"Latin (Unicode 14)", "\U0000a7c0", "\U0000a7c1", true},
	{"Cyrillic TJE (Unicode 16)", "\U00001c89", "\U00001c8a", true},
	{"Latin rams horn (Unicode 16)", "\U0000a7cb", "\U00000264", true},
	{"Latin lambda with stroke (Unicode 16)", "\U0000a7dc", "\U0000019b", true},
	{"ZWJ", ".g\U0000200dit/config", ".git/config", false},
	{"ZWNJ", ".g\U0000200cit/config", ".git/config", false},
	{"ZWSP", ".g\U0000200bit", ".git", false},
	{"soft hyphen", ".g\U000000adit", ".git", false},
	{"word joiner", ".g\U00002060it", ".git", false},
	{"BOM", ".g\U0000feffit", ".git", false},
	{"variation selector 16", ".g\U0000fe0fit", ".git", false},
	{"combining grapheme joiner", ".g\U0000034fit", ".git", false},
	{"LRM", ".g\U0000200eit", ".git", false},
	{"RLM", ".g\U0000200fit", ".git", false},
	{"LRE", ".g\U0000202ait", ".git", false},
	{"inhibit symmetric swapping", ".g\U0000206ait", ".git", false},
	{"Mongolian vowel separator", ".g\U0000180eit", ".git", false},
	{"Hangul filler", ".g\U00003164it", ".git", false},
	{"tag letter g", ".g\U000e0067it", ".git", false},
}

// TestAPFSKeyMatchesAPFS: APFSKey gives two spellings one key exactly when APFS opens one as the other.
func TestAPFSKeyMatchesAPFS(t *testing.T) {
	for _, c := range apfsMeasured {
		if got := APFSKey(c.a) == APFSKey(c.b); got != c.same {
			t.Errorf("%s: APFSKey(%+q) == APFSKey(%+q) is %v, APFS: %v", c.what, c.a, c.b, got, c.same)
		}
	}
	for in, want := range map[string]string{".MCP.JSON": ".mcp.json", ".mcp.j\U0000017fon": ".mcp.json",
		".GIT/CON\U0000fb01G": ".git/config", "Stra\U000000dfe": "strasse", "Caf\U000000c9": "cafe\U00000301"} {
		if got := APFSKey(in); got != want {
			t.Errorf("APFSKey(%+q) = %+q, want %+q", in, got, want)
		}
	}
}

// TestPathRulesFold: on a disk that folds names like APFS, a spelling the disk opens as a protected or
// never-synced file matches like that file (DESIGN-crossos §2.8, files.md §2.2 d); fold(p) of a
// caseInsensitive space still counts there, and a case-sensitive disk is unchanged.
func TestPathRulesFold(t *testing.T) {
	for _, c := range []struct {
		path             string
		neverSynced, pro [3]bool // FoldNone, FoldSpace, FoldAPFS
		rule             string  // the never-synced pattern the disk's spelling matches
	}{
		{".mcp.j\U0000017fon", [3]bool{}, [3]bool{false, false, true}, ""},
		{".v\U0000017fcode/tasks.json", [3]bool{}, [3]bool{false, false, true}, ""},
		{".hu\U0000017fky/pre-commit", [3]bool{}, [3]bool{false, false, true}, ""},
		{"app/.claude/\U0000017fettings.json", [3]bool{}, [3]bool{true, true, true}, ""},
		{".git/con\U0000fb01g", [3]bool{}, [3]bool{true, true, true}, ""},
		{".git/hook\U0000017f/pre-commit", [3]bool{false, false, true}, [3]bool{true, true, true}, ".git/hooks/"},
		{"credential\U0000017f.json", [3]bool{false, false, true}, [3]bool{}, "credentials.json"},
		{".\U000000dfh/known_hosts", [3]bool{false, false, true}, [3]bool{}, ".ssh/"},
		{"\U0000017fecrets.json", [3]bool{false, false, true}, [3]bool{}, "secrets.json"},
		{".htpa\U000000dfwd", [3]bool{false, false, true}, [3]bool{}, ".htpasswd"},
		{"prod.tf\U0000fb06ate", [3]bool{false, false, true}, [3]bool{}, "*.tfstate"},
		{"\U0000fb01rebase-adminsdk-x.json", [3]bool{false, false, true}, [3]bool{}, "firebase-adminsdk*.json"},
		{".\U0000212aube/config", [3]bool{false, true, true}, [3]bool{}, ".kube/"},
		{".ENV", [3]bool{false, true, true}, [3]bool{}, ".env"},
		{".env.\U0000017fample", [3]bool{true, true, true}, [3]bool{}, ".env.* (fold(p) keeps the exception apart)"},
		{".VSCODE/tasks.json", [3]bool{}, [3]bool{false, true, true}, ""},
		{".git/head", [3]bool{}, [3]bool{true, false, false}, ""},
		{".g\U00000130t/config", [3]bool{}, [3]bool{false, true, true}, ""},
		{".g\U00000131t/config", [3]bool{}, [3]bool{}, ""},
		{".g\U0000200cit/hooks/pre-commit", [3]bool{}, [3]bool{}, ""},
		{".mcp.\U0000ff4ason", [3]bool{}, [3]bool{}, ""},
		{"notes/Caf\U000000e9.md", [3]bool{}, [3]bool{}, ""},
	} {
		for i, f := range []RuleFold{FoldNone, FoldSpace, FoldAPFS} {
			if got := IsNeverSyncedFold(c.path, f); got != c.neverSynced[i] {
				t.Errorf("%+q: IsNeverSyncedFold(%d) = %v (%s)", c.path, f, got, c.rule)
			}
			if got := IsProtectedFold(c.path, f); got != c.pro[i] {
				t.Errorf("%+q: IsProtectedFold(%d) = %v", c.path, f, got)
			}
		}
		if IsNeverSyncedIn(c.path, true) != c.neverSynced[1] || IsProtectedIn(c.path, true) != c.pro[1] ||
			IsNeverSyncedIn(c.path, false) != c.neverSynced[0] || IsProtectedIn(c.path, false) != c.pro[0] {
			t.Errorf("%+q: IsNeverSyncedIn or IsProtectedIn differs from FoldSpace or FoldNone", c.path)
		}
	}
}

// TestIsNeverSyncedHere: agent state on a Mac or a PC matches the list under the disk's fold too.
func TestIsNeverSyncedHere(t *testing.T) {
	folds := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	for p, want := range map[string]bool{".env": true, ".env.EXAMPLE": true, "a/.ENV": folds,
		"a/credential\U0000017f.json": folds, "README.md": false} {
		if got := IsNeverSyncedHere(p); got != want {
			t.Errorf("IsNeverSyncedHere(%+q) = %v on %s", p, got, runtime.GOOS)
		}
	}
}

// TestIsNeverSyncedOnEachSystem: the systems whose disks fold names match under that fold, and Windows
// also what it opens for a name with a dot or a space at its end or with a stream (D-423).
func TestIsNeverSyncedOnEachSystem(t *testing.T) {
	const none, mac, win = 0, 1, 2
	for _, c := range []struct {
		path string
		on   int // the systems besides those that match as spelled
		all  bool
	}{
		{path: ".env", all: true}, {path: "a/id_rsa", all: true}, {path: ".env.EXAMPLE", all: true}, {path: ".env.", all: true},
		{path: "a/.ENV", on: mac | win}, {path: "Credentials.JSON", on: mac | win}, {path: "a/credential\U0000017f.json", on: mac | win},
		{path: ".e\U0000200cnv", on: win}, {path: "\U0000f029env", on: win}, // code points only a disk like FAT drops or maps
		{path: "certs/server.pem.", on: win}, {path: "certs/server.pem ", on: win}, {path: "server.PEM . .", on: win},
		{path: "server.pem::$DATA", on: win}, {path: "C:/Users/sam/server.pem:x", on: win},
		{path: `C:\Users\sam\.aws\config`, on: win}, {path: `.SSH.\known_hosts`, on: win},
		{path: ".env.example", on: none}, {path: ".env.example.", all: true}, {path: "README.md", on: none}, {path: "...", on: none},
		{path: "docs/keys.md", on: none}, {path: `C:\dev\main.go`, on: none},
	} {
		for goos, bit := range map[string]int{"linux": 0, "darwin": mac, "windows": win} {
			want := c.all || c.on&bit != 0
			if c.path == ".env.example." && goos == "windows" {
				want = false // it opens the example
			}
			if got := isNeverSyncedOn(goos, c.path); got != want {
				t.Errorf("%s: %+q never synced: %v, want %v", goos, c.path, got, want)
			}
		}
	}
}

// TestIsNeverSyncedHereMatchesBothLists: IsNeverSyncedHere skips the list as spelled when no
// pattern matches fold(p); its answer must stay IsNeverSynced(p) || IsNeverSyncedFold(p, f) with the
// fold f of this system's disks.
func TestIsNeverSyncedHereMatchesBothLists(t *testing.T) {
	alias := strings.NewReplacer("ss", "\U000000df", "s", "\U0000017f", "k", "\U0000212a", "i", "\U00000130")
	title := func(s string) string { // the first letter upper case
		if i := strings.IndexFunc(s, unicode.IsLetter); i >= 0 {
			r, n := utf8.DecodeRuneInString(s[i:])
			return s[:i] + string(unicode.ToUpper(r)) + s[i+n:]
		}
		return s
	}
	paths := []string{".env.EXAMPLE", ".ENV.example", "a/.Env.Sample", ".env.TEMPLATE/x", "A/.Env.Example.local"}
	for _, pat := range append(append([]string{}, NeverSyncedPatterns...), NeverSyncedExceptions...) {
		p := strings.ReplaceAll(strings.TrimSuffix(pat, "/"), "*", "X")
		for _, v := range []string{p, strings.ToUpper(p), title(p), alias.Replace(p), strings.ToUpper(alias.Replace(p))} {
			paths = append(paths, v, "a/"+v, "A/"+v+"/b", v+".example", v+".EXAMPLE")
		}
	}
	fold := map[string]RuleFold{"darwin": FoldAPFS, "windows": FoldWide}[runtime.GOOS]
	for _, p := range paths {
		want := IsNeverSynced(p) || IsNeverSyncedFold(p, fold)
		if got := IsNeverSyncedHere(p); got != want {
			t.Errorf("IsNeverSyncedHere(%+q) = %v, want %v", p, got, want)
		}
	}
}

// wideMeasured: spellings that folding volumes other than APFS open as one file, measured on macOS
// 27 with disk images (D-114). APFS keeps each pair apart except the last three.
var wideMeasured = []struct{ what, a, b string }{
	{"HFS+ ZWNJ", ".mcp.j\U0000200cson", ".mcp.json"},
	{"HFS+ ZWJ", ".g\U0000200dit/config", ".git/config"},
	{"HFS+ BOM", ".g\U0000feffit/config", ".git/config"},
	{"HFS+ LRM", ".v\U0000200escode/tasks.json", ".vscode/tasks.json"},
	{"HFS+ RLO", ".hu\U0000202esky/pre-commit", ".husky/pre-commit"},
	{"HFS+ nominal digit shapes", ".e\U0000206fnv", ".env"},
	{"exFAT dot", "\U0000f029mcp\U0000f029json", ".mcp.json"},
	{"exFAT dot in a folder", "b/\U0000f029git/config", "b/.git/config"},
	{"exFAT end of name", ".mcp.json\U0000f000x", ".mcp.json"},
	{"exFAT end of name in a folder", ".git\U0000f000x/config", ".git/config"},
	{"exFAT end of name U+F02A", ".vscode\U0000f02a/tasks.json", ".vscode/tasks.json"},
	{"exFAT space", "a\U0000f028b", "a b"},
	{"exFAT colon", "q\U0000f022z", "q:z"},
	{"exFAT control character", "q\U0000f001z", "q\x01z"},
	{"exFAT Kelvin sign", "\U0000212a", "k"},
	{"exFAT final sigma", "\U000003c2", "\U000003c3"},
	{"case", ".MCP.JSON", ".mcp.json"},
}

// TestWideKeyJoinsOtherDisks: WideKey joins every pair those volumes join, and every pair APFS joins.
func TestWideKeyJoinsOtherDisks(t *testing.T) {
	for _, c := range wideMeasured {
		if WideKey(c.a) != WideKey(c.b) {
			t.Errorf("%s: WideKey(%+q) = %+q, WideKey(%+q) = %+q", c.what, c.a, WideKey(c.a), c.b, WideKey(c.b))
		}
	}
	for _, c := range apfsMeasured {
		if c.same && WideKey(c.a) != WideKey(c.b) {
			t.Errorf("%s: APFS joins %+q and %+q, WideKey does not", c.what, c.a, c.b)
		}
	}
	if WideKey(".MCP.json") != ".mcp.json" || WideKey(".g\U00000131t") != ".git" {
		t.Error("WideKey of an ASCII path, or ı")
	}
}

// TestPathRulesWideFold: on a folding volume that is not APFS, the spellings it opens as protected
// or never-synced files match like them (FoldWide); APFS keeps these apart, and FoldWide matches
// whatever FoldAPFS matches.
func TestPathRulesWideFold(t *testing.T) {
	for _, c := range []struct {
		path                   string
		neverSynced, protected bool
	}{
		{".mcp.j\U0000200cson", false, true},
		{".v\U0000200cscode/tasks.json", false, true},
		{"a/.g\U0000200cit/config", false, true},
		{"\U0000f029mcp\U0000f029json", false, true},
		{"\U0000f029vscode/tasks.json", false, true},
		{"b/\U0000f029git/config", false, true},
		{".git\U0000f000x/config", false, true},
		{".claude\U0000f02a/settings.json", false, true},
		{".e\U0000feffnv", true, false},
		{"\U0000f029env.local", true, false},
		{"credentials.json\U0000f000", true, false},
		{"id_r\U0000200dsa", true, false},
		{".g\U00000131t/hooks/pre-commit", true, true},
		{"notes/a\U0000f028b.md", false, false},
	} {
		if got := IsNeverSyncedFold(c.path, FoldWide); got != c.neverSynced {
			t.Errorf("IsNeverSyncedFold(%+q, FoldWide) = %v", c.path, got)
		}
		if got := IsProtectedFold(c.path, FoldWide); got != c.protected {
			t.Errorf("IsProtectedFold(%+q, FoldWide) = %v", c.path, got)
		}
		if IsNeverSyncedFold(c.path, FoldAPFS) || IsProtectedFold(c.path, FoldAPFS) {
			t.Errorf("%+q matches under FoldAPFS; APFS keeps it apart", c.path)
		}
	}
	for _, p := range []string{".mcp.j\U0000017fon", ".v\U0000017fcode/tasks.json", ".git/con\U0000fb01g", "credential\U0000017f.json",
		".\U000000dfh/known_hosts", "\U0000fb01rebase-adminsdk-x.json", ".ENV", ".\U0000212aube/config", ".env.\U0000017fample"} {
		if IsNeverSyncedFold(p, FoldAPFS) && !IsNeverSyncedFold(p, FoldWide) || IsProtectedFold(p, FoldAPFS) && !IsProtectedFold(p, FoldWide) {
			t.Errorf("%+q matches under FoldAPFS but not under FoldWide", p)
		}
	}
}

// TestNeedsDiskKeyEveryCodePoint: the rules take the disk key only for paths NeedsDiskKey names; that
// loses nothing when every code point whose key can match an ASCII pattern unlike fold(p) is named:
// those whose key is empty or holds ASCII other than as a base letter followed by combining marks.
func TestNeedsDiskKeyEveryCodePoint(t *testing.T) {
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		s := string(r)
		for _, f := range []RuleFold{FoldAPFS, FoldWide} {
			k := DiskKey(s, f)
			first, size := utf8.DecodeRuneInString(k)
			baseAndMarks := first < utf8.RuneSelf && size < len(k) &&
				!strings.ContainsFunc(k[size:], func(c rune) bool { return !unicode.Is(unicode.Mn, c) })
			holdsASCII := strings.ContainsFunc(k, func(c rune) bool { return c < utf8.RuneSelf })
			if (k == "" || holdsASCII && !baseAndMarks) != NeedsDiskKey(s, f) {
				t.Errorf("U+%04X: DiskKey(%d) = %+q, NeedsDiskKey %v", r, f, k, NeedsDiskKey(s, f))
			}
		}
	}
}

// The repository of a submodule has what a .git has, and no name by which git runs something counts as a branch there.
func TestIsProtectedInGit(t *testing.T) {
	for inner, want := range map[string]bool{
		"HEAD": false, "index": false, "packed-refs": false, "ORIG_HEAD": false, "logs/HEAD": false, "refs/heads/main": false, "refs/remotes/origin/HEAD": false,
		"refs/heads/configure": false, "objects/ab/cdef": false, "objects/pack/pack-1.pack": false, "objects/info/commit-graph": false, "lfs/objects/4d/7a/4d7a": false,
		"config": true, "config.worktree": true, "commondir": true, "gitdir": true, "info/attributes": true, "rebase-merge/done": true, "shallow": true,
		"refs/y/config": true, "refs/heads/fix/config": true, "refs/y/info/attributes": true, "refs/y/commondir": true, "refs/y/gitdir": true, "refs/y/hooks/pre-commit": true,
		"logs/y/config": true, "objects/y/config": true, "objects/info/y/config": true, "refs/y/CONFIG~1.WOR": true,
	} {
		for _, f := range []RuleFold{FoldNone, FoldSpace, FoldAPFS, FoldWide} {
			if got := IsProtectedInGit(inner, f); got != want {
				t.Errorf("IsProtectedInGit(%q, %d) = %v", inner, f, got)
			}
		}
	}
	for inner, want := range map[string]RuleFold{"refs/y/Config": FoldSpace, "refs/y/con\uFB01g": FoldAPFS, "refs/y/con\u200Dfig": FoldWide} {
		for _, f := range []RuleFold{FoldNone, FoldSpace, FoldAPFS, FoldWide} {
			if got := IsProtectedInGit(inner, f); got != (f >= want) {
				t.Errorf("IsProtectedInGit(%+q, %d) = %v", inner, f, got)
			}
		}
	}
}
