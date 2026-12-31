package sync

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Two devices may move one git branch before either has the other's commit. One side then wins as a
// whole, and the commit of the other one stays on a branch beside it (state.md §12.3, D-400). The
// router sees each move because every ref travels as its own file: a file that git only packed away
// (gc, pack-refs) is no delete, and a ref whose new commit stands in packed-refs alone gets its file
// back.

// maxRefBytes bounds the files read here for a commit id: packed-refs, a ref, HEAD.
const maxRefBytes = 64 << 20

// isPackedRefs reports the packed-refs file of a repository, a submodule's too. A branch of that name in one counts as well: no line of it
// names a ref.
func isPackedRefs(p string) bool {
	_, inner, _ := gitDirOf(p)
	return inner == "packed-refs" || inSubmodule(inner) && baseOf(inner) == "packed-refs"
}

// remoteRef reports a branch of another repository as the last fetch saw it: the next fetch writes
// it again, so it is never kept.
func remoteRef(ref string) bool { return strings.HasPrefix(ref, "refs/remotes/") }

// isHead reports the HEAD of a repository or of a linked worktree.
func isHead(inner string) bool {
	return inner == "HEAD" || strings.HasPrefix(inner, "worktrees/") && strings.HasSuffix(inner, "/HEAD") && strings.Count(inner, "/") == 2
}

// keepsCommit reports a file inside .git whose commit is kept: a ref, or a HEAD that is detached.
func keepsCommit(inner string) bool {
	return strings.HasPrefix(inner, "refs/") && !remoteRef(inner) || isHead(inner)
}

// gitLocked reports a file that git changes only while it holds <file>.lock, a lock its commands
// wait for: a ref, HEAD and packed-refs.
func gitLocked(p string) bool {
	_, inner, _ := gitDirOf(p)
	if inSubmodule(inner) {
		return namesCommit(inner) && isRefFile(inner)
	}
	return strings.HasPrefix(inner, "refs/") || inner == "packed-refs" || isHead(inner)
}

// refFile is the file of a ref at commit id as git writes it, and its content id.
func refFile(id string) ([]byte, string) {
	b := []byte(id + "\n")
	return b, digestBytes(b).ContentID
}

// packedFile is a packed-refs file this engine has read: its stat, its content id and its refs.
type packedFile struct {
	st        localStat
	contentID string
	refs      map[string]string
}

// packedRefs reads the packed-refs of .git directory g on this disk; without one it has no refs. A
// line that names no path below refs/ is none git wrote, and no file is ever written for it.
func (e *engine) packedRefs(g string) (packedFile, error) {
	p := joinPath(g, "packed-refs")
	st, err := e.lstatPath(p)
	if err != nil || st.Kind == kindNone {
		return packedFile{}, err
	}
	if f, ok := e.packed[g]; ok && unchanged(st, f.st) {
		return f, nil
	}
	data, err := e.fs.readFile(e.localPath(p), maxRefBytes)
	if err != nil {
		return packedFile{}, err
	}
	f := packedFile{st: st, contentID: digestBytes(data).ContentID, refs: parsePackedRefs(data)}
	for ref := range f.refs {
		if !strings.HasPrefix(ref, "refs/") || pathRule(ref) != "" {
			delete(f.refs, ref)
		}
	}
	e.packed[g] = f
	return f, nil
}

// syncedRefs are the refs that the packed-refs at p names, for its new record with content cid; nil
// when the disk has moved on.
func (e *engine) syncedRefs(p, cid string) map[string]string {
	f, err := e.packedRefs(parentOf(p))
	if err != nil || f.contentID != cid {
		return nil
	}
	refs := map[string]string{}
	for ref, id := range f.refs {
		if !remoteRef(ref) {
			refs[ref] = id
		}
	}
	return refs
}

// synced reports whether commit id is the one ref had when this device and the router last agreed
// on it. A record from before record.Refs cannot tell and counts as such a one, but not that of a packed-refs that never was on this
// disk: it says nothing about the one here.
func (e *engine) synced(g, ref, id string) bool {
	if r := e.recs[joinPath(g, ref)]; r.remote() {
		_, cid := refFile(id)
		return r.ContentID == cid
	}
	r := e.recs[joinPath(g, "packed-refs")]
	return r != nil && (r.Refs == nil && r.observed() || r.Refs[ref] == id)
}

// asItCame reports whether the packed-refs f of .git directory g is the one that this device synced last, and names commit
// id for ref: then that is no move of git's here, whatever the file of the ref said.
func (e *engine) asItCame(g string, f packedFile, ref, id string) bool {
	r := e.recs[joinPath(g, "packed-refs")]
	return r.observed() && unchanged(f.st, r.Local) && r.Refs[ref] == id
}

// olderPacked reports a ref whose file is gone here while the packed-refs of another device names another commit for it, one
// that it had before: git here would show that one, and the next commit would leave out what the router has.
func (e *engine) olderPacked(p string) bool {
	g, inner := e.repoPath(p)
	if !strings.HasPrefix(inner, "refs/") || remoteRef(inner) {
		return false
	}
	f, err := e.packedRefs(g)
	id := f.refs[inner]
	return err == nil && id != "" && !e.synced(g, inner, id) && e.asItCame(g, f, inner, id)
}

// packedAway reports a ref, or a folder of refs, that git still has although its files are gone: gc
// and pack-refs moved them into packed-refs. That is no delete.
func (e *engine) packedAway(p string) bool {
	g, inner := e.repoPath(p)
	if !strings.HasPrefix(inner, "refs/") {
		return false
	}
	f, err := e.packedRefs(g)
	if err != nil {
		return true // not known: nothing is deleted
	}
	still := func(ref, id string) bool { return !remoteRef(ref) || e.synced(g, ref, id) }
	if id, ok := f.refs[inner]; ok {
		return still(inner, id) && !e.olderPacked(p)
	}
	for ref, id := range f.refs {
		if isUnder(ref, inner) && still(ref, id) {
			return true
		}
	}
	return false
}

// unpackScanned gives the refs that moved since the last sync their files back where a scan found a
// packed-refs, and puts the files into the scan. In a repository that is new to the router these are its
// branches: another device may have a file for one of them, which would hide this one's commit.
func (e *engine) unpackScanned(out *scanOut) {
	for p, it := range out.items {
		if !isPackedRefs(p) {
			continue
		}
		if r := e.recs[p]; r != nil && r.Refs == nil && it.digest == nil { // from before record.Refs
			cp := *r
			e.setRec(p, &cp)
		} else if err := e.unpack(parentOf(p), nil, out); err != nil {
			e.log.Warn("giving a packed ref its file back", "path", p, "err", err)
			it.unstable = true // it goes up with those files or not at all
			e.retryLater(p)
		}
	}
}

