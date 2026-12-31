package sync

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The separate way for very large files is asleep (data-moves.md §2.1): this device has no data layer, and every file is an
// ordinary one. What an earlier program left in the records, and what the router says of a machine that still has such a file, is
// here.

// ruleNewerElsewhere is the unsafe_path rule of a file whose newer version is only on a machine with an earlier program.
const ruleNewerElsewhere = "newer_elsewhere"

// allOrdinary makes the records of big files, which an earlier program left, records of ordinary files, once and before anything of
// a round looks at them. Nothing on the disk is touched. What the file here is decides: one with other bytes than the version of its
// record goes up on top of that version, and one that is not here is fetched. No delete comes of it: that program could have taken
// the file away itself.
func (e *engine) allOrdinary(ctx context.Context) error {
	if e.s.deps.Data != nil || e.ordinary {
		return nil
	}
	var paths []string
	for p, r := range e.recs {
		// One of those that the data layer had still to let go of has no number: its program was stopped in the middle (stillHeld).
		if _, owed := e.frees[p]; r.Data || owed && r.Local.Ino == 0 {
			paths = append(paths, p)
		}
	}
	entries, err := e.entriesOf(ctx, paths)
	if err != nil {
		return err
	}
	var all []contract.Entry // once: that program heard of big files elsewhere without a change of their entries
	if e.meta.Marks {
		if all, _, err = e.listIndex(ctx); err != nil {
			return err
		}
	}
	marks := false
	for _, p := range paths {
		r, en := *e.recs[p], entries[p]
		cur, err := e.lstatPath(p)
		here := err == nil && cur.Kind != kindNone
		if en != nil && en.Data && en.DataOn == "" && here && r.observed() && unchanged(cur, r.Local) {
			marks = true // the router is one of before, which keeps this file itself and refuses its text here: it stays as it is meanwhile
			continue
		}
		switch {
		case !here || !r.Data:
			r.Local, r.LocalName = localStat{}, ""
		case !e.stillEntry(&r, cur):
			r.Local = localStat{Kind: kindFile, Size: r.Size} // no file has this number, so the next look finds a change
		}
		r.Data, r.Line, r.Edited, r.Never, r.Was = false, false, false, false, nil
		if en == nil && e.mine() != nil { // the list of entries has only this server's projects
			if en, err = e.indexEntry(ctx, p); err != nil {
				return err
			}
		}
		if en == nil {
			e.delRec(p)
			continue
		}
		e.setRec(p, &r)
		if !r.observed() || r.Version != en.Version {
			e.refetch[p] = false
		} else if r.Local.Ino != 0 {
			e.nameNewer(en)
		}
	}
	for i := range all {
		e.nameNewer(&all[i])
		marks = marks || all[i].Data && all[i].DataOn == "" // the router is older than this program: the next connection looks again
	}
	for _, p := range e.warnedKeys(contract.WarnUnsafePath) {
		if e.unsafeRule(p) == ruleBigFilesClosed {
			e.refetch[p] = false // it waited for records that nobody opens any more
		}
	}
	clear(e.frees)
	if e.ordinary = true; len(paths) > 0 || e.meta.Marks {
		e.meta.Marks, e.metaDirty, e.fullDue = marks, true, true
		e.persist()
	}
	return nil
}

// nameNewer warns of the file of en while a newer version of it is only on another machine, whose program has to be updated. The
// router says that beside the entry. What is here is the older one, and neither an empty nor a deleted file.
func (e *engine) nameNewer(en *contract.Entry) {
	r := e.recs[en.Path]
	switch {
	case en.DataOn != "" && en.Kind == contract.EntryFile && r.observed() && r.Version == en.Version:
		e.warn(contract.WarnUnsafePath, en.Path, "a newer version of this file is only on another machine, whose Lunafold needs an update",
			map[string]any{"path": en.Path, "rule": ruleNewerElsewhere, "device": en.DataOn})
	case en.DataOn == "" && e.unsafeRule(en.Path) == ruleNewerElsewhere:
		e.clearWarn(contract.WarnUnsafePath, en.Path)
	}
}

// nameAllNewer is nameNewer for what was applied.
func (e *engine) nameAllNewer(items []applyItem) {
	for _, it := range items {
		if it.entry != nil && e.s.deps.Data == nil {
			e.nameNewer(it.entry)
		}
	}
}
