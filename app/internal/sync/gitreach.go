package sync

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// An object of git goes only where nothing leads to it (state.md §12.2, D-1175). git deletes what nothing names on its own
// computer, and who begins a repository anew (rm -rf .git, git init) deletes all that the one before had. Neither knows of a
// commit that another computer made meanwhile, and that commit is worth little without the ones before it. So a device looks
// for itself before an object goes for good: from what names commits here, as git gc does, through the commits and their trees.
// It looks only when something would go that no pack here has, or when git here deleted a pack: what git gc put into its new pack goes
// without a look elsewhere.

// ledTo is what another device's deletes leave of the objects of one repository here.
type ledTo struct {
	goes  map[string]bool // the files (objectFile) that the deletes take away
	files map[string]bool // those of them with an object to which something here leads
	all   bool            // it cannot be told, so all of them stay
	waits bool            // another change in that repository waits, and may still lead there or away: the deletes wait too
	mark  string          // what named commits here when somebody looked (gitMark)
}

// stays reports whether the file at p stays. What lies beside a pack goes and stays with it, and goes alone when git took only that away:
// the pack-<hash>.keep of a git fetch, say.
func (l ledTo) stays(p string) bool {
	_, f := objectFile(p)
	return l.goes[f] && (l.all || l.files[f])
}

// sameAs reports whether the look was found all that l asks for, and nothing here names other commits since.
func (l ledTo) sameAs(was ledTo) bool {
	for f := range l.goes {
		if !was.goes[f] {
			return false
		}
	}
	return l.mark != "" && l.mark == was.mark && l.waits == was.waits
}

// objectFile says which repository has p among its objects, a .git or that of a submodule inside one (inSubmodule), and in which file:
// a loose object is one of its own, and all files of a pack share a name without the ending. Both are "" for any other path.
func objectFile(p string) (repo, file string) {
	repo, name := objectsOf(p)
	dir, name, isFile := strings.Cut(name, "/")
	switch {
	case repo == "" || !isFile || strings.Contains(name, "/"):
	case dir == "pack":
		if stem := packStem(name); stem != "" {
			return repo, p[:len(p)-len(name)+len(stem)]
		}
	case len(dir) == 2 && isObjectID(dir+name):
		return repo, p
	}
	return "", ""
}

// objectsOf is the repository in whose folder objects p is, or that p is this folder of, and p in there; "" for any other path.
func objectsOf(p string) (repo, name string) {
	const objects = "/objects/"
	i := strings.LastIndex(p+"/", objects)
	if i < 0 {
		return "", ""
	}
	repo = p[:i]
	if _, inner, ok := gitDirOf(repo); !ok || inner != "" && !inSubmodule(inner) {
		return "", ""
	}
	return repo, strings.TrimSuffix((p + "/")[i+len(objects):], "/")
}

// packStem is the name that all files of a pack share, without their ending: pack-<hash>, loose-<hash> of git's own maintenance, and
// .tmp-<pid>-pack-<hash>, under which git makes one and can leave it. "" for a file that is of no pack.
func packStem(name string) string {
	stem, _, _ := strings.Cut(strings.TrimPrefix(name, "."), ".")
	i := strings.LastIndexByte(stem, '-')
	if i < 0 || !isObjectID(stem[i+1:]) || strings.HasPrefix(name, "multi-pack-index") || len(name) < len(stem)+2 {
		return ""
	}
	return name[:strings.Index(name, stem)+len(stem)]
}

// holdsObjects reports whether p is a loose object, or one of the two files without which a pack is none.
func holdsObjects(p string) bool {
	_, f := objectFile(p)
	return f != "" && (f == p || strings.HasSuffix(p, ".pack") || strings.HasSuffix(p, ".idx"))
}

// looseID is the id of the loose object whose file is p.
func looseID(p string) string {
	id, _ := hex.DecodeString(baseOf(parentOf(p)) + baseOf(p))
	return string(id)
}

// objectsLedTo looks which of the objects that another device deletes from a repository stay here. It looks once in each phase:
// somebody can commit while the rest arrives. For what the disk did not let go, it looks again only when something else names commits.
func (e *engine) objectsLedTo(ctx context.Context, it applyItem) (ledTo, error) {
	repo, f := objectFile(it.path)
	if f == "" || it.writer == e.deviceID() {
		return ledTo{}, nil
	}
	led, looked := e.gitLed[repo]
	if looked {
		return led, nil
	}
	if led = e.whatGoes(repo); len(led.goes) > 0 {
		var err error
		if led, err = e.whatStays(repo, led, func() (map[string]bool, error) { return e.lookWhatLeads(ctx, repo, led) }); ctx.Err() != nil {
			return ledTo{}, ctx.Err()
		} else if err != nil {
			e.log.Warn("what leads to the deleted objects cannot be read, so they stay", "path", repo, "err", err)
			led.all = true
		}
	}
	e.gitLed[repo] = led
	for p, r := range e.recs {
		if r.Alone && led.stays(p) { // something needs it by now, and nobody else has it
			e.delRec(p)
			e.markDirty(p)
		}
	}
	return led, nil
}

// whatStays is led with what look finds, which is lookWhatLeads. When git moved or packed a ref under it, the look may have seen that branch neither
// before nor after, and what it leads to would go. So it looks again, and while git never rests, the deletes wait.
func (e *engine) whatStays(repo string, led ledTo, look func() (map[string]bool, error)) (ledTo, error) {
	for range maxGitLooks {
		led.mark = e.gitMark(repo)
		if was := e.gitLooks[repo]; led.sameAs(was) {
			return was, nil
		}
		files, err := lookTwice(look)
		if e.gitMark(repo) != led.mark {
			continue // what could not be read may be there by now
		}
		if led.files = files; err == nil {
			e.gitLooks[repo] = led
		}
		return led, err
	}
	led.waits = true
	return led, nil
}

// usedAgain sends the objects that this device alone still has (record.Alone) once more, when something that git made or moved here since the last
// look leads to them: the text of a stash that a server dropped, say, which somebody commits here after all. git finds the file of such an object and
// writes none anew, so no look would ever see a change, and the commit would lack it on every other device (D-1670). They go in front of what names
// them.
func (e *engine) usedAgain(out *scanOut) {
	alone := map[string]map[string]bool{} // by repository
	for p, r := range e.recs {
		if !r.Alone || !holdsObjects(p) {
			continue
		}
		repo, f := objectFile(p)
		if alone[repo] == nil {
			alone[repo] = map[string]bool{}
		}
		alone[repo][f] = true
	}
	if len(alone) == 0 {
		return
	}
	from := map[string][]string{}
	for p, it := range out.items {
		if r := e.recs[p]; it.unstable || it.st.Kind != kindFile || !inGit(p) || r.observed() && unchanged(it.st, r.Local) {
			continue
		}
		repo, f := objectFile(p)
		if f == "" {
			repo = e.repoIn(p)
		}
		if alone[repo] != nil && (f == p || f == "" && e.namesObjects(repo, p)) { // what git packs or fetches is whole without them
			from[repo] = append(from[repo], p)
		}
	}
	for repo, files := range from {
		led := ledTo{goes: alone[repo]}
		var err error
		if led.files, err = lookTwice(func() (map[string]bool, error) { return e.newLeadsTo(repo, led.goes, files) }); err != nil {
			e.log.Warn("what leads to the objects that are on this device alone cannot be read, so all of them go up again", "path", repo, "err", err)
			led.all = true
		}
		for p, r := range e.recs {
			if !r.Alone || !led.stays(p) {
				continue
			}
			e.delRec(p)
			d, st, err := e.hashFile(e.localPath(p))
			if err != nil {
				e.markDirty(p) // the next look takes it along, or finds it gone
				continue
			}
			out.items[p] = &localItem{path: p, name: e.localPath(p), st: st, digest: &d}
		}
	}
}

