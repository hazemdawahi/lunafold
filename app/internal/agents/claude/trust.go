package claude

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Folder trust (agents.md §3.9, D-344). In an SDK session Claude Code treats a folder as trusted for what its files can
// run: the hooks, env block and helper commands of its settings files, a project skill's hooks and allowed-tools, a
// subagent's permission mode, the servers of .mcp.json, which it connects without asking, and the allow rules of a
// settings.local.json that git does not track. FolderTrust lists those, by name and digest, from this device's disk.
// What Claude Code uses only once it trusts the folder itself (the shared file's allow rules and additional folders,
// extra marketplaces, a subagent's hooks and servers, a skill folder's plugin) is listed only where Claude trusts the
// folder here: elsewhere it cannot run, and Lunafold's tap never writes that trust (D-346). Claude Code runs git only in
// a trusted folder, so the repository root is found by reading .git, never by running git.

// helperKeys are the settings keys that hold a command Claude Code runs in a session with no terminal (agents.md §3.9).
// processWrapper and policyHelper are not read from a project's files; statusLine, subagentStatusLine and fileSuggestion
// draw the terminal's screen, which a session from the web does not have.
var helperKeys = []string{"apiKeyHelper", "awsAuthRefresh", "awsCredentialExport", "gcpAuthRefresh", "otelHeadersHelper",
	"proxyAuthHelper", "customHeadersHelper"}

// quietEnv are env keys that only set a time or size limit or turn telemetry off: they run nothing and reach nothing.
var quietEnv = map[string]bool{
	"API_TIMEOUT_MS": true, "BASH_DEFAULT_TIMEOUT_MS": true, "BASH_MAX_TIMEOUT_MS": true, "BASH_MAX_OUTPUT_LENGTH": true,
	"MCP_TIMEOUT": true, "MCP_TOOL_TIMEOUT": true, "MAX_MCP_OUTPUT_TOKENS": true, "MAX_THINKING_TOKENS": true,
	"CLAUDE_CODE_MAX_OUTPUT_TOKENS": true, "CLAUDE_CODE_FILE_READ_MAX_OUTPUT_TOKENS": true, "CLAUDE_CODE_GLOB_TIMEOUT_SECONDS": true,
	"DISABLE_TELEMETRY": true, "DISABLE_ERROR_REPORTING": true, "DO_NOT_TRACK": true,
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": true, "CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY": true,
}

// FolderTrust lists what the files of the session folder cwdAbs can make Claude run, and whether Claude trusts the
// folder on this device. For a session picked for Auto mode it lists the folder's standing instructions too.
func (a *Adapter) FolderTrust(ctx context.Context, rootAbs, cwdAbs, picked string) (contract.FolderTrust, error) {
	for _, p := range []string{rootAbs, cwdAbs} {
		if !filepath.IsAbs(p) {
			return contract.FolderTrust{}, contract.Errorf(contract.CodeInvalidRequest, "folder trust: %q is not absolute", p)
		}
	}
	cwd := filepath.Clean(cwdAbs)
	repo, main := gitRoots(cwd)
	s := &trustScan{ctx: ctx, a: a, projects: a.trustedProjects(), cwd: cwd, root: realpathOr(rootAbs), places: map[string]string{}, modules: map[string]bool{}}
	s.trusted = s.claudeTrusts(main)
	s.settings(cwd, "settings.json", true)
	// Claude Code keeps the local file at the repository root (a worktree's: the main checkout's) and still reads one
	// an earlier version left in the start folder.
	for _, d := range distinct(cwd, repo, main) {
		s.settings(d, "settings.local.json", false)
	}
	for _, d := range distinct(append(parents(cwd), parents(realpathOr(cwd))...)...) {
		s.mcp(d)
	}
	up := upFolders(cwd, repo, filepath.Clean(a.opts.Home))
	for _, d := range up {
		s.skills(d, true)
		s.commands(d)
		s.agents(d)
	}
	if picked == "auto" && !s.trusted {
		s.instructions(up, cmp.Or(repo, cwd))
	}
	if repo != main {
		// A worktree whose root has no folder of one of these kinds uses the main checkout's.
		for kind, list := range map[string]func(string){"skills": func(d string) { s.skills(d, true) }, "commands": s.commands, "agents": s.agents} {
			if _, err := os.Stat(filepath.Join(repo, ".claude", kind)); err != nil {
				list(main)
			}
		}
	}
	s.below(repo)
	if s.err == nil {
		s.err = ctx.Err()
	}
	if s.err != nil {
		return contract.FolderTrust{}, s.err
	}
	return contract.NewFolderTrust(s.items, s.trusted), nil
}

