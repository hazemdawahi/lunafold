package sync

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Apply phases of .git files (state.md §12.2): objects with everything else, then packed-refs and
// refs, then HEAD and the other top-level files, then the index, and last the objects that go: whoever
// commits here until then still needs them (repoStays).
const (
	applyMain = iota
	applyRefs
	applyTop
	applyIndex
	applyGone
	applyPhases
)

func gitApplyPhase(it applyItem) int {
	if repo, _ := objectsOf(it.path); it.op == contract.OpDelete && repo != "" {
		return applyGone
	}
	if it.op == contract.OpDelete && isGitHead(it.path) {
		return applyRefs // before the branches: git makes no commit without a HEAD, and one without a branch would have no history
	}
	if _, inner, _ := gitDirOf(it.path); it.op != contract.OpDelete && isIndex(inner) {
		return applyIndex // a linked worktree's too, though it goes up with the branch: the HEAD and the gitdir beside it say whose files it names (giveListed)
	}
	switch gitUploadPhase(it.path) {
	case phaseRefs:
		return applyRefs
	case phaseGitTop:
		return applyTop
	case phaseIndex:
		return applyIndex
	}
	return applyMain
}

// isGitHead reports a repository's HEAD, not that of a linked worktree or a submodule.
func isGitHead(p string) bool { _, inner, _ := gitDirOf(p); return inner == "HEAD" }

// gitCore reports a repository's HEAD or config. Git deletes neither: a device that does deleted the repository.
func gitCore(p string) bool { _, inner, _ := gitDirOf(p); return inner == "HEAD" || inner == "config" }

// gitParts are the folders around p in which git keeps something that goes or stays as a whole, from the outside in: the .git, the
// repository of a submodule inside it (modules/<name>, which can have slashes in its name), and what git keeps about a linked worktree of
// one of them (worktrees/<name>), which has the repositories of its own submodules (inSubmodule). Each has a HEAD.
func (e *engine) gitParts(p string) []string {
	at, inner, _ := gitDirOf(p)
	parts := []string{at}
	for {
		kind, rest, _ := strings.Cut(inner, "/")
		if rest == "" || kind != "modules" && kind != "worktrees" {
			return parts
		}
		part, more := at+"/"+kind, true
		for name := ""; ; {
			if name, rest, more = strings.Cut(rest, "/"); name == "" {
				return parts
			}
			if part += "/" + name; kind == "worktrees" || e.hadHead(part) {
				break
			} else if !more {
				return parts
			}
		}
		parts = append(parts, part)
		at, inner = part, rest
	}
}

// protects reports whether a change of p is protected on this computer (state.md §10.4); goes: it is a delete. In the repository of a
// submodule, and in what git keeps about a linked worktree, the same is as in the .git around them, once its HEAD is on this disk (D-1206).
// Until then nobody can tell what p is. While a ref in there waits for the owner because of its name, all but the objects waits with it: a
// HEAD would name a branch that is not here. When such a repository goes, all of it waits (goesWhole), and what is left of one that went
// goes without a question.
func (e *engine) protects(p string, goes bool) bool {
	if !contract.IsProtectedFold(p, e.ruleFold()) {
		return false
	}
	parts := e.gitParts(p)
	part := parts[len(parts)-1]
	if goes && e.goesWhole(p) != "" {
		return true
	}
	if len(parts) == 1 || part == p {
		_, inner, _ := gitDirOf(p)
		return !goes || !strings.HasPrefix(inner, "modules/") && !strings.HasPrefix(inner, "worktrees/")
	}
	inner := p[len(part)+1:]
	if st, err := e.lstatPath(joinPath(part, "HEAD")); err != nil || st.Kind != kindFile {
		return !goes || err != nil
	} else if contract.IsProtectedInGit(inner, e.ruleFold()) {
		return true
	}
	if strings.HasPrefix(inner, "objects/") {
		return false
	}
	for q, r := range e.meta.Reviews {
		if r.Kind == reviewProtected && strings.HasPrefix(q, part+"/refs/") && contract.IsProtectedInGit(q[len(part)+1:], e.ruleFold()) {
			return true
		}
	}
	return false
}