// objectsOfWhoLeft sends the objects once more that the router has from a machine that left the list: no other machine takes them from it any more,
// and a branch of this device that leads there would stand on those without its commit (D-1737). The computer that took the machine off does it at
// once, and every other device when something goes up that names objects of that repository. They go in front of it.
func (e *engine) objectsOfWhoLeft(out *scanOut) {
	if !e.signs() {
		return
	}
	names, gone := map[string]bool{}, map[string]bool{"": false, e.deviceID(): false} // by repository, and by machine
	for p, it := range out.items {
		if r := e.recs[p]; !it.unstable && it.st.Kind == kindFile && inGit(p) && !(r.observed() && unchanged(it.st, r.Local)) {
			repo := e.repoIn(p)
			names[repo] = names[repo] || e.namesObjects(repo, p)
		}
	}
	var w againWork
	if _, err := e.stamps.getWork(keyAgain, &w); err != nil {
		e.log.Warn("who left the list of machines cannot be read", "err", err)
	}
	if w.Left = slices.DeleteFunc(w.Left, func(l left) bool { return !l.Mine }); len(names)+len(w.Left) == 0 {
		return
	}
	for p, r := range e.recs {
		if !r.remote() || !r.observed() || r.Alone || !holdsObjects(p) || e.keptPath(p) { // what stays on this computer keeps its records (takeKept)
			continue
		}
		if _, asked := gone[r.Writer]; !asked {
			_, known := e.onList(r.Writer)
			gone[r.Writer] = !known
		}
		repo, _ := objectFile(p)
		if !gone[r.Writer] || !names[repo] && !slices.ContainsFunc(w.Left, func(l left) bool { return l.ID == r.Writer }) {
			continue
		}
		// Where it cannot be read, git packs it just now, and the pack goes up.
		if d, st, err := e.hashFile(e.localPath(p)); err == nil {
			e.delRec(p)
			e.onTop[p] = shownThere{base: contract.BaseVersion(r.Version)}
			out.items[p] = &localItem{path: p, name: e.localPath(p), st: st, digest: &d}
		}
	}
}

// newLeadsTo is ledTo.files for goes, as far as the files from of a look lead there: through the objects among them, and through those that go. Every
// other object went up after all that it names.
func (e *engine) newLeadsTo(repo string, goes map[string]bool, from []string) (map[string]bool, error) {
	w, err := e.walkGit(repo, goes)
	defer w.close()
	if err != nil {
		return nil, err
	}
	if w.left = w.uncovered(); w.left == 0 {
		return w.needed, nil
	}
	made := map[string]bool{}
	for _, p := range from {
		if _, f := objectFile(p); f != "" {
			made[p] = true
		}
	}
	w.through = func(file string) bool { return made[file] || goes[file] }
	for _, p := range from {
		if made[p] {
			w.meet(looseID(p), false)
			continue
		}
		name := strings.TrimPrefix(p, repo+"/")
		data, err := w.read(name)
		if err != nil {
			return nil, err
		}
		w.names(name, data)
	}
	return w.needed, w.run(context.Background())
}

// whatGoes lists the objects of repo that another device's deletes take away here. When the repository goes as a whole, that is for
// repoStays to say.
func (e *engine) whatGoes(repo string) (led ledTo) {
	if !e.isRepo(repo) || e.goes(joinPath(repo, "HEAD")) || e.goes(joinPath(repo, "config")) {
		return led
	}
	led.goes = map[string]bool{}
	note := func(p string) {
		if r, f := objectFile(p); r == repo && holdsObjects(p) {
			led.goes[f] = true
		}
	}
	for p := range e.gitGoes {
		note(p)
	}
	for p, r := range e.recs {
		if r.Alone { // what else is only in it is not at the hub either
			note(p)
		}
	}
	for p, it := range e.deferred {
		if it.op == contract.OpDelete {
			note(p)
		} else if p != repo && isUnder(p, repo) && e.repoIn(p) == repo {
			led.waits = true
		}
	}
	for p := range e.refetch {
		led.waits = led.waits || e.namesObjects(repo, p) && !e.warned(contract.WarnUnsafePath, p) // that one was given up (tryAgain)
	}
	led.waits = led.waits || e.unsettled(repo)
	return led
}

// newerGit is a version that came of a file that names objects, and when.
type newerGit struct {
	seq int64
	at  time.Time
}

// namesObjects reports whether p is a file of repo that says what is not to go: a ref, a log or an index.
func (e *engine) namesObjects(repo, p string) bool {
	_, inner, _ := gitDirOf(p)
	return (namesCommit(inner) || isIndex(inner)) && e.repoIn(p) == repo
}

// unsettled reports whether a ref, a log or an index of repo came from another device while this one had changed it: the router says which
// of the two counts, and until then nobody knows what will name the objects. One that waits here is on its way already (refsComing).
// It ends in any case: one that waits for its owner's yes can do so for ever, and what this device leaves out never comes.
func (e *engine) unsettled(repo string) bool {
	for p, came := range e.gitNewer {
		if r := e.recs[p]; r == nil || r.Version >= came.seq || e.reviewHeld(p) || e.clock().Now().Sub(came.at) >= contract.GitLockMaxWaitMs*time.Millisecond {
			delete(e.gitNewer, p)
		} else if e.repoIn(p) == repo && !e.comesLater(p) {
			return true
		}
	}
	return false
}

// lookWhatLeads is ledTo.files. While something waits, only what a ref leads to is sure to stay, and that goes up again before the next
// commit on it does. What a log or an index names waits too: another device's may take its place. An object that a ref leads to and that is not
// here, as while git moves it into a pack, may lead on to all that goes: that is an error, as when it cannot be read. A log or an index may name
// what is nowhere, and a partial clone lacks what it did not need.
func (e *engine) lookWhatLeads(ctx context.Context, repo string, led ledTo) (map[string]bool, error) {
	w, err := e.walkGit(repo, led.goes)
	defer w.close()
	if err != nil {
		return nil, err
	}
	if w.left = w.uncovered(); w.left == 0 {
		return w.needed, nil
	}
	lacks := ""
	if !w.partial() {
		w.lacks = func(id string, blob bool) {
			if !blob {
				lacks, w.done = id, true
			}
		}
	}
	if err = errors.Join(w.from(true, false), w.run(ctx)); err == nil && lacks != "" {
		err = fmt.Errorf("object %x: %w", lacks, os.ErrNotExist)
	}
	if w.lacks = nil; err == nil && !led.waits {
		err = errors.Join(w.from(false, true), w.run(ctx))
	}
	return w.needed, err
}

// gitMark says how the files that name commits in repo lie on the disk now: with the same mark they lead to the same objects.
func (e *engine) gitMark(repo string) string {
	w, h := &gitWalk{e: e, git: repo}, sha256.New()
	note := func(name string) error {
		st, err := e.lstatPath(joinPath(repo, name))
		fmt.Fprintf(h, "%s\x00%d %d %d %d\n", name, st.Kind, st.Size, st.MtimeNs, st.Ino)
		return err
	}
	if err := errors.Join(note("shallow"), w.sources(true, note), w.sources(false, note)); err != nil {
		return ""
	}
	return string(h.Sum(nil))
}

