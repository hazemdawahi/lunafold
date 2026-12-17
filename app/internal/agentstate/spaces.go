package agentstate

import (
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// SpaceOf finds the space that contains cwdAbs (stream.md §7.5): the space id and the cwd relative
// to the space root ("" for the root, slash-separated, NFC). Space roots are compared as configured
// and as realpaths; the longest root wins.
func SpaceOf(spaces map[string]string, cwdAbs string) (spaceID, rel string, ok bool) {
	if !filepath.IsAbs(cwdAbs) {
		return "", "", false
	}
	cwd := filepath.Clean(cwdAbs)
	type cand struct{ id, root string }
	var cands []cand
	for id, root := range spaces {
		if root == "" || !filepath.IsAbs(root) {
			continue
		}
		cands = append(cands, cand{id, filepath.Clean(root)})
		if real, err := filepath.EvalSymlinks(root); err == nil && real != filepath.Clean(root) {
			cands = append(cands, cand{id, real})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if len(cands[i].root) != len(cands[j].root) {
			return len(cands[i].root) > len(cands[j].root)
		}
		return cands[i].id < cands[j].id
	})
	for _, c := range cands {
		switch {
		case cwd == c.root:
			return c.id, "", true
		case strings.HasPrefix(cwd, c.root+"/") || c.root == "/":
			r := strings.TrimPrefix(strings.TrimPrefix(cwd, c.root), "/")
			return c.id, norm.NFC.String(filepath.ToSlash(r)), true
		}
	}
	return "", "", false
}
