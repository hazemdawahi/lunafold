package agentstate

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The paths of a PC in what an agent writes (contracts/DECISIONS.md D-858, state.md §15.2). Everything here is plain
// text work and runs on every system. Nothing calls it yet.

// pathStyle is how a PC writes a path back.
type pathStyle int

const (
	withBackslash pathStyle = iota
	withSlash               // a shell command in a settings file runs in Git Bash
)

// windowsPathStyle is the style of one text in a file. What people and tools typed and read gets \, and so do the two
// setup texts that work with nothing else: a permission rule for the PowerShell tool is compared with the command as it
// is typed, and cmd takes a / for the start of a switch.
func windowsPathStyle(logicalPath, text string) pathStyle {
	folder, _, _ := strings.Cut(logicalPath, "/")
	program, _, _ := strings.Cut(text, " ")
	if folder == "sessions" || folder == "history" || strings.HasPrefix(text, "PowerShell(") ||
		strings.EqualFold(program, "cmd") || strings.EqualFold(program, "cmd.exe") {
		return withBackslash
	}
	return withSlash
}

// windowsPaths finds the folders of one PC in a text, in every spelling, and writes them back in one.
type windowsPaths struct {
	folders []knownFolder     // longest first
	paths   map[string]string // token -> the configured path as C:\...
}

// knownFolder is a folder whose path a token replaces.
type knownFolder struct {
	path  string // as C:\...
	token string
	in    string // the folder below the token's own, as /shop/web, else ""
	rank  int    // of two with the same path the lower one: spaces, config folder, temp folder, home, sessionFolder
}

// sessionFolder is the rank of what withFolder adds.
const sessionFolder = 4

