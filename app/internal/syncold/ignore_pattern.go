package sync

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// pattern is one gitignore-syntax line compiled to a regular expression over the path relative
// to its domain (the directory of the file that holds it).
type pattern struct {
	domain  string // "" = space root
	negate  bool
	dirOnly bool
	re      *regexp.Regexp
	// anchored patterns match the whole relative path; others only the last segment.
	anchored bool
}

// parsePatterns parses a gitignore-style file: blank lines and # comments skipped, \# and \!
// escapes, trailing spaces trimmed unless escaped.
func parsePatterns(data []byte, domain string) []pattern {
	var out []pattern
	for _, line := range ruleLines(data) {
		if p, ok := compilePattern(line, domain); ok {
			out = append(out, p)
		}
	}
	return out
}

// ruleLines are the lines of a rule file without the byte order mark that some editors put first (git
// leaves it out too), in NFC like the paths they are compared with.
func ruleLines(data []byte) []string {
	lines := strings.Split(nfc(strings.TrimPrefix(string(data), "\ufeff")), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

// parseKeyed parses data like parsePatterns, each pattern line and the domain under ignoreKey. diff
// holds both forms (keyed and as parsePatterns compiles it) of each line that is not its own key, or
// of every line when the domain is not.
func parseKeyed(data []byte, domain string, f contract.RuleFold) (out, diff []pattern) {
	kd := ignoreKey(domain, f)
	for _, line := range ruleLines(data) {
		if t := trimTrailingSpaces(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		k := strings.ReplaceAll(ignoreKey(line, f), "[:upper:]", "[:lower:]") // a key has no capitals
		p, ok := compilePattern(k, kd)
		if ok {
			out = append(out, p)
		}
		if k == line && kd == domain {
			continue
		}
		if ok {
			diff = append(diff, p)
		}
		if s, ok := compilePattern(line, domain); ok {
			diff = append(diff, s)
		}
	}
	return out, diff
}

// compilePattern compiles one line; ok is false for blank lines, comments and invalid globs.
func compilePattern(line, domain string) (pattern, bool) {
	line = trimTrailingSpaces(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return pattern{}, false
	}
	p := pattern{domain: domain}
	switch {
	case strings.HasPrefix(line, "!"):
		p.negate = true
		line = line[1:]
	case strings.HasPrefix(line, `\!`), strings.HasPrefix(line, `\#`):
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") && !strings.HasSuffix(line, `\/`) {
		p.dirOnly = true
		line = strings.TrimRight(line, "/")
	}
	if line == "" {
		return pattern{}, false
	}
	p.anchored = strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	expr, ok := globToRegexp(line, p.anchored)
	if !ok {
		return pattern{}, false
	}
	re, err := regexp.Compile("^" + expr + "$")
	if err != nil {
		return pattern{}, false
	}
	p.re = re
	return p, true
}

// mustPatterns compiles built-in patterns (no comment handling: "#*#" is a pattern here).
func mustPatterns(lines ...string) []pattern {
	var out []pattern
	for _, l := range lines {
		p := pattern{}
		if strings.HasSuffix(l, "/") {
			p.dirOnly = true
			l = strings.TrimSuffix(l, "/")
		}
		p.anchored = strings.Contains(l, "/")
		l = strings.TrimPrefix(l, "/")
		expr, ok := globToRegexp(l, p.anchored)
		if !ok {
			panic("sync: invalid built-in pattern " + l)
		}
		p.re = regexp.MustCompile("^" + expr + "$")
		out = append(out, p)
	}
	return out
}

func trimTrailingSpaces(s string) string {
	for strings.HasSuffix(s, " ") && !strings.HasSuffix(s, `\ `) {
		s = s[:len(s)-1]
	}
	return s
}

// globToRegexp converts a gitignore glob. In anchored patterns "**/" (leading or after a slash)
// matches zero or more directories and a trailing "/**" everything inside; elsewhere "**" is "*".
func globToRegexp(g string, anchored bool) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(g); {
		c := g[i]
		switch {
		case anchored && strings.HasPrefix(g[i:], "**/") && (i == 0 || g[i-1] == '/'):
			b.WriteString("(?:.*/)?")
			i += 3
		case anchored && g[i:] == "**" && i > 0 && g[i-1] == '/':
			b.WriteString(".*")
			i += 2
		case c == '*':
			for i < len(g) && g[i] == '*' {
				i++
			}
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
			i++
		case c == '[':
			cls, n, ok := bracket(g[i:])
			if !ok {
				b.WriteString(regexp.QuoteMeta("["))
				i++
				continue
			}
			b.WriteString(cls)
			i += n
		case c == '\\' && i+1 < len(g):
			b.WriteString(regexp.QuoteMeta(g[i+1 : i+2]))
			i += 2
		default:
			b.WriteString(regexp.QuoteMeta(g[i : i+1]))
			i++
		}
	}
	return b.String(), true
}

// posixClasses are the characters of git's named classes, such as [[:digit:]], without the slash.
var posixClasses = map[string]string{"alnum": "0-9A-Za-z", "alpha": "A-Za-z", "blank": `\t `, "cntrl": `\x00-\x1f\x7f`,
	"digit": "0-9", "graph": "!-.0-~", "lower": "a-z", "print": " -.0-~", "punct": "!-.:-@\\[-`{-~", "space": `\t-\r `,
	"upper": "A-Z", "xdigit": "0-9A-Fa-f"}

// bracket converts a [...] class; it never matches "/".
func bracket(s string) (string, int, bool) {
	i := 1
	var b strings.Builder
	b.WriteString("[")
	if i < len(s) && (s[i] == '!' || s[i] == '^') {
		b.WriteString("^/")
		i++
	}
	first := true
	for i < len(s) {
		c := s[i]
		if c == ']' && !first {
			b.WriteString("]")
			return b.String(), i + 1, true
		}
		first = false
		switch c {
		case '\\':
			if i+1 < len(s) {
				b.WriteString(regexp.QuoteMeta(s[i+1 : i+2]))
				i += 2
				continue
			}
		case '[', ']', '^':
			if class, _, _ := strings.Cut(strings.TrimPrefix(s[i:], "[:"), ":]"); posixClasses[class] != "" {
				b.WriteString(posixClasses[class])
				i += len("[:" + class + ":]")
				continue
			}
			b.WriteByte('\\')
			b.WriteByte(c)
			i++
			continue
		}
		b.WriteByte(c)
		i++
	}
	return "", 0, false
}

// match reports whether the pattern matches p (relative to the space root). The result is only
// meaningful when it matched; negate tells include from exclude.
func (p pattern) match(rel string, isDir bool) bool {
	if p.dirOnly && !isDir {
		return false
	}
	if p.domain != "" {
		if !strings.HasPrefix(rel, p.domain+"/") {
			return false
		}
		rel = rel[len(p.domain)+1:]
	}
	if !p.anchored {
		rel = baseOf(rel)
	}
	return p.re.MatchString(rel)
}

// GitIgnores reports whether the .gitignore files between root and the folder rel (relative to root, with "/") ignore
// rel or a folder above it. It reads only those files: not .git/info/exclude or the owner's own ignore file, and not
// the index, so a folder it calls ignored can still hold files that git tracks. In doubt it says no: for a name outside
// ASCII, which git compares by its bytes, and for a .gitignore that is too large or no file. Git follows no linked one.
func GitIgnores(root, rel string) bool {
	if !printableASCII.MatchString(rel) {
		return false
	}
	var ps []pattern
	dir := ""
	for _, seg := range strings.Split(rel, "/") {
		p := filepath.Join(root, filepath.FromSlash(dir), ".gitignore")
		if st, err := os.Lstat(p); err == nil && st.Mode()&fs.ModeSymlink == 0 {
			if !st.Mode().IsRegular() || st.Size() > contract.TrustFileMaxBytes {
				return false
			}
			if data, err := os.ReadFile(p); err == nil {
				ps = append(ps, gitPatterns(data, dir)...)
			}
		}
		if dir != "" {
			dir += "/"
		}
		dir += seg
		if lastMatch(ps, dir, true) == 1 {
			return true
		}
	}
	return false
}

var (
	printableASCII = regexp.MustCompile(`^[ -~]*$`)
	// plainGlob has no backslash, and no class but one of letters and digits.
	plainGlob = regexp.MustCompile(`^(?:[ -Z\]-~]|\[\w+\])*$`)
	// wholeStars is a "**" that stands for folders in every version of git.
	wholeStars = regexp.MustCompile(`(?:^|/)\*\*/|[^/]/\*\*$`)
	anything   = regexp.MustCompile(``)
)

// gitPatterns parses a .gitignore for GitIgnores, where a folder that git does not ignore must not count as ignored. A line
// that globToRegexp and every version of git read alike counts as it stands, and one with "!" in every case, since git goes by
// the disk. Any other line ignores nothing here, or with "!" takes back all that is above it.
func gitPatterns(data []byte, dir string) (out []pattern) {
	for line := range strings.SplitSeq(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line, _, _ = strings.Cut(strings.TrimSuffix(line, "\r"), "\x00")
		line = strings.TrimRight(line, " ")
		if strings.HasSuffix(line, "//") { // git takes one slash off, and no path ends with the other
			continue
		}
		glob, back := strings.CutPrefix(strings.TrimSuffix(line, "/"), "!")
		alike := plainGlob.MatchString(glob) &&
			(!strings.Contains(glob, "/") || !strings.Contains(wholeStars.ReplaceAllString(glob, "/"), "**"))
		if p, ok := compilePattern(line, dir); ok && alike {
			if back {
				p.re = regexp.MustCompile("(?i)" + p.re.String())
			}
			out = append(out, p)
		} else if back && !alike {
			out = append(out, pattern{negate: true, re: anything})
		}
	}
	return out
}

// lastMatch returns the decision of the last matching pattern: 1 exclude, -1 include, 0 none.
func lastMatch(ps []pattern, rel string, isDir bool) int {
	for i := len(ps) - 1; i >= 0; i-- {
		if ps[i].match(rel, isDir) {
			if ps[i].negate {
				return -1
			}
			return 1
		}
	}
	return 0
}
