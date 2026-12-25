package setupmerge

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Text merges by lines. The line end and a missing last one are the style of a file, no change of it.

// lines are the lines of text without their ends.
func lines(text []byte) []string {
	if len(text) == 0 {
		return nil
	}
	list := strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
	for i := range list {
		list[i] = strings.TrimRight(list[i], "\r")
	}
	return list
}

func sameLines(a, b []byte) bool { return bytes.Equal(a, b) || slices.Equal(lines(a), lines(b)) }

// inStyleOf writes list as style is written, or as other when style has no line.
func inStyleOf(list []string, style, other []byte) []byte {
	if len(style) == 0 {
		style = other
	}
	end := lineEnd(style)
	if !bytes.Contains(style, []byte("\n")) {
		end = lineEnd(other)
	}
	out := []byte(strings.Join(list, end))
	if len(list) > 0 && (bytes.HasSuffix(style, []byte("\n")) || list[len(list)-1] == "") {
		out = append(out, end...)
	}
	return out
}

func checkText(which string, text []byte) error {
	if !utf8.Valid(text) {
		return fmt.Errorf("setupmerge: %s is not UTF-8", which)
	}
	return nil
}

func mergeText(base Base, mine, theirs []byte) ([]byte, []Clash) {
	// A text has no value that stays, so the two parts of the base are the same. A first meeting has an empty one.
	switch {
	case sameLines(mine, theirs), sameLines(mine, base.Disk):
		return theirs, nil
	case sameLines(theirs, base.Disk):
		return mine, nil
	case slices.ContainsFunc([][]byte{base.Disk, mine, theirs}, tooBig):
		return theirs, []Clash{{}}
	}
	t := lines(theirs)
	merged, clashes := mergeLines(lines(base.Disk), lines(mine), t)
	if slices.Equal(merged, t) {
		return theirs, clashes
	}
	return inStyleOf(merged, theirs, mine), clashes
}

func tooBig(text []byte) bool {
	return len(text) > contract.SetupTextMergeMaxBytes || bytes.Count(text, []byte("\n")) > contract.SetupTextMergeMaxLines
}

// A hunk is a change: the lines b0 to b1 of the base became the lines x0 to x1.
type hunk struct{ b0, b1, x0, x1 int }

// hunks are the changes from a base to n lines, of which match[i] is the one that is line i of the base (-1: none).
func hunks(match []int, n int) []hunk {
	var list []hunk
	b, x := 0, 0
	for i := 0; i <= len(match); i++ {
		at := n
		if i < len(match) {
			if at = match[i]; at < 0 {
				continue
			}
		}
		if i > b || at > x {
			list = append(list, hunk{b, i, x, at})
		}
		b, x = i+1, at+1
	}
	return list
}

// touches reports that h, which starts at b0 or after it, changes the lines b0 to b1 too, or adds at the same place.
func (h hunk) touches(b0, b1 int) bool { return h.b0 < b1 || h.b0 == b0 && h.b1 == b0 }

// side is one of the two texts on the way through the base.
type side struct {
	hunks []hunk
	shift int // from a line of the base that is no part of a hunk to the same line here
}

// take moves the hunks that touch b0 to b1 into it. It returns the new b1.
func (s *side) take(b0, b1 int) (int, bool) {
	took := false
	for len(s.hunks) > 0 && s.hunks[0].touches(b0, b1) {
		h := s.hunks[0]
		b1, s.shift, took = max(b1, h.b1), h.x1-h.b1, true
		s.hunks = s.hunks[1:]
	}
	return b1, took
}