// goesWhole is the submodule or the linked worktree with p, the outermost one, that another device deletes: the delete of its HEAD is one of
// the changes that are being applied, or waits for the owner. "": none. A server's delete of one waits as a whole, and is one question.
func (e *engine) goesWhole(p string) string {
	if !inGit(p) {
		return ""
	}
	for _, part := range e.gitParts(p)[1:] {
		if head := joinPath(part, "HEAD"); e.goes(head) || e.deleteHeld(head) {
			return part
		}
	}
	return ""
}

// hadHead reports whether the folder dir in a .git is a repository: here, at the router, or until the changes that are being applied.
func (e *engine) hadHead(dir string) bool {
	head := joinPath(dir, "HEAD")
	if e.recs[head] != nil || e.gitGoes[head] {
		return true
	}
	st, err := e.lstatPath(head)
	return err == nil && st.Kind == kindFile
}

// repoIn is the repository that p is in: a .git, or that of a submodule inside one.
func (e *engine) repoIn(p string) string {
	parts := e.gitParts(p)
	last := len(parts) - 1
	if last > 0 && parentOf(parts[last]) == parts[last-1]+"/worktrees" {
		last--
	}
	return parts[last]
}

// inSubmodule reports whether inner, a path inside a .git, belongs to a submodule: it is in modules/<name>, or in
// worktrees/<name>/modules/<name>, where a linked worktree has the repositories of its own ones.
func inSubmodule(inner string) bool {
	if rest, ok := strings.CutPrefix(inner, "worktrees/"); ok {
		_, inner, _ = strings.Cut(rest, "/")
	}
	return strings.HasPrefix(inner, "modules/")
}

// repoPath is the repository that p is in (repoIn), and p inside it. What two devices commit at once is kept in a submodule's
// repository as in the .git around it (state.md §12.3).
func (e *engine) repoPath(p string) (g, inner string) {
	g = e.repoIn(p)
	return g, strings.TrimPrefix(strings.TrimPrefix(p, g), "/")
}

// indexLocked reports whether the .git directory g has an index.lock (a git command is running).
func (e *engine) indexLocked(g string) bool {
	st, err := e.lstatPath(joinPath(g, "index.lock"))
	return err == nil && st.Kind != kindNone
}

// lockedRepo is the folder whose index.lock holds a change of p, inside a .git: the .git, or the submodule or the linked worktree in it
// which has p.
func (e *engine) lockedRepo(p string) string {
	if g, inner, _ := gitDirOf(p); !inSubmodule(inner) && !strings.HasPrefix(inner, "worktrees/") || e.indexLocked(g) {
		return g
	}
	parts := e.gitParts(p)
	return parts[len(parts)-1]
}

// noteGitWait remembers since when g's changes wait for index.lock and warns git_locked after
// gitLockMaxWaitMs.
func (e *engine) noteGitWait(g string) {
	since, ok := e.gitWait[g]
	if !ok {
		e.gitWait[g] = e.clock().Now()
		return
	}
	if e.clock().Now().Sub(since) >= contract.GitLockMaxWaitMs*time.Millisecond {
		e.warn(contract.WarnGitLocked, g, "git holds index.lock; .git changes wait", map[string]any{"path": g})
	}
}

func (e *engine) gitUnlocked(g string) {
	if _, ok := e.gitWait[g]; ok {
		delete(e.gitWait, g)
		e.clearWarn(contract.WarnGitLocked, g)
	}
}

// gitLoser has the stored version of a path inside .git take the place of this device's (state.md
// §12.3). The commit of a ref or a detached HEAD is kept on a ref of its own (keepOwn; again right
// before the replacement, since it may move once more until then: beforeGit), and so are the older
// entries of the stash. Any other file is put aside in .git/lunafold-conflicts/<UTC>/ (never synced),
// with an index also what git was in the middle of.
func (e *engine) gitLoser(ctx context.Context, c change) bool {
	if e.isStill(c.path) { // once the command ended
		e.waitStill(c.path, stillName{force: true})
		e.putBack(c)
		return false
	}
	if e.laptop() && isRuleFile(c.path) && e.ownRuleLeaves(c.path, "") != nil {
		e.retryLater(c.path)
		return false
	}
	return e.gitLoses(ctx, c)
}