// missing are the files of objects of one repository that are gone from this disk.
type missing struct {
	since time.Time       // when a look found the last of them gone
	files map[string]bool // true: the router loses it too when nothing leads there (lastLook); false: it is fetched again (pruned)
}

// noteMissing takes the files of objects that the look out misses, by repository.
func (e *engine) noteMissing(out *scanOut, missed map[string]map[string]bool) {
	for repo, m := range e.gitMissing {
		maps.DeleteFunc(m.files, func(p string, _ bool) bool {
			_, still := missed[repo][p]
			return !still && out.covers(p)
		})
		if len(m.files) == 0 {
			delete(e.gitMissing, repo)
		}
	}
	for repo, files := range missed {
		m := e.gitMissing[repo]
		if m == nil {
			m = &missing{files: map[string]bool{}}
			e.gitMissing[repo] = m
		}
		for p, goes := range files {
			if _, known := m.files[p]; !known {
				m.since = e.clock().Now()
			}
			m.files[p] = goes
		}
	}
}

// goneHere are the files of objects of repo that git here deleted, and that the router loses too when nothing leads there.
func (e *engine) goneHere(repo string) (files []string) {
	if m := e.gitMissing[repo]; m != nil {
		for p, goes := range m.files {
			if goes {
				files = append(files, p)
			}
		}
	}
	return files
}

// soonBack counts the files of objects that wait for a second look before they are fetched again.
func (e *engine) soonBack() (n int) {
	for _, m := range e.gitMissing {
		for p, goes := range m.files {
			if !goes && (e.urgentLater[p] || e.stand.later[p]) {
				n++
			}
		}
	}
	return n
}

// stillGoing reports whether somebody may be at work on the objects of repo: a look a moment ago missed fewer of them. rm -rf takes them
// away one by one, with HEAD and the branches still there, and would find its folder full again.
func (e *engine) stillGoing(repo string) bool {
	m := e.gitMissing[repo]
	return m != nil && e.clock().Now().Sub(m.since) < gitRetry
}

// lastLook runs right before each commit that takes objects from the router which git deleted here, the last ones of a round: groups
// are that one and those after it. It reads what the router has by now, looks what leads to the objects, and takes out of groups what
// comes back here or waits. A branch of another device that comes while it looks makes it look again.
func (e *engine) lastLook(ctx context.Context, groups []commitGroup, looked map[string]int) error {
	repos := map[string]bool{}
	for _, c := range groups[0].changes {
		if repo, _ := objectsOf(c.path); c.phase == phaseGone && repo != "" {
			repos[repo] = true
		}
	}
	for looks := 0; len(repos) > 0; looks++ {
		if len(looked) == 0 || e.hasNews() {
			if err := e.pull(ctx); err != nil {
				return err
			}
		}
		again := false
		for repo := range repos {
			if n, ok := looked[repo]; ok && n == e.gitNews[repo] {
				continue
			}
			f := fateWait // somebody commits all the time: the other files of this device do not wait for the end of that
			if again, looked[repo] = true, e.gitNews[repo]; looks < maxGitLooks {
				var err error
				if f, err = e.objectFate(ctx, repo); err != nil {
					return err
				}
			}
			if f != fateSend {
				e.notGone(repo, f, groups)
				delete(repos, repo)
			}
		}
		if !again {
			break
		}
	}
	return nil
}

// hasNews reports whether the router told of a commit that this device has not read.
func (e *engine) hasNews() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.head > e.known
}

// notGone takes the deletes of objects of repo out of groups: they wait, or what they would take away comes back here.
func (e *engine) notGone(repo string, f fate, groups []commitGroup) {
	back := map[string]bool{}
	for _, p := range e.goneHere(repo) {
		for a := p; f == fateFetch && a != repo && !back[a]; a = parentOf(a) {
			if back[a] = true; !e.recs[a].observed() {
				continue
			}
			if st, err := e.lstatPath(a); err == nil && st.Kind == kindNone {
				e.fetchAgain(a)
			}
		}
	}
	for i := range groups {
		groups[i].changes = slices.DeleteFunc(slices.Clone(groups[i].changes), func(c change) bool {
			if in, _ := objectsOf(c.path); in != repo || c.phase != phaseGone || f == fateFetch && !back[c.path] {
				return false
			}
			if f == fateWait {
				e.putBack(c)
				e.retryLater(c.path)
			}
			return true
		})
	}
}

// objectFate is what becomes of the objects that git here deleted in repo (goneHere). They go from the router too when nothing leads to
// them, neither here nor in a branch of another device that is not on this disk yet. They come back, all of them, when something does:
// git takes away what nothing names when its time has come. And they wait while that cannot be known: git holds its index.lock, a ref
// that changed here did not go out, so the router has the one before, or an object on the way is not here yet.
func (e *engine) objectFate(ctx context.Context, repo string) (fate, error) {
	if !e.isRepo(repo) {
		return fateSend, nil // the repository went too
	}
	if e.indexLocked(repo) || e.refsWait(repo) || e.unsettled(repo) || e.pathWaits(repo, false) {
		return fateWait, nil
	}
	if p := e.gitAwaits[repo]; p != "" {
		_, comes := e.refetch[p]
		if it := e.deferred[p]; comes || it.path != "" && it.op != contract.OpDelete { // a delete can wait for what is decided here
			return fateWait, nil
		}
		delete(e.gitAwaits, repo)
	}
	come, err := e.refsComing(ctx, repo)
	if err != nil {
		return fateWait, err
	}
	f, err := lookTwice(func() (fate, error) { return e.leadsBack(ctx, repo, come) })
	if ctx.Err() != nil {
		return fateWait, ctx.Err()
	}
	if err != nil {
		e.log.Warn("what leads to the objects that git deleted cannot be read, so they come back", "path", repo, "err", err)
		f = fateFetch
	}
	if f == fateFetch && e.stillGoing(repo) {
		f = fateWait
	}
	return f, nil
}

// refsWait reports whether a file of repo that names commits changed here and did not go up, also a ref that git packed since the last look.
func (e *engine) refsWait(repo string) bool {
	packed := joinPath(repo, "packed-refs") // asked below: it can wait for a branch that waits for a delete here
	waits := func(p string) bool {
		_, inner, _ := gitDirOf(p)
		return p != packed && namesCommit(inner) && e.repoIn(p) == repo
	}
	for _, paths := range []map[string]bool{e.left, e.urgent, e.urgentLater} {
		for p := range paths {
			if waits(p) {
				return true
			}
		}
	}
	if slices.ContainsFunc(e.pending, func(c change) bool { return waits(c.path) }) {
		return true
	}
	f, err := e.packedRefs(repo)
	if r := e.recs[packed]; err == nil && r != nil && r.ContentID == f.contentID {
		return false
	}
	if alone, _ := e.packedAlone(repo, f, nil); err != nil || alone {
		e.retryLater(packed)
		return true
	}
	return false
}

// refsComing are the files of repo that name objects, and that the router has in a version which waits here: for git's lock, for room, or
// for the owner's yes.
func (e *engine) refsComing(ctx context.Context, repo string) (map[string][]byte, error) {
	come := map[string][]byte{}
	take := func(p string, en *contract.Entry) (err error) {
		if !e.namesObjects(repo, p) {
			return nil
		}
		if en == nil {
			en, err = e.indexEntry(ctx, p)
		}
		if err != nil || en == nil || en.Kind != contract.EntryFile {
			return err
		}
		var data bytes.Buffer
		err = e.writeChunks(ctx, &data, en.Chunks)
		come[strings.TrimPrefix(p, repo+"/")] = data.Bytes()
		return err
	}
	for p, it := range e.deferred {
		if it.op != contract.OpDelete {
			if err := take(p, it.entry); err != nil {
				return nil, err
			}
		}
	}
	for p := range e.refetch {
		if err := take(p, nil); err != nil {
			return nil, err
		}
	}
	for p, r := range e.meta.Reviews {
		if r.Kind == reviewProtected && r.Entry != nil {
			if err := take(p, r.Entry); err != nil {
				return nil, err
			}
		}
	}
	wait, err := e.notesWait(repo)
	for _, p := range wait {
		if err := take(p, nil); err != nil {
			return nil, err
		}
	}
	return come, err
}

