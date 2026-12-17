package sync

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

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
		e.clearWarn(contract.WarnUnsafePath, "")
		fs.owner = e.s.deps.Owner
		id, err := fs.identity()
		if err != nil {
			fs.Close()
			e.rootIssue = "missing"
			return errRootMissing
		}
		if e.meta.Tree != nil && *e.meta.Tree != id {
			e.log.Warn("space root replaced; materializing it again", "root", e.root)
			e.resetTree()
		}
		e.fs = fs
		e.foldFS = detectFold(fs.root)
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
	return nil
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

// resetTree forgets every per-path record of the space.
func (e *engine) resetTree() {
	if err := e.s.store.resetRecords(e.ns); err != nil {
		e.log.Error("resetting records", "err", err)
	}
	e.recs = map[string]*record{}
	clear(e.dirtyRecs)
	e.deferred = map[string]applyItem{}
	e.meta.Materialized, e.meta.Tree, e.meta.HadFiles = false, nil, false
	e.meta.Reviews, e.meta.ConflictOf, e.meta.OwnRules = nil, nil, nil
	e.metaDirty = true
}

// skipWatch leaves built-in excluded directories (node_modules, …) out of inotify watches.
func skipWatch(rel string) bool { return lastMatch(builtinPatterns, rel, true) > 0 }

// detectFold reports whether the filesystem of root folds case: the root reached with its last
// component's case swapped is the same directory.
func detectFold(root string) bool {
	base := filepath.Base(root)
	swapped := strings.Map(func(r rune) rune {
		if unicode.IsUpper(r) {
			return unicode.ToLower(r)
		}
		return unicode.ToUpper(r)
	}, base)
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
	e.rules.folded = e.foldRules
	e.upRules.reset()
	e.downRules.reset()
}

// foldRules reports that the path rules (never synced, protected, settings files) match this
// space's paths case-insensitively: the space is caseInsensitive, or the local filesystem folds
// case so ".Claude/settings.json" is ".claude/settings.json" on disk (state.md §10.3–§10.4).
func (e *engine) foldRules() bool { return e.foldFS || e.s.id.caseInsensitive(e.ns) }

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
	parent := &frame{}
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
// files are not read.
func (v *ruleView) childFrame(parent *frame, dir string, names map[string]bool) *frame {
	read := func(name string) []byte {
		first := name
		if i := strings.IndexByte(name, '/'); i >= 0 {
			first = name[:i]
		}
		if names != nil && !names[first] {
			if _, own := v.e.meta.OwnRules[joinPath(dir, name)]; !own || !v.own {
				return nil
			}
		}
		return v.e.ruleData(joinPath(dir, name), v.own)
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

// ruleData reads a rule file: a laptop's own copy for uploads when one is kept, else the disk.
func (e *engine) ruleData(p string, own bool) []byte {
	if own && e.laptop() {
		if r, ok := e.meta.OwnRules[p]; ok {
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