// newWindowsPaths builds the table of profile. others gives more spellings of a path (real, long, short); nil: none.
// The map is Tokenizer.paths.
func newWindowsPaths(profile contract.PathProfile, others func(path string) []string) (*windowsPaths, map[string]string, error) {
	var folders []knownFolder
	for _, id := range slices.Sorted(maps.Keys(profile.Spaces)) {
		if id == "" || strings.Contains(id, "@") {
			return nil, nil, contract.Errorf(contract.CodeInvalidRequest, "path profile: invalid space id %q", id)
		}
		folders = append(folders, knownFolder{path: profile.Spaces[id], token: contract.PathTokenSpace(id)})
	}
	folders = append(folders,
		knownFolder{path: profile.ClaudeConfigDir, token: contract.PathTokenClaudeConfig, rank: 1},
		knownFolder{path: profile.TmpRoot, token: contract.PathTokenTmp, rank: 2},
		knownFolder{path: profile.Home, token: contract.PathTokenHome, rank: 3})
	w := &windowsPaths{paths: map[string]string{}}
	for _, f := range folders {
		if f.path == "" {
			continue
		}
		p, ok := cleanWindows(f.path)
		if !ok {
			return nil, nil, contract.Errorf(contract.CodeInvalidRequest, "path profile: %s is not on a drive: %q", f.token, f.path)
		}
		if len(p) == len(`C:\`) {
			return nil, nil, contract.Errorf(contract.CodeInvalidRequest, "path profile: %s is the root directory", f.token)
		}
		f.path = p
		w.paths[f.token] = p
		w.folders = append(w.folders, f)
	}
	if others != nil {
		configured := w.folders
		for _, f := range configured {
			for _, o := range others(f.path) {
				o, ok := cleanWindows(o)
				if !ok || len(o) == len(`C:\`) {
					continue
				}
				// A folder inside f has the other spelling too, also when it is not there yet: %TEMP% is
				// C:\Users\JOHNSM~1\AppData\Local\Temp for C:\Users\John Smith.
				for _, in := range configured {
					if rest, ok := cutWindowsFolder(in.path, f.path); ok {
						in.path = o + rest
						w.folders = append(w.folders, in)
					}
				}
			}
		}
	}
	w.folders = folderTable(w.folders)
	return w, w.paths, nil
}

// folderTable sorts folders, longest first, and keeps one of each path: the lowest rank, and of the same rank the first.
func folderTable(folders []knownFolder) []knownFolder {
	slices.SortStableFunc(folders, func(a, b knownFolder) int {
		return cmp.Or(len(b.path)-len(a.path), a.rank-b.rank)
	})
	seen := map[string]bool{}
	return slices.DeleteFunc(folders, func(f knownFolder) bool {
		key := []byte(f.path)
		for i, c := range key {
			key[i] = asciiLower(c)
		}
		was := seen[string(key)]
		seen[string(key)] = true
		return was
	})
}

// withFolder is w with a session's folder in it, as the person typed it and as it is on the disk, and the folders between
// it and the known one. Windows opens C:\dev\myapp when the disk has MyApp, and a program there keeps the typed letters. A
// server has MyApp alone, so a text gets the disk's letters, or for a link the folder that it leads to. A folder that is
// in the table is also found whole in a sentence, whatever spaces it has.
func (w *windowsPaths) withFolder(cwd string, canonical func(string) string) *windowsPaths {
	typed, ok := cleanWindows(cwd)
	if !ok {
		return w
	}
	disk := typed
	if c, ok := cleanWindows(canonical(typed)); ok {
		disk = c
	}
	for _, dir := range []string{disk, typed} { // a link can lead out of every known folder
		for _, f := range w.folders {
			rest, inside := cutWindowsFolder(dir, f.path)
			if !inside || f.rank == sessionFolder {
				continue
			}
			var list []knownFolder
			for _, p := range []string{typed, disk, w.paths[f.token] + rest} {
				for in := norm.NFC.String(strings.ReplaceAll(rest, `\`, "/")); ; {
					list = append(list, knownFolder{p, f.token, in, sessionFolder})
					above, end := strings.LastIndexByte(p, '\\'), strings.LastIndexByte(in, '/')
					if end <= 0 || !strings.EqualFold(p[above+1:], in[end+1:]) {
						break // the known folder is next, or p has a link or a short name here
					}
					p, in = p[:above], in[:end]
				}
			}
			return &windowsPaths{folders: folderTable(append(list, w.folders...)), paths: w.paths}
		}
	}
	return w
}

// tokenize replaces each known folder by its token, and each \ of the path behind it by /. s is escaped already.
func (w *windowsPaths) tokenize(s string) string {
	var b *strings.Builder
	last := 0
	for i := 0; i < len(s); i++ {
		n, stored, seps := w.match(s, i)
		if n == 0 {
			continue
		}
		if b == nil {
			b = &strings.Builder{}
			b.Grow(len(s))
		}
		end := i + n + w.pathEnd(lastByte(s[:i]), s[i+n:], seps)
		b.WriteString(s[last:i])
		b.WriteString(stored)
		b.WriteString(strings.ReplaceAll(s[i+n:end], `\`, "/"))
		last, i = end, end-1
	}
	if b == nil {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// write is a path token as this PC writes it, with as much of rest, the text behind it, as it takes along. before is the
// text in front of it as it is written. Of C:\, C:/ and /c/ the path gets the first one in which tokenize finds its end
// where the stored text has it: a \ behind it, which another computer stored, is none of its separators.
func (w *windowsPaths) write(token, before, rest string, style pathStyle) (text string, used int) {
	p, ok := w.paths[token]
	if !ok {
		return token, 0
	}
	if behindFile(before) {
		return inAddress(p), 0
	}
	for _, f := range w.folders {
		if f.token == token && len(f.in) > used && strings.HasPrefix(rest, f.in) && endsName(rest, len(f.in)) {
			used = len(f.in)
		}
	}
	p += strings.ReplaceAll(rest[:used], "/", `\`)
	rest = rest[used:]
	prev := lastByte(before)
	end := w.pathEnd(prev, rest, sepSlash)
	slashes := strings.ReplaceAll(p, `\`, "/")
	switch {
	case isWinSep(prev): // Read(//c/Users/alice/dev/**), a permission rule
	case style == withBackslash && w.pathEnd(prev, rest, sepAny) == end:
		return p + strings.ReplaceAll(rest[:end], "/", `\`), used + end
	case w.pathEnd(prev, rest, sepNoEscape) == end, isPathChar(prev), behindDrive(before): // where no /c/ is found
		return slashes, used
	}
	return "/" + strings.ToLower(p[:1]) + slashes[2:], used
}

// separators are the characters between the names of a path, which depend on how it is written.
type separators int

const (
	sepAny      separators = iota // C:\Users\alice: \ and /
	sepNoEscape                   // C:/Users/alice: also \, but not in front of a sign, where it is an escape: post-\[id\]
	sepSlash                      // /c/Users/alice, an address, and every stored text: / alone
)

// at reports whether the \ or / that s has at k is a separator.
func (seps separators) at(s string, k int) bool {
	switch {
	case s[k] == '/' || seps == sepAny:
		return true
	case seps == sepNoEscape:
		return k+1 == len(s) || strings.IndexByte("[](){}*?!#$&;", s[k+1]) < 0
	}
	return false
}

// match returns the length of the known folder that text has at i, in any spelling, what is stored for it, and the
// separators of the path behind it; 0 for none.
func (w *windowsPaths) match(text string, i int) (n int, stored string, seps separators) {
	s := text[i:]
	if len(s) < len(`C:\x`) {
		return 0, "", 0
	}
	head, gitBash := 0, false
	switch prev := lastByte(text[:i]); {
	case isLetter(s[0]) && s[1] == ':': // C:\ and C:/
		if isLetter(prev) || isDigit(prev) || isWinSep(prev) {
			return 0, "", 0
		}
	case s[0] == '/' && isLetter(s[1]) && s[2] == '/': // /c/, as Git Bash writes it
		if isPathChar(prev) || behindDrive(text[:i]) {
			return 0, "", 0
		}
		gitBash = true
	case s[0] == '/' && isLetter(s[1]) && behindFile(text[:i]): // file:///C:/ and file:///c%3A/
		for _, f := range w.folders {
			if n := cutAddress(s[1:], f.path); n > 0 && endsName(s, n+1) {
				return n + 1, f.token + inAddress(f.in), sepSlash
			}
		}
		return 0, "", 0
	case isWinSep(s[0]) && isWinSep(s[1]) && s[2] == '?' && isWinSep(s[3]): // \\?\C:\
		if isLetter(prev) || isDigit(prev) || isWinSep(prev) {
			return 0, "", 0
		}
		head = 4
	default:
		return 0, "", 0
	}
	for _, f := range w.folders {
		n := head + len(f.path)
		if !hasWindowsPrefix(s[head:], f.path, gitBash) || !endsName(s, n) {
			continue
		}
		switch {
		case gitBash:
			seps = sepSlash
		case !strings.Contains(s[:n], `\`):
			seps = sepNoEscape
		}
		return n, f.token + f.in, seps
	}
	return 0, "", 0
}

// hasWindowsPrefix compares without regard to the case of A to Z. gitBash: s begins with /c for the drive C:, and has only /.
func hasWindowsPrefix(s, p string, gitBash bool) bool {
	if len(s) < len(p) {
		return false
	}
	for i := 0; i < len(p); i++ {
		switch {
		case gitBash && i == 0: // the / of /c, which stands where the letter is
		case gitBash && i == 1:
			if asciiLower(s[1]) != asciiLower(p[0]) {
				return false
			}
		case p[i] == '\\':
			if s[i] != '/' && (gitBash || s[i] != '\\') {
				return false
			}
		case asciiLower(s[i]) != asciiLower(p[i]):
			return false
		}
	}
	return true
}

// endsName reports whether the name that ends in s before n goes no further.
func endsName(s string, n int) bool { return n == len(s) || !isPathChar(s[n]) }

func lastByte(s string) byte {
	if s == "" {
		return 0
	}
	return s[len(s)-1]
}

// behindFile: an address follows, file:///C:/Users/alice.
func behindFile(before string) bool {
	const scheme = "file://"
	return len(before) >= len(scheme) && strings.EqualFold(before[len(before)-len(scheme):], scheme)
}

// behindDrive: before ends with a drive, so that the /c/ behind it is a folder of that drive: D:/c/Users/alice. The r of
// /r:/c/Users/alice is a switch.
func behindDrive(before string) bool {
	drive, ok := strings.CutSuffix(before, ":")
	if !ok || !isLetter(lastByte(drive)) {
		return false
	}
	drive = drive[:len(drive)-1]
	return !isPathChar(lastByte(drive)) && !isWinSep(lastByte(drive)) || behindFile(strings.TrimSuffix(drive, "/"))
}

// inAddress is a path as it stands in an address (state.md §15.2), with a / in front of its drive.
func inAddress(p string) string {
	var b strings.Builder
	if p != "" && p[0] != '/' {
		b.WriteByte('/')
	}
	for i := range len(p) {
		switch c := p[i]; {
		case c == '\\':
			b.WriteByte('/')
		case c <= ' ', c > 0x7E, strings.IndexByte("\"#%<>?`{}", c) >= 0:
			fmt.Fprintf(&b, "%%%02X", c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// cutAddress returns how much of s, an address behind its file:///, is the folder p, 0 for none. Programs differ in what
// they write as %XX: VS Code has c%3A.
func cutAddress(s, p string) int {
	k := 0
	for i := range len(p) {
		if k == len(s) {
			return 0
		}
		c, n := s[k], 1
		if c == '%' && k+2 < len(s) && hexVal(s[k+1]) >= 0 && hexVal(s[k+2]) >= 0 {
			c, n = byte(hexVal(s[k+1])<<4|hexVal(s[k+2])), 3
		}
		if p[i] == '\\' && c != '/' || p[i] != '\\' && asciiLower(c) != asciiLower(p[i]) {
			return 0
		}
		k += n
	}
	return k
}

// pathEnd returns how much of rest, the text right behind a known folder, belongs to its path. A token there counts as the
// folder it stands for: so the end is the same in the stored text and in the written one. Behind a quote the path goes to
// the closing quote, and a text that is one path goes to its end; when something is in the way there, the path ends as in
// a sentence.
func (w *windowsPaths) pathEnd(before byte, rest string, seps separators) int {
	if rest == "" || !isWinSep(rest[0]) || !seps.at(rest, 0) {
		return 0
	}
	if before == 0 || isQuote(before) {
		if end, whole := w.walk(rest, before, true, seps); whole {
			return end
		}
	}
	end, _ := w.walk(rest, 0, false, seps)
	return end
}

// walk goes along a path. whole: it may have spaces and wildcards, up to the quote closing, or to the end of the text
// when that is 0; the second result says whether it got there.
func (w *windowsPaths) walk(rest string, closing byte, whole bool, seps separators) (int, bool) {
	name := 0 // where the name begins that k is in
	for k := 0; k < len(rest); k++ {
		switch c := rest[k]; {
		case isQuote(c) && (!whole || closing == 0 || c == closing):
			return k, whole && c == closing
		case k > 0 && w.stops(rest, k):
			return k, false
		case isWinSep(c):
			if w.loose(rest, k) {
				return k, whole && closing != 0 && rest[k+1] == closing
			}
			if !seps.at(rest, k) {
				return k, false
			}
			name = k + 1
		case !whole && (c == '*' || c == '?'), c == ' ' && !w.goesOn(rest, k+1, whole, seps),
			c == ' ' && whole && closing == 0 && endsFile(rest[name:k], rest[k+1:]):
			return k, false
		}
	}
	return len(rest), whole && closing == 0
}

// stops: the byte at k is in no name, or another known folder or a token begins there.
func (w *windowsPaths) stops(s string, k int) bool {
	c := s[k]
	if c < 0x20 || c == 0x7F || strings.IndexByte("<>:|", c) >= 0 || strings.HasPrefix(s[k:], tokenPrefix) {
		return true
	}
	n, _, _ := w.match(s, k)
	return n > 0
}

// loose: the separator at k has none of the path behind it. It stays as it is in both directions: in a program text \" and
// "\ " are a quote and a space, and \\ is one \.
func (w *windowsPaths) loose(s string, k int) bool {
	if k+1 == len(s) {
		return false
	}
	if n := s[k+1]; !isWinSep(n) && n != ' ' && !isQuote(n) {
		return false
	}
	n, _, _ := w.match(s, k+1)
	return n == 0
}

// goesOn: the word that begins at k belongs to the path before the space. In a sentence it has a separator inside.
func (w *windowsPaths) goesOn(s string, k int, whole bool, seps separators) bool {
	if whole {
		return k == len(s) || !isWinSep(s[k])
	}
	for j := k; j < len(s); j++ {
		switch c := s[j]; {
		case c == ' ', c == '*', c == '?', isQuote(c), w.stops(s, j):
			return false
		case isWinSep(c):
			return j > k && seps.at(s, j) && !w.loose(s, j)
		}
	}
	return false
}

// endsFile: a text that begins with a path goes on in other words behind the space after name: the name has an extension
// (User.php should be, but not Acme.NET or v1.2), or an option comes (check --all).
func endsFile(name, behind string) bool {
	if len(behind) > 1 && behind[0] == '-' && behind[1] != ' ' {
		return true
	}
	ext := name[strings.LastIndexByte(name, '.')+1:]
	return ext != name && strings.Trim(ext, "abcdefghijklmnopqrstuvwxyz0123456789") == "" && ext != "" && !isDigit(ext[0])
}

func isLetter(c byte) bool { return asciiLower(c) >= 'a' && asciiLower(c) <= 'z' }
func isWinSep(c byte) bool { return c == '\\' || c == '/' }

func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// cleanWindows is a path on a drive as C:\Users\alice: a capital letter, \, nothing doubled, no \ at the end but the
// root's. ok is false for every other path.
func cleanWindows(p string) (clean string, ok bool) {
	p = strings.ReplaceAll(p, `\`, "/")
	p = strings.TrimPrefix(p, "//?/")
	if len(p) < 3 || !isLetter(p[0]) || p[1] != ':' || p[2] != '/' {
		return "", false
	}
	return strings.ToUpper(p[:1]) + ":" + strings.ReplaceAll(path.Clean(p[2:]), "/", `\`), true
}

// cutWindowsFolder cuts the folder root off the front of p, both from cleanWindows. rest begins with \ or is "".
func cutWindowsFolder(p, root string) (rest string, in bool) {
	ps, rs := strings.Split(p, `\`), strings.Split(strings.TrimSuffix(root, `\`), `\`)
	if len(ps) < len(rs) || !strings.EqualFold(strings.Join(ps[:len(rs)], `\`), strings.Join(rs, `\`)) {
		return "", false
	}
	return strings.TrimPrefix(p, strings.Join(ps[:len(rs)], `\`)), true
}

// windowsSpaceOf is SpaceOf on a PC. canonical gives a path with the disk's own letters (canonicalPath); nil: none.
func windowsSpaceOf(spaces map[string]string, cwd string, canonical func(string) string) (spaceID, rel string, ok bool) {
	forms := func(p string) (out []string) {
		if canonical != nil {
			if c, ok := cleanWindows(canonical(p)); ok {
				out = append(out, c)
			}
		}
		if c, ok := cleanWindows(p); ok {
			out = append(out, c)
		}
		return out
	}
	longest := 0
	for _, dir := range forms(cwd) { // the disk's letters first, so that rel has them
		for id, root := range spaces {
			for _, r := range forms(root) {
				rest, in := cutWindowsFolder(dir, r)
				if in && (len(r) > longest || len(r) == longest && id < spaceID) {
					longest, spaceID = len(r), id
					rel = norm.NFC.String(strings.ReplaceAll(strings.TrimPrefix(rest, `\`), `\`, "/"))
				}
			}
		}
		if longest > 0 {
			return spaceID, rel, true
		}
	}
	return "", "", false
}

// transformJSONKeys is transformJSON, but no two keys of one object become the same: .claude.json can name one project as
// c:/dev/shop and as C:/dev/shop. Of these the one changes that back, the way back, writes, so that no two are the same
// there either; when it writes none of them, the first. The others stay as they are.
func transformJSONKeys(data []byte, fn, back func(string) string) ([]byte, bool) {
	spans, ok := scanJSON(data)
	if !ok {
		return data, false
	}
	stay := make([]bool, len(spans))
	var open []map[string]int // which span has each new key, for each object around; nil for a list
	last := 0
	for i, sp := range spans {
		for _, c := range data[last:sp.start] {
			switch c {
			case '{':
				open = append(open, map[string]int{})
			case '[':
				open = append(open, nil)
			case '}', ']':
				open = open[:len(open)-1]
			}
		}
		last = sp.end
		if !bytes.HasPrefix(bytes.TrimLeft(data[last:], " \t\r\n"), []byte(":")) {
			continue
		}
		old := decodeJSONString(data[sp.start:sp.end], sp.escaped)
		key, keys := fn(old), open[len(open)-1]
		first, taken := keys[key]
		if taken && back(key) != old {
			stay[i] = true
			continue
		}
		if taken {
			stay[first] = true
		}
		keys[key] = i
	}
	i := -1
	return transformJSON(data, func(s string) string { // once for each span, in order
		if i++; stay[i] {
			return s
		}
		return fn(s)
	})
}

// rewindPaths gives the relative paths in line the separator sep, if line is a rewind record of Claude Code: "/" in what is
// stored, `\` on a PC. The agent joins them to the session's folder. A whole path there is left to tokenize and write.
func rewindPaths(line []byte, sep string) []byte {
	if !bytes.Contains(line, []byte(`"file-history-`)) {
		return line
	}
	var rec struct {
		Type         string `json:"type"`
		TrackingPath string `json:"trackingPath"`
		Snapshot     struct {
			Files map[string]json.RawMessage `json:"trackedFileBackups"`
		} `json:"snapshot"`
	}
	if json.Unmarshal(line, &rec) != nil || !strings.HasPrefix(rec.Type, "file-history-") {
		return line
	}
	other := strings.NewReplacer(`\`, sep, "/", sep)
	out, _ := transformJSON(line, func(s string) string {
		_, file := rec.Snapshot.Files[s]
		if !file && s != rec.TrackingPath || s == "" || isWinSep(s[0]) || strings.HasPrefix(s, tokenPrefix) || len(s) > 1 && s[1] == ':' {
			return s
		}
		to := other.Replace(s)
		if _, taken := rec.Snapshot.Files[to]; taken {
			return s
		}
		return to
	})
	return out
}