// gitLoses is gitLoser for a file of which the owner's lines do not count on.
func (e *engine) gitLoses(ctx context.Context, c change) bool {
	_, inner := e.repoPath(c.path)
	if c.op == contract.OpPut && c.kind == contract.EntryFile && inner != "packed-refs" {
		data, err := e.fs.readFile(c.name, 64<<20)
		switch {
		case e.fs.unread(err):
			e.retryLater(c.path) // it loses once its own version can be kept
			return false
		case err != nil:
		case strings.HasPrefix(inner, "refs/"), isHead(inner) && isObjectID(strings.TrimSpace(string(data))):
			err = e.keepOwn(c.path)
		default:
			err = e.putGitAside(c.path, data)
			if isIndex(inner) {
				_, more := e.endOperation(ctx, c, nil)
				err = errors.Join(err, more)
			} else if inner == stashLog {
				err = errors.Join(err, e.keepStashes(ctx, c.path, true))
			}
		}
		if errors.Is(err, errInUse) {
			e.retryLater(c.path) // as above
			return false
		}
		if err != nil {
			e.log.Warn("keeping a losing .git file", "path", c.path, "err", err)
		}
	}
	if r := e.recs[c.path]; r != nil {
		cp := *r
		cp.Local = localStat{}
		e.setRec(c.path, &cp)
	}
	e.refetch[c.path] = true
	return true
}

// maxGitConfigBytes is far more than a config has. It goes up as one small file, in the form of the disk and in that of the hub.
const maxGitConfigBytes = contract.BlobBatchItemMaxBytes / 2

// storedConfig is a repository's config as the router has it, for the disk of a Windows PC (D-859).
type storedConfig struct {
	write []byte  // what this disk gets
	own   *gitOwn // the stored three; nil: a config that is not understood, and stays as it is
	added bool    // write has a line that the router does not have yet
}

// ownGitConfig reports whether name is a config in which this device has three keys of its own.
func (e *engine) ownGitConfig(name string) bool {
	return e.fs.windows && !e.s.opts.gitAsStored && isGitConfig(nfc(name))
}

// asStored is data, what the file name holds here, as the router gets it: a config with the stored three in place of a PC's.
func (e *engine) asStored(name string, data []byte) []byte {
	if !e.ownGitConfig(name) || len(data) > maxGitConfigBytes {
		return data
	}
	return withGitOwn(data, e.storedOwn(nfc(name)))
}

// storedOwn is what the stored version of the config p says of the three; a repository that began here is stored without them.
func (e *engine) storedOwn(p string) gitOwn {
	if own := e.gitOwn[p]; own != nil {
		return *own
	}
	if r := e.recs[p]; r != nil && r.GitOwn != nil {
		return *r.GitOwn
	}
	return gitOwn{}
}

// learnGitOwn reads the three from the config that the router has at p now, before this device's version takes its place.
// news: they are others than those the version was read with here, so it is looked at again before it goes up.
func (e *engine) learnGitOwn(ctx context.Context, p string) (news bool, err error) {
	en, _, err := e.hubNow(ctx, p)
	if err != nil || en == nil || en.Kind != contract.EntryFile || en.Size > maxGitConfigBytes {
		return false, err
	}
	c, err := e.storedConfig(ctx, en)
	if err != nil || c.own == nil || *c.own == e.storedOwn(p) {
		return false, err
	}
	e.gitOwn[p] = c.own
	e.markDirty(p)
	return true, nil
}

// storedConfig reads the config en from the router.
func (e *engine) storedConfig(ctx context.Context, en *contract.Entry) (*storedConfig, error) {
	var buf bytes.Buffer
	if err := e.writeChunks(ctx, &buf, en.Chunks); err != nil {
		return nil, err
	}
	own, ok := gitOwnOf(buf.Bytes())
	if !ok {
		return &storedConfig{write: buf.Bytes()}, nil
	}
	with := withAutocrlf(buf.Bytes())
	return &storedConfig{write: withGitOwn(with, gitOwnOnWindows(e.linksHere())), own: &own, added: len(with) > buf.Len()}, nil
}