// unpack gives refs that stand in the packed-refs of .git directory g alone their files back: those
// that moved since the last sync, so that they travel like any other. When the router's packed-refs
// is about to replace this one, stored are its refs, and it is those that git here would then show
// at another commit or not at all.
func (e *engine) unpack(g string, stored map[string]string, out *scanOut) error {
	f, err := e.packedRefs(g)
	r := e.recs[joinPath(g, "packed-refs")]
	if err != nil || stored == nil && r.observed() && unchanged(f.st, r.Local) {
		return err // nothing moved
	}
	for ref, id := range f.refs {
		synced, p := e.synced(g, ref, id), joinPath(g, ref)
		newTag := !strings.HasPrefix(ref, "refs/heads/") && e.recs[p] == nil // no branch, and it never had a file that syncs
		switch {
		case stored == nil && !e.goesAsFile(g, ref, id):
		case stored != nil && stored[ref] == id: // git shows the same commit then
		case stored != nil && (synced && !e.recs[p].observed() || !synced && remoteRef(ref)): // in packed-refs all along
		case newTag && stored[ref] != "" && (r == nil || r.Refs[ref] != stored[ref]):
			// Both devices made that tag. A file for the one here would hide the other one everywhere: that one stays, and this one is
			// kept, unless a file of its own hides it here already.
			st, err := e.lstatPath(p)
			if err == nil && st.Kind == kindNone {
				err = e.keepCommit(p, id, e.deviceName(), time.Unix(0, f.st.MtimeNs), 0)
			}
			if err != nil {
				return err
			}
		default:
			if err := e.giveFile(g, ref, f, out); err != nil {
				return err
			}
		}
	}
	return nil
}

// goesAsFile reports whether ref, at commit id in the packed-refs of .git directory g, moved since the last sync, so that it goes up in a file
// of its own. The tags of a clone do not: those that the router's packed-refs does not have get their files when it comes. Neither do the
// branches of another repository (remoteRef).
func (e *engine) goesAsFile(g, ref, id string) bool {
	return !e.synced(g, ref, id) && !remoteRef(ref) && (strings.HasPrefix(ref, "refs/heads/") || ref == "refs/stash" ||
		e.recs[joinPath(g, "packed-refs")].observed() || e.recs[joinPath(g, ref)] != nil)
}

// withItsRefs takes a packed-refs out of batch that would go up without a ref that moved: git packed that one once more after the scan had
// given it its file back (unpack). The router would have the commit in packed-refs alone, where no other device looks for it beside the older
// file of the ref, and with the next commit of one of them nothing would name it any more (state.md §12.3). The next look gives the file back.
func (e *engine) withItsRefs(batch []change) []change {
	goes := map[string]string{}
	for _, c := range batch {
		goes[c.path] = c.contentID()
	}
	return slices.DeleteFunc(batch, func(c change) bool {
		if c.op != contract.OpPut || !isPackedRefs(c.path) {
			return false
		}
		g := parentOf(c.path)
		f, err := e.packedRefs(g)
		alone := err != nil || f.contentID != c.contentID() || e.packedAlone(g, f, goes)
		if alone {
			e.markDirty(c.path)
		}
		return alone
	})
}

// packedAlone reports whether a ref that moved is in the packed-refs f of .git directory g alone: goes, path to content, has no file of it, and
// neither has the disk. When there is one, git reads that, and it goes up by itself.
func (e *engine) packedAlone(g string, f packedFile, goes map[string]string) bool {
	for ref, id := range f.refs {
		if _, cid := refFile(id); goes[joinPath(g, ref)] == cid || !e.goesAsFile(g, ref, id) {
			continue
		}
		if st, err := e.lstatPath(joinPath(g, ref)); err != nil || st.Kind == kindNone {
			return true
		}
	}
	return false
}

// afterItsCommit leaves out of batch the refs whose commit no look has seen yet, or a pack, which can hold it or the ones before it: git made
// them after the scan had listed the objects, or a small look read the ref alone. The router gets a branch after its commit (state.md §12.2):
// whoever has the branch before that waits for the commit, and when the repository is deleted here first, for one that never comes. While a
// ref waits, no object of the repository is deleted there (refsWait).
func (e *engine) afterItsCommit(batch []change) []change {
	return slices.DeleteFunc(batch, func(c change) bool {
		g, inner := e.repoPath(c.path)
		if c.op != contract.OpPut || c.keeps != "" || !keepsCommit(inner) {
			return false
		}
		data, _ := e.fs.readFile(c.name, maxRefBytes)
		id := strings.TrimSpace(string(data))
		if !isObjectID(id) {
			return false
		}
		objects := joinPath(g, "objects")
		p, k, now := joinPath(objects, id[:2]+"/"+id[2:]), "commit\x00"+c.path, e.clock().Now()
		st, err := e.lstatPath(p)
		since, waits := e.gitWait[k]
		unseen := err == nil && (st.Kind == kindFile && e.recs[p] == nil && !e.upRules.decide(p, false).excluded || e.newPack(objects))
		if !unseen || waits && now.Sub(since) >= contract.GitLockMaxWaitMs*time.Millisecond {
			delete(e.gitWait, k)
			return false
		}
		again := e.retryLater
		if !waits {
			e.gitWait[k], again = now, func(p string) { e.markDirty(p) }
		}
		for _, n := range e.dirNames(objects) { // the commits before it, and their files, can be new too
			again(joinPath(objects, n))
		}
		again(c.path)
		return true
	})
}

// newPack reports a pack of git's in the folder objects that no look has seen.
func (e *engine) newPack(objects string) bool {
	return slices.ContainsFunc(e.dirNames(joinPath(objects, "pack")), func(n string) bool {
		p := joinPath(objects, "pack/"+n)
		if !strings.HasPrefix(n, "pack-") || !strings.HasSuffix(n, ".pack") || e.recs[p] != nil {
			return false
		}
		st, err := e.lstatPath(p)
		return err == nil && st.Kind == kindFile && st.Size <= contract.MaxFileBytes && !e.upRules.decide(p, false).excluded
	})
}

