package statustext

import (
	"path"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const oneOfTwo = "keep one, and delete or rename the other."

// Copies are the lines about files of which two versions lie side by side (state.md §8), for one folder: which file, where the second
// version is, and what to do. in puts a path of the folder as the person knows it.
func Copies(c *contract.ConflictCopies, in func(string) string) (lines []string) {
	if c == nil {
		return nil
	}
	for _, f := range c.Files {
		lines = append(lines, in(f.Path)+" has two versions. The second one is beside it: "+Safe(path.Base(f.Copy))+".")
	}
	if len(lines) == 1 && c.Count == 1 {
		return []string{lines[0] + " Compare them, " + oneOfTwo}
	}
	if more := c.Count - int64(len(lines)); more > 0 {
		lines = append(lines, Count(more, "more file has", "more files have")+" two versions.")
	}
	return append(lines, "Compare each two, "+oneOfTwo)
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
