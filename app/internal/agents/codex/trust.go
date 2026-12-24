package codex

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Folder trust (agents.md §8.9, D-577). A session from the web starts where Codex counts the folder as trusted, so Codex
// loads what the project's own files bring with no question: the servers and settings of each .codex/config.toml between the
// session folder and the project's root, the rules beside it, and the skills there and in .agents. FolderTrust lists what of
// it can run or allow something, by name and digest, from this device's disk, and looks for it where Codex does
// (codex-rs/config/src/loader/mod.rs, core/src/exec_policy.rs, ext/skills/src; the same in 0.171.0 to 0.179.0). Hooks are
// left out: Codex runs none of a project before the owner has reviewed that very text in Codex.

// trustQuiet are the keys of a project's config.toml that ask nothing. Codex ignores the first ones in a project
// (PROJECT_LOCAL_CONFIG_DENYLIST); the others can neither run nor allow anything. Every other key is listed, so that one of
// a later version is never missed.
var trustQuiet = []string{
	"openai_base_url", "chatgpt_base_url", "apps_mcp_product_sku", "responses_api_metadata", "model_provider", "model_providers",
	"notify", "profile", "profiles", "experimental_realtime_webrtc_call_base_url", "experimental_realtime_ws_base_url", "otel",

	"model", "review_model", "model_reasoning_effort", "plan_mode_reasoning_effort", "model_reasoning_summary", "model_verbosity",
	"model_context_window", "model_auto_compact_token_limit", "model_auto_compact_token_limit_scope", "personality", "service_tier",
	"hide_agent_reasoning", "show_raw_agent_reasoning", "file_opener", "project_doc_max_bytes",
	"tool_output_token_limit", "background_terminal_max_timeout", "tui", "check_for_update_on_startup",
}

// trustEvents are the keys under hooks that hold hooks.
var trustEvents = []string{
	"PreModelRequest", "PostModelRequest", "PreToolUse", "PermissionRequest", "PostToolUse", "PreCompact", "PostCompact",
	"SessionStart", "SessionEnd", "UserPromptSubmit", "SubagentStart", "SubagentStop", "Stop", "Interrupt",
}

// trustSystem is the settings file that an administrator gives everybody on this device.
var trustSystem = "/etc/codex/config.toml"

// FolderTrust lists what the files of a session folder can make Codex do, and whether the owner trusts the folder in Codex
// on this device.
func (a *Adapter) FolderTrust(ctx context.Context, rootAbs, cwdAbs, _ string) (contract.FolderTrust, error) {
	for _, p := range []string{rootAbs, cwdAbs} {
		if !filepath.IsAbs(p) {
			return contract.FolderTrust{}, contract.Errorf(contract.CodeInvalidRequest, "folder trust: %q is not absolute", p)
		}
	}
	s := &trustScan{ctx: ctx, space: trustReal(rootAbs), home: trustReal(a.o.Home), codexHome: trustReal(a.o.CodexHome), left: contract.CodexTrustMaxBytes}
	projects, levels := a.trustProjects(cwdAbs)
	// On a machine nothing there is the owner's word: a command of an agent can have written it.
	trusted := a.o.Role == contract.DeviceLaptop
	for _, p := range projects {
		trusted = trusted && p.trustedBy(levels)
		for _, dir := range p.dirs {
			s.folder(p, dir)
		}
	}
	if err := cmp.Or(s.err, ctx.Err()); err != nil {
		return contract.FolderTrust{}, err
	}
	return contract.NewFolderTrust(s.items, trusted), nil
}

// trustedProjects is the projects table of a start in cwd that the gate let through (agents.md §8.2). Codex asks for each
// folder with a .codex by itself and then for the project's root: with cwd alone it would leave out the root's files.
func (a *Adapter) trustedProjects(cwd string) map[string]any {
	out := map[string]any{}
	projects, _ := a.trustProjects(cwd)
	for _, p := range projects {
		for _, dir := range []string{p.dirs[0], p.root} {
			out[dir] = map[string]any{"trust_level": "trusted"}
		}
	}
	return out
}

// ---- the project ----

// trustProject is what Codex takes for the project around a session folder.
type trustProject struct {
	dirs []string // the folder and those above it up to root: the folders whose .codex and .agents it reads
	root string   // the nearest folder with a root marker, else the folder itself
	git  string   // the real path of the checkout around it, "" for none
	main string   // git, or its main checkout when git is a linked worktree
}