// leadsBack is objectFate as far as the walk tells: come are the files that wait (refsComing).
func (e *engine) leadsBack(ctx context.Context, repo string, come map[string][]byte) (fate, error) {
	w, err := e.walkGit(repo, nil)
	defer w.close()
	if delete(e.gitAwaits, repo); err != nil {
		return fateWait, err
	}
	gone, loose, pack := map[string]bool{}, map[string]bool{}, false
	for _, p := range e.goneHere(repo) {
		if gone[p] = true; e.recs[p] == nil || !holdsObjects(p) {
			continue // it went with the commit before this one
		}
		if _, f := objectFile(p); f != p {
			pack = true // what was in it is not known here any more
		} else if id := looseID(p); !w.has(id) {
			loose[id] = true
		}
	}
	if len(loose) == 0 && !pack {
		return fateSend, nil
	}
	others, unread := w.otherPack(gone)
	pack = pack || unread
	back := false
	for _, refs := range []bool{true, false} { // a log or an index may name what is nowhere, and a partial clone lacks what it did not need
		some := pack && refs && !w.partial()
		w.lacks = func(id string, blob bool) {
			p := w.looseFile(id)
			switch {
			case loose[id]:
				back = true
			case e.hubHas(p): // what lies behind it is not known before it is here; nothing lies behind a file's content
				if !blob {
					e.gitAwaits[repo] = p
					if _, noted := e.gitMissing[repo].files[p]; !noted && e.recs[p].observed() {
						e.markDirty(p) // git here deleted it since the scan
					}
				}
			case others != "":
				if !blob || some {
					e.gitAwaits[repo] = others
				}
			case some:
				back = true
			}
			w.done = w.done || back
		}
		for name, data := range come {
			if refs != isRefFile(name) {
				continue
			}
			w.names(name, data)
		}
		if err := w.from(refs, !refs); err != nil {
			return fateWait, err
		}
		if err := w.run(ctx); err != nil {
			return fateWait, err
		} else if back {
			delete(e.gitAwaits, repo)
			return fateFetch, nil
		}
	}
	if e.gitAwaits[repo] != "" {
		return fateWait, nil
	}
	return fateSend, nil
}

// otherPack is a pack that the router has and that is still to come here, though git here did not delete it (gone); "" for none. unread: there
// is one of which nothing more comes. Its file is here and its list nowhere, since git was stopped between the two, or a look came in
// between. Nobody knows what is in either.
func (w *gitWalk) otherPack(gone map[string]bool) (comes string, unread bool) {
	look := func(p string) {
		if in, _ := objectFile(p); in != w.git || !strings.HasSuffix(p, ".pack") || gone[p] || !w.e.hubHas(p) || w.hasPack(p) {
			return
		}
		list := strings.TrimSuffix(p, ".pack") + ".idx"
		if st, err := w.e.lstatPath(p); err == nil && st.Kind == kindFile && (gone[list] || !w.e.hubHas(list)) {
			unread = true
		} else {
			comes = p
		}
	}
	for p := range w.e.recs {
		look(p)
	}
	for p := range w.e.deferred {
		look(p)
	}
	return comes, unread
}

// hubHas reports whether the router has p, as far as this device has read: what waits here, for room say, may have no record yet.
func (e *engine) hubHas(p string) bool {
	if it, waits := e.deferred[p]; waits {
		return it.op != contract.OpDelete
	}
	r := e.recs[p]
	return r.remote() && !r.Alone
}

// incomplete are the repositories of jobs, true for one of which the router has a file of objects that is not on this disk. Git may have
// what is in that file in a pack.
func (e *engine) incomplete(jobs []*dlJob) map[string]bool {
	repos := map[string]bool{}
	for _, j := range jobs {
		if _, inner, inside := gitDirOf(j.it.path); inside && (namesCommit(inner) || isIndex(inner)) {
			repos[e.repoIn(j.it.path)] = false
		}
	}
	look := func(p string) {
		if !strings.Contains(p, "/objects/") || !holdsObjects(p) {
			return
		}
		repo, _ := objectsOf(p)
		if lacks, asked := repos[repo]; asked && !lacks && e.hubHas(p) {
			st, err := e.lstatPath(p)
			repos[repo] = err != nil || st.Kind != kindFile
		}
	}
	if len(repos) > 0 {
		for p := range e.recs {
			look(p)
		}
		for p := range e.deferred {
			look(p)
		}
	}
	return repos
}

// awaited reports whether the file p inside a .git, with data in it, leads to something that the router has and that is not here, in a
// repository that lacks some of it (incomplete): somebody began it anew, say, and its packs are not back yet. A branch that is let in
// before them stands without its history, and for good when the folder gets another name just then (state.md §12.2).
func (e *engine) awaited(ctx context.Context, p string, data []byte) (waits bool, err error) {
	repo := e.repoIn(p)
	w, err := e.walkGit(repo, nil)
	defer w.close()
	if err != nil {
		return false, err
	}
	pack, _ := w.otherPack(nil)
	w.lacks = func(id string, _ bool) {
		waits = waits || pack != "" || e.hubHas(w.looseFile(id))
		w.done = waits
	}
	w.names(strings.TrimPrefix(p, repo+"/"), data)
	err = w.run(ctx)
	return waits, err
}

// isShallow reports the file in which git keeps the commits at which the history of a repository ends, since somebody cloned or fetched it
// with --depth.
func (e *engine) isShallow(p string) bool {
	return baseOf(p) == "shallow" && inGit(p) && parentOf(p) == e.repoIn(p)
}

// mendShallow takes out of the file shallow of repo, which another device wrote, each commit behind which all of the history is here:
// that device cloned the repository anew with --depth, or fetched so. With the line git here would show nothing behind that commit, and
// nothing would lead to it any more. had are the lines that this device had: one comes back when a commit behind it was never here.
func (e *engine) mendShallow(ctx context.Context, repo string, had []string) error {
	p := joinPath(repo, "shallow")
	st, err := e.lstatPath(p)
	if err != nil || st.Kind != kindFile {
		return err
	}
	w, err := e.walkGit(repo, nil)
	defer w.close()
	if err != nil {
		return err
	}
	came := len(w.ends)
	others, unread := w.otherPack(nil)
	before, whole := map[string][]string{}, []string{}
	for _, id := range slices.Sorted(maps.Keys(w.ends)) {
		parents, here, err := w.parents(id)
		if err != nil {
			return err
		}
		if before[id] = parents; here && !slices.ContainsFunc(parents, func(id string) bool { return !w.has(id) }) {
			whole = append(whole, id)
		}
	}
	for _, id := range had {
		parents, here, err := w.parents(id)
		if err != nil {
			return err
		}
		if here && !w.ends[id] && slices.ContainsFunc(parents, func(id string) bool {
			return !w.has(id) && others == "" && !unread && !e.hubHas(w.looseFile(id))
		}) {
			w.ends[id] = true
			came = -1
		}
	}
	if len(whole) > 0 {
		if err := w.unshallow(ctx, whole, before); err != nil {
			return err
		}
	}
	maps.DeleteFunc(w.ends, func(_ string, stays bool) bool { return !stays })
	if len(w.ends) == came {
		return nil
	}
	name := e.localPath(p)
	if len(w.ends) == 0 {
		err = e.fs.removeSame(name, st)
	} else {
		var text strings.Builder
		for _, id := range slices.Sorted(maps.Keys(w.ends)) {
			fmt.Fprintf(&text, "%x\n", id)
		}
		_, err = e.fs.writeFile(name, false, e.clock().Now().UnixMilli(),
			func(w ioWriter) error { _, err := w.Write([]byte(text.String())); return err },
			func(cur localStat) error {
				if !unchanged(cur, st) {
					return errLocalChanged
				}
				return nil
			})
	}
	e.markDirty(p)
	return err
}

