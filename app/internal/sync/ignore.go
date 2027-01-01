package sync

import (
	"regexp"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Rule file names (state.md §10.1).
const (
	gitignoreName      = ".gitignore"
	lunafoldignoreName = ".lunafoldignore"
	gitExcludeRel      = ".git/info/exclude"
)

// builtinPatterns are the defaults of state.md §10.2, matched at any depth.
var builtinPatterns = mustPatterns(".DS_Store", "._*", ".Spotlight-V100/", ".Trashes/", ".fseventsd/",
	".TemporaryItems/", "Thumbs.db", "desktop.ini", "node_modules/", ".venv/", "venv/", "__pycache__/", "*.pyc",
	".pytest_cache/", ".mypy_cache/", ".ruff_cache/", ".tox/", ".gradle/", "**/.next/cache/", ".turbo/",
	".parcel-cache/", "*.swp", "*.swo", "*~", ".#*", "#*#", "~$*", ".~lock.*#", tmpPrefix+"*")

// gitInternalPatterns are never synced inside a .git directory (state.md §12.1); relative to it.
var gitInternalPatterns = append(mustPatterns("*.lock", "/gc.pid", "/fsmonitor--daemon/", "/fsmonitor--daemon.ipc", "/hooks/",
	// Files that git and other tools make there for a moment (D-1078).
	"/lunafold-conflicts/", "/worktrees/*/index.t3-refresh", "/t3-checkpoint-index*", "/.paseo-watcher-canary-*"), gitObjectPatterns...)

// gitObjectPatterns are those among the objects of a repository, a submodule's too: what git makes there for a moment, and its list of
// its packs. Not objects/pack/.tmp-*: git can leave a pack under that name for good, and then it has the only copy of what is in it.
var gitObjectPatterns = mustPatterns("/objects/pack/tmp_*", "/objects/incoming-*", "/objects/*/tmp_obj_*", "/objects/tmp_objdir-*",
	"/objects/pack/multi-pack-index*")

// isRuleFile reports whether p is a rule file whose content changes the rules.
func isRuleFile(p string) bool {
	b := baseOf(p)
	return b == gitignoreName || b == lunafoldignoreName || strings.HasSuffix("/"+p, "/"+gitExcludeRel)
}

// gitLeavesOut reports whether git's patterns leave out p. A folder that they leave out stays open when some of its files
// are force-included, such as .codex (forced), so the patterns are asked about it again for what lies in it.
func gitLeavesOut(ps []pattern, p string, isDir bool) bool {
	dir := parentOf(p)
	return lastMatch(ps, p, isDir) > 0 || contract.HoldsForceIncluded(dir) && lastMatch(ps, dir, true) > 0
}

// forced reports whether p syncs although git ignores it: an agent's own file, or a folder on the way to one (state.md
// §10.1 step 3). key: p is an ignoreKey.
func forced(p string, isDir, key bool) bool {
	return contract.IsForceIncluded(p, key) || isDir && contract.HoldsForceIncluded(p)
}

// gitDirOf returns the path of the .git directory p is in (or is), and p relative to it.
func gitDirOf(p string) (gitDir, inner string, ok bool) {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if s == ".git" {
			return strings.Join(segs[:i+1], "/"), strings.Join(segs[i+1:], "/"), true
		}
	}
	return "", "", false
}

// frame holds the rule patterns that apply inside one directory: its ancestors' and its own.
type frame struct {
	git      []pattern // .git/info/exclude files (lowest) then .gitignore files, shallow to deep
	lunafold []pattern
	// fold is the local disk's fold when it folds names (FoldAPFS, FoldWide; else FoldNone). gitKey
	// and lunafoldKey then hold the same patterns compiled from their ignoreKey, matched against a
	// path's ignoreKey as well (state.md §10.1). gitDiff and lunafoldDiff hold both forms of the lines
	// that are not their own key (all lines of a folder that is not): every other line is the same
	// pattern in both lists, so for a path that is its own key only these can change the answer.
	fold                  contract.RuleFold
	gitKey, lunafoldKey   []pattern
	gitDiff, lunafoldDiff []pattern
	// was is the frame as the rule files made it when they last stood still, while one of them changes
	// (ruleView.decideIn); else nil.
	was *frame
	// down: the rules are for what comes down (ruleView.down).
	down bool
}

func (f *frame) child(gitignore, lunafoldignore, exclude []byte, dir string) *frame {
	if gitignore == nil && lunafoldignore == nil && exclude == nil {
		return f
	}
	n := &frame{fold: f.fold, down: f.down}
	keyed := func(data []byte) (ps, diff []pattern) {
		if n.fold == contract.FoldNone || data == nil {
			return nil, nil
		}
		return parseKeyed(data, dir, n.fold)
	}
	if exclude != nil {
		n.git = append(n.git, parsePatterns(exclude, dir)...)
		ps, diff := keyed(exclude)
		n.gitKey, n.gitDiff = append(n.gitKey, ps...), append(n.gitDiff, diff...)
	}
	n.git = append(n.git, f.git...)
	n.gitKey = append(n.gitKey, f.gitKey...)
	n.gitDiff = append(n.gitDiff, f.gitDiff...)
	if gitignore != nil {
		n.git = append(n.git, parsePatterns(gitignore, dir)...)
		ps, diff := keyed(gitignore)
		n.gitKey, n.gitDiff = append(n.gitKey, ps...), append(n.gitDiff, diff...)
	}
	ps, diff := keyed(lunafoldignore)
	n.lunafold = append(append([]pattern(nil), f.lunafold...), parsePatterns(lunafoldignore, dir)...)
	n.lunafoldKey = append(append([]pattern(nil), f.lunafoldKey...), ps...)
	n.lunafoldDiff = append(append([]pattern(nil), f.lunafoldDiff...), diff...)
	return n
}

