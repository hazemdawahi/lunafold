// Package setup carries the owner's own Codex setup to a server: which files go (List, Place), what is taken out of them
// first (Sanitize), and how a server joins them with what stands there (Merge). Its rules are D-751 and D-752. Nothing
// calls it yet.
package setup

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	configLP = "config/config.toml"
	rulesLP  = "config/rules/default.rules" // the file that Codex writes "yes, and don't ask again" into
)

// files are the single files of CODEX_HOME that go, trees the folders. Nothing else is ever listed: not the login, no
// session, no database, no log, and no name that a later Codex adds.
var (
	files = []string{"AGENTS.md", "AGENTS.override.md", "config.toml"}
	trees = []string{"prompts", "rules", "skills"}
)

// cacheDirs are the folders of the rule cache_dir (state.md §13.5).
var cacheDirs = []string{"node_modules", ".venv", "venv", "__pycache__"}

// split takes a logical path apart: a single file has no tree. It is false for a path that this package does not place,
// also for the skills that Codex brings itself (.system), and for all but <name>.rules right in rules/: Codex reads
// nothing else there, and an editor leaves copies of a rules file beside it.
func split(logicalPath string) (tree, rest string, ok bool) {
	rest, ok = strings.CutPrefix(logicalPath, "config/")
	if ok && slices.Contains(files, rest) {
		return "", rest, true
	}
	tree, rest, _ = strings.Cut(rest, "/")
	top, _, _ := strings.Cut(rest, "/")
	switch ok = ok && slices.Contains(trees, tree) && rest != "." && fs.ValidPath(rest); tree {
	case "skills":
		ok = ok && !strings.EqualFold(top, ".system")
	case "rules":
		ok = ok && rest == top && rest != ".rules" && strings.HasSuffix(rest, ".rules")
	}
	return tree, rest, ok
}

// folders are where a tree is on this device. Skills have two, the one for a new skill first. Codex reads both, and takes
// neither of two skills with one name: so both are one tree, and a skill has the place where it is already.
func folders(home, codexHome, tree string) []string {
	dirs := []string{filepath.Join(codexHome, tree)}
	if tree == "skills" {
		dirs = []string{filepath.Join(home, ".agents", "skills"), dirs[0]}
	}
	var out []string
	var first fs.FileInfo
	for _, dir := range dirs {
		dir = folder(home, codexHome, dir)
		info, err := os.Stat(dir)
		if dir == "" || err == nil && first != nil && os.SameFile(first, info) {
			continue // it has no place here, or is the first one under another name
		}
		out, first = append(out, dir), info
	}
	return out
}

// folder is dir, or "" when nothing may be read or written there. One that is a link itself, as ~/.agents/skills to
// ~/.claude/skills often is, is the one that the link names, but only inside the home folder: on a server the agent can
// make such a link, and the runner may write where the agent may not. It never leads to a place for logins, nor to
// Codex's own files.
func folder(home, codexHome, dir string) string {
	if info, err := os.Lstat(dir); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return dir
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	top, err := filepath.EvalSymlinks(home)
	if err != nil || !below(top, real) {
		return ""
	}
	rel, _ := filepath.Rel(top, real)
	if info, err := os.Stat(real); err != nil || !info.IsDir() || contract.IsNeverSyncedHere(filepath.ToSlash(rel)+"/x") {
		return ""
	}
	if own, err := filepath.EvalSymlinks(codexHome); err == nil &&
		(real == own || below(real, own) || below(own, real) && real != filepath.Join(own, "skills")) {
		return ""
	}
	return real
}

// below reports whether p is inside dir, by their names.
func below(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// List is the owner's Codex setup on this device, by logical path, with the two files that are generated. A path that
// the filters of state.md §13.5 skip by its name is listed once with the reason; size and Mach-O are the caller's to check.
// A link in a tree, and a single file that is one, is listed as the link. What cannot be read is left out: the caller
// looks itself before it takes a file as gone.
func List(home, codexHome string) ([]contract.StateFile, error) {
	if !filepath.IsAbs(home) || !filepath.IsAbs(codexHome) {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "the home folder and CODEX_HOME must be absolute paths")
	}
	var out []contract.StateFile
	add := func(lp, dp string, skip contract.SkipReason) {
		out = append(out, contract.StateFile{LogicalPath: lp, DevicePath: dp, Class: contract.ClassConfig,
			Tokenize: Joins(lp), Set: contract.StateSetResume, Skip: skip})
	}
	for _, name := range files {
		p := filepath.Join(codexHome, name)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			add("config/"+name, p, "")
		}
	}
	add("config/redactions.json", "", "")
	add("config/skipped.json", "", "")
	for _, tree := range trees {
		taken := map[string]bool{}
		for _, dir := range folders(home, codexHome, tree) {
			walk(dir, "config/"+tree+"/", taken, add)
			all, _ := os.ReadDir(dir)
			for _, entry := range all {
				taken[entry.Name()] = true
			}
		}
	}
	slices.SortFunc(out, func(a, b contract.StateFile) int { return strings.Compare(a.LogicalPath, b.LogicalPath) })
	return out, nil
}

// walk lists the files and links below dir, each under the logical path prefix, without what stands right in dir and is
// taken. It follows no link, so a loop ends it nowhere, and Codex reads no rules file that is one.
func walk(dir, prefix string, taken map[string]bool, add func(lp, dp string, skip contract.SkipReason)) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return nil // a folder that cannot be read: the walk goes on after it
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		lp, next := prefix+filepath.ToSlash(rel), error(nil)
		if d.IsDir() {
			next = fs.SkipDir
		}
		_, _, ok := split(lp)
		switch {
		case !ok, taken[rel]:
			return next
		case d.Name() == ".git":
			add(lp, "", contract.SkipGitDir)
			return next
		case d.IsDir() && slices.Contains(cacheDirs, d.Name()):
			add(lp, "", contract.SkipCacheDir)
			return next
		case !d.Type().IsRegular() && (d.Type()&fs.ModeSymlink == 0 || prefix == "config/rules/"), d.Name() == "auth.json",
			contract.IsNeverSyncedHere(filepath.ToSlash(rel)):
			return nil
		}
		add(lp, p, "")
		return nil
	})
}

// Place is where a logical path of List is on this device. The generated files have no place.
func Place(home, codexHome, logicalPath string) (string, bool) {
	tree, rest, ok := split(logicalPath)
	if !ok {
		return "", false
	}
	if tree == "" {
		return filepath.Join(codexHome, rest), true
	}
	dirs := folders(home, codexHome, tree)
	if len(dirs) == 0 {
		return "", false
	}
	top, _, _ := strings.Cut(rest, "/")
	at := max(0, slices.IndexFunc(dirs, func(dir string) bool {
		_, err := os.Lstat(filepath.Join(dir, top))
		return err == nil
	}))
	return filepath.Join(dirs[at], filepath.FromSlash(rest)), true
}

// Roots are the folders below which every path of List and Place lies.
func Roots(home, codexHome string) []string {
	out := []string{codexHome}
	for _, tree := range trees {
		for _, dir := range folders(home, codexHome, tree) {
			if !below(codexHome, dir) && !slices.Contains(out, dir) {
				out = append(out, dir)
			}
		}
	}
	return out
}
