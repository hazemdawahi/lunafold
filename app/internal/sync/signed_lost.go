package sync

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// What a machine wrote before the person lost it (state.md §18.8). The list that the recovery code signed names it. It is out, and nobody was
// there to take what it had sent: so its changes count here until this machine has looked at everything that the hub has, once. The computer
// that came in with that code signs them again before that, any other one after it, as after any other removal. Without this the files of an
// only computer that broke would be lost with it.

// lostBook says whether a change is one of a lost machine, with the rights that this one had.
type lostBook struct {
	syncBook
	lost []contract.LostMachine
}

func (b lostBook) CheckChange(ns string, e contract.Entry, s contract.ChangeSigned) (contract.Machine, error) {
	i := slices.IndexFunc(b.lost, func(m contract.LostMachine) bool { return m.ID == s.By })
	if i < 0 {
		return contract.Machine{}, signing.ErrNotOnList
	}
	m := b.lost[i].Machine
	if m.Kind != contract.KindComputer && (m.Files != contract.FilesAll || e.NeverSyncOverride || !strings.HasPrefix(ns, "spc_")) {
		return contract.Machine{}, signing.ErrMayNot
	}
	if !b.Ever(ns, e, s) {
		return contract.Machine{}, signing.ErrSignature
	}
	return m, nil
}

// lostOne is the lost machine with this id, while its changes count.
func (e *engine) lostOne(id string) (contract.LostMachine, bool) {
	i := slices.IndexFunc(e.lost, func(m contract.LostMachine) bool { return m.ID == id })
	if i < 0 {
		return contract.LostMachine{}, false
	}
	return e.lost[i], true
}

// checkLost is signedRules.check for a change of a lost machine; false: it is of none, or of none that counts. The delete of a server counts for
// nothing once that one left, like after any removal. The machine saw nothing that was signed after the list that took it off: whoever has its
// keys now says so in vain, and a text that is newer than the loss stays (state.md §18.8).
func (e *engine) checkLost(in incoming) (checked, bool) {
	if in.Signed == nil {
		return checked{}, false
	}
	m, lost := e.lostOne(in.Signed.By)
	if !lost || in.Entry == nil && m.Kind != contract.KindComputer || in.Entry != nil && e.lostRest != nil && !e.lostRest[in.Path] {
		return checked{}, false
	}
	rules := e.signed
	rules.book = lostBook{syncBook{e.book}, e.lost}
	c := rules.check(in)
	c.Saw, c.K.Saw, c.Keep = min(c.Saw, m.Until), min(c.K.Saw, m.Until), in.Entry == nil
	return c, true
}

// lookForLost has everything that the hub has looked at once more when the lists name a lost machine since that was done the last time.
func (e *engine) lookForLost() error {
	lists := e.book.Since(0, "")
	if len(lists) == 0 {
		return errors.New("the lists of machines cannot be read")
	}
	read := int64(0)
	if slices.ContainsFunc(lists, func(l contract.TakenList) bool { return listTip{l.N, l.Hash} == e.meta.LostRead }) {
		read = e.meta.LostRead.N
	}
	me := e.book.Me()
	if e.lost = contract.LostSince(lists, me, read); len(e.lost) > 0 {
		e.lookAnew()
	}
	came := slices.IndexFunc(lists, func(l contract.TakenList) bool {
		return slices.ContainsFunc(l.Machines, func(m contract.Machine) bool { return m.ID == me })
	})
	e.lostRest, e.standsFor = nil, e.laptop() && len(contract.LostSince(lists[:came+1], me, read)) > 0
	return nil
}

// standForLost is signLost before the first copy. What stops it stops no file: it goes on after signAgainWaitMs.
func (e *engine) standForLost(ctx context.Context) error {
	if err := e.listsNow(ctx); err != nil || !e.standsFor || e.clock().Now().Before(e.keeps.at) {
		return err
	}
	if err := e.signLost(ctx, nil); ctx.Err() != nil {
		return ctx.Err()
	} else if err != nil {
		e.log.Info("signing again what a lost machine wrote: tried again later", "err", err)
		e.keeps.at = e.clock().Now().Add(contract.SignAgainWaitMs * time.Millisecond)
	}
	return nil
}