// mergeLines is the merge of mine and theirs. Two texts that share no base and less than half of the shorter one were
// written apart: they follow each other whole, since a mix of their paragraphs would say something else.
func mergeLines(base, mine, theirs []string) ([]string, []Clash) {
	if len(base) == 0 {
		m, t, same := filledLines(mine), filledLines(theirs), 0
		for _, at := range align(m, t) {
			if at >= 0 {
				same++
			}
		}
		if 2*same < min(len(m), len(t)) {
			return join(theirs, mine), nil
		}
	}
	inMine, inTheirs := agree(mine, theirs, align(base, mine), align(base, theirs))
	m := side{hunks: hunks(inMine, len(mine))}
	t := side{hunks: hunks(inTheirs, len(theirs))}
	var out []string
	var clashes []Clash
	at := 0 // a line of the base: what is before it is merged
	for len(m.hunks)+len(t.hunks) > 0 {
		next := slices.MinFunc(slices.Concat(m.hunks[:min(1, len(m.hunks))], t.hunks[:min(1, len(t.hunks))]),
			func(x, y hunk) int { return cmp.Or(x.b0-y.b0, x.b1-y.b1) })
		from, to := next.b0, next.b1
		m0, t0 := from+m.shift, from+t.shift
		out = append(out, theirs[at+t.shift:t0]...)
		changedM, changedT := false, false
		for more := true; more; {
			var tookM, tookT bool
			to, tookM = m.take(from, to)
			to, tookT = t.take(from, to)
			more = tookM || tookT
			changedM, changedT = changedM || tookM, changedT || tookT
		}
		at = to
		ours, others := mine[m0:to+m.shift], theirs[t0:to+t.shift]
		switch {
		case !changedM:
			out = append(out, others...)
		case !changedT:
			out = append(out, ours...)
		default:
			merged, lost := mergeRegion(to-from, ours, others)
			out = append(out, merged...)
			if lost != nil {
				c := Clash{From: m0 + lost.From, To: m0 + lost.To}
				if c.To < c.From { // mine deleted them: the place is the line before
					c.From = max(c.To, 1)
					c.To = c.From
				}
				clashes = append(clashes, c)
			}
		}
	}
	return append(out, theirs[at+t.shift:]...), clashes
}

// mergeRegion merges what both sides made of the same n lines of the base. lost names the lines of mine that are not in
// the result, counted from its first line. At a first meeting n is always 0, so neither text loses a line.
func mergeRegion(n int, mine, theirs []string) (merged []string, lost *Clash) {
	if slices.Equal(mine, theirs) {
		return theirs, nil
	}
	if n == 0 {
		return join(theirs, mine), nil
	}
	from := commonHead(mine, theirs)
	to, end := len(mine), len(theirs)
	for to > from && end > from && mine[to-1] == theirs[end-1] {
		to, end = to-1, end-1
	}
	return theirs, &Clash{From: from + 1, To: to}
}

// join has the lines that both sides added, those of a first. What agree found is not among them, but empty lines are:
// they must not double, and not pull the paragraphs of the two into each other.
func join(a, b []string) []string {
	switch {
	case within(b, a):
		return a
	case within(a, b):
		return b
	}
	return slices.Concat(a, b[commonHead(a, b):])
}

func commonHead(a, b []string) int {
	n := 0
	for n < min(len(a), len(b)) && a[n] == b[n] {
		n++
	}
	return n
}

// within reports that the lines of a are in b, in their order.
func within(a, b []string) bool {
	for _, line := range b {
		if len(a) > 0 && a[0] == line {
			a = a[1:]
		}
	}
	return len(a) == 0
}

func filledLines(text []string) []string {
	return slices.DeleteFunc(slices.Clone(text), func(line string) bool { return strings.TrimSpace(line) == "" })
}

// agree makes a line that both sides added at one place a line of the base: neither side changes it any more. So a merge
// that was stored, and not yet written here, adds nothing a second time, and only what differs can clash. The base is
// given by where its lines are in mine and theirs, and so is the result.
func agree(mine, theirs []string, inMine, inTheirs []int) (toMine, toTheirs []int) {
	type added struct {
		line int
		hunk hunk
	}
	find := func(text []string, match []int) (list []added, words []string) {
		for _, h := range hunks(match, len(text)) {
			for i := h.x0; i < h.x1; i++ {
				if strings.TrimSpace(text[i]) != "" {
					list, words = append(list, added{i, h}), append(words, text[i])
				}
			}
		}
		return list, words
	}
	m, wordsM := find(mine, inMine)
	t, wordsT := find(theirs, inTheirs)
	at, nextM, nextT := 0, 0, 0
	keep := func(to int) { // the lines of the base before to
		toMine, toTheirs = append(toMine, inMine[at:to]...), append(toTheirs, inTheirs[at:to]...)
		at = to
	}
	for k, l := range align(wordsM, wordsT) {
		if l < 0 {
			continue
		}
		x, y := m[k], t[l]
		from, to := max(x.hunk.b0, y.hunk.b0, at), min(x.hunk.b1, y.hunk.b1)
		if from > to {
			continue
		}
		// Both took out the lines from to to. The new line stands for the first of them, unless each side has another
		// line before it: then those two are what became of it.
		if from < to && (x.line == max(x.hunk.x0, nextM) || y.line == max(y.hunk.x0, nextT)) {
			keep(from)
			at++
		} else {
			keep(to)
		}
		toMine, toTheirs = append(toMine, x.line), append(toTheirs, y.line)
		nextM, nextT = x.line+1, y.line+1
	}
	keep(len(inMine))
	return toMine, toTheirs
}

