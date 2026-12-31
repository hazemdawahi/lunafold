package sync

import (
	"regexp"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The files of which two versions lie side by side (state.md §8): what `lunafold status` says of conflict copies. It comes from the names
// in the index alone, so a restart and a computer that joined later know it too.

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

// Copies is contract.SyncerCopies.
func (s *Syncer) Copies(ns string) *contract.ConflictCopies {
	e := s.engine(ns)
	if e == nil {
		return nil
	}
	e.recMu.RLock()
	defer e.recMu.RUnlock()
	c := &contract.ConflictCopies{}
	for p := range e.sideCopies {
		of := originalOf(p)
		// Without the file itself there is one version, or a person gave the name. A long name was cut, and nobody knows which file it was.
		if !e.recs[of].observed() && len(baseOf(p)) <= contract.SegmentMaxBytes-utf8Cut {
			continue
		}
		if db, part := dbOf(p); part != dbMain && e.sideCopies[db] {
			continue // it goes with its database, which has the line
		}
		c.Count++
		c.Files = insertCopy(c.Files, contract.FlushConflict{Path: of, Copy: p})
	}
	if c.Count == 0 {
		return nil
	}
	return c
}

// utf8Cut is how much shorter than the limit a cut name can be: it ends before a character that did not fit.
const utf8Cut = 3

// insertCopy keeps the first linePaths of them, in the order of their paths.
func insertCopy(files []contract.FlushConflict, f contract.FlushConflict) []contract.FlushConflict {
	i := len(files)
	for i > 0 && (f.Path < files[i-1].Path || f.Path == files[i-1].Path && f.Copy < files[i-1].Copy) {
		i--
	}
	if i == linePaths {
		return files
	}
	files = append(files[:i:i], append([]contract.FlushConflict{f}, files[i:]...)...)
	return files[:min(len(files), linePaths)]
}
