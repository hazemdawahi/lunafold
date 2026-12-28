package sync

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the router can carry it carries (data.md §2.1): a big file that git does not ignore is an ordinary one while the router has room
// for it, and the data layer's else. This device decides that in one place, here, after each scan, for the files that isBig says it
// of. The data layer asks for the answer (Leaves).

// dataRoom is the engine's part of that. The engine goroutine owns it, but for what recMu guards.
type dataRoom struct {
	// words are the files of which the router's room was asked, until it has them. recMu guards the map for Leaves.
	words map[string]roomWord
	// couldGo are the big files that would be ordinary ones if the router had room, with their size, and homes those of backs that
	// go back for that reason.
	couldGo map[string]int64
	homes   map[string]bool
	// homeAt is when the room is asked for them again, and homeBudget the storageBudgetBytes at the last time.
	homeAt     time.Time
	homeBudget int64
}

// roomWord is what was decided about a file, as it was then.
type roomWord struct {
	st     localStat
	digest Digest
	big    bool      // the router has no room for it
	at     time.Time // zero: the router has to be asked, or asked again
}

func newDataRoom() dataRoom {
	return dataRoom{words: map[string]roomWord{}, couldGo: map[string]int64{}, homes: map[string]bool{}}
}

const roomRetry = contract.UploadHoldRetryMs * time.Millisecond

// roomFor is what the last look at the room said about the file at p. known is false when it has to be asked: never before for this
// version, or long ago.
func (e *engine) roomFor(p string, st localStat) (big, known bool) {
	w, ok := e.words[p]
	known = ok && unchanged(st, w.st) && e.clock().Now().Sub(w.at) < roomRetry
	return known && w.big, known
}

// setWord notes what was decided about a file. The data layer hears of one that is its own now: its look after the event can
// have come before the router answered.
func (e *engine) setWord(p string, w *roomWord) {
	e.recMu.Lock()
	was := e.words[p].big
	if w == nil {
		delete(e.words, p)
	} else {
		e.words[p] = *w
	}
	e.recMu.Unlock()
	if d := e.s.deps.Data; d != nil && w != nil && w.big && !was {
		d.Changed(e.ns, []string{p})
	}
}

// wordDigest is the digest of a file that stands still since its room was asked.
func (e *engine) wordDigest(it *localItem) *Digest {
	if w, ok := e.words[it.path]; ok && it.st.sameFile(w.st) {
		return &w.digest
	}
	return nil
}

// carriedCost is what the router counts for the contents of a file.
func carriedCost(size int64) int64 {
	return size + contract.BlobOverheadBytes*(1+size/contract.WorkerChunkBytes)
}

// roomBig is what the contents of big files may still take, as the router told last, less those that are on their way.
func (e *engine) roomBig() (free int64, known bool) {
	t, ok := e.s.deps.Storage.(contract.BigRoomTeller)
	if !ok {
		return 0, false
	}
	if free, known = t.RoomBig(); known {
		for _, w := range e.words {
			if !w.big && !w.at.IsZero() {
				free -= carriedCost(w.st.Size)
			}
		}
	}
	return free, known
}

// giveRoom decides about the files of a scan that only the router's room makes ordinary ones: those that do not fit become the data
// layer's. While the router does not answer they wait, and nothing is said of them; everything else goes on.
func (e *engine) giveRoom(ctx context.Context, out *scanOut) error {
	for p := range e.words {
		if out.covers(p) && out.items[p] == nil && out.big[p] == nil {
			e.setWord(p, nil)
		}
	}
	var open []*localItem
	var first []string
	for p, it := range out.items {
		switch r := e.recs[p]; {
		case !it.asksRoom || it.unstable || it.digest == nil:
		case r.remote() && sameContent(it, r):
			it.asksRoom = false // the router has it
		default:
			e.setWord(p, &roomWord{st: it.st, digest: *it.digest}) // else the next round would read it again
			open = append(open, it)
			for _, c := range it.digest.Chunks[:min(1, len(it.digest.Chunks))] {
				first = append(first, c.SHA256)
			}
		}
	}
	if len(open) == 0 {
		return nil
	}
	missing, err := e.askMissing(contract.WithUpload(ctx, true), first)
	if err != nil {
		for _, it := range open {
			it.unstable = true
		}
		return err
	}
	slices.SortFunc(open, func(a, b *localItem) int { return cmp.Compare(a.path, b.path) })
	free, known := e.roomBig()
	for _, it := range open {
		cost := int64(0)
		if len(it.digest.Chunks) > 0 {
			cost = carriedCost(it.st.Size)
		}
		if known && cost > free && cost > 0 && !slices.Contains(missing, it.digest.Chunks[0].SHA256) {
			// A part of it is there, or all: it was renamed, copied, or cut on its way up.
			if cost, err = e.lacks(ctx, it.digest.Chunks); err != nil {
				it.unstable = true
				continue
			}
		}
		w := roomWord{st: it.st, digest: *it.digest, big: known && cost > max(free, 0), at: e.clock().Now()}
		e.setWord(it.path, &w)
		if !w.big {
			free -= cost
			continue
		}
		delete(out.items, it.path)
		out.big[it.path] = it
		e.holdHalf(it.path, out)
	}
	return err
}