// giveFile gives a ref of the packed-refs f in .git directory g a file of its own, unless it has one.
// out: the scan that takes it along; nil: the next one does.
func (e *engine) giveFile(g, ref string, f packedFile, out *scanOut) error {
	p := joinPath(g, ref)
	if st, err := e.lstatPath(p); e.fs.unread(err) {
		return err
	} else if err != nil || st.Kind != kindNone {
		return nil
	}
	// The time of packed-refs tells an edit after a lost lease from one before it (state.md §8.2).
	content, cid := refFile(f.refs[ref])
	if e.isStill(p) { // git sees no difference, and without the file its commit would not go up (state.md §8.4)
		e.stand.door = e.localPath(p)
		defer func() { e.stand.door = "" }()
	}
	st, err := e.newRef(p, content, f.st.MtimeNs/1e6)
	switch r := e.recs[p]; {
	case errors.Is(err, errLocalChanged): // git wrote it meanwhile
	case err != nil:
		return err
	case r.remote() && r.ContentID == cid:
		cp := *r
		cp.Local, cp.LocalName = st, ""
		cp.Local.Mounted = underAny(p, e.mounts)
		e.setRec(p, &cp)
	case out == nil:
		e.markDirty(p)
	default:
		d := digestBytes(content)
		out.items[p] = &localItem{path: p, name: e.localPath(p), st: st, digest: &d}
	}
	return nil
}

// newRef writes the file of the ref at space path p, which has none (else errLocalChanged).
func (e *engine) newRef(p string, content []byte, mtimeMs int64) (localStat, error) {
	return e.fs.writeFile(e.localPath(p), false, mtimeMs, func(w ioWriter) error { _, err := w.Write(content); return err },
		func(cur localStat) error {
			if cur.Kind != kindNone {
				return errLocalChanged
			}
			return nil
		})
}

// beingPacked is an error, as for a lock of git's, while git can be about to delete the file of a ref here that the packed-refs of
// .git directory g names too: git writes packed-refs, gives its lock back, and takes those files away after that, in a few
// milliseconds. With another packed-refs in its place by then, whose refs are stored, the ref would stand nowhere (D-1201).
func (e *engine) beingPacked(g string, stored map[string]string) error {
	f, err := e.packedRefs(g)
	if err != nil || e.clock().Now().Sub(time.Unix(0, f.st.CtimeNs)).Abs() >= gitRetry {
		return err
	}
	if r := e.recs[joinPath(g, "packed-refs")]; r.observed() && unchanged(f.st, r.Local) && r.Writer != e.deviceID() {
		return nil // it came from another device: no git packs here
	}
	for ref, id := range f.refs {
		if stored[ref] == id || remoteRef(ref) {
			continue
		}
		// A file that is newer than packed-refs was not there when git packed.
		if st, err := e.lstatPath(joinPath(g, ref)); err != nil || st.Kind != kindFile || st.CtimeNs > f.st.CtimeNs {
			continue
		}
		if now, err := e.commitOf(g, ref); err == nil && now == id {
			return &os.PathError{Op: "lock", Path: e.localPath(joinPath(g, "packed-refs")), Err: syscall.EEXIST}
		}
	}
	return nil
}

// beforeGit runs right before j writes a path inside .git, and keeps what git here would no longer
// show then. With an error the path is not written.
func (e *engine) beforeGit(ctx context.Context, j *dlJob) error {
	g, inner := e.repoPath(j.it.path)
	branch, to := j.it.path, strings.TrimSpace(string(j.data))
	if isHead(inner) { // a checkout that syncs comes to stand on that branch
		ref, _ := strings.CutPrefix(to, "ref: ")
		branch, to = joinPath(g, ref), ""
	}
	if err := e.letBranchGo(ctx, branch, to, j.it.writer); err != nil {
		return err
	}
	if e.mayHide(j) {
		if err := e.keepShown(ctx, j.it, j.data); err != nil {
			return err
		}
	}
	switch {
	case e.isShallow(j.it.path):
		w := &gitWalk{e: e, git: parentOf(j.it.path)}
		had, err := w.read("shallow")
		e.gitEnds[w.git] = hexIDs(had)
		return err
	case inner == "packed-refs":
		stored := parsePackedRefs(j.data)
		if err := e.beingPacked(g, stored); err != nil {
			return err
		}
		if err := e.letPackedGo(ctx, g, stored, j.it); err != nil {
			return err
		}
		return e.unpack(g, stored, nil)
	case strings.HasPrefix(inner, "refs/") && j.expect.Kind == kindNone:
		// The file would hide a commit of this device that stands in packed-refs.
		f, err := e.packedRefs(g)
		if id := f.refs[inner]; id != "" && !remoteRef(inner) && !e.synced(g, inner, id) && !e.asItCame(g, f, inner, id) &&
			id != strings.TrimSpace(string(j.data)) {
			return e.giveFile(g, inner, f, nil)
		}
		return err
	case j.it.force && j.expect.Kind == kindFile && inner == stashLog:
		if e.asSynced(j.it.path, j.expect, e.recs[j.it.path]) {
			return nil
		}
		return e.keepStashes(ctx, j.it.path, true)
	case j.expect.Kind == kindFile && isIndex(inner): // what is staged is in no commit, and perhaps in no file any more
		data, err := e.fs.readFile(e.localPath(j.it.path), maxIndexBytes)
		if err == nil && (j.it.force && indexStaged(data) || dropsStaged(data, j.data)) {
			err = e.putGitAside(j.it.path, data)
		}
		return err
	case j.it.force && j.expect.Kind == kindFile:
		return e.keepOwn(j.it.path)
	}
	return nil
}

// behind reports whether the file at p inside .git, in a folder that the router fills, is only an earlier state of its
// version en there: the disk went back, or it has an older copy of the repository (state.md §12.3). git's log says so when
// all of the log here is the start of the router's. Nor is anything lost with a file that a power cut left without its
// text, or with an object that is shorter than the router's.
func (e *engine) behind(ctx context.Context, p string, cur localStat, en *contract.Entry) (bool, error) {
	g, inner := e.repoPath(p)
	log := inner
	switch {
	case gitObject(p):
		return cur.Size < en.Size, nil
	case cur.Size == 0:
		return true, nil
	case strings.HasPrefix(inner, "refs/"):
		log = "logs/" + inner
	case isHead(inner), isIndex(inner):
		log = joinPath(parentOf(inner), "logs/HEAD")
	case !strings.Contains("/"+inner, "/logs/"):
		return false, nil
	}
	stored, _, err := e.hubNow(ctx, joinPath(g, log))
	if err != nil || stored == nil || stored.Kind != contract.EntryFile {
		return false, err
	}
	var there bytes.Buffer
	if err := e.writeChunks(ctx, &there, stored.Chunks); err != nil {
		return false, err
	}
	here, err := e.fs.readFile(e.localPath(joinPath(g, log)), maxRefBytes)
	if err != nil && !isNotExist(err) || !bytes.HasPrefix(there.Bytes(), here) {
		return false, nil
	}
	if !keepsCommit(inner) {
		return true, nil
	}
	data, err := e.fs.readFile(e.localPath(p), maxRefBytes)
	id := strings.TrimSpace(string(data))
	return err == nil && (!isObjectID(id) || bytes.Contains(there.Bytes(), []byte(id))), nil
}

