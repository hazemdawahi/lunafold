package sync

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The branch and the commits of a git worktree whose folder is on this device (state.md §12.3): another device may move,
// delete or open its branch, and nothing here loses a commit by it. Which entries of worktrees sync is in worktree.go.

// letBranchGo runs right before the branch at p goes to another device's work: its ref gets the commit to, or, with to "", it
// goes away or a checkout that syncs comes to stand on it. A worktree here that is on that branch goes on at its own commit, on
// a branch of its own (D-1071). An error means that p is not written now: it counts as a failed try, but for errLocalChanged.
// by is the device that wrote the change.
func (e *engine) letBranchGo(ctx context.Context, p, to, by string) error {
	g, ref, _ := gitDirOf(p)
	if !strings.HasPrefix(ref, "refs/heads/") || e.justCame(g) || e.reftable(g) {
		return nil
	}
	trees, err := e.treesOf(g)
	if err != nil {
		return err
	}
	id, stays := "", false
	var goes []string
	for _, n := range trees {
		entry := joinPath(g, "worktrees/"+n)
		if head, err := e.fs.readFile(e.localPath(joinPath(entry, "HEAD")), maxRefBytes); e.fs.unread(err) {
			return err
		} else if strings.TrimSpace(string(head)) != "ref: "+ref || e.deadTree(entry) {
			continue
		}
		if id, err = e.commitOf(g, ref); err != nil || id == "" || id == to { // "": a branch without a commit yet
			return err
		}
		// Nothing is written into a repository that another device deleted, or deleted and cloned again (D-1073).
		git, err := e.gitVersion(ctx, g)
		if err != nil || git == 0 {
			return err
		}
		if !e.recs[g].remote() || git != e.recs[g].Version {
			return errLocalChanged // until the pull is through
		}
		r := e.recs[p]
		if !r.remote() {
			r = e.recs[joinPath(g, "packed-refs")]
		}
		if r.remote() && r.Version < git || !e.gitHasObjects(g, []string{id}) {
			return nil // the branch of the repository that was here before
		}
		{
			h, rr := e.recs[joinPath(entry, "HEAD")], e.recs[p]
			line := fmt.Sprintf("LOOKHERE %s %s: %s at %s goes to %q by %s, git %d, by its file %v, HEAD's record %v", e.deviceName(), entry, p, id, to, by, git, rr.remote(), h != nil)
			if h != nil {
				line += fmt.Sprintf(" remote %v observed %v version %d", h.remote(), h.observed(), h.Version)
			}
			for _, f := range []string{"HEAD", "index", "logs/HEAD"} {
				en, known, err := e.hubNow(ctx, joinPath(entry, f))
				line += fmt.Sprintf(" | %s known %v err %v", f, known, err)
				if en != nil {
					line += fmt.Sprintf(" v%d of %s", en.Version, en.DeviceID)
				}
			}
			there, err := e.movedThere(ctx, entry, by)
			fmt.Fprintln(os.Stderr, line, "=> there", there, err, e.synced(g, ref, id))
		}
		if there, err := e.movedThere(ctx, entry, by); err != nil {
			return err
		} else if there {
			stays = true
		} else {
			goes = append(goes, entry)
		}
	}
	back := ""
	if to == "" && len(goes) > 0 && !stays {
		if back, err = e.backTo(ctx, p, id); err != nil {
			return err
		}
	}
	for i, entry := range goes {
		last := ""
		if i == len(goes)-1 {
			last = back
		}
		if err := e.ownBranchAndBack(entry, ref, id, id, last); err != nil {
			return err
		}
	}
	delete(e.gitWait, "opened\x00"+p) // notOpened waits no more
	if to != "" && len(trees) > 0 {   // nameCommits looks once more
		e.gitWait["tree\x00"+p] = e.clock().Now()
	}
	return nil
}

