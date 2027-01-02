package sync

import (
	"cmp"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The list of Syncer.AtHome: what the rules, or the disk, keep on this device for good. Each look at the disk puts it on the list
// anew, as it does with the list of Unsent.

// atHome notes an entry that does not go up, by the reason of the rules or by its kind.
func (o *scanOut) atHome(p string, kind fileKind, d decision) {
	var why contract.HomeWhy
	if contract.IsValuesFile(p) && kind != kindDir && !inGit(p) && !BuiltIn(p) {
		o.env[p] = true
	}
	switch {
	case inGit(p) || contract.IsValuesFile(p) || kind == kindOther:
		return
	case d.reason == "gitignore", d.reason == "lunafoldignore", d.reason == reasonKept, d.reason == "never_synced" && d.earlier:
		why = contract.HomeIgnored
	case d.reason == reasonLeft:
		why = contract.HomeLeft
	case d.reason == "never_synced":
		why = contract.HomePrivate
	case !d.excluded && kind == kindReparse:
		why = contract.HomeElsewhere
	default:
		return
	}
	if kind == kindDir {
		p += "/"
	}
	o.home[p] = why
}

// drivePath is a path that begins at a drive of a Windows PC.
var drivePath = regexp.MustCompile(`^[A-Za-z]:`)

// leadsOut reports whether the symlink at p means a place outside of the space, or names its whole path, which is another one on
// every other machine.
func leadsOut(p, target string) bool {
	target = strings.ReplaceAll(target, `\`, "/")
	to := path.Join(parentOf(p), target)
	return path.IsAbs(target) || drivePath.MatchString(target) || to == ".." || strings.HasPrefix(to, "../")
}

// noteHome takes what a look saw, with e.mu held.
func (e *engine) noteHome(out *scanOut) {
	maps.DeleteFunc(e.home, func(p string, _ contract.HomeWhy) bool {
		p = strings.TrimSuffix(p, "/")
		return out.covers(p) || out.excludedAt(parentOf(p)) // a rule leaves out the folder around it by now, and that one is on the list
	})
	maps.Copy(e.home, out.home)
	other := e.env == nil
	if other {
		e.env = map[string]bool{}
	}
	unknown := e.rulesUnknown() // there a folder counts as left out only for now
	maps.DeleteFunc(e.env, func(p string, _ bool) bool {
		gone := !out.env[p] && !underAny(p, unknown) && (out.covers(p) || out.excludedAt(parentOf(p)))
		other = other || gone
		return gone
	})
	for p := range out.env {
		other = other || !e.env[p]
		e.env[p] = true
	}
	if other && e.s.deps.EnvFiles != nil {
		e.s.deps.EnvFiles(e.ns, slices.Sorted(maps.Keys(e.env)))
	}
	for p, it := range out.items {
		if it.st.Kind != kindSymlink && !it.link || inGit(p) || lastMatch(builtinPatterns, p, true) > 0 { // a folder .venv is not named either
			continue
		}
		if e.home[p] = linkInside; leadsOut(p, it.target) {
			e.home[p] = contract.HomeLink
		}
	}
}

// linkInside is a symlink to a place in the space, in engine.home alone: AtHome looks where that leads.
const linkInside contract.HomeWhy = "inside"

// staysBehind reports whether what the symlink at p leads to stays on this device, for a reason of home or because it lies outside after
// all, by way of another link. root is that of the space without links in it.
func (e *engine) staysBehind(home map[string]contract.HomeWhy, root, p string) bool {
	real, err := filepath.EvalSymlinks(filepath.Join(e.root, filepath.FromSlash(p)))
	if err != nil {
		return false // nothing is behind it here either
	}
	at, err := filepath.Rel(root, real)
	if err != nil || !filepath.IsLocal(at) {
		return true
	}
	for to := nfc(filepath.ToSlash(at)); to != "" && to != "."; to = parentOf(to) {
		if why := cmp.Or(home[to], home[to+"/"]); why != "" && why != linkInside {
			return true
		}
	}
	return false
}

// homeBelow is the list of folder and below, by reason, without what the other machines make from git's data (asInGit).
func (e *engine) homeBelow(folder string) map[contract.HomeWhy][]string {
	tracked := e.asInGit(folder)
	e.mu.Lock()
	defer e.mu.Unlock()
	by := map[contract.HomeWhy][]string{}
	for p, why := range e.home {
		if (folder == "" || isUnder(p, folder)) && !tracked[p] {
			by[why] = append(by[why], p)
		}
	}
	return by
}

// Private is contract.SyncerPrivate.
func (s *Syncer) Private(ns, folder string) []string {
	if e := s.engine(ns); e != nil {
		return e.homeBelow(folder)[contract.HomePrivate]
	}
	return nil
}

// AtHome is contract.SyncerHome.
func (s *Syncer) AtHome(ns, folder string) (out []contract.HomeFiles) {
	e := s.engine(ns)
	if e == nil {
		return nil
	}
	by := e.homeBelow(folder)
	by[contract.HomeLink] = slices.DeleteFunc(by[contract.HomeLink], func(p string) bool {
		_, err := os.Stat(filepath.Join(e.root, filepath.FromSlash(p)))
		return err != nil // nothing is behind it here either
	})
	if root, err := filepath.EvalSymlinks(e.root); err == nil && len(by[linkInside]) > 0 {
		e.mu.Lock()
		home := maps.Clone(e.home)
		e.mu.Unlock()
		for _, p := range by[linkInside] {
			if e.staysBehind(home, root, p) {
				by[contract.HomeLink] = append(by[contract.HomeLink], p)
			}
		}
	}
	for _, why := range contract.HomeWhys {
		files := by[why]
		if len(files) == 0 {
			continue
		}
		slices.SortFunc(files, func(a, b string) int {
			deep := func(p string) int { return strings.Count(strings.TrimSuffix(p, "/"), "/") }
			return cmp.Or(cmp.Compare(deep(a), deep(b)), cmp.Compare(a, b))
		})
		out = append(out, contract.HomeFiles{Why: why, Count: int64(len(files)), Files: files[:min(len(files), contract.FlushPendingMax)]})
	}
	return out
}
