package sync

import (
	"runtime"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// FolderRules are the ignore rules inside one folder of a space (state.md §10.1), as its rule files on the disk say, for
// a part of this program that looks through a project by itself: a folder that the file sync leaves out is on no other
// device.
type FolderRules struct{ f *frame }

// folderRules decides as a device without never-sync overrides does.
var folderRules = newRules(nil, false)

// NewFolderRules returns the rules above a space's own folder: only the built-in ones.
func NewFolderRules() FolderRules {
	fold := contract.FoldNone
	if runtime.GOOS == "darwin" { // its volumes fold names by default (as contract.IsNeverSyncedHere)
		fold = contract.FoldAPFS
	}
	return FolderRules{&frame{fold: fold}}
}

// In returns the rules inside the folder dir ("" is the space's own), which holds these rule files (nil: it does not).
func (r FolderRules) In(dir string, gitignore, lunafoldignore, exclude []byte) FolderRules {
	return FolderRules{r.f.child(gitignore, lunafoldignore, exclude, dir)}
}

// LeavesOut reports whether the file sync leaves out the folder p, which stands in the folder of these rules.
func (r FolderRules) LeavesOut(p string) bool {
	return !ValidPath(p) || folderRules.decide(r.f, p, true).excluded
}

// Names reports whether a .lunafoldignore leaves out the file p, whatever a .gitignore or the never-synced list says.
func (r FolderRules) Names(p string) bool {
	k, _, keyed := r.f.keyed(p, false)
	return lastMatch(r.f.lunafold, p, false) == 1 || keyed && lastMatch(r.f.lunafoldKey, k, false) == 1
}

// BuiltIn reports whether the built-in rules leave out the file p (state.md §10.2), as what an editor keeps beside one that is open.
func BuiltIn(p string) bool { return lastMatch(builtinPatterns, p, false) > 0 }

// Allowed reports whether these never-sync overrides (LocalSpace.NeverSyncOverrides) let the file p, or a folder above it,
// sync from this computer.
func Allowed(overrides []string, p string) bool { return newRules(overrides, true).overridden(p) }

// ValidPath reports whether p is a path of a space other than its own folder (state.md §5.1).
func ValidPath(p string) bool { return pathRule(p) == "" }
