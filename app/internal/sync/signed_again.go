package sync

import (
	"context"
	"maps"
	"slices"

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
	// waits reports a path whose change waits for `lunafold review`: only the yes to it signs that one (signThese).
	waits(p string) bool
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
}

// againWork is what is to be signed again after machines left.
type againWork struct {
	Left []left `json:"left"`
	// From is when the walk may begin, and Stamp what it signs with: the same one for a database and its -wal.
	From  int64 `json:"from"`
	Stamp int64 `json:"stamp"`
	// Done: the walk is over. What nobody took is named until Until; it is under keyNobody, by path.
	Done  bool  `json:"done,omitempty"`
	Until int64 `json:"until,omitempty"`
}

// untaken is an entry of a machine that left, which this computer never took.
type untaken struct {
	Stamp int64  `json:"s"`
	By    string `json:"b"`
	Kept  bool   `json:"k,omitempty"` // it is in kept/files, and the file of this computer goes over it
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
			gone = append(gone, left{m.ID, m.Name, mine && !stays})
			own = own || m.ID == me // new keys for this computer: it signs its own entries at once
		}
	}
	if len(gone) == 0 {
		return nil
	}
	w := againWork{From: now, Stamp: now}
	var was againWork
	if _, err := s.getWork(keyAgain, &was); err != nil {
		return err
	}
	if was.Done && now >= was.Until {
		was = againWork{}
		if err := s.setWork(keyNobody, nil); err != nil {
			return err
		}
	}
	if !mine && !own {
		w.From += contract.SignAgainWaitMs
		if !was.Done && was.From > 0 {
			w.From = min(w.From, was.From)
		}
	}
	w.Left = append(slices.DeleteFunc(was.Left, func(l left) bool { return slices.ContainsFunc(gone, func(g left) bool { return g.ID == l.ID }) }), gone...)
	return s.setWork(keyAgain, w)
}

// againDue is when signAgain has something to do; 0: never.
func (s *stampBook) againDue() (int64, error) {
	var w againWork
	if ok, err := s.getWork(keyAgain, &w); err != nil || !ok || w.Done {
		return 0, err
	}
	return w.From, nil
}

// leftBy reports whether an entry that id signed is for signAgain: until that is over, the engine sends nothing over one, since
// its text may be nowhere else. An error is a yes to that.
func (s *stampBook) leftBy(id string) (bool, error) {
	var w againWork
	ok, err := s.getWork(keyAgain, &w)
	return err != nil || ok && !w.Done && slices.ContainsFunc(w.Left, func(l left) bool { return l.ID == id }), err
}

