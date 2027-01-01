package sync

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Signing again (state.md §18.8). A machine that left the list stands for nothing any more, also for what it wrote before. So the
// computers sign again what they had taken from it. After `--recover` nothing of before is signed by anybody who counts, and
// the one computer that did it signs what the person took over. Both are written down first and go on after a restart: what is
// signed already checks out, and is left alone by the next walk.

const (
	keyAgain   = "again"
	keyNobody  = "nobody"
	keyRecover = "recover"
)

// againHub is what the walks need of the hub and of the disk. The engine is one.
type againHub interface {
	// page gives the entries and the signed deletes of the index behind a cursor, "" for the first page, and the cursor of the next
	// one, "" at the end.
	page(ctx context.Context, cursor string) (items []incoming, next string, err error)
	// sign has the hub store changes of the kind sign, each with its new signature and the entry's version as base. refused are
	// those that something else took the place of: the engine meets them like any 409, and sends the others again without them.
	sign(ctx context.Context, changes []incoming) (refused map[string]bool, err error)
	// save puts the stamps on the disk (engine.persist).
	save() error
	// stands compares what is at the entry's path here with it: standsNone, standsTaken for the same content, standsOwn for another.
	stands(e contract.Entry) (standing, error)
	// syncs is false for a path that never syncs, and for one in a folder that stays on one computer: nothing about it goes to the hub.
	syncs(p string) bool
	// waits reports a path whose change waits for `lunafold review`: only the yes to it signs that one (signThese).
	waits(p string) bool
	// comes reports a change that checked out before its writer left and that lands yet (state.md §18.4).
	comes(in incoming) bool
	// ever reports whether a machine that a list ever had signed it: else the hub made it up.
	ever(in incoming) bool
	// hasKept reports whether kept/files has something of p.
	hasKept(p string) bool
	// keep fetches the pieces of an entry, checks each hash, and puts it into kept/files as one that no machine signed.
	keep(ctx context.Context, e contract.Entry) error
	// over sends the file here on top of what the hub has at p.
	over(p string)
}

// left is a machine that is not on the list any more, or has another key there.
type left struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Mine: this computer removed it, so it names what nobody took and nobody has a file of.
	Mine bool `json:"mine,omitempty"`
	// Server: a delete that it signed counts for nothing any more.
	Server bool `json:"server,omitempty"`
	// Until, of one that the person lost, is the time of the list that took it off: it saw nothing that was signed later (checkLost).
	Until int64 `json:"until,omitempty"`
}

// againWork is what is to be signed again after machines left.
type againWork struct {
	Left []left `json:"left"`
	// From is when the walk may begin, and Stamp what it signs with: the same one for a database and its -wal.
	From  int64 `json:"from"`
	Stamp int64 `json:"stamp"`
	// Set is when From was set. A clock that is before it was ahead then: nothing waits for that time.
	Set int64 `json:"set,omitempty"`
	// Done: the walk is over. What nobody took is named until Until; it is under keyNobody, by path.
	Done  bool  `json:"done,omitempty"`
	Until int64 `json:"until,omitempty"`
	// Ran is keptDays.Ran at the end of the walk: Until alone is over at once when the clock was behind then.
	Ran int64 `json:"ran,omitempty"`
	// Closed: it left out a folder that stays on one computer, and comes back for it when that syncs again (folderOpened).
	Closed bool `json:"closed,omitempty"`
}

// untaken is an entry of a machine that left, which this computer never took.
type untaken struct {
	Stamp int64  `json:"s"`
	By    string `json:"b"`
	Kept  bool   `json:"k,omitempty"` // it is in kept/files, and the file of this computer goes over it
	// Gone: that machine deleted the file here, and what was here is in kept/files.
	Gone bool `json:"g,omitempty"`
}