// keyed returns p's ignoreKey, and whether matching it against the keyed git and lunafold patterns
// can decide otherwise than the spelled patterns did: always when p is not its own key, else only
// when a line that is not its own key matches p.
func (f *frame) keyed(p string, isDir bool) (k string, git, lunafold bool) {
	if len(f.gitKey) == 0 && len(f.lunafoldKey) == 0 {
		return "", false, false
	}
	if k = ignoreKey(p, f.fold); k != p {
		return k, true, true
	}
	return k, lastMatch(f.gitDiff, p, isDir) != 0, lastMatch(f.lunafoldDiff, p, isDir) != 0
}

// ignoreKey is the spelling under which a disk of fold f compares ignore patterns and paths, segment
// by segment: fold(segment), or the segment's disk key (in NFC) when it holds a code point the disk
// opens as ASCII, ignores or ends a name at. So "Secrets" and "ſecrets" (long s) are "secrets" on
// APFS, as git's core.ignorecase compares them, and "ſecrets" is the folder "secrets/" names there.
func ignoreKey(p string, f contract.RuleFold) string {
	if !contract.NeedsDiskKey(p, f) {
		return fold(p)
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if contract.NeedsDiskKey(s, f) {
			segs[i] = nfc(contract.DiskKey(s, f))
		} else {
			segs[i] = fold(s)
		}
	}
	return strings.Join(segs, "/")
}

// Decision is the result of the ignore rules for one path.
type decision struct {
	excluded bool
	// override: a never-synced path this laptop uploads anyway (neverSyncOverride: true).
	override bool
	reason   string
	// earlier: for reason never_synced, whether steps 1–4 exclude the path as well.
	earlier bool
}

// rules evaluates the layered rules of state.md §10.1 for paths whose parent's frame is known.
type rules struct {
	overrides []pattern
	// laptop is true on laptops: never-synced overrides apply only there.
	laptop bool
	// fold is how the never-synced list compares paths (engine.ruleFold: ".ENV" is ".env" in a
	// caseInsensitive space, and "credentialſ.json" is "credentials.json" on APFS). nil = as spelled.
	fold func() contract.RuleFold
	// kept is the rule that comes before all others, and that no line and no owner's permission takes back: the folder is kept
	// on one computer (engine.keptOut). nil: none is.
	kept func(p string, isDir, down bool) bool
}

func newRules(overrides []string, laptop bool) *rules {
	r := &rules{laptop: laptop}
	if laptop {
		for _, o := range overrides {
			if p, ok := compilePattern(o, ""); ok {
				r.overrides = append(r.overrides, p)
			}
		}
	}
	return r
}

// conflictEnding is what conflictName adds to a name.
var conflictEnding = regexp.MustCompile(` \(conflict from [^()]*\)`)

// overridden reports whether a neverSyncOverrides pattern matches p or one of its ancestors, or the
// file that p is a conflict copy of: else the losing version of an allowed file would stay on one
// laptop. No other copy is allowed with it (state.md §10.3, D-561).
func (r *rules) overridden(p string) bool {
	if len(r.overrides) == 0 {
		return false
	}
	for q := p; q != ""; q = parentOf(q) {
		for _, o := range r.overrides {
			if !o.negate && o.match(q, q != p) {
				return true
			}
		}
	}
	orig := joinPath(parentOf(p), conflictEnding.ReplaceAllString(baseOf(p), ""))
	return orig != p && r.overridden(orig)
}

// listed reports whether p, or a folder above it, is on the never-synced list.
func (r *rules) listed(p string) bool {
	fold := contract.FoldNone
	if r.fold != nil {
		fold = r.fold()
	}
	return contract.IsNeverSyncedFold(p, fold)
}

// keptHome reports whether the list keeps p on this device: neither this laptop's own permission nor
// the entry's flag (nso) lets it sync. When it synced before its name was on the list, it is this
// device's own file now: no delete of it goes up or comes down (state.md §10.3, D-562).
func (r *rules) keptHome(p string, nso bool) bool {
	return r.listed(p) && !(r.laptop && (nso || r.overridden(p)))
}