// unshallow makes those of the commits in lines no ends any more behind which all commits are here, up to the other ends. before are the
// commits right before each.
func (w *gitWalk) unshallow(ctx context.Context, lines []string, before map[string][]string) error {
	for id := range w.loose {
		w.loose[id] = false
	}
	for _, p := range w.packs {
		clear(p.met)
	}
	lacks := false
	w.todo, w.done, w.only = nil, false, gitCommit
	w.lacks = func(string, bool) { lacks, w.done = true, true }
	for _, id := range lines {
		w.ends[id] = false
	}
	for _, id := range lines {
		for _, b := range before[id] {
			w.meet(b, false)
		}
	}
	if err := w.run(ctx); err != nil || !lacks {
		return err
	}
	for _, id := range lines {
		w.ends[id] = true
	}
	if n := len(lines) / 2; n > 0 { // at least one of them has to stay
		return errors.Join(w.unshallow(ctx, lines[:n], before), w.unshallow(ctx, lines[n:], before))
	}
	return nil
}

// parents are the commits right before the commit id, when that is here.
func (w *gitWalk) parents(id string) (ids []string, here bool, err error) {
	ids, _, here, err = w.before(id)
	return ids, here, err
}

// before is parents with the second in which the commit was made. For a tag it is what the tag names.
func (w *gitWalk) before(id string) (ids []string, at int64, here bool, err error) {
	place := gitPlace{id: id}
	if _, loose := w.loose[id]; !loose {
		if place.p, place.at = findIn(w.packs, id); place.p == nil {
			return nil, 0, false, nil
		}
	}
	o, err := w.open(place)
	for _, line := range strings.Split(string(o.data), "\n") {
		key, rest, _ := strings.Cut(line, " ")
		if line == "" {
			break
		}
		switch {
		case key == "parent" && isObjectID(rest), key == "object" && o.kind == gitTag && isObjectID(rest):
			ids = append(ids, unhex(rest))
		case key == "committer", key == "tagger":
			if f := strings.Fields(rest); len(f) > 1 {
				at, _ = strconv.ParseInt(f[len(f)-2], 10, 64)
			}
		}
	}
	return ids, at, err == nil, err
}