// emptied takes back a change that leaves a HEAD, a ref, an index, packed-refs or config without text (state.md §12.3): git
// never does that, a power cut can, and on every machine it goes to nobody could work in the repository.
func (e *engine) emptied(c change) bool {
	if c.op != contract.OpPut || c.kind != contract.EntryFile || c.digest.Size > 0 || !e.wantsText(c.path) {
		return false
	}
	if e.recs[c.path].remote() {
		e.fetchAgain(c.path)
		e.refetch[c.path] = true
	}
	return true
}

// wantsText reports a file of git that is never without text.
func (e *engine) wantsText(p string) bool {
	_, inner := e.repoPath(p)
	return isHead(inner) || isIndex(inner) || strings.HasPrefix(inner, "refs/") || inner == "packed-refs" || inner == "config"
}

// keptDigits is how much of the commit id stands in the name of a kept branch, or all of it when
// that name holds another commit.
const keptDigits = 8

// keptRef names the ref that keeps commit id, which device had at the ref or HEAD inner since at: a
// branch beside the first. Tags, the stash and other refs go to refs/lunafold/conflicts/, which `git
// branch` does not list. A repeat, and both sides, get the same name.
func keptRef(inner, device, id string, digits int, at time.Time) string {
	device = refComponent(device)
	branch, ok := strings.CutPrefix(inner, "refs/heads/")
	if isHead(inner) {
		branch, ok = "detached", true
	}
	if !ok {
		when := at.UTC().Format("20060102T150405Z")
		if digits > keptDigits { // the same tag, twice in a second
			when += "-" + id
		}
		return "refs/lunafold/conflicts/" + device + "/" + when + "/" + inner
	}
	end := "-from-" + device + "-" + id[:digits]
	return "refs/heads/" + joinPath(parentOf(branch), truncateUTF8(baseOf(branch), contract.SegmentMaxBytes-len(end))+end)
}

// keepOwn keeps the commit that the ref or the detached HEAD at p names here, before another device's
// version takes its place.
func (e *engine) keepOwn(p string) error {
	g, inner := e.repoPath(p)
	st, err := e.lstatPath(p)
	if err != nil || st.Kind != kindFile || !keepsCommit(inner) {
		return err
	}
	data, err := e.fs.readFile(e.localPath(p), maxRefBytes)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(string(data))
	_, cid := refFile(id)
	if r := e.recs[p]; !isObjectID(id) || r.remote() && r.ContentID == cid || isHead(inner) && e.onRef(g, id) {
		return nil
	}
	return e.keepCommit(p, id, e.deviceName(), time.Unix(0, st.MtimeNs), 0)
}

// nameHeld keeps what this computer committed itself in a submodule while a server's change of the branch, or of the HEAD, at p waits for
// the owner's yes (state.md §10.4): p does not go up before that, and the commit would stay on this computer alone.
func (e *engine) nameHeld(p string) {
	if _, inner, _ := gitDirOf(p); !inSubmodule(inner) {
		return
	}
	if err := e.keepOwn(p); err != nil {
		e.log.Warn("naming a commit beside a branch that waits for a yes", "path", p, "err", err)
		e.retryLater(p)
	}
}

// keepCommit gives commit id, which device had at the ref or HEAD p since at, a ref of its own here
// (keptRef). n: it is the stash's entry stash@{n}, an older one.
func (e *engine) keepCommit(p, id, device string, at time.Time, n int) error {
	g, inner := e.repoPath(p)
	content, cid := refFile(id)
	for _, digits := range []int{keptDigits, len(id)} {
		kept := joinPath(g, keptRef(inner, device, id, digits, at))
		if n > 0 {
			kept += fmt.Sprintf("-%d", n)
		}
		_, err := e.newRef(kept, content, 0)
		if err == nil {
			e.noteCopyFrom(kept, p, device)
			e.warnBranch(kept, p, device)
			if device == e.deviceName() && (strings.HasPrefix(inner, "refs/heads/") || isHead(inner)) {
				e.noteAside(p, kept, false)
			}
			return nil
		}
		if !errors.Is(err, errLocalChanged) {
			return err
		}
		if d, _, err := e.hashFile(e.localPath(kept)); err == nil && d.ContentID == cid {
			return nil
		}
	}
	return nil // someone has gone on with the kept branch
}

// staysWhole reports whether the delete it of another device, of what r has inside a .git folder, does not count here, because
// the repository stays, or the submodule or the worktree in it that has the file (repoStays). Nor does any later one of what the router had
// in it by then: a delete that comes in several commits, its objects last (state.md §12.2).
func (e *engine) staysWhole(it applyItem, r *record) bool {
	g, inner, _ := gitDirOf(it.path)
	if inner == "" || it.writer == e.deviceID() {
		return false
	}
	for _, part := range e.gitParts(it.path) {
		stays := e.repoStays(part)
		if stays && it.seq > e.meta.Stays[part] {
			if e.meta.Stays == nil {
				e.meta.Stays = map[string]int64{}
			}
			e.meta.Stays[part], e.metaDirty = it.seq, true
		}
		if at, marked := e.meta.Stays[part]; stays || marked && r.Version <= at {
			return true
		}
	}
	if !e.treeNeeds(g, inner) {
		return false
	}
	if f, err := e.packedRefs(g); err == nil && f.refs[inner] != "" { // else it goes with this packed-refs, for that of the other repository
		if err := e.giveFile(g, inner, f, nil); err != nil {
			e.log.Warn("giving a packed branch of a worktree its file back", "path", it.path, "err", err)
		}
	}
	return true
}

// treeNeeds reports whether the ref whose file, or log, inner is in the .git folder g has to stay for a worktree here. That one stays
// though another repository came to this place, and stands on that branch, or, without one, at the commit to which this device gave the
// name.
func (e *engine) treeNeeds(g, inner string) bool {
	ref := strings.TrimPrefix(inner, "logs/")
	if !strings.HasPrefix(ref, "refs/heads/") && !isUnder(ref, treeRefs) {
		return false
	}
	return slices.ContainsFunc(e.dirNames(joinPath(g, "worktrees")), func(n string) bool {
		entry := joinPath(g, "worktrees/"+nfc(n))
		return (e.headOf(entry) == "ref: "+ref || ref == joinPath(treeRefs, e.deviceID()+"/"+treeRefName(n))) &&
			(e.repoStays(entry) || !e.goes(joinPath(entry, "HEAD")) && e.ofFormer(entry) && e.treeIsHere(entry))
	})
}

