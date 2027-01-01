package sync

import (
	"context"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// holdGuard records a commit the router holds for confirmation (409 mass_delete_guard): its paths
// stay as they are locally and are not committed again while it is pending (state.md §9).
func (e *engine) holdGuard(conf contract.GuardConfirmation, batch []change) {
	paths := make([]string, 0, len(batch))
	for _, c := range batch {
		paths = append(paths, c.path)
		e.hold(c.path)
		e.putBack(c)
	}
	for i, g := range e.meta.Guards {
		if g.ConfirmationID == conf.ConfirmationID && conf.ConfirmationID != "" {
			e.meta.Guards[i].Paths = mergePaths(g.Paths, paths)
			e.metaDirty = true
			return
		}
	}
	g := heldGuard{ConfirmationID: conf.ConfirmationID, Reason: string(conf.Reason), DeleteCount: conf.DeleteCount, ChangeCount: conf.ChangeCount, Paths: paths, CreatedAt: conf.CreatedAt}
	e.meta.Guards = append(e.meta.Guards, g)
	e.metaDirty = true
	e.log.Warn("mass delete held for confirmation", "confirmationId", conf.ConfirmationID, "deleteCount", conf.DeleteCount)
}

func mergePaths(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range append(append([]string(nil), a...), b...) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// heldByGuard reports whether p is part of a held commit (or below a held recursive delete).
func (e *engine) heldByGuard(p string) bool {
	for _, g := range e.meta.Guards {
		for _, q := range g.Paths {
			if isUnder(p, q) {
				return true
			}
		}
	}
	return false
}

// guardHeldBelow reports whether a held commit has a path strictly below p.
func (e *engine) guardHeldBelow(p string) bool {
	for _, g := range e.meta.Guards {
		if aboveAny(p, g.Paths) {
			return true
		}
	}
	return false
}

// confirmedGuard is a held commit the owner confirmed: the router applied it as commit seq. A
// folder of its paths that is still there at its old version once the pull read seq was kept by
// the router with what another device wrote into it while the delete waited (state.md §9): the
// owner is told which entries those are (keptAfterPull).
type confirmedGuard struct {
	seq   int64
	paths []string
}

// guardResolved handles guard.resolved: confirmed → the router applied the held commit, which
// arrives through the feed; rejected, expired or failed → the deleted paths are restored locally
// from the index and the held puts are committed again (state.md §9).
func (e *engine) guardResolved(ctx context.Context, msg contract.GuardResolvedMsg) {
	e.pullForced = true
	if msg.Seq != nil {
		e.noteHead(*msg.Seq)
	}
	idx := -1
	for i, g := range e.meta.Guards {
		if g.ConfirmationID == msg.ConfirmationID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	g := e.meta.Guards[idx]
	e.meta.Guards = append(e.meta.Guards[:idx:idx], e.meta.Guards[idx+1:]...)
	e.metaDirty = true
	if msg.Decision == string(contract.GuardConfirmed) {
		e.meta.DeleteMarks = append(e.meta.DeleteMarks, deleteMark{At: e.s.id.now().UnixMilli(), Count: g.DeleteCount})
		if msg.Seq != nil {
			e.confirmed = append(e.confirmed, confirmedGuard{seq: *msg.Seq, paths: g.Paths})
		}
		held := map[string]bool{}
		for _, p := range g.Paths {
			held[p] = true
		}
		e.pending = slices.DeleteFunc(e.pending, func(c change) bool { return held[c.path] }) // the router commits them
		e.behindNew = true
		e.paid(g.Paths...)
		if e.signs() {
			e.markDirty(g.Paths...) // what the feed does not show signed goes again
		}
		return
	}
	var dropped map[string]localStat
	if g.Reason == string(contract.GuardMassChange) && msg.Decision == string(contract.GuardRejected) {
		dropped = e.dropChanges(g.Paths)
	}
	for _, p := range g.Paths {
		if _, ok := dropped[p]; ok {
			continue
		}
		e.restoreTree(p, nil)
		e.markDirty(p)
	}
	e.log.Info("mass delete not confirmed; restoring the files", "confirmationId", g.ConfirmationID, "decision", msg.Decision)
}

// dropChanges has the hub's versions replace what is here at the paths, whose changes the person did not want (state.md §9). What is here
// goes into kept/files first. Where that does not work nothing is replaced, and the changes ask once more. It returns those that go.
func (e *engine) dropChanges(paths []string) map[string]localStat {
	stats, names := map[string]localStat{}, []string{}
	for _, p := range paths {
		r := e.recs[p]
		if !r.remote() || !r.observed() || r.Kind == contract.EntryDir || inGit(p) {
			continue
		}
		if cur, err := e.lstatPath(p); err == nil && (cur.Kind == kindFile || cur.Kind == kindSymlink) && !e.asSynced(p, cur, r) {
			stats[p], names = cur, append(names, e.localPath(p))
		}
	}
	if len(names) == 0 {
		return nil
	}
	if err := e.keepFirst(names...); err != nil {
		e.log.Warn("what is here could not be kept, so it stays in place", "files", len(names), "err", err)
		return nil
	}
	for p, cur := range stats {
		// What is here counts as an older version from now on, which the hub's replaces: an edit after this is another one, and stays.
		r, err := *e.recs[p], error(nil)
		if cur.Kind == kindSymlink {
			r.Target, err = e.fs.readlink(e.localPath(p))
			r.ContentID = contract.SymlinkContentID(r.Target)
		} else {
			var d Digest
			d, _, err = e.hashFile(e.localPath(p))
			r.ContentID, r.Exec = d.ContentID, cur.exec()
		}
		if err != nil {
			delete(stats, p) // it asks once more
			continue
		}
		r.Kind, r.Local, r.Behind = entryKindOf(cur.Kind), cur, true
		e.setRec(p, &r)
		e.refetch[p] = false
	}
	e.pending = slices.DeleteFunc(e.pending, func(c change) bool { _, back := stats[c.path]; return back })
	e.signal()
	return stats
}
