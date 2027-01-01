package sync

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a machine wrote before it left the list counts as taken when it checked out while the machine was on it, also when its pieces are
// not here yet (state.md §18.4). They are fetched afterwards, the change lands, and a computer signs it again (§18.8).

const keyAhead = "ahead"

// passedAhead is such a change. It is found by its sum, which holds all that was signed, so nobody gets another text in under it.
type passedAhead struct {
	Path string               `json:"p"`
	K    known                `json:"k"`
	Name string               `json:"n,omitempty"`
	Kind contract.MachineKind `json:"t"`
}

// loadAhead is what counts so, by the sum.
func (e *engine) loadAhead() map[string]passedAhead {
	if e.ahead != nil {
		return e.ahead
	}
	all := map[string]passedAhead{}
	if _, err := e.stamps.getWork(keyAhead, &all); err != nil {
		e.log.Warn("reading what came before a machine left", "err", err) // it is asked again
		return map[string]passedAhead{}
	}
	e.ahead = all
	return all
}

// cameBefore reports whether in is a change that counts as taken and has not landed, or one that waits for the owner's review: it
// checked out when it was put there.
func (e *engine) cameBefore(in incoming) (passedAhead, bool) {
	if in.Signed == nil || e.private(in.Path) || in.Entry != nil && !wholeEntry(*in.Entry) { // the sum holds the content's id, not its pieces
		return passedAhead{}, false
	}
	sum := sumOf(e.ns, in.entry(), *in.Signed)
	p, ok := e.loadAhead()[sum]
	if r, held := e.meta.Reviews[in.Path]; !ok && held && r.K.Sum == sum {
		p, ok = passedAhead{in.Path, r.K, goneName, contract.KindServer}, true
	}
	return p, ok && p.K.Sum != "" && p.Path == in.Path
}

// checkIn is signedRules.check for the engine, which knows what checked out before its writer left, and who was lost.
func (e *engine) checkIn(in incoming) checked {
	c := e.signed.check(in)
	if c.Why == reasonUnknownWriter {
		if p, ok := e.cameBefore(in); ok {
			c.Why, c.By, c.K = "", contract.Machine{ID: p.K.By, Name: p.Name, Kind: p.Kind}, p.K
		} else if of, ok := e.checkLost(in); ok {
			c = of
		}
	}
	return c
}

// ofComputer reports whether a computer wrote something: one of the list, or one that left it and whose change still counts here.
func (e *engine) ofComputer(id string) bool {
	if computer, known := e.onList(id); known {
		return computer
	}
	if m, lost := e.lostOne(id); lost {
		return m.Kind == contract.KindComputer
	}
	for _, p := range e.loadAhead() {
		if p.K.By == id {
			return p.Kind == contract.KindComputer
		}
	}
	return false
}

// signYes has the walk of signAgain begin once more when the owner said yes to what a machine wrote that is on no list by now: that yes
// signs it (state.md §18.8).
func (e *engine) signYes(writer string) error {
	if !e.signs() {
		return nil
	}
	var w againWork
	ok, err := e.stamps.getWork(keyAgain, &w)
	if err != nil || !ok || !slices.ContainsFunc(w.Left, func(l left) bool { return l.ID == writer }) {
		return err
	}
	w.Done, w.From, w.Set = false, e.nowMs(), e.nowMs()
	if err := e.stamps.setWork(keyAgain, w); err != nil {
		return err
	}
	e.keeps.at = time.Time{}
	e.signal()
	return e.saveStamps()
}

// countAhead writes down what checked out, before the next list is followed. What landed since is over. An error: the list must not be.
func (e *engine) countAhead(more []checked) error {
	if at := os.Getenv("TRACE"); at != "" {
		for _, c := range more {
			if strings.HasPrefix(c.Path, at) {
				fmt.Printf("TRACE %s counts %s of %s %+v\n", e.deviceID(), c.Path, c.By.ID, c.K)
			}
		}
		defer func() {
			for _, c := range e.ahead {
				if strings.HasPrefix(c.Path, at) {
					fmt.Printf("TRACE %s has counted %s of %s %+v\n", e.deviceID(), c.Path, c.K.By, c.K)
				}
			}
		}()
	}
	all := maps.Clone(e.loadAhead())
	for _, c := range more {
		if c.Entry != nil || c.By.Kind != contract.KindServer { // the delete of a server counts for nothing once it left
			all[c.K.Sum] = passedAhead{c.Path, c.K, c.By.Name, c.By.Kind}
		}
	}
	for sum, p := range all {
		k, err := e.stamps.at(p.Path)
		if err != nil {
			return err
		}
		if k.Stamp >= p.K.Stamp || namedByContent(p.Path) && e.recs[p.Path].remote() {
			delete(all, sum)
		}
	}
	if len(all) == 0 && len(e.loadAhead()) == 0 {
		return nil
	}
	if err := e.stamps.setWork(keyAhead, all); err != nil {
		return err
	}
	e.ahead = all
	return e.saveStamps()
}