// repoStays reports whether part of a .git folder (gitParts), which another device deletes now, stays here as a whole (state.md §12.3,
// D-1133): that device deleted it, or gave it another place, while a branch moved in it that it had not seen. File by file only what
// changed would stay, a commit without a HEAD and without the ones before it. And what git keeps about a worktree that is on this disk
// stays when another repository came to the place of its own: nobody removed that worktree. It looks once in each phase, since somebody
// can commit while the files of the new name arrive.
func (e *engine) repoStays(part string) bool {
	stays, looked := e.gitStays[part]
	tree := treeEntry(part) == part || baseOf(parentOf(part)) == "worktrees"
	if !looked && (e.goes(joinPath(part, "HEAD")) || e.goes(joinPath(part, "config")) || tree && e.goes(joinPath(part, "gitdir"))) {
		e.upRules.reset()
		if stays = e.refStays(part) || tree && e.ofFormer(part) && e.treeIsHere(part); !stays {
			delete(e.meta.Stays, part)
			e.metaDirty = true
		}
	}
	e.gitStays[part] = stays
	return stays
}

// ofFormer reports whether entry is from before another repository came to this place: with that one the router gives the folder around it
// a new version (§4.1). The entry of a worktree outside the linked folder does not sync, and has none.
func (e *engine) ofFormer(entry string) bool {
	in := parentOf(parentOf(entry))
	r, around := e.recs[joinPath(entry, "HEAD")], e.recs[in]
	return around.remote() && (r == nil && e.justCame(in) || r != nil && r.Version < around.Version)
}

// treeIsHere reports whether the worktree of entry is on this disk: the file .git in its folder, to which the file gitdir leads.
func (e *engine) treeIsHere(entry string) bool {
	text, err := e.fs.readFile(e.localPath(joinPath(entry, "gitdir")), maxRuleBytes)
	dir, _, _ := treeFolder(e.fs, e.localPath(entry), text, false, true)
	if err != nil || dir == "" {
		return false
	}
	st, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil && st.Mode().IsRegular()
}

// refStays reports whether a file that names commits, or an index with something staged, in dir of a .git folder on this disk
// stays when the changes that are being applied have gone through: another one than this device synced last, or one that the
// router still has.
func (e *engine) refStays(dir string) bool {
	names := e.dirNames(dir)
	for _, n := range names {
		p := joinPath(dir, nfc(n))
		_, inner, _ := gitDirOf(p)
		st, err := e.lstatPath(p)
		switch r := e.recs[p]; {
		case err != nil || e.upRules.decide(p, st.Kind == kindDir).excluded: // a lock, or what lost to another device before
		case st.Kind == kindDir:
			if (n != "objects" || !slices.Contains(names, "HEAD")) && e.refStays(p) {
				return true
			}
		case e.asSynced(p, st, r) && (!r.remote() || e.goes(p)) && !(namesCommit(inner) && e.unseen(p)): // the delete has seen it
		case namesCommit(inner):
			return true
		case isIndex(inner):
			if data, _ := e.fs.readFile(e.localPath(p), maxIndexBytes); indexStaged(data) {
				return true
			}
		}
	}
	return false
}

// namesCommit reports a file inside .git that says where a branch, a tag, a stash or HEAD is, or was: also one of a linked
// worktree or of a submodule.
func namesCommit(inner string) bool {
	b := baseOf(inner)
	return b == "HEAD" || b == "packed-refs" || strings.Contains("/"+inner, "/refs/")
}

// goes reports whether a delete of p, inside a .git, is one of the changes that are being applied, or waits.
func (e *engine) goes(p string) bool {
	it, waits := e.deferred[p]
	return e.gitGoes[p] || waits && it.op == contract.OpDelete
}

// wholeRepos are the repositories, those of submodules and the entries of worktrees that deletes take away as a whole: git deletes no
// HEAD.
func wholeRepos(deletes []change) (parts []string) {
	for _, c := range deletes {
		if _, inner, _ := gitDirOf(c.path); baseOf(inner) == "HEAD" && !strings.Contains("/"+inner, "/refs/") && !strings.Contains("/"+inner, "/logs/") {
			parts = append(parts, parentOf(c.path))
		}
	}
	return parts
}

// goWhole ends the delete of the repositories that do not stay (repoStays), and of those of submodules, so that no half of one is left in
// the router.
func (e *engine) goWhole() {
	for p := range e.gitGoes {
		part := parentOf(p)
		if b := baseOf(p); b != "HEAD" && b != "config" || !slices.Contains(e.gitParts(p), part) {
			continue
		}
		if e.otherName(part) != "" {
			continue // the repository that has this place now is not the one that was deleted (D-1565)
		}
		if !e.indexLocked(part) && !e.repoStays(part) {
			e.clearGit(part)
			for d := part; (d == part || e.recs[d].left()) && e.removeDir(e.localPath(d)) == nil; d = parentOf(d) {
				e.markDirty(d)
			}
		}
	}
}

// clearGit takes off this disk what git wrote in dir, in the .git of a deleted repository, meanwhile: its index, in which nothing
// is staged (refStays) and which waits on every other device for objects that are gone, and what the router has by now. The next
// scan deletes it there too. Any other file that changed here stays, as everywhere, and so does what never syncs.
func (e *engine) clearGit(dir string) {
	for _, n := range e.dirNames(dir) {
		p, name := joinPath(dir, nfc(n)), joinPath(e.localPath(dir), n)
		_, inner, _ := gitDirOf(p)
		_, waits := e.deferred[p]
		st, err := e.lstatPath(p)
		switch {
		case err != nil || waits || e.reviewHeld(p) || e.upRules.decide(p, st.Kind == kindDir).excluded:
			continue
		case st.Kind == kindDir:
			e.clearGit(p)
			err = e.removeDir(name)
		case isIndex(inner) || e.recs[p].remote() && e.asSynced(p, st, e.recs[p]):
			if err = e.keepUnsigned(p, name); err == nil {
				err = e.fs.removeSame(name, st)
			}
		default:
			continue
		}
		if err == nil {
			e.markDirty(p)
		}
	}
}

