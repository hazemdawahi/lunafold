package sync

import (
	"context"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a hub says beside the signed entries (state.md §18.5): the op of the feed, who this device is, whether the space folds names, and
// why it refuses a change. None of it is signed, so none of it renames, moves, copies, gives back or takes away a file. At most a
// change waits.

// saidOp is the op of an item of the feed. With a Book the entry says it, or that there is none.
func (e *engine) saidOp(it contract.ChangeItem) contract.CommitOp {
	switch {
	case !e.signs():
		return it.Op
	case it.Entry == nil:
		return contract.OpDelete
	}
	return opOf(*it.Entry)
}

// keepCase keeps the first answer of the hub whether the space folds names, on the disk. No hub changes it later (files-api.md §4), and
// two files whose names differ only in case would else get other names.
func (e *engine) keepCase() {
	if !e.signs() {
		return
	}
	first, other := e.s.id.fixCase(e.ns, e.meta.FoldsCase)
	if first != nil && e.meta.FoldsCase == nil {
		e.meta.FoldsCase, e.metaDirty = first, true
	}
	if other && !e.foldsSaid {
		e.foldsSaid = true
		e.log.Warn("the hub says something else now about names that differ only in case, and it is not used", "folds", *first)
	}
}

// refusedByWord is commitFailed for a refusal with a Book. ok: what it names waits, and rest goes on. Else commitFailed goes on: this
// device knows of a signed entry that the hub can mean, or no file here depends on the answer.
func (e *engine) refusedByWord(ctx context.Context, batch []change, no error) (rest []change, ok bool, err error) {
	p := detailString(errDetails(no), "path")
	i := slices.IndexFunc(batch, func(c change) bool { return c.path == p })
	switch contract.CodeOf(no) {
	case contract.CodeMassDeleteGuard:
		if !e.laptop() {
			return nil, false, nil
		}
		e.hubRefused(no, batch...) // a computer asks its person itself, before it signs (state.md §18.7)
		return nil, true, nil
	case contract.CodeCaseConflict:
		if i < 0 {
			return batch, false, no // it names something that nobody sent: all of it waits
		} else if inGit(p) || e.knowsTwin(p, batch) {
			return nil, false, nil
		}
		// What is below a folder waits with it: sent alone, it would bring the folder back into the commit (eachPath), and hold up all the rest.
		// But a disk that folds names can have the hub's files in this folder, and their deletes must not go without it.
		if e.diskFold() == contract.FoldNone {
			below := func(c change) bool { return isUnder(c.path, p) }
			rest = slices.DeleteFunc(slices.Clone(batch), below)
			e.hubRefused(no, slices.DeleteFunc(slices.Clone(batch), func(c change) bool { return !below(c) })...)
			return rest, true, nil
		}
	case contract.CodeNotFound:
		if i < 0 || batch[i].op != contract.OpDelete {
			return nil, false, nil
		}
		if en, _, err := e.indexNow(ctx, p); err != nil {
			return batch, false, err
		} else if en == nil {
			return nil, false, nil
		}
	case contract.CodeNotGitAuthority:
		if i < 0 {
			return nil, false, nil
		}
	default:
		return nil, false, nil
	}
	e.hubRefused(no, batch[i])
	return slices.Delete(slices.Clone(batch), i, i+1), true, nil
}

// onlySaid reports whether nothing that this device knows says why the hub refuses c with a word about folders. again are the deletes that go
// with it.
func (e *engine) onlySaid(c change, code contract.ErrorCode, again map[string]bool) bool {
	switch {
	case !e.signs():
		return false
	case code != contract.CodeDirNotEmpty:
		return c.op == contract.OpDelete // what is new waits in any case
	case c.kind == contract.EntryDir:
		return false
	}
	return c.op == contract.OpDelete || !e.knowsBelow(c.path, again)
}

// hubRefused has changes wait, named in the status. They go again right after the next pull, which brings what an honest hub means, and
// from then on later and later (refusedDue).
func (e *engine) hubRefused(no error, changes ...change) {
	e.pullForced = true
	e.putBack(changes...)
	first := true
	e.mu.Lock()
	for _, c := range changes {
		first = first && e.owed[c.path].refused == nil
	}
	e.mu.Unlock()
	why := contract.NewError(contract.CodeOf(no), "the hub refused it")
	why.Retryable = false
	e.blamed = nil
	e.refuse(why, changes)
	for _, c := range changes {
		if first {
			e.retryLater(c.path)
		}
	}
}

// knowsTwin reports whether this device knows an entry of the hub whose path differs from p in case alone, and which batch does not delete.
func (e *engine) knowsTwin(p string, batch []change) bool {
	key := fold(p)
	for q, r := range e.recs {
		if q != p && r.remote() && fold(q) == key {
			return !slices.ContainsFunc(batch, func(c change) bool { return c.path == q && c.op == contract.OpDelete })
		}
	}
	return false
}

// knowsBelow reports whether this device knows an entry of the hub below p that is not among those that go.
func (e *engine) knowsBelow(p string, goes map[string]bool) bool {
	for q, r := range e.recs {
		if q != p && r.remote() && !goes[q] && isUnder(q, p) {
			return true
		}
	}
	return false
}
