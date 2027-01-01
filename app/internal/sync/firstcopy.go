package sync

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
)

// First copies (state.md §2.5): what belongs to a project that the router does not have yet goes up after everything
// else, project by project, and waits while the router has no room for it or its free day is used up. All contents of a
// project go before its first commit, so no other device gets half of it. Everything else takes the way of upload, as
// uploads that cannot wait. A new project on a server has no other copy: it cannot wait either, and still goes whole.

// firstPutBytes and firstPutCount are the most contents and changes of a first copy that go while an edit waits: what the
// storage client sends at the same time.
const (
	firstPutBytes = contract.UploadConcurrency * contract.ChunkMaxBytes
	firstPutCount = contract.UploadConcurrency * contract.BlobBatchMaxCount
)

// HoldOf says when this device tries uploads that can wait again after a refusal: the storage client's, which all parts
// that upload share, so that they do not each ask. A storage without one gets one of the caller's own.
func HoldOf(s contract.Storage) *pace.Hold {
	if h, ok := s.(interface{ Hold() *pace.Hold }); ok {
		return h.Hold()
	}
	return newHold()
}

func newHold() *pace.Hold {
	return pace.NewHold(contract.UploadHoldRetryMs*time.Millisecond, holdSpread())
}

// holdSpread is this device's own part of uploadHoldSpreadMs.
func holdSpread() time.Duration { return rand.N(contract.UploadHoldSpreadMs * time.Millisecond) }

// firstCopies is what the engine goroutine knows of them.
type firstCopies struct {
	firsts map[waitKey]waitChange
	// firstSums counts them, by project.
	firstSums map[string]firstSum
	// lone are the units that are one file, or one .git, and no project (alone.go). true: a small one.
	lone map[string]bool
	// told are the projects that the router had no room or no day for, why the reason (nil: none waits for that).
	told map[string]bool
	why  *contract.SyncWaiting
	// unwhole says since when a single file leaves each of its rounds (noteUnwhole).
	unwhole map[string]time.Time
	// balked are those that the router refused though it told of room enough for them: they are tried last.
	balked map[string]bool
	// roomSeen is the room when they were told so, budget the storageBudgetBytes at the last refusal (nil: none).
	roomSeen int64
	budget   *int64
	// denied: the router refused an upload that cannot wait, for its room (full) or its day; edits says until when the day.
	denied, full bool
	edits        *pace.Hold
	// sending is the project whose first copy goes up now, heard counts the router's answers to a check.
	sending *firstUnit
	heard   int
	// there is what the router said since thereAt of contents of first copies: whether it has them. So a copy that gave
	// way, or waits, asks for none of them again: on a bucket each one is a read that counts.
	there   map[string]bool
	thereAt time.Time
	// stayed is why a flush left a project here that it had to send (sendNow); nil when it left none.
	stayed error
}

// waitKey: a path that becomes another kind has a delete and a put.
type waitKey struct {
	path string
	gone bool
}

// waitChange is a change of a first copy, and its project.
type waitChange struct {
	change
	unit string
}

func (e *engine) wait(c change, unit string) {
	k := waitKey{c.path, c.op == contract.OpDelete}
	small, alone := e.lone[unit]
	e.unwait(k)
	e.firsts[k] = waitChange{c, unit}
	if alone {
		e.lone[unit] = small
	}
	e.countFirst(e.firsts[k], 1)
	now := e.clock().Now().UnixMilli()
	e.mu.Lock()
	defer e.mu.Unlock()
	o := e.oweAt(c.path, now)
	if !o.first {
		o.first = true
		e.owedFirsts++
	}
	_, put := e.firsts[waitKey{path: c.path}]
	o.gone = !put
}