// deadTree reports whether somebody deleted the folder of the worktree of entry by hand, so that nobody goes on in it: the folder
// around it is there, which a drive that is away has not, and nobody locked the worktree.
func (e *engine) deadTree(entry string) bool {
	text, err := e.fs.readFile(e.localPath(joinPath(entry, "gitdir")), maxRuleBytes)
	if st, err2 := e.lstatPath(joinPath(entry, "locked")); err != nil || err2 != nil || st.Kind != kindNone {
		return false
	}
	dir, _, _ := treeFolder(e.fs, e.localPath(entry), text, false, true)
	if dir == "" {
		return false
	}
	_, err = os.Lstat(dir)
	around, err2 := os.Stat(filepath.Dir(dir))
	return isNotExist(err) && err2 == nil && around.IsDir()
}

// backTo is the commit that the router has for the branch at p, when the one here, id, is not there yet: a checkout that comes to
// stand on p has the files of that one, and id goes on with the worktree. "" when p stays as it is.
func (e *engine) backTo(ctx context.Context, p, id string) (string, error) {
	g, ref, _ := gitDirOf(p)
	if e.synced(g, ref, id) {
		return "", nil
	}
	data, err := e.stored(ctx, p)
	back := strings.TrimSpace(string(data))
	if r := e.recs[joinPath(g, "packed-refs")]; back == "" && r != nil {
		back = r.Refs[ref]
	}
	if err != nil || !isObjectID(back) || back == id {
		return "", err
	}
	if !e.gitHasObjects(g, []string{back}) {
		return "", contract.NewError(contract.CodeUnavailable, "sync: the commit that the router has for "+p+" is not here yet")
	}
	return back, nil
}

