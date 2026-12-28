package agentstate

import (
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// SpaceOf finds the space that contains cwdAbs (stream.md §7.5): the space id and the cwd relative
// to the space root ("" for the root, slash-separated, NFC). Space roots are compared as configured
// and as realpaths, in NFC: a disk can have the name in the other form. The longest root wins.
func SpaceOf(spaces map[string]string, cwdAbs string) (spaceID, rel string, ok bool) {
	if runtime.GOOS == "windows" {
		return windowsSpaceOf(spaces, cwdAbs, canonicalPath)
	}
	if !filepath.IsAbs(cwdAbs) {
		return "", "", false
	}
	cwd := norm.NFC.String(filepath.Clean(cwdAbs))
	type cand struct{ id, root string }
	var cands []cand
	for id, root := range spaces {
		if root == "" || !filepath.IsAbs(root) {
			continue
		}
		cands = append(cands, cand{id, norm.NFC.String(filepath.Clean(root))})
		if real, err := filepath.EvalSymlinks(root); err == nil && real != filepath.Clean(root) {
			cands = append(cands, cand{id, norm.NFC.String(real)})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if len(cands[i].root) != len(cands[j].root) {
			return len(cands[i].root) > len(cands[j].root)
		}
		return cands[i].id < cands[j].id
	})
	const sep = string(filepath.Separator)
	for _, c := range cands {
		if cwd == c.root {
			return c.id, "", true
		}
		if r, in := strings.CutPrefix(cwd, strings.TrimSuffix(c.root, sep)+sep); in {
			return c.id, filepath.ToSlash(r), true
		}
	}
	return "", "", false
}