// stillNamed reports whether git finds commit id without the file inner of the repository g, a ref, a HEAD or packed-refs, which gets
// data now: another name leads to it, or what comes. A commit that is older than its own child is not found, and then it gets a name
// too many.
func (e *engine) stillNamed(g, inner, id string, data []byte) bool {
	w, err := e.walkGit(g, nil)
	defer w.close()
	next, want := hexIDs(data), unhex(id)
	err = errors.Join(err, w.sources(true, func(name string) error {
		if name == inner || name == "packed-refs" {
			return nil
		}
		data, err := w.read(name)
		next = append(next, hexIDs(data)...)
		return err
	}))
	f, perr := e.packedRefs(g)
	for ref, id := range f.refs {
		if st, err := e.lstatPath(joinPath(g, ref)); inner != "packed-refs" && ref != inner && err == nil && st.Kind == kindNone {
			next = append(next, unhex(id))
		}
	}
	_, born, here, berr := w.before(want)
	if errors.Join(err, perr, berr) != nil || !here {
		return false
	}
	for seen := map[string]bool{}; len(next) > 0; {
		id := next[len(next)-1]
		if next = next[:len(next)-1]; id == want {
			return true
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if ids, at, here, err := w.before(id); err == nil && here && at >= born {
			next = append(next, ids...)
		}
	}
	return false
}

// isRefFile reports whether the file name of a repository says where a ref or a HEAD is now: neither a log nor an index.
func isRefFile(name string) bool {
	return !strings.Contains("/"+name, "/logs/") && !isIndex(name)
}

// lookTwice is what look says, or says the second time when git took a file away under the first: a gc may run just now.
func lookTwice[T any](look func() (T, error)) (T, error) {
	got, err := look()
	if isNotExist(err) {
		return look()
	}
	return got, err
}

// isRepo reports whether git finds a repository in the .git folder g, one with a file for each ref (reftable).
func (e *engine) isRepo(g string) bool {
	st, err := e.lstatPath(joinPath(g, "HEAD"))
	return err == nil && st.Kind == kindFile && !e.reftable(g)
}

// The kinds of objects in a pack (https://git-scm.com/docs/gitformat-pack).
const (
	gitCommit   = 1
	gitTree     = 2
	gitBlob     = 3
	gitTag      = 4
	gitOfsDelta = 6
	gitRefDelta = 7
)

const (
	maxGitNames   = 64 << 20 // a commit, a tree or a tag has far fewer bytes
	maxGitBases   = 32 << 20 // what is kept of the objects against which others in a pack are written
	maxGitDeltas  = 4096     // how many of those can follow each other: git writes at most 4095
	maxGitLooks   = 5        // in one round, while branches of other devices keep coming (lastLook), or git moves them here (whatStays)
	gitIdxHeader  = 8 + 256*4
	gitIdxPerItem = 4 + 4 // checksum and offset, beside the id
)

var errGitBroken = errors.New("not an object that git wrote")

// gitBuiltIn are the empty tree and the empty file, in SHA-1 and in SHA-256: git knows them without a file.
var gitBuiltIn = map[string]bool{
	unhex("4b825dc642cb6eb9a060e54bf8d69288fbee4904"):                         true,
	unhex("e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"):                         true,
	unhex("6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321"): true,
	unhex("473a0f4c3be8a93681a267e3b1e9a7dcda1185436fe141f7749120a303721813"): true,
}

func unhex(s string) string { b, _ := hex.DecodeString(s); return string(b) }

// gitWalk follows what one repository on this disk leads to. Ids are raw bytes here, not hex digits.
type gitWalk struct {
	e       *engine
	git     string
	loose   map[string]bool            // the loose objects here; true: something leads to it
	packs   []*gitPack                 // those that stay come first
	stay    int                        // how many of them stay
	goes    map[string]bool            // the files (objectFile) that another device deletes
	needed  map[string]bool            // those of them that hold something to which something leads
	left    int                        // how many more may be needed; with none left the walk ends
	ends    map[string]bool            // the commits at which a shallow clone ends
	lacks   func(id string, blob bool) // told of each id that nothing here has; nil: nobody asks
	through func(file string) bool     // whether the walk goes on behind an object in that file (objectFile); nil: always
	only    byte                       // gitCommit: the trees are left out
	blobs   bool                       // the texts of files are read too (text)
	done    bool
	todo    []gitPlace
	src     bufio.Reader
	zr      io.ReadCloser
	held    int // bytes of the packs' bases
}

// gitPlace is where the object id is: in the pack p at place at of its list, or, without a pack, in a file of its own.
type gitPlace struct {
	id string
	p  *gitPack
	at int
}

// gitPack is a pack with its list (.idx, version 2).
type gitPack struct {
	name  string
	idx   []byte
	idLen int
	met   []bool // by place in the list: something leads to it
	file  *os.File
	size  int64
	bases map[int64]gitData
}

type gitData struct {
	kind byte
	data []byte
}

// walkGit lists the objects of the repository g on this disk. goes are the files of them that are about to go. The packs come last: a git gc puts
// the loose objects into one before it takes their files away, and one that is in neither list would count as missing.
func (e *engine) walkGit(g string, goes map[string]bool) (*gitWalk, error) {
	w := &gitWalk{e: e, git: g, goes: goes, loose: map[string]bool{}, needed: map[string]bool{}, ends: map[string]bool{}}
	dirs, err := w.list("objects")
	if err != nil {
		return w, err
	}
	slices.Sort(dirs) // "pack" behind 00 to ff
	for _, d := range dirs {
		if len(d) != 2 && d != "pack" {
			continue
		}
		names, err := w.list("objects/" + d)
		if err != nil {
			return w, err
		}
		for _, n := range names {
			stem, isIdx := strings.CutSuffix(n, ".idx")
			switch {
			case d != "pack" && isObjectID(d+n):
				w.loose[unhex(d+n)] = false
			case d == "pack" && isIdx && slices.Contains(names, stem+".pack"):
				p, err := w.openPack(joinPath(g, "objects/pack/"+stem))
				if err != nil {
					return w, err
				}
				w.packs = append(w.packs, p)
			}
		}
	}
	slices.SortStableFunc(w.packs, func(a, b *gitPack) int {
		switch ga, gb := goes[a.name], goes[b.name]; {
		case ga == gb:
			return 0
		case gb:
			return -1
		}
		return 1
	})
	for w.stay < len(w.packs) && !goes[w.packs[w.stay].name] {
		w.stay++
	}
	ends, err := w.read("shallow")
	for _, id := range hexIDs(ends) {
		w.ends[id] = true
	}
	return w, err
}

// list are the names in the folder dir of the repository, "" for the repository itself; none when it is not there.
func (w *gitWalk) list(dir string) ([]string, error) {
	fd, err := w.e.fs.openDir(w.e.localPath(strings.TrimSuffix(w.git+"/"+dir, "/")), false)
	if notThere(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer closeDir(fd)
	return readDirNames(fd)
}

// read is the content of a file of the repository; nil when it is not there.
func (w *gitWalk) read(name string) ([]byte, error) {
	data, err := w.e.fs.readFile(w.e.localPath(joinPath(w.git, name)), maxIndexBytes)
	if notThere(err) || errors.Is(err, syscall.EISDIR) {
		return nil, nil
	}
	return data, err
}

func notThere(err error) bool {
	var nd *notDirError
	return isNotExist(err) || errors.Is(err, syscall.ENOTDIR) || errors.As(err, &nd)
}

func (w *gitWalk) close() {
	for _, p := range w.packs {
		if p.file != nil {
			p.file.Close()
		}
	}
}

// has reports whether the object id is here.
func (w *gitWalk) has(id string) bool {
	_, loose := w.loose[id]
	p, _ := findIn(w.packs, id)
	return loose || p != nil
}

// hasPack reports whether the pack of which p is a file is here.
func (w *gitWalk) hasPack(p string) bool {
	_, f := objectFile(p)
	return slices.ContainsFunc(w.packs, func(q *gitPack) bool { return q.name == f })
}

// uncovered counts the files that go and hold an object that nothing else here has.
func (w *gitWalk) uncovered() (n int) {
	elsewhere := func(id string) bool {
		if p, _ := findIn(w.packs[:w.stay], id); p != nil {
			return true
		}
		_, here := w.loose[id]
		return here && !w.goes[w.looseFile(id)]
	}
	for f := range w.goes {
		if id := looseID(f); len(id) >= 20 && !elsewhere(id) {
			n++
		}
	}
	for _, p := range w.packs[w.stay:] {
		for i := range p.met {
			if !elsewhere(string(p.idx[gitIdxHeader+i*p.idLen:][:p.idLen])) {
				n++
				break
			}
		}
	}
	return n
}

func (w *gitWalk) looseFile(id string) string {
	h := hex.EncodeToString([]byte(id))
	return joinPath(w.git, "objects/"+h[:2]+"/"+h[2:])
}

// from meets what the files say that name objects in the repository and in its linked worktrees: those of refs, the logs and the indexes.
func (w *gitWalk) from(refs, logs bool) (err error) {
	for _, of := range []bool{true, false} {
		if of && refs || !of && logs {
			err = errors.Join(err, w.sources(of, func(name string) error {
				data, err := w.read(name)
				w.names(name, data)
				return err
			}))
		}
	}
	return err
}

// sources gives each the files that name objects in the repository and in its linked worktrees, as git gc has it: with refs the refs, the
// HEADs, and a merge or a rebase that somebody is in the middle of, else the logs and the indexes. Some of them may not be there. The files of
// the refs come before packed-refs, as git reads them: a git that packs a ref writes it in there before it takes the file away.
func (w *gitWalk) sources(refs bool, each func(name string) error) error {
	dirs := []string{""}
	trees, err := w.list("worktrees")
	for _, n := range trees {
		dirs = append(dirs, "worktrees/"+n+"/")
	}
	for _, d := range dirs {
		if refs {
			err = errors.Join(err, w.below(d+"refs", each))
			for _, n := range []string{"HEAD", "packed-refs", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge/orig-head",
				"rebase-merge/autostash", "rebase-apply/orig-head", "rebase-apply/autostash"} {
				err = errors.Join(err, each(d+n))
			}
			continue
		}
		names, lerr := w.list(d)
		err = errors.Join(err, lerr, w.below(d+"logs", each))
		for _, n := range names {
			if n == "index" || strings.HasPrefix(n, "sharedindex.") {
				err = errors.Join(err, each(d+n))
			}
		}
	}
	return err
}

// below is each for every file in the folder dir.
func (w *gitWalk) below(dir string, each func(name string) error) error {
	names, err := w.list(dir)
	for _, n := range names {
		st, serr := w.e.lstatPath(joinPath(w.git, dir+"/"+n))
		switch {
		case serr != nil:
			err = errors.Join(err, serr)
		case st.Kind == kindDir:
			err = errors.Join(err, w.below(dir+"/"+n, each))
		case st.Kind == kindFile:
			err = errors.Join(err, each(dir+"/"+n))
		}
	}
	return err
}

// names meets every object that the file name of the repository names, with data in it. An index has files, and the trees of the folders in
// which nothing is staged: git gc reads those too.
func (w *gitWalk) names(name string, data []byte) {
	if b := baseOf(name); b == "packed-refs" {
		for _, id := range w.e.packedNames(w.git, data) {
			w.meet(unhex(id), false)
		}
		return
	} else if !isIndex(name) && !strings.HasPrefix(b, "sharedindex.") {
		for _, id := range hexIDs(data) {
			w.meet(id, false)
		}
		return
	}
	rest := eachIndexEntry(data, func(_, id []byte, mode uint32) {
		if mode&gitTypeMask != gitSub {
			w.meet(string(id), true)
		}
	})
	trees, files := indexExtras(rest)
	for _, id := range trees {
		w.meet(id, false)
	}
	for _, id := range files {
		w.meet(id, true)
	}
}

// packedNames are the commits that a packed-refs of repo, with data in it, names for the refs that have no file of their own here. Git
// does not read the line of any other.
func (e *engine) packedNames(repo string, data []byte) (ids []string) {
	for ref, id := range parsePackedRefs(data) {
		if st, err := e.lstatPath(joinPath(repo, ref)); err != nil || st.Kind != kindFile {
			ids = append(ids, id)
		}
	}
	return ids
}

// indexExtras are the objects that a SHA-1 index names behind its entries, rest: the trees of its folders as the last commit or checkout
// had them (the extension TREE), and the versions of a file that a merge had before somebody settled it (REUC).
func indexExtras(rest []byte) (trees, files []string) {
	const idLen = 20
	line := func(ext []byte, end byte) (word string, more []byte, ok bool) {
		i := bytes.IndexByte(ext, end)
		if i < 0 {
			return "", nil, false
		}
		return string(ext[:i]), ext[i+1:], true
	}
	for len(rest) >= 8 {
		size := min(uint64(binary.BigEndian.Uint32(rest[4:8])), uint64(len(rest)-8))
		name, ext := string(rest[:4]), rest[8:8+size]
		rest = rest[8+size:]
		for ok := name == "TREE" || name == "REUC"; ok && len(ext) > 0; {
			if _, ext, ok = line(ext, 0); !ok { // the path
				break
			}
			if name == "TREE" { // how many files, a space, how many folders below; -1: something in it changed, and no id follows
				var counts string
				if counts, ext, ok = line(ext, '\n'); ok && !strings.HasPrefix(counts, "-") {
					if ok = len(ext) >= idLen; ok {
						trees, ext = append(trees, string(ext[:idLen])), ext[idLen:]
					}
				}
				continue
			}
			ids := 0
			for range 3 { // the modes of the three sides, 0 for one that had no such file
				var mode string
				if mode, ext, ok = line(ext, 0); ok && mode != "0" {
					ids++
				}
			}
			if ok = ok && len(ext) >= ids*idLen; ok {
				for i := range ids {
					files = append(files, string(ext[i*idLen:][:idLen]))
				}
				ext = ext[ids*idLen:]
			}
		}
	}
	return trees, files
}

// hexIDs are the object ids that stand in data as words of hex digits. A line of zeros in a log is none.
func hexIDs(data []byte) (ids []string) {
	for len(data) > 0 {
		n := 0
		for n < len(data) && (data[n] >= '0' && data[n] <= '9' || data[n] >= 'a' && data[n] <= 'f') {
			n++
		}
		if n == 40 || n == 64 {
			if id := unhex(string(data[:n])); strings.Trim(id, "\x00") != "" {
				ids = append(ids, id)
			}
		}
		data = data[min(n+1, len(data)):]
	}
	return ids
}

// meet notes that something leads to the object id. What a blob holds names nothing, so nobody looks into one.
func (w *gitWalk) meet(id string, blob bool) {
	p, at := findIn(w.packs[:w.stay], id)
	if p == nil {
		if met, here := w.loose[id]; here {
			if w.loose[id] = true; !met {
				w.need(w.looseFile(id))
				w.follow(w.looseFile(id), gitPlace{id: id}, blob)
			}
			return
		}
		if p, at = findIn(w.packs[w.stay:], id); p == nil {
			if w.lacks != nil && !gitBuiltIn[id] {
				w.lacks(id, blob)
			}
			return
		}
	}
	if !p.met[at] {
		p.met[at] = true
		w.need(p.name)
		w.follow(p.name, gitPlace{id, p, at}, blob)
	}
}

func (w *gitWalk) need(file string) {
	if w.goes[file] && !w.needed[file] {
		w.needed[file] = true
		w.left--
		w.done = w.left <= 0
	}
}

func (w *gitWalk) follow(file string, at gitPlace, blob bool) {
	if !blob && (w.through == nil || w.through(file)) {
		w.todo = append(w.todo, at)
	}
}

// run follows what was met to its end, or until the walk is done.
func (w *gitWalk) run(ctx context.Context) error {
	for len(w.todo) > 0 && !w.done {
		if err := ctx.Err(); err != nil {
			return err
		}
		at := w.todo[len(w.todo)-1]
		w.todo = w.todo[:len(w.todo)-1]
		o, err := w.open(at)
		if err == nil && o.kind == gitTree {
			err = w.tree(o.data, len(at.id))
		} else if err == nil && o.kind != gitBlob {
			w.header(o.data, w.ends[at.id])
		}
		if err != nil {
			return fmt.Errorf("object %x: %w", at.id, err)
		}
	}
	return nil
}

// header meets what the first lines of a commit or a tag name. end: this clone does not go back beyond the commit.
func (w *gitWalk) header(data []byte, end bool) {
	for {
		line, rest, _ := bytes.Cut(data, []byte("\n"))
		key, id, _ := strings.Cut(string(line), " ")
		switch {
		case key == "parent" && end, key == "tree" && w.only == gitCommit:
		case (key == "tree" || key == "parent" || key == "object") && isObjectID(id):
			w.meet(unhex(id), false)
		default:
			return
		}
		data = rest
	}
}

// tree meets what a tree lists, but for the commits of submodules, which are in another repository.
func (w *gitWalk) tree(data []byte, idLen int) error {
	for len(data) > 0 {
		mode, rest, _ := bytes.Cut(data, []byte(" "))
		nul := bytes.IndexByte(rest, 0)
		if nul < 0 || len(rest) < nul+1+idLen {
			return errGitBroken
		}
		id := string(rest[nul+1 : nul+1+idLen])
		switch strings.TrimLeft(string(mode), "0") {
		case "160000":
		case "40000":
			w.meet(id, false)
		default:
			w.meet(id, true)
		}
		data = rest[nul+1+idLen:]
	}
	return nil
}

// partial reports whether this repository may lack objects that its commits name: a partial clone, or one that takes them from another.
func (w *gitWalk) partial() bool {
	config, err := w.read("config")
	others, oerr := w.read("objects/info/alternates")
	config = bytes.ToLower(config)
	lazy := bytes.Contains(config, []byte("promisor")) || bytes.Contains(config, []byte("partialclone"))
	return err != nil || oerr != nil || len(others) > 0 || lazy
}

// open reads the object at that place: its kind, and what it holds unless it is a blob.
func (w *gitWalk) open(at gitPlace) (gitData, error) {
	if at.p != nil {
		off, err := at.p.offset(at.at)
		if err != nil {
			return gitData{}, err
		}
		return w.packed(at.p, off, 0)
	}
	f, _, err := w.e.fs.openFile(w.e.localPath(w.looseFile(at.id)))
	if err != nil {
		return gitData{}, err
	}
	defer f.Close()
	w.src.Reset(f)
	if err := w.inflate(); err != nil {
		return gitData{}, err
	}
	var kind string
	var size int64
	head := make([]byte, 0, 32)
	for one := []byte{1}; ; head = append(head, one[0]) {
		if _, err := io.ReadFull(w.zr, one); err != nil || len(head) == cap(head) {
			return gitData{}, errors.Join(errGitBroken, err)
		} else if one[0] == 0 {
			break
		}
	}
	if _, err := fmt.Sscanf(string(head), "%s %d", &kind, &size); err != nil {
		return gitData{}, err
	}
	o := gitData{kind: map[string]byte{"commit": gitCommit, "tree": gitTree, "blob": gitBlob, "tag": gitTag}[kind]}
	if o.kind == 0 {
		return o, errGitBroken
	} else if o.kind != gitBlob || w.blobs {
		o.data, err = w.content(size)
	}
	return o, err
}

// text is what the file with the object id has in it, when all of it is here and has that name.
func (w *gitWalk) text(id string) ([]byte, error) {
	at := gitPlace{id: id}
	if _, loose := w.loose[id]; !loose {
		if at.p, at.at = findIn(w.packs, id); at.p == nil && !gitBuiltIn[id] {
			return nil, errGitBroken
		}
	}
	if gitBuiltIn[id] {
		return nil, nil
	}
	w.blobs = true
	o, err := w.open(at)
	w.blobs = false
	if err == nil && (o.kind != gitBlob || !hasObjectID(o.data, id)) {
		err = errGitBroken
	}
	return o.data, err
}

// inflate begins to unpack what src has.
func (w *gitWalk) inflate() (err error) {
	if w.zr == nil {
		w.zr, err = zlib.NewReader(&w.src)
		return err
	}
	return w.zr.(zlib.Resetter).Reset(&w.src, nil)
}

// content is what zr has: size bytes.
func (w *gitWalk) content(size int64) ([]byte, error) {
	if size < 0 || size > maxGitNames {
		return nil, errGitBroken
	}
	data := make([]byte, size)
	_, err := io.ReadFull(w.zr, data)
	return data, err
}

// packed reads the object at off of the pack p. Most are written as what differs from another one there, deep of them in a row so far.
func (w *gitWalk) packed(p *gitPack, off int64, deep int) (gitData, error) {
	if o, ok := p.bases[off]; ok {
		return o, nil
	}
	if p.file == nil {
		f, st, err := w.e.fs.openFile(w.e.localPath(p.name + ".pack"))
		if err != nil {
			return gitData{}, err
		}
		p.file, p.size = f, st.Size
	}
	if off <= 0 || off >= p.size || deep > maxGitDeltas {
		return gitData{}, errGitBroken
	}
	w.src.Reset(io.NewSectionReader(p.file, off, p.size-off))
	b, err := w.src.ReadByte()
	o, size, base := gitData{kind: b >> 4 & 7}, int64(b&15), int64(0)
	for shift := 4; b&0x80 != 0 && err == nil && shift < 60; shift += 7 {
		b, err = w.src.ReadByte()
		size |= int64(b&0x7f) << shift
	}
	switch o.kind {
	case gitOfsDelta:
		if err == nil {
			b, err = w.src.ReadByte()
		}
		back := int64(b & 0x7f)
		for b&0x80 != 0 && err == nil && back < 1<<48 {
			b, err = w.src.ReadByte()
			back = (back+1)<<7 | int64(b&0x7f)
		}
		base = off - back
	case gitRefDelta:
		id := make([]byte, p.idLen)
		if err == nil {
			_, err = io.ReadFull(&w.src, id)
		}
		at := packFind(p.idx, id)
		if at < 0 {
			return gitData{}, errors.Join(errGitBroken, err)
		}
		base, err = p.offset(at)
	case gitBlob:
		if !w.blobs {
			return o, err
		}
	case gitCommit, gitTree, gitTag:
	default:
		return gitData{}, errors.Join(errGitBroken, err)
	}
	if err == nil {
		err = w.inflate()
	}
	if err == nil {
		o.data, err = w.content(size)
	}
	if err != nil || base == 0 {
		return o, err
	}
	from, err := w.packed(p, base, deep+1)
	if err != nil || from.kind == gitBlob && !w.blobs {
		return from, err
	}
	w.keep(p, base, from)
	data, err := patched(from.data, o.data)
	return gitData{from.kind, data}, err
}

// keep keeps the object at off of the pack p, since the next ones are mostly written against it too.
func (w *gitWalk) keep(p *gitPack, off int64, o gitData) {
	if _, kept := p.bases[off]; kept {
		return
	}
	if w.held += len(o.data); w.held > maxGitBases {
		for _, q := range w.packs {
			q.bases = nil
		}
		w.held = len(o.data)
	}
	if p.bases == nil {
		p.bases = map[int64]gitData{}
	}
	p.bases[off] = o
}

// patched makes an object from the one it was written against, and what differs: pieces of that one, and new bytes.
func patched(from, delta []byte) ([]byte, error) {
	number := func() (n int64) {
		for shift := 0; len(delta) > 0 && shift < 60; shift += 7 {
			b := delta[0]
			delta = delta[1:]
			if n |= int64(b&0x7f) << shift; b&0x80 == 0 {
				break
			}
		}
		return n
	}
	was, size := number(), number()
	if was != int64(len(from)) || size > maxGitNames {
		return nil, errGitBroken
	}
	out := make([]byte, 0, size)
	for len(delta) > 0 {
		op := delta[0]
		delta = delta[1:]
		if op&0x80 == 0 { // the next op bytes are new
			if op == 0 || int(op) > len(delta) {
				return nil, errGitBroken
			}
			out, delta = append(out, delta[:op]...), delta[op:]
			continue
		}
		var at, n int
		for i := range 7 { // four bytes of the place, three of the length, each only where its bit is set
			if op&(1<<i) == 0 {
				continue
			} else if len(delta) == 0 {
				return nil, errGitBroken
			}
			if i < 4 {
				at |= int(delta[0]) << (8 * i)
			} else {
				n |= int(delta[0]) << (8 * (i - 4))
			}
			delta = delta[1:]
		}
		if n == 0 {
			n = 0x10000
		}
		if at+n > len(from) || int64(len(out)+n) > size {
			return nil, errGitBroken
		}
		out = append(out, from[at:at+n]...)
	}
	if int64(len(out)) != size {
		return nil, errGitBroken
	}
	return out, nil
}

// openPack reads the list of the pack name.
func (w *gitWalk) openPack(name string) (*gitPack, error) {
	idx, err := w.e.fs.readFile(w.e.localPath(name+".idx"), 1<<30)
	if err != nil {
		return nil, err
	}
	p := &gitPack{name: name, idx: idx, idLen: 20}
	if len(name[strings.LastIndexByte(name, '-')+1:]) == 64 {
		p.idLen = 32
	}
	if len(idx) < gitIdxHeader || binary.BigEndian.Uint32(idx) != 0xff744f63 || binary.BigEndian.Uint32(idx[4:]) != 2 {
		return nil, fmt.Errorf("%s.idx: %w", name, errGitBroken) // version 1 is from before 2008
	}
	count := int(binary.BigEndian.Uint32(idx[gitIdxHeader-4:]))
	if len(idx) < gitIdxHeader+count*(p.idLen+gitIdxPerItem) {
		return nil, fmt.Errorf("%s.idx: %w", name, errGitBroken)
	}
	p.met = make([]bool, count)
	return p, nil
}

// offset is where the object at place i of the list begins in the pack.
func (p *gitPack) offset(i int) (int64, error) {
	offs := p.idx[gitIdxHeader+len(p.met)*(p.idLen+4):]
	at := binary.BigEndian.Uint32(offs[i*4:])
	if at&(1<<31) == 0 {
		return int64(at), nil
	}
	far := offs[len(p.met)*4:] // the pack is larger than 2 GB
	if at &^= 1 << 31; int(at) >= len(far)/8 {
		return 0, errGitBroken
	}
	return int64(binary.BigEndian.Uint64(far[int(at)*8:])), nil
}

// findIn is the first of packs that has the object id, and its place there.
func findIn(packs []*gitPack, id string) (*gitPack, int) {
	for _, p := range packs {
		if len(id) == p.idLen {
			if at := packFind(p.idx, []byte(id)); at >= 0 {
				return p, at
			}
		}
	}
	return nil, 0
}
