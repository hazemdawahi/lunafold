package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/trust"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Logical layout of the agt_claude namespace (state.md §13.2).

// sessionDirParts are the synced subdirectories of <cfg>/projects/<enc>/<sid>/ with their upload set.
var sessionDirParts = map[string]string{"tool-results": contract.StateSetResume, "mcp-tasks": contract.StateSetResume,
	"subagents": contract.StateSetLazy, "workflows": contract.StateSetLazy}

// configDirs are the config-class directories under <cfg>.
var configDirs = []string{"rules", "skills", "commands", "agents", "output-styles", "workflows", "hooks"}

var configPluginFiles = []string{"installed_plugins.json", "known_marketplaces.json"}
var configPluginDirs = []string{"cache", "marketplaces"}

// excludedDirs are skipped inside config directories (reason cache_dir, state.md §13.5); a .git
// folder, file or symlink there is skipped too (git_dir).
var excludedDirs = map[string]bool{"node_modules": true, ".venv": true, "venv": true, "__pycache__": true}

// cwdWalkMaxEntries bounds the never-synced scan of a session's cwd.
const cwdWalkMaxEntries = 200000

// StateMap maps a session's files to logical paths (state.md §13.2). File-history backups of
// never-synced files are listed with class local.
func (a *Adapter) StateMap(ctx context.Context, sessionID string) ([]contract.StateFile, error) {
	files, err := a.Locate(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	m, err := a.scanTranscript(files.Transcript)
	if err != nil {
		return nil, contract.Errorf(contract.CodeNotFound, "transcript of %s: %v", sessionID, err)
	}
	prefix := "sessions/" + sessionID + "/"
	out := []contract.StateFile{{LogicalPath: prefix + "transcript.jsonl", DevicePath: files.Transcript,
		Class: contract.ClassSession, Tokenize: true, Set: contract.StateSetResume}}
	walkFiles(files.SessionDir, nil, func(rel, p string) {
		top, _, _ := strings.Cut(rel, "/")
		set, ok := sessionDirParts[top]
		if !ok {
			return
		}
		tok := (top == "subagents" && (strings.HasSuffix(rel, ".jsonl") || strings.HasSuffix(rel, ".meta.json"))) ||
			(top == "workflows" && strings.HasSuffix(rel, ".json"))
		out = append(out, contract.StateFile{LogicalPath: prefix + "dir/" + rel, DevicePath: p,
			Class: contract.ClassSession, Tokenize: tok, Set: set})
	})
	never := a.neverSyncedBackups(ctx, m)
	walkFiles(files.FileHistoryDir, nil, func(rel, p string) {
		class := contract.ClassSession
		if hash, _, ok := strings.Cut(path.Base(rel), "@v"); ok && never[hash] {
			class = contract.ClassLocal
		}
		out = append(out, contract.StateFile{LogicalPath: prefix + "file-history/" + rel, DevicePath: p,
			Class: class, Set: contract.StateSetResume})
	})
	walkFiles(files.UploadsDir, nil, func(rel, p string) {
		out = append(out, contract.StateFile{LogicalPath: prefix + "uploads/" + rel, DevicePath: p,
			Class: contract.ClassSession, Set: contract.StateSetLazy})
	})
	if files.ScratchpadDir != "" && dirSize(files.ScratchpadDir) <= contract.SessionLazyWarnBytes {
		walkFiles(files.ScratchpadDir, nil, func(rel, p string) {
			out = append(out, contract.StateFile{LogicalPath: prefix + "scratchpad/" + rel, DevicePath: p,
				Class: contract.ClassSession, Set: contract.StateSetLazy})
		})
	}
	return out, nil
}

// neverSyncedBackups is the set of backup-name hashes that stay local: never-synced paths named by
// file-history records plus never-synced files found under the session's cwd (cached for
// FullRescanIntervalS).
func (a *Adapter) neverSyncedBackups(ctx context.Context, m *transcriptMeta) map[string]bool {
	out := clone(m.neverSynced)
	if m.cwd == "" {
		return out
	}
	now := a.opts.Clock.Now()
	a.mu.Lock()
	c, ok := a.cwdScan[m.cwd]
	a.mu.Unlock()
	if !ok || now.Sub(c.at) > contract.FullRescanIntervalS*time.Second {
		c = cwdScan{at: now, hashes: scanNeverSynced(ctx, m.cwd)}
		a.mu.Lock()
		a.cwdScan[m.cwd] = c
		a.mu.Unlock()
	}
	for h := range c.hashes {
		out[h] = true
	}
	return out
}

type cwdScan struct {
	at     time.Time
	hashes map[string]bool
}

func scanNeverSynced(ctx context.Context, cwd string) map[string]bool {
	out := map[string]bool{}
	n := 0
	_ = filepath.WalkDir(cwd, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if n++; n > cwdWalkMaxEntries || ctx.Err() != nil {
			return fs.SkipAll
		}
		rel, rerr := filepath.Rel(cwd, p)
		if rerr != nil || rel == "." {
			return nil
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") {
			return fs.SkipDir
		}
		if !d.IsDir() && contract.IsNeverSyncedHere(filepath.ToSlash(rel)) {
			out[BackupHash(p)] = true
		}
		return nil
	})
	return out
}