// holdsConfig reports whether the file name is the config en but for the keys of this disk and the line that a PC adds, and
// whether it is already what c would write. c is nil for every other file.
func (e *engine) holdsConfig(name string, en *contract.Entry, c *storedConfig) (holds, ready bool) {
	if c == nil {
		return false, false
	}
	data, err := e.fs.readFile(name, maxGitConfigBytes)
	if err != nil {
		return false, false
	}
	ready = bytes.Equal(data, c.write)
	return ready || c.own != nil && digestBytes(withGitOwn(data, *c.own)).ContentID == en.ContentID, ready
}

// recordConfig is recordEntry for the config en that is on the disk as c has it.
func (e *engine) recordConfig(p string, en *contract.Entry, c *storedConfig, st localStat, name string) {
	if c.added {
		st = localStat{Kind: kindFile} // not what is here: the next scan sends the line
		e.markDirty(p)
	}
	e.recordEntry(p, en, st, name)
	e.recs[p].GitOwn = c.own
}

// giveAutocrlf writes the line of D-859 into the config of a repository here that has none, before it goes up. While git
// changes the file it is left alone: git's own write brings the next scan.
func (e *engine) giveAutocrlf(it *localItem) {
	if !e.ownGitConfig(it.path) {
		return
	}
	data, err := e.fs.readFile(it.name, maxGitConfigBytes)
	if err != nil {
		return
	}
	with := withAutocrlf(data)
	if len(with) == len(data) {
		return
	}
	unlock, err := e.lockGitConfig(it.name)
	if err != nil {
		return
	}
	defer unlock()
	st, err := e.fs.writeFile(it.name, false, 0, func(w ioWriter) error { _, err := w.Write(with); return err }, func(cur localStat) error {
		if !unchanged(cur, it.st) {
			return errLocalChanged
		}
		return nil
	})
	if err == nil {
		st.Mode, st.Mounted = it.st.Mode, it.st.Mounted
		it.st = st
	}
}

// lockGitConfig takes git's own lock on a config. git waits for no lock on it: it is held for one write.
func (e *engine) lockGitConfig(name string) (unlock func(), err error) {
	dir, err := e.fs.openDir(parentOf(name), true)
	if err != nil {
		return nil, err
	}
	free, err := makeLock(dir, "config.lock")
	if err != nil {
		closeDir(dir)
		return nil, &os.PathError{Op: "lock", Path: name, Err: err}
	}
	return func() { free(); closeDir(dir) }, nil
}

// linksHere reports whether this user may make symlinks on a PC's disk. It tries, once for each opened folder.
func (e *engine) linksHere() bool {
	if e.links == nil {
		name := tempName()
		_, err := makeLink(e.fs, name, "x", func(localStat) error { return nil })
		_ = e.fs.remove(name, false)
		e.links = new(err == nil)
	}
	return *e.links
}

// parsePackedRefs maps ref names to object ids (peeled lines skipped).
func parsePackedRefs(data []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		id, name, ok := strings.Cut(line, " ")
		if ok && isObjectID(id) {
			out[name] = id
		}
	}
	return out
}

func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// namedObjects returns the object ids a ref or index file names (state.md §12.2: receivers defer such
// a change until the objects exist locally). Those of a packed-refs are packedNames.
func namedObjects(inner string, data []byte) []string {
	switch {
	case strings.HasPrefix(inner, "refs/"):
		id := strings.TrimSpace(string(data))
		if isObjectID(id) {
			return []string{id}
		}
	case inner == "index":
		return indexObjects(data)
	}
	return nil
}

// Modes of a git index entry (https://git-scm.com/docs/index-format).
const (
	gitTypeMask = 0o170000
	gitFile     = 0o100000
	gitExec     = 0o100755
	gitLink     = 0o120000
	gitSub      = 0o160000 // a submodule's commit
)

// indexObjects lists the blob ids of a SHA-1 git index (versions 2–4), gitlinks left out.
func indexObjects(data []byte) []string {
	var ids []string
	eachIndexEntry(data, func(_, id []byte, mode uint32) {
		if mode&gitTypeMask != gitSub {
			ids = append(ids, hex.EncodeToString(id))
		}
	})
	return ids
}

// indexModes are the modes a git index lists, by path in the work tree.
func indexModes(data []byte) map[string]uint32 {
	modes := map[string]uint32{}
	eachIndexEntry(data, func(path, _ []byte, mode uint32) {
		if len(path) <= contract.PathMaxBytes {
			modes[string(path)] = mode
		}
	})
	return modes
}

