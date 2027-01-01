package sync

import (
	"bytes"
	"cmp"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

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
	if e.fs != nil && (e.fs.stale() || mayLook(e.fs.root) != nil) {
		e.closeRoot()
	}
	if e.fs == nil {
		fs, err := openRoot(e.root, !e.laptop())
		var up *unsafePathError
		if errors.As(err, &up) {
			e.warn(contract.WarnUnsafePath, "", "the space root or a folder above it is a symlink; the space is not synced until it is a folder again",
				map[string]any{"path": "", "root": e.root})
		}
		if err == nil {
			if err = mayLook(fs.root); err != nil {
				fs.Close()
			}
		}
		if err != nil {
			e.rootIssue, e.noRight = "missing", noRight(err)
			return errRootMissing
		}
		// The root's own warning only: the remote changes not written here keep theirs, so the full
		// scan that follows tries them again (clearWarn with "" would drop every one of them).
		e.dropWarn(contract.WarnUnsafePath, "")
		fs.owner = e.s.deps.Owner
		fs.windows = fs.windows || e.s.opts.windows
		if data, ok := e.s.deps.Data.(contract.SyncDataRuns); ok && fs.windows {
			fs.runs = func(rel string) bool { return data.Runs(e.ns, nfc(rel)) }
		}
		fs.swaps = !fs.windows
		id, err := fs.identity()
		if err != nil {
			fs.Close()
			e.rootIssue, e.noRight = "missing", noRight(err)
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
		e.settleLanding()
		e.fullDue = true
		if e.rootIssue == "missing" {
			e.rootIssue, e.noRight = "", ""
		}
		e.startWatch()
	}
	e.watchAgain()
	e.newDevice()
	e.keepCase()
	if e.rootIssue == "empty" {
		names, err := readDirNames(e.fs.fd)
		if err != nil || len(names) == 0 {
			return errRootMissing
		}
		e.rootIssue = ""
		e.fullDue = true
	}
	if e.checkVolumes() {
		e.closeRoot()
		return e.ensureRoot() // what is on the drive may be older than its records: that is asked when the root is opened
	}
	return nil
}

// mayLook is why this program may not look into a folder that is there; nil when it may, and for any other fault. An open handle
// tells nothing: it goes on after the right is gone, and what is below then looks gone. Not asked on Windows, where nobody can
// rename a folder in the moment in which it is open here: there only the opening of the root tells it.
func mayLook(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err == nil {
		_, err = f.Readdirnames(1)
		f.Close()
	}
	if err == nil || errors.Is(err, io.EOF) {
		_, err = os.Lstat(dir + string(filepath.Separator) + ".")
	}
	if noRight(err) != "" {
		return err
	}
	return nil
}

// noRight is who keeps a folder from this program: the system itself, as macOS does with Documents until the owner allows it, or
// the rights of the folder; "" for any other error.
func noRight(err error) string {
	switch {
	case !errors.Is(err, os.ErrPermission):
		return ""
	case errors.Is(err, syscall.EPERM):
		return contract.NoRightSystem
	}
	return contract.NoRightUser
}

// errNoRight is the last error of a folder that is there and may not be read.
func errNoRight(who string) *contract.ErrorBody {
	b := contract.NewError(contract.CodeForbidden, "sync: the space root may not be read").
		WithDetails(map[string]any{"state": string(contract.SyncPausedRootMissing), "noRight": who}).Body()
	return &b
}

// welcomed reports whether the hub said who this device is, and the round began after it. The welcome can come in the middle of
// a round, and whose the records are is looked at as one begins (newDevice). Until the next one, what is gone from the folder may
// have gone while this computer was in no workspace: nothing is told by it (D-723).
func (e *engine) welcomed() bool { return e.s.id.known() && e.meta.Device == e.deviceID() }

// newDevice looks whose records these are, once the hub said who this device is. A computer that was removed and joined again is
// a new one: what went from its folder in between is no delete and is fetched again, what changed there is an edit of the
// recorded version, and the deletes that the hub held for the one before are none of its own (state.md §9, D-723).
func (e *engine) newDevice() {
	if !e.s.id.known() || e.meta.Device == e.deviceID() {
		return
	}
	id, own := e.deviceID(), false
	if e.meta.Device == "" { // from before D-723: what the device wrote tells
		for _, r := range e.recs {
			own = own || r.Writer == id
		}
	}
	e.meta.Device, e.metaDirty = id, true
	if own {
		return
	}
	for p, r := range e.recs {
		if !r.observed() || !r.remote() || e.away(p, r.Local) {
			continue
		}
		if st, err := e.lstatPath(p); err == nil && st.Kind != r.Local.Kind && !e.packedAway(p) {
			e.fetchAgain(p)
		}
	}
	e.meta.HadFiles, e.meta.Guards, e.meta.Landing, e.fullDue = false, nil, nil, true
	e.dropHeld()
	if e.rootIssue == "empty" {
		e.rootIssue = ""
	}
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
// volume in a folder both directions' rules ignore is not asked: nothing syncs there. It reports whether one came since the last
// look.
func (e *engine) checkVolumes() (came bool) {
	fold, wide, at := false, false, ""
	mounted, mounts := e.lookMounts()
	came = slices.ContainsFunc(mounts, func(p string) bool { return !slices.Contains(e.mounts, p) })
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
		return came
	}
	if fold {
		e.log.Info("a volume mounted in the space folds names; the path rules fold like it", "mount", at, "wide", wide)
	}
	e.nestedFold, e.nestedWide = fold, wide
	e.rulesChanged()
	return came
}

func (e *engine) closeRoot() {
	if e.watch != nil {
		e.watch.Close()
		e.watch = nil
	}
	if e.fs != nil {
		e.fs.Close()
		e.fs, e.links = nil, nil
	}
}

// resetTree forgets every per-path record of the space. The tree reflects no seq until it is
// materialized again, so AppliedSeq and WaitApplied do not count the old tree's (a session granted
// right after a machine's space folder moved waits for the new folder, D-337).
func (e *engine) resetTree() {
	e.mu.Lock()
	e.applied, e.known, e.feedSaid, e.heldAt = 0, 0, 0, nil
	e.mu.Unlock()
	e.recMu.Lock()
	e.recs, e.former, e.ready = map[string]*record{}, map[string]formerRecord{}, false
	e.recMu.Unlock()
	clear(e.dirtyRecs)
	clear(e.dirtyFormer)
	clear(e.unreadRules)
	e.deferred = map[string]applyItem{}
	clear(e.stand.still) // the first copy brings all of it
	e.meta.Materialized, e.meta.Tree, e.meta.HadFiles = false, nil, false
	e.meta.ConflictOf, e.meta.HalfDBs, e.meta.BesideDBs, e.meta.Landing, e.meta.Shut, e.meta.Passed = nil, nil, nil, nil, nil, nil
	// A laptop's own rules and their reviews stay: another folder makes no other principal's rules its own.
	maps.DeleteFunc(e.meta.Reviews, func(_ string, r reviewItem) bool { return r.Kind != reviewRules })
	e.metaDirty = true
	e.persist() // before the records go: without them the next start would find nothing older, and fill nothing
	if err := e.s.store.resetRecords(e.ns); err != nil {
		e.log.Error("resetting records", "err", err)
	}
}

func (e *engine) startWatch() {
	if e.s.opts.NoWatcher {
		return
	}
	w, err := startWatcher(e.fs.root, func(rel string) bool { return !e.takesIn.Load() && skipWatch(rel) }, e.notify)
	if err != nil {
		e.log.Warn("file watcher unavailable; relying on rescans", "err", err)
		return
	}
	e.watch = w
}

// watchAgain starts the watch anew when it ended by itself while the folder is still there (D-868), at once and then after
// longer and longer pauses. What changed in between is found by the full scan.
func (e *engine) watchAgain() {
	w, ok := e.watch.(interface{ ended() bool })
	if !ok || !w.ended() || e.clock().Now().Before(e.watchAt) {
		return
	}
	e.watch.Close() // it stays here, ended, when no new one starts
	e.watchTries++
	e.watchAt = e.clock().Now().Add(e.retryWait(e.watchTries))
	e.log.Warn("the file watcher ended; it starts again", "root", e.root)
	e.startWatch()
	e.fullDue = true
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
	e.rules.kept = e.keptOut
	e.rules.fold = e.ruleFold
	e.upRules.reset()
	e.downRules.reset()
	clear(e.unreadRules) // the full scan that follows reads them again, unless their folder is ignored by now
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
	down   bool // what comes down: of a folder that is stopping, what is missing here still does (engine.keptOut)
	frames map[string]*frame
	excl   map[string]bool
	// noGit: what git leaves out counts for nothing (results.go).
	noGit bool
	// leftOnly: only the rule files that went with their folder count (endLeftRules).
	leftOnly bool
}

func (v *ruleView) reset() {
	v.frames, v.excl, v.e.trees.stays, v.e.leftKeys = nil, nil, nil, nil
	v.e.keepAgain()
}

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
	parent.down = v.down
	if dir != "" {
		pf, ex := v.frame(parentOf(dir))
		if ex || v.e.rules.decide(pf, dir, true).excluded || v.own && !v.noGit && v.e.staysBack(dir) {
			v.excl[dir] = true
			return nil, true
		}
		parent = pf
	}
	if f = v.childFrame(parent, dir, nil); f == nil {
		return nil, true
	}
	v.frames[dir] = f
	return f, false
}