// machinesLeft notes what a new list took away: machines that are gone or have another key. mine says that this computer made
// that list; it begins at once, every other one after signAgainWaitMs. Only a computer calls it, after follow, with each
// list that it took. The next save writes it down.
func (s *stampBook) machinesLeft(before, after contract.MachineList, me string, mine bool, now int64) error {
	var gone []left
	own := false
	for _, m := range before.Machines {
		if !slices.ContainsFunc(after.Machines, func(n contract.Machine) bool { return n.ID == m.ID && n.Day == m.Day }) {
			stays := slices.ContainsFunc(after.Machines, func(n contract.Machine) bool { return n.ID == m.ID })
			l := left{ID: m.ID, Name: m.Name, Mine: mine && !stays, Server: m.Kind != contract.KindComputer}
			if slices.Contains(after.Lost, m.ID) {
				l.Until = after.At
			}
			gone = append(gone, l)
			own = own || m.ID == me // new keys for this computer: it signs its own entries at once
		}
	}
	if len(gone) == 0 {
		return nil
	}
	w := againWork{From: now, Stamp: now, Set: now}
	var was againWork
	if _, err := s.getWork(keyAgain, &was); err != nil {
		return err
	}
	if named, err := s.named(was, now); err != nil {
		return err
	} else if named {
		if !was.Closed {
			was.Left = nil
		}
		was = againWork{Left: was.Left}
		if err := s.setWork(keyNobody, nil); err != nil {
			return err
		}
	}
	if !mine && !own {
		w.From += contract.SignAgainWaitMs
		if !was.Done && was.From > 0 {
			w.From = min(w.From, was.due(now))
		}
	}
	s.free = nil
	w.Left = append(slices.DeleteFunc(was.Left, func(l left) bool { return slices.ContainsFunc(gone, func(g left) bool { return g.ID == l.ID }) }), gone...)
	return s.setWork(keyAgain, w)
}

// due is From, or now when From came from a clock that was ahead.
func (w againWork) due(now int64) int64 {
	if now < w.Set {
		return now
	}
	return w.From
}

// named reports whether what nobody took was said for its time, by the clock and by what this program counted.
func (s *stampBook) named(w againWork, now int64) (bool, error) {
	var d keptDays
	_, err := s.getWork(keyDays, &d)
	return w.Done && now >= w.Until && d.Ran-w.Ran >= contract.JobReportMs, err
}

// folderOpened has the walk begin once more when it left out a folder, since one syncs again: what the machines that left wrote there has a
// signature that nobody counts.
func (s *stampBook) folderOpened(now int64) error {
	var w againWork
	if ok, err := s.getWork(keyAgain, &w); err != nil || !ok || !w.Done || !w.Closed {
		return err
	}
	w.Done, w.From, w.Set = false, now, now
	if !slices.ContainsFunc(w.Left, func(l left) bool { return l.Mine }) {
		w.From += contract.SignAgainWaitMs
	}
	return s.setWork(keyAgain, w)
}

// againDue is when signAgain has something to do; 0: never.
func (s *stampBook) againDue(now int64) (int64, error) {
	var w againWork
	if ok, err := s.getWork(keyAgain, &w); err != nil || !ok || w.Done {
		return 0, err
	}
	return w.due(now), nil
}

// leftBy reports whether it, which the hub shows, is for signAgain, or any for takeOver: until these have seen it, the engine sends nothing
// over it, since its text may be nowhere else. An error is a yes to that. The delete of a server counts for nothing, and a file goes over it
// at once. A walk that is over kept what it found in the place of a file of this computer, which goes over it from then on, also after a
// restart. What it found where nothing of this computer was, it left as it was: now that a file of this computer is to go over that, the
// walk begins once more, signAgainWaitMs after the last one at the earliest.
func (s *stampBook) leftBy(it incoming) (bool, error) {
	if s.free[it.Path] {
		return false, nil
	}
	var r recoverWork
	if ok, err := s.getWork(keyRecover, &r); err != nil || ok && !r.Done {
		return true, err
	}
	var w againWork
	if ok, err := s.getWork(keyAgain, &w); err != nil || !ok {
		return err != nil, err
	}
	gone := it.Entry == nil
	if !slices.ContainsFunc(w.Left, func(l left) bool { return l.ID == it.Signed.By && !(gone && l.Server) }) || w.Done && gone {
		return false, nil
	}
	if !w.Done {
		return true, nil
	}
	nobody := map[string]untaken{}
	if _, err := s.getWork(keyNobody, &nobody); err != nil {
		return true, err
	}
	if n := nobody[it.Path]; n.Kept && n.By == it.Signed.By && n.Stamp == it.Signed.Stamp {
		s.setFree(it.Path)
		return false, nil
	}
	w.Done, w.Set = false, w.Until-contract.HistoryRetentionDays*24*3600*1000 // when it ended
	w.From = w.Set + contract.SignAgainWaitMs
	return true, s.setWork(keyAgain, w)
}

// setFree notes that the walk has seen what the hub has at p, and that the file here may go over it. After a restart it sees it again.
func (s *stampBook) setFree(p string) {
	if s.free == nil {
		s.free = map[string]bool{}
	}
	s.free[p] = true
}