// indexStaged reports whether a git index holds something that no commit has, or cannot be read. Each git add takes the id
// of the whole tree out of the extension TREE, a commit or a checkout puts it in, and a git status leaves it as it is.
func indexStaged(data []byte) bool {
	rest := eachIndexEntry(data, func(_, _ []byte, _ uint32) {})
	for len(rest) >= 8 {
		size := min(uint64(binary.BigEndian.Uint32(rest[4:8])), uint64(len(rest)-8))
		if ext := rest[8 : 8+size]; string(rest[:4]) == "TREE" {
			return len(ext) < 2 || ext[0] != 0 || ext[1] == '-'
		}
		rest = rest[8+size:]
	}
	return true
}

// dropsStaged reports whether the git index old has something staged and an entry that now, which takes its place, does not have. What
// was staged can be that entry, and then it is in no index any more. An index that cannot be read says nothing.
func dropsStaged(old, now []byte) (drops bool) {
	if !indexStaged(old) {
		return false
	}
	there := map[string]bool{}
	eachIndexEntry(now, func(path, id []byte, _ uint32) { there[string(id)+string(path)] = true })
	eachIndexEntry(old, func(path, id []byte, _ uint32) { drops = drops || !there[string(id)+string(path)] })
	return drops
}

// eachIndexEntry calls fn for the entries of a SHA-1 git index (versions 2–4), up to one that is cut
// off, and returns what follows the last one. path and id are fn's only until it returns.
func eachIndexEntry(data []byte, fn func(path, id []byte, mode uint32)) (rest []byte) {
	if len(data) < 12 || string(data[:4]) != "DIRC" {
		return nil
	}
	version := binary.BigEndian.Uint32(data[4:8])
	count := binary.BigEndian.Uint32(data[8:12])
	if version < 2 || version > 4 {
		return nil
	}
	const fixed = 62
	var path []byte
	off := 12
	for i := uint32(0); i < count; i++ {
		start := off
		if off+fixed > len(data) {
			return nil
		}
		mode := binary.BigEndian.Uint32(data[off+24 : off+28])
		id := data[off+40 : off+60]
		flags := binary.BigEndian.Uint16(data[off+60 : off+62])
		off += fixed
		if version >= 3 && flags&0x4000 != 0 {
			off += 2
		}
		kept := 0 // version 4 leaves out what a path begins with like the one before
		if version == 4 {
			drop, more := 0, true
			for ; more && off < len(data); off++ {
				drop = drop<<7 | int(data[off]&0x7f)
				if more = data[off]&0x80 != 0; more {
					drop++
				}
			}
			kept = min(max(len(path)-drop, 0), len(path)) // a broken length may be any number
		}
		nul := bytes.IndexByte(data[min(off, len(data)):], 0)
		if nul < 0 {
			return nil
		}
		path = append(path[:kept], data[off:off+nul]...)
		off += nul + 1
		if version < 4 {
			off = start + (off-start+7)/8*8
		}
		fn(path, id, mode)
	}
	return data[min(off, len(data)):]
}

// gitIndexes reads what the indexes of a space's git work trees list, each once: a scan has its own.
type gitIndexes struct {
	e     *engine
	trees map[string]workTree
	modes map[string]map[string]uint32 // by .git directory
	// held are the .git directories whose index, and the folders whose .git file, cannot be read now: what
	// they say is not known (D-424).
	held map[string]bool
}

// workTree is the git work tree a folder is in: its top folder and its .git directory ("" = none).
type workTree struct{ top, git string }

func newGitIndexes(e *engine) *gitIndexes {
	return &gitIndexes{e: e, trees: map[string]workTree{}, modes: map[string]map[string]uint32{}, held: map[string]bool{}}
}

// mode is the mode the index of p's work tree lists for p, 0 when it lists none. known is false while that
// index cannot be read.
func (x *gitIndexes) mode(p string) (mode uint32, known bool) {
	t := x.tree(parentOf(p))
	if t.git == "" {
		return 0, !x.held[t.top]
	}
	if t.top != "" {
		p = strings.TrimPrefix(p, t.top+"/")
	}
	mode = x.list(t.git)[p]
	return mode, !x.held[t.git]
}

