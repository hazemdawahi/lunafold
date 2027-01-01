// Package envfile reads and writes a project's environment files (.env and its kin, contracts/values.md): it finds them,
// reads them as the dotenv tools do, and joins a computer's file with the values a machine has of its own. No value is
// ever in an error of this package.
package envfile

import (
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Mark is the line above a value that a machine made for itself (values.md §6.3).
const Mark = "# This machine's own value (Lunafold)"

// piece is a stretch of a file: an assignment with all its lines, or one line of anything else.
type piece struct {
	mark string // the Mark line directly above an assignment
	text string // as it stands in the file, line end included
	name string // "" for anything but an assignment
	// value is what a tool reads; it stands at text[from:to], quotes included.
	value    string
	from, to int
	// hidden: the name may be a part of a secret, so nobody gets to see it.
	hidden bool
}

// line is the piece without its line end.
func (p piece) line() string { return strings.TrimRight(p.text, "\r\n") }

// filler is an empty line or a comment.
func (p piece) filler() bool {
	t := strings.TrimSpace(strings.TrimPrefix(p.text, bom))
	return t == "" || t[0] == '#'
}

// File is an environment file, cut into pieces that keep every byte.
type File struct {
	pieces []piece
	// open: a quote or a key starts somewhere that never ends.
	open bool
}

const (
	bom   = "\ufeff"
	blank = " \t\v\f"
	// A key in a file without quotes stands on several lines between these two.
	keyBegin, keyEnd = "-----BEGIN ", "-----END"
)

// head is the start of an assignment as the dotenv package reads one: an optional export, the name, and "=" or ": ".
var head = regexp.MustCompile(`^[ \t\v\f]*(?:export[ \t\v\f]+)?([\w.-]+)(?:[ \t\v\f]*=|:[ \t\v\f])[ \t\v\f]*`)

// Parse reads a file as the dotenv package does (its README and its LINE expression): NAME=value with an optional export; a
// value in single, double or backtick quotes may run over several lines; a comment stands on its own line or after a
// value. One thing differs: a value that starts with -----BEGIN runs to its -----END line. So that no part of a secret
// passes for a name, Names leaves out what stands behind a quote or a key that never ends, and every name without a value:
// the end of a secret in base64 or base32 looks like one.
func Parse(text []byte) File {
	var f File
	s, mark := string(text), ""
	if strings.HasPrefix(s, bom) {
		f.pieces, s = append(f.pieces, piece{text: bom}), s[len(bom):]
	}
	for hidden := false; s != ""; {
		p, open := cut(s)
		s = s[len(p.text):]
		if mark != "" && p.name == "" {
			f.pieces = append(f.pieces, piece{text: mark, hidden: hidden})
			mark = ""
		}
		if strings.TrimSpace(p.text) == Mark {
			mark = p.text
			continue
		}
		p.mark, p.hidden, mark = mark, p.hidden || hidden, ""
		f.pieces = append(f.pieces, p)
		hidden = hidden || open
		f.open = hidden
	}
	if mark != "" {
		f.pieces = append(f.pieces, piece{text: mark})
	}
	return f
}

// cut takes the first piece off s, which starts at the start of a line. open: a quote or a key starts here that never ends.
func cut(s string) (p piece, open bool) {
	m := head.FindStringSubmatchIndex(s)
	if m == nil {
		p.text = s[:nextLine(s, 0)]
		if strings.HasPrefix(strings.TrimLeft(s, blank), keyBegin) {
			p.text, open = keyBlock(s)
		}
		return p, open
	}
	p.name, p.from = s[m[2]:m[3]], m[1]
	stop := lineStop(s, p.from)
	if p.from < stop && strings.IndexByte("'\"`", s[p.from]) >= 0 {
		if end := closing(s, p.from); end > 0 {
			p.to, p.text = end, s[:nextLine(s, end)]
			p.value = strings.ReplaceAll(s[p.from+1:end-1], "\r\n", "\n")
			if s[p.from] == '"' {
				p.value = strings.NewReplacer(`\n`, "\n", `\r`, "\r").Replace(p.value)
			}
			return p, false
		}
		// No end that a tool would take. With another quote of its kind in the same line it is a value like
		// "{"a": "b"}", which dotenv reads to the end of the line.
		open = strings.IndexByte(s[p.from+1:stop], s[p.from]) < 0
	}
	raw, _, _ := strings.Cut(s[p.from:stop], "#")
	raw = strings.TrimRight(raw, blank)
	p.to, p.text, p.value = p.from+len(raw), s[:nextLine(s, p.from)], raw
	if n := len(raw); n > 1 && raw[0] == raw[n-1] && strings.IndexByte("'\"`", raw[0]) >= 0 {
		p.value = raw[1 : n-1]
	}
	if strings.HasPrefix(raw, keyBegin) {
		p.text, open = keyBlock(s)
		p.to = max(p.to, len(strings.TrimRight(p.text, "\r\n"+blank)))
	}
	return p, open
}

// closing returns where the quote that opens at s[i] has ended, 0 when it has no end: at the first quote of its kind
// without a backslash, else at the last one with a backslash, that has nothing but a comment behind it in its line. This
// is what dotenv's expression finds by going back.
func closing(s string, i int) int {
	var ends []int
	for j := i + 1; j < len(s); j++ {
		if s[j] == '\\' && j+1 < len(s) && s[j+1] == s[i] {
			j++
			ends = append(ends, j+1)
		} else if s[j] == s[i] {
			ends = append(ends, j+1)
			break
		}
	}
	for _, end := range slices.Backward(ends) {
		if rest := strings.TrimLeft(s[end:lineStop(s, end)], blank); rest == "" || rest[0] == '#' {
			return end
		}
	}
	return 0
}

// keyBlock takes the lines from the first one of s to the one with -----END. open: there is none, and the piece is the
// first line only.
func keyBlock(s string) (text string, open bool) {
	first := nextLine(s, 0)
	for i := 0; i < len(s); {
		next := nextLine(s, i)
		if strings.Contains(s[i:next], keyEnd) {
			return s[:next], false
		}
		i = next
	}
	return s[:first], true
}

// lineStop is where the line that holds s[i] ends, nextLine where the next one starts: after \n, \r\n or \r.
func lineStop(s string, i int) int {
	if n := strings.IndexAny(s[i:], "\r\n"); n >= 0 {
		return i + n
	}
	return len(s)
}

func nextLine(s string, i int) int {
	i = lineStop(s, i)
	if strings.HasPrefix(s[i:], "\r\n") {
		return i + 2
	}
	return min(i+1, len(s))
}

// bytes is the file as it was read, or as its pieces were changed.
func (f File) bytes() []byte {
	var b strings.Builder
	for _, p := range f.pieces {
		b.WriteString(p.mark + p.text)
	}
	return []byte(b.String())
}

// last is where the assignment stands that counts for each name: the last one.
func (f File) last() map[string]int {
	at := map[string]int{}
	for i, p := range f.pieces {
		if p.name != "" {
			at[p.name] = i
		}
	}
	return at
}

// Names are the names of the file's values that may be shown, each once, in the file's order.
func (f File) Names() []string {
	var out []string
	seen := map[string]bool{"": true}
	for _, p := range f.pieces {
		if !p.hidden && !seen[p.name] && strings.Trim(p.value, "=") != "" {
			out, seen[p.name] = append(out, p.name), true
		}
	}
	return out
}

// Get is the value that a tool reads for the name.
func (f File) Get(name string) (value string, ok bool) {
	i, ok := f.last()[name]
	if !ok {
		return "", false
	}
	return f.pieces[i].value, true
}

// Open reports whether a quote or a key starts in the file and never ends: nobody knows then which names stand behind it.
func (f File) Open() bool { return f.open }

// Listed are the names that may reach the router (values.md §4.1): those in a variable's usual form, sorted, each once,
// at most ValueNamesMax.
func Listed(names []string) []string {
	out := []string{}
	for _, n := range names {
		if contract.IsValueName(n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	return out[:min(len(out), contract.ValueNamesMax)]
}
