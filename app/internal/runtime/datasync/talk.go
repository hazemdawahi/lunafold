package datasync

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// facts are what data.report says, as they were when the loop looked last.
type facts struct {
	// disks: their room can have changed since.
	disks  bool
	free   int64 // Options.Free when the loop looked at them last
	room   []contract.DataDisk
	reach  []contract.DataReach
	busy   []contract.DataProject
	costly bool
}

// talk says everything that the router has to hear, one thing after another, so it hears them in the order in which they are
// true. What was not answered is said again after dataRetryMs, or with the next connection.
func (l *Loop) talk(ctx context.Context) {
	var look time.Time // when the facts are looked at again
	for {
		l.mu.Lock()
		news, stale := l.news, l.stale
		l.mu.Unlock()
		if stale || !l.o.Clock.Now().Before(look) {
			l.notice()
			look = l.o.Clock.Now().Add(progress)
		}
		l.mu.Lock()
		epoch, may := l.hello, l.connected && !l.o.Clock.Now().Before(l.quiet)
		l.mu.Unlock()
		if may {
			if err := l.speak(ctx); err != nil && ctx.Err() == nil {
				l.o.Logger.Debug("the router did not answer about big files", "err", err)
				l.mu.Lock()
				if l.hello == epoch {
					l.quiet = l.o.Clock.Now().Add(retry)
					l.deaf()
				}
				l.mu.Unlock()
			}
		}
		l.mu.Lock()
		until, now := look, l.o.Clock.Now()
		if l.connected && l.quiet.After(now) {
			until = earlier(until, l.quiet)
		} else if l.connected {
			for _, m := range l.moves {
				if m.open > 0 && m.takes && m.state == contract.DataMoving {
					until = earlier(until, m.said.Add(progress))
				}
			}
		}
		l.mu.Unlock()
		if l.wait(ctx, news, until) != nil {
			return
		}
	}
}

// ask is one call of the router, which has dataAnswerMs.
func (l *Loop) ask(ctx context.Context, call func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, contract.DataAnswerMs*time.Millisecond)
	defer cancel()
	return call(ctx)
}

// notice looks at the facts, and forgets the transfers that this device gave.
func (l *Loop) notice() {
	l.mu.Lock()
	l.facts.disks, l.stale = l.facts.disks || l.stale, false
	l.mu.Unlock()
	reach, busy, costly, free, spaces := l.o.Reach(), l.o.Busy(), l.o.Costly(), l.o.Free(), l.o.Spaces()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.facts.costly != costly {
		l.tell() // for what goes on, or stops, by it
	}
	if slices.ContainsFunc(l.facts.busy, func(p contract.DataProject) bool { return !slices.Contains(busy, p) }) {
		l.freed()
	}
	if len(l.waits) > 0 && !slices.Equal(l.facts.reach, reach) { // one of them may be the way that a file waits for
		for k := range l.waits {
			l.lookBy(k.spaceID, 0, k.path)
		}
		clear(l.waits)
	}
	l.facts.reach, l.facts.busy, l.facts.costly = reach, busy, costly
	now := l.o.Clock.Now()
	for id, m := range l.moves {
		given := !m.given.IsZero() && now.Sub(m.given) >= progress // the receiver has said by now that it is whole
		if given || l.o.Pipe == nil && !m.takes && m.open == 0 && now.Sub(m.last) >= contract.DataShortLivedMs*time.Millisecond {
			delete(l.moves, id)
		}
		l.facts.disks = l.facts.disks || m.takes && m.open > 0
	}
	if d := free - l.facts.free; !l.facts.disks && max(d, -d) < contract.DataBatchBytes {
		return
	}
	l.facts.disks, l.facts.free = false, free
	l.mu.Unlock()
	room, err := l.o.Store.Disks(spaces)
	l.mu.Lock()
	if err != nil {
		l.o.Logger.Debug("nobody can say how much room the disks have", "err", err)
		return
	}
	l.facts.room = room
}

