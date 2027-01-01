package sync

import (
	"context"
	"maps"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A folder that another computer kept to itself syncs here again only when a computer signed that (keep-here.md §10). The hub's list alone
// says that it stops, never that it starts.

// unopened is a folder that the hub alone says syncs again: its name there, and when it was asked last.
type unopened struct {
	name string
	at   time.Time
}

// opened makes that signature after this device's own "Sync again", and looks for it after somebody else's. theirs and deleted are what the hub has at
// the places of the folder. An error: the folder stays as it is, and it is asked again later.
func (e *engine) opened(ctx context.Context, l contract.Lift, theirs map[string]*contract.Entry, deleted map[string]*contract.SignedGone) error {
	if !e.signs() || l.Opened == "" {
		return nil
	}
	p := l.Opened
	delete(e.keeps.unopened, l.Path)
	e.keeps.told = toldSigned{} // for its line
	k, err := e.stamps.at(p)
	if err != nil {
		return err
	}
	rules := e.signed
	rules.stays = nil // it stays here for as long as this says no
	if l.Theirs == 0 {
		if !e.laptop() || deleted[p] != nil {
			return nil
		}
		c := contract.Change{Op: contract.OpMkdir, Path: p, Base: contract.BaseAbsent()}
		before := k.Stamp
		if en := theirs[p]; en != nil {
			c.Base, c.MtimeMs = contract.BaseVersion(en.Version), &en.MtimeMs
			if rules.check(incoming{Path: p, Entry: en, Signed: en.Signed}).Why == "" {
				before = max(before, en.Signed.Stamp) // a folder has no text that somebody could lose
			}
		}
		put, err := e.signed.sign(e.nowMs(), []contract.Change{c}, []int64{before})
		if err != nil {
			return err
		}
		c = put[0].Change
		c.Signed = &put[0].Signed
		cctx, cancel := context.WithTimeout(ctx, opTimeout)
		defer cancel()
		res, err := e.s.deps.Storage.Commit(cctx, e.ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(e.s.id.now()), Changes: []contract.Change{c}})
		if err != nil {
			return err
		}
		for _, r := range res.Results {
			if r.Path == p && r.Entry != nil {
				theirs[p] = r.Entry
			}
		}
		_, err = e.stamps.take(p, put[0].K)
		return err
	}
	if theirs[p] == nil && deleted[p] == nil { // the folder is a copy, and the one that the hub had is elsewhere
		theirs, deleted = maps.Clone(theirs), maps.Clone(deleted)
		if err := e.indexBelow(ctx, p, l.Still, theirs, deleted); err != nil {
			return err
		}
	}
	in := incoming{Path: p, Entry: theirs[p]}
	if in.Entry != nil {
		in.Signed = in.Entry.Signed
	} else if deleted[p] != nil { // it was opened, and then it went
		in.Signed = &deleted[p].Signed
	}
	c := rules.check(in)
	if c.Why == "" && c.By.Kind == contract.KindComputer && c.K.Stamp > l.Theirs && (c.K.Stamp > k.Stamp || attackFix && c.K.Stamp == k.Stamp) {
		return nil
	}
	if e.keeps.unopened == nil {
		e.keeps.unopened = map[string]unopened{}
	}
	e.keeps.unopened[l.Path] = unopened{p, e.clock().Now()}
	return contract.NewError(contract.CodeForbidden, "sync: no computer signed that this folder syncs again")
}