// trustProjects are the projects of a session in cwd: once as the runner names the folder and once by its real path, since
// Codex reads its settings for the session's folder and for the one it was started in. levels is the owner's projects table.
func (a *Adapter) trustProjects(cwd string) (projects []trustProject, levels map[string]any) {
	own := a.trustOwn()
	system, _ := readTOML(trustSystem)
	levels, _ = own["projects"].(map[string]any)
	markers := []string{".git"}
	for _, settings := range []map[string]any{system, own} {
		if list, ok := settings["project_root_markers"].([]any); ok {
			markers = nil
			for _, m := range list {
				name, _ := m.(string)
				markers = append(markers, name)
			}
		}
	}
	for _, dir := range slices.Compact([]string{filepath.Clean(cwd), trustReal(cwd)}) {
		p := trustProject{dirs: []string{dir}, root: dir}
		if up := trustUp(dir, markers); up != nil {
			p.dirs, p.root = up, up[len(up)-1]
		}
		if up := trustUp(dir, []string{".git"}); up != nil {
			p.git = trustReal(up[len(up)-1])
			p.main = trustMain(p.git)
		}
		projects = append(projects, p)
	}
	return projects, levels
}

// trustOwn is the owner's config.toml, nil without one that can be read. On his computer it is his: it may name a thousand
// projects and hold long texts. On a machine a command of an agent can write it.
func (a *Adapter) trustOwn() map[string]any {
	file := filepath.Join(a.o.CodexHome, "config.toml")
	if a.o.Role == contract.DeviceMachine {
		own, _ := readTOML(file)
		return own
	}
	raw, err := trustRegular(file, contract.TrustFileMaxBytes)
	if err != nil {
		return nil
	}
	own, _ := trustParse(raw)
	return own
}

// trustUp is dir and the folders above it up to the nearest one that holds a marker, nil when none does.
func trustUp(dir string, markers []string) (up []string) {
	for {
		up = append(up, dir)
		for _, m := range markers {
			st, err := os.Stat(filepath.Join(dir, m))
			if err == nil && m == ".git" && st.IsDir() { // Codex's sandbox can leave an empty .git behind: that is no repository
				_, err = os.Stat(filepath.Join(dir, ".git", "HEAD"))
			}
			if err == nil {
				return up
			}
		}
		if filepath.Dir(dir) == dir {
			return nil
		}
		dir = filepath.Dir(dir)
	}
}

// trustMain is the main checkout of the linked worktree at root, or root itself. The .git file of an unpacked archive can
// name any repository, whose trust would then count for it. So, as in Codex, the entry that it names must lie in that
// checkout's .git/worktrees and point back to root.
func trustMain(root string) string {
	pointer := func(from, file, prefix string) string {
		raw, err := trustRegular(filepath.Join(from, file), contract.TrustFileMaxBytes)
		p, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), prefix)
		if p = strings.TrimSpace(p); err != nil || !ok || p == "" {
			return ""
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(from, p)
		}
		return trustReal(p)
	}
	entry := pointer(root, ".git", "gitdir:")
	git := filepath.Dir(filepath.Dir(entry))
	if filepath.Base(git) != ".git" || filepath.Base(filepath.Dir(entry)) != "worktrees" ||
		pointer(entry, "commondir", "") != git || pointer(entry, "gitdir", "") != filepath.Join(root, ".git") {
		return root
	}
	return filepath.Dir(git)
}

// trustedBy reports whether the owner trusts the whole project in Codex. For each folder the first entry among itself, the
// root and the main checkout counts, as Codex reads them, so one folder that he does not trust is enough to ask.
func (p trustProject) trustedBy(levels map[string]any) bool {
	return !slices.ContainsFunc(p.dirs, func(dir string) bool {
		for _, d := range []string{trustReal(dir), dir, trustReal(p.root), p.root, p.main} {
			if entry, ok := levels[d].(map[string]any); ok && entry["trust_level"] != nil {
				return entry["trust_level"] != "trusted"
			}
		}
		return true
	})
}

// ---- the list ----

type trustScan struct {
	ctx                    context.Context
	space, home, codexHome string // real paths
	left                   int64  // the bytes that may still be read
	items                  []contract.TrustItem
	err                    error
}

// folder lists what .codex and .agents of one folder of a project bring. A .codex that is CODEX_HOME and the skills of the
// home folder are the owner's own, never a project's.
func (s *trustScan) folder(p trustProject, dir string) {
	real, err := trustResolve("", dir)
	if err != nil {
		s.fail(dir, err)
		return
	}
	at := real // the same on every device: relative to the space's folder, and a worktree's as its main checkout's
	if rel, err := filepath.Rel(p.git, real); p.main != p.git && err == nil && filepath.IsLocal(rel) {
		at = filepath.Join(p.main, rel)
	}
	if rel, err := filepath.Rel(s.space, at); err == nil {
		at = rel
	}
	at = filepath.ToSlash(at)
	if trustReal(filepath.Join(real, ".codex")) != s.codexHome {
		s.settings(at, real)
		s.rules(at, real)
		s.skills(at, real, ".codex/skills")
	}
	if real != s.home {
		s.skills(at, real, ".agents/skills")
	}
}

