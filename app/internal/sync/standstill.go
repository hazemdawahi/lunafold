package sync

import (
	"context"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A project stands still while a command that another computer started here keeps its files (state.md §8.4, jobs.md §13.11). What
// changed elsewhere waits by its name (still), and nothing of the sync writes there. What changes on this disk goes up as ever, but
// for what the others changed too, and for what belongs to it.

// stillness is what the engine knows of the projects that stand still. Only its goroutine uses it, but for the last two.
type stillness struct {
	// still are the names that wait for a command. They are saved with the position (persist).
	still map[string]stillName
	// barred are paths that the router refused for what the others have above them, below them or in another spelling. In memory only:
	// after a restart it refuses them once more.
	barred map[string]bool
	// later are paths to look at again at laterAt (retryLater).
	later   map[string]bool
	laterAt time.Time
	// wrote says who changed a name that is let in now. The index knows no writer of a delete (fetchPaths).
	wrote map[string]string
	// unread are names that are let in now, or that waited when this program started, until the feed was read once: it can still bring steps of
	// them that were not shown here (usePath).
	unread map[string]bool
	// git are the roots in whose .git folders something waits (gitWaits). nil: work it out anew.
	git map[string]bool
	// door is the one path that is written all the same (giveFile).
	door string

	// roots: nil when nothing stands still. The writers of localFS ask it from other goroutines.
	roots atomic.Pointer[standRoots]
	// fold is how names compare here (ruleFold), for those goroutines too.
	fold atomic.Uint32
	// waits are the names of still, sorted, as the others see them; engine.mu guards it.
	waits []waitName
}

// stillName is the newest change of a name that waits.
type stillName struct {
	seq    int64  // 0: a restart knows the name only
	writer string // "" as above
	force  bool   // applyItem.force
	file   bool   // a file or a symlink comes there
	place  bool   // it waits for its place, beside the project (placeStill)
}

type waitName struct{ path, key string }

// standRoots are the folders that stand still.
type standRoots struct {
	by   map[string][]string // a command's folder → the project around it, and the repository of a worktree
	keys []string            // of all of them
	fold contract.RuleFold
}

func (s *standRoots) key(p string) string {
	if s.fold == contract.FoldNone {
		return p
	}
	return ignoreKey(p, s.fold)
}

// at reports whether p is in a project that stands still. above: p is a folder above one.
func (s *standRoots) at(p string) bool {
	if s == nil {
		return false
	}
	k := s.key(p)
	return slices.ContainsFunc(s.keys, func(root string) bool { return isUnder(k, root) })
}

func (s *standRoots) above(p string) bool {
	if s == nil {
		return false
	}
	k := s.key(p)
	return slices.ContainsFunc(s.keys, func(root string) bool { return root != k && isUnder(root, k) })
}

// isStill reports whether p is in a project that stands still.
func (e *engine) isStill(p string) bool { return e.stand.roots.Load().at(p) }

// refusesStill is what the writers of localFS ask: rel is a name on the disk. moves: a folder of that name would go, with all in it.
func (e *engine) refusesStill(rel string, moves bool) bool {
	s := e.stand.roots.Load()
	return s != nil && rel != e.stand.door && (s.at(nfc(rel)) || moves && s.above(nfc(rel)))
}

// ProjectRoots are the folders that stand still for a command in folder: the outermost folder with a .git around it, the linked
// folder only when no other has one, and without any the folder directly below the linked one. When that .git is the file of a
// worktree, the project of its repository too. root is the linked folder. It reads the disk by itself, so any goroutine may ask.
func ProjectRoots(root, folder string) []string {
	at := projectAt(root, folder)
	roots := []string{at}
	dir, ok := worktreeOf(filepath.Join(root, filepath.FromSlash(at)))
	if !ok {
		return roots
	}
	for _, in := range []string{root, resolved(root)} {
		for _, d := range []string{dir, resolved(dir)} {
			p, inside := below(in, d, true)
			if !inside {
				continue
			}
			repo, _, is := gitDirOf(p)
			if !is {
				repo, _, _ = strings.Cut(p, "/worktrees/") // a bare repository
			}
			if repo = projectAt(root, parentOf(repo)); !slices.Contains(roots, repo) {
				roots = append(roots, repo)
			}
			return roots
		}
	}
	return roots
}

func projectAt(root, folder string) string {
	hasGit := func(p string) bool {
		_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p), ".git"))
		return err == nil
	}
	first, _, _ := strings.Cut(folder, "/")
	for at, rest := "", folder; rest != ""; {
		var seg string
		seg, rest, _ = strings.Cut(rest, "/")
		if at = joinPath(at, seg); hasGit(at) {
			return at
		}
	}
	if hasGit("") {
		return ""
	}
	return first
}