// trustedProjects are the folders whose trust dialog the owner accepted: projects[<folder>].hasTrustDialogAccepted in
// the global config, parsed again only when that file changed.
func (a *Adapter) trustedProjects() map[string]bool {
	st, err := os.Stat(a.globalConfig)
	if err != nil {
		return nil
	}
	stamp := fmt.Sprintf("%d %d", st.Size(), st.ModTime().UnixNano())
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.projectsStamp == stamp {
		return a.projects
	}
	data, err := os.ReadFile(a.globalConfig)
	if err != nil {
		return nil
	}
	var cfg struct {
		Projects map[string]struct {
			Accepted *bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return nil
	}
	out := map[string]bool{}
	for dir, p := range cfg.Projects {
		if p.Accepted != nil && *p.Accepted {
			out[dir] = true
		}
	}
	a.projects, a.projectsStamp = out, stamp
	return out
}

// accepted reports Claude's trust of exactly dir. Claude Code never writes the home folder's trust.
func (s *trustScan) accepted(dir string) bool {
	if dir == "" || dir == filepath.Clean(s.a.opts.Home) {
		return false
	}
	return slices.ContainsFunc(pathForms(dir), func(d string) bool { return s.projects[d] })
}

// claudeTrusts reports whether Claude trusts the session folder: by its repository root (mainRoot, a worktree's main
// checkout), whose trust covers the repository; outside a repository by the folder or a parent, whose trust covers its
// subfolders.
func (s *trustScan) claudeTrusts(mainRoot string) bool {
	if mainRoot != "" {
		return s.accepted(mainRoot)
	}
	return slices.ContainsFunc(parents(s.cwd), s.accepted)
}

// gitRoots finds the git repository around dir by reading .git: root is the nearest folder at or above dir that holds
// .git, main the main checkout of a worktree (root itself otherwise, a submodule included). Both are "" outside one.
func gitRoots(dir string) (root, main string) {
	for _, d := range parents(dir) {
		p := filepath.Join(d, ".git")
		if st, err := os.Stat(p); err == nil {
			if st.Mode().IsRegular() {
				return d, mainCheckout(d, p)
			}
			return d, d
		}
	}
	return "", ""
}

// mainCheckout follows a .git file's gitdir and that folder's commondir to the main checkout. An archive can hold a .git
// file that names another repository, whose trust would then count for it. So, as Claude Code does, a worktree counts
// only when its entry is a direct child of <main>/.git/worktrees and that entry's gitdir file points back to this .git.
func mainCheckout(root, gitFile string) string {
	pointer := func(file, from string) string {
		data, _, err := readRegular(file)
		p := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
		if err != nil || p == "" {
			return ""
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(from, p)
		}
		return filepath.Clean(p)
	}
	entry := pointer(gitFile, root)
	if entry == "" {
		return root
	}
	common := pointer(filepath.Join(entry, "commondir"), entry)
	if filepath.Base(common) != ".git" || realpathOr(filepath.Dir(entry)) != filepath.Join(realpathOr(common), "worktrees") {
		return root
	}
	back := pointer(filepath.Join(entry, "gitdir"), entry)
	if filepath.Base(back) != ".git" || realpathOr(filepath.Dir(back)) != realpathOr(root) {
		return root
	}
	return filepath.Dir(common)
}

// parents is dir and every folder above it.
func parents(dir string) []string {
	out := []string{dir}
	for d := dir; filepath.Dir(d) != d; {
		d = filepath.Dir(d)
		out = append(out, d)
	}
	return out
}

// upFolders are the folders whose skills, commands and subagents Claude Code reads for a session in cwd: cwd and its
// parents up to the repository root; outside a repository up to the home folder, not into it. (The servers of .mcp.json
// it reads in every folder above, home included.)
func upFolders(cwd, repo, home string) []string {
	var out []string
	for _, d := range parents(cwd) {
		if repo == "" && d == home && d != cwd {
			return out
		}
		out = append(out, d)
		if d == repo {
			return out
		}
	}
	return out
}

func distinct(dirs ...string) []string {
	var out []string
	for _, d := range dirs {
		if d != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

func pathForms(dir string) []string {
	out := []string{dir}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		out = append(out, real)
	}
	return out
}

// within reports whether p is dir or below it.
func within(dir, p string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

type trustScan struct {
	ctx      context.Context
	a        *Adapter
	projects map[string]bool // trustedProjects
	cwd      string
	trusted  bool
	root     string            // the space's folder, its real path
	places   map[string]string // place, by folder
	bounds   []string          // below: where a link is followed
	walked   []string          // below: the real folders read with all that is under them
	modules  map[string]bool   // tracksModules, by repository root
	items    []contract.TrustItem
	err      error
}

// place names the folder of a file the same way on every device and from every session folder: relative to the space's
// folder. A folder of a worktree is its main checkout's, whose trust covers it too: a copy with the same files asks
// nothing.
func (s *trustScan) place(dir string) string {
	if p, ok := s.places[dir]; ok {
		return p
	}
	real := realpathOr(dir)
	if repo, main := gitRoots(real); repo != main {
		if rel, err := filepath.Rel(repo, real); err == nil {
			real = filepath.Join(realpathOr(main), rel)
		}
	}
	p := filepath.ToSlash(real)
	if rel, err := filepath.Rel(s.root, real); err == nil {
		p = filepath.ToSlash(rel)
	}
	s.places[dir] = p
	return p
}

// add lists an item of a file in folder (the one that holds .claude or .mcp.json).
func (s *trustScan) add(g contract.TrustGroup, folder, name string, value any) {
	s.items = append(s.items, contract.TrustItem{Group: g, Name: name, Digest: contract.TrustDigest(g, s.place(folder), name, value)})
}

// ownConfig reports a folder whose .claude is Claude's config folder (CLAUDE_CONFIG_DIR or ~/.claude): the owner's own
// settings and skills, never a project's.
func (s *trustScan) ownConfig(folder string) bool {
	cfg := pathForms(s.a.opts.ConfigDir)
	return slices.ContainsFunc(pathForms(filepath.Join(folder, ".claude")), func(f string) bool { return slices.Contains(cfg, f) })
}

var errNotRegular = errors.New("not a regular file")

// readRegular reads a regular file, at most trustFileMaxBytes of it; size is its whole size. Anything else (a pipe, a
// device, a link to one) is errNotRegular: reading it could wait for ever or never end.
func readRegular(file string) (data []byte, size int64, err error) {
	st, err := os.Stat(file)
	if err != nil {
		return nil, 0, err
	}
	if st.IsDir() {
		return nil, 0, syscall.EISDIR
	}
	if !st.Mode().IsRegular() {
		return nil, 0, errNotRegular
	}
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK, 0) // a pipe put there meanwhile does not block the open
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, 0, errNotRegular
	}
	data, err = io.ReadAll(io.LimitReader(f, contract.TrustFileMaxBytes))
	return data, max(st.Size(), int64(len(data))), err
}

// read returns a file's bytes; nil for a file that is missing or that this user may not read (Claude Code cannot read
// it either). whole is false for one that is not read whole, no regular file or a larger one: it is listed by its name,
// with data as its value. Any other error fails the listing: nothing starts on a list that may be short.
func (s *trustScan) read(file string) (data []byte, whole bool) {
	data, size, err := readRegular(file)
	switch {
	case err == nil && size > contract.TrustFileMaxBytes:
		return fmt.Appendf(nil, "%d bytes, starting with %s", size, contract.SHA256Hex(data)), false
	case err == nil:
		return data, true
	case errors.Is(err, errNotRegular):
		return []byte(err.Error()), false
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EISDIR), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ELOOP):
		return nil, true
	default:
		if s.err == nil {
			s.err = contract.Errorf(contract.CodeCreateFailed, "folder trust: %v", err)
		}
		return nil, true
	}
}