// deletedHere takes the change it of another device in a repository that was deleted here, or got another place, before the
// router knows of that (state.md §12.3, D-1133). A branch that moved, or something staged, brings all of the repository back. The same
// holds for a submodule and a worktree inside a repository that is another one by now.
// Any other file of git, such as the index that a git status wrote anew, goes with the repository: then its version is noted,
// and that is all.
func (e *engine) deletedHere(ctx context.Context, it applyItem) (bool, error) {
	_, inner, _ := gitDirOf(it.path)
	r := e.recs[it.path]
	if it.entry == nil || it.know || !gitMeta(it.path) || it.writer == e.deviceID() || r != nil && r.Version >= it.seq && !e.signs() {
		return false, nil
	}
	parts := e.gitParts(it.path)
	gone := slices.IndexFunc(parts, func(part string) bool {
		head := joinPath(part, "HEAD")
		if !e.recs[head].observed() {
			return false
		}
		st, err := e.lstatPath(head)
		return err == nil && st.Kind == kindNone
	})
	if gone < 0 {
		return false, nil
	}
	work := namesCommit(inner)
	if isIndex(inner) {
		var index bytes.Buffer
		err := e.writeChunks(ctx, &index, it.entry.Chunks)
		if err != nil && (ctx.Err() != nil || e.retryable(err)) {
			return false, err
		}
		work = err != nil || indexStaged(index.Bytes())
	}
	if work {
		e.restoreTree(parts[gone], nil)
	}
	if work || !r.observed() {
		return false, nil
	}
	goes := *r
	goes.setRemote(it.entry)
	e.setRec(it.path, &goes)
	return true, nil
}

// rebasing reports whether git on this device is in the middle of a rebase of the branch at p, in the
// repository or in a linked worktree. A rebase on another device leaves the same files here; their
// writer tells the two apart.
func (e *engine) rebasing(p string) bool {
	g, inner := e.repoPath(p)
	if !strings.HasPrefix(inner, "refs/heads/") {
		return false
	}
	dirs := []string{g}
	for _, n := range e.dirNames(joinPath(g, "worktrees")) {
		dirs = append(dirs, joinPath(g, "worktrees/"+n))
	}
	for _, d := range dirs {
		for _, f := range []string{joinPath(d, "rebase-merge/head-name"), joinPath(d, "rebase-apply/head-name")} {
			data, err := e.fs.readFile(e.localPath(f), maxRefBytes)
			mine := err == nil && strings.TrimSpace(string(data)) == inner || e.fs.unread(err) // not known: as if it were
			if r := e.recs[f]; mine && (!r.remote() || r.Writer == e.deviceID()) {
				return true
			}
		}
	}
	return false
}

// standFast leaves the branch that j would move where git has it here, in the middle of a rebase: git
// itself never moves such a branch, and `git rebase --abort` would set it back without a word. The
// other device's commit gets a branch beside it, and the value here goes up.
func (e *engine) standFast(j *dlJob) error {
	p, en := j.it.path, j.it.entry
	g, inner := e.repoPath(p)
	if id := strings.TrimSpace(string(j.data)); isObjectID(id) {
		if err := e.keepCommit(p, id, en.DeviceName, time.UnixMilli(en.MtimeMs), 0); err != nil {
			return err
		}
	}
	if j.expect.Kind == kindNone { // git has it in packed-refs
		f, err := e.packedRefs(g)
		if err == nil && f.refs[inner] != "" {
			err = e.giveFile(g, inner, f, nil)
		}
		if err != nil {
			return err
		}
	}
	e.recordEntry(p, en, localStat{Kind: kindFile}, j.name) // not what is here: the next scan sends that
	e.markDirty(p)
	return nil
}

// stashLog is git's log of the stash: refs/stash names only the newest entry, the log all of them.
const stashLog = "logs/refs/stash"

// keepStashes keeps the older entries of the log of the stash at p that loses, this device's (mine) or
// the stored one, unless the other log has them too. The newest one is refs/stash itself.
func (e *engine) keepStashes(ctx context.Context, p string, mine bool) error {
	en, known, err := e.hubNow(ctx, p)
	if mine && !known { // the hub shows nothing that counts: all of them are kept
		en = &contract.Entry{Kind: contract.EntryFile}
	}
	if err != nil || en == nil || en.Kind != contract.EntryFile {
		return err
	}
	var stored bytes.Buffer
	if err := e.writeChunks(ctx, &stored, en.Chunks); err != nil {
		return err
	}
	here, err := e.fs.readFile(e.localPath(p), maxRefBytes)
	if err != nil {
		return err
	}
	lost, won, device, at := stored.Bytes(), here, en.DeviceName, time.UnixMilli(en.MtimeMs)
	if mine {
		st, err := e.lstatPath(p)
		if err != nil {
			return err
		}
		lost, won, device, at = here, stored.Bytes(), e.deviceName(), time.Unix(0, st.MtimeNs)
	}
	g, _ := e.repoPath(p)
	return e.keepStashed(g, lost, won, device, at)
}

// keepStashed keeps the older entries of the log of a stash of repository g, lost, that the log won does not have.
func (e *engine) keepStashed(g string, lost, won []byte, device string, at time.Time) error {
	entries := strings.Split(strings.TrimSpace(string(lost)), "\n")
	for n := 1; n < len(entries); n++ { // as git counts them: stash@{n}
		f := strings.Fields(entries[len(entries)-1-n])
		if len(f) < 2 || !isObjectID(f[1]) || bytes.Contains(won, []byte(" "+f[1]+" ")) {
			continue
		}
		if err := e.keepCommit(joinPath(g, "refs/stash"), f[1], device, at, n); err != nil {
			return err
		}
	}
	return nil
}

// current is the record of p as the router has it up to version seq: the one here when the pull has read
// that far, else as its index says.
func (e *engine) current(ctx context.Context, p string, seq int64) (*record, error) {
	if e.feedPos >= seq {
		return e.recs[p], nil
	}
	en, known, err := e.hubNow(ctx, p)
	if err == nil && !known {
		return e.recs[p], nil
	}
	if err != nil || en == nil {
		return nil, err
	}
	r := &record{}
	r.setRemote(en)
	return r, nil
}

// checkedOutBy names the device that moved HEAD, or the branch it names, since the index that both sides
// of the conflict of c had ("": none did). Its index wins, whoever the git authority is: beside another
// one the next commit would undo what it committed. stored is the index the router has. When both sides
// had none, as after the same rename or clone on both, another device's HEAD or branch that made no
// conflict is the one here, too: it says of nobody that he moved it.
func (e *engine) checkedOutBy(ctx context.Context, c change, stored *contract.Entry) (string, error) {
	g, dir := e.repoIn(c.path), parentOf(c.path)
	read := func(p string) ([]byte, error) {
		data, err := e.fs.readFile(e.localPath(p), maxRefBytes)
		if e.fs.unread(err) {
			// The round is tried again: a guess could put another device's index beside this one's branch.
			return nil, contract.NewError(contract.CodeUnavailable, "sync: another program keeps "+p+" from being read")
		}
		return data, nil
	}
	moved := []string{joinPath(dir, "HEAD")}
	head, err := read(moved[0])
	if err != nil {
		return "", err
	}
	if ref, ok := strings.CutPrefix(strings.TrimSpace(string(head)), "ref: "); ok {
		moved = append(moved, joinPath(g, ref))
	}
	for _, p := range moved {
		if _, lost := e.refetch[p]; lost {
			return stored.DeviceID, nil // this device's lost to it just now
		}
		here, err := read(p)
		if err != nil {
			return "", err
		}
		if r := e.recs[p]; len(here) > 0 && !(r.remote() && r.ContentID == digestBytes(here).ContentID) {
			return e.deviceID(), nil // moved here, and it goes up with this index: a linked worktree has both in one commit
		}
		r, err := e.current(ctx, p, stored.Version)
		if err != nil {
			return "", err
		}
		if r.remote() && r.Version > c.since() && (c.since() > 0 || r.Writer == e.deviceID()) {
			return r.Writer, nil
		}
	}
	return "", nil
}

