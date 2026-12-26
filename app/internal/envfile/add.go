package envfile

import (
	"errors"
	"fmt"
	"strings"
)

// ErrOpen: a quote or a key starts in the file and never ends, so a line behind it could become part of a value.
// ErrOpenText is the one of the text that comes: another text can come later.
var (
	ErrOpen     = errors.New("a quote in the file never ends")
	ErrOpenText = fmt.Errorf("on the other computer: %w", ErrOpen)
)

// Add puts the assignments of text whose names file does not have at the end of file, in their order and as text has them,
// below the comment heading (values.md §10.5). Every byte of file stays. gone tells the names that stay out, nil for none.
// differ are the names that have another value in file than in text, also an empty one. Nothing to add: out is file.
func Add(file, text []byte, heading string, gone func(name string) bool) (out []byte, differ []string, err error) {
	f, t := Parse(file), Parse(text)
	switch {
	case f.open:
		return file, nil, ErrOpen
	case t.open:
		return file, nil, ErrOpenText
	}
	here, comes := f.last(), t.last()
	var b strings.Builder
	b.Write(file)
	eol := "\n"
	if strings.Contains(string(file), "\r\n") {
		eol = "\r\n"
	}
	added := map[string]string{}
	for i, p := range t.pieces {
		if p.name == "" || comes[p.name] != i {
			continue
		}
		if at, there := here[p.name]; there {
			// A name without any value can be the end of a secret (Parse).
			if q := f.pieces[at]; q.same() != p.same() && strings.Trim(p.value+q.value, "=") != "" {
				differ = append(differ, p.name)
			}
			continue
		}
		if gone != nil && gone(p.name) {
			continue
		}
		if len(added) == 0 {
			if s := string(file); s != "" && s != bom && !strings.HasSuffix(s, "\n") && !strings.HasSuffix(s, "\r") {
				b.WriteString(eol)
			}
			b.WriteString(heading + eol)
		}
		added[p.name] = p.same()
		b.WriteString(p.line() + eol)
	}
	if len(added) == 0 {
		return file, differ, nil
	}
	// A tool that reads a quote with a backslash goes on to look for its end, so what is added can change what stands above.
	out = []byte(b.String())
	n := assigned(out)
	for name, want := range added {
		if n[name].same() != want {
			return file, nil, ErrOpen
		}
	}
	for name, p := range assigned(file) {
		if n[name].same() != p.same() {
			return file, nil, ErrOpen
		}
	}
	return out, differ, nil
}