// object parses a JSON object; ok is false for a file that is not one, which add lists whole under its own name.
func object(data []byte) (map[string]any, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// settings lists a settings file of folder: hook handlers, env keys, helper commands, plugins and autoMemoryDirectory,
// a folder where Claude may write unasked. In an SDK session Claude Code also applies the allow rules, additional
// folders and extra marketplaces of an untracked settings.local.json with no trust; those of the shared file wait for
// Claude's own trust.
func (s *trustScan) settings(folder, file string, shared bool) {
	if s.ownConfig(folder) {
		return
	}
	data, whole := s.read(filepath.Join(folder, ".claude", file))
	if len(bytes.TrimSpace(data)) == 0 {
		return
	}
	root, ok := object(data)
	if !ok || !whole {
		s.add(contract.TrustHelpers, folder, ".claude/"+file, string(data))
		return
	}
	if h, present := root["hooks"]; present && h != nil {
		s.hooks(folder, h)
	}
	if env, ok := root["env"].(map[string]any); ok {
		for k, v := range env {
			if !quietEnv[k] {
				s.add(contract.TrustEnv, folder, k, v)
			}
		}
	} else if v, present := root["env"]; present && v != nil {
		s.add(contract.TrustEnv, folder, "env", v)
	}
	for _, k := range helperKeys {
		if v, present := root[k]; present && v != nil {
			s.add(contract.TrustHelpers, folder, k, v)
		}
	}
	if p, ok := root["enabledPlugins"].(map[string]any); ok {
		for id, on := range p {
			if on != false && on != nil {
				s.add(contract.TrustPlugins, folder, id, on)
			}
		}
	}
	if v, present := root["autoMemoryDirectory"]; present && v != nil {
		s.add(contract.TrustApprovals, folder, "autoMemoryDirectory", v)
	}
	if shared && !s.trusted {
		return
	}
	for _, k := range []string{"extraKnownMarketplaces", "additionalMarketplaces"} { // the second is the first's alias
		if m, ok := root[k].(map[string]any); ok {
			for name, v := range m {
				s.add(contract.TrustPlugins, folder, name, v)
			}
		}
	}
	if sandbox, ok := root["sandbox"].(map[string]any); ok && sandbox["autoAllowBashIfSandboxed"] == true {
		s.add(contract.TrustApprovals, folder, "sandbox", sandbox)
	}
	perms, _ := root["permissions"].(map[string]any)
	if allow, ok := perms["allow"].([]any); ok {
		for _, r := range allow {
			s.add(contract.TrustApprovals, folder, ruleName(r), r)
		}
	}
	if dirs, ok := perms["additionalDirectories"].([]any); ok {
		for _, d := range dirs {
			s.add(contract.TrustApprovals, folder, "folder", d)
		}
	}
}

var toolName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_*.-]*$`)

// ruleName is an allow rule's tool, or "rule" for one that does not start with a tool's name: a name never holds what
// stands in the file.
func ruleName(rule any) string {
	r, _ := rule.(string)
	tool, _, _ := strings.Cut(r, "(")
	if tool = strings.TrimSpace(tool); toolName.MatchString(tool) {
		return tool
	}
	return "rule"
}

// hooks lists each handler of a settings file's hooks under its event; a shape Claude Code does not read is one item.
func (s *trustScan) hooks(folder string, v any) {
	events, ok := v.(map[string]any)
	if !ok {
		s.add(contract.TrustHooks, folder, "hooks", v)
		return
	}
	for event, groups := range events {
		list, ok := groups.([]any)
		if !ok {
			s.add(contract.TrustHooks, folder, event, groups)
			continue
		}
		for _, g := range list {
			group, ok := g.(map[string]any)
			handlers, isList := group["hooks"].([]any)
			if !ok || !isList {
				s.add(contract.TrustHooks, folder, event, g)
				continue
			}
			rest := map[string]any{}
			for k, x := range group {
				if k != "hooks" {
					rest[k] = x
				}
			}
			for _, h := range handlers {
				s.add(contract.TrustHooks, folder, event, map[string]any{"group": rest, "hook": h})
			}
		}
	}
}

// mcp lists the servers of folder/.mcp.json; a server's headersHelper is part of its digest.
func (s *trustScan) mcp(folder string) {
	data, whole := s.read(filepath.Join(folder, ".mcp.json"))
	if len(bytes.TrimSpace(data)) == 0 {
		return
	}
	root, ok := object(data)
	if !ok || !whole {
		s.add(contract.TrustMCP, folder, ".mcp.json", string(data))
		return
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		if v, present := root["mcpServers"]; present && v != nil {
			s.add(contract.TrustMCP, folder, ".mcp.json", v)
		}
		return
	}
	for name, cfg := range servers {
		s.add(contract.TrustMCP, folder, name, cfg)
	}
}

// skills lists the skills of folder/.claude, and with up (the session folder and its parents) where Claude trusts the
// folder a skill folder that is a <name>@skills-dir plugin, with every file it holds.
func (s *trustScan) skills(folder string, up bool) {
	if s.ownConfig(folder) {
		return
	}
	dir := filepath.Join(folder, ".claude", "skills")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if st, err := os.Stat(p); err != nil || !st.IsDir() {
			continue
		}
		s.skill(folder, filepath.Join(p, "SKILL.md"), e.Name())
		if !up || !s.trusted {
			continue
		}
		if manifest, _ := s.read(filepath.Join(p, ".claude-plugin", "plugin.json")); manifest == nil {
			continue
		}
		files := map[string]any{}
		if !s.tree(p, func(rel, file string) {
			data, _ := s.read(file)
			files[rel] = contract.SHA256Hex(data)
		}) {
			files["..."] = true
		}
		s.add(contract.TrustPlugins, folder, e.Name()+"@skills-dir", files)
	}
}

// commands lists the command files of folder/.claude: they have a skill's front matter.
func (s *trustScan) commands(folder string) {
	s.markdown(folder, "commands", contract.TrustSkills, func(name, file string) { s.skill(folder, file, name) })
}

// skill lists a skill or command file whose front matter has hooks or allowed-tools; its injected commands (!`cmd` lines
// and ```! blocks, run when it is used) are part of its digest, since allowed-tools can let them run unasked.
func (s *trustScan) skill(folder, file, name string) {
	data, whole := s.read(file)
	if !whole {
		s.add(contract.TrustSkills, folder, name, string(data))
		return
	}
	fm, body := frontMatterOf(data)
	value := fm.pick("hooks", "allowed-tools")
	if len(value) == 0 {
		return
	}
	if cmds := injected(body); cmds != "" {
		value["commands"] = cmds
	}
	s.add(contract.TrustSkills, folder, fm.name(name), value)
}

