package needs

import (
	"strings"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// node is a piece of a YAML file: a text, a mapping, a list, or nothing. An odd one is something that this reader does not
// know: an anchor, an alias, a tag, a text over several lines.
type node struct {
	odd   bool
	text  string
	keys  []string // of a mapping, in order
	vals  map[string]node
	items []node // of a list
}

func (n node) at(key string) node { return n.vals[key] }

// plain is a node that is no mapping, no list and not odd: a text, or nothing.
func (n node) plain() bool { return !n.odd && n.vals == nil && n.items == nil }

// readYAML reads the part of YAML that Compose files are written in, or says that it cannot read the file at all.
func readYAML(b []byte) (n node, ok bool) {
	r := yamlReader{s: strings.TrimPrefix(string(b), "\ufeff")}
	if !utf8.ValidString(r.s) {
		return node{}, false
	}
	for l := range strings.Lines(r.s) {
		if len(l) > machine.ProjectYamlLineMaxBytes { // the reader looks through a line once for each word in it
			return node{}, false
		}
	}
	if r.next() == 0 && strings.TrimRight(r.line(), " \r") == "---" {
		r.at += 3
	}
	if col := r.next(); col >= 0 {
		n = r.block(col, 0)
	}
	return n, !r.bad && r.next() < 0
}

type yamlReader struct {
	s   string
	at  int
	bad bool // the file as a whole cannot be read
}

func (r *yamlReader) rest() string { return r.s[r.at:] }
func (r *yamlReader) line() string { return r.rest()[:lineEnd(r.rest())] }
func (r *yamlReader) fail() node   { r.bad = true; return node{odd: true} }

// next goes to the next thing that is no space and no comment and returns its column, -1 at the end of the file or when the
// file is bad.
func (r *yamlReader) next() int {
	for !r.bad && r.at < len(r.s) {
		switch c := r.s[r.at]; {
		case c == ' ' || c == '\r' || c == '\n':
			r.at++
		case c == '\t':
			// Only a line without anything else may have one in front.
			if strings.TrimSpace(r.line()) != "" && !strings.HasPrefix(strings.TrimSpace(r.line()), "#") {
				r.bad = true
			}
			r.at += len(r.line())
		case c == '#' && (r.at == 0 || strings.IndexByte(" \t\n", r.s[r.at-1]) >= 0):
			r.at += len(r.line())
		default:
			return r.at - strings.LastIndexByte(r.s[:r.at], '\n') - 1
		}
	}
	return -1
}

// ended says whether nothing but a comment is left in the line, and goes to its end.
func (r *yamlReader) ended() bool {
	l := r.line()
	t := strings.TrimLeft(l, " \t\r")
	if t != "" && (t[0] != '#' || len(t) == len(l)) {
		return false
	}
	r.at += len(l)
	return true
}

func dash(s string) bool {
	return strings.HasPrefix(s, "-") && (len(s) == 1 || strings.IndexByte(" \t\r\n", s[1]) >= 0)
}

// block reads the mapping, the list or the value that starts here, in column col.
func (r *yamlReader) block(col, deep int) node {
	if deep > 32 {
		return r.fail()
	}
	if dash(r.rest()) {
		return r.list(col, deep)
	}
	start := r.at
	_, ok := r.key()
	r.at = start
	if !ok {
		return r.value(col-1, deep, false)
	}
	n := node{vals: map[string]node{}}
	for {
		key, ok := r.key()
		if _, twice := n.vals[key]; !ok || twice {
			return r.fail()
		}
		n.keys = append(n.keys, key)
		n.vals[key] = r.value(col, deep, true)
		if c := r.next(); c != col {
			r.bad = r.bad || c > col
			return n
		}
	}
}

func (r *yamlReader) list(col, deep int) node {
	n := node{items: []node{}}
	for {
		r.at++
		l := strings.TrimLeft(r.line(), " ")
		if l == "" || l == "\r" || l[0] == '#' {
			n.items = append(n.items, r.value(col, deep, false))
		} else {
			r.at += len(r.line()) - len(l)
			start := r.at
			_, isKey := r.key()
			r.at = start
			if isKey || dash(l) {
				n.items = append(n.items, r.block(r.next(), deep+1))
			} else {
				n.items = append(n.items, r.value(col, deep, false))
			}
		}
		if c := r.next(); c != col || !dash(r.rest()) {
			r.bad = r.bad || c > col
			return n
		}
	}
}

// key reads "name:" and goes behind the colon. False is a line that does not start with one.
func (r *yamlReader) key() (string, bool) {
	l := strings.TrimRight(r.line(), "\r")
	if l == "" {
		return "", false
	}
	if l[0] == '"' || l[0] == '\'' {
		start := r.at
		name, ok := r.quoted()
		if !ok || r.at-start > len(l) {
			return "", false
		}
		l = r.line()
		r.at += len(l) - len(strings.TrimLeft(l, " ")) + 1
		l = strings.TrimLeft(l, " ")
		return name, strings.HasPrefix(l, ":") && (len(l) == 1 || strings.IndexByte(" \t\r", l[1]) >= 0)
	}
	if strings.IndexByte("&*!|>%@`?{[,]}#", l[0]) >= 0 {
		return "", false
	}
	for i := 0; i < len(l); i++ {
		if l[i] == '#' && l[i-1] == ' ' {
			return "", false
		}
		if l[i] == ':' && (i+1 == len(l) || l[i+1] == ' ' || l[i+1] == '\t') {
			r.at += i + 1
			return strings.TrimRight(l[:i], " "), i > 0
		}
	}
	return "", false
}

// value reads what stands behind a key or a dash whose column is col: in the line, or in the lines below.
func (r *yamlReader) value(col, deep int, ofKey bool) node {
	if l := r.line(); strings.TrimLeft(l, " \t") != l {
		r.at += len(l) - len(strings.TrimLeft(l, " \t"))
	}
	if l := r.line(); strings.TrimSpace(l) == "" || l[0] == '#' {
		r.at += len(l)
		if c := r.next(); c > col || ofKey && c == col && dash(r.rest()) {
			return r.block(c, deep+1)
		}
		return node{}
	}
	switch r.s[r.at] {
	case '&', '*', '!', '|', '>', '%', '@', '`':
		r.skip(col, ofKey)
		return node{odd: true}
	case '"', '\'':
		text, ok := r.quoted()
		if !ok || !r.ended() {
			return r.fail()
		}
		return node{text: text, odd: strings.Contains(text, "\n")}
	case '[', '{':
		n := r.flow(0)
		if !r.ended() {
			return r.fail()
		}
		return n
	}
	text := strings.TrimRight(r.line(), " \t\r")
	if i := strings.Index(text, " #"); i >= 0 {
		text = strings.TrimRight(text[:i], " \t")
	}
	if strings.Contains(text, ": ") || strings.HasSuffix(text, ":") {
		return r.fail()
	}
	r.at += len(r.line())
	if back := r.at; r.next() > col {
		r.at = back
		r.skip(col, false)
		return node{odd: true}
	}
	return node{text: text}
}

// skip goes over the line and all that belong to it: those that are deeper than col, and a list in col itself for a key.
func (r *yamlReader) skip(col int, ofKey bool) {
	for {
		r.at = min(r.at+len(r.line())+1, len(r.s))
		l := r.line()
		t := strings.TrimLeft(l, " ")
		if r.at == len(r.s) || strings.TrimSpace(t) != "" && t[0] != '#' && len(l)-len(t) <= col && !(ofKey && len(l)-len(t) == col && dash(t)) {
			return
		}
	}
}

func (r *yamlReader) quoted() (string, bool) {
	quote := r.s[r.at]
	var b strings.Builder
	for i := r.at + 1; i < len(r.s); i++ {
		c := r.s[i]
		switch {
		case c == quote && quote == '\'' && strings.HasPrefix(r.s[i+1:], "'"):
			i++
		case c == quote:
			r.at = i + 1
			return b.String(), true
		case c == '\\' && quote == '"':
			if i++; i == len(r.s) {
				return "", false
			}
			j := strings.IndexByte(`"\/nt`, r.s[i])
			if j < 0 {
				b.WriteByte('\n') // an escape that this reader does not know makes the text odd
				continue
			}
			c = "\"\\/\n\t"[j]
		}
		b.WriteByte(c)
	}
	return "", false
}

// flow reads [a, b] and {a: b}, over several lines too.
func (r *yamlReader) flow(deep int) node {
	open := r.s[r.at]
	r.at++
	n := node{items: []node{}}
	if open == '{' {
		n = node{vals: map[string]node{}}
	}
	for !r.bad && deep < 32 {
		if r.next() < 0 {
			break
		}
		if r.s[r.at] == open+2 { // ] and } in ASCII
			r.at++
			return n
		}
		key := ""
		if open == '{' {
			k, ok := r.scalar()
			if r.next() < 0 || r.s[r.at] != ':' || !ok || k.odd {
				break
			}
			r.at++
			if key = k.text; r.next() < 0 {
				break
			}
		}
		v, ok := node{}, true
		switch r.s[r.at] {
		case '[', '{':
			v = r.flow(deep + 1)
		case ',', '}': // a key without a value
			ok = open == '{'
		default:
			v, ok = r.scalar()
		}
		if _, twice := n.vals[key]; !ok || twice {
			break
		}
		if open == '{' {
			n.keys = append(n.keys, key)
			n.vals[key] = v
		} else {
			n.items = append(n.items, v)
		}
		if r.next() < 0 || r.s[r.at] != ',' && r.s[r.at] != open+2 {
			break
		}
		if r.s[r.at] == ',' {
			r.at++
		}
	}
	return r.fail()
}

// scalar reads one text inside [ ] or { }.
func (r *yamlReader) scalar() (node, bool) {
	if c := r.s[r.at]; c == '"' || c == '\'' {
		text, ok := r.quoted()
		return node{text: text, odd: strings.Contains(text, "\n")}, ok
	}
	l, n := r.line(), 0
	for n < len(l) && strings.IndexByte(",[]{}", l[n]) < 0 && !(l[n] == ':' && (n+1 == len(l) || strings.IndexByte(" \t,[]{}", l[n+1]) >= 0)) &&
		!(l[n] == '#' && n > 0 && l[n-1] == ' ') {
		n++
	}
	r.at += n
	text := strings.TrimSpace(l[:n])
	return node{text: text, odd: strings.IndexByte("&*!|>%@`", l[0]) >= 0}, n > 0
}
