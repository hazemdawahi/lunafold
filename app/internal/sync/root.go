package sync

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// errRootMissing: the space root is missing, unreadable or suddenly empty (state.md §9); nothing is
// committed or applied until it is back or the owner runs `lunafold sync rescan`.
var errRootMissing = contract.NewError(contract.CodeInvalidState, "sync: the space root is missing or suddenly empty").
	WithDetails(map[string]any{"state": string(contract.SyncPausedRootMissing)})

// maxRuleBytes bounds the rule files the syncer reads.
const maxRuleBytes = 1 << 20

// ensureRoot keeps the root handle open and current. A root that now names another tree (replaced,
// restored, re-created) drops the per-path state: the space is materialized again without
// inferring deletes (state.md §9, CR-1).
func (e *engine) ensureRoot() error {
	if e.fs != nil && e.fs.stale() {
		e.closeRoot()
	}
	if e.fs == nil {
		fs, err := openRoot(e.root, !e.laptop())
		var up *unsafePathError
		if errors.As(err, &up) {
			e.warn(contract.WarnUnsafePath, "", "the space root or a folder above it is a symlink; the space is not synced until it is a folder again",
				map[string]any{"path": "", "root": e.root})
		}
		if err != nil {
			e.rootIssue = "missing"
			return errRootMissing
		}
		// The root's own warning only: the remote changes not written here keep theirs, so the full
		// scan that follows tries them again (clearWarn with "" would drop every one of them).
		e.dropWarn(contract.WarnUnsafePath, "")
		fs.owner = e.s.deps.Owner
		id, err := fs.identity()
		if err != nil {
			fs.Close()
			e.rootIssue = "missing"
			return errRootMissing
		}
		e.fs = fs
		_, e.mounts = e.lookMounts()
		// Records without a tree are of a first copy that was cut, or of a reset that was: nobody knows in which folder.
		if was := e.meta.Tree; was == nil && len(e.recs) > 0 || was != nil && (!id.same(*was, e.s.store.db.Path()) || e.older()) {
			e.log.Warn("space root replaced, or back in an older state; materializing it again", "root", e.root)
			e.resetTree()
		}
		if was := e.meta.Tree; was == nil || *was != id {
			e.meta.Tree, e.metaDirty = &id, true // before anything is written here, and when the disk has another number now
		}
		e.foldFS = detectFold(fs.root)
		e.foldWide = e.foldFS && volumeType(fs.root) != "apfs"
		e.upRules.reset()
		e.downRules.reset()
		e.fullDue = true
		if e.rootIssue == "missing" {
			e.rootIssue = ""
		}
		if !e.s.opts.NoWatcher {
			w, err := startWatcher(fs.root, skipWatch, e.notify)
			if err != nil {
				e.log.Warn("file watcher unavailable; relying on rescans", "err", err)
			} else {
				e.watch = w
			}
		}
	}
	if e.rootIssue == "empty" {
		names, err := readDirNames(e.fs.fd)
		if err != nil || len(names) == 0 {
			return errRootMissing
		}
		e.rootIssue = ""
		e.fullDue = true
	}
	e.checkVolumes()
	return nil
}

// volume is a filesystem mounted below the space root: its mount point relative to the root,
// whether it folds names (true when it does not say), and its type ("apfs", "hfs", …; "" off macOS).
// probe, when set, answers fold instead (macOS: asked once per mount, off the engine goroutine).
type volume struct {
	dir   string
	fold  bool
	kind  string
	probe func() bool
}