// agents lists the subagents of folder/.claude that set a permission mode which does not ask (Claude Code uses it with
// no trust), and where Claude trusts the folder those with hooks or servers of their own.
func (s *trustScan) agents(folder string) {
	s.markdown(folder, "agents", contract.TrustAgents, func(name, file string) {
		data, whole := s.read(file)
		if !whole {
			s.add(contract.TrustAgents, folder, name, string(data))
			return
		}
		fm, _ := frontMatterOf(data)
		value := map[string]any{}
		if s.trusted {
			value = fm.pick("hooks", "mcpServers")
		}
		if !askingModes[strings.ToLower(fm.scalar("permissionMode"))] {
			for k, v := range fm.pick("permissionMode") {
				value[k] = v
			}
		}
		if len(value) > 0 {
			s.add(contract.TrustAgents, folder, fm.name(path.Base(name)), value)
		}
	})
}

// instructionFiles are the files of standing instructions that Claude Code loads from the session folder and those above
// it when a session starts (its pages "How CLAUDE.md files load" and "AGENTS.md"), besides the Markdown files of
// .claude/rules.
var instructionFiles = []string{"CLAUDE.md", "CLAUDE.local.md", ".claude/CLAUDE.md", "AGENTS.md", ".claude/AGENTS.md"}

