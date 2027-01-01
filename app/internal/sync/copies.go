package sync

import (
	"cmp"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The files of which two versions lie side by side (state.md §8): what `lunafold status` says of conflict copies. It comes from the names
// in the index alone, so a restart and a computer that joined later know it too. Only a copy that a result made is in no index.

// conflictMark is what conflictName puts into a name.
var conflictMark = regexp.MustCompile(` \(conflict from [A-Za-z0-9 _-]+ [0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{6}(?: [0-9]+)?\)`)

// originalOf is the path that p is a conflict copy of by its name, "" for any other. The kept commits of git are inside a .git.
func originalOf(p string) string {
	if !strings.Contains(p, " (conflict from ") || inGit(p) { // asked for every file
		return ""
	}
	name := baseOf(p)
	at := conflictMark.FindAllStringIndex(name, -1)
	if len(at) == 0 {
		return ""
	}
	last := at[len(at)-1] // of a copy of a copy the newest mark
	return joinPath(parentOf(p), name[:last[0]]+name[last[1]:])
}

// noteCopyAt keeps sideCopies after a change of the record at p, nil for none. The caller holds recMu.
func (e *engine) noteCopyAt(p string, r *record) {
	if originalOf(p) == "" {
		return
	}
	if r.observed() {
		e.sideCopies[p] = true
	} else {
		delete(e.sideCopies, p)
	}
}

// noteResultCopy notes the copy cp of a file that a result took the place of (landResult): git ignores it, so no record has it. It is
// looked for on the disk (Copies), and those that went are forgotten here.
func (e *engine) noteResultCopy(cp string) {
	maps.DeleteFunc(e.meta.ResultCopies, func(p string, _ bool) bool {
		st, err := e.lstatPath(p)
		return err == nil && st.Kind == kindNone
	})
	if e.meta.ResultCopies == nil {
		e.meta.ResultCopies = map[string]bool{}
	}
	e.meta.ResultCopies[cp], e.metaDirty = true, true
	e.recMu.Lock()
	defer e.recMu.Unlock()
	e.sideCopies[cp] = false
}

// Copies is contract.SyncerCopies.
func (s *Syncer) Copies(ns string) *contract.ConflictCopies {
	e := s.engine(ns)
	if e == nil {
		return nil
	}
	all := e.secondVersions()
	if e.space.Kept != nil { // what is kept on one computer does not sync, and its records stand still
		look := e.space.Look() // the engine's own is for its goroutine
		all = slices.DeleteFunc(all, func(f contract.FlushConflict) bool { return look(f.Copy, false) == contract.KeepKept })
	}
	if len(all) == 0 {
		return nil
	}
	versions := map[string]int64{} // of each file, by the path of the first one
	for _, f := range all {
		versions[f.Path] = max(versions[f.Path], 1) + 1
	}
	first := slices.Sorted(maps.Keys(versions))
	c := &contract.ConflictCopies{Count: int64(len(first))}
	first = first[:min(len(first), linePaths)]
	all = slices.DeleteFunc(all, func(f contract.FlushConflict) bool { return !slices.Contains(first, f.Path) })
	slices.SortFunc(all, func(a, b contract.FlushConflict) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Copy, b.Copy))
	})
	named := map[string]int{}
	for _, f := range all {
		if named[f.Path]++; named[f.Path] > linePaths {
			continue
		}
		if n := versions[f.Path]; n > 2 {
			f.Versions = n
		}
		c.Files = append(c.Files, f)
	}
	return c
}

// secondVersions are the conflict copies that lie here beside their files.
func (e *engine) secondVersions() (all []contract.FlushConflict) {
	e.recMu.RLock()
	defer e.recMu.RUnlock()
	inIndex := func(p string) bool { return e.recs[p].observed() }
	onDisk := func(p string) bool {
		_, err := os.Lstat(filepath.Join(e.space.Path, filepath.FromSlash(e.localPath(p))))
		return err == nil
	}
	for p, indexed := range e.sideCopies {
		here := inIndex
		if !indexed {
			here = onDisk
		}
		// What lies beside a database is never named alone: who renames or deletes it takes the rows from a database.
		if _, part := dbOf(p); part != dbMain || !here(p) {
			continue
		}
		f := contract.FlushConflict{Path: originalOf(p), Copy: p}
		if !here(f.Path) {
			// There is one version then, or a person gave the name. Of a long name that was cut nobody knows which file it was.
			if f.Cut = len(baseOf(p)) > contract.SegmentMaxBytes-utf8Cut; !f.Cut {
				continue
			}
		}
		if here(walOf(p)) || here(walOf(f.Path)) {
			f.With = dbSuffixes[dbWal]
		}
		all = append(all, f)
	}
	return all
}

// utf8Cut is how much shorter than the limit a cut name can be: it ends before a character that did not fit.
const utf8Cut = 3