// checkVolumes widens the path rules' fold to the volumes mounted below the root: an HFS+ or exFAT
// volume mounted at a folder of the space opens names the root's fold keeps apart, so the whole
// space then folds like the widest of them (D-125). Mounts come and go: every step looks again. A
// volume in a folder both directions' rules ignore is not asked: nothing syncs there.
func (e *engine) checkVolumes() {
	fold, wide, at := false, false, ""
	mounted, mounts := e.lookMounts()
	e.mounts = mounts
	for _, v := range mounted {
		if v.probe != nil {
			if e.rules != nil && e.upRules.decide(v.dir, true).excluded && e.downRules.decide(v.dir, true).excluded {
				continue
			}
			v.fold = v.probe()
		}
		if v.fold {
			fold, wide, at = true, wide || v.kind != "apfs", v.dir
		}
	}
	if fold == e.nestedFold && wide == e.nestedWide {
		return
	}
	if fold {
		e.log.Info("a volume mounted in the space folds names; the path rules fold like it", "mount", at, "wide", wide)
	}
	e.nestedFold, e.nestedWide = fold, wide
	e.rulesChanged()
}

func (e *engine) closeRoot() {
	if e.watch != nil {
		e.watch.Close()
		e.watch = nil
	}
	if e.fs != nil {
		e.fs.Close()
		e.fs = nil
	}
}

// resetTree forgets every per-path record of the space. The tree reflects no seq until it is
// materialized again, so AppliedSeq and WaitApplied do not count the old tree's (a session granted
// right after a machine's space folder moved waits for the new folder, D-337).
func (e *engine) resetTree() {
	e.mu.Lock()
	e.applied = 0
	e.mu.Unlock()
	e.recs, e.former = map[string]*record{}, map[string]formerRecord{}
	clear(e.dirtyRecs)
	clear(e.dirtyFormer)
	e.deferred = map[string]applyItem{}
	e.meta.Materialized, e.meta.Tree, e.meta.HadFiles = false, nil, false
	e.meta.Reviews, e.meta.ConflictOf, e.meta.OwnRules = nil, nil, nil
	e.metaDirty = true
	e.persist() // before the records go: without them the next start would find nothing older, and fill nothing
	if err := e.s.store.resetRecords(e.ns); err != nil {
		e.log.Error("resetting records", "err", err)
	}
}

// skipWatch leaves built-in excluded directories (node_modules, …) out of inotify watches.
func skipWatch(rel string) bool { return lastMatch(builtinPatterns, rel, true) > 0 }

// detectFold reports whether the filesystem of root folds case. macOS answers for the volume
// (volumeFolds). Elsewhere, or when the volume does not say, a temp file made in the root is looked
// up with its ASCII letters' case swapped (probeFold): ext4 and f2fs fold per folder, and a root
// that is a mount point is not on its parent's volume. When the root takes no file, the root reached
// with the case of its last component's ASCII letters swapped is the same directory: every
// filesystem that folds case folds ASCII, while Go's case of other letters is not the disk's (ı
// becomes I, which APFS keeps apart from ı, so a folder named "Yazılım" swapped by Go is another
// name there).
func detectFold(root string) bool {
	if fold, ok := volumeFolds(root); ok {
		return fold
	}
	if fold, ok := probeFold(root); ok {
		return fold
	}
	base := filepath.Base(root)
	swapped := strings.Map(swapASCII, base)
	if swapped == base {
		return runtime.GOOS == "darwin"
	}
	a, err := os.Stat(root)
	if err != nil {
		return runtime.GOOS == "darwin"
	}
	b, err := os.Stat(filepath.Join(filepath.Dir(root), swapped))
	if err != nil {
		return false
	}
	return os.SameFile(a, b)
}

// swapASCII swaps the case of an ASCII letter.
func swapASCII(r rune) rune {
	switch {
	case 'a' <= r && r <= 'z':
		return r - 'a' + 'A'
	case 'A' <= r && r <= 'Z':
		return r - 'A' + 'a'
	}
	return r
}

// probeFold makes a temp file in dir (a name the scans skip and remove) and looks it up with its
// ASCII letters' case swapped; ok is false when dir takes no file.
func probeFold(dir string) (fold, ok bool) {
	name := tempName()
	p := filepath.Join(dir, name)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, false
	}
	defer os.Remove(p)
	a, err := f.Stat()
	f.Close()
	if err != nil {
		return false, false
	}
	b, err := os.Lstat(filepath.Join(dir, strings.Map(swapASCII, name)))
	if errors.Is(err, os.ErrNotExist) {
		return false, true
	}
	if err != nil {
		return false, false
	}
	return os.SameFile(a, b), true
}

