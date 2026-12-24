package envfile

import (
	"crypto/rand"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Own are the values of a file that are the machine's own (values.md §6.2): each assignment as it stands in the file,
// with its Mark line and without its line end; nil for a name that was taken out there.
type Own map[string]*string

// OwnOf compares the file on a machine's disk, name by name, with the text that comes next and the texts that may stand
// on the disk already: the one given last and one whose write was cut. Values are compared, not how they are written, and
// the last one of a name counts.
//
// A value that none of the texts has is the machine's own. A name that was never given and stands there empty is not: it
// gets the value that comes. A name that is missing was taken out when every given text has it; when only some do, a
// write was cut before it came.
func OwnOf(file, next []byte, given ...[]byte) Own {
	own, here, comes := Own{}, assigned(file), assigned(next)
	was := map[string][]string{} // name → its assignment in each given text that has it
	for _, g := range given {
		for name, p := range assigned(g) {
			was[name] = append(was[name], p.same())
		}
	}
	for name, p := range here {
		c, coming := comes[name]
		same := coming && c.same() == p.same() || slices.Contains(was[name], p.same())
		unfilled := p.value == "" && coming && was[name] == nil
		if !same && !unfilled {
			line := p.mark + p.line()
			own[name] = &line
		}
	}
	for name, lines := range was {
		if _, there := here[name]; !there && len(lines) == len(given) {
			own[name] = nil
		}
	}
	return own
}

// same is equal for two pieces that say the same: an assignment gives its name the same value, however it is written; any
// other line, and a key on several lines, stands there the same.
func (p piece) same() string {
	if p.name == "" || strings.HasPrefix(p.value, keyBegin) && !strings.Contains(p.value, "\n") {
		return p.line()
	}
	return p.name + "\x00" + p.value
}

// assigned are the assignments of a file that count, by name.
func assigned(text []byte) map[string]piece {
	f, out := Parse(text), map[string]piece{}
	for name, i := range f.last() {
		out[name] = f.pieces[i]
	}
	return out
}

// Merge is the next text with the machine's own values in it: comments and order are the text's, an own value stands
// where the text has its name, and the others stand at the end.
func Merge(next []byte, own Own) []byte {
	f := Parse(next)
	last := f.last()
	var out File
	for i, p := range f.pieces {
		mine, is := own[p.name]
		switch {
		case p.name == "" || !is || mine != nil && last[p.name] != i:
			out.pieces = append(out.pieces, p)
		case mine != nil:
			out.pieces = append(out.pieces, piece{text: *mine + p.text[len(p.line()):]})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(own)) {
		if _, has := last[name]; !has && own[name] != nil {
			out.add("", *own[name])
		}
	}
	return out.bytes()
}

// add puts an assignment and its mark on lines of their own at the end of the file.
func (f *File) add(mark, line string) {
	eol := "\n"
	if strings.Contains(string(f.bytes()), "\r\n") {
		eol = "\r\n"
	}
	if n := len(f.pieces); n > 0 && f.pieces[n-1].text != bom && f.pieces[n-1].line() == f.pieces[n-1].text {
		f.pieces[n-1].text += eol
	}
	if mark != "" {
		mark += eol
	}
	f.pieces = append(f.pieces, piece{mark: mark, text: line + eol})
}

// TakeBack takes out of a file what stands there as one of the given texts has it, comments too, and leaves the machine's
// own values. empty: no value is left.
func TakeBack(file []byte, given ...[]byte) (rest []byte, empty bool) {
	was := map[string]bool{}
	for _, g := range given {
		for _, p := range Parse(g).pieces {
			was[p.same()] = p.line() != ""
		}
	}
	var out File
	empty = true
	for _, p := range Parse(file).pieces {
		if !was[p.same()] {
			out.pieces = append(out.pieces, p)
			empty = empty && p.filler()
		}
	}
	return out.bytes(), empty
}

// Make gives each of the names a random value (values.md §6.3): on a machine unless the name has its Mark line already, on
// a computer only where the name is missing or empty. made are the names that got one.
func Make(file []byte, names []string, machine bool) (out []byte, made []string, err error) {
	f := Parse(file)
	for i, name := range names {
		if !contract.IsValueName(name) {
			// Never the argument itself: somebody may have written NAME=value.
			return nil, nil, fmt.Errorf("argument %d is not the name of a value: letters, digits and _, not a digit first", i+1)
		}
		if slices.Contains(names[:i], name) {
			continue
		}
		value, mark := rand.Text(), ""
		if machine {
			mark = Mark
		}
		at, has := f.last()[name]
		if !has {
			f.add(mark, name+"="+value)
			made = append(made, name)
			continue
		}
		p := &f.pieces[at]
		if machine && p.mark != "" || !machine && p.value != "" {
			continue
		}
		rest := p.text[p.to:]
		if strings.HasPrefix(rest, "#") {
			rest = " " + rest // a comment needs the space for some tools
		}
		if machine {
			p.mark = Mark + p.text[len(p.line()):]
			if p.mark == Mark { // the file's last line, without a line end
				p.mark += "\n"
			}
		}
		p.text = p.text[:p.from] + value + rest
		made = append(made, name)
	}
	return f.bytes(), made, nil
}
