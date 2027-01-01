package sync

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// A folder that is kept on one computer (contracts/keep-here.md). outside.go says no to what comes; all the rest is here.
//
// Three things carry it. Its records stay as they are, so that "Sync again" finds plain edits and plain deletes. No commit
// that names it begins once the rule stands: each asks the list and the disk again right before it goes (mayName). And what
// waited for it is forgotten when the rule comes (takeKept).

// reasonKept is the reason of a decision that nothing takes back (rules.decide).
const reasonKept = "kept"

// errKeptNow ends a commit, or the upload before it, that names a folder which is kept since a moment ago.
var errKeptNow = contract.NewError(contract.CodeInvalidState, "sync: the folder is kept on this computer")

// keeping is what an engine has for it. The run goroutine owns it, but for what mu and the channel guard.
type keeping struct {
	space contract.LocalSpace
	// keepLook is one look at the list and the marks: the rules, a scan and a commit each begin a new one (keepAgain).
	keepLook func(rel string, dir bool) contract.KeepState
	// keptUp are the folders above what the router has of a kept folder: none of them is deleted there. nil: not counted yet.
	keptUp map[string]bool
	// sawKept: a look found one, by the list or by a mark that the list does not know yet.
	sawKept bool
	// lifting is the folder that "Sync again" is about: what is newer at the router comes, and nothing goes up.
	lifting *lifting
	// theirs says of a folder whose click is on its way whether the router still has it, as of a head (dropStopping).
	theirs map[string]folderThere
	// naming has room for one: the request that names paths, or whoever waits for its answer.
	naming chan struct{}

	// Guarded by mu: the changes whose contents go up now, what ends that, and what is closed when it ended.
	putting []change
	cutPut  context.CancelCauseFunc
	putDone chan struct{}
	// Guarded by mu, as of the last publish: the paths of which the router has a version that no record here has (atHub), those
	// of them that still come (toWait), and whether the first copy is here.
	atHub, toWait []string
	filled        bool
	twins         map[string]bool // spaceMeta.Twins
}

type lifting struct {
	roots []string
	still func(rel string) bool
}

type folderThere struct {
	is   bool
	head int64
}

// keptList is what *keephere.Store can do besides.
type keptList interface {
	// Any says whether the list has a folder of the space.
	Any(spaceID string) bool
	// Found brings the list and the marks together for the kept folders that a scan met.
	Found(spaceID, root string, dirs []string) (wait []string, err error)
	// Along moves the entries below the folder from, which is at to now, and says where their folders are.
	Along(spaceID, root, from, to string) ([]string, error)
	// Folders are the kept folders of the space on this disk.
	Folders(spaceID string) []string
}

func newKeeping(sp contract.LocalSpace) keeping {
	return keeping{space: sp, naming: make(chan struct{}, 1)}
}

func (e *engine) kept() keptList {
	l, _ := e.space.Kept.(keptList)
	return l
}

// ---------------------------------------------------------------------------------------------
// The question
// ---------------------------------------------------------------------------------------------

// keepAgain makes the next question a new look.
func (e *engine) keepAgain() { e.keepLook, e.keptUp = nil, nil }

// keepOf is the state of p, which is a folder or not.
func (e *engine) keepOf(p string, dir bool) contract.KeepState {
	if e.space.Kept == nil || p == "" {
		return contract.KeepNone
	}
	if e.keepLook == nil {
		e.keepLook = e.space.Look()
	}
	st := e.keepLook(p, dir)
	if st == contract.KeepNone {
		return st
	}
	e.sawKept = true
	if e.lifts(p) {
		return contract.KeepStopping
	}
	return st
}

// lifts reports whether p is in the folder that "Sync again" is about.
func (e *engine) lifts(p string) bool {
	l := e.lifting
	return l != nil && underAny(p, l.roots) && !(l.still != nil && l.still(p))
}

// keptAt is the outermost folder at or around p that has the state st.
func (e *engine) keptAt(p string, st contract.KeepState) string {
	for i := 0; i <= len(p); i++ {
		if (i == len(p) || p[i] == '/') && e.keepOf(p[:i], true) == st {
			return p[:i]
		}
	}
	return ""
}

// keptOut is the first question of rules.decide: up, nothing of a folder goes as soon as the click was made; down, what is
// missing here comes until the router has closed it.
func (e *engine) keptOut(p string, dir, down bool) bool {
	st := e.keepOf(p, dir)
	return st == contract.KeepKept || st == contract.KeepStopping && !down
}

// private is outside.private: what the router says of p is not for this disk.
func (e *engine) private(p string) bool {
	if e.space.Kept == nil {
		return false
	}
	r := e.recs[p]
	return e.keepOf(p, r == nil || r.Kind == contract.EntryDir) == contract.KeepKept
}

// keepsAny is false while nothing is kept: then no record is asked about.
func (e *engine) keepsAny() bool {
	if e.space.Kept == nil {
		return false
	}
	l := e.kept()
	return e.sawKept || l == nil || l.Any(e.ns)
}

// keptPath reports whether p is in a kept folder, in any state.
func (e *engine) keptPath(p string) bool {
	r := e.recs[p]
	return e.keepsAny() && e.keepOf(p, r == nil || r.Kind == contract.EntryDir) != contract.KeepNone
}

// aboveKept reports whether a kept folder of which the router has something is in folder p.
func (e *engine) aboveKept(p string) bool {
	if !e.keepsAny() {
		return false
	}
	if e.keptUp == nil {
		e.keptUp = map[string]bool{}
		for q, r := range e.recs {
			if d := parentOf(q); r.remote() && !e.keptUp[d] && e.keptPath(q) {
				for ; d != "" && !e.keptUp[d]; d = parentOf(d) {
					e.keptUp[d] = true
				}
			}
		}
	}
	return e.keptUp[p]
}

// recordStays reports whether the record of p, which is not on this disk any more, says nothing now: it is of a kept folder, or
// of a folder around one, which the router would have to delete with it.
func (e *engine) recordStays(p string) bool { return e.keptPath(p) || e.aboveKept(p) }

