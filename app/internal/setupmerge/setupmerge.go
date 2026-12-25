// Package setupmerge merges the files of an agent's setup between computers (contracts/state.md §13.7, D-870): JSON by
// key path, text by lines. It knows no agent, no hub and no disk: the agent's Spec says what the parts are and which
// values stay on this computer.
//
// The caller goes through these steps, with every text tokenized (state.md §15) before and detokenized after:
//
//	file, back := Refill(file, base, spec) // when back names places: write it at once, and say so, with an undo
//	mine := Shared(file, base, spec)       // the file on this disk, without what stays here
//	merged, clashes := Merge(base, mine, theirs, spec)
//	... commit merged, unless it is theirs, byte for byte; keep a copy of file when there are clashes ...
//	base = Base{Disk: mine, Stored: mine} // at once, since file can change before it is written
//	next := WriteBack(file, merged, spec) // write it, unless it is file, byte for byte, or the disk has another by now
//	base = Base{Disk: Shared(next, Base{}, spec), Stored: merged} // once next is on the disk
//
// Without the base after the commit, what a person typed since then would meet his own older words as theirs.
package setupmerge

import (
	"bytes"
	"cmp"
	"slices"
)

// Spec says how one file merges. A pattern is a JSON pointer in which the segment "*" stands for any key, such as
// "/projects/*/allowedTools". At most one pattern of Sets and Units may match a path.
type Spec struct {
	// Text: the file is text and merges by lines. The other fields do not count then.
	Text bool
	// Sets are the lists that merge element by element. The func names an element by its place, such as a hook group's
	// event and matcher: two elements of one name are versions of one element. A nil func, the name "", and a name that
	// stands more than once in one list mean that an element is known by its content.
	Sets map[string]func(element any) string
	// Units are the objects that are one value. With a nil func, the keys that hold an object (an MCP server's env) still
	// merge by key, and the others are one value together. A func decides between two changed versions, whole and without
	// a clash: true for mine.
	Units map[string]func(mine, theirs any) bool
	// Own reports whether the value at path stays on this computer. It is asked for each key from the top down (not
	// below one that stays) and for each element of a set, whose last segment is "*". v is what encoding/json makes with
	// UseNumber: map[string]any, []any, string, json.Number, bool or nil. nil: nothing stays.
	Own func(path []string, v any) bool
	// Secret reports, of what Own does, that no form may have the value: where the base has it, it is taken out there too, and
	// so out of what is stored. nil: there is none.
	Secret func(path []string, v any) bool
	// Keeps reports that WriteBack leaves the value of the file at path as it is although the merged version has another
	// one: nil is no value, on either side. The file's own is shared all the same. nil: nothing is kept so.
	Keeps func(path []string, file, merged any) bool
	// Routine reports that the agent writes a value at path into every new file by itself, so that one there does not
	// tell an old file from a new one. nil: there is none.
	Routine func(path []string) bool
}

// Base is the last moment at which this disk and the hub went together. The zero Base is a first meeting.
type Base struct {
	// Disk is the shared form of what THIS disk held when it was last read or written. What changed here is measured
	// against it, never against the hub's version.
	Disk []byte
	// Stored is the hub's version that went with it. What changed elsewhere is measured against it. The two differ in
	// what the hub has and this disk does not hold, because a value stays here in its place. Where Disk has no value,
	// this disk never held one: both sides meet there for the first time, whatever Stored has.
	Stored []byte
}

// Clash is a value that both sides changed in different ways: theirs is in the result, mine is not. It holds no value.
type Clash struct {
	// Path is the JSON pointer of the value ("" in a text). A set's element ends in its name, or in "*" without one.
	Path string
	// From and To are the lines of mine, from 1, both included; both 0 in a JSON file and for a whole text file.
	// Where mine deleted the lines, both are the line before them.
	From, To int
}

// Shared is the shared form of file: what other computers may have. A value of file that stays here is left out. Where
// base.Disk has another value at its place, the form carries that one, so that it does not read as a delete. It carries
// base.Disk's values too when a program made the file again (Refill). A text without a line is a change; the caller takes
// base.Disk for one that is missing. When the form says the same as base.Disk, it is base.Disk, byte for byte. Its line
// ends are "\n", whatever file has. A file that is no JSON object, or has a key twice, is an error.
func Shared(file []byte, base Base, s Spec) ([]byte, error) {
	if s.Text {
		if err := checkText("the file", file); err != nil {
			return nil, err
		}
		if base.Disk != nil && sameLines(file, base.Disk) {
			return base.Disk, nil
		}
		return append([]byte{}, unixLines(file)...), nil // not nil: an emptied text is a version of it
	}
	f, disk, form, lost, err := formOf(file, base, s)
	if err != nil {
		return nil, err
	}
	if lost != nil {
		form = (&merger{}).merge(nil, nil, nil, (&keeper{secret: s.Secret}).open(nil, disk.root), form)
	}
	switch {
	case equal(form, disk.root):
		return base.Disk, nil
	case form == f.root:
		return unixLines(file), nil
	}
	return unixLines(write(f, form, disk)), nil
}

