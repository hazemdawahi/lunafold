package statustext

import (
	"path"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	oneOfTwo = "keep one, and delete or rename the other."
	// findCopies is for those that no line names.
	findCopies = ` Each second one has "(conflict from" in its name.`
)

// Copies are the lines about files of which two versions lie side by side (state.md §8), for one folder: which file, where the second
// version is, and what to do. in puts a path of the folder as the person knows it.
func Copies(c *contract.ConflictCopies, in func(string) string) (lines []string) {
	if c == nil {
		return nil
	}
	for i, n := 0, 0; i < len(c.Files); i += n {
		n = 1
		for i+n < len(c.Files) && c.Files[i+n].Path == c.Files[i].Path {
			n++
		}
		lines = append(lines, copiesOf(c.Files[i:i+n], in))
	}
	if len(lines) == 1 && c.Count == 1 {
		if c.Files[0].Versions > 2 {
			return []string{lines[0] + " Compare them, keep one, and delete or rename the others."}
		}
		return []string{lines[0] + " Compare them, " + oneOfTwo}
	}
	if more := c.Count - int64(len(lines)); more > 0 {
		lines = append(lines, Count(more, "more file has", "more files have")+" two versions."+findCopies)
	}
	return append(lines, "Compare each two, "+oneOfTwo)
}

// copiesOf is the line about one file, of which these are copies.
func copiesOf(of []contract.FlushConflict, in func(string) string) string {
	f, names := of[0], make([]string, len(of))
	with := false
	for i, one := range of {
		names[i], with = Safe(path.Base(one.Copy)), with || one.With != ""
	}
	line := in(f.Path) + " has two versions. The second one is beside it: " + names[0] + "."
	switch {
	case f.Cut:
		line = in(f.Copy) + " is the second version of a file with a long name."
	case f.Versions > 2:
		if more := f.Versions - 1 - int64(len(names)); more > 0 {
			names = append(names, Number(more)+" more")
		}
		last := len(names) - 1
		line = in(f.Path) + " has " + Number(f.Versions) + " versions. The others are beside it: " + strings.Join(names[:last], ", ") + " and " + names[last] + "."
	}
	if with { // the last rows of a database are in it
		line += " Its -wal file belongs to it: rename or delete the two together."
	}
	return line
}

// CopiesShort is the one line for the icon.
func CopiesShort(c *contract.ConflictCopies, in func(string) string) string {
	if c == nil {
		return ""
	}
	if c.Count == 1 {
		return Copies(c, in)[0]
	}
	return Count(c.Count, "file has", "files have") + " two versions. Which ones: lunafold status"
}