// lacks is what the router would count for those of chunks that it does not have.
func (e *engine) lacks(ctx context.Context, chunks []contract.Chunk) (cost int64, err error) {
	hashes := make([]string, len(chunks))
	for i, c := range chunks {
		hashes[i] = c.SHA256
	}
	missing, err := e.askMissing(contract.WithUpload(ctx, true), hashes)
	for _, c := range chunks {
		if i := slices.Index(missing, c.SHA256); i >= 0 {
			cost += c.Size + contract.BlobOverheadBytes
			missing = slices.Delete(missing, i, i+1)
		}
	}
	return cost, err
}

// withoutBig takes the big files out of changes that the router has no room for after all (err): the next scan makes them the data
// layer's, and what is left goes on without them.
func (e *engine) withoutBig(changes []change, err error) []change {
	if !e.handing || !contract.IsRouterFull(err) {
		return changes
	}
	gone := map[string]bool{}
	rest := slices.DeleteFunc(slices.Clone(changes), func(c change) bool {
		w, asked := e.words[c.path]
		if c.op != contract.OpPut || c.kind != contract.EntryFile || !asked && !e.homes[c.path] {
			return false
		}
		if asked {
			w.big, w.at = true, e.clock().Now()
			e.setWord(c.path, &w)
		}
		e.noBack(c.path)
		e.markDirty(c.path)
		gone[c.path] = true
		return true
	})
	return slices.DeleteFunc(rest, func(c change) bool {
		db, part := contract.DatabasePart(c.path)
		return part && gone[db]
	})
}

// slim leaves the big files out of a project that has no room with them: its code does not wait for a film (state.md §2.5).
func (e *engine) slim(u *firstUnit) bool {
	rest := e.withoutBig(u.changes, routerFull())
	if len(rest) == len(u.changes) {
		return false
	}
	for _, c := range u.changes {
		if db, _ := contract.DatabasePart(c.path); c.op == contract.OpPut && (e.words[c.path].big || e.words[db].big) {
			delete(e.firsts, waitKey{path: c.path})
		}
	}
	if n := e.firstUnits()[u.key]; n != nil {
		u.changes, u.cost, u.bytes = n.changes, n.cost, n.bytes
	} else {
		u.changes, u.cost, u.bytes = nil, map[string]int64{}, 0
	}
	return true
}

// The way back.

// homeWake is when the room is asked again for the files that wait for it; zero when none does.
func (e *engine) homeWake() time.Time {
	switch {
	case !e.handing || !e.wasOn || len(e.homes) > 0 || len(e.couldGo) == 0 && !e.anyRoomless():
		return time.Time{}
	case e.homeAt.IsZero() || e.homeBudget != e.settings().StorageBudgetBytes:
		return e.clock().Now()
	}
	return e.homeAt
}

func (e *engine) anyRoomless() bool {
	for _, w := range e.words {
		if w.big {
			return true
		}
	}
	return false
}

// bringHome makes one big file an ordinary one again when the router has room for it by now: from there every computer gets it.
func (e *engine) bringHome(ctx context.Context) {
	at, now := e.homeWake(), e.clock().Now()
	if at.IsZero() || now.Before(at) {
		return
	}
	e.homeAt, e.homeBudget = now.Add(roomRetry+e.s.spread), e.settings().StorageBudgetBytes
	if _, err := e.askMissing(contract.WithUpload(ctx, true), []string{contract.SHA256Hex(nil)}); err != nil {
		e.log.Debug("nobody says whether there is room for big files", "err", err)
		return
	}
	for p, w := range e.words { // the router has not heard of these: the scan asks again
		if w.big {
			w.at = time.Time{}
			e.setWord(p, &w)
			e.markDirty(p)
		}
	}
	free, known := e.roomBig()
	best := ""
	for p, size := range e.couldGo {
		if _, has := e.hasBig(p); known && has && carriedCost(size) <= free && (best == "" || size < e.couldGo[best] || size == e.couldGo[best] && p < best) {
			best = p
		}
	}
	if best != "" {
		e.homes[best], e.asked[best] = true, true
	}
}

// Leaves is contract.SyncerData.
func (s *Syncer) Leaves(ns, p string, size int64) bool {
	e := s.engine(ns)
	if e == nil {
		return false
	}
	e.recMu.RLock()
	defer e.recMu.RUnlock()
	w, ok := e.words[p]
	return ok && w.big && w.st.Size == size
}