// walkFiles calls fn for each regular file and symlink under root (symlinks are not followed),
// with rel the slash path below root; dirs named in skip are not entered.
func walkFiles(root string, skip map[string]bool, fn func(rel, p string)) {
	walkTree(root, skip, fn, nil)
}

// walkTree is walkFiles for a tree of the config class when skipped is set: it calls skipped once
// for each folder it does not enter (a name in skip: cache_dir; .git: git_dir) and for a file or
// symlink named .git, with rel the slash path below root (state.md §13.5).
func walkTree(root string, skip map[string]bool, fn func(rel, p string), skipped func(rel string, reason contract.SkipReason)) {
	if root == "" {
		return
	}
	report := func(p string, reason contract.SkipReason) {
		if rel, err := filepath.Rel(root, p); err == nil {
			skipped(filepath.ToSlash(rel), reason)
		}
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && p != root {
				return fs.SkipDir
			}
			return nil
		}
		if p == root {
			return nil
		}
		if skipped != nil && d.Name() == ".git" {
			report(p, contract.SkipGitDir)
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if skip[d.Name()] {
				if skipped != nil {
					report(p, contract.SkipCacheDir)
				}
				return fs.SkipDir
			}
			return nil
		}
		if skipped != nil && agentstate.SystemJunk(d.Name()) || lfsync.IsTemp(d.Name()) {
			return nil // the Finder writes its .DS_Store anew at every look, on each Mac another one
		}
		if d.Type().IsRegular() || d.Type()&fs.ModeSymlink != 0 {
			rel, err := filepath.Rel(root, p)
			// the never-synced list keeps matching files out of every namespace (README §7, SEC-2)
			if err == nil && !contract.IsNeverSyncedHere(filepath.ToSlash(rel)) {
				fn(filepath.ToSlash(rel), p)
			}
		}
		return nil
	})
}

