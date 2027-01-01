package sync

import (
	"cmp"
	"context"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a server never deletes.

// keptHere is what the engine knows of what went from the projects here. Its goroutine owns all but places.
type keptHere struct {
	// gone is what the last look found nowhere, with the number of looks one after another that did not, 2 at most (goneFirst).
	gone map[string]int
	// again: the round looks for the second time.
	again bool
	// from names the folder of a project that something was before it stayed out, by the path in its warning (cameFrom).
	from map[string]string
	// notes say of each folder with git's notes of a worktree what a delete in it is (readNotes).
	notes map[string]fate
	// heads are the commits where the worktrees that are elsewhere stand without a branch, by their repository (readNotes).
	heads map[string][]string
	// places are the folders with a mark (record.Out), as useSet.key has them.
	places atomic.Pointer[map[string]bool]
}

// Waits is the data layer's question (contract.SyncerData).
func (s *Syncer) Waits(ns, p string) bool {
	e := s.engine(ns)
	if e == nil {
		return false
	}
	u, places := e.mine(), e.places.Load()
	return u != nil && places != nil && atOrBelow(*places, u.key(p))
}

// diskID tells a file or folder on this disk from all others while it is there. The number of the disk is not part of it: some file
// systems have another one after a restart of the computer, and then all that waits would be deleted at once.
type diskID struct {
	ino     uint64
	kind    fileKind
	mounted bool
}

func (r *record) id() diskID { return diskID{r.Local.Ino, r.Local.Kind, r.Local.Mounted} }

func (e *engine) idAt(p string, ino uint64, kind fileKind) diskID {
	return diskID{ino, kind, underAny(p, e.mounts)}
}

// diskSet is something of this disk, mostly what it has and the space does not get: by its path, and by what tells it from all else.
type diskSet struct {
	at  map[string]localStat
	ids map[diskID]string
}

func newDiskSet() *diskSet { return &diskSet{map[string]localStat{}, map[diskID]string{}} }

func (o *diskSet) add(e *engine, p string, st localStat) {
	id := e.idAt(p, st.Ino, st.Kind)
	if o.at[p] = st; o.ids[id] == "" {
		o.ids[id] = p
	}
}

func (o *diskSet) addTree(e *engine, s *stray) { s.each(func(s *stray) { o.add(e, s.path, s.st) }) }

// staysOutNow is all that stays out.
func (e *engine) staysOutNow() *diskSet {
	o := newDiskSet()
	for _, p := range slices.Sorted(maps.Keys(e.apart)) {
		o.addTree(e, e.apart[p].what)
	}
	return o
}

// onListNow is all that the look found in the projects here.
func (e *engine) onListNow(out *scanOut) *diskSet {
	o := newDiskSet()
	for _, items := range []map[string]*localItem{out.items, out.big} {
		for p, it := range items {
			o.add(e, p, it.st)
		}
	}
	return o
}

// find is where in o the thing lies that r is the record of at p, and its number there; "" when it is not in o. A program may have
// written it anew since it went there, so the mark (record.Out) counts as much as the number that it had. That number alone is no proof
// on Linux, where the disk gives the one of a deleted file to the next new one (madeSince).
func (o *diskSet) find(e *engine, p string, r *record) (at string, ino uint64) {
	if m := r.Out; m != nil {
		if at = o.ids[e.idAt(m.Path, m.Ino, r.Local.Kind)]; at != "" && !isUnder(at, p) {
			return at, m.Ino
		}
		if st, in := o.at[m.Path]; in && st.Kind == r.Local.Kind && !isUnder(m.Path, p) {
			return m.Path, st.Ino
		}
	}
	if at = o.ids[r.id()]; isUnder(at, p) || at != "" && e.madeSince(at, o.at[at], r.Local) {
		at = ""
	}
	return at, r.Local.Ino
}

// madeSince reports whether st at p, which has the number of the recorded entry was, was made after that one was last seen: that one is
// gone, and the disk gave its number to another one. A disk that does not say when something was made leaves it open.
func (e *engine) madeSince(p string, st, was localStat) bool {
	return was.CtimeNs != 0 && !st.sameFile(was) && e.fs.madeAt(e.localPath(p)) > was.CtimeNs
}

// offPlace lists what is not at its path any more, as far as the look can tell: nothing is there, or something else. It leaves out what
// is in a .git: git makes and takes away files there all day, and clones on one disk share them.
func (e *engine) offPlace(out *scanOut) (list []string) {
	for p, r := range e.recs {
		if !r.observed() {
			continue
		}
		ino := r.Local.Ino
		if r.Out != nil {
			ino = r.Out.Ino // a pull can have made the folder again
		}
		it := cmp.Or(out.items[p], out.big[p])
		if it == nil && !out.covers(p) || it != nil && it.st.Kind == r.Local.Kind && (it.st.Kind != kindDir || it.st.Ino == ino) {
			continue
		}
		if _, inner, _ := gitDirOf(p); inner == "" && !out.unseen[p] && !out.excludedAt(p) && !e.away(p, r.Local) {
			list = append(list, p)
		}
	}
	return list
}

// goneFirst looks for what is gone since the last look. A program may have moved it to a place that this look had passed before, or was
// not asked for: only a look that begins later tells that from a delete. So what one look finds nowhere waits, and what the next one
// does not find either is deleted. That one comes at once (again), and what is new in it waits for the next round.
func (e *engine) goneFirst(out *scanOut) (again bool) {
	gone, news, blind := map[string]int{}, false, e.rulesAwaited()
	for p, n := range e.gone {
		if !out.covers(p) {
			gone[p] = n
		}
	}
	off := e.offPlace(out)
	stay, here := newDiskSet(), newDiskSet()
	if len(off) > 0 {
		for q, a := range e.apart {
			if !out.covers(q) {
				stay.addTree(e, a.what)
			}
		}
		for _, s := range out.strays {
			stay.addTree(e, s)
		}
		here = e.onListNow(out)
	}
	for _, p := range off {
		r := e.recs[p]
		was, _ := stay.find(e, p, r)
		if now, _ := here.find(e, p, r); was != "" || now != "" {
			continue // it moved
		}
		if gone[p] = 0; !blind { // else what the rules leave out is in no look
			gone[p] = min(e.gone[p]+1, 2)
		}
		news = news || gone[p] == 1
	}
	e.gone, e.again = gone, news && !e.again
	if news && !e.again {
		e.rescanAt = minTime(e.rescanAt, e.clock().Now().Add(e.s.opts.FileSyncDebounce))
	}
	return e.again
}

// cameOut reports whether a program took c out of a project here: its delete would go, and this is the only one.
func (e *engine) cameOut(c *stray) bool {
	o := newDiskSet()
	o.addTree(e, c)
	for p, r := range e.recs {
		if r.observed() {
			if at, _ := o.find(e, p, r); at != "" {
				return true
			}
		}
	}
	return false
}

// heldHere is what a look leaves as it is in the space: a program took it, or something in it, out of a project here, and the only copy
// of these files would be the one that stays on this disk.
type heldHere struct {
	u      *useSet
	out    *diskSet        // what stays out, and what stands in a place that waits
	off    []string        // what is not at its path
	held   map[string]bool // what waits, with all that is in it
	around map[string]bool // the folders above
	places map[string]bool // the paths where something else may stand by now, which waits as well (useSet.key)
	fetch  map[string]bool // what is fetched again, with all that is in it
}

func (h *heldHere) hold(p string) {
	h.held[p] = true
	for d := parentOf(p); d != "" && !h.around[d]; d = parentOf(d) {
		h.around[d] = true
	}
}

// waits reports whether p may not be deleted now.
func (h *heldHere) waits(p string) bool { return h != nil && (h.around[p] || atOrBelow(h.held, p)) }

// inPlace reports whether p is where a program made something in the place of what waits.
func (h *heldHere) inPlace(p string) bool {
	return h != nil && len(h.places) > 0 && atOrBelow(h.places, h.u.key(p))
}

func atOrBelow(paths map[string]bool, p string) bool {
	for ; len(paths) > 0 && p != ""; p = parentOf(p) {
		if paths[p] {
			return true
		}
	}
	return false
}

// holdFound holds what is not at its path and lies in what stays out.
func (h *heldHere) holdFound(e *engine) {
	for _, p := range h.off {
		if at, _ := h.out.find(e, p, e.recs[p]); at != "" {
			h.hold(p)
		}
	}
}

// whatWaits works out what a look has to leave alone, and keeps the marks of it (record.Out): so a delete goes on waiting when a program
// writes anew what it took, and after a restart. nil on a device that has the whole linked folder.
//
// What is certain gets a mark: a file with the size, time and number of the recorded one, or a folder with its number and such a file
// in it. The number alone can be that of something deleted, which the disk gave to another one: where the disk does not say when that was
// made (madeSince), the delete waits as long as the number is there. While a folder has a mark, all that a program makes in its place waits: it would replace the files of the owner.
func (e *engine) whatWaits(out *scanOut) *heldHere {
	u := e.mine()
	if u == nil {
		return nil
	}
	h := &heldHere{u: u, out: newDiskSet(), off: e.offPlace(out), held: map[string]bool{}, around: map[string]bool{}, places: map[string]bool{}, fetch: map[string]bool{}}
	list := slices.Clone(h.off)
	for p, r := range e.recs {
		if r.observed() && (r.Out != nil || out.linkAt(p)) {
			list = append(list, p)
		}
	}
	if len(list) > 0 {
		h.out = e.staysOutNow()
	}
	slices.Sort(list) // a folder comes before what is in it
	list = slices.Compact(list)
	for p, n := range e.gone {
		if n < 2 {
			h.hold(p)
			h.places[u.key(p)] = true
		}
	}
	marks, onList := map[string]*outPlace{}, map[string]bool(nil)
	joined := func(p string) bool {
		if onList == nil {
			onList = e.sureIn(e.onListNow(out))
		}
		return onList[p]
	}
	for n := -1; n < len(h.out.at) && len(list) > 0; { // what moved into a place that waits is not sent either, so its delete waits too
		n = len(h.out.at)
		var sure map[string]bool
		for _, p := range list {
			certain := func() bool {
				for d := parentOf(p); d != ""; d = parentOf(d) {
					if marks[d] != nil {
						return false // that one says it for all in it
					}
				}
				if sure == nil {
					sure = e.sureIn(h.out)
				}
				return sure[p]
			}
			if marks[p] = e.markOf(out, h, p, certain, joined); marks[p] != nil {
				h.places[u.key(p)] = true
			}
		}
		for _, items := range []map[string]*localItem{out.items, out.big} {
			for p, it := range items {
				if h.inPlace(p) {
					h.out.add(e, p, it.st)
				}
			}
		}
	}
	from, places := map[string]string{}, map[string]bool{}
	for _, p := range list {
		m, r := marks[p], e.recs[p]
		if m != nil {
			h.hold(p)
			if r.Local.Kind == kindDir {
				places[u.key(p)] = true
				for q := m.Path; q != ""; q = parentOf(q) {
					if e.apart[q] != nil {
						from[q] = cmp.Or(from[q], p)
					}
				}
			}
		} else if r.Out != nil && r.Out.Path == p && slices.Contains(h.off, p) {
			h.fetch[p] = true // the link that stood there is gone (leaveLink), and nobody knows what of the folder is
		}
		if !out.peek && ((m == nil) != (r.Out == nil) || m != nil && *m != *r.Out) {
			r := *r
			r.Out = m
			e.recMu.Lock()
			e.recs[p] = &r
			e.recMu.Unlock()
			e.dirtyRecs[p] = true
		}
	}
	h.holdFound(e)
	if !out.peek {
		e.places.Store(&places)
		if !maps.Equal(from, e.from) {
			e.from = from
			e.warnApart()
		}
	}
	return h
}

// markOf is the mark that p gets in this look, nil for none. That of a file ends with any file at its path, which is an edit; that of a
// folder when the folder is back, and not with another one in its place. Else it ends when the thing joined the list, or when a look
// finds it nowhere and what lay around it stays out no more. certain is asked for a new one.
func (e *engine) markOf(out *scanOut, h *heldHere, p string, certain func() bool, joined func(p string) bool) *outPlace {
	r, it := e.recs[p], cmp.Or(out.items[p], out.big[p])
	m := r.Out
	if !r.remote() || it != nil && it.st.Kind == r.Local.Kind && m != nil && (it.st.Kind != kindDir || it.st.Ino == m.Ino) {
		return nil
	}
	at, ino := h.out.find(e, p, r)
	switch {
	case m != nil && (at == "" || ino != m.Ino) && joined(p):
		return nil
	case at != "" && (m != nil || certain()):
		return &outPlace{at, ino}
	case out.linkAt(p):
		return &outPlace{p, r.Local.Ino}
	case m == nil:
		return nil
	}
	n, lost := e.gone[p]
	unseen := !out.covers(p) || !out.covers(m.Path) || e.away(p, r.Local) || e.away(m.Path, r.Local)
	if lost && n < 2 || out.peek || e.rulesAwaited() || unseen || e.staysOut(m.Path) || m.Path != p && h.inPlace(m.Path) {
		return m // nobody can tell yet, or only the file is gone from there
	}
	return nil
}

// sureIn are the files that o has as they are recorded, and the folders that o has with such a file in them, each at another path. That
// can be in a new folder in the old place.
func (e *engine) sureIn(o *diskSet) map[string]bool {
	sure := map[string]bool{}
	for p, r := range e.recs {
		f := o.ids[r.id()]
		if f == "" || f == p || r.Local.Kind == kindDir || !o.at[f].sameFile(r.Local) {
			continue
		}
		sure[p] = true
		for d := parentOf(p); d != "" && !sure[d] && e.recs[d].observed(); d = parentOf(d) {
			if at := o.ids[e.recs[d].id()]; at != "" && at != d && isUnder(f, at) {
				sure[d] = true
			}
		}
	}
	return sure
}

// cameFrom is the folder of a project here that q, which stays out, was made from; "" when nobody can say.
func (e *engine) cameFrom(q string) string { return e.from[q] }

// wentApart tells which paths wait for something that stays out here now: a program took it, or something in it, from there.
func (e *engine) wentApart() (waits func(p string) bool) {
	h := &heldHere{out: e.staysOutNow(), held: map[string]bool{}, around: map[string]bool{}}
	for p, r := range e.recs {
		if _, inner, _ := gitDirOf(p); r.observed() && inner == "" {
			if at, _ := h.out.find(e, p, r); at != "" || r.Out != nil {
				h.hold(p)
			}
		}
	}
	return h.waits
}

// fetchHeld has the projects of in whole again although a program took something out of them: what waits there comes from the router, and
// what stays out stays as it is. Where the program made a repository of its own in such a place, the error says so: one folder cannot
// hold two.
func (e *engine) fetchHeld(in *useSet) error {
	waits, again := e.wentApart(), []string{}
	for p, r := range e.recs {
		if !r.observed() || !in.covers(p) || !waits(p) {
			continue
		}
		st, err := e.lstatPath(p)
		if err == nil && (r.Out != nil || st.Kind != r.Local.Kind || st.Ino != r.Local.Ino) && !(st.Kind == kindSymlink && r.Kind == contract.EntryDir) {
			again = append(again, p) // it is not there, and no link leads to it
		}
	}
	sort.Strings(again)
	for _, p := range again {
		if r := e.recs[p]; r.Kind == contract.EntryDir && e.ownRepo(p) {
			return contract.NewError(contract.CodeAlreadyExists, e.staysText(p, staysTaken, "")).WithDetails(map[string]any{"path": p, "reason": staysTaken})
		}
	}
	for _, p := range again {
		e.fetchAgain(p)
	}
	return nil
}

// ownRepo reports whether folder p, a project or its .git, has a repository that no pull wrote.
func (e *engine) ownRepo(p string) bool {
	if baseOf(p) != ".git" {
		p = joinPath(p, ".git")
	}
	return slices.ContainsFunc([]string{p, joinPath(p, "HEAD")}, func(q string) bool { // a worktree has a file
		st, err := e.lstatPath(q)
		return err == nil && st.Kind == kindFile && !(e.recs[q].observed() && e.recs[q].Local.Ino == st.Ino)
	})
}

// leaveLink reports whether a symlink stands in the place of a project here, or of a folder above one: a program moved that, to a
// bigger disk perhaps. The link is not sent, and nothing behind it was deleted.
func (e *engine) leaveLink(it *localItem, out *scanOut) bool {
	u, r := e.mine(), e.recs[it.path]
	if u == nil || it.st.Kind != kindSymlink || !r.observed() || r.Kind != contract.EntryDir || !u.has(it.path, true) || u.covers(parentOf(it.path)) {
		return false
	}
	e.shut[it.path], out.unseen[it.path] = true, true // as a folder that nobody may look into
	out.stays(it.path, localStat{Kind: kindDir})
	delete(e.refetch, it.path)
	e.warn(contract.WarnUnsafePath, it.path, "a symlink stands in the place of this folder; what it leads to is not synced", map[string]any{"path": it.path})
	return true
}

// linkAt reports whether the look found such a link at p.
func (o *scanOut) linkAt(p string) bool { return o.unseen[p] && o.items[p] == nil && o.covers(p) }

// fate is what becomes of a delete that a scan found.
type fate int

const (
	fateSend  fate = iota
	fateFetch      // it is fetched again
	fateWait       // it stays as it is, until a later scan
	fateDrop       // the record goes: it is no part of the projects here
)

// closeDeletes takes the deletes out that reach further than this server sees, and what was made in such a place. A folder or a
// rule file above a project has others in it that were never here. git's notes of a worktree go when its folder is not on this disk.
// And what is in something that stays out now was not deleted.
func (e *engine) closeDeletes(out *scanOut, h *heldHere, deletes, changes []change) ([]change, []change) {
	if h == nil {
		return deletes, changes
	}
	isDelete := map[string]bool{}
	for _, c := range slices.Concat(deletes, changes) {
		if c.op == contract.OpDelete {
			isDelete[c.path] = true
		}
	}
	kept := e.keptDeletes(isDelete, h)
	for n := -1; n < len(h.out.at); { // what moved into a place that waits is not sent either, so its delete waits too
		n = len(h.out.at)
		for _, c := range changes {
			if c.op != contract.OpDelete && h.inPlace(c.path) {
				h.out.add(e, c.path, c.st)
			}
		}
		if n < len(h.out.at) {
			h.holdFound(e)
			kept = e.keptDeletes(isDelete, h)
		}
	}
	for p, f := range kept {
		switch {
		case out.peek:
		case f == fateFetch:
			e.fetchAgain(p)
		case f == fateDrop:
			e.delRec(p)
		}
	}
	stays := func(c change) bool {
		if c.op == contract.OpDelete {
			return kept[c.path] != fateSend
		}
		in := h.inPlace(c.path)
		if in && c.op == contract.OpPut {
			out.stays(c.path, c.st)
		}
		return in
	}
	out.late = slices.DeleteFunc(out.late, func(it *localItem) bool { return h.inPlace(it.path) })
	return slices.DeleteFunc(deletes, stays), slices.DeleteFunc(changes, stays)
}

// keptDeletes says of the deletes that do not go what becomes of them. Their paths are places from then on.
func (e *engine) keptDeletes(isDelete map[string]bool, h *heldHere) map[string]fate {
	awaited, kept := e.rulesAwaited(), map[string]fate{}
	for p := range isDelete {
		f := e.noteFate(p)
		switch {
		case !h.u.has(p, true):
			f = fateDrop
		case !h.u.covers(p):
			if f = fateFetch; e.staysOut(p) {
				f = fateWait // a file of this server is in its place
			}
		case atOrBelow(h.fetch, p):
			f = fateFetch
		case awaited || h.waits(p):
			f = fateWait
		}
		if f != fateSend {
			kept[p] = f
		}
	}
	for _, p := range slices.Collect(maps.Keys(kept)) { // no folder goes before what is in it
		for d, f := parentOf(p), kept[p]; d != "" && f != fateDrop; d = parentOf(d) {
			if isDelete[d] && kept[d] == fateSend {
				kept[d] = f
			}
		}
	}
	for p := range kept {
		h.places[h.u.key(p)] = true
	}
	return kept
}

// rulesAwaited reports that no delete may go now: a rule file is fetched again (closeDeletes) and not here yet, so all in its folder
// counts as ignored. A file that went from there would be forgotten, and one that a program moved there, to a name that is taken,
// would not be seen.
func (e *engine) rulesAwaited() bool { return e.mine() != nil && len(e.rulesUnknown()) > 0 }

// rulesUnknown are the folders in which all counts as left out only because nobody knows a rule file of theirs yet: it waits for room on
// the disk, or it is there and cannot be read.
func (e *engine) rulesUnknown() (dirs []string) {
	for p := range e.deferred {
		if isRuleFile(p) && e.held(p) != nil {
			dirs = append(dirs, ruledBy(p))
		}
	}
	for p, l := range e.ruleLooks {
		if l.unread || string(l.was) == unknownRules && string(l.now) != unknownRules { // what it says now counts from a later look on (steady)
			if st, err := e.lstatPath(parentOf(p)); err != nil || st.Kind != kindNone { // without its folder there is none
				dirs = append(dirs, ruledBy(p))
			}
		}
	}
	return dirs
}

// worktreeNotes are the folders with git's notes of a worktree that p is, or is in, the outermost first: worktrees/<name> in a
// repository. The one of a submodule is inside its project's .git (modules/<path>), and a branch or a submodule can be called
// worktrees as well.
func worktreeNotes(p string, isRepo func(dir string) bool) (notes []string) {
	g, inner, _ := gitDirOf(p)
	for names := strings.Split(inner, "/"); len(names) > 1; names = names[1:] {
		if names[0] == "worktrees" && isRepo(g) {
			notes = append(notes, g+"/worktrees/"+names[1])
		}
		g = joinPath(g, names[0])
	}
	return notes
}

// makerCounts reports whether p is a file of git's that can stay for the device that made it (treeFate, pruned): the one that says
// where a worktree lies, or an object.
func makerCounts(p string) bool {
	i := strings.LastIndex(p, "/objects/")
	return inGit(p) && (i > 0 && gitObject(".git"+p[i:]) || baseOf(p) == "gitdir" && baseOf(parentOf(parentOf(p))) == "worktrees")
}

// hadRepo reports whether this device has, or had until this look, a repository in the folder g: a .git, or one inside another.
func (e *engine) hadRepo(g string) bool { return e.recs[joinPath(g, "HEAD")] != nil }

// noteFate is what becomes of a delete of p, as far as p is in the notes of a worktree (readNotes).
func (e *engine) noteFate(p string) fate {
	if len(e.notes) > 0 {
		for _, n := range worktreeNotes(p, e.hadRepo) {
			if f := e.notes[n]; f != fateSend {
				return f
			}
		}
	}
	return fateSend
}

// treesElsewhere reports whether the repository g has a worktree that is on another device only, or may have (readNotes). Git here sees
// nothing of it, so it takes what only that one needs for useless.
func (e *engine) treesElsewhere(g string) bool {
	for n, f := range e.notes {
		if f != fateSend && parentOf(parentOf(n)) == g {
			return true
		}
	}
	return false
}

// readNotes finds out where the worktrees of a repository lie once git here took notes or objects away in it.
func (e *engine) readNotes(ctx context.Context, out *scanOut) {
	e.notes, e.heads = nil, nil
	if e.mine() == nil {
		return
	}
	repos := map[string]bool{}
	for p, r := range e.recs {
		if !r.observed() || out.items[p] != nil || !inGit(p) || !out.covers(p) || out.excludedAt(p) {
			continue
		}
		if g, _ := e.objectOf(p); g != "" {
			repos[g] = true
		}
		for _, n := range worktreeNotes(p, e.hadRepo) {
			repos[parentOf(parentOf(n))] = true
		}
	}
	for g := range repos {
		if st, err := e.lstatPath(joinPath(g, "HEAD")); err != nil || st.Kind != kindFile {
			delete(repos, g) // the whole repository is gone
		}
	}
	for p := range e.recs {
		if at := parentOf(p); len(repos) > 0 && baseOf(at) == "worktrees" && repos[parentOf(at)] {
			if e.notes == nil {
				e.notes, e.heads = map[string]fate{}, map[string][]string{}
			}
			if e.notes[p] = e.treeFate(ctx, p); e.notes[p] == fateSend {
				continue
			}
			if head, err := e.noteText(ctx, joinPath(p, "HEAD")); err != nil || !strings.HasPrefix(head, "ref: ") {
				e.heads[parentOf(at)] = append(e.heads[parentOf(at)], head)
			}
		}
	}
}

// treeFate is what a delete in p, git's notes of a worktree, says: that worktree went from here, or it is on another device only.
func (e *engine) treeFate(ctx context.Context, p string) fate {
	named := joinPath(p, "gitdir")
	says := e.recs[named]
	switch {
	case !says.remote():
		return fateWait
	case says.maker() == e.deviceID():
		return fateSend // git here made it, inside the linked folder or not
	}
	at, err := e.noteText(ctx, named)
	if err != nil || at == "" || at == unknownRules {
		e.retryLater(p)
		return fateWait
	}
	if !filepath.IsAbs(at) {
		at = filepath.Join(e.fs.root, filepath.FromSlash(e.localPath(p)), at)
	}
	if tree := e.spacePath(filepath.Dir(at)); tree != "" && e.mine().covers(tree) {
		return fateSend
	}
	return fateFetch
}

// noteText is what the file p of git's notes says: here, or in the router where git took it away.
func (e *engine) noteText(ctx context.Context, p string) (string, error) {
	text, err := e.fs.readFile(e.localPath(p), maxRuleBytes)
	if r := e.recs[p]; err != nil && r.remote() {
		text, err = e.syncedText(ctx, p, r)
	}
	return strings.TrimSpace(string(text)), err
}

// keepUsedMoves takes back what findMoved said of a folder above a project: the router would move every project in it, also those
// that were never here. The projects of this server that went with it are named themselves.
func (e *engine) keepUsedMoves(out *scanOut) {
	u := e.mine()
	if u == nil {
		return
	}
	for p, from := range maps.Clone(out.moved) {
		if u.covers(from.path) {
			continue
		}
		delete(out.moved, p)
		delete(out.ends, p)
		delete(out.ends, from.path)
		for _, w := range u.folders {
			if !isUnder(w, from.path) {
				continue
			}
			to := p + strings.TrimPrefix(w, from.path)
			if it, r := out.items[to], e.recs[w]; it != nil && it.st.Kind == kindDir && r.observed() && r.Local.Ino == it.st.Ino {
				out.moved[to], out.ends[to], out.ends[w] = origin{w, r.Version}, true, true
			}
		}
	}
}