// childFrame adds dir's rule files to parent. names, when known, lists dir's entries so absent rule
// files are not read; else heldNames looks them up. It is nil for uploads while one of them cannot be
// read (ruleData): what must stay on this device is not known then.
func (v *ruleView) childFrame(parent *frame, dir string, names map[string]bool) *frame {
	if v.leftOnly {
		left := func(name string) []byte {
			if text := v.e.meta.LeftRules[joinPath(dir, name)]; text != "" {
				return []byte(text)
			}
			return nil
		}
		return parent.child(left(gitignoreName), left(lunafoldignoreName), left(gitExcludeRel), dir)
	}
	if names == nil {
		names = v.e.heldNames(dir, gitignoreName, lunafoldignoreName, ".git")
	}
	var now, was [3][]byte
	changing := parent.was != nil
	for i, name := range []string{gitignoreName, lunafoldignoreName, gitExcludeRel} {
		first, _, _ := strings.Cut(name, "/")
		if v.noGit && name != lunafoldignoreName {
			continue
		}
		p := joinPath(dir, name)
		var err error
		if now[i], was[i], err = v.e.ruleData(p, names == nil || names[first], v.own); err != nil {
			if v.e.unreadRules[dir] != p {
				v.e.log.Warn("a rule file cannot be read; its folder waits", "path", p, "err", err)
			}
			v.e.unreadRules[dir] = p
			v.e.retryLater(p)
			return nil
		}
		changing = changing || !bytes.Equal(now[i], was[i])
		if name == lunafoldignoreName && v.e.fs != nil && v.e.fs.windows && (bytes.HasPrefix(now[i], []byte("!")) || bytes.Contains(now[i], []byte("\n!"))) {
			v.e.takesIn.Store(true)
		}
	}
	if v.own && !v.noGit && v.e.unreadRules[dir] != "" {
		delete(v.e.unreadRules, dir)
		v.e.notify(nil, true) // what waited there, below it too
	}
	f := parent.child(now[0], now[1], now[2], dir)
	if !changing {
		return f
	}
	both := *f
	if both.was = nothingNew; parent.was == nil || !v.e.rules.decide(parent.was, dir, true).excluded {
		both.was = cmp.Or(parent.was, parent).child(was[0], was[1], was[2], dir)
	}
	return &both
}