// Refill gives a JSON file that a program made again, or that is missing (nil), the values of base.Disk that it lacks,
// and names their places. It was made again when nothing of base.Disk is left in it, except that a person can take out
// the last contract.SetupLastValuesMax values: then the objects and lists that held them are still there. A person who
// did mean it gets Shared(file, Base{}, s) as mine. Any other file comes back as it is, without a place.
func Refill(file []byte, base Base, s Spec) (filled []byte, places []string, err error) {
	if s.Text {
		return file, nil, nil
	}
	_, _, _, lost, err := formOf(file, base, s)
	if err != nil || lost == nil {
		return file, nil, err
	}
	mine, err := Shared(file, base, s)
	if err != nil {
		return file, nil, err
	}
	filled, err = WriteBack(file, mine, s)
	return filled, lost, err
}

// Edited reports whether file is the one of base.Disk with a person's edits: more than half of its values, or of its
// lines, are still there. A program that makes a file again writes only a few values into it.
func Edited(file []byte, base Base, s Spec) bool {
	kept, all := 0, 0
	if s.Text {
		is := lines(file)
		for _, l := range filledLines(lines(base.Disk)) {
			if all++; slices.Contains(is, l) {
				kept++
			}
		}
	} else if _, disk, form, _, err := formOf(file, base, s); err == nil {
		k := keeper{own: s.Own, secret: s.Secret}
		kept, all, _, _ = left(k.open(nil, disk.root), form, s.Routine)
	}
	return 2*kept > all
}

// formOf is a JSON file and its form without what stays here, and what it lost when a program made it again. The form of
// a file without a text is nil.
func formOf(file []byte, base Base, s Spec) (f, disk *doc, form *node, lost []string, err error) {
	if f, disk, err = parse2("the file", file, "the base", base.Disk, s); err != nil {
		return
	}
	k := keeper{own: s.Own, secret: s.Secret}
	if len(bytes.TrimSpace(file)) > 0 {
		form = k.sharedForm(nil, f.root, disk.root)
	}
	lost = missing(k.open(nil, disk.root), form, s.Routine)
	return
}

// In JSON a carriage return only stands between values, so this changes none.
func unixLines(text []byte) []byte { return bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n")) }

// Merge merges mine, a shared form, and theirs, the hub's version. nil for theirs: nothing is stored, and the result is
// mine. When the result says the same as theirs, it is theirs, byte for byte: there is nothing to commit.
func Merge(base Base, mine, theirs []byte, s Spec) (merged []byte, clashes []Clash, err error) {
	if s.Text {
		err := cmp.Or(checkText("the base", base.Disk), checkText("mine", mine), checkText("theirs", theirs))
		if err != nil {
			return nil, nil, err
		}
		if theirs == nil {
			return mine, nil, nil
		}
		merged, clashes = mergeText(base, mine, theirs)
		return merged, clashes, nil
	}
	m, t, err := parse2("mine", mine, "theirs", theirs, s)
	if err != nil {
		return nil, nil, err
	}
	disk, stored, err := parse2("the base", base.Disk, "the stored base", base.Stored, s)
	if err != nil {
		return nil, nil, err
	}
	if theirs == nil {
		return mine, nil, nil
	}
	g := merger{}
	root := g.merge(nil, disk.root, stored.root, m.root, t.root)
	if root == t.root {
		return theirs, g.clashes, nil
	}
	if root == nil {
		root = &node{doc: t, kind: '{'}
	}
	return write(t, root, m), g.clashes, nil
}

// WriteBack is file with the shared values of merged and its own values as they were. It keeps file's key order, indent
// and line ends, and new keys go at the end. A value of merged that would stay here, or whose place holds one that does,
// is not written, and a unit that merged no longer has stays when a value in it does. nil for file: there is none; nil
// for merged: nothing is stored, and file stays. When nothing changes, the result is file, byte for byte.
func WriteBack(file, merged []byte, s Spec) ([]byte, error) {
	if s.Text {
		if err := cmp.Or(checkText("the file", file), checkText("the merged version", merged)); err != nil {
			return nil, err
		}
		if merged == nil || sameLines(file, merged) {
			return file, nil
		}
		return inStyleOf(lines(merged), file, merged), nil
	}
	f, m, err := parse2("the file", file, "the merged version", merged, s)
	if err != nil {
		return nil, err
	}
	if merged == nil {
		return file, nil
	}
	k := keeper{own: s.Own, keeps: s.Keeps}
	if len(f.root.items) == 0 && len(bytes.TrimSpace(file)) == 0 {
		// A new file looks as the merged version does.
		fresh := keeper{own: func(p []string, v any) bool {
			return s.Own != nil && s.Own(p, v) || s.Keeps != nil && s.Keeps(p, nil, v)
		}}
		if root := fresh.sharedForm(nil, m.root, nil); !none(root) {
			return write(m, root, m), nil
		}
		return file, nil
	}
	root := k.writeObject(nil, f.root, m.root)
	if root == f.root {
		return file, nil
	}
	if root == nil {
		root = &node{doc: f, kind: '{'}
	}
	return write(f, root, m), nil
}

func parse2(nameA string, a []byte, nameB string, b []byte, s Spec) (*doc, *doc, error) {
	rules := s.rules()
	x, err := parse(nameA, a, rules)
	if err != nil {
		return nil, nil, err
	}
	y, err := parse(nameB, b, rules)
	return x, y, err
}