// operation are the files in which git notes a merge, a cherry-pick or a revert that waits for its
// commit. They belong to the index: beside another one, the next commit would count the merge as done
// and have none of its files.
var operation = []string{"MERGE_HEAD", "MERGE_MSG", "MERGE_MODE", "MERGE_RR", "AUTO_MERGE", "SQUASH_MSG", "CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer"}

// isIndex reports the index of a repository, a linked worktree or a submodule.
func isIndex(inner string) bool {
	return inner == "index" || baseOf(inner) == "index" && (strings.HasPrefix(inner, "worktrees/") || strings.HasPrefix(inner, "modules/"))
}

// endOperation takes away what git was in the middle of (operation) with the index that loses in the
// conflict of c: what came after the index that both sides had. With stored, the index that c
// replaces, it is the other device's, and the deletes to send are returned. Without, it is this
// device's own.
func (e *engine) endOperation(ctx context.Context, c change, stored *contract.Entry) ([]change, error) {
	var out []change
	for _, name := range operation {
		p := joinPath(parentOf(c.path), name)
		r := e.recs[p]
		if stored != nil {
			var err error
			if r, err = e.current(ctx, p, stored.Version); err != nil {
				return nil, err
			}
		}
		if own := !r.remote() || r.Writer == e.deviceID(); own != (stored == nil) || r.remote() && r.Version <= c.since() {
			continue
		}
		if stored != nil {
			gone := change{path: p, name: p, op: contract.OpDelete, kind: r.Kind, base: contract.BaseVersion(r.Version), recursive: r.Kind == contract.EntryDir, phase: c.phase}
			if r.signed != nil {
				gone.over = r.signed.Stamp // it goes with that index, seen or not
			}
			out = append(out, gone)
		}
		if st, err := e.lstatPath(p); err == nil && st.Kind != kindNone {
			if err := e.fs.rename(e.localPath(p), e.localPath(e.aside(p))); err != nil {
				e.log.Warn("putting a losing .git file aside", "path", p, "err", err)
			}
			e.markDirty(p)
		}
	}
	return out, nil
}

// aside is where a losing file inside .git goes: .git/lunafold-conflicts/<UTC>/, never synced.
func (e *engine) aside(p string) string {
	g, inner, _ := gitDirOf(p)
	return joinPath(g, "lunafold-conflicts/"+e.s.id.now().UTC().Format("20060102T150405Z")+"/"+inner)
}

// putGitAside writes data, what the file p inside .git holds here, where such a file goes when it loses (aside).
func (e *engine) putGitAside(p string, data []byte) error {
	_, err := e.fs.writeFile(e.localPath(e.aside(p)), false, 0, func(w ioWriter) error { _, err := w.Write(data); return err }, nil)
	return err
}

// onRef reports whether a ref of g has commit id: a HEAD detached there names nothing new. The refs that follow the HEAD of a
// worktree (nameCommits) do not count.
func (e *engine) onRef(g, id string) bool {
	if data, err := e.fs.readFile(e.localPath(joinPath(g, "packed-refs")), maxRefBytes); err == nil && bytes.Contains(data, []byte(id)) {
		for line := range bytes.Lines(data) {
			if bytes.Contains(line, []byte(id)) && !bytes.Contains(line, []byte(" "+treeRefs+"/")) {
				return true
			}
		}
	}
	refs, trees := joinPath(g, "refs"), joinPath(g, treeRefs)
	_, cid := refFile(id)
	for p, r := range e.recs {
		if r.ContentID == cid && isUnder(p, refs) && !isUnder(p, trees) {
			return true
		}
	}
	for _, p := range e.warnedKeys(contract.WarnConflictBranch) { // its branch lost as well, just now
		if isUnder(p, refs) && strings.HasSuffix(p, "-"+id[:keptDigits]) {
			return true
		}
	}
	return false
}

// keepStored is the change that keeps the commit the router has at en, a ref or a detached HEAD,
// before this device's version takes its place: the same content under the kept name. It goes out in
// the same commit and comes back with the pull, once its objects are here. nil: nothing is lost.
func (e *engine) keepStored(ctx context.Context, en *contract.Entry) (*change, error) {
	g, inner := e.repoPath(en.Path)
	if r := e.recs[en.Path]; en.Kind != contract.EntryFile || r.remote() && r.ContentID == en.ContentID {
		return nil, nil
	}
	var buf bytes.Buffer
	if err := e.writeChunks(ctx, &buf, en.Chunks); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(buf.String())
	if !isObjectID(id) || isHead(inner) && e.onRef(g, id) {
		return nil, nil
	}
	p := joinPath(g, keptRef(inner, en.DeviceName, id, keptDigits, time.UnixMilli(en.MtimeMs)))
	return &change{path: p, name: p, op: contract.OpPut, kind: contract.EntryFile, st: localStat{MtimeNs: en.MtimeMs * 1e6},
		digest: Digest{Size: en.Size, Chunks: en.Chunks, CRC32: en.CRC32, ContentID: en.ContentID}, base: contract.BaseAbsent(),
		conflictOf: &contract.ConflictOf{Path: en.Path, DeviceName: en.DeviceName, At: e.s.id.now().UnixMilli()}, phase: phaseRefs, keeps: id}, nil
}