// rulesUnread reports whether what stays on this device in the folder dir is not known now (childFrame).
func (e *engine) rulesUnread(dir string) bool {
	for d := range e.unreadRules {
		if isUnder(dir, d) {
			return true
		}
	}
	return false
}

// nothingNew are the rules inside a folder that the rule files excluded when they last stood still.
var nothingNew = &frame{lunafold: mustPatterns("*")}

// decide applies the rules to p, ancestors included.
func (v *ruleView) decide(p string, isDir bool) decision {
	f, ex := v.frame(parentOf(p))
	if ex {
		return decision{excluded: true, reason: "parent"}
	}
	return v.decideIn(f, p, isDir)
}

// decideIn applies the rules to p, whose parent directory has frame f. While a rule file there changes, what
// it excluded before stays excluded, but for what is synced already (state.md §10.1).
func (v *ruleView) decideIn(f *frame, p string, isDir bool) decision {
	d := v.e.rules.decide(f, p, isDir)
	if f.was != nil && !d.excluded && !v.e.recs[p].observed() {
		if w := v.e.rules.decide(f.was, p, isDir); w.excluded {
			return w
		}
	}
	if entry := treeEntry(p); entry != "" && v.own && !d.excluded && v.e.staysHere(entry) {
		return decision{excluded: true, reason: "worktree"}
	}
	if v.own && !v.noGit {
		return v.e.orLeft(p, d)
	}
	return d
}