// list is what the index in the .git directory g lists.
func (x *gitIndexes) list(g string) map[string]uint32 {
	modes, ok := x.modes[g]
	if !ok {
		data, err := x.e.fs.readFile(x.e.localPath(joinPath(g, "index")), 1<<30)
		modes, x.held[g] = indexModes(data), x.e.fs.unread(err)
		x.modes[g] = modes
	}
	return modes
}

func (x *gitIndexes) tree(dir string) workTree {
	if t, ok := x.trees[dir]; ok {
		return t
	}
	var t workTree
	g := joinPath(dir, ".git")
	switch st, _ := x.e.lstatPath(g); {
	case st.Kind == kindDir:
		t = workTree{dir, g}
	case st.Kind == kindFile: // a submodule's or a linked work tree's: it names the directory
		data, err := x.e.fs.readFile(x.e.localPath(g), maxRuleBytes)
		if x.e.fs.unread(err) {
			t = workTree{top: dir}
			x.held[dir] = true
			break
		}
		abs, named := x.e.gitdir(g, data)
		if rel, err := filepath.Rel(x.e.fs.root, abs); named && err == nil && filepath.IsLocal(rel) {
			t = workTree{dir, filepath.ToSlash(rel)}
		}
	case dir != "":
		t = x.tree(parentOf(dir))
	}
	x.trees[dir] = t
	return t
}

// gitHasObjects reports whether every id exists in .git directory g, loose or in a pack index.
func (e *engine) gitHasObjects(g string, ids []string) bool {
	if len(ids) == 0 {
		return true
	}
	var missing []string
	for _, id := range ids {
		st, err := e.lstatPath(joinPath(g, "objects/"+id[:2]+"/"+id[2:]))
		if err != nil || st.Kind != kindFile {
			missing = append(missing, id)
		}
	}
	return len(missing) == 0 || packsHave(e.packIndexes(g), missing)
}

// packsHave reports whether every id is in one of the packs.
func packsHave(packs [][]byte, ids []string) bool {
	return !slices.ContainsFunc(ids, func(id string) bool {
		raw, err := hex.DecodeString(id)
		return err != nil || len(raw) == 0 || !slices.ContainsFunc(packs, func(idx []byte) bool { return packHas(idx, raw) })
	})
}