// signLost has the computer that came in with the recovery code sign again all that the lost machines wrote, as it stands at the hub and before
// any of it is here (state.md §18.8). It checks their signatures over exactly these versions, and needs no byte for that. So a file without
// room, or a computer that breaks an hour later, keeps nothing from the next one, and the time in which a lost machine counts is short. Their
// deletes nobody signs again. What it leaves out counts as before (lostRest): a server's file that waits for the person, a path where this
// computer knows something else, and a database without the -wal of its version. An error: it goes on later with the rest.
func (e *engine) signLost(ctx context.Context, w *slowWork) error {
	entries, _, _, err := e.listAll(ctx)
	if err != nil {
		return err
	}
	hub := &signedHub{e: e, w: w}
	there, rest, good := map[string]bool{}, map[string]bool{}, map[string]checked{}
	for i := range entries {
		en := &entries[i]
		there[en.Path] = true
		c, lost := e.checkLost(incoming{Path: en.Path, Entry: en, Signed: en.Signed})
		if !lost {
			continue
		}
		k, err := e.stamps.at(en.Path)
		if err != nil {
			return err
		}
		rest[en.Path] = true
		if c.Why == "" && wholeEntry(*en) && (!k.is() || k.Sum == c.K.Sum) && hub.syncs(en.Path) && !e.reviewable(ctx, en.Path, c.By.ID, en) {
			good[en.Path] = c
		}
	}
	var again []incoming
	for i := range entries {
		p := entries[i].Path
		c, ok := good[p]
		if _, part := dbOf(p); !ok || part == dbWal {
			continue
		}
		wal, two := good[walOf(p)]
		if two && (wal.K.Stamp != c.K.Stamp || wal.K.By != c.K.By) || !two && (there[walOf(p)] || entries[i].Wal) {
			continue // no half is signed alone
		}
		again = append(again, c.incoming)
		delete(rest, p)
		if two {
			again = append(again, wal.incoming)
			delete(rest, wal.Path)
		}
	}
	slices.SortStableFunc(again, func(a, b incoming) int { // git's objects first, and its refs and HEADs together
		da, _ := dbOf(a.Path)
		db, _ := dbOf(b.Path)
		return gitUploadPhase(da) - gitUploadPhase(db)
	})
	err = e.stamps.signThese(ctx, hub, e.signed, again, e.nowMs(), func(it incoming) (saw, was int64) {
		m, _ := e.lostOne(it.Signed.By)
		return min(it.Signed.Stamp, m.Until), it.Signed.Stamp
	})
	if err != nil {
		if e.standsFor = endsRound(err) || ctx.Err() != nil || errors.Is(err, errWorkStopped); !e.standsFor {
			e.log.Warn("what a lost machine wrote is signed again once it is here", "err", err)
		}
		return err
	}
	if err := e.countLost(); err != nil {
		return err
	}
	e.standsFor, e.lostRest = false, rest
	return nil
}

// countLost has what came of the lost machines and waits here count by its sum from now on.
func (e *engine) countLost() error {
	return e.countAhead(slices.DeleteFunc(e.passedWaiting(), func(c checked) bool {
		_, lost := e.lostOne(c.K.By)
		return !lost
	}))
}

// lostIsRead ends it, after everything was looked at: from now on a lost machine counts for nothing here, whatever the hub shows. What passed
// and waits here still counts, by its sum. An error: the next look does it again.
func (e *engine) lostIsRead() error {
	if len(e.lost) == 0 {
		return nil
	}
	if err := e.countLost(); err != nil {
		return err
	}
	if e.laptop() {
		if err := e.lostBefore(); err != nil {
			return err
		}
	}
	for _, l := range e.book.Since(0, "") { // the newest one of the code that is followed here: no other one takes its place, as it does with an own one
		if l.By == contract.ByRecovery && l.N <= e.keeps.tip.N {
			e.meta.LostRead, e.metaDirty = listTip{l.N, l.Hash}, true
		}
	}
	if err := e.saveStamps(); err != nil {
		return err
	}
	e.lost, e.lostRest, e.keeps.at = nil, nil, time.Time{} // signAgain may begin
	e.signal()
	return nil
}

// lostBefore has this computer sign again what it took of those that were lost before it came, or with the list that brought it in: it follows
// the lists only from there on, so followLists says nothing of them. Nobody else is there to do it, so it begins at once.
func (e *engine) lostBefore() error {
	me := e.book.Me()
	lists := e.book.Since(0, "")
	for i, l := range lists {
		if i > 0 && slices.ContainsFunc(l.Lost, func(id string) bool { _, lost := e.lostOne(id); return lost }) {
			if err := e.stamps.machinesLeft(lists[i-1].MachineList, l.MachineList, me, true, e.nowMs()); err != nil {
				return err
			}
		}
		if slices.ContainsFunc(l.Machines, func(m contract.Machine) bool { return m.ID == me }) {
			break
		}
	}
	return nil
}