// heldNames reports which of names the local folder of dir holds byte for byte. A disk that folds
// names opens ".gitignore" for a ".GITIGNORE", which is not a rule file (state.md §10.1). It is nil when
// a Windows PC cannot look into the folder now: ruleData then finds out for each file (D-424).
func (e *engine) heldNames(dir string, names ...string) map[string]bool {
	held := map[string]bool{}
	if e.fs == nil {
		return held
	}
	fd, err := e.fs.openDir(e.localPath(dir), false)
	if e.fs.unread(err) {
		return nil
	}
	if err != nil {
		return held
	}
	defer closeDir(fd)
	for _, n := range names {
		st, err := statEntry(fd, n)
		if err == nil && st.Kind != kindNone {
			held[n], _, err = findName(fd, n)
		}
		if err != nil && e.fs.windows {
			return nil
		}
	}
	return held
}

// ruleData reads rule file p, which its folder has when held says so: a laptop's own copy for uploads when
// one is kept, else the disk. was is what counts beside it for uploads: what the file said before (steady),
// or before a lost run (undoneRule). An error means that a Windows PC cannot read the file now
// (localFS.unread) and that it is not as it was when it was read last: what it says is not known (D-424).
func (e *engine) ruleData(p string, held, own bool) (now, was []byte, err error) {
	var st localStat
	unread := false
	r, kept := e.ownRule(p)
	kept = kept && own && e.laptop()
	switch {
	case held && e.fs != nil && (!kept || e.fs.windows):
		now, st, err = e.readRule(p)
		unread = e.fs.unread(err)
	case !kept && own && e.deferred[p].entry != nil:
		err = errors.New("the space's version is not on this disk yet")
	}
	text, left := e.meta.LeftRules[p]
	left = left && own
	if left && err == nil && st.Kind == kindNone {
		now = []byte(text)
	}
	last := e.ruleLooks[p]
	switch {
	case !own && unread:
		return last.now, last.now, nil
	case !own:
		return now, now, nil
	case unread && !(st.Kind == kindFile && st.sameFile(last.st)):
		return nil, nil, err
	case kept && !unread:
		now, err = []byte(r.Data), nil
	}
	now, was = e.steady(p, now, st, err)
	if kept && r.More != "" {
		was = []byte(r.More)
	} else if left && st.Kind != kindNone && e.mine() == nil {
		was = []byte(text) // the new one is not in the space yet, so both count (goesAgain)
	}
	return now, was, nil
}

// readRule reads rule file p from the disk, and st is what it was right before. No file, or one that is not a
// regular file (git follows no symlink at .gitignore), says nothing; an error means that nobody can tell what
// the file says.
func (e *engine) readRule(p string) (data []byte, st localStat, err error) {
	st, err = e.lstatPath(p)
	switch {
	case baseOf(p) == baseOf(gitExcludeRel) && (err != nil || st.Kind != kindFile):
		data, err = e.gitExclude(strings.TrimSuffix(p, "/info/exclude"))
	case err == nil && st.Kind != kindFile:
	default:
		data, err = e.fs.readFile(e.localPath(p), maxRuleBytes)
	}
	return data, st, err
}

