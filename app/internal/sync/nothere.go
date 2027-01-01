package sync

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// NotHereIn is contract.SyncerNotHere. Every version that stays out of this disk has an unsafe_path warning until it is here, and a
// start hears of each: of one that this device could not write by RefusedIn, of a database by InUseIn, and of any other here. So a
// rule that somebody adds is on one of the lists by itself.
func (s *Syncer) NotHereIn(ns, folder string) (out []contract.NotHere) {
	e := s.engine(ns)
	if e == nil {
		return nil
	}
	e.mu.Lock()
	for k, w := range e.st.warnings {
		p, _ := w.Details["path"].(string)
		rule, _ := w.Details["rule"].(string)
		switch {
		case w.Code == contract.WarnProtectedChangePending:
			paths, _ := w.Details["paths"].([]string)
			for _, p := range paths {
				out = append(out, contract.NotHere{Path: p, Rule: contract.RuleReview})
			}
		case w.Code == contract.WarnGitdirOutsideSpace && p != "":
			out = append(out, contract.NotHere{Path: p, Rule: string(w.Code)})
		case w.Code != contract.WarnUnsafePath, p == "", k == warnKey(w.Code, diskFullKey), w.Details["database"] == true, slices.Contains(staleRules, rule):
		default:
			out = append(out, contract.NotHere{Path: p, Rule: rule})
		}
	}
	e.mu.Unlock()
	named := map[string]bool{}
	for _, n := range out {
		named[n.Path] = true
	}
	out = slices.DeleteFunc(out, func(n contract.NotHere) bool {
		for a := parentOf(n.Path); a != ""; a = parentOf(a) {
			if named[a] { // it is named with that folder
				return true
			}
		}
		return !isUnder(n.Path, folder) && !isUnder(folder, n.Path)
	})
	for i, n := range out {
		if n.Rule == "" {
			out[i].Link = linkAbove(e.root, n.Path)
		}
	}
	slices.SortFunc(out, func(a, b contract.NotHere) int { return cmp.Compare(a.Path, b.Path) })
	return out
}

// linkAbove is the first part of p that is a link on this disk; p when nobody finds one.
func linkAbove(root, p string) string {
	for i := range len(p) + 1 {
		if i < len(p) && p[i] != '/' {
			continue
		}
		if st, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p[:i]))); err == nil && !st.IsDir() && !st.Mode().IsRegular() {
			return p[:i]
		}
	}
	return p
}
