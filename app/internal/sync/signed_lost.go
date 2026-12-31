package sync

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// What a machine wrote before the person lost it (state.md §18.8). The list that the recovery code signed names it. It is out, and nobody was
// there to take what it had sent: so its changes count here until this machine has looked at everything that the hub has, once. A computer
// then signs them again, as after any other removal. Without this the files of an only computer that broke would be lost with it.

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

// checkLost is signedRules.check for a change of a lost machine; false: it is of none. The delete of a server counts for nothing once that one
// left, like after any removal.
func (e *engine) checkLost(in incoming) (checked, bool) {
	if in.Signed == nil {
		return checked{}, false
	}
	m, lost := e.lostOne(in.Signed.By)
	if !lost || in.Entry == nil && m.Kind != contract.KindComputer {
		return checked{}, false
	}
	rules := e.signed
	rules.book = lostBook{syncBook{e.book}, e.lost}
	c := rules.check(in)
	c.Saw = sawUntil(in, c.Saw, m.Until)
	return c, true
}

// sawUntil is what a machine that was lost at until can have seen of what its change went over: nothing that was signed after that, whatever it
// says itself. And its delete saw nothing: whoever empties a stolen laptop empties no other machine, and the file stays there.
func sawUntil(in incoming, before, until int64) int64 {
	if in.Entry == nil {
		return 0
	}
	return min(before, until)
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
	if e.lost = contract.LostSince(lists, e.book.Me(), read); len(e.lost) > 0 {
		e.anew = true
	}
	return nil
}

// lostIsRead ends it, after everything was looked at: from now on a lost machine counts for nothing here, whatever the hub shows. What passed
// and waits here still counts, by its sum. An error: the next look does it again.
func (e *engine) lostIsRead() error {
	if len(e.lost) == 0 {
		return nil
	}
	waits := slices.DeleteFunc(e.passedWaiting(), func(c checked) bool {
		_, lost := e.lostOne(c.K.By)
		return !lost
	})
	if err := e.countAhead(waits); err != nil {
		return err
	}
	if e.laptop() {
		if err := e.lostBefore(); err != nil {
			return err
		}
	}
	for _, l := range e.book.Since(0, "") { // a list of the code, which no other one takes the place of
		if l.By == contract.ByRecovery && l.N <= e.keeps.tip.N {
			e.meta.LostRead, e.metaDirty = listTip{l.N, l.Hash}, true
		}
	}
	if err := e.saveStamps(); err != nil {
		return err
	}
	e.lost, e.keeps.at = nil, time.Time{} // signAgain may begin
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