// gitExclude is the info/exclude that git reads for g, a .git that holds no such file itself: g is the
// .git file of a linked worktree or a submodule, whose repository may lie outside the space
// (gitrepository-layout(5), commondir), or a symlink is on the way, which git follows here. The error is of
// a file that cannot be read now (localFS.unread); any other counts as none.
func (e *engine) gitExclude(g string) ([]byte, error) {
	var unread error
	read := func(name ...string) []byte {
		path, err := filepath.EvalSymlinks(filepath.Join(name...))
		if err != nil {
			return nil
		}
		var data []byte
		f, _, err := openFilePath(path)
		if err == nil {
			defer f.Close()
			data, err = io.ReadAll(io.LimitReader(f, maxRuleBytes))
		}
		if e.fs.unread(err) {
			unread = err
		}
		return data
	}
	dir := filepath.Join(e.fs.root, filepath.FromSlash(e.localPath(g)))
	data, err := e.fs.readFile(e.localPath(g), maxRuleBytes)
	if e.fs.unread(err) {
		return nil, err
	}
	if d, ok := e.gitdir(g, data); ok {
		dir = d
		if common := strings.TrimSpace(string(read(dir, "commondir"))); filepath.IsAbs(common) {
			dir = common
		} else {
			dir = filepath.Join(dir, common)
		}
	}
	data = read(dir, "info", "exclude")
	return data, unread
}

// ruleLook is what the uploads read in a rule file: now since since, and was when it last stood still.
type ruleLook struct {
	was, now []byte
	unread   bool // nobody could read it yet: now is unknownRules (rulesUnknown)
	since    time.Time
	synced   []byte    // the version that this device synced last, as it was read here
	st       localStat // the file when now was read from it
}

// steady returns what counts of rule file p for uploads: data, just read, and what the file said when it last
// stood still. A program that saves it leaves it empty, cut off or gone for a moment, so new content counts
// alone only when a later look finds it unchanged (state.md §10.1). A file that nobody can read (err) counts
// as last read; without a last time, nothing new leaves its folder. st is the file right before that read.
func (e *engine) steady(p string, data []byte, st localStat, err error) (now, was []byte) {
	l, seen := e.ruleLooks[p]
	if err != nil {
		e.log.Warn("reading a rule file", "path", p, "err", err)
		if data = l.now; !seen {
			data, l.unread = []byte(unknownRules), true
		}
	} else {
		l.st, l.unread = st, false
	}
	if r := e.recs[p]; err == nil && r.remote() && !bytes.Equal(data, l.synced) && digestBytes(data).ContentID == r.ContentID {
		l.synced = data
	}
	switch {
	case !seen && len(data) == 0:
		return data, data
	case !seen || bytes.Equal(data, l.was):
		l.was, l.now = data, data
	case !bytes.Equal(data, l.now):
		l.now, l.since = data, e.clock().Now()
	}
	if !bytes.Equal(l.now, l.was) {
		wait := e.s.opts.FileSyncDebounce
		if len(bytes.TrimSpace(data)) == 0 {
			wait = contract.GitLockMaxWaitMs * time.Millisecond
		}
		if until := l.since.Add(wait); e.clock().Now().Before(until) {
			e.rescanAt = minTime(e.rescanAt, until)
		} else {
			l.was = data
		}
	}
	e.ruleLooks[p] = l
	return data, l.was
}