// instructions lists the standing instructions in dirs, the session folder and those above it in its repository, as one
// item of folder, named after the first file found. The second model of Auto mode reads them as the owner's word, so a
// clone's file could allow a command there (D-379). The digest is of the place alone: as with Claude's own trust of a
// folder, a later edit asks nothing.
func (s *trustScan) instructions(dirs []string, folder string) {
	for _, d := range dirs {
		if s.ownConfig(d) {
			continue
		}
		name := ""
		for _, f := range instructionFiles {
			if st, err := os.Stat(filepath.Join(d, f)); err == nil && !st.IsDir() {
				name = f
				break
			}
		}
		if name == "" {
			s.tree(filepath.Join(d, ".claude", "rules"), func(rel, _ string) {
				if name == "" && strings.EqualFold(path.Ext(rel), ".md") {
					name = ".claude/rules/" + rel
				}
			})
		}
		if name == "" {
			continue
		}
		if rel, err := filepath.Rel(folder, d); err == nil && rel != "." {
			name = path.Join(filepath.ToSlash(rel), name)
		}
		s.items = append(s.items, contract.TrustItem{Group: contract.TrustInstructions, Name: name,
			Digest: contract.TrustDigest(contract.TrustInstructions, s.place(folder), "", nil)})
		return
	}
}