// SharedAndConfigMap lists the shared and config classes (state.md §13.2) and remembers spaces for
// the claude.json allowlist. Generated files have an empty DevicePath.
func (a *Adapter) SharedAndConfigMap(ctx context.Context, spaces []contract.LocalSpace) ([]contract.StateFile, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.spaces = append([]contract.LocalSpace(nil), spaces...)
	a.mu.Unlock()
	cfg := a.opts.ConfigDir
	var out []contract.StateFile
	add := func(lp, dp string, class contract.SyncClass, tok bool) {
		out = append(out, contract.StateFile{LogicalPath: lp, DevicePath: dp, Class: class, Tokenize: tok,
			Set: contract.StateSetResume})
	}
	for _, sp := range spaces {
		real := realpathOr(sp.Path)
		for _, root := range a.memoryRoots(ctx, sp.Path, real) {
			key := ProjectKey(real, root)
			dir := filepath.Join(cfg, "projects", a.ProjectDirName(root), "memory")
			walkFiles(dir, nil, func(rel, p string) {
				add("memory/"+sp.SpaceID+"/"+key+"/"+rel, p, contract.ClassShared, false)
			})
		}
	}
	walkFiles(filepath.Join(cfg, "agent-memory"), nil, func(rel, p string) {
		add("agent-memory/"+rel, p, contract.ClassShared, false)
	})
	plans := map[string]string{}
	for _, d := range []string{"plans", "tasks"} {
		walkFiles(filepath.Join(cfg, d), nil, func(rel, p string) {
			if d == "plans" || strings.Contains(rel, "/") { // tasks/<listId>/** only
				plans[d+"/"+rel] = p
			}
		})
	}
	if len(plans) > 0 { // the walk is before the look at the transcripts, so each one is of a line that they have
		named, err := a.planNames(ctx, spaces, plans)
		if err != nil {
			return nil, err
		}
		for lp, p := range plans {
			if named(lp) {
				add(lp, p, contract.ClassShared, false)
			}
		}
	}
	if fileExists(filepath.Join(cfg, "CLAUDE.md")) {
		add("config/CLAUDE.md", filepath.Join(cfg, "CLAUDE.md"), contract.ClassConfig, false)
	}
	if fileExists(filepath.Join(cfg, "settings.json")) {
		add("config/settings.json", filepath.Join(cfg, "settings.json"), contract.ClassConfig, true)
	}
	if fileExists(a.globalConfig) {
		add("config/claude.json", a.globalConfig, contract.ClassConfig, true)
	}
	// a skipped folder is listed once, with the reason, and never uploaded (state.md §13.5)
	skip := func(lp string, reason contract.SkipReason) {
		out = append(out, contract.StateFile{LogicalPath: lp, Class: contract.ClassConfig, Set: contract.StateSetResume, Skip: reason})
	}
	for _, d := range configDirs {
		walkTree(filepath.Join(cfg, d), excludedDirs, func(rel, p string) {
			add("config/"+d+"/"+rel, p, contract.ClassConfig, false)
		}, func(rel string, reason contract.SkipReason) { skip("config/"+d+"/"+rel, reason) })
	}
	for _, f := range configPluginFiles {
		if p := filepath.Join(cfg, "plugins", f); fileExists(p) {
			add("config/plugins/"+f, p, contract.ClassConfig, true)
		}
	}
	kept, known := a.keptPlugins(spaces)
	a.mu.Lock()
	a.keptMarket = kept
	a.mu.Unlock()
	some := agentstate.KeepsAny(agentstate.ProfileOf(spaces))
	stays := func(rel string) bool {
		market, _, _ := strings.Cut(rel, "/")
		return kept(market) || some && !known[market] // of one that was taken away nobody can tell where its files came from
	}
	for _, d := range configPluginDirs {
		walkTree(filepath.Join(cfg, "plugins", d), excludedDirs, func(rel, p string) {
			if !stays(rel) {
				add("config/plugins/"+d+"/"+rel, p, contract.ClassConfig, false)
			}
		}, func(rel string, reason contract.SkipReason) {
			if !stays(rel) {
				skip("config/plugins/"+d+"/"+rel, reason)
			}
		})
	}
	add("config/redactions.json", "", contract.ClassConfig, false)
	add("config/skipped.json", "", contract.ClassConfig, false)
	if a.opts.Role == contract.DeviceLaptop {
		add("tooling/manifest.json", "", contract.ClassConfig, false)
	}
	if p := filepath.Join(a.opts.LunafoldDir, "machine-setup.sh"); fileExists(p) {
		add("tooling/machine-setup.sh", p, contract.ClassConfig, false)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LogicalPath < out[j].LogicalPath })
	return out, nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// memoryRoots are the folders of a space that Claude may keep a memory for (state.md §13.2): the space root, the git
