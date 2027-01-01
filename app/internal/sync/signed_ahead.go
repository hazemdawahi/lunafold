package sync

import (
	"cmp"
	"context"
	"maps"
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
	// Until is checked.Until: the person lost that machine.
	Until int64 `json:"l,omitempty"`
	// From is checked.From.
	From int64 `json:"f,omitempty"`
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
	e.ahead, e.ways = all, nil
	return all
}

// shownFrom is where the way to a change begins that was shown here in an earlier pull, when it or the one in front of it waits here since then
// (state.md §18.5). Each of them was checked when it came. 0: neither waits.
func (e *engine) shownFrom(it applyItem, c checked, sum string) int64 {
	if it.from > 0 {
		return it.from
	}
	next := func(k known) bool { return k.Sum == sum || k.Stamp == c.Signed.Before }
	if old, waits := e.deferred[it.path]; waits && old.from > 0 && next(old.k) {
		return old.from
	}
	if all := e.loadAhead(); e.ways == nil {
		e.ways = map[string][]passedAhead{}
		for _, p := range all {
			if p.From > 0 {
				e.ways[p.Path] = append(e.ways[p.Path], p)
			}
		}
	}
	begins := int64(0)
	for _, p := range e.ways[it.path] {
		if p.K.Sum == sum {
			return p.From
		}
		if next(p.K) {
			begins = p.From
		}
	}
	return begins
}

// cameBefore reports whether in is a change that counts as taken and has not landed, or one that waits for the owner's review: it
// checked out when it was put there.
func (e *engine) cameBefore(in incoming) (passedAhead, bool) {
	if in.Signed == nil || e.private(in.Path) || in.Entry != nil && !wholeEntry(*in.Entry) { // the sum holds the content's id, not its pieces
		return passedAhead{}, false
	}
	sum := sumOf(e.ns, in.entry(), *in.Signed)
	p, ok := e.loadAhead()[sum]
	ok = ok && !(p.K.Gone && p.Kind == contract.KindServer) // the delete of a server counts for nothing once it left
	if r, held := e.meta.Reviews[in.Path]; !ok && held && r.K.Sum == sum {
		p, ok = passedAhead{Path: in.Path, K: r.K, Name: goneName, Kind: contract.KindServer}, true
	}
	return p, ok && p.K.Sum != "" && p.Path == in.Path
}

// tookObject reports whether in is the very object that this device took from its writer and has no more: git here threw it away before the branch
// came that leads to it, and it is fetched again (pruned). Its writer can have left the list in between (D-1737).
func (e *engine) tookObject(in incoming) bool {
	r := e.recs[in.Path]
	return in.Entry != nil && namedByContent(in.Path) && r.remote() && !r.observed() && r.Version == in.Entry.Version &&
		r.ContentID == in.Entry.ContentID && r.Writer == in.Signed.By && e.book.Ever(e.ns, *in.Entry, *in.Signed)
}

// checkIn is signedRules.check for the engine, which knows what checked out before its writer left, and who was lost.
func (e *engine) checkIn(in incoming) checked {
	c := e.signed.check(in)
	if c.Why == reasonUnknownWriter {
		if p, ok := e.cameBefore(in); ok {
			c.Why, c.By, c.K, c.Saw = "", contract.Machine{ID: p.K.By, Name: p.Name, Kind: p.Kind}, p.K, in.Signed.Before
			if p.Until > 0 {
				c = c.ofLost(p.Until)
			}
		} else if of, ok := e.checkLost(in); ok {
			c = of
		} else if e.tookObject(in) {
			c.Why, c.By, c.K, c.Saw = "", contract.Machine{ID: in.Signed.By, Name: goneName, Kind: contract.KindComputer}, knownOf(e.ns, in.entry(), *in.Signed), in.Signed.Before
			if serverThatLeft(e.book, c.By.ID) {
				c.By.Kind = contract.KindServer
			}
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
	all := maps.Clone(e.loadAhead())
	for _, c := range more {
		if strings.HasSuffix(c.Path, ".git/refs/heads/main") {
			e.log.Info("ZZ ahead", "path", c.Path, "st", c.K.Stamp%1000000, "be", c.K.Saw%1000000, "from", c.From%1000000, "was", all[c.K.Sum].From%1000000)
		}
		m, _ := e.lostOne(c.K.By)
		all[c.K.Sum] = passedAhead{c.Path, c.K, c.By.Name, c.By.Kind, m.Until, cmp.Or(c.From, all[c.K.Sum].From)}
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
	e.ahead, e.ways = all, nil
	return e.saveStamps()
}

// countWaiting is countAhead for what passed the door and waits here, when its writer is not on the list any more.
func (e *engine) countWaiting() error {
	return e.countAhead(slices.DeleteFunc(e.passedWaiting(), func(c checked) bool {
		_, known := e.onList(c.K.By)
		return known
	}))
}

// countStill is countAhead for those of items that wait for a command from now on: only their names wait, and a list can take their writer
// off before it ends.
func (e *engine) countStill(items []applyItem) error {
	var all []checked
	for _, it := range items {
		all = append(all, e.passedIn(it)...)
	}
	if len(all) == 0 {
		return nil
	}
	return e.countAhead(all)
}

// passedWaiting is what passed the door and waits here.
func (e *engine) passedWaiting() (all []checked) {
	for _, it := range e.deferred {
		all = append(all, e.passedIn(it)...)
	}
	return all
}

// passedIn is what passed the door of it and of what lands after it.
func (e *engine) passedIn(it applyItem) (all []checked) {
	for _, w := range append([]applyItem{it}, it.then...) {
		if w.trusted || !w.k.is() {
			continue
		}
		by := contract.Machine{ID: w.k.By, Name: goneName, Kind: contract.KindComputer}
		if w.ofServer {
			by.Kind = contract.KindServer
		}
		for _, m := range e.book.List().Machines {
			if m.ID == by.ID {
				by = m
			}
		}
		if m, lost := e.lostOne(by.ID); lost {
			by = m.Machine
		}
		all = append(all, checked{incoming: w.incoming(), By: by, K: w.k, From: w.from})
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
		page, err := e.hubChanges(ctx, since, contract.ChangesOptions{Limit: contract.PageMax, Within: e.within()})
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