// letPackedGo is letBranchGo for the branches of .git directory g that stand in packed-refs alone, here and at the router: stored
// are the refs of the one that comes with it, and nothing else tells that a branch went or moved.
func (e *engine) letPackedGo(ctx context.Context, g string, stored map[string]string, it applyItem) error {
	f, err := e.packedRefs(g)
	if err != nil {
		return err
	}
	for ref, id := range f.refs {
		p := joinPath(g, ref)
		if stored[ref] == id || !strings.HasPrefix(ref, "refs/heads/") || !e.synced(g, ref, id) || e.recs[p].observed() {
			continue // it stays as it is: unpack gives the last two their files
		}
		if st, err := e.lstatPath(p); err != nil {
			return err
		} else if st.Kind != kindNone {
			continue // its file counts
		}
		it.path = p
		if e.openedHere(it) || e.treeNeeds(g, ref) {
			err = e.giveFile(g, ref, f, nil)
		} else {
			err = e.letBranchGo(ctx, p, stored[ref], it.writer)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// movedThere reports whether the branch of the worktree of entry goes because of what the device by did in this very worktree,
// where it has it at the same path: committed to there, moved to another branch or removed. git there lets nobody else move or
// delete the branch of a worktree. So by did it in there when it has written something of the entry too.
func (e *engine) movedThere(ctx context.Context, entry, by string) (bool, error) {
	head := joinPath(entry, "HEAD")
	r := e.recs[head]
	if !r.remote() || !r.observed() {
		return false, nil // the hub has nothing of this worktree
	}
	en, known, err := e.hubNow(ctx, head)
	if err != nil || !known {
		return false, err
	}
	there, err := e.content(ctx, en)
	if err != nil || there == nil {
		return err == nil, err
	}
	here, err := e.fs.readFile(e.localPath(head), maxRefBytes)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(there, here) && digestBytes(here).ContentID == r.ContentID {
		return true, nil
	}
	if by == "" || by == contract.IDPrefixDevice {
		return false, nil // nobody knows who
	}
	for _, f := range []string{"HEAD", "index", "logs/HEAD"} {
		if en, _, err := e.hubNow(ctx, joinPath(entry, f)); err != nil || en != nil && en.DeviceID == by {
			return err == nil, err
		}
	}
	return false, nil
}

// ownBranch puts the worktree of entry, which is on the branch ref, on a new branch at commit id. Its files and its index stay as
// they are. It is done under git's lock of its HEAD, which every commit there needs, and only while ref names the commit was.
func (e *engine) ownBranch(entry, ref, was, id string) error {
	return e.ownBranchAndBack(entry, ref, was, id, "")
}

// ownBranchAndBack is ownBranch, and in the same step ref goes back to the commit back; "": it stays.
func (e *engine) ownBranchAndBack(entry, ref, was, id, back string) error {
	g, _, _ := gitDirOf(entry)
	index := joinPath(entry, "index")
	name := keptRef(ref, e.deviceName(), id, keptDigits, e.clock().Now())
	for n := 1; ; n++ {
		if has, err := e.commitOf(g, name); err != nil {
			return err
		} else if (has == "" || has == id) && !e.standsOn(g, name) {
			break
		}
		if name = keptRef(ref, e.deviceName(), id, len(id), e.clock().Now()); n > 1 {
			name += fmt.Sprintf("-%d", n)
		}
	}
	_, err := e.fs.writeFile(e.localPath(joinPath(entry, "HEAD")), false, 0,
		func(w io.Writer) error { _, err := io.WriteString(w, "ref: "+name+"\n"); return err },
		func(localStat) error {
			if st, err := e.lstatPath(index + ".lock"); err != nil || st.Kind != kindNone {
				return &os.PathError{Op: "lock", Path: e.localPath(index), Err: syscall.EEXIST} // git is at work there
			}
			if now, err := e.commitOf(g, ref); err != nil || now != was || e.headOf(entry) != "ref: "+ref {
				return cmp.Or(err, errLocalChanged)
			}
			has, err := e.commitOf(g, name)
			if err == nil && has == "" {
				file, _ := refFile(id)
				_, err = e.newRef(joinPath(g, name), file, 0, nil)
			} else if err == nil && has != id {
				err = errLocalChanged
			}
			if err != nil || back == "" {
				return err
			}
			file, _ := refFile(back)
			_, err = e.fs.writeFile(e.localPath(joinPath(g, ref)), false, 0, func(w io.Writer) error { _, err := w.Write(file); return err },
				func(localStat) error {
					if now, err := e.commitOf(g, ref); err != nil || now != was {
						return cmp.Or(err, errLocalChanged)
					}
					return nil
				})
			e.markDirty(joinPath(g, ref))
			return err
		})
	if err != nil {
		return err
	}
	e.markDirty(joinPath(g, name), joinPath(entry, "HEAD"))
	tree, short := baseOf(entry), func(ref string) string { return strings.TrimPrefix(ref, "refs/heads/") }
	e.warn(contract.WarnConflictBranch, joinPath(g, name),
		fmt.Sprintf("Another machine took over the branch %s. The worktree %s goes on as %s.", short(ref), tree, short(name)),
		map[string]any{"path": joinPath(g, ref), "conflictRef": name, "worktree": tree})
	e.log.Info("a worktree goes on, on a branch of its own", "worktree", entry, "branch", ref, "now", name)
	return nil
}

// standsOn reports whether the HEAD of .git directory g, or of a worktree of it, is on the branch ref.
func (e *engine) standsOn(g, ref string) bool {
	return e.headOf(g) == "ref: "+ref || slices.Contains(e.treeHeads(g), "ref: "+ref)
}

// treeHeads is what the HEAD of each worktree of .git directory g says.
func (e *engine) treeHeads(g string) (heads []string) {
	for _, n := range e.dirNames(joinPath(g, "worktrees")) {
		heads = append(heads, e.headOf(joinPath(g, "worktrees/"+n)))
	}
	return heads
}

// commitOf is the commit that ref names in .git directory g on this disk; "" when it names none.
func (e *engine) commitOf(g, ref string) (string, error) {
	f, err := e.packedRefs(g)
	if err != nil {
		return "", err
	}
	id := f.refs[ref]
	if data, err := e.fs.readFile(e.localPath(joinPath(g, ref)), maxRefBytes); err == nil {
		id = strings.TrimSpace(string(data))
	} else if e.fs.unread(err) {
		return "", err
	}
	if !isObjectID(id) {
		return "", nil
	}
	return id, nil
}

// headOf is what the HEAD in folder dir of a .git says: "ref: <its branch>" or a commit id; "" when it cannot be read.
func (e *engine) headOf(dir string) string {
	data, _ := e.fs.readFile(e.localPath(joinPath(dir, "HEAD")), maxRefBytes)
	return strings.TrimSpace(string(data))
}

// treeRefs is where the commits of worktrees without a branch have their names, in a folder for each device (state.md §12.3).
const treeRefs = "refs/lunafold/worktrees"

// nameCommits gives the commit of each worktree here that has no branch a ref that syncs, refs/lunafold/worktrees/<device>/<name>,
// and takes away the one that is not needed any more (D-1072). Nothing else on another device names that commit, and git's gc
// there would delete it for good on every device.
func (e *engine) nameCommits(out *scanOut) {
	e.settleTrees()
	e.endTreeWarnings()
	if !e.s.id.known() {
		return // this device has no id to name them with yet
	}
	repos := map[string]bool{}
	for _, seen := range []map[string]bool{out.dirs, out.trees} {
		for p := range seen {
			if strings.Contains(p, ".git") {
				if g, _, ok := gitDirOf(p); ok {
					repos[g] = true
				}
			}
		}
	}
	for g := range repos {
		// A repository that another device deleted leaves its .git here when a worktree has something in it. One that stays as a
		// whole (Meta.Stays) goes up again, and its worktrees with it.
		_, stays := e.meta.Stays[g]
		if st, err := e.lstatPath(joinPath(g, "HEAD")); err != nil || st.Kind != kindFile || e.recs[g].left() && !stays || e.justCame(g) || e.reftable(g) {
			continue
		}
		trees, err := e.treesOf(g)
		if err != nil {
			continue // not known now: what is there stays
		}
		dir := joinPath(treeRefs, e.deviceID())
		want := map[string]string{}
		for _, n := range trees {
			head := e.headOf(joinPath(g, "worktrees/"+n))
			e.lookOnceMore(g, n, head)
			if head == "" || isObjectID(head) {
				want[joinPath(dir, treeRefName(n))] = head // "": git is just making it, or it cannot be read
			}
		}
		if err := e.nameThem(g, dir, want, out); err != nil {
			e.log.Warn("naming the commits of the worktrees", "repository", g, "err", err)
			e.retryLater(joinPath(g, "HEAD"))
		}
	}
	for k, at := range e.gitWait {
		if strings.HasPrefix(k, "tree\x00") && e.clock().Now().Sub(at) > gitRetry {
			delete(e.gitWait, k)
		}
	}
}

// treeRefName is the last part of the ref for the worktree n: n itself, when git takes that for a ref and each computer for a file.
func treeRefName(n string) string {
	if _, rule := windowsName(n); rule == "" && pathRule(n) == "" && !strings.ContainsAny(n, " ~^[") && !strings.Contains(n, "..") &&
		!strings.Contains(n, "@{") && n[0] != '.' && !strings.HasSuffix(n, ".lock") {
		return n
	}
	sum := sha256.Sum256([]byte(n))
	return "worktree-" + hex.EncodeToString(sum[:6])
}

// treesOf are the names of the worktrees of .git directory g here.
func (e *engine) treesOf(g string) ([]string, error) {
	fd, err := e.fs.openDir(e.localPath(joinPath(g, "worktrees")), false)
	if isNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer closeDir(fd)
	return readDirNames(fd)
}

// nameThem makes the refs below dir in .git directory g those of want: a commit for each, "" for one that stays as it is.
func (e *engine) nameThem(g, dir string, want map[string]string, out *scanOut) error {
	f, err := e.packedRefs(g)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, n := range e.dirNames(joinPath(g, dir)) {
		have[joinPath(dir, n)] = true
	}
	for ref := range f.refs {
		if isUnder(ref, dir) {
			have[ref] = true
		}
	}
	for ref := range have {
		if _, ok := want[ref]; !ok && !e.treeElsewhere(g, baseOf(ref)) {
			if err := e.dropRef(g, ref, out); err != nil {
				return err
			}
		}
	}
	for ref, id := range want {
		if now, err := e.commitOf(g, ref); err != nil {
			return err
		} else if id == "" || now == id || !e.gitHasObjects(g, []string{id}) || !e.hasSeen(g, id, out) {
			continue
		}
		p := joinPath(g, ref)
		content, _ := refFile(id)
		st, err := e.fs.writeFile(e.localPath(p), false, 0, func(w io.Writer) error { _, err := w.Write(content); return err }, nil)
		if err != nil {
			return err
		}
		d := digestBytes(content)
		out.items[p] = &localItem{path: p, name: e.localPath(p), st: st, digest: &d}
	}
	return nil
}

// hasSeen reports whether this look, or one before it, has the commit id of .git directory g, by itself or in a pack: only then
// does it go up no later than its name. One that was made since is for the next look.
func (e *engine) hasSeen(g, id string, out *scanOut) bool {
	files := []string{"objects/" + id[:2] + "/" + id[2:]}
	if st, err := e.lstatPath(joinPath(g, files[0])); err != nil || st.Kind != kindFile {
		files = nil
		for _, n := range e.dirNames(joinPath(g, "objects/pack")) {
			if strings.HasSuffix(n, ".idx") {
				files = append(files, "objects/pack/"+n)
			}
		}
	}
	for _, f := range files {
		p := joinPath(g, f)
		if it := out.items[p]; !e.recs[p].remote() && (it == nil || it.unstable) {
			e.retryLater(p)
			return false
		}
	}
	return true
}

// dropRef deletes ref in .git directory g as git does: from packed-refs first, or it would come into sight again.
func (e *engine) dropRef(g, ref string, out *scanOut) error {
	p, packed := joinPath(g, ref), joinPath(g, "packed-refs")
	if f, err := e.packedRefs(g); err != nil {
		return err
	} else if _, ok := f.refs[ref]; ok {
		data, err := e.fs.readFile(e.localPath(packed), maxRefBytes)
		if err != nil {
			return err
		}
		var rest bytes.Buffer
		gone := false
		for line := range bytes.Lines(data) {
			if line[0] != '^' { // the commit of the tag above it
				gone = bytes.HasSuffix(bytes.TrimSpace(line), []byte(" "+ref))
			}
			if !gone {
				rest.Write(line)
			}
		}
		if _, err := e.fs.writeFile(e.localPath(packed), false, 0, func(w io.Writer) error { _, err := w.Write(rest.Bytes()); return err },
			func(cur localStat) error {
				if !unchanged(cur, f.st) {
					return errLocalChanged
				}
				return nil
			}); err != nil {
			return err
		}
		if it := out.items[packed]; it != nil {
			it.unstable = true // the next look has it as it is now
		}
		e.markDirty(packed)
	}
	st, err := e.lstatPath(p)
	if err == nil && st.Kind == kindFile {
		err = e.fs.removeSame(e.localPath(p), st)
	}
	if err != nil {
		return err
	}
	delete(out.items, p)
	e.markDirty(p)
	return nil
}

// lookOnceMore is for `git switch` in the very moment in which another device's commit came to that branch: git reads the
// branch, puts its files in place and writes HEAD at last, and letBranchGo saw no worktree on it. The files are those of the
// commit that git's own log of the worktree ends with. n is a worktree of .git directory g, and head what its HEAD says.
func (e *engine) lookOnceMore(g, n, head string) {
	ref, on := strings.CutPrefix(head, "ref: ")
	entry := joinPath(g, "worktrees/"+n)
	if _, moved := e.gitWait["tree\x00"+joinPath(g, ref)]; !on || !moved || !e.staysHere(entry) || e.deadTree(entry) {
		return
	}
	// The branch first and the log after it: ownBranch sees a commit that somebody makes in between. The other way round the log
	// would be the older one, and a worktree that went on by itself would go back to it.
	id, err := e.commitOf(g, ref)
	log, _ := e.fs.readFile(e.localPath(joinPath(entry, "logs/HEAD")), maxRefBytes)
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	f := strings.Fields(lines[len(lines)-1])
	if err != nil || len(f) < 2 || f[1] == id || !isObjectID(f[1]) || !e.gitHasObjects(g, f[1:2]) {
		return
	}
	if err := e.ownBranch(entry, ref, id, f[1]); err != nil {
		e.log.Warn("a worktree is on a branch that moved", "worktree", entry, "err", err)
		e.retryLater(joinPath(entry, "HEAD"))
	}
}

// endTreeWarnings ends the warning of ownBranch when the worktree is gone or on another branch, or the branch is gone.
func (e *engine) endTreeWarnings() {
	e.mu.Lock()
	trees := map[string]string{}
	for k, w := range e.st.warnings {
		if tree, ok := w.Details["worktree"].(string); ok && w.Code == contract.WarnConflictBranch {
			trees[strings.TrimPrefix(k, warnKey(w.Code, ""))] = tree
		}
	}
	e.mu.Unlock()
	for p, tree := range trees {
		g, ref, _ := gitDirOf(p)
		head := e.headOf(joinPath(g, "worktrees/"+tree))
		if id, err := e.commitOf(g, ref); err == nil && (id == "" || head != "ref: "+ref) {
			e.clearWarn(contract.WarnConflictBranch, p)
		}
	}
}

// openedHere reports whether somebody opened the branch of the change it here, in the folder of the project, so lately that the
// device that wrote it could not know: the branch stays where it is, as during a rebase (standFast).
func (e *engine) openedHere(it applyItem) bool {
	g, ref, _ := gitDirOf(it.path)
	self, head := e.deviceID(), joinPath(g, "HEAD")
	r := e.recs[head]
	if !strings.HasPrefix(ref, "refs/heads/") || it.writer == "" || it.writer == contract.IDPrefixDevice || it.writer == self ||
		!r.remote() || e.headOf(g) != "ref: "+ref {
		return false
	}
	_, on := refFile("ref: " + ref)
	if r.ContentID == on {
		return r.Writer == self && r.Version > it.seq
	}
	en, _, err := e.hubNow(e.runCtx, head) // not sent yet, and the folder of the other one may be on it too
	return err != nil || en == nil || en.ContentID != on
}

// notOpened leaves out of batch the moves of a branch that a worktree here is on, when another device opened that branch in the
// folder of the project: the worktree goes on, on a branch of its own, and no commit from here moves the branch under that
// folder. The HEAD from there is not here yet, or it came while a rebase had taken the worktree off its branch.
func (e *engine) notOpened(ctx context.Context, batch []change) []change {
	trees, heads, errs := map[string][]string{}, map[string]*contract.Entry{}, map[string]error{}
	return slices.DeleteFunc(batch, func(c change) bool {
		g, ref, _ := gitDirOf(c.path)
		if !strings.HasPrefix(ref, "refs/heads/") {
			return false
		}
		if _, known := trees[g]; !known {
			trees[g] = e.treeHeads(g)
		}
		on := "ref: " + ref
		if !slices.Contains(trees[g], on) {
			return false
		}
		if _, known := heads[g]; !known {
			heads[g], _, errs[g] = e.hubNow(ctx, joinPath(g, "HEAD"))
		}
		en, err, r := heads[g], errs[g], e.recs[joinPath(g, "HEAD")]
		k, now := "opened\x00"+c.path, e.clock().Now()
		since, waits := e.gitWait[k]
		if !waits {
			since = now
		}
		delete(e.gitWait, k)
		if err == nil {
			if _, cid := refFile(on); en == nil || en.ContentID != cid || en.DeviceID == e.deviceID() ||
				r.remote() && r.Version == en.Version && e.headOf(g) != on { // the folder of the project has left it here
				return false
			}
			err = e.letBranchGo(ctx, c.path, "", en.DeviceID)
		}
		if err != nil && now.Sub(since) < contract.GitLockMaxWaitMs*time.Millisecond {
			e.gitWait[k] = since // no answer, or git is at work there. One that was killed leaves its lock for good
		} else if err != nil || slices.Contains(e.treeHeads(g), on) {
			return false // it stays there (movedThere)
		}
		e.pullForced = true
		e.retryLater(c.path)
		return true
	})
}
