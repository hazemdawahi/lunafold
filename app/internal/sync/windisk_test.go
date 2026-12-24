package sync

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestWindowsNames(t *testing.T) {
	for _, tc := range []struct{ path, at, rule string }{
		{"src/main.go", "", ""},
		{".env", "", ""},
		{"a b/c.d.e", "", ""},
		{" leading", "", ""},
		{"console.log", "", ""},
		{"com10/lpt0/com/lpt", "", ""},
		{"nulls/aux_/prn-1", "", ""},
		{"x.con", "", ""},
		{"café/日本.txt", "", ""},
		{"GIT~1", "", ""}, // the disk has the say (windows_short_name)

		{"a:b", "a:b", "windows_char"},
		{"dir/what?/x.txt", "dir/what?", "windows_char"},
		{"a<b", "a<b", "windows_char"}, {"a>b", "a>b", "windows_char"}, {`a"b`, `a"b`, "windows_char"},
		{"a|b", "a|b", "windows_char"}, {"*", "*", "windows_char"},
		{`a\b`, `a\b`, "windows_char"}, {`skills/what\now/SKILL.md`, `skills/what\now`, "windows_char"},
		{"x.", "x.", "windows_trailing"},
		{"x ", "x ", "windows_trailing"},
		{"sub./x.txt", "sub.", "windows_trailing"},
		{".env.", ".env.", "windows_trailing"},
		{"aux.c", "aux.c", "windows_reserved"},
		{"src/AuX/deep/file.txt", "src/AuX", "windows_reserved"},
		{"CON", "CON", "windows_reserved"}, {"prn", "prn", "windows_reserved"}, {"nul.tar.gz", "nul.tar.gz", "windows_reserved"},
		{"com1", "com1", "windows_reserved"}, {"COM9.txt", "COM9.txt", "windows_reserved"}, {"lpt5", "lpt5", "windows_reserved"},
		{"com¹", "com¹", "windows_reserved"}, {"LPT³.log", "LPT³.log", "windows_reserved"},
		{"nul .txt", "nul .txt", "windows_reserved"},
	} {
		if at, rule := windowsName(tc.path); at != tc.at || rule != tc.rule {
			t.Errorf("windowsName(%q) = %q, %q; want %q, %q", tc.path, at, rule, tc.at, tc.rule)
		}
	}
	for name, want := range map[string]bool{"GIT~1": true, "PROGRA~1": true, "LONGFI~2.TXT": true, "a~12": true,
		"file~": false, "~1.toolong": false, "BACKUP~1": true, "backups~1": false, "x~y": false, "~$doc.docx": false, "plain": false,
		"A~BLON~1.TXT": true, "~1": true, "a~b~": false, "ÉCOLES~1": true, "ÉCOLES~1.ÉTÉ": true} { // letters, not bytes
		if got := shortName(name); got != want {
			t.Errorf("shortName(%q) = %v", name, got)
		}
	}
}

func TestWindowsKinds(t *testing.T) {
	const (
		archive  = 0x20
		readOnly = 0x1
		sparse   = 0x200
		offline  = 0x1000
		ea       = 0x40000 // FILE_ATTRIBUTE_EA, the bit of RECALL_ON_OPEN
		junction = 0xA0000003
		cloud    = 0x9000601A
		wslLink  = 0xA000001D
	)
	for _, tc := range []struct {
		name       string
		attrs, tag uint32
		want       fileKind
	}{
		{"file", archive, 0, kindFile},
		{"read-only file", archive | readOnly, 0, kindFile},
		{"file with extended attributes", archive | ea, 0, kindFile},
		{"folder", attrDirectory, 0, kindDir},
		{"symlink to a file", archive | attrReparse, tagSymlink, kindSymlink},
		{"symlink to a folder", attrDirectory | attrReparse, tagSymlink, kindSymlink},
		{"deduplicated file", archive | sparse | attrReparse, tagDedup, kindFile},
		{"compressed file", archive | sparse | attrReparse, tagWOF, kindFile},
		{"junction or mounted volume", attrDirectory | attrReparse, junction, kindReparse},
		{"cloud file on the disk", archive | attrReparse, cloud, kindReparse},
		{"cloud file not on the disk", archive | sparse | offline | attrReparse | attrRecall, cloud, kindReparse},
		{"cloud file that hides its tag", archive | sparse | offline | attrRecall, 0, kindReparse},
		{"cloud folder", attrDirectory | attrRecall, 0, kindReparse},
		{"symlink made in WSL", archive | attrReparse, wslLink, kindReparse},
		{"Unix socket", archive | attrReparse, tagAFUnix, kindOther},
		{"a tag nobody knows", archive | attrReparse, 0x1234, kindReparse},
	} {
		if got := windowsKind(tc.attrs, tc.tag); got != tc.want {
			t.Errorf("%s: kind %d, want %d", tc.name, got, tc.want)
		}
	}
	if kindOther.syncs() || kindReparse.syncs() || kindNone.syncs() || !kindSymlink.syncs() {
		t.Error("syncs")
	}
}