// refreshRules rebuilds the rule evaluator from the space's current neverSyncOverrides.
func (e *engine) refreshRules() {
	var overrides []string
	if e.laptop() && e.s.deps.Spaces != nil {
		for _, sp := range e.s.deps.Spaces() {
			if sp.SpaceID == e.ns {
				overrides = sp.NeverSyncOverrides
			}
		}
	}
	e.rules = newRules(overrides, e.laptop())
	e.rules.fold = e.ruleFold
	e.upRules.reset()
	e.downRules.reset()
}

// ruleFold is how the path rules (never synced, protected, settings files) compare this space's
// paths (state.md §5.3, §10.3–§10.4): when the local filesystem folds names, under the disk's fold
// as well, so ".Claude/settings.json" and ".mcp.jſon" are ".claude/settings.json" and ".mcp.json"
// on APFS (any other folding disk gets the wide key); else folded like the space when it is
// caseInsensitive; else as spelled. A folding volume mounted below the root counts as the disk.
func (e *engine) ruleFold() contract.RuleFold {
	fold := e.foldFS || e.nestedFold
	switch {
	case fold && (e.foldFS && e.foldWide || e.nestedWide):
		return contract.FoldWide
	case fold:
		return contract.FoldAPFS
	case e.s.id.caseInsensitive(e.ns):
		return contract.FoldSpace
	}
	return contract.FoldNone
}

// rootFrame is the frame above the space root: no patterns yet, and the fold under which the
// ignore files' patterns also match when the local disk folds names (state.md §10.1).
func (e *engine) rootFrame() *frame { return &frame{fold: e.diskFold()} }

// diskFold is the local disk's fold when it folds names (FoldAPFS, FoldWide), else FoldNone.
func (e *engine) diskFold() contract.RuleFold {
	if rf := e.ruleFold(); rf == contract.FoldAPFS || rf == contract.FoldWide {
		return rf
	}
	return contract.FoldNone
}

// ruleView evaluates the ignore rules for one direction: uploads (own=true: a laptop's own copies of
// rule files others changed, state.md §10.1) or downloads (the rule files on disk).
type ruleView struct {
	e      *engine
	own    bool
	frames map[string]*frame
	excl   map[string]bool
}

func (v *ruleView) reset() { v.frames, v.excl = nil, nil }

func (v *ruleView) init() {
	if v.frames == nil {
		v.frames, v.excl = map[string]*frame{}, map[string]bool{}
	}
}

// frame returns the patterns in effect inside dir, or excluded=true when dir or an ancestor is
// excluded (git rule: nothing below an excluded directory is re-included).
func (v *ruleView) frame(dir string) (f *frame, excluded bool) {
	v.init()
	if f, ok := v.frames[dir]; ok {
		return f, false
	}
	if v.excl[dir] {
		return nil, true
	}
	parent := v.e.rootFrame()
	if dir != "" {
		pf, ex := v.frame(parentOf(dir))
		if ex || v.e.rules.decide(pf, dir, true).excluded {
			v.excl[dir] = true
			return nil, true
		}
		parent = pf
	}
	f = v.childFrame(parent, dir, nil)
	v.frames[dir] = f
	return f, false
}

// childFrame adds dir's rule files to parent. names, when known, lists dir's entries so absent rule
// files are not read; else heldNames looks them up.
func (v *ruleView) childFrame(parent *frame, dir string, names map[string]bool) *frame {
	if names == nil {
		names = v.e.heldNames(dir, gitignoreName, lunafoldignoreName, ".git")
	}
	read := func(name string) []byte {
		first := name
		if i := strings.IndexByte(name, '/'); i >= 0 {
			first = name[:i]
		}
		p := joinPath(dir, name)
		if names != nil && !names[first] {
			if !v.own {
				return nil
			}
			if _, own := v.e.ownRule(p); !own {
				return nil
			}
		}
		return v.e.ruleData(p, v.own)
	}
	return parent.child(read(gitignoreName), read(lunafoldignoreName), read(gitExcludeRel), dir)
}