// align finds for each line of a the line of b that is the same one, or -1. It gives the same pairs with a and b swapped.
func align(a, b []string) []int {
	if slices.Compare(a, b) > 0 {
		match := slices.Repeat([]int{-1}, len(a))
		for j, i := range align(b, a) {
			if i >= 0 {
				match[i] = j
			}
		}
		return match
	}
	ids := map[string]int{}
	number := func(list []string) []int {
		out := make([]int, len(list))
		for i, line := range list {
			id, ok := ids[line]
			if !ok {
				id = len(ids)
				ids[line] = id
			}
			out[i] = id
		}
		return out
	}
	d := differ{a: number(a), b: number(b), match: slices.Repeat([]int{-1}, len(a))}
	d.pair(0, len(a), 0, len(b), 0)
	return d.match
}

// differ pairs lines as a patience diff does: the lines that are there once on both sides first, then what is between
// them. Its time stays small for any two texts; at worst it finds fewer pairs, and a change is larger than it had to be.
type differ struct {
	a, b  []int
	match []int
}

const (
	pairMaxCells = 1 << 20 // the largest table for lines without an anchor
	pairMaxDepth = 64
)

func (d *differ) pair(a0, a1, b0, b1, depth int) {
	for a0 < a1 && b0 < b1 && d.a[a0] == d.b[b0] {
		d.match[a0] = b0
		a0, b0 = a0+1, b0+1
	}
	for a0 < a1 && b0 < b1 && d.a[a1-1] == d.b[b1-1] {
		a1, b1 = a1-1, b1-1
		d.match[a1] = b1
	}
	if a0 == a1 || b0 == b1 || depth > pairMaxDepth {
		return
	}
	anchors := d.anchors(a0, a1, b0, b1)
	if len(anchors) == 0 {
		if (a1-a0)*(b1-b0) <= pairMaxCells {
			d.longest(a0, a1, b0, b1)
		}
		return
	}
	for _, at := range anchors {
		d.match[at[0]] = at[1]
		d.pair(a0, at[0], b0, at[1], depth+1)
		a0, b0 = at[0]+1, at[1]+1
	}
	d.pair(a0, a1, b0, b1, depth+1)
}

// anchors are the most lines, in the order of both sides, that each side has exactly once.
func (d *differ) anchors(a0, a1, b0, b1 int) [][2]int {
	type seen struct{ inA, inB, at int }
	lines := make(map[int]seen, a1-a0)
	for i := a0; i < a1; i++ {
		s := lines[d.a[i]]
		s.inA++
		lines[d.a[i]] = s
	}
	for j := b0; j < b1; j++ {
		if s, ok := lines[d.b[j]]; ok {
			s.inB, s.at = s.inB+1, j
			lines[d.b[j]] = s
		}
	}
	// The longest rising row of places in b: ends[k] is the pair with the smallest place that ends a row of k+1.
	var pairs [][2]int
	var before, ends []int
	for i := a0; i < a1; i++ {
		s := lines[d.a[i]]
		if s.inA != 1 || s.inB != 1 {
			continue
		}
		k, _ := slices.BinarySearchFunc(ends, s.at, func(p, at int) int { return pairs[p][1] - at })
		last := -1
		if k > 0 {
			last = ends[k-1]
		}
		if k == len(ends) {
			ends = append(ends, 0)
		}
		ends[k] = len(pairs)
		pairs, before = append(pairs, [2]int{i, s.at}), append(before, last)
	}
	if len(ends) == 0 {
		return nil
	}
	row := make([][2]int, len(ends))
	for k, p := len(ends)-1, ends[len(ends)-1]; k >= 0; k, p = k-1, before[p] {
		row[k] = pairs[p]
	}
	return row
}

// longest pairs the most lines, by a table of all pairs. One side is at most 1024 lines long, so a length fits.
func (d *differ) longest(a0, a1, b0, b1 int) {
	n, m := a1-a0, b1-b0
	table := make([]uint16, (n+1)*(m+1))
	at := func(i, j int) *uint16 { return &table[i*(m+1)+j] }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if d.a[a0+i] == d.b[b0+j] {
				*at(i, j) = *at(i+1, j+1) + 1
			} else {
				*at(i, j) = max(*at(i+1, j), *at(i, j+1))
			}
		}
	}
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case d.a[a0+i] == d.b[b0+j]:
			d.match[a0+i] = b0 + j
			i, j = i+1, j+1
		case *at(i+1, j) >= *at(i, j+1):
			i++
		default:
			j++
		}
	}
}