// sideRules are the rules for what is written beside the owner's files. A copy in a folder that is stopping stays with the
// folder anyway: there the other rules say alone whether a new name would take a file out of the one that keeps it here.
func (e *engine) sideRules(p string) *ruleView {
	if e.keepsAny() && e.keepOf(p, true) == contract.KeepStopping {
		return &ruleView{e: e, own: true, down: true}
	}
	return e.upRules
}

// ---------------------------------------------------------------------------------------------
// What goes up
// ---------------------------------------------------------------------------------------------

// leaveKept takes out what may not go: a change in a kept folder, one that would take a kept folder along, a link that names one,
// and the word of where a file or a folder was when that is in one.
func (e *engine) leaveKept(changes []change) []change {
	if !e.keepsAny() {
		return changes
	}
	kept := changes[:0:0]
	for _, c := range changes {
		dir := c.kind == contract.EntryDir
		if e.keepOf(c.path, dir) != contract.KeepNone || !(dir && c.op != contract.OpDelete) && e.aboveKept(c.path) || e.namesKept(c) {
			e.paid(c.path)
			continue
		}
		if c.movedFrom.path != "" && e.keepOf(c.movedFrom.path, true) != contract.KeepNone {
			c.movedFrom, c.seen = origin{}, nil
		}
		if c.conflictOf != nil && e.keepOf(c.conflictOf.Path, false) != contract.KeepNone {
			c.conflictOf = nil
		}
		kept = append(kept, c)
	}
	return kept
}

// namesKept reports whether c is a link into a kept folder: its target goes up as it is written, and leads nowhere elsewhere.
func (e *engine) namesKept(c change) bool {
	if c.kind != contract.EntrySymlink || c.op != contract.OpPut {
		return false
	}
	to := filepath.FromSlash(c.target)
	if !filepath.IsAbs(to) {
		to = filepath.Join(e.space.Path, filepath.FromSlash(parentOf(c.path)), to)
	}
	in, err := filepath.Rel(e.space.Path, to)
	return err == nil && filepath.IsLocal(in) && in != "." && e.keepOf(nfc(filepath.ToSlash(in)), true) != contract.KeepNone
}

// unitStays is leaveKept for a first copy, before the router is asked about its contents.
func (e *engine) unitStays(u *firstUnit) {
	if e.keepAgain(); len(u.changes) > 0 {
		if u.changes = e.leaveKept(u.changes); len(u.changes) == 0 {
			clear(u.cost)
		}
	}
}

// mayName is asked right before a commit: done ends the wait of whoever took a folder out of the sync meanwhile (Keep).
func (e *engine) mayName(ctx context.Context, batch []change) (done func(), err error) {
	if e.space.Kept == nil {
		return func() {}, nil
	}
	if err := e.takeNaming(ctx); err != nil {
		return nil, err
	}
	e.keepAgain()
	named := e.leaveKept(batch)
	if len(named) < len(batch) {
		<-e.naming
		return nil, errKeptNow
	}
	copy(batch, named) // without the places that it may not name
	return func() { <-e.naming }, nil
}