// decide applies the rules to p, ancestors included.
func (v *ruleView) decide(p string, isDir bool) decision {
	f, ex := v.frame(parentOf(p))
	if ex {
		return decision{excluded: true, reason: "parent"}
	}
	return v.e.rules.decide(f, p, isDir)
}

// heldNames reports which of names the local folder of dir holds byte for byte. A disk that folds
// names opens ".gitignore" for a ".GITIGNORE", which is not a rule file (state.md §10.1).
func (e *engine) heldNames(dir string, names ...string) map[string]bool {
	held := map[string]bool{}
	if e.fs == nil {
		return held
	}
	fd, err := e.fs.openDir(e.localPath(dir), false)
	if err != nil {
		return held
	}
	defer unix.Close(fd)
	for _, n := range names {
		if st, err := statAt(fd, n); err == nil && st.Kind != kindNone {
			held[n], _, _ = findName(fd, n)
		}
	}
	return held
}

// ruleData reads a rule file: a laptop's own copy for uploads when one is kept, else the disk.
func (e *engine) ruleData(p string, own bool) []byte {
	if own && e.laptop() {
		if r, ok := e.ownRule(p); ok {
			if r.Absent {
				return nil
			}
			return []byte(r.Data)
		}
	}
	if e.fs == nil {
		return nil
	}
	b, err := e.fs.readFile(e.localPath(p), maxRuleBytes)
	if err != nil {
		return nil
	}
	return b
}

// ownRule is the laptop's own copy of the rule file the disk opens at p (state.md §10.1), kept under
// the path of the names the disk holds. On a disk that folds names a scan may reach a folder under
// another name of the space (a machine's "ioſ" or, in a case-sensitive space, "IOS" for the
// laptop's "ios" on APFS): its rule files are the same files, so they get the same own copies, and
// the other principal's version on the disk never governs uploads through it (D-114).
func (e *engine) ownRule(p string) (ownRule, bool) {
	if len(e.meta.OwnRules) == 0 {
		return ownRule{}, false
	}
	f := e.diskFold()
	if f == contract.FoldNone {
		r, ok := e.meta.OwnRules[p]
		return r, ok
	}
	k, same := ignoreKey(p, f), false
	for q := range e.meta.OwnRules {
		if same = ignoreKey(q, f) == k; same {
			break
		}
	}
	if !same {
		return ownRule{}, false
	}
	if dir, ok := e.diskPath(parentOf(p)); ok {
		p = joinPath(dir, baseOf(p))
	}
	r, ok := e.meta.OwnRules[p]
	return r, ok
}

// rulesChanged drops the cached rule frames after a rule file changed (locally or remotely).
func (e *engine) rulesChanged() {
	e.upRules.reset()
	e.downRules.reset()
	e.fullDue = true
}

// localPath maps a space path to its local relative path (local spellings of NFD names, §5.2).
func (e *engine) localPath(p string) string {
	if p == "" {
		return ""
	}
	if r := e.recs[p]; r != nil && r.LocalName != "" {
		return r.LocalName
	}
	parent := parentOf(p)
	if parent == "" {
		return p
	}
	return joinPath(e.localPath(parent), baseOf(p))
}

// lstatPath stats a space path locally (kindNone when missing or unreachable).
func (e *engine) lstatPath(p string) (localStat, error) {
	st, err := e.fs.lstat(e.localPath(p))
	var nd *notDirError
	if errors.As(err, &nd) || errors.Is(err, unix.ENOTDIR) {
		return localStat{}, nil
	}
	return st, err
}