// speak says all that there is to say now.
func (l *Loop) speak(ctx context.Context) error {
	spaces := l.o.Spaces()
	l.mu.Lock()
	hello, stale := l.hello, l.stale
	first := hello != l.greeted
	if first { // the page of a space is the truth, so what else would have asked for one is said with it
		for _, id := range spaces {
			l.holds[id] = true
		}
		clear(l.stuck)
	}
	l.mu.Unlock()
	if stale { // since a moment
		l.notice()
	}
	if err := l.report(ctx, first); err != nil {
		return err
	}
	for {
		l.mu.Lock()
		spaces := slices.Sorted(maps.Keys(l.holds))
		clear(l.holds)
		l.mu.Unlock()
		for i, id := range spaces {
			if err := l.hold(ctx, id); err != nil {
				l.mu.Lock()
				for _, id := range spaces[i:] {
					l.holds[id] = true
				}
				l.mu.Unlock()
				return err
			}
		}
		if err := l.say(ctx); err != nil {
			return err
		}
		if err := l.words(ctx); err != nil {
			return err
		}
		l.mu.Lock()
		if l.greeted != hello {
			l.greeted = hello
			l.tell()
		}
		more := len(l.drops)+len(l.holds) > 0
		for id, c := range l.pending {
			more = more || len(c) > 0 && !l.paused[id]
		}
		l.mu.Unlock()
		if !more {
			return l.report(ctx, false)
		}
	}
}

// ---------------------------------------------------------------------------------------------
// data.hold
// ---------------------------------------------------------------------------------------------