// repositories in it, and outside of one the folders in which sessions on this device were started. The walk for the
// repositories takes a second in a folder that holds every project, so it runs once every FullRescanIntervalS (D-388);
// in between each new session leads to its own. real is the space root with its links resolved, and so are the folders.
func (a *Adapter) memoryRoots(ctx context.Context, spaceRoot, real string) []string {
	if spaceRoot == "" {
		return nil
	}
	now := a.opts.Clock.Now()
	a.mu.Lock()
	c, ok := a.repoScan[real]
	c.roots, c.dirs = slices.Clone(c.roots), maps.Clone(c.dirs) // a pass that is stopped keeps nothing
	dirs := map[string]bool{}
	for _, m := range a.meta {
		dirs[m.start], dirs[m.cwd] = true, true
	}
	a.mu.Unlock()
	if !ok || now.Sub(c.at) > contract.FullRescanIntervalS*time.Second {
		c = repoScan{at: now, roots: repoRoots(ctx, real), dirs: map[string]bool{}}
	}
	for dir := range dirs {
		if c.dirs[dir] || !filepath.IsAbs(dir) {
			continue
		}
		c.dirs[dir] = true
		if main := trust.MainCheckout(ctx, dir); main != "" {
			dir = main
		}
		for _, base := range distinct(real, filepath.Clean(spaceRoot)) {
			if rel, err := filepath.Rel(base, dir); err == nil && filepath.IsLocal(rel) {
				c.roots = append(c.roots, filepath.Join(real, rel))
				break
			}
		}
	}
	slices.Sort(c.roots)
	c.roots = slices.Compact(c.roots)
	if ctx.Err() == nil {
		a.mu.Lock()
		a.repoScan[real] = c
		a.mu.Unlock()
	}
	return c.roots
}

// repoScan is a walk for repositories, and the session folders looked at since.
type repoScan struct {
	at    time.Time
	roots []string
	dirs  map[string]bool
}

// repoRoots are the space root and the git repositories inside it.
func repoRoots(ctx context.Context, spaceRoot string) []string {
	roots := []string{spaceRoot}
	n := 0
	_ = filepath.WalkDir(spaceRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			if err != nil && d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if n++; n > cwdWalkMaxEntries || ctx.Err() != nil {
			return fs.SkipAll
		}
		if p == spaceRoot {
			return nil
		}
		name := d.Name()
		if name == ".git" || excludedDirs[name] || strings.Count(strings.TrimPrefix(p, spaceRoot), string(filepath.Separator)) > 4 {
			return fs.SkipDir
		}
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
			roots = append(roots, p)
		}
		return nil
	})
	return roots
}

// ProjectKey is the repository root relative to the space root, with "/" between the names on every
// system, percent-encoded (RFC 3986 unreserved characters kept, every other byte %XX uppercase); the
// space root itself is "_root".
func ProjectKey(spaceRoot, repoRoot string) string {
	rel, err := filepath.Rel(filepath.Clean(spaceRoot), filepath.Clean(repoRoot))
	if err != nil || rel == "." {
		return "_root"
	}
	rel = filepath.ToSlash(rel)
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(rel); i++ {
		c := rel[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}

// decodeProjectKey reverses ProjectKey ("" for "_root").
func decodeProjectKey(key string) (string, bool) {
	if key == "_root" {
		return "", true
	}
	var b []byte
	for i := 0; i < len(key); i++ {
		if key[i] != '%' {
			b = append(b, key[i])
			continue
		}
		if i+2 >= len(key) {
			return "", false
		}
		v, ok := unhex(key[i+1], key[i+2])
		if !ok {
			return "", false
		}
		b = append(b, v)
		i += 2
	}
	rel := string(b)
	if rel == "" || strings.HasPrefix(rel, "/") || !validRel(rel) {
		return "", false
	}
	return rel, true
}

func unhex(h, l byte) (byte, bool) {
	val := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		}
		return 0, false
	}
	hv, ok1 := val(h)
	lv, ok2 := val(l)
	return hv<<4 | lv, ok1 && ok2
}