// signAgain walks through the index once and signs what this computer took of the machines that left: exactly the change whose
// sum it knows, so the hub cannot put another time or another text under its name. Where it never took what is there and has a file
// of its own, the other text goes into kept/files first, and only then its own goes up. A path where that fails, without room or
// without the pieces, waits fullRescanIntervalS. An error leaves the work for the next time. The engine pulls to the head of the
// feed first.
func (s *stampBook) signAgain(ctx context.Context, hub againHub, rules signedRules, now int64) error {
	var w againWork
	if ok, err := s.getWork(keyAgain, &w); err != nil || !ok || w.Done || now < w.From {
		return err
	}
	nobody := map[string]untaken{}
	if _, err := s.getWork(keyNobody, &nobody); err != nil {
		return err
	}
	waits := false
	err := walk(ctx, hub, func(items []incoming) error {
		var again []incoming
		var over []string
		for _, it := range items {
			if it.Signed == nil || !slices.ContainsFunc(w.Left, func(l left) bool { return l.ID == it.Signed.By }) || rules.check(it).Why == "" {
				continue
			}
			k, err := s.at(it.Path)
			if err != nil {
				return err
			}
			if k.is() && k.Sum == sumOf(rules.ns, it.entry(), *it.Signed) {
				again = append(again, it)
				continue
			}
			if it.Entry == nil || hub.waits(it.Path) {
				continue
			}
			is, err := hub.stands(*it.Entry)
			if err != nil {
				return err
			}
			// A folder has no text, and what is older than K this computer has seen.
			if it.Entry.Kind != contract.EntryDir && it.Signed.Stamp >= k.Stamp && is != standsTaken {
				n := untaken{it.Signed.Stamp, it.Signed.By, is == standsOwn}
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
			if is != standsNone {
				over = append(over, it.Path)
			}
		}
		if len(over) > 0 { // written down first: else a stop in between forgets to name them
			if err := s.setWork(keyNobody, nobody); err != nil {
				return err
			}
			if err := hub.save(); err != nil {
				return err
			}
			for _, p := range over {
				hub.over(p)
			}
		}
		return s.signThese(ctx, hub, rules, again, w.Stamp, func(it incoming) int64 { return it.Signed.Stamp })
	})
	if err != nil {
		return err
	}
	w.Done, w.Until = !waits, now+contract.HistoryRetentionDays*24*3600*1000
	if waits {
		w.From = now + contract.FullRescanIntervalS*1000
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
	if ok, err := s.getWork(keyAgain, &w); err != nil || !ok || w.Done && now >= w.Until {
		return nil, err
	}
	if _, err := s.getWork(keyNobody, &nobody); err != nil {
		return nil, err
	}
	var out []signedCount
	for _, l := range w.Left {
		at := signedCount{Reason: reasonUnknownWriter, Machine: l.Name, Removed: true}
		kept := at
		kept.Place = place
		for _, p := range slices.Sorted(maps.Keys(nobody)) {
			n, c := nobody[p], &at
			if n.By != l.ID {
				continue
			}
			if n.Kept {
				c = &kept
			} else if k, err := s.at(p); err != nil {
				return nil, err
			} else if !l.Mine || k.Stamp >= n.Stamp {
				continue
			}
			if c.Count++; len(c.Paths) < reportPaths {
				c.Paths = append(c.Paths, p)
			}
		}
		for _, c := range []signedCount{at, kept} {
			if c.Count > 0 {
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// signThese signs changes again and has the hub store them. Every part but the stamps is that of the entry. The yes to a review of
// what a machine wrote that left calls it too, with before = the entry's stamp.
func (s *stampBook) signThese(ctx context.Context, hub againHub, rules signedRules, items []incoming, stamp int64, before func(incoming) int64) error {
	for part := range slices.Chunk(items, contract.CommitMaxChanges) {
		var changes []incoming
		for _, it := range part {
			b := before(it)
			signed, err := rules.book.SignChange(rules.ns, it.entry(), b, max(stamp, b+1))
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
		}
		if err := hub.save(); err != nil {
			return err
		}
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
		if next == "" {
			return nil
		}
		cursor = next
	}
}

// recoverWork is the one walk after `--recover`.
type recoverWork struct {
	Stamp int64 `json:"stamp"`
	// Review are the protected paths that nobody has here and that wait for `lunafold review`, all in one list. Answered: the person
	// has seen that list, and Yes that he took them.
	Review   []string `json:"review,omitempty"`
	Answered bool     `json:"answered,omitempty"`
	Yes      bool     `json:"yes,omitempty"`
	Done     bool     `json:"done,omitempty"`
}

// recoverHub is what that walk needs besides.
type recoverHub interface {
	againHub
	// syncs is false for a path that never syncs, protected true for one of state.md §10.4.
	syncs(p string) bool
	protected(p string) bool
	// land fetches the pieces, checks each hash, and writes the entry where nothing is.
	land(ctx context.Context, e contract.Entry) error
	// beside puts the entry beside the file here as a conflict copy, once also when it is asked again, and sends the file here.
	beside(ctx context.Context, e contract.Entry) error
}

// beginRecover writes down that the person took over what the hub has (trust.md §16.4). Only the computer that recovered calls it,
// once, after follow dropped every K.
func (s *stampBook) beginRecover(now int64) error {
	return s.setWork(keyRecover, recoverWork{Stamp: now})
}

// recoverDue reports whether takeOver has something to do now.
func (s *stampBook) recoverDue() (bool, error) {
	var w recoverWork
	ok, err := s.getWork(keyRecover, &w)
	return ok && !w.Done && (len(w.Review) == 0 || w.Answered), err
}

// toReview are the protected files that wait for the person after `--recover`.
func (s *stampBook) toReview() ([]string, error) {
	var w recoverWork
	if _, err := s.getWork(keyRecover, &w); err != nil || w.Done || w.Answered {
		return nil, err
	}
	return w.Review, nil
}

// reviewed is his answer to all of them.
func (s *stampBook) reviewed(yes bool) error {
	var w recoverWork
	if ok, err := s.getWork(keyRecover, &w); err != nil || !ok || w.Done {
		return err
	}
	w.Answered, w.Yes = true, yes
	return s.setWork(keyRecover, w)
}

// takeOver looks at each entry of before `--recover` without asking who signed it, this once: the person said that he takes them.
// Its content has to be the one that it names. A delete of before counts for nothing. An error leaves the work for the next time.
func (s *stampBook) takeOver(ctx context.Context, hub recoverHub, rules signedRules) error {
	var w recoverWork
	if ok, err := s.getWork(keyRecover, &w); err != nil || !ok || w.Done || len(w.Review) > 0 && !w.Answered {
		return err
	}
	var review []string
	err := walk(ctx, hub, func(items []incoming) error {
		var again []incoming
		for _, it := range items {
			if it.Entry == nil || it.Signed != nil && rules.check(it).Why == "" || !hub.syncs(it.Path) || !wholeEntry(*it.Entry) {
				continue
			}
			is, err := hub.stands(*it.Entry)
			if err != nil {
				return err
			}
			switch is {
			case standsOwn:
				if err := hub.beside(ctx, *it.Entry); err != nil {
					return err
				}
				continue
			case standsNone:
				if hub.protected(it.Path) && !w.Yes {
					if !w.Answered {
						review = append(review, it.Path)
					}
					continue
				}
				if err := hub.land(ctx, *it.Entry); err != nil {
					return err
				}
			}
			again = append(again, it)
		}
		// Nobody here saw anything that it could check, so before is 0.
		return s.signThese(ctx, hub, rules, again, w.Stamp, func(incoming) int64 { return 0 })
	})
	if err != nil {
		return err
	}
	w.Review, w.Done = review, len(review) == 0
	return s.setWork(keyRecover, w)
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