// unwait takes a change out of firsts. It stays on the list of what the router does not have (truth.owed).
func (e *engine) unwait(k waitKey) {
	c, ok := e.firsts[k]
	if !ok {
		return
	}
	delete(e.firsts, k)
	e.countFirst(c, -1)
	if _, other := e.firsts[waitKey{k.path, !k.gone}]; other {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if o := e.owed[k.path]; o != nil && o.first {
		o.first = false
		e.owedFirsts--
	}
}

// firstSum is what of a project is in firsts: its changes, and the files that the status names (waiting).
type firstSum struct {
	changes, files, bytes int64
}

func (e *engine) countFirst(c waitChange, by int64) {
	s := e.firstSums[c.unit]
	s.changes += by
	if c.op == contract.OpPut {
		s.files, s.bytes = s.files+by, s.bytes+by*c.digest.Size
	}
	if e.firstSums[c.unit] = s; s.changes == 0 {
		delete(e.firstSums, c.unit)
		delete(e.lone, c.unit)
	}
}

// firstUnit is a project whose first copy goes up. cost is what the router will count for each chunk that it does not
// have as far as this device knows, and bytes the sum.
type firstUnit struct {
	key     string
	changes []change
	cost    map[string]int64
	bytes   int64
	usedAt  time.Time
	now     bool // it cannot wait: an agent made it on a server, or a session goes to another device with it
	lone    bool // it is no project (alone.go)
	yields  bool // it lets an edit go before it, see givesWay
	n       int  // the contents and changes of its steps in this round, and their bytes
	sent    int64
}

// projects finds the project around a path, and remembers for one round where a .git is.
type projects struct {
	first  map[string]bool // those whose first copy is not whole in the router
	inside map[string]bool // those in the folder of one of them that the router has (spaceMeta.Inside)
	has    func(dir string) bool
	git    map[string]bool
}

func (e *engine) projects() projects {
	return projects{e.meta.First, e.meta.Inside, func(dir string) bool {
		g := joinPath(dir, ".git")
		if e.recs[g].remote() || e.fs == nil {
			return e.recs[g].remote()
		}
		st, err := e.lstatPath(g)
		return err == nil && st.Kind != kindNone
	}, map[string]bool{}}
}

func (p projects) repository(dir string) bool {
	is, known := p.git[dir]
	if !known {
		is = p.has(dir)
		p.git[dir] = is
	}
	return is
}

// of is the project of path q. One whose first copy is not whole yet keeps its paths when a folder around it becomes a
// repository meanwhile, and so does one that the router has and that moved into such a one.
func (p projects) of(q string, isDir bool) string {
	u := p.around(q, isDir)
	if !isDir {
		q = parentOf(q)
	}
	for ; len(q) > len(u); q = parentOf(q) {
		if _, first := p.first[q]; first || p.inside[q] {
			return q
		}
	}
	return u
}

// around is the outermost folder around path q with a .git, else the linked folder ("") when that has one, else the
// folder directly below the linked one. Files directly in the linked folder are the linked folder's.
func (p projects) around(q string, isDir bool) string {
	for i := range len(q) {
		if q[i] == '/' && p.repository(q[:i]) {
			return q[:i]
		}
	}
	if isDir && q != "" && p.repository(q) {
		return q
	}
	if p.repository("") {
		return ""
	}
	if top, _, deeper := strings.Cut(q, "/"); deeper || isDir {
		return top
	}
	return ""
}

// inFirst reports whether what is at path q now goes with a first copy that is not whole in the router yet: it belongs to
// that project, or it is gone because it moved there.
func (e *engine) inFirst(in projects, q string, st localStat) bool {
	if _, alone := e.lone[e.aloneKey(q)]; alone {
		return true
	}
	if len(in.first) == 0 {
		return false
	}
	for a := q; st.Kind == kindNone && a != ""; a = parentOf(a) {
		if _, waits := e.firsts[waitKey{a, true}]; waits {
			return true
		}
	}
	_, first := in.first[in.of(q, st.Kind == kindDir)]
	return first
}

// unitProject is the project of a unit of firsts.
func (e *engine) unitProject(in projects, unit string) string {
	if _, alone := e.lone[unit]; alone {
		return in.of(unit, false)
	}
	return unit
}

// routerHas reports whether there is a record of project u in the router.
func (e *engine) routerHas(u string) bool {
	if u != "" {
		r := e.recs[u]
		return r.remote() && r.Kind == contract.EntryDir
	}
	if e.recs[".git"].remote() {
		return true
	}
	for p, r := range e.recs {
		if r.remote() && r.Kind != contract.EntryDir && !strings.Contains(p, "/") {
			return true
		}
	}
	return false
}

// takeFirst takes the first copies out of the changes that a scan found, into firsts: sendFirst sends them. What the scan
// looked at is taken anew.
func (e *engine) takeFirst(out *scanOut, changes []change) []change {
	if e.meta.Inside == nil {
		e.meta.Inside = map[string]bool{}
	}
	in := e.projects()
	was := projects{maps.Clone(in.first), maps.Clone(in.inside), in.has, in.git} // before this look
	news, still := e.noteInside(in, was, out)
	for k := range e.firsts {
		if it := out.items[k.path]; out.covers(k.path) && (it == nil || !it.unstable) {
			e.unwait(k)
		}
	}
	ahead := map[string]bool{} // the folders around what does not wait: they go with it, bare
	goAhead := func(p string) {
		for d := parentOf(p); d != "" && !ahead[d]; d = parentOf(d) {
			ahead[d] = true
		}
	}
	for _, p := range news { // also when no file of it changed: they say where it is now
		goAhead(p)
	}
	waits, units, n := make([]bool, len(changes)), make([]string, len(changes)), 0
	for i, c := range changes {
		if c.op == contract.OpDelete {
			continue
		}
		units[i] = in.of(c.path, c.kind == contract.EntryDir)
		if waits[i] = e.isFirst(was, still, out, c, units[i]); waits[i] {
			units[i] = in.of(c.path, c.kind == contract.EntryDir) // by now it can have one of its own
		} else {
			goAhead(c.path)
		}
	}
	for i, c := range changes {
		if waits[i] = waits[i] && !ahead[c.path]; waits[i] {
			e.wait(c, units[i])
			n++
		}
	}
	e.takeAlone(changes, waits)
	for p := range e.meta.Inside {
		if !e.firstAround(p) {
			delete(e.meta.Inside, p)
			e.metaDirty = true
		}
	}
	if out.full && e.meta.Fresh {
		e.meta.Fresh, e.metaDirty = false, true
	}
	if len(e.firsts) == 0 {
		return changes
	}
	// What was moved into a project that waits is deleted at its old place with the first copy, not before.
	at := newPlaces{}
	from := map[string]string{} // the old place of a folder that moved → its project
	for _, c := range e.firsts {
		at.add(c)
		if c.movedFrom.path != "" {
			from[c.movedFrom.path] = c.unit
		}
	}
	goesWith := func(p string) (string, bool) {
		c, ok := e.newPlace(at, p)
		return c.unit, ok
	}
	var with map[string]string // the folders with such a file in them → its project; made once, when it is needed
	var held []string
	for i, c := range changes {
		if c.op != contract.OpDelete || waits[i] {
			continue
		}
		put, ok := e.firsts[waitKey{path: c.path}]
		unit := put.unit
		if !ok {
			unit, ok = goesWith(c.path)
		}
		for f, u := range from {
			if !ok && (isUnder(c.path, f) || isUnder(f, c.path)) {
				unit, ok = u, true
			}
		}
		if !ok && c.recursive {
			if with == nil {
				with = map[string]string{}
				for p := range e.recs {
					u, goes := goesWith(p)
					for d := parentOf(p); goes && d != ""; d = parentOf(d) {
						if _, known := with[d]; known {
							break
						}
						with[d] = u
					}
				}
			}
			unit, ok = with[c.path]
		}
		if ok {
			e.wait(c, unit)
			waits[i], n = true, n+1
			held = append(held, c.path)
		}
	}
	for i, c := range changes { // a folder goes after what is in it
		if c.op == contract.OpDelete && !waits[i] && aboveAny(c.path, held) {
			for _, w := range e.firsts {
				if w.op == contract.OpDelete && isUnder(w.path, c.path) {
					e.wait(c, w.unit)
					waits[i], n = true, n+1
					break
				}
			}
		}
	}
	rest := make([]change, 0, max(len(changes)-n, 0))
	for i, c := range changes {
		if !waits[i] {
			rest = append(rest, c)
		}
	}
	maps.DeleteFunc(e.told, func(unit string, _ bool) bool { return e.firstSums[unit].files == 0 }) // only deletes are left of it: they need no room
	return rest
}

// newPlaces are the files of puts by their number on the disk.
type newPlaces map[uint64]waitChange

func (at newPlaces) add(c waitChange) {
	if c.op == contract.OpPut {
		at[c.st.Ino] = c
	}
}

// newPlace finds the put of the file that was at p: it was renamed, and perhaps changed since. A system can give the number of a
// deleted file to the next new one: that one was made after the disk last changed the file at p.
func (e *engine) newPlace(at newPlaces, p string) (waitChange, bool) {
	r := e.recs[p]
	if !r.observed() || r.Kind == contract.EntryDir {
		return waitChange{}, false
	}
	c, ok := at[r.Local.Ino]
	if !ok || c.st.Kind != r.Local.Kind {
		return c, false
	}
	return c, c.st.sameFile(r.Local) || r.Local.CtimeNs == 0 || e.fs.madeAt(c.name) <= r.Local.CtimeNs
}

// withoutLeft takes the delete of a renamed file out of a batch while the file changes under its new name, so that it left its round (left,
// busy): until it is up there, the others have it at its old place. So the deletes of the folders around that.
func (e *engine) withoutLeft(batch []change) []change {
	if len(e.left)+len(e.busy) == 0 || !slices.ContainsFunc(batch, func(c change) bool { return c.op == contract.OpDelete }) {
		return batch
	}
	at := newPlaces{}
	for _, waits := range []map[string]bool{e.left, e.busy} {
		for p := range waits {
			if st, err := e.lstatPath(p); err == nil {
				at.add(waitChange{change: change{path: p, name: e.localPath(p), op: contract.OpPut, st: st}})
			}
		}
	}
	var kept []string
	for _, c := range batch {
		if _, moved := e.newPlace(at, c.path); moved && c.op == contract.OpDelete {
			kept = append(kept, c.path)
		}
	}
	return slices.DeleteFunc(slices.Clone(batch), func(c change) bool {
		stays := c.op == contract.OpDelete && (slices.Contains(kept, c.path) || aboveAny(c.path, kept))
		if stays {
			e.putBack(c)
			e.retryLater(c.path)
		}
		return stays
	})
}

// noteInside keeps a project that the router has out of a first copy that waits: one that moved into a new project, also with
// a folder around it (Inside), and one that moved to the place of a new project of which the router has nothing. So all
// folders that moved are told in one commit (nameMoved): another one can be at the old place by now, and told first it would
// count as the one that moved. So it does at the place of a first copy that has begun, where a move waits as long as nothing
// else happened at its old place. A part of a repository without a .git is no project: it goes with the one that it is in
// now. was are the projects before this look, news the places of those that moved in it, and still the folders that waited
// before it, wherever that was, though the old place that out.moved names for them is one from before.
func (e *engine) noteInside(in, was projects, out *scanOut) (news []string, still map[string]bool) {
	to := map[string]string{} // the old place of each folder that moved → its new one
	for p, from := range out.moved {
		to[from.path] = p
	}
	for p := range was.inside {
		d, r, alone := p, e.recs[p], out.moved[p].path == ""
		for d != "" && to[d] == "" {
			d = parentOf(d)
		}
		if d == "" && !(out.covers(p) && alone && r == nil) || d != "" && alone && r.observed() && e.seenAt(out, p).Ino == r.Local.Ino {
			continue // it is where it was: what moved from around it is another folder, that was there before
		}
		delete(e.meta.Inside, p)
		e.metaDirty = true
		if d != "" && out.items[to[d]+p[len(d):]] != nil {
			news = append(news, to[d]+p[len(d):])
		}
	}
	for _, p := range news {
		e.meta.Inside[p] = true
	}
	if len(out.moved) == 0 {
		return nil, nil
	}
	holds := map[string]bool{} // the folders with a .git in them
	for p := range out.items {
		if baseOf(p) == ".git" {
			for p = parentOf(p); p != "" && !holds[p]; p = parentOf(p) {
				holds[p] = true
			}
		}
	}
	waited, units := map[uint64]bool{}, map[string]bool{} // the folders that wait by their inode, and their projects: none after a restart
	for _, c := range e.firsts {
		units[c.unit] = true
		if c.op == contract.OpMkdir {
			waited[c.st.Ino] = true
		}
	}
	still = map[string]bool{}
	for p, from := range out.moved {
		if _, first := was.first[was.of(from.path, true)]; first {
			continue
		}
		if r := e.recs[from.path]; r == nil || r.Version != from.version { // the router heard of that place since
			u := was.of(p, true)
			_, here := was.first[u]
			still[p] = waited[out.items[p].st.Ino] || here && !units[u]
		}
		if still[p] || !holds[p] && e.inRepository(out, from.path) {
			continue
		}
		news = append(news, p)
		e.meta.Inside[p], e.metaDirty = true, true // for as long as a first copy is around it (firstAround)
		if in.around(p, true) != p {
			continue
		}
		left := e.seenAt(out, from.path).Kind == kindNone
		for d := parentOf(from.path); d != "" && left; d = parentOf(d) {
			left = to[d] == "" // else the folder around the old place takes the name along
		}
		if begun, first := e.meta.First[p]; first && (!begun || !left) {
			delete(e.meta.First, p)
		}
	}
	return news, still
}

// firstAround reports whether a first copy that is not whole is around p.
func (e *engine) firstAround(p string) bool {
	for p != "" {
		p = parentOf(p)
		if _, first := e.meta.First[p]; first {
			return true
		}
	}
	return false
}

// isFirst reports whether the put or folder c belongs to the first copy of its project u, and notes a new project. A
// folder that moved on this disk is a change to the project it was, and so is what moved with it.
func (e *engine) isFirst(was projects, still map[string]bool, out *scanOut, c change, u string) bool {
	if _, first := e.meta.First[u]; first {
		return true
	}
	moved := false // u moved here with a first copy, whatever the router has at this place
	for d := c.path; d != ""; d = parentOf(d) {
		if from := out.moved[d].path; from != "" {
			old := was.of(from+c.path[len(d):], c.kind == contract.EntryDir)
			if _, first := was.first[old]; !first && (!still[d] || was.inside[old]) {
				return false
			}
			if len(old) > len(from) && isUnder(old, from) && e.meta.Inside[u] {
				u = d + old[len(from):] // it came along in a folder that the router has, and stays a project of its own
			}
			moved = moved || isUnder(u, d)
		}
	}
	if !moved && (c.since() != 0 || !e.meta.Fresh && e.routerHas(u)) {
		return false
	}
	if e.meta.First == nil {
		e.meta.First = map[string]bool{}
	}
	e.meta.First[u], e.metaDirty = false, true
	return true
}

// settleFirst ends the first copies of which nothing is left to send: the router has these projects.
func (e *engine) settleFirst() {
	if len(e.firsts) == 0 {
		e.why = nil
		clear(e.told)
		clear(e.balked)
	}
	if len(e.meta.First) == 0 || len(e.meta.Losses) > 0 { // what is in a folder that is left alone does not show
		return
	}
	left, in := map[string]bool{}, e.projects()
	for _, c := range e.firsts {
		left[c.unit] = true
	}
	for _, c := range e.pending {
		left[in.of(c.path, c.kind == contract.EntryDir)] = true
	}
	for u := range e.meta.First {
		for d := u; d != "" && !left[u]; d = parentOf(d) { // it moved, and the router has it at its old place until that is told
			_, left[u] = e.firsts[waitKey{d, true}]
		}
		if !left[u] {
			delete(e.meta.First, u)
			delete(e.told, u)
			e.metaDirty = true
			if e.firstAround(u) && e.routerHas(u) { // one of its own in a folder without a .git that still waits
				e.meta.Inside[u] = true
			}
		}
	}
}

// waitChanged takes a change out of the first copies when its path has another version now, r: the pull brought it. The
// next scan looks at a file that is not that one.
func (e *engine) waitChanged(p string, r *record) {
	k := waitKey{path: p}
	c, ok := e.firsts[k]
	if !ok || !r.remote() || r.Version == c.since() {
		return
	}
	e.unwait(k)
	if !r.observed() || !unchanged(c.st, r.Local) {
		e.notify([]string{c.name}, false)
	}
}

// waitDigest is the digest of a file of a first copy that stands still since a scan hashed it.
func (e *engine) waitDigest(it *localItem) *Digest {
	if c, ok := e.firsts[waitKey{path: it.path}]; ok && c.kind == contract.EntryFile && it.st.sameFile(c.st) {
		return &c.digest
	}
	return nil
}

// firstUnits are the projects of firsts.
func (e *engine) firstUnits() map[string]*firstUnit {
	known := map[string]bool{}
	for _, r := range e.recs {
		if r.remote() && r.Kind == contract.EntryFile {
			known[r.ContentID] = true
		}
	}
	units := map[string]*firstUnit{}
	for _, c := range e.firsts {
		u := units[c.unit]
		if u == nil {
			u = &firstUnit{key: c.unit, cost: map[string]int64{}, now: !e.laptop()}
			if small, alone := e.lone[c.unit]; alone { // a large one never takes what is kept for the newest work
				u.lone, u.now = true, small
			}
			units[c.unit] = u
		}
		u.changes = append(u.changes, c.change)
		if c.op != contract.OpPut {
			continue
		}
		if at := time.Unix(0, c.st.MtimeNs); at.After(u.usedAt) {
			u.usedAt = at
		}
		for _, ch := range c.digest.Chunks {
			if _, twice := u.cost[ch.SHA256]; !twice && !known[c.digest.ContentID] && !e.there[ch.SHA256] {
				u.cost[ch.SHA256] = ch.Size + contract.BlobOverheadBytes
				u.bytes += u.cost[ch.SHA256]
			}
		}
	}
	return units
}

// errGoesOn ends the first copies of a round between two commits: something waits that goes before them.
var errGoesOn = errors.New("sync: the first copies go on in the next round")

// routerFull is the answer of a router without room, given by this device: what it told shows that it would refuse.
func routerFull() *contract.Error {
	return contract.NewError(contract.CodeInsufficientStorage, "the router has no room for this project").
		WithDetails(map[string]any{"limitName": "storageBudgetBytes"})
}

// room is what uploads that can wait may still store, or those that cannot (now), as the router told last.
func (e *engine) room(now bool) (int64, bool) {
	if t, ok := e.s.deps.Storage.(contract.RoomTeller); ok {
		return t.Room(now)
	}
	return 0, false
}

// fits reports whether what is left of u has room, as far as the router told.
func (e *engine) fits(u *firstUnit) bool {
	free, known := e.room(u.now)
	return !known || u.bytes <= max(free, 0)
}

// ask is askMissing for contents of first copies: it keeps the answer.
func (e *engine) ask(ctx context.Context, hashes []string) error {
	at := e.clock().Now().Round(0) // before the question: the device can sleep in it
	missing, err := e.askMissing(ctx, hashes)
	if err != nil {
		return err
	}
	if len(e.there) == 0 {
		e.thereAt = at
	}
	e.note(hashes, missing)
	return nil
}

// note keeps that the router has hashes, but for missing.
func (e *engine) note(hashes, missing []string) {
	for _, h := range hashes {
		e.there[h] = true
	}
	for _, h := range missing {
		e.there[h] = false
	}
	for _, h := range hashes {
		if u := e.sending; u != nil && e.there[h] {
			u.bytes -= u.cost[h]
			delete(u.cost, h)
		}
	}
}

// expired reports whether the answers are too old to go by: the router's cleanup may have taken contents since.
func (e *engine) expired() bool {
	return len(e.there) > 0 && e.clock().Now().Round(0).Sub(e.thereAt) >= contract.BlobRecheckAfterMs*time.Millisecond
}

// unasked are the contents in hashes of which the router said nothing yet.
func (e *engine) unasked(hashes []string) []string {
	return slices.DeleteFunc(slices.Clone(hashes), func(h string) bool {
		_, said := e.there[h]
		return said
	})
}

// check asks which contents of u the router lacks, and fails when they do not fit: before the first byte. Of a project
// that is too large it asks no further once the router has none of those it was asked for. After a refusal of u (again)
// it starts with a single one, since every answer tells the room.
func (e *engine) check(ctx context.Context, u *firstUnit, again bool) error {
	ctx = contract.WithUpload(ctx, u.now)
	left := slices.Sorted(maps.Keys(u.cost)) // by their hashes: the first ones are a fair sample
	if again && len(left) > 0 {
		if err := e.ask(ctx, left[:1]); err != nil {
			return err
		}
	}
	open := e.unasked(left)
	some := !again || e.meta.First[u.key] || len(u.cost) < len(left)
	for len(open) > 0 && (some || e.fits(u)) {
		part, lacks := open[:min(len(open), contract.FreeBlobMissingQueryMax)], len(u.cost)
		if e.givesWay(u, len(part), 0) {
			return errGoesOn
		}
		if err := e.ask(ctx, part); err != nil {
			return err
		}
		open, some = open[len(part):], len(u.cost) < lacks
	}
	if !e.fits(u) && !(e.slim(u) && e.fits(u)) {
		return routerFull()
	}
	return nil
}

// uploadFirst is uploadBlobs for a first copy: it asks for nothing twice, and sends in parts what the router lacks. A file
// that changes leaves its round, and the copy goes on without it: else all its files would wait for one that never rests.
func (e *engine) uploadFirst(ctx context.Context, batch []change) ([]change, error) {
	u := e.sending
	ctx = contract.WithUpload(ctx, u.now)
	if e.expired() {
		if u.yields {
			return batch, errGoesOn // the next round asks for the whole project, which keeps it from the router's cleanup
		}
		clear(e.there)
	}
	for {
		if open := e.unasked(hashesOf(batch)); len(open) > 0 {
			if err := e.ask(ctx, open); err != nil {
				return batch, err
			}
		}
		part, bytes := map[string]bool{}, int64(0)
		for _, ch := range chunksOf(batch) {
			if e.there[ch.SHA256] || part[ch.SHA256] {
				continue
			}
			if len(part) > 0 && (len(part) == firstPutCount || bytes+ch.Size > firstPutBytes) {
				break
			}
			part[ch.SHA256], bytes = true, bytes+ch.Size
		}
		if len(part) == 0 {
			return batch, nil
		}
		if e.givesWay(u, len(part), bytes) {
			return batch, errGoesOn
		}
		var err error
		if batch, err = e.send(withRetryLimit(ctx, opTimeout), batch, part); err != nil {
			return batch, err
		}
		var went []string
		for _, h := range hashesOf(batch) {
			if _, said := e.there[h]; part[h] || !said { // nobody asked for it: a file went as it is now
				went = append(went, h)
			}
		}
		e.note(went, nil)
	}
}

// firstDue reports whether there are first copies to try now: after a refusal only those of which the router said nothing.
func (e *engine) firstDue() bool {
	if len(e.firsts) > 0 && e.s.hold.Ready(e.clock().Now()) {
		return true
	}
	for _, c := range e.firsts {
		if !e.told[c.unit] {
			return true
		}
	}
	return false
}

// firstWake is when the loop has to look at the first copies again; zero when none wait. Meanwhile it looks at the
// settings now and then, which asks nobody.
func (e *engine) firstWake() time.Time {
	now := e.clock().Now()
	if len(e.firsts) == 0 || e.rootIssue != "" {
		return time.Time{}
	}
	if e.firstDue() {
		return now
	}
	return minTime(e.s.hold.Next(), now.Add(contract.ReconnectMaxMs*time.Millisecond))
}

// sendFirst sends the first copies, the project used last first, each in the phases of upload. The router's refusal of
// one ends nothing: it waits (state.md §2.5), and a smaller one may still go.
func (e *engine) sendFirst(ctx context.Context, kind stepKind) (err error) {
	e.stayed = nil
	defer func() {
		if err == nil {
			e.settleFirst()
		}
	}()
	dir, moves := contract.FlushFolder(ctx)
	if len(e.firsts) == 0 || e.laptop() && kind == stepFlush && !moves && !contract.FlushesAll(ctx) {
		return nil // the flush of a session does not wait for other projects
	}
	if !e.welcomed() {
		e.welcomeScan = true
		return errNoWelcome
	}
	if e.expired() {
		clear(e.there)
	}
	hold := e.s.hold
	free, known := e.room(!e.laptop())
	ready := hold.Ready(e.clock().Now())
	grew := !ready && hold.Reason() == pace.ReasonRoom && known && free > e.roomSeen
	before := e.heard
	if err := e.sendSmall(ctx, kind, ready || grew); err != nil {
		return err
	}
	if kind == stepFlush && (moves || !e.laptop()) {
		return e.sendNow(ctx, dir, moves)
	}
	if !ready && !grew && !e.newFirst(hold.Reason()) {
		return nil
	}
	units := e.firstUnits()
	var list []pace.Unit
	for _, u := range units {
		if e.lone[u.key] {
			continue // a small one (sendSmall)
		}
		named := slices.ContainsFunc(u.changes, func(c change) bool { return e.flushFirst(c.path) })
		list = append(list, pace.Unit{Key: u.key, Bytes: u.bytes, UsedAt: u.usedAt, Started: named || e.meta.First[u.key]})
	}
	order, _ := pace.Order(list, pace.Room{}) // the room is looked at again before each one
	order = e.loneLast(order, units)
	var later []*firstUnit
	var day *contract.Error
	refuses := false // the router said no though it told of room enough: it is not asked for each of the others (balked)
	for i, o := range order {
		u := units[o.Key]
		if !e.fits(u) {
			e.slim(u)
		}
		told, fresh := e.told[u.key], grew || e.heard > before
		// Nobody asked yet what the router has of a project that is new here, or whose copy was cut.
		ask := (!told || e.meta.First[u.key]) && len(e.unasked(slices.Collect(maps.Keys(u.cost)))) > 0
		if day != nil || refuses && told || fresh && !ask && !e.fits(u) || !fresh && !ready && told {
			later = append(later, u)
			continue
		}
		err := e.sendUnit(ctx, u, kind, i == 0 && ready && told)
		switch {
		case err == nil:
			continue
		case errors.Is(err, errGoesOn):
			for _, o := range order[i+1:] { // the next round looks at them
				if e.told[o.Key] {
					later = append(later, units[o.Key])
				}
			}
			seen := e.roomSeen
			e.tellWaits(later, nil)
			e.roomSeen = seen
			return nil
		case contract.IsRouterFull(err):
			if _, tells := e.room(u.now); tells && e.fits(u) {
				refuses, e.balked[u.key] = true, true
			}
		case contract.IsCode(err, contract.CodePlatformQuotaExceeded):
			errors.As(err, &day)
		default:
			return err
		}
		later = append(later, u)
	}
	e.tellWaits(later, day)
	if now := e.clock().Now(); day != nil {
		hold.Refused(pace.ReasonDay, now, now.Add(time.Duration(day.RetryAfterMs)*time.Millisecond))
	} else if len(later) > 0 {
		hold.Refused(pace.ReasonRoom, now, time.Time{})
	}
	return nil
}

// sendNow sends what a flush does not leave behind: the project around dir, the folder of a session that goes to another
// device (moves), and on a server all others after it. A refusal is the answer of that flush (stayed) and no error of the
// engine: what cannot wait may still have room. No session stays for another project than its own.
func (e *engine) sendNow(ctx context.Context, dir string, moves bool) error {
	own := e.projects().of(strings.Join(cleanFirstPaths([]string{dir}), ""), true) // "" for the linked folder itself
	units, in := e.firstUnits(), e.projects()
	var list []pace.Unit
	for _, u := range units {
		if at := e.unitProject(in, u.key); !e.lone[u.key] && (at == own || !e.laptop()) {
			list = append(list, pace.Unit{Key: u.key, UsedAt: u.usedAt, Started: moves && at == own})
		}
	}
	order, _ := pace.Order(list, pace.Room{})
	for _, o := range e.loneLast(order, units) {
		u := units[o.Key]
		if u.lone {
			// The flush is complete without a file that has no room: its warning names it, and it is tried again as ever.
			if e.told[u.key] && !e.s.hold.Ready(e.clock().Now()) {
				continue
			}
			if err := e.sendUnit(ctx, u, stepFlush, e.told[u.key]); err != nil && !contract.IsNoRoom(err) {
				return err
			}
			continue
		}
		u.now = true
		err := e.sendUnit(ctx, u, stepFlush, e.told[u.key])
		if err != nil && !contract.IsNoRoom(err) {
			return err
		}
		if u.key == own || !moves {
			var full *contract.Error
			if errors.As(err, &full) && contract.IsRouterFull(err) { // the answer names how much waits
				err = routerFull().WithDetails(map[string]any{"limitName": full.Details["limitName"], "bytes": u.bytes})
			}
			e.stayed = cmp.Or(e.stayed, err)
		}
	}
	return nil
}

// loneLast puts the single files behind the projects, and the balked ones behind all.
func (e *engine) loneLast(order []pace.Unit, units map[string]*firstUnit) []pace.Unit {
	turn := func(key string) int {
		switch {
		case e.balked[key]:
			return 2
		case units[key].lone:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(order, func(a, b pace.Unit) int { return cmp.Compare(turn(a.Key), turn(b.Key)) })
	return order
}

// newFirst reports whether first copies go though the router said no a moment ago: a project that it was not asked for
// yet may fit. On a used-up day none does, and all wait for it.
func (e *engine) newFirst(reason pace.Reason) bool {
	for _, c := range e.firsts {
		if e.told[c.unit] {
			continue
		}
		if reason != pace.ReasonDay {
			return true
		}
		e.told[c.unit] = true
		if e.why == nil {
			e.why = &contract.SyncWaiting{For: contract.WaitForDay, Until: dayEnd(e.s.hold.Next().Add(e.routerOffset()))}
		}
	}
	return false
}

// dayEnd is the end of the used-up day as a person reads it, a time of the clock. The day ends on a full minute, and the
// way of the answer and two clocks put `at` a moment beside it: 10 ms too early reads as "after 15:59".
func dayEnd(at time.Time) *int64 {
	until := at.Round(time.Minute).UnixMilli()
	return &until
}

// tellWaits notes which projects wait, and why: for the day only when each of them has room. What it says of the small files stays
// as sendSmall left it.
func (e *engine) tellWaits(later []*firstUnit, day *contract.Error) {
	e.why = nil
	maps.DeleteFunc(e.told, func(unit string, _ bool) bool { return !e.lone[unit] })
	e.roomSeen, _ = e.room(!e.laptop())
	if len(later)+len(e.told) == 0 {
		return
	}
	e.noteBudget()
	e.why = &contract.SyncWaiting{For: contract.WaitForRoom}
	if day != nil && len(e.told) == 0 && !slices.ContainsFunc(later, func(u *firstUnit) bool { return !e.fits(u) }) {
		e.why = &contract.SyncWaiting{For: contract.WaitForDay, Until: dayEnd(e.s.id.now().Add(time.Duration(day.RetryAfterMs) * time.Millisecond))}
	}
	for _, u := range later {
		e.told[u.key] = true
	}
}

// waiting is what the status says of the first copies that wait.
func (e *engine) waiting() *contract.SyncWaiting {
	if e.why == nil {
		return nil
	}
	w := *e.why
	for unit := range e.told {
		s := e.firstSums[unit]
		if w.Files, w.Bytes = w.Files+s.files, w.Bytes+s.bytes; s.files > 0 {
			w.Names = append(w.Names, unit)
		}
	}
	if w.Files == 0 {
		return nil
	}
	slices.SortFunc(w.Names, func(a, b string) int {
		return cmp.Or(cmp.Compare(e.firstSums[b].bytes, e.firstSums[a].bytes), cmp.Compare(a, b))
	})
	names, more := most(w.Names, contract.SyncProblemsMax)
	if w.Names = names; more > 0 {
		n := int64(more)
		w.More = &n
	}
	return &w
}

// sendUnit sends one project: all of its contents, then its commits. What is not in the router after it waits again,
// unless the error is a final one: then it is with the other changes that wait for the next scan. again: the router said
// no before.
func (e *engine) sendUnit(ctx context.Context, u *firstUnit, kind stepKind, again bool) error {
	e.sending, u.yields = u, kind == stepBackground
	defer func() { e.sending = nil }()
	seq := e.meta.LastCommit
	e.unitStays(u)
	if err := e.check(ctx, u, again); err != nil {
		return err
	}
	ready, held := e.filter(e.takeUnit(u), kind)
	e.putBack(held...)
	ready, guard, err := e.guardedChanges(ready)
	if err != nil {
		e.putBack(ready...)
		return err
	}
	e.publish() // syncing, before the first byte
	putAt := map[string]bool{}
	for _, c := range ready { // also the database that filter gave to its -wal
		if c.op != contract.OpDelete {
			putAt[c.path] = true
		}
	}
	var puts, deletes []change
	for _, c := range ready {
		db, part := dbOf(c.path)
		if c.op == contract.OpDelete && !putAt[c.path] && !(part == dbWal && putAt[db]) { // a -wal goes in the commit of its database
			deletes = append(deletes, c)
		} else {
			puts = append(puts, c)
		}
	}
	e.movePuts = putIDs(ready)
	defer func() { e.movePuts = nil }()
	groups := append(e.plan(puts, guard), e.plan(deletes, guard)...) // what moved here goes from its old place last
	if !u.lone && !e.meta.First[u.key] {
		e.meta.First[u.key], e.metaDirty = true, true
	}
	if e.metaDirty {
		e.persist() // a device that is killed now goes on with this project as one that has begun
	}
	back := func(left []change, rest []commitGroup, err error) error {
		for _, g := range rest {
			left = append(left, g.changes...)
		}
		waits := errors.Is(err, errGoesOn) || contract.IsRouterFull(err) || e.retryable(err)
		for _, c := range left {
			if waits && e.blockedBy(c.path, c.recursive) == nil {
				if u.lone {
					e.waitAlone(c, u.key, u.now)
				} else {
					e.wait(c, u.key)
				}
			} else {
				e.putBack(c)
			}
		}
		return err
	}
	for i := range groups {
		for {
			var err error
			groups[i].changes, err = e.sendBlobs(ctx, e.stillIncluded(groups[i].changes)) // before its first byte, as commitBatch does
			if err == nil {
				break
			}
			rest := e.withoutBig(groups[i].changes, err)
			if len(rest) == len(groups[i].changes) {
				e.refuse(err, groups[i].changes)
				return back(nil, groups, err)
			}
			groups[i].changes = rest
		}
	}
	told := 0 // a move is told with all its folders: half of it would look like another one to the next round
	for i, g := range groups {
		if namesMove(ready) && slices.ContainsFunc(g.changes, func(c change) bool { return c.op != contract.OpDelete && c.kind == contract.EntryDir }) {
			told = i
		}
	}
	for i, g := range groups {
		if i > told && e.givesWay(u, len(g.changes), 0) {
			return back(nil, groups[i:], errGoesOn)
		}
		n := len(e.pending)
		if err := e.commitBatch(ctx, g.changes, g.guard, kind); err != nil {
			left := slices.Clone(e.pending[n:])
			e.pending, e.behindNew = e.pending[:n], true
			return back(left, groups[i+1:], err)
		}
	}
	for _, g := range append(groups, commitGroup{changes: u.changes}) {
		for _, h := range hashesOf(g.changes) {
			delete(e.there, h) // the records say it now
		}
	}
	if u.lone && len(ready) > 0 {
		e.noteUnwhole(u.key, e.meta.LastCommit > seq)
	}
	return nil
}

// takeUnit takes the changes of u out of firsts, for the round that sends them.
func (e *engine) takeUnit(u *firstUnit) (list []change) {
	for _, c := range u.changes {
		isDelete := c.op == contract.OpDelete
		e.unwait(waitKey{c.path, isDelete})
		if r := e.recs[c.path]; e.lossAt(c.path) || isDelete && (!r.observed() || r.Version != c.since()) {
			continue // the scan after the loss finds it, or it is no delete of this version any more
		}
		list = append(list, c)
	}
	return list
}

// givesWay reports whether u ends its round before the next step, one of n contents or changes and size bytes: something
// waits that goes first, and with that step the round would send more than goes at once. Its first step always goes.
func (e *engine) givesWay(u *firstUnit, n int, size int64) bool {
	began := u.n > 0
	u.n, u.sent = u.n+n, u.sent+size
	return u.yields && began && (u.n > firstPutCount || u.sent > firstPutBytes) && e.beforeFirst()
}

// beforeFirst reports whether something is due that goes before first copies: a call, an edit, also one of a file that
// never stands still, or what another device committed.
func (e *engine) beforeFirst() bool {
	now := e.clock().Now()
	edited := len(e.busy) > 0 && !now.Before(e.busyDue())
	e.mu.Lock()
	defer e.mu.Unlock()
	edited = edited || (len(e.dirty) > 0 || e.dirtyAll) && !now.Before(e.debounceAt)
	return len(e.queue) > 0 || edited || e.head > max(e.feedPos, e.meta.LastCommit)
}

// noteBudget keeps the budget at which the router refused.
func (e *engine) noteBudget() {
	b := e.settings().StorageBudgetBytes
	e.budget = &b
}

// lookAtBudget ends every wait for room when the owner or a new storage changed the budget.
func (e *engine) lookAtBudget() {
	if e.budget == nil || *e.budget == e.settings().StorageBudgetBytes {
		return
	}
	e.budget = nil
	if e.s.hold.Reason() == pace.ReasonRoom {
		e.s.hold.Clear()
	}
	if e.full {
		e.retryAt = time.Time{}
	}
}

// refusedNow is how long the router is not asked again after err, the refusal of an upload that cannot wait: a full
// router and a used-up day say the same at every pass. 0 for every other error.
func (e *engine) refusedNow(err error) time.Duration {
	const retry = contract.UploadHoldRetryMs * time.Millisecond
	e.full = contract.IsRouterFull(err)
	var ce *contract.Error
	switch {
	case e.full:
		e.noteBudget()
		return retry
	case contract.IsCode(err, contract.CodePlatformQuotaExceeded) && errors.As(err, &ce):
		now := e.clock().Now()
		e.edits.Refused(pace.ReasonDay, now, now.Add(time.Duration(ce.RetryAfterMs)*time.Millisecond))
		return e.edits.Next().Sub(now)
	}
	return 0
}

// lookAtDay ends the wait of what cannot wait once the used-up day is over, by the clock on the wall.
func (e *engine) lookAtDay() {
	if e.denied && !e.full && e.edits.Ready(e.clock().Now()) {
		e.retryAt = time.Time{}
	}
}
