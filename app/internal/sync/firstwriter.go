package sync

import (
	"cmp"
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// firstOwn gives a computer that has no file at a protected path the newest version there that no machine wrote, before
// the machine's version it waits for review (state.md §10.4, D-879). It returns the change to apply in the place of it,
// which is it itself when there is no such version. wait: the router could not say now.
func (e *engine) firstOwn(ctx context.Context, it applyItem) (own applyItem, wait bool) {
	if it.entry == nil || e.recs[it.path] != nil || e.noOwn[it.path] == it.seq || e.leftOut(it.path) || !e.needsReview(ctx, it, contract.EntryFile) {
		return it, false
	}
	if st, err := e.lstatPath(it.path); err != nil || st.Kind != kindNone {
		return it, false
	}
	en, err := e.ownInHistory(ctx, it.path, it.seq)
	switch {
	case err != nil && e.retryable(err):
		return it, true
	case en == nil:
		if e.noOwn == nil {
			e.noOwn = map[string]int64{}
		}
		e.noOwn[it.path] = it.seq // nobody asks again for the same version
		return it, false
	}
	e.addReview(it, reviewProtected)
	op := contract.OpPut
	if en.Kind == contract.EntryDir {
		op = contract.OpMkdir
	}
	return applyItem{seq: en.Version, path: it.path, op: op, entry: en, writer: en.DeviceID, initial: it.initial,
		signedItem: signedItem{k: e.passed[en.Signed].k}}, false
}

// ownInHistory is the newest version of p before seq that no machine wrote, with its chunks; nil when there is none, or
// when it is a delete. With a Book only versions that check out count, and their machine is the one that signed (state.md §18.14).
func (e *engine) ownInHistory(ctx context.Context, p string, seq int64) (*contract.Entry, error) {
	for before := seq; ; {
		cctx, cancel := context.WithTimeout(ctx, opTimeout)
		page, err := e.s.deps.Storage.History(cctx, e.ns, contract.HistoryOptions{Path: p, BeforeSeq: before, Limit: contract.HistoryPageMax})
		cancel()
		if err != nil {
			return nil, err
		}
		for _, v := range page.Versions {
			by, signed := v.DeviceID, v.Signed
			if e.signs() {
				if v.Entry != nil {
					signed = v.Entry.Signed
				}
				if by = ""; signed != nil {
					by = signed.By
				}
			}
			if e.reviewable(ctx, p, by, cmp.Or(v.Entry, &contract.Entry{})) { // a delete counts like what came after it
				continue
			}
			if v.Entry == nil || v.Op == contract.HistoryMoveOut {
				if e.signs() && e.signed.check(incoming{Path: p, Signed: signed}).Why != "" {
					continue
				}
				return nil, nil
			}
			cctx, cancel := context.WithTimeout(ctx, opTimeout)
			en, err := e.s.deps.Storage.EntryAt(cctx, e.ns, p, v.Seq)
			cancel()
			if err != nil {
				return nil, err
			}
			if !e.signs() {
				return &en, nil
			}
			c := e.signed.check(incoming{Path: p, Entry: &en, Signed: en.Signed})
			if c.Why != "" || e.reviewable(ctx, p, c.By.ID, &en) {
				continue
			}
			e.passed[en.Signed] = passing{c.K, c.By.Kind == contract.KindServer}
			return signerOn(&en, c.By), nil
		}
		if page.NextBeforeSeq == nil || *page.NextBeforeSeq >= before {
			return nil, nil
		}
		before = *page.NextBeforeSeq
	}
}
