package sync

import (
	"cmp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Folders that were renamed or moved on this disk (state.md §4.1, D-382). The router hears a rename as deletes and
// puts; the mkdir of the new folder names the place the folder had, and the projects in it keep their ids by that.

// origin is a place that a folder left: its path, and the version of the folder's entry there as this device knew it.
type origin struct {
	path    string
	version int64
}

// formerRecord is what was seen at a path until its record was dropped or something else was there, and the number of
// full scans begun by then, 0 when this process did not see it.
type formerRecord struct {
	*record
	scan int
}

// keepFormer keeps what was seen at p: a folder that moved can be found after its old place was seen empty or taken.
func (e *engine) keepFormer(p string, r *record) {
	if r.observed() {
		e.former[p], e.dirtyFormer[p] = formerRecord{r, e.scans}, true
	}
}

// dropFormer forgets what was kept before the full scan ahead of the last one began: a folder that moved was found by
// now, unless it is in a folder that no scan looks into (lostRoots).
func (e *engine) dropFormer() {
	for p, f := range e.former {
		if f.scan < e.scans-1 && len(e.meta.Losses) == 0 {
			e.forgetFormer(p)
		}
	}
}

// forgetFormer forgets what was kept for p.
func (e *engine) forgetFormer(p string) {
	delete(e.former, p)
	e.dirtyFormer[p] = true
}

// later orders two records by when their folder was seen at its path.
func later(a, b *record) int {
	return cmp.Or(cmp.Compare(a.since, b.since), cmp.Compare(a.Version, b.Version))
}

// findMoved sets out.moved: for each folder that is not where this device knew it last, that place. A folder is known
// again by its inode and by a file in it, or in a folder that moved with it, that is still the file seen in it before.
// The inode alone does not say it: Linux file systems give a deleted folder's inode to the next one. Nothing inside a
// .git counts: clones on one disk can share its objects. Nor does a folder of a volume mounted in the space, which has
// numbers of its own. Only the outermost folder of a move is named, and one that stayed while the folder around it
// became another, with its own path. out.left are the places that another folder has now (replaced). out.unclear are the
// folders of which this scan may have missed one end of a move: those seen at two places, those listed and gone or
// another one a moment later (went), and one that is gone from its place and was seen at no other, when a repository was
// in that place or is there now.
func (e *engine) findMoved(out *scanOut) {
	var root localStat
	if e.fs != nil {
		root, _ = e.fs.lstat("")
	}
	at, taken := map[uint64]string{}, map[string]bool{} // each folder by its inode, and the places of another one
	for p, it := range out.items {
		r := e.recs[p]
		if it.st.Kind != kindDir || it.st.Dev != root.Dev || inGit(p) || r != nil && !r.observed() {
			continue
		}
		if q := at[it.st.Ino]; q != "" {
			out.unclear[p], out.unclear[q] = true, true
		}
		at[it.st.Ino], taken[p] = p, r != nil && anotherDir(r.Local, it.st)
	}

	type place struct {
		path string
		rec  *record
	}
	was := map[string][]place{} // the other places at which this device knew a folder
	git := map[string]bool{}    // every .git here or known to this device, and the folders around it
	noteGit := func(p string) {
		if len(out.gone) > 0 && baseOf(p) == ".git" {
			for ; p != "" && !git[p]; p = parentOf(p) {
				git[p] = true
			}
		}
	}
	// heir: the folder at q was taken for the one before it, which is somewhere else, so the entry there is not its own.
	heir := func(q string) bool {
		r, f := e.recs[q], e.former[q].record
		return r != nil && f != nil && r.Version == f.Version && f.Local.Kind == kindDir && at[f.Local.Ino] != "" && at[f.Local.Ino] != q
	}
	missing := func(d string) {
		f := e.recs[d]
		if f.observed() && !f.sought && at[f.Local.Ino] == "" && (out.items[d] != nil || out.covers(d)) && e.seenAt(out, d).Ino != f.Local.Ino {
			out.unclear[d] = true
		}
	}
	for q, r := range e.recs {
		if e.keptPath(q) {
			continue
		}
		if p := at[r.Local.Ino]; p != "" && p != q && r.Local.Kind == kindDir {
			if st := e.seenAt(out, q); st.Ino != r.Local.Ino {
				if r.remote() && !heir(q) {
					was[p] = append(was[p], place{q, r})
				}
			} else if st.Dev == root.Dev {
				out.unclear[p], out.unclear[q] = true, true
			}
		}
		if d, ok := strings.CutSuffix(q, "/.git"); ok && r.observed() {
			missing(d)
		}
		noteGit(q)
	}
	for p := range out.items {
		if d, ok := strings.CutSuffix(p, "/.git"); ok {
			missing(d)
		}
		if e.replaced(out, p, at) {
			out.left[p] = true
		}
		noteGit(p)
	}
	for q, f := range e.former { // p too: it can be back where it was before
		if e.keptPath(q) {
			continue
		}
		if p := at[f.Local.Ino]; p != "" && f.Local.Kind == kindDir && f.remote() {
			was[p] = append(was[p], place{q, f.record})
		}
		noteGit(q)
	}
	for p := range out.gone {
		// One in a repository, that never held a .git, moves no project: git, a build and a test make and remove those
		// all day, and each would cost a look at the whole tree.
		p = e.went(out, p)
		open := func(q string) bool { return git[q] || !e.inRepository(out, q) }
		if !inGit(p) && (open(p) || slices.ContainsFunc(was[p], func(q place) bool { return open(q.path) })) {
			out.unclear[p] = true
		}
	}
	if len(was) == 0 {
		return
	}
	for p, places := range was {
		if r := e.recs[p]; r != nil && !taken[p] {
			places = append(places, place{p, r})
		}
		slices.SortFunc(places, func(a, b place) int { return later(b.rec, a.rec) })
		if was[p] = places; places[0].path == p && !taken[parentOf(p)] {
			delete(was, p) // it is where it was known last
		}
	}

	moved := map[string]place{}
	// name takes the last place of p once sure of one of them: it was the same folder at every place after that one.
	name := func(p string, sure func(q string) bool) bool {
		places := was[p]
		i := slices.IndexFunc(places, func(q place) bool { return sure(q.path) })
		if i < 0 || moved[p].rec != nil {
			return false
		}
		if later(places[0].rec, places[i].rec) > 0 {
			i = 0
		}
		moved[p] = places[i]
		return true
	}
	for f, it := range out.items {
		p := parentOf(f)
		if it.st.Kind != kindFile || len(was[p]) == 0 {
			continue
		}
		ok := name(p, func(q string) bool { return e.sameFileAt(it.st, q, baseOf(f)) })
		for ok && baseOf(p) == baseOf(moved[p].path) { // the folders above that moved with it: no file may lie in them
			q := parentOf(moved[p].path)
			p = parentOf(p)
			ok = name(p, func(o string) bool { return o == q })
		}
	}
	// What stayed, or was made here in the folder that took the place, does not go along. Of what stayed, a file says so
	// here, too: a clone in the place of a deleted folder can get the inodes of the folders that were in that one.
	stayed := map[string]bool{}
	for p, it := range out.items {
		r, up := e.recs[p], parentOf(p)
		if (taken[up] || out.left[up]) && moved[p].rec == nil && it.st.Kind == kindDir && !inGit(p) && r.observed() && !taken[p] && !heir(p) {
			if stayed[p] = true; e.fs != nil && e.fs.madeDir(it.st) {
				moved[p] = place{p, r}
			}
		}
	}
	for f, it := range out.items {
		if len(stayed) == 0 {
			break
		}
		d := parentOf(f)
		if it.st.Kind != kindFile || inGit(d) {
			continue
		}
		p := d
		for p != "" && !stayed[p] && !taken[p] {
			p = parentOf(p)
		}
		if stayed[p] && moved[p].rec == nil && e.sameFileAt(it.st, d, baseOf(f)) {
			moved[p] = place{p, e.recs[p]}
		}
	}
	for p, q := range moved {
		up := parentOf(p)
		in := func(d string) bool { return joinPath(d, baseOf(p)) == q.path }
		// It moved with the folder around it, now or while that one was at an earlier place.
		along := in(moved[up].path)
		for i := 1; i < len(was[up]); i++ {
			along = along || in(was[up][i].path) && later(q.rec, was[up][i-1].rec) < 0
		}
		if baseOf(p) != ".git" && (moved[up].rec == nil || !along) {
			out.moved[p], out.ends[p], out.ends[q.path] = origin{q.path, q.rec.Version}, true, true
		}
	}
}

// replaced reports whether the folder at q has the entry of another one that was there before, so that the router has to
// hear of it (state.md §4.1): the first one is somewhere else now, or nowhere in the space, or a repository is here. at:
// each folder of the scan by its inode. In a repository, a folder that takes the place of a deleted one says nothing: a
// build does that all day. Nor does one that this process made for what other devices wrote in it after it was gone here.
func (e *engine) replaced(out *scanOut, q string, at map[uint64]string) bool {
	it, before := out.items[q], e.recs[q]
	if it.st.Kind != kindDir || !before.observed() || e.away(q, before.Local) { // a drive came or went: neither is another one
		return false
	}
	if f := e.former[q].record; before.Local.Ino == it.st.Ino && f != nil && f.Version == before.Version && !e.away(q, f.Local) {
		before = f // the one here was taken for that one
	}
	switch {
	case !anotherDir(before.Local, it.st) || before.Local.Kind != kindDir || inGit(q):
		return false
	case out.items[joinPath(q, ".git")] != nil:
		return true
	case e.fs != nil && e.fs.madeDir(it.st):
		return false
	case baseOf(q) == ".git":
		return e.lostObjects(out, q)
	}
	return at[before.Local.Ino] != "" || out.full && !e.inRepository(out, q)
}

// lostObjects reports whether objects of .git directory g are gone with the folder that they were in: a clone is there now, and no
// copy of the one before. By the new version of its entry the other devices know that too (D-1073).
func (e *engine) lostObjects(out *scanOut, g string) bool {
	for p, r := range e.recs {
		if isUnder(p, g) && gitObject(p) && r.observed() && out.items[p] == nil && out.big[p] == nil && out.covers(p) {
			return true
		}
	}
	return false
}

// went is the folder that p, listed and gone or another one a moment later, went with: the outermost one around it that
// is not at its place any more, or p itself.
func (e *engine) went(out *scanOut, p string) string {
	outer := p
	for d := parentOf(p); d != ""; d = parentOf(d) {
		var seen localStat
		if it := out.items[d]; it != nil {
			seen = it.st
		} else if r := e.recs[d]; r.observed() {
			seen = r.Local
		}
		if st, _ := e.lstatPath(d); seen.Kind == kindDir && st.Ino != seen.Ino {
			outer = d
		}
	}
	return outer
}

// inRepository reports whether a repository is around p.
func (e *engine) inRepository(out *scanOut, p string) bool {
	for p != "" {
		p = parentOf(p)
		if git := joinPath(p, ".git"); e.recs[git] != nil || out.items[git] != nil {
			return true
		}
	}
	return false
}

// seenAt is what is at q: as the scan saw it, or as it is now when the scan did not look there.
func (e *engine) seenAt(out *scanOut, q string) localStat {
	if it := out.items[q]; it != nil {
		return it.st
	}
	if out.covers(q) {
		return localStat{}
	}
	st, _ := e.lstatPath(q)
	return st
}

// sameFileAt reports whether st is the file that was seen in the folder d under this name: it has a record, or that
// folder is marked with it.
func (e *engine) sameFileAt(st localStat, d, name string) bool {
	p := joinPath(d, name)
	for _, r := range []*record{e.recs[p], e.former[p].record} {
		if r != nil && st.sameFile(r.Local) {
			return true
		}
	}
	for _, r := range []*record{e.recs[d], e.former[d].record} {
		if r != nil && r.Mark != nil && r.Mark.Name == name && st.sameFile(r.Mark.Local) {
			return true
		}
	}
	return false
}

// markFolders gives each folder that is sent one of the files right in it, for its record: the one whose last change is
// the oldest. An upload of many commits sends the folders ahead of the files, and one that moves on before a file of its
// own went out is known again by this one (findMoved).
func markFolders(out *scanOut, changes []change) {
	sent := map[string]*change{}
	for i := range changes {
		if c := &changes[i]; c.op == contract.OpMkdir && !inGit(c.path) {
			sent[c.path] = c
		}
	}
	if len(sent) == 0 {
		return
	}
	for p, it := range out.items {
		c := sent[parentOf(p)]
		if c == nil || it.st.Kind != kindFile {
			continue
		}
		if m := c.mark; m == nil || cmp.Or(cmp.Compare(it.st.MtimeNs, m.Local.MtimeNs), strings.Compare(baseOf(p), m.Name)) < 0 {
			c.mark = &folderMark{baseOf(p), it.st}
		}
	}
}

// oneLeft reports whether a repository that the last look did not find (torn) was in a folder that moved. It can have gone
// somewhere else: named without it, the folder would take its project along. Another folder holds no move back, since a
// program can make and remove those all day.
func (e *engine) oneLeft(out *scanOut) bool {
	for p, from := range out.moved {
		for _, was := range out.torn {
			if isUnder(was, p) {
				was = from.path + was[len(p):] // where this device knew it
			}
			if was != from.path && isUnder(was, from.path) && e.recs[joinPath(was, ".git")] != nil {
				return true
			}
		}
	}
	return false
}

// projectMoved reports whether a project can be concerned by the folders that moved: one of them holds a .git, or no
// repository is around one of its two places. A folder inside of a repository without one is a part of it, and Claude
// renames those all day.
func (e *engine) projectMoved(out *scanOut) bool {
	for p, from := range out.moved {
		if !e.inRepository(out, p) || !e.inRepository(out, from.path) {
			return true
		}
	}
	for p := range out.items {
		if len(out.moved) > 0 && baseOf(p) == ".git" && out.inMoved(p) {
			return true
		}
	}
	return false
}

// inMoved reports whether p is in a folder that moved.
func (o *scanOut) inMoved(p string) bool {
	for d := parentOf(p); d != ""; d = parentOf(d) {
		if o.moved[d].path != "" {
			return true
		}
	}
	return false
}

// nameMoved puts movedFrom on the folders that moved, and gives the changes of a move their turn. The router reads each
// movedFrom against the places before its commit, so these folders go first and together, with the new ones above them,
// and right after them the .git of each repository in them, by which the router sees what is at the new place. The
// deletes at the old places go last: with the puts before them, the router's guard takes them for the moves they are, in
// however many commits (state.md §9). A folder without git that is at an old place now comes after them: before them the
// router would find the .git there that is about to go. But a delete that frees a name goes ahead of what gets that
// name: the router has no two entries whose names differ only in case.
func (e *engine) nameMoved(out *scanOut, changes []change) {
	if len(out.moved) == 0 {
		return
	}
	key := func(p string) string { return p }
	if e.s.id.caseInsensitive(e.ns) {
		key = fold
	}
	first, gits, made := map[string]string{}, map[string]string{}, map[string]string{} // by the name as the router compares it
	for p := range out.moved {
		for ; p != ""; p = parentOf(p) {
			first[key(p)] = p
		}
	}
	for _, c := range changes {
		if c.op == contract.OpDelete {
			continue
		}
		made[key(c.path)] = c.path
		if baseOf(c.path) == ".git" && out.inMoved(c.path) {
			for p := c.path; first[key(p)] == ""; p = parentOf(p) {
				gits[key(p)] = p
			}
		}
	}
	seen := e.feedPos
	for i := range changes {
		c := &changes[i]
		if c.op != contract.OpDelete {
			if c.movedFrom = out.moved[c.path]; c.movedFrom.path != "" {
				c.seen = &seen
			}
			switch {
			case first[key(c.path)] != "":
				c.turn = turnFirst
			case gits[key(c.path)] != "":
				c.turn = turnGit
			case out.left[c.path] && baseOf(c.path) != ".git" && out.items[joinPath(c.path, ".git")] == nil:
				c.turn = turnLast
			}
			continue
		}
		for d := c.path; d != ""; d = parentOf(d) {
			if p := cmp.Or(first[key(d)], gits[key(d)]); p != "" && (p != d || d == c.path) {
				c.turn = turnFirst
				break
			}
			if p := made[key(d)]; p != "" && p != d {
				c.turn = 0
				break
			}
			if out.ends[d] {
				c.turn = turnLast
			}
		}
	}
}