// countWaiting is countAhead for what passed the door and waits here, when its writer is not on the list any more.
func (e *engine) countWaiting() error {
	return e.countAhead(slices.DeleteFunc(e.passedWaiting(), func(c checked) bool {
		_, known := e.onList(c.K.By)
		return known
	}))
}

// countStill is countAhead for those of items that passed the door and wait for a command from now on: only their names wait, and a list can
// take their writer off before it ends.
func (e *engine) countStill(items []applyItem) error {
	if s := e.stand.roots.Load(); os.Getenv("TRY_M1") == "" || s == nil || !e.signs() {
		return nil
	}
	left := e.leaveStill(items)
	stays := map[string]bool{}
	for _, it := range left {
		stays[it.path] = true
	}
	var all []checked
	for _, it := range items {
		if _, waits := e.stand.still[it.path]; !waits || stays[it.path] || it.trusted || !it.k.is() {
			continue
		}
		by := contract.Machine{ID: it.k.By, Name: goneName, Kind: contract.KindComputer}
		if it.ofServer {
			by.Kind = contract.KindServer
		}
		for _, m := range slices.Concat(e.book.List().Machines, e.lost) {
			if m.ID == by.ID {
				by = m
			}
		}
		all = append(all, checked{incoming: it.incoming(), By: by, K: it.k})
	}
	if len(all) == 0 {
		return nil
	}
	return e.countAhead(all)
}

// passedWaiting is what passed the door and waits here.
func (e *engine) passedWaiting() (all []checked) {
	for _, it := range e.deferred {
		for _, w := range append([]applyItem{it}, it.then...) {
			if w.trusted || !w.k.is() {
				continue
			}
			by := contract.Machine{ID: w.k.By, Name: goneName, Kind: contract.KindComputer}
			if w.ofServer {
				by.Kind = contract.KindServer
			}
			for _, m := range slices.Concat(e.book.List().Machines, e.lost) {
				if m.ID == by.ID {
					by = m
				}
			}
			all = append(all, checked{incoming: w.incoming(), By: by, K: w.k})
		}
	}
	return all
}

// ReadChanges looks at all that the router has of ns and this device has not taken: the changes and their signatures, no pieces. What
// checks out counts from then on, also when its writer leaves the list. An error: not all of it was looked at.
func (s *Syncer) ReadChanges(ctx context.Context, ns string) error {
	e := s.engine(ns)
	if e == nil {
		return unknownNamespace(ns)
	}
	return e.callFirst(ctx, e.readAhead)
}

func (e *engine) readAhead(ctx context.Context) error {
	if !e.signs() {
		return nil
	}
	if err := e.freshList(ctx); err != nil {
		return err
	}
	all := e.passedWaiting() // the feed is read already as far as these
	look := func(in incoming) error {
		c := e.checkIn(in)
		if at := os.Getenv("TRACE"); at != "" && strings.HasPrefix(in.Path, at) {
			fmt.Printf("TRACE %s reads ahead %s: why %q of %s %+v\n", e.deviceID(), in.Path, c.Why, c.By.ID, c.K)
		}
		if c.Why != "" || c.By.ID == e.book.Me() {
			return nil
		}
		k, err := e.stamps.at(in.Path)
		if err == nil && c.K.Stamp > k.Stamp && !(in.Entry != nil && namedByContent(in.Path) && e.recs[in.Path].remote()) {
			all = append(all, c)
		}
		return err
	}
	since, last := e.feedPos, e.meta.Last
	if last.Seq > 0 {
		since = min(since, last.Seq-1)
	}
	for more := true; more; {
		cctx, cancel := context.WithTimeout(ctx, opTimeout)
		page, err := e.s.deps.Storage.Changes(cctx, e.ns, since, contract.ChangesOptions{Limit: contract.PageMax, Within: e.within()})
		cancel()
		other := false // the hub's storage went back since the last pull
		if err == nil && last.Seq > 0 {
			same, reached := last.in(page)
			if other = reached && !same; reached {
				last = lastRecord{}
			}
		}
		if contract.IsCode(err, contract.CodeFeedExpired) || err == nil && page.Head < e.feedPos || other {
			if other {
				e.checkedAt.Store(-1) // the next pull finds it too
			}
			entries, gone, _, err := e.listAll(ctx)
			if err != nil {
				return err
			}
			for i := range entries {
				if err := look(incoming{Path: entries[i].Path, Entry: &entries[i], Signed: entries[i].Signed}); err != nil {
					return err
				}
			}
			for i := range gone {
				if err := look(incoming{Path: gone[i].Path, Signed: &gone[i].Signed}); err != nil {
					return err
				}
			}
			break
		}
		if err != nil {
			return err
		}
		next := max(since, page.NextSince)
		for _, rec := range page.Changes {
			next = max(next, rec.Seq)
			for _, it := range rec.Items {
				if err := look(applyItem{path: it.Path, entry: it.Entry, signedItem: signedItem{signed: it.Signed}}.incoming()); err != nil {
					return err
				}
			}
		}
		more = page.HasMore && next > since
		since = next
	}
	return e.countAhead(all)
}