// validRel: a relative slash path without empty, "." or ".." segments. A name with a backslash would be a path on Windows.
func validRel(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || filepath.Separator == '\\' && strings.Contains(rel, `\`) {
		return false
	}
	for _, s := range strings.Split(rel, "/") {
		if s == "" || s == "." || s == ".." {
			return false
		}
	}
	return true
}

// SessionDevicePath places sessions/<sid>/<rest> for a session whose device-local cwd is cwdAbs,
// also when the session is not on this device yet (materialization).
func (a *Adapter) SessionDevicePath(sessionID, cwdAbs, rest string) (string, bool) {
	if !SessionIDRe.MatchString(sessionID) || !validRel(rest) {
		return "", false
	}
	needCwd := func() bool { return filepath.IsAbs(cwdAbs) }
	cfg := a.opts.ConfigDir
	top, sub, _ := strings.Cut(rest, "/")
	switch top {
	case "transcript.jsonl":
		if sub != "" || !needCwd() {
			return "", false
		}
		return filepath.Join(cfg, "projects", a.ProjectDirName(cwdAbs), sessionID+".jsonl"), true
	case "dir":
		part, _, _ := strings.Cut(sub, "/")
		if _, ok := sessionDirParts[part]; !ok || !needCwd() {
			return "", false
		}
		return filepath.Join(cfg, "projects", a.ProjectDirName(cwdAbs), sessionID, filepath.FromSlash(sub)), true
	case "file-history", "uploads", "dev-mods":
		if sub == "" {
			return "", false
		}
		return filepath.Join(cfg, top, sessionID, filepath.FromSlash(sub)), true
	case "scratchpad":
		if sub == "" || !needCwd() {
			return "", false
		}
		return filepath.Join(a.opts.TmpRoot, a.ProjectDirName(cwdAbs), sessionID, "scratchpad", filepath.FromSlash(sub)), true
	}
	return "", false
}

// SharedDevicePath places a shared- or config-class logical path on this device. Generated files
// (redactions.json, skipped.json) have no device path.
func (a *Adapter) SharedDevicePath(logicalPath string, spaces []contract.LocalSpace) (string, bool) {
	if !validRel(logicalPath) {
		return "", false
	}
	cfg := a.opts.ConfigDir
	top, rest, _ := strings.Cut(logicalPath, "/")
	switch top {
	case "memory":
		parts := strings.SplitN(rest, "/", 3)
		if len(parts) != 3 {
			return "", false
		}
		rel, ok := decodeProjectKey(parts[1])
		if !ok {
			return "", false
		}
		for _, sp := range spaces {
			if sp.SpaceID == parts[0] && sp.Path != "" {
				root := filepath.Join(realpathOr(sp.Path), filepath.FromSlash(rel))
				return filepath.Join(cfg, "projects", a.ProjectDirName(root), "memory", filepath.FromSlash(parts[2])), true
			}
		}
		return "", false
	case "agent-memory", "plans":
		return filepath.Join(cfg, top, filepath.FromSlash(rest)), rest != ""
	case "tasks":
		return filepath.Join(cfg, top, filepath.FromSlash(rest)), strings.Contains(rest, "/")
	case "tooling":
		switch rest {
		case "machine-setup.sh":
			return filepath.Join(a.opts.LunafoldDir, "machine-setup.sh"), true
		case "manifest.json":
			return filepath.Join(a.opts.LunafoldDir, "tooling", "manifest.json"), true
		}
		return "", false
	case "config":
		switch rest {
		case "CLAUDE.md", "settings.json":
			return filepath.Join(cfg, rest), true
		case "claude.json":
			return a.globalConfig, true
		case "redactions.json", "skipped.json":
			return "", false
		}
		dir, sub, _ := strings.Cut(rest, "/")
		if sub == "" {
			return "", false
		}
		if id, ok := toolListOf(logicalPath); ok {
			return filepath.Join(a.opts.LunafoldDir, filepath.FromSlash(contract.ToolListsDir), id+".json"), true
		}
		for _, d := range configDirs {
			if dir == d {
				return filepath.Join(cfg, dir, filepath.FromSlash(sub)), true
			}
		}
		if dir == "plugins" {
			pd, _, _ := strings.Cut(sub, "/")
			for _, f := range configPluginFiles {
				if sub == f {
					return filepath.Join(cfg, "plugins", f), true
				}
			}
			for _, d := range configPluginDirs {
				if pd == d && sub != d {
					return filepath.Join(cfg, "plugins", filepath.FromSlash(sub)), true
				}
			}
		}
	}
	return "", false
}

// TranscriptCwd is the cwd of the last non-sidechain record that has one ("" when none).
func (a *Adapter) TranscriptCwd(transcript []byte) string {
	for len(transcript) > 0 {
		i := bytes.LastIndexByte(transcript[:len(transcript)-1], '\n')
		line := transcript[i+1:]
		transcript = transcript[:i+1]
		if !bytes.Contains(line, keyCwd) || bytes.Contains(line, []byte(`"isSidechain":true`)) {
			if i < 0 {
				break
			}
			continue
		}
		var rec struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(bytes.TrimSpace(line), &rec) == nil && rec.Cwd != "" {
			return rec.Cwd
		}
		if i < 0 {
			break
		}
	}
	return ""
}