// hold compares what this device holds in a space with what the router thinks (data-moves.md §3.3).
func (l *Loop) hold(ctx context.Context, spaceID string) error {
	var held []contract.DataHeldVersion
	sets := map[string]contract.DataSet{}
	for s := range l.o.Layer.Held() {
		if s.SpaceID != spaceID || s.Version == 0 || s.DeletedAt != nil || l.leavesOut(spaceID, s.Path) {
			continue
		}
		if h, ok := l.o.Layer.Here(spaceID, s.Path); ok && h.Version == s.Version && !l.stays(s) && !l.isTorn(s) { // else a move or a delete is still to be said
			held = append(held, contract.DataHeldVersion{Path: s.Path, Version: s.Version, ManifestID: h.ManifestID})
			sets[s.Path] = h
		}
	}
	slices.SortFunc(held, func(a, b contract.DataHeldVersion) int { return cmp.Compare(a.Path, b.Path) })
	h := contract.DataHold{SpaceID: spaceID, Count: int64(len(held)), Digest: contract.DataHoldDigest(held)}
	var unknown []contract.DataChange
	for page := -1; ; page++ {
		if page >= 0 {
			from := min(page*contract.DataSayMax, len(held))
			to := min(from+contract.DataSayMax, len(held))
			h.Held, h.Last = append([]contract.DataHeldVersion{}, held[from:to]...), to == len(held)
			if from > 0 {
				h.After = held[from-1].Path
			}
		}
		var r contract.DataHoldResult
		if err := l.ask(ctx, func(ctx context.Context) (err error) { r, err = l.o.Hub.Hold(ctx, h); return err }); err != nil {
			return err
		}
		for _, path := range r.Unknown {
			if s, ok := sets[path]; ok {
				unknown = append(unknown, putOf(s, s.Version, l.o.Clock.Now()))
			}
		}
		if !r.More || h.Last {
			break
		}
	}
	for part := range slices.Chunk(unknown, contract.DataSayMax) {
		if err := l.sayAgain(ctx, part); err != nil {
			return err
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.owes[spaceID] && !l.holds[spaceID] {
		delete(l.owes, spaceID)
		l.tell()
	}
	return nil
}

// sayAgain says copies that the router wants to hear again. For one that is being replaced now it hears what is here after that.
func (l *Loop) sayAgain(ctx context.Context, copies []contract.DataChange) error {
	l.mu.Lock()
	copies = slices.DeleteFunc(copies, func(c contract.DataChange) bool {
		k := key{c.SpaceID, c.Path}
		switch {
		case l.keptAs(k.spaceID, k.path) != contract.KeepNone:
		case l.stands(c):
			l.saying[k] = true
			return false
		case l.putting[k]:
			l.asked[k] = true
		default: // it was replaced since
			l.holds[c.SpaceID] = true
		}
		return true
	})
	l.mu.Unlock()
	if len(copies) == 0 {
		return nil
	}
	err := l.changes(ctx, copies, true)
	l.mu.Lock()
	defer l.mu.Unlock()
	clear(l.saying)
	l.tell()
	return err
}

// stays reports a copy that could not follow its move. The router takes it for gone until the version is at its new path, so it
// sends that one with a transfer, and only then hears that the old copy is still here. Or on the next connection, since that
// version can be gone by then.
func (l *Loop) stays(s contract.DataSet) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := key{s.SpaceID, s.Path}
	to, ok := l.stuck[k]
	if !ok {
		return false
	}
	if h, here := l.o.Layer.Here(to.SpaceID, to.Path); here && h.Version >= to.Version || s.Version >= to.Version {
		delete(l.stuck, k)
		return false
	}
	return true
}

// putOf says that this device has a version of the router's, after base.
func putOf(set contract.DataSet, base int64, now time.Time) contract.DataChange {
	return contract.DataChange{SpaceID: set.SpaceID, Path: set.Path, Kind: set.Kind, Op: contract.DataPut, Base: base,
		ManifestID: set.ManifestID, Size: &set.Size, Files: &set.Files, ConflictOf: set.ConflictOf, ChangedAt: &set.ChangedAt, AgeMs: new(set.AgeMs(now))}
}

// ---------------------------------------------------------------------------------------------
// data.say
// ---------------------------------------------------------------------------------------------

// say says a page of what the router has not answered: first what Lunafold removed here, then what the looks found.
func (l *Loop) say(ctx context.Context) error {
	l.mu.Lock()
	drops := l.drops[:min(len(l.drops), contract.DataSayMax)]
	l.mu.Unlock()
	if len(drops) > 0 {
		say := slices.DeleteFunc(slices.Clone(drops), func(c contract.DataChange) bool { return l.keptAs(c.SpaceID, c.Path) != contract.KeepNone })
		if len(say) > 0 {
			if err := l.changes(ctx, say, false); err != nil {
				return err
			}
		}
		l.mu.Lock()
		l.drops = slices.Clone(l.drops[len(drops):])
		l.mu.Unlock()
		return nil
	}
	l.mu.Lock()
	var space string
	for _, id := range slices.Sorted(maps.Keys(l.pending)) {
		if len(l.pending[id]) > 0 && !l.paused[id] {
			space = id
			break
		}
	}
	all := l.pending[space]
	page := all[:min(len(all), contract.DataSayMax)]
	if len(page) == 0 {
		l.mu.Unlock()
		return nil
	}
	var said []contract.DataChange
	for _, c := range page {
		if l.keptAs(c.SpaceID, c.Path) != contract.KeepNone {
			l.answered(c, true)
			continue
		}
		_, back := l.o.Layer.Here(c.SpaceID, c.From)
		if c.Op == contract.DataMove && (back && !l.putting[key{c.SpaceID, c.From}] || l.keptAs(c.SpaceID, c.From) != contract.KeepNone) {
			// The router sent the version to the old path meanwhile, so nothing was moved: what is at the new one is new there. So
			// is what came out of a folder that is kept on one computer: nobody hears where it was.
			if err := l.o.Layer.Answer(c, contract.DataSet{}); err == nil {
				c.Op, c.From, c.Base = contract.DataPut, "", 0
			}
		}
		if l.stands(c) {
			said = append(said, c)
			l.saying[key{c.SpaceID, c.Path}], l.saying[key{c.SpaceID, c.From}] = true, true
		} else {
			l.lookBy(space, l.o.quiet(contract.DataLookAfterEventMs), c.Path)
			l.spot(space).failed = contract.NewError(contract.CodeLocked, "a big file is being replaced") // for LookNow
			l.touch(space, c.Path)
		}
	}
	l.mu.Unlock()
	var err error
	if len(said) > 0 {
		err = l.changes(ctx, said, true)
	}
	l.mu.Lock()
	clear(l.saying)
	if now := l.pending[space]; err == nil && len(now) >= len(page) && &now[0] == &all[0] { // else a look has found newer ones
		l.pending[space] = now[len(page):]
	}
	l.tell()
	l.mu.Unlock()
	return err
}

// stands reports whether a change that a look found is still one: nothing was placed at its paths since, or is being placed. l.mu
// is held.
func (l *Loop) stands(c contract.DataChange) bool {
	if l.putting[key{c.SpaceID, c.Path}] || l.putting[key{c.SpaceID, c.From}] {
		return false
	}
	h, here := l.o.Layer.Here(c.SpaceID, c.Path)
	if c.Op == contract.DataPut {
		return !here || h.Version == c.Base
	}
	if !here && c.Op == contract.DataMove {
		_, here = l.o.Layer.Here(c.SpaceID, c.From)
	}
	return !here
}

// changes says at most dataSayMax changes and takes the answers. ours: the layer has them.
func (l *Loop) changes(ctx context.Context, said []contract.DataChange, ours bool) error {
	var answers []contract.DataAnswer
	if err := l.ask(ctx, func(ctx context.Context) (err error) { answers, err = l.o.Hub.Say(ctx, said); return err }); err != nil {
		return err
	}
	if len(answers) != len(said) {
		return contract.NewError(contract.CodeInvalidRequest, "the router answered another number of changes")
	}
	if !ours {
		return nil
	}
	more := map[string][]string{}
	for i, c := range said {
		again, err := l.answer(ctx, c, answers[i])
		if err != nil {
			l.o.Logger.Debug("an answer of the router was not taken", "path", c.Path, "op", c.Op, "err", err)
		}
		if again {
			more[c.SpaceID] = append(more[c.SpaceID], c.Path)
		}
		if e := answers[i].Error; e == nil || e.Code != contract.CodeNotFound || c.Op != contract.DataMove { // that one was said as another change
			l.mu.Lock()
			l.answered(c, err == nil && !again && knows(c, answers[i]))
			l.mu.Unlock()
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, paths := range more {
		l.lookNow(id, paths...)
	}
	return nil
}

// knows reports whether an answer means that the router has what is on this disk: an older version that nobody changed here counts,
// since a transfer brings the newer one.
func knows(c contract.DataChange, a contract.DataAnswer) bool {
	return a.Held == "" && a.Waits == "" && !a.Rejected && (a.Error == nil || a.Older && c.Op == contract.DataPut || a.Error.Code == contract.CodeNotFound && c.Op != contract.DataPut)
}

// answer takes the answer to a change. again: the next look has more to say about it.
func (l *Loop) answer(ctx context.Context, c contract.DataChange, a contract.DataAnswer) (again bool, err error) {
	var now contract.DataSet
	if a.Set != nil {
		now = *a.Set
	}
	code := contract.ErrorCode("")
	if a.Error != nil {
		code = a.Error.Code
	}
	k := key{c.SpaceID, c.Path}
	switch {
	case a.Held != "":
		return false, nil // it is said again after each look, until the owner decided
	case a.Waits != "": // nobody could fetch it from here, so nothing was done and the file stays as it was
		l.mu.Lock()
		l.waits[k] = l.o.Clock.Now().Add(contract.DataLookEveryMs * time.Millisecond)
		l.mu.Unlock()
		return false, nil
	case a.Rejected:
		if err := l.o.Layer.Answer(c, now); err != nil || a.Set == nil {
			return false, err
		}
		l.mu.Lock()
		l.jobs[todo{k, opRestore}] = &job{set: now}
		l.tell()
		l.mu.Unlock()
		return false, nil
	case code == contract.CodeConflict && a.Set != nil: // the version of the answer comes and is placed first
		if err := l.leaves(ctx, c); err != nil {
			return false, err
		}
		switch {
		case now.Entry != nil:
			l.ordinary(now)
			if c.Op != contract.DataMove {
				return false, nil // the file sync asks for it (Release). Until then it is said again after each look
			}
		case a.Older:
			err := l.o.Layer.Older(c, now)
			if err == nil && now.DeletedAt != nil { // else a transfer brings the version that takes its place
				l.mu.Lock()
				l.put(&job{set: now})
				l.mu.Unlock()
			}
			return false, err
		}
		return true, l.o.Layer.Answer(c, now)
	case code == contract.CodeInvalidState: // the file sync takes the newer entry first, and the file is said again after the next look
		if c.Op != contract.DataMove {
			return false, nil
		}
		if err := l.leaves(ctx, c); err != nil {
			return false, err
		}
		return false, l.o.Layer.Answer(c, now)
	case code == contract.CodeNotFound:
		err := l.o.Layer.Answer(c, contract.DataSet{})
		if err == nil && c.Op == contract.DataMove { // the router lost the record: what is here is a new one there
			c.Op, c.From, c.Base = contract.DataPut, "", 0
			return false, l.changes(ctx, []contract.DataChange{c}, true)
		}
		return false, err
	case code != "":
		return false, contract.NewError(code, a.Error.Message)
	}
	again = c.Op == contract.DataDelete && now.DeletedAt == nil && now.Version != c.Base ||
		(c.Op == contract.DataPut || c.Op == contract.DataMove) && now.ManifestID != c.ManifestID
	return again, l.o.Layer.Answer(c, now)
}

// leaves says of a move that was none that the old one is gone: what is here is a new one at the new path. Else nobody would have
// it, and nobody say so.
func (l *Loop) leaves(ctx context.Context, c contract.DataChange) error {
	if c.Op != contract.DataMove {
		return nil
	}
	gone := contract.DataChange{SpaceID: c.SpaceID, Path: c.From, Kind: c.Kind, Op: contract.DataDelete, Base: c.Base}
	return l.changes(ctx, []contract.DataChange{gone}, false)
}

// ---------------------------------------------------------------------------------------------
// data.moved and data.report
// ---------------------------------------------------------------------------------------------

// words says how the transfers go: a new state at once, and that this device is at work every dataProgressMs.
func (l *Loop) words(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(l.moves)) {
		m, now := l.moves[id], l.o.Clock.Now()
		if m == nil || !m.news && !(m.takes && m.open > 0 && m.state == contract.DataMoving && now.Sub(m.said) >= progress) {
			continue
		}
		w, words := contract.DataMoved{TransferID: id, State: m.state, Pieces: m.pieces, Bytes: m.bytes, Left: m.left, Code: m.code}, m.words
		l.mu.Unlock()
		err := l.ask(ctx, func(ctx context.Context) error { return l.o.Hub.Moved(ctx, w) })
		l.mu.Lock()
		if contract.IsCode(err, contract.CodeNotFound) { // it does not know the transfer any more, so it hears what is here
			l.holds[m.set.SpaceID] = true
		} else if err != nil {
			return err
		}
		if m.said, m.heard = now, w.Bytes; m.words == words {
			if m.news = false; m.over() {
				delete(l.moves, id)
			}
		}
	}
	return nil
}

// report says the facts when they changed, or at once with first.
func (l *Loop) report(ctx context.Context, first bool) error {
	l.reporting.Lock()
	defer l.reporting.Unlock()
	l.mu.Lock()
	r := contract.DataReport{Disks: append([]contract.DataDisk{}, l.facts.room...), Reach: append([]contract.DataReach{}, l.facts.reach...),
		Busy: append([]contract.DataProject{}, l.facts.busy...), Costly: l.facts.costly, NoReach: l.o.NoReach, Paused: slices.Sorted(maps.Keys(l.paused)),
		Transfers: slices.Sorted(maps.Keys(l.moves))}
	if r.Transfers == nil {
		r.Transfers = []string{}
	}
	told, epoch, now, short := l.told, l.hello, l.o.Clock.Now(), l.short
	l.short = false
	due := first || told == nil || !slices.Equal(r.Reach, told.Reach) || !slices.Equal(r.Busy, told.Busy) || r.Costly != told.Costly ||
		!slices.Equal(r.Paused, told.Paused) || !slices.Equal(r.Transfers, told.Transfers)
	if since := now.Sub(l.toldAt); !due { // nothing waits for less room, and a job can write for a week
		least := int64(contract.DataBatchBytes)
		due = short && otherRoom(told.Disks, r.Disks, 1, true) || since >= progress && otherRoom(told.Disks, r.Disks, least, false) ||
			since >= contract.DataLookEveryMs*time.Millisecond && otherRoom(told.Disks, r.Disks, least, true)
	}
	l.mu.Unlock()
	if !due {
		return nil
	}
	if err := l.ask(ctx, func(ctx context.Context) error { return l.o.Hub.Report(ctx, r) }); err != nil {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.short = l.short || short
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hello == epoch {
		l.told, l.toldAt = &r, now
	}
	return nil
}

// otherRoom reports whether the disks are others, or have at least so many bytes more room for a version; with less, also when it
// is so much less, or the trash that stays is another.
func otherRoom(was, is []contract.DataDisk, bytes int64, less bool) bool {
	return !slices.EqualFunc(was, is, func(a, b contract.DataDisk) bool {
		more, stays := (b.Free-b.Promised+b.Yields)-(a.Free-a.Promised+a.Yields), (a.Trash-a.Yields)-(b.Trash-b.Yields)
		return slices.Equal(a.SpaceIDs, b.SpaceIDs) && a.Total == b.Total && more < bytes && (!less || max(-more, stays, -stays) < bytes)
	})
}