// pruned are the loose objects a scan misses although another device wrote them and no pack here has
// them, with the folders above them. git deleted them here because nothing here names them: the
// branch that does may still be on its way, since objects travel first (state.md §12.2). They are
// fetched again; deleted everywhere, they would leave that branch broken on every device. The branch
// never comes where this disk cannot hold its name (nameless): there the packs of other devices are
// kept too, and the loose objects that this one wrote (D-996). The same holds where a worktree is on
// another device only (treesElsewhere). A pack that this server made goes there too, but not when the
// commit on which such a worktree stands is in no pack here: git made the next one without it.
//
// A path is true when it is fetched again now, and false when it waits for a second look a moment later, since somebody may be at work
// there (stillGoing). All else that git deleted here is noted too: whether the router loses it is found out right before that (lastLook).
func (e *engine) pruned(out *scanOut) map[string]bool {
	kept, missed := map[string]bool{}, map[string]map[string]bool{}
	if !e.s.id.known() {
		return kept // nothing is sent yet, and who this device is not known
	}
	packs, nameless, far, short, here := map[string][][]byte{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	e.listed = map[string]folderNames{}
	defer func() { e.listed = nil }()
	note := func(g, p string, goes bool) {
		if missed[g] == nil {
			missed[g] = map[string]bool{}
		}
		missed[g][p] = goes
	}
	for p, r := range e.recs {
		if !r.observed() || out.items[p] != nil || !out.covers(p) {
			continue
		}
		g, name := e.objectOf(p)
		if g == "" {
			if repo, _ := objectFile(p); repo != "" { // of a submodule
				note(repo, p, true)
			}
			continue
		}
		id, err := hex.DecodeString(strings.ReplaceAll(name, "/", ""))
		pack, own := err != nil, r.Writer == e.deviceID()
		if _, ok := nameless[g]; !ok {
			far[g] = e.treesElsewhere(g)
			nameless[g] = far[g] || e.nameless(g)
			short[g] = len(e.heads[g]) > 0 && !packsHave(e.packIndexes(g), e.heads[g])
		}
		if far[g] { // a program here moves a repository with all that others made in it
			own = r.maker() == e.deviceID() && !(pack && short[g])
		}
		if pack && own || (pack || own) && !nameless[g] {
			note(g, p, true)
			continue
		}
		if _, ok := packs[g]; !ok {
			packs[g] = e.packIndexes(g)
		}
		if !pack && (own || !far[g]) && slices.ContainsFunc(packs[g], func(idx []byte) bool { return packHas(idx, id) }) {
			continue
		}
		if head := joinPath(g, "HEAD"); !here[g] {
			if st, err := e.lstatPath(head); err != nil || st.Kind != kindFile || !e.itself(head) {
				continue // the whole repository is gone, or its folder has other capitals now (state.md §5.3)
			}
			here[g] = true
		}
		note(g, p, false)
	}
	if !out.peek {
		e.noteMissing(out, missed)
	}
	for g, files := range missed {
		still := e.stillGoing(g)
		for p, goes := range files {
			for a := p; !goes && a != g; a = parentOf(a) {
				kept[a] = !still
			}
		}
	}
	return kept
}

// objectOf is the repository whose object p is (gitObject), and p's name among them; "" for any other path. Those of a repository
// inside another one's .git, as a submodule has it, count on a server with some of the projects only (treesElsewhere).
func (e *engine) objectOf(p string) (repo, name string) {
	const objects = "/objects/"
	if g, _, _ := gitDirOf(p); gitObject(p) {
		return g, p[len(g)+len(objects):]
	} else if i := strings.LastIndex(p, objects); g != "" && i > len(g) && e.mine() != nil && gitObject(".git"+p[i:]) && e.hadRepo(p[:i]) {
		return p[:i], p[i+len(objects):]
	}
	return "", ""
}

// nameless reports whether the repository g has a branch or a tag whose name this disk cannot hold (D-423): git here does
// not know that something names its commits, and cleans them up.
func (e *engine) nameless(g string) bool {
	if !e.fs.windows {
		return false
	}
	refs := joinPath(g, "refs")
	for p, r := range e.recs {
		if isUnder(p, refs) && r.remote() && !r.observed() {
			if _, rule := e.fs.refuses(p); rule != "" {
				return true
			}
		}
	}
	return false
}

// dirNames are the names in folder p of this disk; none when it cannot be read.
func (e *engine) dirNames(p string) []string {
	fd, err := e.fs.openDir(e.localPath(p), false)
	if err != nil {
		return nil
	}
	defer closeDir(fd)
	names, _ := readDirNames(fd)
	return names
}

// packIndexes reads g's pack .idx files.
func (e *engine) packIndexes(g string) [][]byte {
	dir := joinPath(g, "objects/pack")
	var out [][]byte
	for _, n := range e.dirNames(dir) {
		if strings.HasSuffix(n, ".idx") {
			if b, err := e.fs.readFile(e.localPath(joinPath(dir, n)), 1<<30); err == nil {
				out = append(out, b)
			}
		}
	}
	return out
}

// packHas looks id up in a version-2 pack index.
func packHas(idx, id []byte) bool { return packFind(idx, id) >= 0 }

// packFind is the place of id in the list of a version-2 pack index (fan-out table, then sorted ids), -1 when it is not there.
func packFind(idx, id []byte) int {
	const header = 8
	if len(idx) < header+256*4 || !bytes.Equal(idx[:4], []byte{0xff, 't', 'O', 'c'}) || binary.BigEndian.Uint32(idx[4:8]) != 2 {
		return -1
	}
	n := len(id)
	fan := func(i int) int {
		if i < 0 {
			return 0
		}
		return int(binary.BigEndian.Uint32(idx[header+i*4:]))
	}
	lo, hi := fan(int(id[0])-1), fan(int(id[0]))
	base := header + 256*4
	if lo > hi || base+hi*n > len(idx) || base+fan(255)*n > len(idx) {
		return -1
	}
	i := lo + sort.Search(hi-lo, func(k int) bool { return bytes.Compare(idx[base+(lo+k)*n:base+(lo+k+1)*n], id) >= 0 })
	if i < hi && bytes.Equal(idx[base+i*n:base+(i+1)*n], id) {
		return i
	}
	return -1
}