func (e *engine) takeNaming(ctx context.Context) error {
	select {
	case e.naming <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// sendBlobs is uploadBlobs, which Keep ends for a folder: the rest of the batch goes on.
func (e *engine) sendBlobs(ctx context.Context, batch []change) ([]change, error) {
	if e.space.Kept == nil {
		return e.uploadBlobs(ctx, batch)
	}
	for {
		cctx, cut := context.WithCancelCause(ctx)
		ended := make(chan struct{})
		e.mu.Lock()
		e.putting, e.cutPut, e.putDone = batch, cut, ended
		e.mu.Unlock()
		// Only now: a click from before this moment is in the list, and a later one finds what to end.
		if e.keepAgain(); len(e.leaveKept(batch)) < len(batch) {
			batch = e.stillIncluded(batch)
		}
		rest, err := e.uploadBlobs(cctx, batch)
		e.mu.Lock()
		e.putting, e.cutPut, e.putDone = nil, nil, nil
		e.mu.Unlock()
		close(ended)
		was := context.Cause(cctx)
		cut(nil)
		if batch = rest; was != errKeptNow || ctx.Err() != nil {
			return batch, err
		}
		batch = e.stillIncluded(batch)
	}
}

// stopSending returns when nothing at or below path is on its way up.
func (e *engine) stopSending(ctx context.Context, path string) error {
	e.mu.Lock()
	var ended chan struct{}
	if e.cutPut != nil && slices.ContainsFunc(e.putting, func(c change) bool { return isUnder(c.path, path) }) {
		ended = e.putDone
		e.cutPut(errKeptNow)
	}
	e.mu.Unlock()
	if ended != nil {
		select {
		case <-ended:
		case <-ctx.Done():
			return ctx.Err()
		case <-e.done:
			return nil
		}
	}
	// A commit is never ended: it could still land, after Settle has looked.
	select {
	case e.naming <- struct{}{}:
		<-e.naming
	case <-ctx.Done():
		return ctx.Err()
	case <-e.done:
	}
	return nil
}

// ---------------------------------------------------------------------------------------------
// What a scan finds
// ---------------------------------------------------------------------------------------------

// settleKept ends a look at the disk: the kept folders that it met tell the list where they are, one that moved with the
// folder around it stays kept without its mark too, and what may be the first half of a copy waits.
func (e *engine) settleKept(out *scanOut) {
	l := e.kept()
	if l == nil || e.lifting != nil {
		return
	}
	for to, from := range out.moved {
		dirs, err := l.Along(e.ns, e.space.Path, from.path, to)
		if err != nil {
			e.log.Warn("a folder that stays on this computer has moved, and the list could not be written", "err", err)
		}
		for _, d := range dirs {
			out.leaveOut(d)
		}
	}
	if len(out.kept) > 0 {
		wait, err := l.Found(e.ns, e.space.Path, out.kept)
		if err != nil {
			e.log.Warn("the list of folders that stay on this computer was not brought up to date", "err", err)
		}
		for _, p := range wait {
			e.retryLater(p)
		}
	}
	e.halfCopies(out, l.Folders(e.ns))
}

// leaveOut takes folder d out of what the scan found, as if it had been kept when the scan met it.
func (o *scanOut) leaveOut(d string) {
	under := func(p string) bool { return isUnder(p, d) }
	maps.DeleteFunc(o.items, func(p string, _ *localItem) bool { return under(p) })
	maps.DeleteFunc(o.big, func(p string, _ *localItem) bool { return under(p) })
	maps.DeleteFunc(o.moved, func(p string, _ origin) bool { return under(p) })
	maps.DeleteFunc(o.owners, func(p, _ string) bool { return under(p) })
	o.never = slices.DeleteFunc(o.never, func(f contract.UnsentFile) bool { return under(f.Path) })
	o.excluded[d] = true
}

// halfCopies lets a new folder wait that may be a copy of a kept one, still without its mark: a program can write the mark last.
// It waits only for as long as it is still written, also a file that no rule lets go or that is a big one: a program can be busy with
// such a one for longer than a minute (lastCopied).
func (e *engine) halfCopies(out *scanOut, folders []string) {
	if len(folders) == 0 {
		return
	}
	in := map[string][]*localItem{} // what is directly in each new folder
	for p, it := range out.items {
		if _, _, git := gitDirOf(p); !git && it.st.Kind == kindDir && e.recs[p] == nil && out.moved[p].path == "" {
			in[p] = []*localItem{}
		}
	}
	if len(in) == 0 {
		if out.full {
			clear(e.halves)
		}
		return
	}
	for p, it := range out.items {
		up := parentOf(p)
		if list, is := in[up]; is {
			in[up] = append(list, it)
		} else if g, inner, _ := gitDirOf(p); inner != "" && !strings.Contains(inner, "/") {
			if _, is := in[parentOf(g)]; is {
				in[parentOf(g)] = append(in[parentOf(g)], it)
			}
		}
	}
	names := map[string]map[string]bool{}
	for _, k := range folders {
		names[k] = e.namesIn(k)
	}
	if out.full {
		maps.DeleteFunc(e.halves, func(p string, _ lastWrite) bool { return in[p] == nil })
	}
	now := e.clock().Now()
	for p, list := range in {
		var of []string
		for _, k := range folders {
			if k != p && !underAny(p, out.torn) && e.mayBeCopy(p, list, k, names[k]) {
				of = append(of, k)
			}
		}
		if len(of) == 0 {
			continue
		}
		wait, newest := time.Duration(contract.GitLockRetryMs)*time.Millisecond, out.items[p].st.CtimeNs
		if len(list) > 0 {
			wait = busyFileSync
		}
		for q, it := range out.items {
			if isUnder(q, p) {
				newest = max(newest, it.st.CtimeNs)
			}
		}
		for _, k := range of {
			newest = e.fs.lastCopied(e.localPath(p), e.localPath(k), newest, math.MaxInt64)
		}
		if e.halves[p].newest != newest {
			e.halves[p] = lastWrite{newest: newest, seen: now}
		}
		// The clock can have been put back since: then the write counts from the first look that saw it.
		if now.Sub(minTime(time.Unix(0, newest), e.halves[p].seen)) < wait {
			out.torn, out.copies = append(out.torn, p), append(out.copies, p)
			e.retryLater(p)
		}
	}
}

// lastWrite is the last write in a folder that may be a copy, by the disk, and when a look saw it first.
type lastWrite struct {
	newest int64
	seen   time.Time
}

// lastCopied is when the disk last changed a file in folder p that folder k has at the same place, no shorter and with the same
// beginning, or since when none is newer: a program copies k there. One that works in a new project writes other files.
func (l *localFS) lastCopied(p, k string, since, upTo int64) int64 {
	kd, err := l.openDir(k, false)
	if err != nil {
		return since
	}
	names, _ := readDirNames(kd)
	closeDir(kd)
	has := make(map[string]bool, len(names))
	for _, n := range names {
		has[n] = true
	}
	pd, err := l.openDir(p, false)
	if err != nil {
		return since
	}
	defer closeDir(pd)
	names, _ = readDirNames(pd)
	for _, n := range names {
		if !has[n] {
			continue
		}
		at, of := joinPath(p, n), joinPath(k, n)
		switch st, err := l.statIn(pd, at); {
		case err != nil:
		case st.Kind == kindDir:
			since = l.lastCopied(at, of, since, upTo)
		case st.Kind == kindFile && st.CtimeNs > since && st.CtimeNs <= upTo && l.beginsAs(at, of, st.Size):
			since = st.CtimeNs
		}
	}
	return since
}

// beginsAs reports whether the file at p, which has size bytes so far, can be a part of the one at k. One that nobody can read now can:
// whoever writes it holds it.
func (l *localFS) beginsAs(p, k string, size int64) bool {
	st, err := l.lstat(k)
	if err != nil || st.Kind != kindFile || st.Size < size {
		return false
	}
	var begin [2][]byte
	for i, at := range []string{p, k} {
		f, _, err := l.openFile(at)
		if err != nil {
			return true
		}
		b := make([]byte, min(size, 4096))
		n, _ := io.ReadFull(f, b)
		f.Close()
		begin[i] = b[:n]
	}
	return bytes.Equal(begin[0], begin[1])
}

// namesIn are the names directly in folder k and in its .git, as paths from k on.
func (e *engine) namesIn(k string) map[string]bool {
	names := map[string]bool{}
	for _, dir := range []string{"", ".git"} {
		list, _ := os.ReadDir(filepath.Join(e.space.Path, filepath.FromSlash(joinPath(k, dir))))
		for _, n := range list {
			names[contract.WideKey(joinPath(dir, n.Name()))] = true
		}
	}
	return names
}

// mayBeCopy reports whether folder p, with list directly in it and in its .git, can be a part of a copy of folder k, which has
// names. One file that k has too, with the same length, is enough: a program may write the others under names of its own first,
// and somebody may have put a note there. So is a folder of which each entry is in k, and as long as there but for the one that
// is just written.
func (e *engine) mayBeCopy(p string, list []*localItem, k string, names map[string]bool) bool {
	all, short := true, 0
	for _, it := range list {
		rel := strings.TrimPrefix(it.path, p+"/")
		if !names[contract.WideKey(rel)] {
			all = false
			continue
		}
		st, err := e.lstatPath(joinPath(k, rel))
		switch {
		case err != nil || st.Kind != it.st.Kind || st.Kind == kindFile && it.st.Size > st.Size:
			all = false
		case st.Kind == kindFile && it.st.Size < st.Size:
			short++
		case st.Kind == kindFile && st.Size > 0 && tellsCopy(rel):
			return true
		}
	}
	return all && short < 2
}

// tellsCopy is false for what every repository has with the same length: a new one is no copy for its HEAD.
func tellsCopy(rel string) bool {
	return !inGit(rel) || rel == ".git/index" || rel == ".git/packed-refs"
}

// takeKept gives a walk for big files the same first question (DataTreeOptions.Kept).
func (w *dataWalk) takeKept() {
	if w.t.o.Kept == nil {
		return
	}
	w.kept = w.t.o.Kept()
	if w.t.o.New != nil && w.t.o.KeptHere != nil {
		w.private = w.t.o.KeptHere()
	}
	w.rules.kept = func(p string, isDir, _ bool) bool { return w.kept(p, isDir) == contract.KeepKept }
}

// copying reports whether folder c of d waits, as in halfCopies: it is new and can be a copy of a kept one, still without its mark. fn
// hears that nobody can say yet what is in there.
func (w *dataWalk) copying(d, c dataDir, name string) (bool, error) {
	if len(w.private) == 0 || !w.t.o.New(c.nfc) {
		return false, nil
	}
	now := time.Now
	if w.t.o.Now != nil {
		now = w.t.o.Now
	}
	at := now().UnixNano()
	last := at - int64(busyFileSync)
	for _, k := range w.private {
		if k != c.nfc {
			last = w.t.fs.lastCopied(c.name, k, last, at)
		}
	}
	if last == at-int64(busyFileSync) {
		return false, nil
	}
	w.t.left[d.name], w.t.lie = append(w.t.left[d.name], name), nil
	return true, w.fn(DataEntry{Path: c.path(), Unknown: true, Waits: time.Unix(0, last).Add(busyFileSync)})
}

func (w *dataWalk) stopping(p string) bool {
	return w.kept != nil && w.kept(p, false) == contract.KeepStopping
}

// ---------------------------------------------------------------------------------------------
// The rule comes
// ---------------------------------------------------------------------------------------------

// Keep takes the rule for path, whose entry is written (contract.Syncer).
func (s *Syncer) Keep(ctx context.Context, ns, path string, phase contract.KeepState) error {
	e := s.engine(ns)
	if e == nil {
		return unknownNamespace(ns)
	}
	if err := e.stopSending(ctx, path); err != nil {
		return err
	}
	if phase != contract.KeepKept {
		// The round that runs may bring what is missing in this very folder: it goes on.
		e.postFirst(func(context.Context) { e.takeKept() })
		return nil
	}
	e.cutRound()
	return e.callFirst(ctx, func(context.Context) error { e.takeKept(); return nil })
}

// takeKept forgets what waits for the folders that are kept by now. Their records stay.
func (e *engine) takeKept() {
	e.upRules.reset()
	e.downRules.reset()
	e.fullDue = true
	e.keeps.told = toldSigned{} // its lines name nothing of a kept folder
	if !e.keepsAny() {
		return
	}
	// Nothing goes up.
	e.pending = slices.DeleteFunc(e.pending, func(c change) bool { return e.keptPath(c.path) })
	e.behindNew = true
	for k := range e.firsts {
		if e.keptPath(k.path) {
			e.unwait(k)
			e.paid(k.path)
		}
	}
	for _, units := range []map[string]bool{e.meta.First, e.meta.Inside, e.told, e.left, e.busy, e.heldUp, e.urgent, e.urgentLater, e.stand.later, e.stand.barred, e.unreadOwed, e.asked} {
		maps.DeleteFunc(units, func(p string, _ bool) bool { return e.keptPath(p) })
	}
	maps.DeleteFunc(e.inUse, func(p string, _ heldFile) bool { return e.keptPath(p) })
	maps.DeleteFunc(e.refused, func(p string, _ refusal) bool { return e.keptPath(p) })
	maps.DeleteFunc(e.backs, func(p string, _ int64) bool { return e.keptPath(p) })
	maps.DeleteFunc(e.blocked, func(_ string, b blockedLock) bool { return e.keptPath(b.path) })
	e.keptRefresh = slices.DeleteFunc(e.keptRefresh, e.keptPath)
	for i := range e.meta.Guards {
		g := &e.meta.Guards[i]
		g.Paths = slices.DeleteFunc(slices.Clone(g.Paths), e.keptPath)
	}
	e.mu.Lock()
	owed := slices.Collect(maps.Keys(e.owed))
	unsent := slices.Collect(maps.Keys(e.unsent))
	e.mu.Unlock()
	owed, unsent = slices.DeleteFunc(owed, func(p string) bool { return !e.keptPath(p) }), slices.DeleteFunc(unsent, func(p string) bool { return !e.keptPath(p) })
	e.paid(owed...)
	e.mu.Lock()
	for _, p := range unsent {
		delete(e.unsent, p)
	}
	e.st.flushCopies = slices.DeleteFunc(e.st.flushCopies, func(p string) bool { return slices.Contains(owed, p) })
	e.mu.Unlock()
	// And nothing comes down to one that is closed.
	maps.DeleteFunc(e.deferred, func(p string, _ applyItem) bool { return e.private(p) })
	maps.DeleteFunc(e.refetch, func(p string, _ bool) bool { return e.private(p) })
	maps.DeleteFunc(e.stand.still, func(p string, _ stillName) bool { return e.private(p) })
	maps.DeleteFunc(e.noSpace, func(p string, _ bool) bool { return e.private(p) })
	maps.DeleteFunc(e.gitWait, func(p string, _ time.Time) bool { return e.private(p) })
	maps.DeleteFunc(e.meta.Reviews, func(p string, _ reviewItem) bool { return e.private(p) })
	e.metaDirty = true
	e.advanceApplied()
}

// lossKept is asked for each lost lease before it is handled: one of a kept folder is over, since nothing of the folder went up
// that would have to be undone. Of one around a kept folder that part stays as it is.
func (e *engine) lossKept(l *loss) bool {
	if !e.keepsAny() {
		return false
	}
	if l.Root != "" && e.keptPath(l.Root) {
		return true
	}
	l.Gone = slices.DeleteFunc(slices.Clone(l.Gone), e.keptPath)
	l.Other = maps.Clone(l.Other)
	maps.DeleteFunc(l.Other, func(p string, _ uint64) bool { return e.keptPath(p) })
	return false
}

// dropStopping takes out the deletes of a folder whose click is on its way and that the router does not have any more: another
// device renamed or deleted it before it was closed. Only the records go, and the folder stays here with its mark (§4). While the
// router has the folder itself, a delete in it is one like any other.
func (e *engine) dropStopping(ctx context.Context, items []applyItem) ([]applyItem, error) {
	if !e.keepsAny() {
		return items, nil
	}
	left := items[:0:0]
	for _, it := range items {
		folder := ""
		if it.op == contract.OpDelete && !e.lifts(it.path) {
			folder = e.keptAt(it.path, contract.KeepStopping)
		}
		if folder != "" {
			head := max(e.headSeq(), it.seq)
			there, known := e.theirs[folder]
			if !known || there.head != head { // it can only change with a commit
				en, err := e.indexEntry(ctx, folder)
				if err != nil {
					return nil, err
				}
				there = folderThere{en != nil && en.Kind == contract.EntryDir, head}
				if e.theirs == nil {
					e.theirs = map[string]folderThere{}
				}
				e.theirs[folder] = there
			}
			if !there.is {
				delete(e.deferred, it.path)
				e.delRec(it.path)
				e.took(it)
				e.forgetFormer(it.path)
				continue
			}
		}
		left = append(left, it)
	}
	return left, nil
}

// noteTwins notes for which kept folders others have a project of the same name: nothing of it comes here, and no request may ask
// the router for the name (SameName).
func (e *engine) noteTwins(items []applyItem) {
	if !e.keepsAny() {
		return
	}
	for _, it := range items {
		if it.op == contract.OpDelete {
			for twin := range e.meta.Twins {
				if isUnder(twin, contract.WideKey(it.path)) {
					delete(e.meta.Twins, twin)
					e.metaDirty = true
				}
			}
		} else if twin := contract.WideKey(e.keptAt(it.path, contract.KeepKept)); twin != "" && !e.meta.Twins[twin] {
			if e.meta.Twins == nil {
				e.meta.Twins = map[string]bool{}
			}
			e.meta.Twins[twin], e.metaDirty = true, true
		}
	}
}

// SameName says whether others sync a project at the path of a folder that is kept here, as far as what came since tells it.
func (s *Syncer) SameName(ns, path string) bool {
	e := s.engine(ns)
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.twins[contract.WideKey(path)]
}

// ---------------------------------------------------------------------------------------------
// What the click asks
// ---------------------------------------------------------------------------------------------

// Settle pulls ns to the router's head, and finds out what became of a commit whose answer was lost (contract.Syncer).
func (s *Syncer) Settle(ctx context.Context, ns string) (int64, error) {
	e := s.engine(ns)
	if e == nil {
		return 0, unknownNamespace(ns)
	}
	// No round is ended for it: a first copy that goes up gives way by itself, and what comes down may be this very folder.
	seq := make(chan int64, 1)
	err := e.callFirst(ctx, func(ctx context.Context) error {
		if err := e.reachRoot(ctx); err != nil {
			return err
		}
		if err := e.pullNow(ctx); err != nil {
			return err
		}
		if e.unsureKept() { // it may still be on its way to the router
			if err := pause(ctx, e.clock(), contract.ReconnectBaseMs*time.Millisecond); err != nil {
				return err
			}
			if err := e.pullNow(ctx); err != nil {
				return err
			}
			if e.unsureKept() {
				e.unsure = sentCommit{}
			}
		}
		seq <- e.feedPos
		return nil
	})
	return received(seq), err
}

func pause(ctx context.Context, c contract.Clock, d time.Duration) error {
	t := c.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// reachRoot makes sure of the folder and of its first copy.
func (e *engine) reachRoot(ctx context.Context) error {
	if err := e.checkActive(); err != nil {
		return err
	}
	if err := e.ensureRoot(); err != nil {
		return err
	}
	e.upRules.reset()
	e.downRules.reset()
	if e.meta.Materialized {
		return nil
	}
	return e.materialize(ctx)
}

func (e *engine) pullNow(ctx context.Context) error {
	e.pullForced = true
	return e.pull(ctx)
}

func (e *engine) unsureKept() bool {
	return slices.ContainsFunc(e.unsure.batch, func(c change) bool { return e.keptPath(c.path) })
}

// noteKept says for AtRouter and Coming what the records do not (publish).
func (e *engine) noteKept() {
	if e.space.Kept == nil {
		return
	}
	var wait []string
	for p, it := range e.deferred {
		if it.op != contract.OpDelete {
			wait = append(wait, p)
		}
	}
	wait = slices.AppendSeq(slices.AppendSeq(wait, maps.Keys(e.refetch)), maps.Keys(e.stand.still))
	for p, rule := range e.toLand { // a result that is in the hub and waits here; one that can never land is not waited for
		if slices.Contains([]string{"", contract.ResultBusy, "in_use", "disk_full"}, rule) {
			wait = append(wait, p)
		}
	}
	at := slices.AppendSeq(slices.Clone(wait), maps.Keys(e.meta.Reviews))
	at = append(at, e.warnedKeys(contract.WarnUnsafePath)...)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.toWait, e.atHub, e.filled, e.twins = wait, at, e.meta.Materialized, maps.Clone(e.meta.Twins)
}

// below tells which paths are at or below folder on this disk: names that differ only in the case of their letters are one
// unless two folders have them. No request names a folder for such a doubt.
func (e *engine) below(folder string) func(p string) bool {
	key, depth, same := contract.WideKey(folder), strings.Count(folder, "/")+1, map[string]bool{}
	abs := func(p string) string { return filepath.Join(e.root, filepath.FromSlash(p)) }
	return func(p string) bool {
		if isUnder(p, folder) {
			return true
		}
		parts := strings.SplitN(p, "/", depth+1)
		if len(parts) < depth {
			return false
		}
		head := strings.Join(parts[:depth], "/")
		is, known := same[head]
		if !known {
			if is = contract.WideKey(head) == key; is {
				a, err := os.Lstat(abs(head))
				b, err2 := os.Lstat(abs(folder))
				is = err != nil || err2 != nil || os.SameFile(a, b)
			}
			same[head] = is
		}
		return is
	}
}

// AtRouter says whether the router has a file at or below path, as far as Settle read (contract.Syncer).
func (s *Syncer) AtRouter(ns, path string) bool {
	e := s.engine(ns)
	if e == nil || path == "" {
		return false
	}
	in := e.below(path)
	e.mu.Lock()
	at := e.atHub
	e.mu.Unlock()
	if slices.ContainsFunc(at, in) {
		return true
	}
	e.recMu.RLock()
	defer e.recMu.RUnlock()
	for p, r := range e.recs {
		if r.remote() && in(p) {
			return true
		}
	}
	for p := range e.bigs {
		if in(p) {
			return true
		}
	}
	return false
}

// Coming says whether something at or below path is on its way here (contract.Syncer). What cannot come does not count: a name
// that this disk cannot hold, and a big file of which there is only the record.
func (s *Syncer) Coming(ns, path string) bool {
	e := s.engine(ns)
	if e == nil || path == "" {
		return false
	}
	e.mu.Lock()
	wait, all := e.toWait, !e.filled || e.head > e.feedSaid || e.st.toCome > 0
	e.mu.Unlock()
	return all || slices.ContainsFunc(wait, e.below(path))
}

// ---------------------------------------------------------------------------------------------
// The rule goes
// ---------------------------------------------------------------------------------------------

// Lift takes the rule away (contract.Syncer, keep-here.md §7). Only what somebody deleted at the router leaves this disk.
func (s *Syncer) Lift(ctx context.Context, ns string, l contract.Lift) error {
	e := s.engine(ns)
	if e == nil {
		return unknownNamespace(ns)
	}
	e.cutRound()
	return e.callFirst(ctx, func(ctx context.Context) error { return e.lift(ctx, l) })
}

func (e *engine) lift(ctx context.Context, l contract.Lift) error {
	var roots []string
	for _, p := range append([]string{l.Path, l.HubPath}, l.Was...) {
		if p != "" && !slices.Contains(roots, p) {
			roots = append(roots, p)
		}
	}
	e.keepAgain()
	if slices.ContainsFunc(roots, func(p string) bool { return e.keepOf(p, true) == contract.KeepKept }) {
		if err := e.reachRoot(ctx); err != nil {
			return err
		}
		if err := e.compare(ctx, l, roots); err != nil {
			e.lifting = nil
			e.takeKept() // nothing that the comparison left waits for a folder that is still kept
			return err
		}
		// Before the marks go: with the old records a start after a crash would send deletes for what is not here.
		if e.persist(); e.metaDirty || len(e.dirtyRecs) > 0 {
			e.lifting = nil
			e.takeKept()
			return contract.NewError(contract.CodeUnavailable, "sync: what was compared could not be written down")
		}
	}
	err := l.Drop()
	e.lifting = nil
	if err != nil {
		e.takeKept()
		return err
	}
	e.upRules.reset()
	e.downRules.reset()
	for _, root := range roots {
		if key := contract.WideKey(root); e.meta.Twins[key] {
			delete(e.meta.Twins, key)
			e.metaDirty = true
		}
	}
	for k, b := range e.blocked {
		if underAny(b.path, roots) {
			e.unblock(k, b)
		}
	}
	if e.signs() && e.laptop() {
		if err := e.stamps.folderOpened(e.nowMs()); err != nil {
			return err
		}
		e.keeps.at = time.Time{}
	}
	e.fullDue = true
	e.signal()
	return nil
}

// compare brings the records of roots to what the router has, while the folder is still kept. What was deleted there since this
// device knew it goes here too, as any delete of another device; of what the router's history does not say that, only the record
// goes. A file that is gone here comes again, but for one that its owner deleted, or moved, in the folder that this very click
// opened.
func (e *engine) compare(ctx context.Context, l contract.Lift, roots []string) error {
	theirs, deleted := map[string]*contract.Entry{}, map[string]*contract.SignedGone{}
	var asked []string
	for _, root := range roots {
		if r := e.recs[root]; r.observed() && e.away(root, r.Local) {
			return contract.NewError(contract.CodeUnavailable, "sync: the drive with this folder is not connected")
		}
		if root != l.Path && root != l.HubPath && !e.routerHad(root) {
			continue // an old name that the router never heard
		}
		if err := e.indexBelow(ctx, root, l.Still, theirs, deleted); err != nil {
			return err
		}
		asked = append(asked, root)
	}
	if err := e.opened(ctx, l, theirs, deleted); err != nil {
		return err
	}
	e.lifting = &lifting{roots: roots, still: l.Still}
	e.upRules.reset()
	e.downRules.reset()
	stays := func(p string) bool { return !underAny(p, roots) || l.Still != nil && l.Still(p) }
	gone := map[string]bool{} // the roots that are not on this disk
	for _, root := range roots {
		st, err := e.lstatPath(root)
		if err != nil {
			return err
		}
		gone[root] = st.Kind == kindNone
	}
	var mine []string // where what is gone counts as the owner's delete, or move
	if l.Own && !gone[l.Path] {
		for _, root := range roots {
			whole, ok := keephere.WholeOf(e.space.Path, root)
			if root == l.Path || root == l.HubPath || ok && whole == l.Path { // a worktree beside the folder
				mine = append(mine, root)
			}
		}
	}
	// Somebody opened the folder on another computer and deleted all of it there: what its owner takes back here goes up like a
	// new one.
	anew := l.HubPath == "" && !gone[l.Path]
	for p := range theirs {
		anew = anew && !isUnder(p, l.Path)
	}
	var forget []string
	missing := map[string]bool{} // at the router, which this device knows there
	for p, r := range e.recs {
		switch {
		case stays(p) || r.observed() && e.away(p, r.Local):
		case theirs[p] == nil && r.remote() && !(anew && isUnder(p, l.Path)):
			missing[p] = true
		case theirs[p] == nil:
			forget = append(forget, p)
		case r.observed() && !underAny(p, mine):
			st, err := e.lstatPath(p)
			if err != nil {
				return err
			}
			if st.Kind == kindNone {
				forget = append(forget, p)
			}
		}
	}
	var items []applyItem
	if e.signs() { // what is only missing goes up again as new
		for p := range missing {
			if deleted[p] != nil {
				items = append(items, applyItem{path: p, op: contract.OpDelete, refetch: true, signedItem: signedItem{signed: &deleted[p].Signed, now: true}})
				delete(missing, p)
			}
		}
	} else {
		var err error
		if items, err = e.deletedThere(ctx, asked, missing); err != nil {
			return err
		}
	}
	for _, p := range slices.AppendSeq(forget, maps.Keys(missing)) {
		e.delRec(p)
		e.forgetFormer(p)
	}
	for p, en := range theirs {
		if r := e.recs[p]; stays(p) || r.remote() && (r.Version >= en.Version && !e.signs() || e.signs() && e.isKnown(en)) {
			continue
		}
		op := contract.OpPut
		if en.Kind == contract.EntryDir {
			op = contract.OpMkdir
		}
		items = append(items, applyItem{seq: en.Version, path: p, op: op, entry: en, writer: en.DeviceID, refetch: true, signedItem: signedItem{now: true}})
	}
	slices.SortFunc(items, func(a, b applyItem) int { return strings.Compare(a.path, b.path) })
	return e.applyItems(ctx, items)
}

// routerHad reports whether a record at or below folder has a version of the router.
func (e *engine) routerHad(folder string) bool {
	for p, r := range e.recs {
		if r.remote() && isUnder(p, folder) {
			return true
		}
	}
	return false
}

// deletedThere takes out of missing what was deleted at the router since this device knew it, as far as the router's history
// says it, and returns these deletes.
func (e *engine) deletedThere(ctx context.Context, roots []string, missing map[string]bool) (items []applyItem, err error) {
	writers := map[int64]string{}
	for _, root := range roots {
		for cursor := ""; len(missing) > 0; {
			cctx, cancel := context.WithTimeout(ctx, opTimeout)
			page, err := e.s.deps.Storage.Deleted(cctx, e.ns, contract.DeletedOptions{Prefix: root, Cursor: cursor, Limit: contract.PageMax})
			cancel()
			if err != nil {
				return nil, err
			}
			for _, d := range page.Items {
				if !missing[d.Path] || d.DeletedSeq <= e.recs[d.Path].Version {
					continue
				}
				writer := contract.IDPrefixDevice // the list has no id, and an unknown device counts as a machine
				if e.laptop() && contract.IsProtectedFold(d.Path, e.ruleFold()) {
					if writer, err = e.writerOf(ctx, d.DeletedSeq, writers); err != nil {
						return nil, err
					}
				}
				delete(missing, d.Path)
				items = append(items, applyItem{seq: d.DeletedSeq, path: d.Path, op: contract.OpDelete, writer: writer, refetch: true})
			}
			if page.NextCursor == nil || *page.NextCursor == "" || len(page.Items) == 0 {
				break
			}
			cursor = *page.NextCursor
		}
	}
	return items, nil
}

// writerOf is the writer of commit seq, as far as the feed still says it.
func (e *engine) writerOf(ctx context.Context, seq int64, known map[int64]string) (string, error) {
	if w := known[seq]; w != "" {
		return w, nil
	}
	page, err := e.hubChanges(ctx, seq-1, contract.ChangesOptions{Limit: 1})
	if err != nil && !contract.IsCode(err, contract.CodeFeedExpired) {
		return "", err
	}
	known[seq] = contract.IDPrefixDevice
	if err == nil && len(page.Changes) > 0 && page.Changes[0].Seq == seq {
		known[seq] = page.Changes[0].DeviceID
	}
	return known[seq], nil
}

// The index and the feed, as every part of the engine asks for them.

func (e *engine) hubIndex(ctx context.Context, o contract.IndexOptions) (contract.IndexPage, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	page, err := e.s.deps.Storage.Index(ctx, e.ns, o)
	return page, cmp.Or(err, e.knowsKept(page.Kept))
}

func (e *engine) hubChanges(ctx context.Context, since int64, o contract.ChangesOptions) (contract.ChangesPage, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	page, err := e.s.deps.Storage.Changes(ctx, e.ns, since, o)
	return page, cmp.Or(err, e.knowsKept(page.Kept))
}

// knowsKept refuses a page that leaves out a closed folder of which this server has no entry yet (keep-here.md §6): what is missing there
// would look deleted, and the position would pass changes that nobody saw. The entry comes in a moment, and the page is asked for again.
func (e *engine) knowsKept(kept []string) error {
	for _, p := range kept {
		if e.keepOf(p, true) != contract.KeepKept {
			return contract.NewError(contract.CodeUnavailable, "sync: a folder is kept on one computer now, and this server's list does not have it yet")
		}
	}
	return nil
}

// indexBelow adds the router's entries at and below root, and its signed deletes there. still: what another entry keeps, too.
func (e *engine) indexBelow(ctx context.Context, root string, still func(p string) bool, to map[string]*contract.Entry, gone map[string]*contract.SignedGone) error {
	for cursor := ""; ; {
		page, err := e.hubIndex(ctx, contract.IndexOptions{Prefix: root, Cursor: cursor, Limit: contract.PageMax})
		if err != nil {
			return err
		}
		for _, p := range page.Kept { // the answer leaves it out, and it would look deleted
			at, folder := contract.WideKey(p), contract.WideKey(root)
			if (isUnder(folder, at) || isUnder(at, folder)) && (still == nil || !still(p)) {
				return contract.NewError(contract.CodeUnavailable, "sync: this folder, or one in it or around it, was closed again")
			}
		}
		for i := range page.Entries {
			if en := &page.Entries[i]; isUnder(en.Path, root) {
				to[en.Path] = en
			}
		}
		for i := range page.Gone {
			if g := &page.Gone[i]; isUnder(g.Path, root) {
				gone[g.Path] = g
			}
		}
		if cursor, err = nextPage(cursor, page.NextCursor); err != nil || cursor == "" {
			return err
		}
	}
}

// ---------------------------------------------------------------------------------------------
// What others hear
// ---------------------------------------------------------------------------------------------

// hides tells which paths no answer names; nil: all may be named. For any goroutine.
func (e *engine) hides() func(p string) bool {
	if e.space.Kept == nil {
		return nil
	}
	if l := e.kept(); l != nil && !l.Any(e.ns) {
		return nil
	}
	look := e.space.Look()
	return func(p string) bool { return look(strings.TrimSuffix(p, "/"), true) != contract.KeepNone }
}

func (e *engine) shown(paths []string) []string {
	if hides := e.hides(); hides != nil {
		return slices.DeleteFunc(paths, hides)
	}
	return paths
}

func (e *engine) shownFiles(files []contract.UnsentFile) []contract.UnsentFile {
	if hides := e.hides(); hides != nil {
		return slices.DeleteFunc(files, func(f contract.UnsentFile) bool { return hides(f.Path) })
	}
	return files
}

func (e *engine) shownStatus(st contract.NamespaceSyncStatus) contract.NamespaceSyncStatus {
	hides := e.hides()
	if hides == nil {
		return st
	}
	if n := len(st.Problems); n > 0 {
		st.Problems = slices.DeleteFunc(st.Problems, func(p contract.SyncProblem) bool { return hides(p.Path) })
		if left := *st.ProblemCount - int64(n-len(st.Problems)); left > 0 {
			st.ProblemCount = &left
		} else {
			st.Problems, st.ProblemCount = nil, nil
		}
	}
	st.LastError = shownError(st.LastError, hides)
	return st
}

func shownError(err *contract.ErrorBody, hides func(string) bool) *contract.ErrorBody {
	if err != nil {
		if p, _ := err.Details["path"].(string); p != "" && hides(p) {
			return nil
		}
	}
	return err
}

func (e *engine) shownReport(r SpaceReport) SpaceReport {
	hides := e.hides()
	if hides == nil {
		return r
	}
	r.LastError = shownError(r.LastError, hides)
	// A click waits for what is to be reviewed in its folder, so this computer's own list shows it. No message is made from it.
	look := e.space.Look()
	r.Reviews = slices.DeleteFunc(r.Reviews, func(i ReviewItem) bool { return look(i.Path, true) == contract.KeepKept })
	var warnings []contract.Warning
	for _, w := range r.Warnings {
		at, _ := w.Details["path"].(string)
		if at == "" {
			at, _ = w.Details["cwd"].(string)
		}
		if at != "" && hides(at) {
			continue
		}
		if names, _ := w.Details["kept"].([]string); slices.ContainsFunc(names, hides) {
			continue // its text has them too
		}
		if paths, _ := w.Details["paths"].([]string); slices.ContainsFunc(paths, hides) {
			if paths = slices.DeleteFunc(slices.Clone(paths), hides); len(paths) == 0 {
				continue
			}
			w.Details = maps.Clone(w.Details)
			w.Details["paths"] = paths
		}
		warnings = append(warnings, w)
	}
	r.Warnings = warnings
	return r
}

// Unit is a project of the linked folder that syncs, for the list on the computer itself.
type Unit struct {
	Path string
	// UsedAt is the time of its newest file, in ms.
	UsedAt int64
	// Coming: its first copy, or something else of it, is not whole on both sides.
	Coming bool
}

// Units are the outermost folders with a .git, a worktree as the repository that it belongs to, and else the folders directly
// below the linked one; those of a linked folder that is a repository itself are only a part of that. The kept ones are left out.
func (s *Syncer) Units(ns string) []Unit {
	e := s.engine(ns)
	if e == nil {
		return nil
	}
	units := map[string]Unit{}
	add := func(u Unit) {
		was := units[u.Path]
		units[u.Path] = Unit{u.Path, max(was.UsedAt, u.UsedAt), was.Coming || u.Coming}
	}
	e.mu.Lock()
	for p := range e.st.behind {
		add(Unit{Path: p, Coming: true})
	}
	wait := e.toWait
	e.mu.Unlock()
	e.recMu.RLock()
	in := projects{nil, nil, func(dir string) bool { return e.recs[joinPath(dir, ".git")] != nil }, map[string]bool{}}
	for p, r := range e.recs {
		if r.Kind == contract.EntryDir {
			continue
		}
		u := Unit{Path: in.around(p, false)}
		if r.Local.Kind == kindFile {
			u.UsedAt = r.Local.MtimeNs / int64(time.Millisecond)
		}
		add(u)
	}
	for _, p := range wait {
		if u, is := units[in.around(p, false)]; is {
			u.Coming = true
			add(u)
		}
	}
	e.recMu.RUnlock()
	parts := units
	units = map[string]Unit{}
	for p, u := range parts {
		switch whole, ok := keephere.WholeOf(e.space.Path, p); {
		case whole == "": // the linked folder itself, or what belongs to it
		case ok:
			u.Path = whole
			fallthrough
		default:
			add(u)
		}
	}
	hides := e.hides()
	var out []Unit
	for _, p := range slices.Sorted(maps.Keys(units)) {
		if hides == nil || !hides(p) {
			out = append(out, units[p])
		}
	}
	return out
}