// takeRules has the rule files of the folders that moved go on from what they said before (steady): the first look at a new place may
// come while a program saves one. ruled is where the last look saw the folders that are not at their recorded place, and onWay what the
// rules of each one said then: folders swap their places, also through one outside of the space, and a look can come in the middle.
func (e *engine) takeRules(moved map[string]origin) {
	if maps.Equal(moved, e.ruled) {
		return
	}
	// at is the folder at p, named by its record: the one that moved there, or that of p unless it is somewhere else.
	at := func(moved map[string]origin, away map[origin]bool, p string) origin {
		if from, ok := moved[p]; ok {
			return from
		}
		if r := e.recs[p]; r != nil && !away[origin{p, r.Version}] {
			return origin{p, r.Version}
		}
		return origin{}
	}
	var away [2]map[origin]bool
	places := map[string]bool{}
	for i, m := range []map[string]origin{e.ruled, moved} {
		away[i] = map[origin]bool{}
		for p, from := range m {
			away[i][from], places[p], places[from.path] = true, true, true
		}
	}
	before := maps.Clone(e.ruleLooks)
	for p := range places {
		was := at(e.ruled, away[0], p)
		if places[p] = was != at(moved, away[1], p); !places[p] || was.path == "" {
			continue
		}
		looks := map[string]ruleLook{}
		for q, l := range before {
			if isUnder(q, p) {
				looks[q[len(p):]] = l
			}
		}
		e.onWay[was] = looks
	}
	for _, p := range slices.Sorted(maps.Keys(places)) { // a folder ahead of one that moved into it
		if places[p] {
			for rel, l := range e.onWay[at(moved, away[1], p)] {
				l.now, l.st, l.unread, l.since = before[p+rel].now, before[p+rel].st, before[p+rel].unread, e.clock().Now()
				e.ruleLooks[p+rel] = l
			}
		}
	}
	if e.ruled = moved; len(moved) == 0 {
		clear(e.onWay)
	}
	e.upRules.reset()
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
		return e.ownCopy(p)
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
	if dir, err := e.diskPath(parentOf(p)); err == nil {
		p = joinPath(dir, baseOf(p))
	}
	return e.ownCopy(p)
}

// ownCopy is the laptop's own copy of rule file p while another principal's version waits for the review.
// That version is on the disk or on its way there (ownRule.Next); any other content there is what the
// owner wrote since, and is the own copy now. So is what a program still writes into the file that became a
// conflict copy (ownRule.Copy), as long as it is that file and no other device changed it.
func (e *engine) ownCopy(p string) (ownRule, bool) {
	r, ok := e.meta.OwnRules[p]
	if !ok || e.fs == nil {
		return r, ok
	}
	data, err := e.fs.readFile(e.localPath(p), maxRuleBytes)
	switch {
	case err == nil && len(data) > 0 && !e.othersRule(p, r, data):
		r.Absent, r.Data, r.Copy = false, string(data), ""
	case r.Copy != "":
		if st, _ := e.lstatPath(r.Copy); st.Ino != r.Ino || e.copyIsOver(r) {
			break
		}
		data, err = e.fs.readFile(e.localPath(r.Copy), maxRuleBytes)
		if err == nil && len(data) > 0 && string(data) != r.Data {
			r.Absent, r.Data = false, string(data)
			e.setOwnRule(p, r) // the owner may delete that copy
		}
	}
	return r, true
}

// othersRule reports whether data, what rule file p says now, is another principal's version.
func (e *engine) othersRule(p string, r ownRule, data []byte) bool {
	id, held := digestBytes(data).ContentID, e.meta.Reviews[p].Entry
	return id == r.Next || id == r.Here || held != nil && id == held.ContentID
}

// copyIsOver reports whether the save that the conflict copy of r was caught in is over: a version of it with text is in the space,
// or a rule that leaves it out has kept it here for gitLockMaxWaitMs. It is a file like any other by then, and what the owner makes
// of it is no rule.
func (e *engine) copyIsOver(r ownRule) bool {
	cp := e.recs[r.Copy]
	return cp.remote() && (cp.Size > 0 || cp.Writer != e.deviceID()) ||
		e.clock().Now().Sub(time.UnixMilli(r.At)) >= contract.GitLockMaxWaitMs*time.Millisecond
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

// lstatPath stats a space path locally (kindNone when missing or unreachable), as a record keeps it.
func (e *engine) lstatPath(p string) (localStat, error) {
	st, err := e.fs.lstat(e.localPath(p))
	var nd *notDirError
	if errors.As(err, &nd) || errors.Is(err, syscall.ENOTDIR) {
		return localStat{}, nil
	}
	st.Mounted = underAny(p, e.mounts)
	return st, err
}
