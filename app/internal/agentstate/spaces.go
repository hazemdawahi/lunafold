package agentstate

import (
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// SpaceOf finds the space that cwdAbs belongs to: LinkedOf, but for a folder that is kept on one computer, which counts as
// outside every space (keep-here.md §1). Whoever sends something of a folder asks this one.
func SpaceOf(p contract.PathProfile, cwdAbs string) (spaceID, rel string, ok bool) {
	spaceID, rel, ok = LinkedOf(p.Spaces, cwdAbs)
	if !ok || p.Outside(spaceID, rel) {
		return "", "", false
	}
	return spaceID, rel, true
}

// Private says whether nothing of a session may leave this device (keep-here.md §2): the folder it was started in, or is in
// now, is kept, or one of its lines was written in a kept folder since the click. It is the one question about that.
func Private(p contract.PathProfile, s contract.LocalSession) bool {
	yes, _ := foldersOf(p).private(s)
	return yes
}

// LinkedOf finds the space whose folder contains cwdAbs, kept or not (stream.md §7.5): the space id and the cwd relative
// to the space root ("" for the root, slash-separated, NFC). Space roots are compared as configured
// and as realpaths, in NFC: a disk can have the name in the other form. The longest root wins.
func LinkedOf(spaces map[string]string, cwdAbs string) (spaceID, rel string, ok bool) {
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