// gitConflict handles the failed base of a change inside .git, objects apart, where the router has
// another version (state.md §12.3). It returns what to send again: nothing when that version stays.
func (e *engine) gitConflict(ctx context.Context, c change, ci conflictItem) ([]change, error) {
	g, inner := e.repoPath(c.path)
	stored, self := ci.Current, e.deviceID()
	isRef := strings.HasPrefix(strings.TrimPrefix(inner, "logs/"), "refs/") // and a branch's log goes with it
	own := stored != nil && stored.DeviceID == self && stored.Kind == contract.EntryFile && c.op != contract.OpMkdir
	if isIndex(inner) && !own {
		by, err := e.checkedOutBy(ctx, c, stored)
		if err != nil {
			return nil, err
		}
		if by != "" {
			ci.Authority = by
		}
	}
	if stored != nil && c.op == contract.OpPut && e.openedHere(applyItem{seq: stored.Version, path: c.path, writer: stored.DeviceID}) {
		ci.Authority = self // as when it comes with a pull (standFast)
	}
	if c.op == contract.OpPut && e.ownGitConfig(c.path) && (own || ci.Authority == "" || ci.Authority == self) {
		if news, err := e.learnGitOwn(ctx, c.path); news || err != nil {
			return nil, err
		}
	}
	switch {
	case c.keeps != "" && c.op == contract.OpMkdir: // the folder of a kept commit (onePathEach) is there already
		if stored != nil {
			r := &record{}
			r.setRemote(stored)
			e.setRec(c.path, r)
			e.refetch[c.path] = false
		}
		return nil, nil
	case c.keeps != "":
		_, orig := e.repoPath(c.conflictOf.Path)
		full := joinPath(g, keptRef(orig, c.conflictOf.DeviceName, c.keeps, len(c.keeps), time.Unix(0, c.st.MtimeNs)))
		if stored == nil || stored.ContentID == c.digest.ContentID || c.path == full {
			return nil, nil // kept already, and perhaps gone on with
		}
		c.path, c.name = full, full
		return []change{c}, nil
	case c.op == contract.OpMkdir && isRef:
		// git has no branch "fix" beside "fix/login": the single one moves aside, whoever has it.
		c.op, c.kind = contract.OpDelete, stored.Kind
	case own:
		// This device's own earlier commit, whose answer never came. Or one of a copy of this computer,
		// or from before it was put back from a backup: git's log tells (wentOn).
	case stored.Kind == contract.EntryDir, c.op == contract.OpMkdir, c.base.Any, inner == "packed-refs", c.op == contract.OpDelete && isRef,
		ci.Authority != "" && ci.Authority != self:
		// No new commit stands in packed-refs alone (unpack), and a ref that moved is not deleted.
		e.gitLoser(ctx, c)
		return nil, nil
	case ci.Authority == "": // a router from before D-400
		c.base = contract.BaseAny()
		return []change{c}, nil
	}
	switch {
	case own:
	case isIndex(inner):
		gone, err := e.endOperation(ctx, c, stored)
		c.base = contract.BaseVersion(stored.Version)
		return append(gone, c), err
	case inner == stashLog:
		if err := e.keepStashes(ctx, c.path, false); err != nil {
			return nil, err
		}
	}
	c.base = contract.BaseVersion(stored.Version)
	if !keepsCommit(inner) || e.wentOn(g, inner, stored.ContentID, c.contentID(), own) {
		return []change{c}, nil
	}
	en, _, err := e.hubNow(ctx, c.path)
	if err != nil || en == nil || en.Kind != stored.Kind || e.signs() && en.Version != stored.Version {
		return []change{c}, err // another one again: the next try meets it
	}
	c.base = contract.BaseVersion(en.Version)
	kept, err := e.keepStored(ctx, en)
	if err != nil || kept == nil {
		return []change{c}, err
	}
	return []change{*kept, c}, nil
}

// wentOn reports whether the branch inner came here from the commit whose file has content id old to
// the one with content id now and still has the first one, as git's log of the branch says. own: the
// stored commit has this device's id; then it may also have dropped that commit, and when the log does
// not say how the branch came to now, that counts as gone on.
func (e *engine) wentOn(g, inner, old, now string, own bool) bool {
	data, err := e.fs.readFile(e.localPath(joinPath(g, "logs/"+inner)), maxRefBytes)
	if e.fs.unread(err) {
		return false // the stored commit gets a branch of its own, which nobody may need
	}
	if err != nil || !strings.HasPrefix(inner, "refs/heads/") {
		return own
	}
	at, was, known := "", false, false
	for _, l := range strings.Split(string(data), "\n") {
		f := strings.SplitN(l, " ", 3) // the commit before, the commit after, who and when, a tab and what git did
		if len(f) < 3 {
			continue
		}
		_, before := refFile(f[0])
		_, after := refFile(f[1])
		_, did, _ := strings.Cut(f[2], "\t")
		switch {
		case after == old:
			was = true
		case f[0] != at || !own && drops(did, before == old):
			was = false
		}
		known, at = after == now, f[1]
	}
	return was && known || own && !known
}

// drops reports whether a step in git's log of a branch may have left a commit behind that the branch
// had, by what the log says that git did. last: that commit was the newest one.
func drops(did string, last bool) bool {
	switch {
	case strings.HasPrefix(did, "commit (amend)"):
		return last
	case strings.Contains(did, "(finish)"): // of a rebase, also one that git pull made
		return true
	}
	return !slices.ContainsFunc([]string{"commit", "merge ", "pull", "cherry-pick:", "revert:", "am:"}, func(p string) bool { return strings.HasPrefix(did, p) })
}

// warnBranch tells the owner where the commits of a losing ref are (conflict_branch). The warning
// goes when the kept ref does (delRec).
func (e *engine) warnBranch(kept, orig, device string) {
	g, inner := e.repoPath(orig)
	ref := strings.TrimPrefix(kept, g+"/")
	beside := strings.TrimPrefix(ref, "refs/heads/")
	in := ""
	if d, inside, _ := gitDirOf(g); inside != "" {
		tree := treeEntry(g)
		in = " in the submodule " + strings.TrimPrefix(g, cmp.Or(tree, d)+"/modules/")
		if tree != "" {
			in += " of the worktree " + baseOf(tree)
		}
	}
	msg := fmt.Sprintf("Two devices moved %s%s. The one from %s is kept as %s.", inner, in, device, ref)
	if branch, ok := strings.CutPrefix(inner, "refs/heads/"); ok {
		// git merge stops at the other device's files, which lie there uncommitted.
		msg = fmt.Sprintf("Two devices moved the branch %s%s. The commits from %s are on the branch %s. To have both, commit your files, then merge it.", branch, in, device, beside)
	} else if isHead(inner) {
		msg = fmt.Sprintf("Two devices checked out something else%s. The commits that %s made without a branch are on the branch %s.", in, device, beside)
	}
	e.warn(contract.WarnConflictBranch, kept, msg, map[string]any{"path": orig, "conflictRef": ref})
	e.log.Warn("a git ref lost to another device's and was kept", "path", orig, "conflictRef", ref)
}