// settings lists dir/.codex/config.toml. One that cannot be read as settings is one item with all it holds, a server on the
// card, since it may hold some.
func (s *trustScan) settings(at, dir string) {
	const file = ".codex/config.toml"
	data := s.read(contract.TrustMCP, at, file, dir, file)
	root, err := map[string]any(nil), errTooLarge
	if !trustHeavy(data) {
		root, err = trustParse(data)
	}
	if err != nil {
		s.add(contract.TrustMCP, at, file, contract.SHA256Hex(data))
		return
	}
	for key, v := range root {
		table, isTable := v.(map[string]any)
		switch {
		case key == "mcp_servers" && isTable:
			for name, server := range table {
				s.server(at, name, server)
			}
		case key == "mcp_servers":
			s.add(contract.TrustMCP, at, key, v)
		case key == "hooks" && isTable:
			for event, v := range table {
				if !slices.Contains(trustEvents, event) {
					s.add(contract.TrustHooks, at, event, v)
				}
			}
		case key == "hooks":
			s.add(contract.TrustHooks, at, key, v)
		case key == "project_doc_fallback_filenames" && trustDocs(v):
		case !slices.Contains(trustQuiet, key):
			s.add(contract.TrustApprovals, at, key, v)
		}
	}
}

// trustDocs reports whether v, the names that Codex reads where a folder has no AGENTS.md, are all of Markdown files there.
// What it reads goes into the prompt and the session's file, and a project could name .env.
func trustDocs(v any) bool {
	names, _ := v.([]any)
	return names != nil && !slices.ContainsFunc(names, func(name any) bool {
		s, _ := name.(string)
		return !strings.EqualFold(path.Ext(s), ".md") || strings.ContainsAny(s, `/\`)
	})
}

// server lists an entry of mcp_servers, but for one that only switches a server off. A tool that may always run is an item
// of its own: Codex writes that line into this file when the owner answers "always", and his own answer must not look like a
// changed server.
func (s *trustScan) server(at, name string, v any) {
	t, isTable := v.(map[string]any)
	tools, _ := t["tools"].(map[string]any)
	for tool, set := range tools {
		if set, _ := set.(map[string]any); set["approval_mode"] == "approve" {
			s.add(contract.TrustApprovals, at, name+"/"+tool, []string{name, tool, "approve"})
			if delete(set, "approval_mode"); len(set) == 0 {
				delete(tools, tool)
			}
		}
	}
	if tools != nil && len(tools) == 0 {
		delete(t, "tools")
	}
	if !isTable || len(t) > 1 || len(t) == 1 && t["enabled"] != false {
		s.add(contract.TrustMCP, at, name, v)
	}
}

// rules lists the files below dir/.codex/rules: a rule can let a command run outside the sandbox with no question.
func (s *trustScan) rules(at, dir string) {
	const below = ".codex/rules"
	s.walk(dir, below, func(real, rel string, files []string) {
		for _, file := range files {
			if !strings.EqualFold(path.Ext(file), ".rules") {
				continue
			}
			name := path.Join(below, rel, file)
			if data := s.read(contract.TrustApprovals, at, name, real, file); len(bytes.TrimSpace(data)) > 0 {
				s.add(contract.TrustApprovals, at, name, contract.SHA256Hex(data))
			}
		}
	})
}

// trustServers finds a key "dependencies" in YAML: the word with its colon, or an escape that could spell it. In a file with
// an explicit key or an alias (?, *, &) the word counts wherever it stands.
var trustServers = regexp.MustCompile(`dependencies["']?\s*:|\\[xuU\r\n]`)

// skills lists the skills in dir/below whose agents/openai.yaml names dependencies: those are servers.
func (s *trustScan) skills(at, dir, below string) {
	s.walk(dir, below, func(real, rel string, _ []string) {
		name := cmp.Or(rel, below)
		data := s.read(contract.TrustSkills, at, name, real, "agents/openai.yaml")
		if trustServers.Match(data) || bytes.Contains(data, []byte("dependencies")) && bytes.ContainsAny(data, "?*&") {
			s.add(contract.TrustSkills, at, name, contract.SHA256Hex(data))
		}
	})
}

// walk shows visit the folder dir/below and those in it, with the names of their files, in the order in which Codex looks for
// skills: the nearest first, by name, links followed, each real folder once, hidden ones and links to a folder with a hidden
// name left out. Codex stops after 2,000 folders, this after trustTreeMaxEntries.
func (s *trustScan) walk(dir, below string, visit func(real, rel string, files []string)) {
	type folder struct{ real, rel string }
	var queue []folder
	seen := map[string]bool{}
	enter := func(base, name, rel string) (isFolder bool) {
		real, err := trustResolve(base, name)
		if errors.Is(err, errTrustOther) {
			s.fail(name, err)
		}
		if err != nil {
			return false
		}
		if st, err := os.Stat(real); err != nil || !st.IsDir() {
			return false
		}
		if rel != "" && strings.HasPrefix(name, ".") {
			return true
		}
		if !seen[real] && len(seen) < contract.TrustTreeMaxEntries {
			seen[real] = true
			queue = append(queue, folder{real, rel})
		}
		return true
	}
	for enter(dir, below, ""); len(queue) > 0 && s.err == nil && s.ctx.Err() == nil; queue = queue[1:] {
		f := queue[0]
		entries, err := os.ReadDir(f.real)
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) {
			s.fail(path.Join(below, f.rel), err)
		}
		var files []string
		for _, e := range entries {
			switch {
			case e.IsDir() && strings.HasPrefix(e.Name(), "."):
			case (e.IsDir() || e.Type()&fs.ModeSymlink != 0) && enter(f.real, e.Name(), path.Join(f.rel, e.Name())):
			default:
				files = append(files, e.Name())
			}
		}
		visit(f.real, f.rel, files)
	}
}

// read returns the file dir/file, nil for one that is not there. One that Codex cannot take, such as a pipe, and one larger
// than trustFileMaxBytes are items of group g by their name, with all they hold in the digest.
func (s *trustScan) read(g contract.TrustGroup, at, name, dir, file string) []byte {
	var data []byte
	real, err := trustResolve(dir, file)
	if err == nil {
		data, err = trustRegular(real, s.left)
		s.left -= int64(len(data))
	}
	switch {
	case err == nil && len(data) <= contract.TrustFileMaxBytes:
		return data
	case err == nil:
		s.add(g, at, name, contract.SHA256Hex(data))
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
	case errors.Is(err, errNotRegular), errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.ELOOP):
		s.add(g, at, name, "cannot be read")
	default:
		s.fail(name, err)
	}
	return nil
}

// fail ends the list: nothing starts on one that may be short.
func (s *trustScan) fail(name string, err error) {
	if s.err == nil {
		s.err = contract.Errorf(contract.CodeCreateFailed, "folder trust: %q: %v", name, err)
	}
}

func (s *trustScan) add(g contract.TrustGroup, at, name string, value any) {
	s.items = append(s.items, contract.TrustItem{Group: g, Name: name, Digest: contract.TrustDigest(g, at, name, value)})
}

// ---- links ----

// errTrustOther: what Lunafold reads through such a link says nothing about what Codex would read.
var errTrustOther = errors.New("a link into /proc or /dev/fd, where a path is another file for each program")

// trustResolve is the real path of base/rest, base being one already; what is missing stays as it is written. It refuses a way
// through /proc or /dev/fd: /proc/self/cwd is the folder of whoever reads it, for Codex the session folder and here another
// one, so a link through it could show this list a harmless file and Codex another.
func trustResolve(base, rest string) (string, error) {
	const sep = string(filepath.Separator)
	rest = filepath.FromSlash(rest)
	for links := 0; ; {
		if filepath.IsAbs(rest) {
			vol := filepath.VolumeName(rest)
			base, rest = vol+sep, rest[len(vol):]
		}
		if rest = strings.TrimLeft(rest, sep); rest == "" {
			return base, nil
		}
		name, after, _ := strings.Cut(rest, sep)
		next := filepath.Join(base, name)
		if next == "/proc" || next == "/dev/fd" {
			return "", errTrustOther
		}
		to, err := os.Readlink(next)
		if err != nil { // no link
			base, rest = next, strings.TrimLeft(after, sep)
			continue
		}
		if links++; links > 255 {
			return "", syscall.ELOOP
		}
		rest = to + sep + after
	}
}

// trustReal is the real path of the absolute path p, p itself when there is none.
func trustReal(p string) string {
	if real, err := trustResolve("", p); err == nil {
		return real
	}
	return filepath.Clean(p)
}
