package cli

import (
	"bytes"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// reviewLines are what a change does to its file, as `lunafold review` shows it before anybody says yes (state.md §10.4).
func reviewLines(c control.ReviewChange) []string {
	text := func(b []byte) bool { return utf8.Valid(b) && !bytes.ContainsRune(b, 0) }
	switch {
	case c.Deleted:
		return []string{"deleted there"}
	case !c.Whole || !text(c.Old) || !text(c.New):
		return []string{"This cannot be shown as text. The new file has " + statustext.Count(c.Size, "byte", "bytes") + "."}
	case bytes.Equal(c.Old, c.New):
		return []string{"The text is the same as here."}
	}
	split := func(b []byte) []string {
		if len(b) == 0 {
			return nil
		}
		return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}
	old, new := split(c.Old), split(c.New)
	first := 0
	for first < min(len(old), len(new)) && old[first] == new[first] {
		first++
	}
	if first == len(old) && first == len(new) {
		return []string{"Only the end of the last line is another one."}
	}
	last := 0
	for last < min(len(old), len(new))-first && old[len(old)-1-last] == new[len(new)-1-last] {
		last++
	}
	var out []string
	add := func(sign string, lines []string) {
		for _, l := range lines {
			out = append(out, sign+shortLine(l))
		}
	}
	add("  ", new[max(0, first-contract.ReviewAroundLines):first])
	add("- ", old[first:len(old)-last])
	add("+ ", new[first:len(new)-last])
	add("  ", new[len(new)-last:min(len(new), len(new)-last+contract.ReviewAroundLines)])
	if more := len(out) - contract.ReviewLinesMax; more > 0 {
		out = append(slices.Clone(out[:contract.ReviewLinesMax]), "and "+statustext.Count(int64(more), "more line", "more lines"))
	}
	return out
}

// shortLine is one line of somebody else's text for a terminal. It says when more stands there than it shows.
func shortLine(s string) string {
	r := []rune(s)
	if more := len(r) - contract.ReviewLineMaxChars; more > 0 {
		return visible(string(r[:contract.ReviewLineMaxChars])) + " ... and " + statustext.Count(int64(more), "more character", "more characters")
	}
	return visible(s)
}