// serverThatLeft reports whether id was a server on a list, and is on none now.
func serverThatLeft(book contract.ChangeBook, id string) bool {
	is := func(m contract.Machine) bool { return m.ID == id }
	if slices.ContainsFunc(book.List().Machines, is) {
		return false
	}
	return slices.ContainsFunc(book.Since(0, ""), func(l contract.TakenList) bool {
		i := slices.IndexFunc(l.Machines, is)
		return i >= 0 && l.Machines[i].Kind != contract.KindComputer
	})
}

// forgetLeft forgets the deletes of the servers that left once the walk is over, and returns their paths. The hub shows none of these
// any more: somebody made the file again before the walk, with a lower stamp than that of a clock that was ahead.
func (s *stampBook) forgetLeft() (paths []string, err error) {
	var w againWork
	if ok, err := s.getWork(keyAgain, &w); err != nil || !ok || !w.Done {
		return nil, err
	}
	left := func(k known) bool {
		return k.Gone && slices.ContainsFunc(w.Left, func(l left) bool { return l.Server && l.ID == k.By })
	}
	all := map[string]bool{}
	if err := s.view(bucketKnown, func(b *bolt.Bucket) error {
		return b.ForEach(func(p, v []byte) error {
			if left(parseKnown(v)) {
				all[string(p)] = true
			}
			return nil
		})
	}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	for p, k := range s.fresh {
		all[p] = left(k)
	}
	s.mu.Unlock()
	for p, is := range all {
		if is {
			s.forget(p)
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// signAgain walks through the index once and signs what this computer took of the machines that left: exactly the change whose
// sum it knows, so the hub cannot put another time or another text under its name. A delete of a server it does not sign: it forgets
// that one, so the file of a computer that was off comes back (state.md §18.8). Where it never took what is there and has a file
// of its own, the other text goes into kept/files first, and only then its own goes up. A path where that fails, without room or
// without the pieces, waits fullRescanIntervalS. An error leaves the work for the next time. The engine pulls to the head of the
// feed first.
func (s *stampBook) signAgain(ctx context.Context, hub againHub, rules signedRules, now int64) error {
	var w againWork
	if ok, err := s.getWork(keyAgain, &w); err != nil || !ok || w.Done || now < w.due(now) {
		return err
	}
	nobody := map[string]untaken{}
	if _, err := s.getWork(keyNobody, &nobody); err != nil {
		return err
	}
	waits := false
	// again are signed besides what of items is, and over go up besides. apart are those of items whose place here is a part of another text:
	// they are kept although nothing is at their path.
	look := func(items, again []incoming, over []string, apart map[string]bool) error {
		var seen []string
		forgot := false
		for _, it := range items {
			if it.Signed == nil {
				continue
			}
			who := slices.IndexFunc(w.Left, func(l left) bool { return l.ID == it.Signed.By })
			if who < 0 || rules.check(it).Why == "" {
				continue
			}
			if it.Entry == nil && !w.Left[who].Server && w.Left[who].Until > 0 {
				continue // signed again, it would take a file from a computer that was off without a copy (state.md §18.8)
			}
			k, err := s.at(it.Path)
			if err != nil {
				return err
			}
			if it.Entry == nil && w.Left[who].Server {
				if k.Gone && k.By == it.Signed.By {
					s.forget(it.Path)
					forgot = true
					if hub.hasKept(it.Path) {
						nobody[it.Path] = untaken{Stamp: it.Signed.Stamp, By: it.Signed.By, Gone: true}
					}
				}
				continue
			}
			if k.is() && k.Sum == sumOf(rules.ns, it.entry(), *it.Signed) && !apart[it.Path] { // no half is signed alone
				again = append(again, it)
				continue
			}
			if it.Entry == nil || hub.waits(it.Path) {
				continue
			}
			if h, ok := hub.(*signedHub); ok {
				is, _ := hub.stands(*it.Entry)
				h.e.zz("walk %s comes %v stands %v rec %+v", it.Path, hub.comes(it), is, h.e.recs[it.Path])
			}
			if hub.comes(it) {
				waits = true // it is signed again once it is here
				continue
			}
			is, err := hub.stands(*it.Entry)
			if err != nil {
				return err
			}
			here := is != standsNone
			if apart[it.Path] && !here {
				is = standsOwn
			}
			// A folder has no text, and what is older than K this computer has seen.
			if it.Entry.Kind != contract.EntryDir && it.Signed.Stamp >= k.Stamp && is != standsTaken && hub.ever(it) {
				n := untaken{Stamp: it.Signed.Stamp, By: it.Signed.By, Kept: is == standsOwn}
				if n.Kept && nobody[it.Path] != n {
					if err := hub.keep(ctx, *it.Entry); ctx.Err() != nil {
						return ctx.Err()
					} else if err != nil {
						waits = true
						continue
					}
				}
				nobody[it.Path] = n
			}
			if here {
				over = append(over, it.Path)
			} else if apart[it.Path] {
				seen = append(seen, it.Path)
			}
		}
		if len(over)+len(seen) > 0 { // written down first: else a stop in between forgets to name them
			if err := s.setWork(keyNobody, nobody); err != nil {
				return err
			}
			if err := hub.save(); err != nil {
				return err
			}
			for _, p := range seen {
				s.setFree(p)
			}
			for _, p := range over {
				s.setFree(p)
				hub.over(p)
			}
		}
		if forgot {
			if err := s.setWork(keyNobody, nobody); err != nil {
				return err
			}
			if err := hub.save(); err != nil {
				return err
			}
		}
		return s.signThese(ctx, hub, rules, again, w.Stamp, func(it incoming) (saw, was int64) {
			i := slices.IndexFunc(w.Left, func(l left) bool { return l.ID == it.Signed.By && l.Until > 0 })
			if i < 0 {
				return it.Signed.Stamp, it.Signed.Stamp
			}
			return min(it.Signed.Stamp, w.Left[i].Until), it.Signed.Stamp
		})
	}
	held := map[string]incoming{} // the halves of databases: a page can end between them
	var closed []string
	err := walk(ctx, hub, func(items []incoming) error {
		items = slices.DeleteFunc(items, func(it incoming) bool {
			out := !hub.syncs(it.Path)
			if out {
				closed = append(closed, it.Path)
			}
			return out
		})
		return look(holdHalves(items, held), nil, nil, nil)
	})
	if err == nil {
		var h halvesAgain
		if h, err = s.halvesAgain(hub, rules, w.Left, held); err == nil {
			waits = waits || h.waits
			err = look(h.single, h.again, h.over, h.apart)
		}
	}
	if err != nil {
		return err
	}
	var ran keptDays
	if _, err := s.getWork(keyDays, &ran); err != nil {
		return err
	}
	waits = waits || slices.ContainsFunc(closed, hub.syncs) // that folder opened while the walk ran
	w.Done, w.Until, w.Ran, w.Closed = !waits, now+contract.HistoryRetentionDays*24*3600*1000, ran.Ran, len(closed) > 0
	if waits {
		w.From, w.Set = now+contract.FullRescanIntervalS*1000, now
	}
	if err := s.setWork(keyNobody, nobody); err != nil {
		return err
	}
	return s.setWork(keyAgain, w)
}

// nobodyTook are the lines about what the machines that left wrote and no machine took: what lies at the hub, on the computer that
// removed them, and what this computer put into place, its kept/files. A path that another computer signed again meanwhile is
// known here by now, and is not among them.
func (s *stampBook) nobodyTook(now int64, place string) ([]signedCount, error) {
	var w againWork
	nobody := map[string]untaken{}
	if ok, err := s.getWork(keyAgain, &w); err != nil || !ok {
		return nil, err
	} else if named, err := s.named(w, now); err != nil || named {
		return nil, err
	}
	if _, err := s.getWork(keyNobody, &nobody); err != nil {
		return nil, err
	}
	var out []signedCount
	for _, l := range w.Left {
		at := signedCount{Reason: reasonUnknownWriter, Machine: l.Name, Removed: true}
		kept, gone := at, at
		kept.Place, gone.Place, gone.Gone = place, place, true
		for _, p := range slices.Sorted(maps.Keys(nobody)) {
			n, c := nobody[p], &at
			if n.By != l.ID {
				continue
			}
			if n.Kept {
				c = &kept
			} else if k, err := s.at(p); err != nil {
				return nil, err
			} else if n.Gone && !k.is() {
				c = &gone
			} else if n.Gone {
				continue // it is there again
			} else if !l.Mine || k.Stamp >= n.Stamp {
				continue
			}
			if c.Count++; len(c.Paths) < reportPaths {
				c.Paths = append(c.Paths, p)
			}
		}
		for _, c := range []signedCount{at, kept, gone} {
			if c.Count > 0 {
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// holdHalves takes what can be a database or its -wal out of a page, for the end of the walk (state.md §18.8).
func holdHalves(items []incoming, held map[string]incoming) (rest []incoming) {
	for _, it := range items {
		_, part := dbOf(it.Path)
		if part == dbWal || it.Entry != nil && it.Entry.Kind == contract.EntryFile && it.Entry.Size%dbPageMin == 0 {
			held[it.Path] = it
		} else {
			rest = append(rest, it)
		}
	}
	return rest
}

// halvesAgain is what signAgain does with what holdHalves took: again are databases, each with its -wal behind it, that are signed
// together, single what is looked at like any file, and over databases of this computer that go up once more, without the -wal that a
// machine that left has beside them. waits: a database is looked at again later, since nobody can say yet what belongs to it.
type halvesAgain struct {
	single, again []incoming
	over          []string
	apart         map[string]bool
	waits         bool
}

func (s *stampBook) halvesAgain(hub againHub, rules signedRules, gone []left, held map[string]incoming) (out halvesAgain, err error) {
	out.apart = map[string]bool{}
	leftIt := func(it incoming) bool {
		return it.Signed != nil && slices.ContainsFunc(gone, func(l left) bool { return l.ID == it.Signed.By }) && rules.check(it).Why != ""
	}
	// took: this computer took that very change. right: it can stand for it, since that is so, or its own disk has the same text and a
	// machine of the list signed it.
	look := func(it incoming) (is standing, took, right bool, err error) {
		k, err := s.at(it.Path)
		if err != nil || it.Signed == nil {
			return is, false, false, err
		}
		took = k.is() && k.Sum == sumOf(rules.ns, it.entry(), *it.Signed)
		if it.Entry == nil {
			return standsTaken, took, took || !k.is() || k.Gone, nil
		}
		is, err = hub.stands(*it.Entry)
		return is, took, took || is == standsTaken && rules.check(it).Why == "", err
	}
	for _, p := range slices.Sorted(maps.Keys(held)) {
		it := held[p]
		if db, part := dbOf(p); part == dbWal && held[db].Entry != nil {
			continue // it goes with its database
		}
		wal, two := held[walOf(p)]
		if db, part := dbOf(p); part == dbWal && it.Entry != nil && leftIt(it) { // the hub shows it without its database
			k, err := s.at(db)
			if err != nil {
				return out, err
			} else if k.is() && !k.Gone {
				out.waits = true
				continue
			}
			out.apart[p] = true // it is kept, and not signed alone
		}
		if _, part := dbOf(p); part == dbWal || two && wal.Entry != nil && wal.Entry.Kind != contract.EntryFile {
			out.single = append(out.single, it)
			if part != dbWal {
				out.single = append(out.single, wal)
			}
			continue
		}
		if !two {
			k, err := s.at(p)
			kw, errW := s.at(walOf(p))
			if err := errors.Join(err, errW); err != nil {
				return out, err
			} else if kw.is() && !kw.Gone && leftIt(it) && it.Signed.Stamp >= k.Stamp {
				out.waits = true // the hub hides its -wal
			} else {
				out.single = append(out.single, it)
			}
			continue
		}
		if !leftIt(it) && !leftIt(wal) {
			continue
		}
		is, took, right, err := look(it)
		if err != nil {
			return out, err
		}
		isW, _, rightW, err := look(wal)
		if err != nil {
			return out, err
		}
		fits := wal.Entry == nil || is == standsTaken && isW == standsTaken || it.Signed != nil && wal.Signed != nil &&
			it.Signed.Stamp == wal.Signed.Stamp && it.Signed.By == wal.Signed.By
		switch {
		case right && rightW && fits:
			out.again = append(out.again, it, wal)
		case hub.comes(it) || hub.comes(wal):
			out.waits = true
		case hub.waits(p) || hub.waits(wal.Path):
		case took && is != standsNone: // this computer knows the database, and what is beside it at the hub is not its -wal
			out.single, out.over = append(out.single, wal), append(out.over, p)
			out.apart[wal.Path] = true
		case leftIt(it):
			out.single = append(out.single, it, wal)
			out.apart[wal.Path] = is != standsNone
		}
	}
	return out, nil
}

// signThese signs changes again and has the hub store them. Every part but the stamps is that of the entry. The yes to a review of
// what a machine wrote that left calls it too. before gives what the new signature says of an entry: the stamp up to which its writer saw the
// path, and the entry's own, which the new one is above. A -wal right behind its database gets one stamp with it, in one commit.
func (s *stampBook) signThese(ctx context.Context, hub againHub, rules signedRules, items []incoming, stamp int64, before func(incoming) (saw, was int64)) error {
	of := func(i int) bool { return i > 0 && i < len(items) && items[i].Path == walOf(items[i-1].Path) }
	for from := 0; from < len(items); {
		end := min(from+contract.CommitMaxChanges, len(items))
		if of(end) {
			end--
		}
		var changes []incoming
		for i := from; i < end; i++ {
			it := items[i]
			b, was := before(it)
			at := max(stamp, was+1)
			if of(i + 1) {
				_, was = before(items[i+1])
				at = max(at, was+1)
			}
			if at = ownStamp(at, rules.book.Place()); of(i) {
				at = changes[len(changes)-1].Signed.Stamp
			}
			signed, err := rules.book.SignChange(rules.ns, it.entry(), b, at)
			if err != nil {
				return err
			}
			changes = append(changes, incoming{Path: it.Path, Entry: it.Entry, Signed: &signed})
		}
		refused, err := hub.sign(ctx, changes)
		if err != nil {
			return err
		}
		for _, c := range changes {
			if refused[c.Path] {
				continue
			}
			if _, err := s.take(c.Path, knownOf(rules.ns, c.entry(), *c.Signed)); err != nil {
				return err
			}
			s.unnote(c.Path) // it is from a machine of the list now
		}
		if err := hub.save(); err != nil {
			return err
		}
		from = end
	}
	return nil
}

func walk(ctx context.Context, hub againHub, page func(items []incoming) error) error {
	for cursor := ""; ; {
		items, next, err := hub.page(ctx, cursor)
		if err != nil {
			return err
		}
		if err := page(items); err != nil {
			return err
		}
		if cursor, err = nextPage(cursor, &next); err != nil || cursor == "" {
			return err
		}
	}
}

// recoverWork is the one walk after `--recover`.
type recoverWork struct {
	Stamp int64  `json:"stamp"`
	Chain string `json:"chain,omitempty"`
	// Review are the protected paths that nobody has here and that wait for `lunafold review`, all in one list, and Answers what the
	// person said to each so far. Stuck: some other path could not come yet.
	Review  []string        `json:"review,omitempty"`
	Answers map[string]bool `json:"answers,omitempty"`
	Stuck   bool            `json:"stuck,omitempty"`
	Done    bool            `json:"done,omitempty"`
	// Left are the entries that the first whole walk could not finish, by the content that they had then: his yes to the files of the hub
	// is for that day. nil: no walk came to its end yet, and each entry counts.
	Left map[string]string `json:"left"`
}

// takes reports whether an entry that nobody signed is one that the person took over.
func (w recoverWork) takes(e *contract.Entry) bool {
	id, left := w.Left[e.Path]
	return w.Left == nil || left && id == e.ContentID
}

// recoverHub is what that walk needs besides.
type recoverHub interface {
	againHub
	// protected is true for a path of state.md §10.4.
	protected(p string) bool
	// fits reports whether a -wal belongs to the database beside it, by the versions that they came with.
	fits(ctx context.Context, db, wal contract.Entry) (bool, error)
	// land fetches the pieces, checks each hash, and writes the entry where nothing is: a database together with its -wal.
	land(ctx context.Context, e contract.Entry, wal ...contract.Entry) error
	// beside puts the entry beside the file here as a conflict copy, once also when it is asked again, and sends the file here.
	beside(ctx context.Context, e contract.Entry, wal ...contract.Entry) error
}

// beginRecover writes down that the person took over what the hub has (trust.md §16.4), once for each chain of lists, which its first
// list names. Only the computer that recovered calls it, after follow dropped every K.
func (s *stampBook) beginRecover(now int64, chain string) (begun bool, err error) {
	var w recoverWork
	if ok, err := s.getWork(keyRecover, &w); err != nil || ok && w.Chain == chain {
		return false, err
	}
	s.free = nil
	return true, s.setWork(keyRecover, recoverWork{Stamp: now, Chain: chain})
}

func (w recoverWork) due() bool { return !w.Done && (len(w.Review) == 0 || w.Stuck) }

// recoverDue reports whether takeOver has something to do now.
func (s *stampBook) recoverDue() (bool, error) {
	var w recoverWork
	ok, err := s.getWork(keyRecover, &w)
	return ok && w.due(), err
}

// toReview are the protected files that wait for the person after `--recover`.
func (s *stampBook) toReview() ([]string, error) {
	var w recoverWork
	_, err := s.getWork(keyRecover, &w)
	return w.Review, err
}

// reviewed is his answer to these of them. After the last one the walk goes over the hub once more and takes what he took.
func (s *stampBook) reviewed(yes bool, paths ...string) error {
	var w recoverWork
	if _, err := s.getWork(keyRecover, &w); err != nil || len(w.Review) == 0 {
		return err
	}
	w.Review = slices.DeleteFunc(slices.Clone(w.Review), func(p string) bool { return slices.Contains(paths, p) })
	if w.Answers == nil {
		w.Answers = map[string]bool{}
	}
	for _, p := range paths {
		w.Answers[p] = yes
	}
	return s.setWork(keyRecover, w)
}

// takeOver looks at each entry of before `--recover` without asking who signed it, this once: the person said that he takes them.
// Its content has to be the one that it names. A delete of before counts for nothing. A path whose content cannot come now stops no
// other one, and is tried again: at once when others came meanwhile, as a branch after its commits, else the next time.
func (s *stampBook) takeOver(ctx context.Context, hub recoverHub, rules signedRules) error {
	var w recoverWork
	if ok, err := s.getWork(keyRecover, &w); err != nil || !ok || !w.due() {
		return err
	}
	var review []string
	var stuck []error
	left := map[string]string{}
	for last := math.MaxInt; ; last = len(stuck) {
		var err error
		clear(left)
		if review, stuck, err = s.takeOverOnce(ctx, hub, rules, w, left); err != nil {
			return err
		}
		if len(stuck) == 0 || len(stuck) >= last {
			break
		}
	}
	if ok, err := s.getWork(keyRecover, &w); err != nil || !ok { // he can have answered meanwhile
		return err
	}
	w.Review = slices.DeleteFunc(review, func(p string) bool { _, said := w.Answers[p]; return said })
	w.Stuck, w.Left = len(stuck) > 0, left
	w.Done = len(review) == 0 && !w.Stuck
	return errors.Join(append(stuck[:min(len(stuck), linePaths)], s.setWork(keyRecover, w))...)
}

func (s *stampBook) takeOverOnce(ctx context.Context, hub recoverHub, rules signedRules, w recoverWork, left map[string]string) (review []string, stuck []error, err error) {
	waits := func(err error, of ...*contract.Entry) error { // for an error of one path
		if ctx.Err() != nil || errors.Is(err, errWorkStopped) {
			return err
		}
		for _, e := range of {
			left[e.Path] = e.ContentID
		}
		stuck = append(stuck, err)
		return nil
	}
	known := func(it incoming) bool { return it.Signed != nil && rules.check(it).Why == "" }
	asks := func(p string) bool { // it is protected and he did not say yes
		if !hub.protected(p) || w.Answers[p] {
			return false
		}
		if _, said := w.Answers[p]; !said {
			review = append(review, p)
		}
		return true
	}
	sign := func(again []incoming) error {
		// Nobody here saw anything that it could check, so before is 0. Only one half of a database can have been signed since.
		return s.signThese(ctx, hub, rules, again, w.Stamp, func(it incoming) (saw, was int64) {
			if known(it) {
				return it.Signed.Stamp, it.Signed.Stamp
			}
			return 0, 0
		})
	}
	look := func(items []incoming) error {
		var again []incoming
		for _, it := range items {
			if it.Entry == nil || known(it) || s.free[it.Path] || !w.takes(it.Entry) {
				continue
			}
			if !hub.syncs(it.Path) || !wholeEntry(*it.Entry) {
				s.setFree(it.Path) // it has nothing to keep
				continue
			}
			is, err := hub.stands(*it.Entry)
			if err != nil {
				return err
			}
			switch is {
			case standsOwn:
				if err := hub.beside(ctx, *it.Entry); err != nil {
					if err := waits(err, it.Entry); err != nil {
						return err
					}
					continue
				}
				s.setFree(it.Path)
				continue
			case standsNone:
				if it.Entry.Kind != contract.EntryDir && asks(it.Path) { // a folder starts no program
					left[it.Path] = it.Entry.ContentID
					continue
				}
				if err := hub.land(ctx, *it.Entry); err != nil {
					if err := waits(err, it.Entry); err != nil {
						return err
					}
					continue
				}
			}
			again = append(again, it)
		}
		return sign(again)
	}
	held := map[string]incoming{} // as in signAgain
	if err = walk(ctx, hub, func(items []incoming) error { return look(holdHalves(items, held)) }); err != nil {
		return review, stuck, err
	}
	var single, again []incoming
	var alone []contract.Entry // databases with a -wal beside them at the hub that is not theirs
	for _, p := range slices.Sorted(maps.Keys(held)) {
		db := held[p]
		wal, two := held[walOf(p)]
		if of, part := dbOf(p); part == dbWal && held[of].Entry != nil && db.Entry != nil && db.Entry.Kind == contract.EntryFile {
			continue // it goes with its database
		} else if part == dbWal || !two || wal.Entry == nil || wal.Entry.Kind != contract.EntryFile {
			single = append(single, db)
			continue
		}
		if (known(db) || s.free[p]) && (known(wal) || s.free[wal.Path]) || !known(db) && !w.takes(db.Entry) || !known(wal) && !w.takes(wal.Entry) {
			continue
		}
		err := s.takeOverPair(ctx, hub, *db.Entry, *wal.Entry, asks)
		switch {
		case errors.Is(err, errNotItsWal):
			single, alone = append(single, db), append(alone, *db.Entry)
		case errors.Is(err, errPairStays):
			if slices.Contains(review, p) {
				left[p], left[wal.Path] = db.Entry.ContentID, wal.Entry.ContentID
			}
		case err != nil:
			if err := waits(err, db.Entry, wal.Entry); err != nil {
				return review, stuck, err
			}
		default:
			again = append(again, db, wal)
		}
	}
	if err = look(single); err != nil {
		return review, stuck, err
	}
	if err = sign(again); err != nil {
		return review, stuck, err
	}
	for _, db := range alone { // its next version takes that -wal away
		if is, err := hub.stands(db); err != nil {
			return review, stuck, err
		} else if is == standsTaken {
			s.setFree(db.Path)
			hub.over(db.Path)
		}
	}
	return review, stuck, nil
}

var (
	errNotItsWal = errors.New("the -wal is of another version of the database")
	errPairStays = errors.New("the database is not signed now")
)

// takeOverPair does for a database and its -wal what takeOver does for a file, with both or with none. nil: both are here, and they are signed
// together. errNotItsWal: the -wal is in kept/files, and the database is looked at alone. errPairStays: nothing more is to do for them now.
func (s *stampBook) takeOverPair(ctx context.Context, hub recoverHub, db, wal contract.Entry, asks func(p string) bool) error {
	free := func() error {
		s.setFree(db.Path)
		s.setFree(wal.Path)
		return errPairStays
	}
	if !hub.syncs(db.Path) || !hub.syncs(wal.Path) {
		return free()
	}
	isDB, err := hub.stands(db)
	if err != nil {
		return err
	}
	isWal, err := hub.stands(wal)
	if err != nil {
		return err
	}
	keep := func(e contract.Entry, is standing) error {
		if is == standsTaken || !wholeEntry(e) {
			return nil
		}
		return hub.keep(ctx, e)
	}
	switch {
	case !wholeEntry(db) || !wholeEntry(wal): // nobody can use them together
		if err := errors.Join(keep(db, isDB), keep(wal, isWal)); err != nil {
			return err
		}
		return free()
	case isDB != standsTaken || isWal != standsTaken:
		if fits, err := hub.fits(ctx, db, wal); err != nil {
			return err
		} else if !fits {
			if err := keep(wal, isWal); err != nil {
				return err
			}
			s.setFree(wal.Path)
			return errNotItsWal
		}
	}
	switch {
	case isDB == standsOwn || isWal == standsOwn:
		if err := hub.beside(ctx, db, wal); err != nil {
			return err
		}
		return free()
	case isDB == standsNone && asks(db.Path):
		return errPairStays
	case isDB == standsNone || isWal == standsNone:
		return hub.land(ctx, db, wal)
	}
	return nil
}

// wholeEntry reports whether an entry's content is the one that it names, for an entry that nobody signed.
func wholeEntry(e contract.Entry) bool {
	switch e.Kind {
	case contract.EntryDir:
		return true
	case contract.EntrySymlink:
		return e.ContentID == contract.SymlinkContentID(e.Target)
	case contract.EntryFile:
		var size int64
		for _, c := range e.Chunks {
			size += c.Size
		}
		return size == e.Size && e.ContentID == contract.ContentID(e.Chunks)
	}
	return false
}
