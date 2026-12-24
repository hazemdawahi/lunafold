package needs

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Table is what a TOML file says, by path, its parts joined by a zero byte: a string without its quotes, another value as
// it stands, "" for a table or an array. What is in an array has its place as the last part.
type Table map[string]string

func (t Table) Get(path ...string) string { return t[strings.Join(path, "\x00")] }

func (t Table) Has(path ...string) bool {
	_, ok := t[strings.Join(path, "\x00")]
	return ok
}

// List returns the texts of an array.
func (t Table) List(path ...string) (all []string) {
	for i := 0; ; i++ {
		v, ok := t[strings.Join(append(path[:len(path):len(path)], strconv.Itoa(i)), "\x00")]
		if !ok {
			return all
		}
		all = append(all, v)
	}
}

// ReadTOML reads a whole file or says that it cannot.
func ReadTOML(b []byte) (t Table, ok bool) {
	r := tomlReader{s: strings.TrimPrefix(string(b), "\ufeff"), out: Table{}, lists: map[string]int{}}
	if !utf8.ValidString(r.s) {
		return nil, false
	}
	head := ""
	for r.blank(true); r.s != ""; r.blank(true) {
		if list := r.eat("[["); list || r.eat("[") {
			key, ok := r.key("")
			if !ok || !r.eat("]") || list && !r.eat("]") {
				return nil, false
			}
			head = key
			if list {
				head += "\x00" + strconv.Itoa(r.lists[key])
				r.lists[key]++
			}
			r.out[head] = ""
		} else if !r.pair(head, 0) {
			return nil, false
		}
		if r.blank(false); r.s != "" && r.s[0] != '\n' {
			return nil, false
		}
	}
	return r.out, true
}

type tomlReader struct {
	s     string // what is left
	out   Table
	lists map[string]int
}

func (r *tomlReader) eat(p string) (ok bool) {
	r.s, ok = strings.CutPrefix(r.s, p)
	return ok
}

// blank skips spaces and a comment, and line ends too when lines is set.
func (r *tomlReader) blank(lines bool) {
	for {
		r.s = strings.TrimLeft(r.s, " \t\r")
		if strings.HasPrefix(r.s, "#") {
			r.s = r.s[lineEnd(r.s):]
		}
		if !lines || !r.eat("\n") {
			return
		}
	}
}

func lineEnd(s string) int {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return i
	}
	return len(s)
}

func bare(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// key reads a dotted key below a path and notes the tables that it names.
func (r *tomlReader) key(path string) (string, bool) {
	for {
		r.blank(false)
		part, ok := "", false
		if strings.HasPrefix(r.s, `"`) || strings.HasPrefix(r.s, "'") {
			part, ok = r.text()
		} else {
			n := 0
			for n < len(r.s) && bare(r.s[n]) {
				n++
			}
			part, r.s, ok = r.s[:n], r.s[n:], n > 0
		}
		if !ok || strings.Contains(part, "\x00") {
			return "", false
		}
		if path != "" {
			if !r.out.Has(path) {
				r.out[path] = ""
			}
			path += "\x00"
		}
		path += part
		if r.blank(false); !r.eat(".") {
			return path, len(path) < 1024
		}
	}
}

func (r *tomlReader) pair(path string, deep int) bool {
	key, ok := r.key(path)
	if !ok || r.out.Has(key) || !r.eat("=") {
		return false
	}
	r.blank(false)
	return r.value(key, deep)
}

func (r *tomlReader) value(path string, deep int) bool {
	if r.s == "" || deep > 16 || len(r.out) > 1<<16 {
		return false
	}
	switch end := r.s[0]; end {
	case '"', '\'':
		v, ok := r.text()
		r.out[path] = v
		return ok
	case '[', '{':
		end += 2 // ] and } in ASCII
		r.s, r.out[path] = r.s[1:], ""
		for i := 0; ; i++ {
			if r.blank(true); r.eat(string(end)) {
				return true
			}
			if end == ']' && !r.value(path+"\x00"+strconv.Itoa(i), deep+1) || end == '}' && !r.pair(path, deep+1) {
				return false
			}
			if r.blank(true); !r.eat(",") && !strings.HasPrefix(r.s, string(end)) {
				return false
			}
		}
	}
	n := 0
	for n < len(r.s) && (bare(r.s[n]) || strings.IndexByte("+.:", r.s[n]) >= 0) {
		n++
	}
	r.out[path], r.s = r.s[:n], r.s[n:]
	return n > 0
}

// text reads a string in any of the four kinds of quotes.
func (r *tomlReader) text() (string, bool) {
	quote, long := r.s[:1], false
	if long = r.eat(quote + quote + quote); !long {
		r.s = r.s[1:]
	}
	if long {
		r.eat("\r")
		r.eat("\n")
	}
	var b strings.Builder
	for i := 0; i < len(r.s); i++ {
		switch c := r.s[i]; {
		case c == '\n' && !long:
			return "", false
		case c == '\\' && quote == `"`:
			n := 0
			if i++; i == len(r.s) {
				return "", false
			}
			switch r.s[i] {
			case 'x':
				n = 2
			case 'u':
				n = 4
			case 'U':
				n = 8
			case ' ', '\t', '\r', '\n': // a line that goes on
				if !long {
					return "", false
				}
				for i+1 < len(r.s) && strings.IndexByte(" \t\r\n", r.s[i+1]) >= 0 {
					i++
				}
				continue
			default:
				j := strings.IndexByte(`btnfre"\`, r.s[i])
				if j < 0 {
					return "", false
				}
				b.WriteByte("\b\t\n\f\r\x1b\"\\"[j])
				continue
			}
			if i+n >= len(r.s) {
				return "", false
			}
			v, err := strconv.ParseUint(r.s[i+1:i+1+n], 16, 32)
			if err != nil || v > utf8.MaxRune {
				return "", false
			}
			b.WriteRune(rune(v))
			i += n
		case c == quote[0] && (!long || strings.HasPrefix(r.s[i:], quote+quote+quote)):
			if long {
				for i += 2; strings.HasPrefix(r.s[i+1:], quote); i++ { // up to two quotes may stand before the end
					b.WriteString(quote)
				}
			}
			r.s = r.s[i+1:]
			return b.String(), true
		default:
			b.WriteByte(c)
		}
	}
	return "", false
}