// decide applies steps 1–5 of state.md §10.1 to p, whose parent directory has frame f and is not
// itself excluded (callers prune excluded directories, the git rule). What does not keep p here is
// asked about the file that p is a copy of as well (state.md §10.3).
func (r *rules) decide(f *frame, p string, isDir bool) decision {
	if r.kept != nil && r.kept(p, isDir, f.down) {
		return decision{excluded: true, reason: reasonKept}
	}
	d, o := r.decideName(f, p, isDir), p
	for _, mark := range []*regexp.Regexp{copyMark, backupMark} {
		where := o
		if !strings.Contains(o, " ") { // then no folder above has a mark, and a short text is searched faster
			where = baseOf(o)
		}
		if d.excluded || d.override || !mark.MatchString(where) {
			continue
		}
		o = mark.ReplaceAllString(o, "$1")
		if c := r.decideName(f, o, isDir); c.override || c.excluded && (mark == copyMark || c.reason == "never_synced") {
			d = c
		}
	}
	return d
}

func (r *rules) decideName(f *frame, p string, isDir bool) decision {
	d := decision{}
	gitDir, inner, inGit := gitDirOf(p)
	ref := inGit && strings.Contains("/"+inner+"/", "/refs/")
	builtin := lastMatch(builtinPatterns, p, isDir) > 0 && !(inner != "" && (ref || isDir) && namesRef(baseOf(p)))
	if builtin {
		d = decision{excluded: true, reason: "builtin"}
	}
	// On a disk that folds names a pattern also excludes the names the disk folds onto it (a
	// folder "Secrets" or "ſecrets" is the "secrets/" a .gitignore names). Only the spelled
	// patterns re-include.
	k, gitKeyed, lunafoldKeyed := f.keyed(p, isDir)
	own, ownKey := f.lunafold, f.lunafoldKey
	if inner != "" {
		own, ownKey = aboutGit(own, gitDir), aboutGit(ownKey, ignoreKey(gitDir, f.fold))
	}
	if (!inGit || p == gitDir) && !builtin {
		spelled := gitLeavesOut(f.git, p, isDir)
		if spelled || (gitKeyed || contract.HoldsForceIncluded(parentOf(k))) && gitLeavesOut(f.gitKey, k, isDir) {
			d = decision{excluded: true, reason: "gitignore"}
			if forced(p, isDir, false) || !spelled && forced(k, isDir, true) {
				d = decision{}
			}
		}
	}
	switch m := lastMatch(own, p, isDir); {
	case m == 1, lunafoldKeyed && lastMatch(ownKey, k, isDir) == 1:
		d = decision{excluded: true, reason: reasonOwnLine}
	case m == -1:
		d = decision{}
	}
	// A temp file is never synced, whatever a rule file says: it may hold what the file it becomes may not send.
	if !isDir && strings.HasPrefix(baseOf(p), tmpPrefix) {
		return decision{excluded: true, reason: "builtin"}
	}
	if inGit && inner != "" && lastMatch(gitInternalPatterns, inner, isDir) > 0 && !(isDir && inSubmodule(inner)) { // git's locks there are files, and a submodule can have such a name
		return decision{excluded: true, reason: "git_internal"}
	}
	if i := strings.LastIndex(inner, "/objects/"); inSubmodule(inner) && !ref && (i >= 0 && lastMatch(gitObjectPatterns, inner[i+1:], isDir) > 0 || !isDir && baseOf(p) == "gc.pid") {
		return decision{excluded: true, reason: "git_internal"}
	}
	if r.listed(p) {
		if r.laptop && r.overridden(p) {
			d.override = true
		} else {
			return decision{excluded: true, reason: "never_synced", earlier: d.excluded}
		}
	}
	return d
}

// namesRef reports whether name, of a ref or of a folder in a .git, is one that somebody gave a branch, a submodule or a worktree. What a
// system or an editor leaves there (.DS_Store, desktop.ini, main~) is none.
func namesRef(name string) bool {
	return !strings.HasPrefix(name, ".") && !strings.Contains(name, "~") && !disposable(name)
}

// reasonOwnLine is the reason of what a line in .lunafoldignore leaves out.
const reasonOwnLine = "lunafoldignore"

// leavesObject reports whether d is such a line about the file p, an object of git.
func leavesObject(d decision, p string, k fileKind) bool {
	if d.reason != reasonOwnLine || k != kindFile {
		return false
	}
	repo, _ := objectsOf(p)
	return repo != ""
}

// aboutGit are the lines of ps that count inside gitDir: those that name a .git, and those that match gitDir itself, such as "*". Any other
// line is about files, and git has names of its own there: "build/" and the branch build/windows, "logs/" and .git/logs (state.md §10.1,
// D-1209).
func aboutGit(ps []pattern, gitDir string) (out []pattern) {
	for _, q := range ps {
		if strings.Contains(q.re.String(), `\.git`) || q.match(gitDir, true) {
			out = append(out, q)
		}
	}
	return out
}

// overrideEntry reports whether a laptop syncs a never-synced path anyway because its entry
// carries neverSyncOverride (another laptop's override): such entries are materialized and updated
// on laptops only, and only when nothing but the never-synced list excludes them (state.md §10.3).
func (r *rules) overrideEntry(d decision, nso bool) bool {
	return nso && r.laptop && d.excluded && d.reason == "never_synced" && !d.earlier
}
