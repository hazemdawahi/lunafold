package sync

import (
	"crypto/rand"
	"encoding/hex"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// pathRule returns "" for a valid namespace path (state.md §5.1), else the name of the broken rule
// (reported in the invalid_name warning).
func pathRule(p string) string {
	switch {
	case p == "":
		return "empty"
	case !utf8.ValidString(p):
		return "utf8"
	case len(p) > contract.PathMaxBytes:
		return "pathMaxBytes"
	case strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/"):
		return "slash"
	case !norm.NFC.IsNormalString(p):
		return "nfc"
	}
	for _, r := range p {
		switch {
		case r < 0x20 || r == 0x7f:
			return "control_character"
		case r == '\\':
			return "backslash"
		}
	}
	for _, seg := range strings.Split(p, "/") {
		switch {
		case seg == "":
			return "empty_segment"
		case seg == "." || seg == "..":
			return "dot_segment"
		case len(seg) > contract.SegmentMaxBytes:
			return "segmentMaxBytes"
		}
	}
	return ""
}

// nfc normalizes a local name to NFC (state.md §5.2).
func nfc(s string) string { return norm.NFC.String(s) }

// fold is the case fold of state.md §5.3 (Go strings.ToLower).
func fold(p string) string { return strings.ToLower(p) }

// ruleNames are the spellings of p the path rules compare under f (state.md §5.3): p as spelled,
// fold(p), or on a disk that folds names fold(p) and the disk's key, so ".claude/ſettings.json" is a
// settings file on APFS.
func ruleNames(p string, f contract.RuleFold) []string {
	if f == contract.FoldNone {
		return []string{p}
	}
	if contract.NeedsDiskKey(p, f) {
		if k := contract.DiskKey(p, f); k != fold(p) {
			return []string{fold(p), k}
		}
	}
	return []string{fold(p)}
}

// parentOf is the parent path ("" for top-level entries).
func parentOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// baseOf is the last segment.
func baseOf(p string) string { return path.Base(p) }

// joinPath joins a parent and a name ("" parent = root).
func joinPath(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

// isUnder reports whether p is root or inside root ("" = everything).
func isUnder(p, root string) bool {
	return root == "" || p == root || strings.HasPrefix(p, root+"/")
}

// splitExt splits a base name into stem and last extension (with its dot); a name whose only dot
// is at position 0 (".env") has no extension (state.md §8).
func splitExt(name string) (stem, ext string) {
	i := strings.LastIndexByte(name, '.')
	if i <= 0 {
		return name, ""
	}
	return name[:i], name[i:]
}

// cleanDeviceName reduces a device name to [A-Za-z0-9 _-] and deviceNameMaxChars characters.
func cleanDeviceName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == ' ' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) > contract.DeviceNameMaxChars {
		s = s[:contract.DeviceNameMaxChars]
	}
	if strings.TrimSpace(s) == "" {
		return "device"
	}
	return s
}

// truncateUTF8 cuts s to at most n bytes on a rune boundary.
func truncateUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// conflictName is `<stem> (conflict from <deviceName> <YYYY-MM-DD> <HHMMSS>)<ext>` (state.md §8),
// with ` 2`, ` 3`, … before the closing parenthesis while taken(name) is true, and the stem cut to
// segmentMaxBytes.
func conflictName(base, deviceName string, at time.Time, taken func(string) bool) string {
	stem, ext := splitExt(base)
	dn := cleanDeviceName(deviceName)
	ts := at.UTC().Format("2006-01-02 150405")
	for n := 1; ; n++ {
		suffix := ""
		if n > 1 {
			suffix = " " + strconv.Itoa(n)
		}
		mid := " (conflict from " + dn + " " + ts + suffix + ")"
		s := truncateUTF8(stem, contract.SegmentMaxBytes-len(mid)-len(ext))
		name := truncateUTF8(s+mid+ext, contract.SegmentMaxBytes)
		if taken == nil || !taken(name) {
			return name
		}
	}
}

// copyMark is what the name of a copy has more than its file's (state.md §10.3): conflictName's part, or what a program
// adds to the file it saves through before it renames it (secrets.json.tmp.<pid>.<hex>; `sed -i` on a Mac puts it first).
// backupMark is a backup's or a duplicate's (secrets.json.bak, "secrets copy.json", "secrets (2).json").
var (
	copyMark = regexp.MustCompile(`(?i) \(conflict from [^()/]* [0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{6}(?: [0-9]+)?\)` +
		`|(?:\.tmp(?:[.-][^/]*)?|\.sb-[0-9a-f]+-[^/]*|___jb_(?:tmp|old)___)$|(^|/)\.![0-9]+!`)
	backupMark = regexp.MustCompile(`(?i)\.(?:bak|backup|old|orig|save|[0-9]+)(?:[.-][^/]*)?$` +
		`| (?:- )?\(?(?:copy|[0-9]+)\)?(?: \(?[0-9]+\)?)?|_(?:backup|base|local|remote)_[0-9]+`)
)

// conflictPath is the conflict-copy path of p in the same directory.
func conflictPath(p, deviceName string, at time.Time, taken func(string) bool) string {
	dir := parentOf(p)
	name := conflictName(baseOf(p), deviceName, at, func(n string) bool { return taken != nil && taken(joinPath(dir, n)) })
	return joinPath(dir, name)
}

// copiedFrom is the path whose conflict copy p is by its name, when deviceName made it, else "".
func copiedFrom(p, deviceName string) string {
	name := baseOf(p)
	at := copyMark.FindStringIndex(name)
	if at == nil || !strings.HasPrefix(name[at[0]:], " (conflict from "+cleanDeviceName(deviceName)+" ") {
		return ""
	}
	return joinPath(parentOf(p), name[:at[0]]+name[at[1]:])
}

// tmpPrefix marks the syncer's temp files (ignored by the built-in rules, state.md §10.2).
const tmpPrefix = ".lunafold-tmp-"

// IsTemp reports whether name is a temp file of this package: a write that was cut leaves one.
func IsTemp(name string) bool { return strings.HasPrefix(name, tmpPrefix) }

func tempName() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return tmpPrefix + hex.EncodeToString(b[:])
}

// refComponent makes a device name usable inside a git ref name (no spaces, git check-ref-format).
func refComponent(deviceName string) string {
	return strings.ReplaceAll(cleanDeviceName(deviceName), " ", "-")
}