// askingModes are the permissionMode values of a subagent, in lower case, that let it do nothing unasked: Manual and
// Plan ask, Don't ask refuses what would ask, and "" stands for a file with none.
var askingModes = map[string]bool{"": false, "default": true, "manual": true, "plan": true, "dontask": true}

// markdown calls fn for each Markdown file below folder/.claude/<kind>, named by its path without .md. A folder with
// more entries than the listing reads is one item of group g.
func (s *trustScan) markdown(folder, kind string, g contract.TrustGroup, fn func(name, file string)) {
	if s.ownConfig(folder) {
		return
	}
	if !s.tree(filepath.Join(folder, ".claude", kind), func(rel, file string) {
		if ext := path.Ext(rel); strings.EqualFold(ext, ".md") {
			fn(strings.TrimSuffix(rel, ext), file)
		}
	}) {
		s.add(g, folder, kind, "more entries than the listing reads")
	}
}

// tree calls fn for every file below dir, following links as Claude Code does, each real folder once. It is false when
// it stopped after trustTreeMaxEntries.
func (s *trustScan) tree(dir string, fn func(rel, file string)) bool {
	seen, left := map[string]bool{}, contract.TrustTreeMaxEntries
	var walk func(dir, rel string) bool
	walk = func(dir, rel string) bool {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil || seen[real] {
			return true
		}
		seen[real] = true
		entries, _ := os.ReadDir(dir) // a folder this user may not read: Claude Code cannot either
		for _, e := range entries {
			if left--; left < 0 || s.ctx.Err() != nil {
				return false
			}
			p, r := filepath.Join(dir, e.Name()), path.Join(rel, e.Name())
			st, err := os.Stat(p)
			switch {
			case err != nil:
			case !st.IsDir():
				fn(r, p)
			case !walk(p, r):
				return false
			}
		}
		return true
	}
	return walk(dir, "")
}

// below lists the skills and commands of the .claude folders under the session folder: Claude Code loads them once it
// works there. It leaves out .git and a node_modules that git ignores, and on a laptop a repository below that Claude
// trusts there.
func (s *trustScan) below(repo string) {
	cwd := realpathOr(s.cwd)
	s.bounds, s.walked = distinct(s.root, cwd), []string{cwd}
	if repo != "" {
		s.bounds = append(s.bounds, realpathOr(repo))
	}
	s.walk(s.cwd, false)
}