// worktreeOf is the folder that the file .git in dir names. false: there is none, or it is a folder.
func worktreeOf(dir string) (string, bool) {
	name := filepath.Join(dir, ".git")
	if st, err := os.Lstat(name); err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	f, err := os.Open(name)
	if err != nil {
		return "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4*contract.PathMaxBytes))
	line, _, _ := strings.Cut(string(data), "\n")
	to, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
	if err != nil || !ok {
		return "", false
	}
	if to = filepath.FromSlash(strings.TrimSpace(to)); !filepath.IsAbs(to) && !strings.HasPrefix(to, string(filepath.Separator)) {
		to = filepath.Join(dir, to)
	}
	return filepath.Clean(to), true
}

// heldFolder is a folder of SyncDeps.Held as a space path.
func heldFolder(p string) string {
	if p = path.Clean(nfc(filepath.ToSlash(p))); p == "." {
		return ""
	}
	return p
}

// askStill asks which commands keep their files. It runs at the beginning of each round, and whenever Hold does. What waited for a
// command that is named no more is let in by the round that runs or the next one. While a first copy is made nothing stands still.
func (e *engine) askStill() {
	ask := e.s.deps.Held
	if ask == nil || e.fs == nil {
		return
	}
	was, fold := e.stand.roots.Load(), e.ruleFold()
	e.stand.fold.Store(uint32(fold))
	var now *standRoots
	if e.meta.Materialized {
		for _, folder := range ask(e.ns) {
			if folder = heldFolder(folder); now == nil {
				now = &standRoots{by: map[string][]string{}, fold: fold}
			} else if now.by[folder] != nil {
				continue
			}
			var roots []string
			if was != nil {
				roots = was.by[folder] // as they were when it was named first
			}
			if roots == nil {
				roots = ProjectRoots(e.root, folder)
			}
			now.by[folder] = roots
			for _, r := range roots {
				now.keys = append(now.keys, now.key(r))
			}
		}
	}
	e.fs.still = e.refusesStill
	e.stand.roots.Store(now)
	e.stand.git = nil
	if was != nil {
		for folder := range was.by {
			if now == nil || now.by[folder] == nil {
				e.letIn(now)
				break
			}
		}
	}
	if now == nil {
		return
	}
	for p, force := range e.refetch { // after a restart, or since a round queued it
		if now.at(p) {
			e.waitStill(p, stillName{force: force})
		}
	}
	var wait []applyItem
	for p, it := range e.deferred {
		if now.at(p) {
			wait = append(wait, it)
		}
	}
	if err := e.countStill(wait); err != nil {
		e.log.Warn("what waits for a command could not be written down", "err", err)
		wait = nil // they wait as they did until the next round
	}
	for _, it := range wait {
		e.waitStill(it.path, stillOf(it))
	}
	if len(e.stand.later) > 0 && !e.clock().Now().Before(e.stand.laterAt) {
		maps.Copy(e.urgent, e.stand.later)
		clear(e.stand.later)
		e.stand.laterAt = time.Time{}
	}
}

// letIn has what waited for a command that ended fetched, and the whole folder looked at. now: what stands still from here on.
func (e *engine) letIn(now *standRoots) {
	n := 0
	for p, s := range e.stand.still {
		if !s.place && (now.at(p) || now.above(p)) {
			continue
		}
		e.refetch[p] = e.refetch[p] || s.force
		if s.writer != "" {
			e.stand.wrote[p] = s.writer
		}
		e.stand.unread[p] = true
		delete(e.stand.still, p)
		n++
	}
	clear(e.stand.barred)
	clear(e.stand.later)
	e.stand.git, e.stand.laterAt = nil, time.Time{}
	e.fullDue, e.pullForced = true, true
	e.advanceApplied()
	e.log.Info("a command ended, and what changed elsewhere comes in", "changes", n)
}

func stillOf(it applyItem) stillName {
	return stillName{seq: it.seq, writer: it.writer, force: it.force, file: it.op != contract.OpDelete && !it.isDir()}
}

// waitStill puts a name on the list of what waits for a command, and off every other one.
func (e *engine) waitStill(p string, s stillName) {
	if old, waits := e.stand.still[p]; waits {
		if force := old.force || s.force; old.seq > s.seq {
			s = old
			s.force = force
		} else {
			s.force = force
		}
	}
	e.stand.still[p], e.stand.git = s, nil
	delete(e.deferred, p)
	delete(e.refetch, p)
	delete(e.noSpace, p)
}

// stillCame ends the wait of a name whose version, or a newer one, is recorded here now.
func (e *engine) stillCame(p string, version int64) {
	if s, waits := e.stand.still[p]; waits && s.seq > 0 && version >= s.seq {
		delete(e.stand.still, p)
		e.stand.git = nil
	}
}

// shareStill shows the other goroutines what waits. The caller holds mu.
func (e *engine) shareStill() {
	s := e.stand.roots.Load()
	if len(e.stand.still) == 0 || s == nil {
		e.stand.waits = nil
		return
	}
	if len(e.stand.waits) == len(e.stand.still) && !slices.ContainsFunc(e.stand.waits, func(w waitName) bool { _, waits := e.stand.still[w.path]; return !waits }) {
		return
	}
	names := make([]waitName, 0, len(e.stand.still))
	for _, p := range slices.Sorted(maps.Keys(e.stand.still)) {
		names = append(names, waitName{p, s.key(p)})
	}
	e.stand.waits = names
}

// leaveStill takes out of items what waits for a command: every change at or below a project that stands still, one that would delete
// a folder above it or put a file in its place, and one that finds its place only after such a change. A change that brings
// nothing new does not wait.
func (e *engine) leaveStill(items []applyItem) []applyItem {
	s := e.stand.roots.Load()
	if s == nil || len(items) == 0 {
		return items
	}
	items = slices.DeleteFunc(slices.Clone(items), func(it applyItem) bool {
		if it.path == "" {
			return false
		}
		if _, waits := e.stand.still[it.path]; !waits && !s.at(it.path) && !(s.above(it.path) && !it.isDir()) {
			return false
		}
		if known, here := e.knownStill(it); known {
			return here
		}
		e.waitStill(it.path, stillOf(it))
		return true
	})
	f := e.diskFold()
	if f == contract.FoldNone || len(items) == 0 || len(e.stand.still) == 0 {
		return items
	}
	at := map[string]string{} // the spelling that waits, by its key; one that waits for its place itself stands for all in it
	for p, n := range e.stand.still {
		if k := ignoreKey(p, f); n.place || at[k] == "" || !e.stand.still[at[k]].place {
			at[k] = p
		}
	}
	return slices.DeleteFunc(items, func(it applyItem) bool {
		for a := it.path; a != ""; a = parentOf(a) {
			if q := at[ignoreKey(a, f)]; q != "" && (q != a || e.stand.still[q].place) {
				n := stillOf(it)
				n.place = true
				e.waitStill(it.path, n)
				at[ignoreKey(it.path, f)] = it.path
				return true
			}
		}
		return false
	})
}

// knownStill reports whether the change it brings nothing new to a project that stands still. here: there is nothing left to do for it.
func (e *engine) knownStill(it applyItem) (known, here bool) {
	r := e.recs[it.path]
	if it.op == contract.OpDelete {
		if r == nil { // what waited there is gone again, and never was on this disk
			e.took(it)
			delete(e.stand.still, it.path)
			e.stand.git = nil
			return true, true
		}
		if r.Version >= it.seq && !it.refetch && !e.signs() {
			return true, false
		}
		// This device's own delete takes nothing away: what is there by now came later (applyDelete).
		st, err := e.lstatPath(it.path)
		return it.writer == e.deviceID() && err == nil && !(r.observed() && unchanged(st, r.Local)), false
	}
	if it.writer == e.deviceID() {
		e.landed(it) // the answer to it was lost, and the same bytes are here
		r = e.recs[it.path]
	}
	if it.entry == nil || r == nil || r.Version < it.seq || e.signs() && !it.trusted && !it.know { // what is new says the door, and no number
		return false, false
	}
	return !it.refetch || r.observed() && !it.force, it.refetch
}

// waitsStill reports whether the change c stays on this disk until the command ends: the others changed the same path, a file of
// theirs comes above it, the router refused its place, or it belongs to a .git of which something waits.
func (e *engine) waitsStill(c change) bool {
	object := false
	if repo, _ := objectsOf(c.path); repo != "" {
		object = c.op != contract.OpDelete
	}
	if c.op == contract.OpDelete && e.signs() { // the deletes in a folder go one by one: they wait with that of the folder
		for a := parentOf(c.path); a != ""; a = parentOf(a) {
			if _, waits := e.stand.still[a]; waits {
				return true
			}
		}
	}
	return e.pathWaits(c.path, object) && !e.followsBranch(c)
}

func (e *engine) pathWaits(p string, object bool) bool {
	s := e.stand.roots.Load()
	if s == nil {
		return false
	}
	has := func(q string) bool { _, waits := e.stand.still[q]; return waits }
	if db := e.dbFor(p); has(p) || has(db) || e.ofDB(p) && has(walOf(db)) {
		return true // a database and its -wal are of one moment (state.md §8.3)
	}
	for a := p; a != ""; a = parentOf(a) {
		if e.stand.barred[a] || a != p && e.stand.still[a].file {
			return true
		}
	}
	if _, _, git := gitDirOf(p); !git || object {
		return false
	}
	if e.stand.git == nil {
		e.stand.git = map[string]bool{}
		for q := range e.stand.still {
			if _, _, git := gitDirOf(q); git {
				for _, root := range s.keys {
					e.stand.git[root] = e.stand.git[root] || isUnder(s.key(q), root)
				}
			}
		}
	}
	k := s.key(p)
	return slices.ContainsFunc(s.keys, func(root string) bool { return e.stand.git[root] && isUnder(k, root) })
}

// followsBranch reports an index that has to go after the HEAD or the branch that this device sent already: another device's index
// came between the two, and beside that one the next commit there would undo what was committed here (checkedOutBy).
func (e *engine) followsBranch(c change) bool {
	_, inner, _ := gitDirOf(c.path)
	if c.op != contract.OpPut || !isIndex(inner) {
		return false
	}
	since := int64(0) // of the index that both had: a second try has a newer base already (gitConflict)
	if r := e.recs[c.path]; r.remote() {
		since = r.Version
	}
	head, went := joinPath(parentOf(c.path), "HEAD"), false
	files := []string{head}
	if ref, ok := strings.CutPrefix(e.headOf(parentOf(c.path)), "ref: "); ok {
		files = append(files, joinPath(e.repoIn(c.path), ref))
	}
	for _, p := range files {
		data, err := e.fs.readFile(e.localPath(p), maxRefBytes)
		r := e.recs[p]
		_, waits := e.stand.still[p]
		if waits || err != nil && !isNotExist(err) || len(data) > 0 && !(r.remote() && r.ContentID == digestBytes(data).ContentID) {
			return false // the others moved it too, or it waits here itself
		}
		went = went || r.remote() && r.Writer == e.deviceID() && r.Version > since
	}
	return went
}

// withoutStill takes out of batch what has to wait by now: a pull, or an answer of the router, can come between the look at the disk
// and each of its commits.
func (e *engine) withoutStill(batch []change) []change {
	if e.stand.roots.Load() == nil {
		return batch
	}
	n := len(batch)
	batch = slices.DeleteFunc(slices.Clone(batch), func(c change) bool {
		waits := e.waitsStill(c)
		if waits {
			e.putBack(c)
		}
		return waits
	})
	if len(batch) < n {
		e.mu.Lock()
		e.noteCommand()
		e.mu.Unlock()
	}
	return batch
}

// noteCommand marks the files of Syncer.Unsent that wait for a command. The caller holds mu.
func (e *engine) noteCommand() {
	if e.stand.roots.Load() == nil {
		return
	}
	for p, f := range e.unsent {
		if !f.Command && !f.Held && e.waitsStill(change{path: strings.TrimSuffix(p, "/"), op: contract.OpPut}) {
			f.Command = true
			e.unsent[p] = f
		}
	}
}

// theirsStays takes the version of another device that a change of this one met (409 conflict) on the list, instead of making a
// copy or a second base. false: it is no such version, and what the router said is handled as ever, which writes nothing here.
func (e *engine) theirsStays(ctx context.Context, c change, theirs *contract.Entry) (bool, error) {
	if !e.isStill(c.path) || theirs == nil || c.keeps != "" {
		return false, nil
	}
	_, inner, _ := gitDirOf(c.path)
	switch {
	case c.op == contract.OpMkdir && theirs.Kind == contract.EntryDir:
		return false, nil
	case c.op == contract.OpPut && theirs.Kind == c.kind && (theirs.ContentID == c.contentID() || inGit(c.path) && !gitMeta(c.path)):
		return false, nil // the same, or what git makes of its objects again
	case c.op == contract.OpPut && theirs.DeviceID == e.deviceID() && theirs.Kind == contract.EntryFile && gitMeta(c.path):
		return false, nil // an earlier commit of this device, whose answer never came (gitConflict)
	case c.op == contract.OpPut && isIndex(inner):
		if by, _, err := e.checkedOutBy(ctx, c.path, c.since(), theirs.Version); err != nil || by == e.deviceID() {
			return false, err
		}
	}
	e.waitStill(c.path, stillName{seq: theirs.Version, writer: theirs.DeviceID, file: theirs.Kind != contract.EntryDir})
	return true, nil
}

// bar notes a path in a project that stands still, or above it, which the router refused for what the others have in another
// spelling of it, above it or below it. It waits until the end, with all that is below it.
func (e *engine) bar(batch []change, err error) bool {
	d := errDetails(err)
	p := detailString(d, "path")
	switch contract.CodeOf(err) {
	case contract.CodeCaseConflict, contract.CodeDirNotEmpty:
	case contract.CodeParentNotDir:
		if b := detailString(d, "blockingPath"); b != "" {
			p = b
		}
	default:
		return false
	}
	s := e.stand.roots.Load()
	if p == "" || !s.at(p) && !s.above(p) || !slices.ContainsFunc(batch, func(c change) bool { return isUnder(c.path, p) }) {
		return false
	}
	e.stand.barred[p], e.pullForced = true, true
	return true
}

// stillCount grows with each name that the router's answers put on a list.
func (e *engine) stillCount() int { return len(e.stand.still) + len(e.stand.barred) }

// holdStill is Syncer.Hold.
func (e *engine) holdStill(folder string, upTo int64, begin func()) (int64, error) {
	if err := e.checkActive(); err != nil {
		return upTo, err
	}
	if err := e.ensureRoot(); err != nil {
		return upTo, err
	}
	notYet := func(why string) (int64, error) {
		return upTo, contract.NewError(contract.CodeUnavailable, "sync: "+why).WithDetails(map[string]any{"spaceId": e.ns})
	}
	if !e.meta.Materialized {
		return notYet("the first copy of the folder is still being made")
	}
	e.askStill()
	roots, s := e.projectOf(folder), e.stand.roots.Load()
	if slices.ContainsFunc(roots, func(r string) bool { return !s.at(r) }) {
		if upTo == 0 {
			upTo = e.headSeq() // what comes after the first question comes too late, else another project that syncs all day holds the start up
		}
		if e.hasNews() && min(upTo, e.headSeq()) > e.feedPos { // the head goes back with a hub that was put back
			return notYet("changes of other devices are not read yet")
		}
		for _, list := range [][]string{slices.Collect(maps.Keys(e.deferred)), slices.Collect(maps.Keys(e.refetch))} {
			for _, p := range list {
				if e.concernsAny(p, roots) {
					e.pullForced = true
					return notYet("files of other devices are still on their way to " + folder)
				}
			}
		}
	}
	begin()
	e.askStill()
	return upTo, nil
}

func (e *engine) projectOf(folder string) []string {
	folder = heldFolder(folder)
	if s := e.stand.roots.Load(); s != nil && s.by[folder] != nil {
		return s.by[folder]
	}
	return ProjectRoots(e.root, folder)
}

// concernsAny reports whether a change at p concerns one of roots, by the names as this disk compares them: it is in it, or a folder above it.
func (e *engine) concernsAny(p string, roots []string) bool {
	s := &standRoots{fold: contract.RuleFold(e.stand.fold.Load())}
	p = s.key(p)
	return slices.ContainsFunc(roots, func(r string) bool { r = s.key(r); return isUnder(p, r) || isUnder(r, p) })
}

// Hold is contract.SyncerHold.
func (s *Syncer) Hold(ctx context.Context, ns, folder string, upTo int64, begin func()) (int64, error) {
	e := s.engine(ns)
	if e == nil {
		return upTo, unknownNamespace(ns)
	}
	said := make(chan int64, 1) // the engine can answer after ctx ended
	err := e.callFirst(ctx, func(context.Context) error {
		read, err := e.holdStill(folder, upTo, begin)
		said <- read
		return err
	})
	select {
	case upTo = <-said:
	default:
	}
	return upTo, err
}

// AppliedPast is contract.SyncerHold. It looks at the whole project around folder, as Hold does.
func (s *Syncer) AppliedPast(ns, folder string) (seq int64, holds string) {
	e := s.engine(ns)
	if e == nil {
		return 0, ""
	}
	roots := e.projectOf(folder)
	e.mu.Lock()
	defer e.mu.Unlock()
	seq = max(e.applied, e.feedSaid)
	for p, at := range e.heldAt {
		if _, waits := slices.BinarySearchFunc(e.stand.waits, p, func(w waitName, p string) int { return strings.Compare(w.path, p) }); waits || !e.concernsAny(p, roots) {
			continue
		}
		if seq = min(seq, max(0, at-1)); holds == "" || p < holds {
			holds = p
		}
	}
	return seq, holds
}

// WaitsIn is contract.SyncerHold.
func (s *Syncer) WaitsIn(ns, folder string) string {
	if all := s.WaitingIn(ns, folder); len(all) > 0 {
		return all[0]
	}
	return ""
}

// WaitingIn is contract.SyncerWaiting. An index of git's that waits is no news for anybody: a mere git status writes it anew. Nor is what
// git fetch notes when nothing is new.
func (s *Syncer) WaitingIn(ns, folder string) (out []string) {
	e := s.engine(ns)
	if e == nil {
		return nil
	}
	r := e.stand.roots.Load()
	if r == nil {
		return nil
	}
	var in []string
	k := r.key(heldFolder(folder))
	for _, roots := range r.by {
		if slices.ContainsFunc(roots, func(root string) bool { return isUnder(k, r.key(root)) }) {
			for _, root := range roots {
				in = append(in, r.key(root))
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, w := range e.stand.waits { // sorted by path
		if _, inner, _ := gitDirOf(w.path); isIndex(inner) || isHeadNote(inner) {
			continue
		}
		if slices.ContainsFunc(in, func(root string) bool { return isUnder(w.key, root) || isUnder(root, w.key) }) {
			out = append(out, w.path)
		}
	}
	return out
}
