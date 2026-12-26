package restore

import (
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/width"
)

// The styles of a terminal with colour. They only stress: every line says the same without them.
const (
	bold  = "\x1b[1m"
	dim   = "\x1b[2m"
	green = "\x1b[32m"
	plain = "\x1b[0m"
)

func paint(style, s string, color bool) string {
	if !color || s == "" {
		return s
	}
	return style + s + plain
}

// Clean is text of others as one line that is safe for a terminal.
func Clean(s string) string { return visible(s) }

// visible makes a text of somebody else safe for one line of a terminal. A control character or a mark that turns the
// direction of the text becomes "�", so that it is seen and does nothing; white space becomes one space. What only
// joins or varies letters is left out, which also keeps the width of an emoji known.
func visible(s string) string {
	marks := 0
	s = strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Mn, unicode.Me) && !unicode.Is(unicode.Variation_Selector, r) {
			if marks++; marks > 3 { // a pile of accents covers the lines around it
				return -1
			}
			return r
		}
		switch {
		case unicode.IsSpace(r), unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp):
			r = ' '
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r):
			r = unicode.ReplacementChar
		case unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point):
			return -1
		case !unicode.IsPrint(r):
			r = unicode.ReplacementChar
		}
		marks = 0
		return r
	}, norm.NFC.String(strings.ToValidUTF8(s, "\uFFFD")))
	return strings.Join(strings.Fields(s), " ")
}

// Shown is text of others as one line that hides nothing: what nobody would see stands there by its number, "<U+200B>".
func Shown(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\t' || unicode.IsPrint(r) && !unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			b.WriteRune(r)
		} else {
			fmt.Fprintf(&b, "<U+%04X>", r)
		}
	}
	return visible(b.String())
}

// name is a visible name of at most limit cells (0: any), or other when nothing of it can be seen.
func name(s, other string, limit int) string {
	if s = visible(s); s == "" {
		return other
	}
	if limit > 0 {
		s = shorten(s, limit)
	}
	return s
}

func cell(r rune) int {
	if unicode.In(r, unicode.Mn, unicode.Me) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

// cells is the width of a visible text on a terminal.
func cells(s string) int {
	n := 0
	for _, r := range s {
		n += cell(r)
	}
	return n
}

// cut is where the first part of s that is at most limit cells wide ends.
func cut(s string, limit int) int {
	n := 0
	for i, r := range s {
		if n += cell(r); n > limit {
			return i
		}
	}
	return len(s)
}

// shorten keeps the start of s, with "…" for the rest.
func shorten(s string, limit int) string {
	if cells(s) <= limit {
		return s
	}
	return strings.TrimRight(s[:cut(s, limit-1)], " ") + "…"
}

// fit shortens name so that before, name and after are one line, or about two when too little of it would be left.
func fit(before, name, after string, width int) string {
	if width <= 0 {
		return before + shorten(name, pipeName) + after
	}
	room := width - cells(before) - cells(after)
	if room < 16 {
		room = max(room+width-8, 1) // 8: what the end of the first line can leave empty
	}
	return before + shorten(name, room) + after
}

// flow puts sentences on lines of at most width cells: each one beside the last if it fits there, and broken between
// words if it is longer than a line.
func flow(sentences []string, width int) []string {
	var lines []string
	line := ""
	put := func(s string) {
		switch {
		case line == "":
			line = s
		case cells(line)+1+cells(s) <= width:
			line += " " + s
		default:
			lines = append(lines, line)
			line = s
		}
	}
	for _, s := range sentences {
		if cells(s) <= width {
			put(s)
			continue
		}
		for _, word := range strings.Fields(s) {
			for cells(word) > width {
				at := cut(word, width)
				if at == 0 { // one letter that is wider than the line
					word = "?" + strings.TrimLeftFunc(word, func(r rune) bool { return cell(r) == 2 })
					continue
				}
				put(word[:at])
				word = word[at:]
			}
			if word != "" {
				put(word)
			}
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
