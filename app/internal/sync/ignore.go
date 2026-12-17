package sync

import (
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
var gitInternalPatterns = mustPatterns("*.lock", "/gc.pid", "/objects/pack/tmp_*", "/objects/incoming-*",
	"/objects/*/tmp_obj_*", "/fsmonitor--daemon/", "/fsmonitor--daemon.ipc", "/hooks/", "/lunafold-conflicts/")

// isRuleFile reports whether p is a rule file whose content changes the rules.
func isRuleFile(p string) bool {
	b := baseOf(p)
	return b == gitignoreName || b == lunafoldignoreName || strings.HasSuffix("/"+p, "/"+gitExcludeRel)
}

// forceIncluded: CLAUDE.md, CLAUDE.local.md, .claude/** and .mcp.json, at any depth (state.md §10.1
// step 3; .claude itself counts so its subtree can be reached).
func forceIncluded(p string) bool {
	switch baseOf(p) {
	case "CLAUDE.md", "CLAUDE.local.md", ".mcp.json":
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".claude" {
			return true
		}
	}
	return false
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
}

func (f *frame) child(gitignore, lunafoldignore, exclude []byte, dir string) *frame {
	if gitignore == nil && lunafoldignore == nil && exclude == nil {
		return f
	}
	n := &frame{}
	if exclude != nil {
		n.git = append(n.git, parsePatterns(exclude, dir)...)
	}
	n.git = append(n.git, f.git...)
	if gitignore != nil {
		n.git = append(n.git, parsePatterns(gitignore, dir)...)
	}
	n.lunafold = append(append([]pattern(nil), f.lunafold...), parsePatterns(lunafoldignore, dir)...)
	return n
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
	// folded reports that the never-synced list matches case-insensitively: the space is
	// caseInsensitive or the local filesystem folds case (".ENV" is ".env" there). nil = as spelled.
	folded func() bool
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

// overridden reports whether p or one of its ancestors matches a neverSyncOverrides pattern.
func (r *rules) overridden(p string) bool {
	if len(r.overrides) == 0 {
		return false
	}
	for q := p; ; q = parentOf(q) {
		isDir := q != p
		for _, o := range r.overrides {
			if !o.negate && o.match(q, isDir) {
				return true
			}
		}
		if parentOf(q) == "" {
			return false
		}
	}
}

// decide applies steps 1–5 of state.md §10.1 to p, whose parent directory has frame f and is not
// itself excluded (callers prune excluded directories, the git rule).
func (r *rules) decide(f *frame, p string, isDir bool) decision {
	d := decision{}
	builtin := lastMatch(builtinPatterns, p, isDir) > 0
	if builtin {
		d = decision{excluded: true, reason: "builtin"}
	}
	gitDir, inner, inGit := gitDirOf(p)
	if !inGit || p == gitDir {
		if !builtin && lastMatch(f.git, p, isDir) > 0 {
			d = decision{excluded: true, reason: "gitignore"}
			if forceIncluded(p) {
				d = decision{}
			}
		}
	}
	switch lastMatch(f.lunafold, p, isDir) {
	case 1:
		d = decision{excluded: true, reason: "lunafoldignore"}
	case -1:
		d = decision{}
	}
	if inGit && inner != "" && lastMatch(gitInternalPatterns, inner, isDir) > 0 {
		return decision{excluded: true, reason: "git_internal"}
	}
	if contract.IsNeverSyncedIn(p, r.folded != nil && r.folded()) {
		if r.laptop && r.overridden(p) {
			d.override = true
		} else {
			return decision{excluded: true, reason: "never_synced", earlier: d.excluded}
		}
	}
	return d
}

// overrideEntry reports whether a laptop syncs a never-synced path anyway because its entry
// carries neverSyncOverride (another laptop's override): such entries are materialized and updated
// on laptops only, and only when nothing but the never-synced list excludes them (state.md §10.3).
func (r *rules) overrideEntry(d decision, nso bool) bool {
	return nso && r.laptop && d.excluded && d.reason == "never_synced" && !d.earlier
}