// linkBytes is a symlink's reparse data as Windows writes it: the name to show first, then the target.
func linkBytes(target, show string, flags uint32) []byte {
	le := binary.LittleEndian
	s, p := utf16.Encode([]rune(show)), utf16.Encode([]rune(target))
	b := le.AppendUint32(nil, tagSymlink)
	b = le.AppendUint16(b, uint16(12+2*len(s)+2*len(p)))
	b = le.AppendUint16(b, 0)
	for _, v := range []int{2 * len(s), 2 * len(p), 0, 2 * len(s)} {
		b = le.AppendUint16(b, uint16(v))
	}
	b = le.AppendUint32(b, flags)
	for _, u := range append(s, p...) {
		b = le.AppendUint16(b, u)
	}
	return b
}

// D-431: the ID of an entry on NTFS, which has no upper half, stays as it is. On ReFS two entries can share the lower one.
func TestWindowsFileIDs(t *testing.T) {
	seen := map[uint64]uint64{}
	for high := range uint64(1000) {
		var id [16]byte
		binary.LittleEndian.PutUint64(id[:8], 7)
		binary.LittleEndian.PutUint64(id[8:], high)
		got := fileID(id)
		if other, twice := seen[got]; twice || (got == 7) != (high == 0) {
			t.Fatalf("upper half %d: ID %d, the same as of %d: %v", high, got, other, twice)
		}
		seen[got] = high
	}
}

func TestWindowsLinkTargets(t *testing.T) {
	for raw, want := range map[string]string{
		`AGENTS.md`: "AGENTS.md", `..\shared\lib`: "../shared/lib", `mixed/up\x`: "mixed/up/x", `\Users\sam\x`: "/Users/sam/x", `naïve\日本`: "naïve/日本",
	} {
		got, err := linkTarget(linkBytes(raw, raw, linkRelative))
		if err != nil || got != want {
			t.Errorf("linkTarget(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{`C:\dev\x`, `c:x`, `\\srv\share\x`, `\??\C:\dev\x`} {
		if _, err := linkTarget(linkBytes(raw, raw, 0)); !errors.Is(err, errLocalTarget) {
			t.Errorf("absolute %q: %v", raw, err)
		}
	}
	for _, raw := range []string{`C:x`, `\\srv\x`} {
		if _, err := linkTarget(linkBytes(raw, raw, linkRelative)); !errors.Is(err, errLocalTarget) {
			t.Errorf("relative %q: %v", raw, err)
		}
	}
	whole := linkBytes("target", "show", linkRelative)
	for n := range whole {
		if got, err := linkTarget(whole[:n]); err == nil {
			t.Fatalf("%d of %d bytes gave %q", n, len(whole), got)
		}
	}
	junction := linkBytes("target", "show", linkRelative)
	binary.LittleEndian.PutUint32(junction, 0xA0000003)
	if _, err := linkTarget(junction); err == nil {
		t.Error("a junction was read as a symlink")
	}

	// What is written is read back the same.
	for _, target := range []string{"AGENTS.md", "../a/b", "/Users/sam/x", "naïve/日本", "x"} {
		data, err := linkData(target)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := linkTarget(data); err != nil || got != target {
			t.Errorf("%q came back as %q, %v", target, got, err)
		}
		if want := strings.ReplaceAll(target, "/", `\`); !strings.HasSuffix(string(data), string(linkBytes(want, "", linkRelative)[linkText:])) {
			t.Errorf("%q is not written with \\", target)
		}
	}
	for _, target := range []string{"", "C:/x", "//srv/share", `a\b`, "z:"} {
		if _, err := linkData(target); !errors.Is(err, errLocalTarget) {
			t.Errorf("linkData(%q): %v", target, err)
		}
	}
}

func TestStandInTargets(t *testing.T) {
	for _, s := range []string{"AGENTS.md", "../a b/c", "/abs", "naïve"} {
		if got, ok := standInTarget([]byte(s)); !ok || got != s {
			t.Errorf("%q is a target", s)
		}
	}
	for _, s := range []string{"", "AGENTS.md\n", "two\nlines", "nul\x00", "\xff", strings.Repeat("a", contract.PathMaxBytes+1)} {
		if _, ok := standInTarget([]byte(s)); ok {
			t.Errorf("%q is no target", s)
		}
	}
}