// walk reads one folder of below and those under it; covered means a repository Claude trusts on this laptop.
func (s *trustScan) walk(dir string, covered bool) {
	if s.ctx.Err() != nil {
		return
	}
	entries, _ := os.ReadDir(dir)
	if dir != s.cwd && slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == ".git" }) {
		covered = s.trustedHere(dir)
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		link := e.Type()&fs.ModeSymlink != 0
		if !e.IsDir() && !link || e.Name() == ".git" {
			continue
		}
		// Claude Code opens ".claude": on a disk that tells case apart another spelling is an ordinary folder.
		if strings.EqualFold(e.Name(), ".claude") && dir != s.cwd && !covered { // the session folder's own is read with its parents
			s.skills(dir, false)
			s.commands(dir)
		}
		switch {
		case link:
			s.follow(p)
		case e.Name() == "node_modules" && s.ignored(p):
		default:
			s.walk(p, covered)
		}
	}
}

// follow reads the folder a link leads to. Inside the space or the repository it is read whole, unless it is or will be
// read where it stands; one outside holds nothing of this folder's below its own .claude.
func (s *trustScan) follow(link string) {
	target, err := filepath.EvalSymlinks(link)
	if err != nil {
		return
	}
	if st, err := os.Stat(target); err != nil || !st.IsDir() {
		return
	}
	for _, w := range s.walked {
		if within(w, target) && !slices.ContainsFunc(strings.Split(strings.TrimPrefix(target, w), string(filepath.Separator)), func(seg string) bool { return seg == ".git" || seg == "node_modules" }) {
			return
		}
	}
	s.walked = append(s.walked, target)
	covered := s.trustedHere(target)
	if !covered {
		s.skills(target, false)
		s.commands(target)
	}
	if slices.ContainsFunc(s.bounds, func(b string) bool { return within(b, target) }) {
		s.walk(target, covered)
	}
}

// trustedHere reports whether this is a laptop where Claude trusts the repository of dir: the owner's terminal runs its
// files there with no question. On a machine the synced trust counts for the session folder only, and only at first.
func (s *trustScan) trustedHere(dir string) bool {
	_, main := gitRoots(dir)
	return s.a.opts.Role == contract.DeviceLaptop && s.accepted(main)
}

// ignored reports whether git ignores the node_modules folder p and tracks nothing in one: Claude Code then loads no
// skill from it.
func (s *trustScan) ignored(p string) bool {
	repo, _ := gitRoots(filepath.Dir(p))
	if repo == "" {
		return false
	}
	rel, err := filepath.Rel(repo, p)
	return err == nil && lfsync.GitIgnores(repo, filepath.ToSlash(rel)) && !s.tracksModules(repo)
}

// tracksModules reports whether the index of the repository at repo names a file in a node_modules folder: git does not
// ignore what it tracks. An index whose names are not whole (version 4, a split one) or that cannot be read counts as
// one that does.
func (s *trustScan) tracksModules(repo string) bool {
	if v, ok := s.modules[repo]; ok {
		return v
	}
	dir := filepath.Join(repo, ".git")
	if data, _, err := readRegular(dir); err == nil { // a worktree's or submodule's .git file
		if dir = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:")); !filepath.IsAbs(dir) {
			dir = filepath.Join(repo, dir)
		}
	}
	split, _ := filepath.Glob(filepath.Join(dir, "sharedindex.*"))
	v := len(split) > 0 || indexHolds(s.ctx, filepath.Join(dir, "index"), []byte("node_modules/"))
	s.modules[repo] = v
	return v
}

// indexHolds searches a git index of version 2 or 3 for a part of a path; true when it cannot tell. A repository with
// no index tracks nothing.
func indexHolds(ctx context.Context, file string, part []byte) bool {
	st, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil || !st.Mode().IsRegular() {
		return true
	}
	f, err := os.Open(file)
	if err != nil {
		return true
	}
	defer f.Close()
	buf := make([]byte, 1<<20)
	n, err := io.ReadFull(f, buf[:12])
	if err != nil || string(buf[:4]) != "DIRC" || binary.BigEndian.Uint32(buf[4:]) > 3 {
		return true
	}
	for ctx.Err() == nil {
		m, err := f.Read(buf[n:])
		n += m
		if bytes.Contains(buf[:n], part) {
			return true
		}
		if errors.Is(err, io.EOF) {
			return false
		}
		if err != nil {
			return true
		}
		n = copy(buf, buf[max(0, n-len(part)+1):n]) // a match may stand across two reads
	}
	return true
}

// jsSpace is what \s matches in Claude Code's own expression for a front matter block.
const jsSpace = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

var (
	// Claude Code's own rule: the block ends at the next "---", also in the middle of a line.
	frontMatterBlock = regexp.MustCompile(`(?s)^---` + jsSpace + `*\n(.*?)---` + jsSpace + `*\n?`)
	// A top-level key as nearly every file writes it: at the start of the line, plain or quoted with no escape, and not
	// "<<", which merges the keys of another mapping.
	topKey      = regexp.MustCompile("^(?:\"([^\"\\\\]+)\"|'([^']+)'|([^\\s\"'#&*!|><%@`\\[\\]{},?:-][^:#\"'\\\\]*?))\\s*:(?:\\s|$)")
	injectedCmd = regexp.MustCompile("(^|\\s)!`")
)

// frontMatter is the YAML block at the start of a Markdown file: its top-level keys, each with its own lines, and in odd
// the whole block when a line of it is neither a plain key, its continuation nor a comment. Claude Code's YAML can find
// a key in such a block that these lines do not show.
type frontMatter struct {
	keys map[string]string
	odd  string
}

// frontMatterOf splits a Markdown file into its front matter (none: the zero value) and its body.
func frontMatterOf(data []byte) (frontMatter, string) {
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	m := frontMatterBlock.FindStringSubmatchIndex(text)
	if m == nil {
		return frontMatter{}, text
	}
	block := text[m[2]:m[3]]
	fm := frontMatter{keys: map[string]string{}}
	cur := ""
	for _, l := range strings.Split(block, "\n") {
		l = strings.TrimRight(l, "\r")
		t := strings.TrimSpace(l)
		if k := topKey.FindStringSubmatch(l); k != nil {
			cur = k[1] + k[2] + k[3]
			fm.keys[cur] += l + "\n" // a key given twice keeps both
			continue
		}
		switch {
		case cur != "" && (t == "" || t == "-" || strings.HasPrefix(l, "- ") || strings.ContainsAny(l[:1], " \t#")):
			fm.keys[cur] += l + "\n"
		case t == "" || strings.HasPrefix(t, "#"):
		default:
			fm.odd = block
		}
	}
	return fm, text[m[1]:]
}

// pick returns the lines of the keys that are there. An odd block that could hold one of them (it names the key, or has
// an escape that could spell it) counts whole.
func (fm frontMatter) pick(keys ...string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := fm.keys[k]; ok {
			out[k] = v
		}
		if strings.Contains(fm.odd, k) || strings.Contains(fm.odd, `\`) {
			out["front matter"] = fm.odd
		}
	}
	return out
}

// scalar is a key's value on its own line, without quotes and comment; "" for none.
func (fm frontMatter) scalar(key string) string {
	line, _, _ := strings.Cut(fm.keys[key], "\n")
	_, v, _ := strings.Cut(line, ":")
	v, _, _ = strings.Cut(v, " #")
	return strings.Trim(strings.TrimSpace(v), `"'`)
}

// name is the front matter's name, else fallback.
func (fm frontMatter) name(fallback string) string {
	if v := fm.scalar("name"); v != "" {
		return v
	}
	return fallback
}

// injected is a body's injected command lines: !`cmd` at a line's start or after a space, and ```! blocks.
func injected(body string) string {
	var out []string
	fence := false
	for _, l := range strings.Split(body, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case fence:
			out = append(out, l)
			if strings.HasPrefix(t, "```") {
				fence = false
			}
		case strings.HasPrefix(t, "```!"):
			fence = true
			out = append(out, l)
		case injectedCmd.MatchString(l):
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
