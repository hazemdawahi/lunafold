package claude

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/agents/trust"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Folder trust (agents.md §3.9, D-344). In an SDK session Claude Code treats a folder as trusted for what its files can
// run: the hooks, env block and helper commands of its settings files, a project skill's hooks and allowed-tools, a
// subagent's permission mode, the servers of .mcp.json, which it connects without asking, and the allow rules of a
// settings.local.json that git does not track. FolderTrust lists those, by name and digest, from this device's disk.
// What Claude Code uses only once it trusts the folder itself (the shared file's allow rules and additional folders,
// extra marketplaces, a subagent's hooks and servers, a skill folder's plugin) is listed only where Claude trusts the
// folder here: elsewhere it cannot run, and Lunafold's tap never writes that trust (D-346). Claude Code runs git only in
// a trusted folder, so the repository root is found by reading .git, never by running git. Package trust reads the files.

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
	projects := a.trustedProjects()
	look := func() (contract.FolderTrust, error) {
		l, err := trust.New(ctx, rootAbs, cwdAbs)
		if err != nil {
			return contract.FolderTrust{}, err
		}
		s := &trustScan{List: l, a: a, projects: projects, home: l.Real(a.opts.Home)}
		starts, counts := s.claudeTrusts(s.Cwd)
		s.trusted = counts
		for _, cwd := range distinct(filepath.Clean(cwdAbs), s.Cwd) { // as it is written, and as Claude Code names it
			s.from(cwd, picked == "auto" && !starts)
		}
		s.below()
		return s.Done(starts)
	}
	if uid, gid, ok := a.agentUser(); ok {
		return trust.As(uid, gid, look)
	}
	return look()
}

// from lists the files that a session reads in its folder and in those above it, as cwd names them; auto adds the standing
// instructions.
func (s *trustScan) from(cwd string, auto bool) {
	repos, git := s.Repos(cwd)
	s.settings(s.Cwd, "settings.json", true)
	// Claude Code keeps the local file at the repository root (a worktree's: the main checkout's) and still reads one
	// an earlier version left in the start folder.
	local, top := []string{s.Cwd}, ""
	for _, r := range repos {
		local = append(local, r.Root, r.Main, r.Bare)
	}
	for _, d := range distinct(local...) {
		s.settings(d, "settings.local.json", false)
	}
	for _, d := range s.Up(cwd) {
		s.mcp(d)
	}
	if git != nil {
		top = git.Root
	}
	up := s.upFolders(cwd, top)
	for _, d := range up {
		s.skills(d, true)
		s.commands(d)
		s.agents(d)
	}
	if auto {
		s.instructions(up, cmp.Or(top, s.Cwd))
	}
	for _, r := range repos {
		// A worktree whose root has no folder of one of these kinds uses the main checkout's.
		main := cmp.Or(r.Bare, r.Main)
		lacks := func(kind string) bool {
			return main != r.Root && !s.Finds(filepath.Join(r.Root, ".claude", kind))
		}
		if lacks("skills") {
			s.skills(main, true)
		}
		if lacks("commands") {
			s.commands(main)
		}
		if lacks("agents") {
			s.agents(main)
		}
	}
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
	data, err := ownfile.Read(a.globalConfig)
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
	real := s.Real(dir)
	return real != s.home && (s.projects[dir] || s.projects[real])
}

// claudeTrusts reports whether Claude trusts dir: by its repository root (a worktree's main checkout), whose trust covers the
// repository; outside a repository by the folder or a parent, whose trust covers its subfolders. The nearest .git counts,
// whatever it holds, as for Claude Code. One that only the list finds may be there for Claude or not: then an agent starts on
// Claude's trust when it holds either way, and what counts only with that trust is listed when it holds in one.
func (s *trustScan) claudeTrusts(dir string) (starts, counts bool) {
	starts = true
	trusts := func(ok bool) { starts, counts = starts && ok, counts || ok }
	repos, _ := s.Repos(dir)
	for _, r := range repos {
		if trusts(s.accepted(r.Main) || r.Bare != "" && s.accepted(r.Bare)); r.Sure {
			return starts, counts
		}
	}
	trusts(slices.ContainsFunc(trust.Parents(dir), s.accepted))
	return starts, counts
}

// upFolders are the folders whose skills, commands and subagents Claude Code reads for a session in cwd: cwd and its
// parents up to the repository root; outside a repository up to the home folder, not into it. (The servers of .mcp.json
// it reads in every folder above, home included.)
func (s *trustScan) upFolders(cwd, repo string) []string {
	var out []string
	for _, d := range s.Up(cwd) {
		if repo == "" && d != s.Cwd && d == s.home {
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

type trustScan struct {
	*trust.List
	a        *Adapter
	projects map[string]bool // trustedProjects
	home     string          // the owner's home folder, its real path
	trusted  bool
	bounds   []fs.FileInfo           // below: the folders in which a link is followed
	walked   []fs.FileInfo           // below: the folders read with all that is under them
	repo     *trust.Repo             // below: the session folder's repository, nil where git finds none or fails
	index    func() (bool, []string) // of repo, read once: GitTracksIn of node_modules
}

// ownConfig reports a folder whose .claude is Claude's config folder (CLAUDE_CONFIG_DIR or ~/.claude): the owner's own
// settings and skills, never a project's.
func (s *trustScan) ownConfig(folder string) bool {
	return s.Real(filepath.Join(folder, ".claude")) == s.Real(s.a.opts.ConfigDir)
}

// object parses a JSON object; ok is false for a file that is not one, which Add lists whole under its own name.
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
	data, whole := s.Read(filepath.Join(folder, ".claude", file))
	if len(bytes.TrimSpace(data)) == 0 {
		return
	}
	root, ok := object(data)
	if !ok || !whole {
		s.AddFile(contract.TrustHelpers, folder, ".claude/"+file, data, whole)
		return
	}
	if h, present := root["hooks"]; present && h != nil {
		s.hooks(folder, h)
	}
	if env, ok := root["env"].(map[string]any); ok {
		for k, v := range env {
			if !quietEnv[k] {
				s.Add(contract.TrustEnv, folder, k, v)
			}
		}
	} else if v, present := root["env"]; present && v != nil {
		s.Add(contract.TrustEnv, folder, "env", v)
	}
	for _, k := range helperKeys {
		if v, present := root[k]; present && v != nil {
			s.Add(contract.TrustHelpers, folder, k, v)
		}
	}
	if p, ok := root["enabledPlugins"].(map[string]any); ok {
		for id, on := range p {
			if on != false && on != nil {
				s.Add(contract.TrustPlugins, folder, id, on)
			}
		}
	}
	if v, present := root["autoMemoryDirectory"]; present && v != nil {
		s.Add(contract.TrustApprovals, folder, "autoMemoryDirectory", v)
	}
	if shared && !s.trusted {
		return
	}
	for _, k := range []string{"extraKnownMarketplaces", "additionalMarketplaces"} { // the second is the first's alias
		if m, ok := root[k].(map[string]any); ok {
			for name, v := range m {
				s.Add(contract.TrustPlugins, folder, name, v)
			}
		}
	}
	if sandbox, ok := root["sandbox"].(map[string]any); ok && sandbox["autoAllowBashIfSandboxed"] == true {
		s.Add(contract.TrustApprovals, folder, "sandbox", sandbox)
	}
	perms, _ := root["permissions"].(map[string]any)
	if allow, ok := perms["allow"].([]any); ok {
		for _, r := range allow {
			s.Add(contract.TrustApprovals, folder, ruleName(r), r)
		}
	}
	if dirs, ok := perms["additionalDirectories"].([]any); ok {
		for _, d := range dirs {
			s.Add(contract.TrustApprovals, folder, "folder", d)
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
		s.Add(contract.TrustHooks, folder, "hooks", v)
		return
	}
	for event, groups := range events {
		list, ok := groups.([]any)
		if !ok {
			s.Add(contract.TrustHooks, folder, event, groups)
			continue
		}
		for _, g := range list {
			group, ok := g.(map[string]any)
			handlers, isList := group["hooks"].([]any)
			if !ok || !isList {
				s.Add(contract.TrustHooks, folder, event, g)
				continue
			}
			rest := map[string]any{}
			for k, x := range group {
				if k != "hooks" {
					rest[k] = x
				}
			}
			for _, h := range handlers {
				s.Add(contract.TrustHooks, folder, event, map[string]any{"group": rest, "hook": h})
			}
		}
	}
}

// mcp lists the servers of folder/.mcp.json; a server's headersHelper is part of its digest.
func (s *trustScan) mcp(folder string) {
	data, whole := s.Read(filepath.Join(folder, ".mcp.json"))
	if len(bytes.TrimSpace(data)) == 0 {
		return
	}
	root, ok := object(data)
	if !ok || !whole {
		s.AddFile(contract.TrustMCP, folder, ".mcp.json", data, whole)
		return
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		if v, present := root["mcpServers"]; present && v != nil {
			s.Add(contract.TrustMCP, folder, ".mcp.json", v)
		}
		return
	}
	for name, cfg := range servers {
		s.Add(contract.TrustMCP, folder, name, cfg)
	}
}

// skills lists the skills of folder/.claude, and with up (the session folder and its parents) where Claude trusts the
// folder a skill folder that is a <name>@skills-dir plugin, with every file it holds.
func (s *trustScan) skills(folder string, up bool) {
	if s.ownConfig(folder) {
		return
	}
	dir := s.Real(filepath.Join(folder, ".claude", "skills"))
	for _, e := range s.ReadDir(dir) {
		p := filepath.Join(dir, e.Name())
		if st := s.Stat(p); st == nil || !st.IsDir() {
			continue
		}
		s.skill(folder, filepath.Join(p, "SKILL.md"), e.Name())
		if !up || !s.trusted {
			continue
		}
		if manifest, _ := s.Read(filepath.Join(p, ".claude-plugin", "plugin.json")); manifest == nil {
			continue
		}
		files := map[string]any{}
		if rest := s.Tree(p, func(rel, file string) {
			data, whole := s.Read(file)
			if files[rel] = contract.SHA256Hex(data); !whole {
				files[rel] = string(data) // which no hash is
			}
		}); rest != "" {
			files["..."] = rest
		}
		s.Add(contract.TrustPlugins, folder, e.Name()+"@skills-dir", files)
	}
}

// commands lists the command files of folder/.claude: they have a skill's front matter.
func (s *trustScan) commands(folder string) {
	s.markdown(folder, "commands", contract.TrustSkills, func(name, file string) { s.skill(folder, file, name) })
}

// skill lists a skill or command file whose front matter has hooks or allowed-tools; its injected commands (!`cmd` lines
// and ```! blocks, run when it is used) are part of its digest, since allowed-tools can let them run unasked.
func (s *trustScan) skill(folder, file, name string) {
	data, whole := s.Read(file)
	if !whole {
		s.AddFile(contract.TrustSkills, folder, name, data, whole)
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
	s.Add(contract.TrustSkills, folder, fm.name(name), value)
}

// agents lists the subagents of folder/.claude that set a permission mode which does not ask (Claude Code uses it with
// no trust), and where Claude trusts the folder those with hooks or servers of their own.
func (s *trustScan) agents(folder string) {
	s.markdown(folder, "agents", contract.TrustAgents, func(name, file string) {
		data, whole := s.Read(file)
		if !whole {
			s.AddFile(contract.TrustAgents, folder, name, data, whole)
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
			s.Add(contract.TrustAgents, folder, fm.name(path.Base(name)), value)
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
			if st := s.Stat(filepath.Join(d, f)); st != nil && !st.IsDir() {
				name = f
				break
			}
		}
		if name == "" {
			if s.Tree(filepath.Join(d, ".claude", "rules"), func(rel, _ string) {
				if name == "" && strings.EqualFold(path.Ext(rel), ".md") {
					name = ".claude/rules/" + rel
				}
			}) != "" {
				name = cmp.Or(name, ".claude/rules")
			}
		}
		if name == "" {
			continue
		}
		if rel, err := filepath.Rel(folder, d); err == nil && rel != "." {
			name = path.Join(filepath.ToSlash(rel), name)
		}
		s.Items = append(s.Items, contract.TrustItem{Group: contract.TrustInstructions, Name: name,
			Digest: contract.TrustDigest(contract.TrustInstructions, s.Place(folder), "", nil)})
		return
	}
}

// askingModes are the permissionMode values of a subagent, in lower case, that let it do nothing unasked: Manual and
// Plan ask, Don't ask refuses what would ask, and "" stands for a file with none.
var askingModes = map[string]bool{"": false, "default": true, "manual": true, "plan": true, "dontask": true}

// markdown calls fn for each Markdown file below folder/.claude/<kind>, named by its path without .md. What a folder holds
// past the entries that a list reads is one item of group g.
func (s *trustScan) markdown(folder, kind string, g contract.TrustGroup, fn func(name, file string)) {
	if s.ownConfig(folder) {
		return
	}
	if rest := s.Tree(filepath.Join(folder, ".claude", kind), func(rel, file string) {
		if ext := path.Ext(rel); strings.EqualFold(ext, ".md") {
			fn(strings.TrimSuffix(rel, ext), file)
		}
	}); rest != "" {
		s.AddFile(g, folder, kind+": "+trust.Unread, []byte(rest), false)
	}
}

// below lists the skills and commands of the .claude folders under the session folder: Claude Code loads them once it
// works there. It leaves out .git and a node_modules that git ignores, and on a laptop a repository below that Claude
// trusts there, with its node_modules.
func (s *trustScan) below() {
	top := s.Cwd
	if _, git := s.Repos(s.Cwd); git != nil {
		if top = git.Root; git.Git != "" {
			s.repo = git
			s.index = sync.OnceValues(func() (bool, []string) {
				return lfsync.GitTracksIn(s.Real(git.Git+"/index"), git.Root, "node_modules")
			})
		}
	}
	s.bounds, s.walked = []fs.FileInfo{s.Stat(s.Space), s.Stat(s.Cwd), s.Stat(top)}, []fs.FileInfo{s.Stat(s.Cwd)}
	s.walk(s.Cwd, false)
}

// walk reads one folder of below, by its real path, and those under it; covered means a repository Claude trusts on this
// laptop.
func (s *trustScan) walk(dir string, covered bool) {
	if s.Ended() {
		return
	}
	entries := s.ReadDir(dir)
	if dir != s.Cwd && slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == ".git" }) {
		covered = s.trustedHere(dir)
	}
	if dir != s.Cwd && !covered && s.Has(filepath.Join(dir, ".claude")) { // the session folder's own is read with its parents
		s.skills(dir, false)
		s.commands(dir)
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			s.follow(p)
		case !e.IsDir(), e.Name() == ".git", e.Name() == "node_modules" && (covered || s.ignored(p)):
		default:
			s.walk(p, covered)
		}
	}
}

// follow reads the folder a link leads to. Inside the space or the repository it is read whole, unless it is or will be
// read where it stands; one outside holds nothing of this folder's below its own .claude.
func (s *trustScan) follow(link string) {
	target := s.Real(link)
	if st := s.Stat(target); st == nil || !st.IsDir() {
		return
	}
	// Some disks take NODE_MODULES for node_modules. With no repository none is left out.
	leftOut := func(seg string) bool {
		return strings.EqualFold(seg, ".git") || s.repo != nil && strings.EqualFold(seg, "node_modules")
	}
	if dir, ok := in(s.walked, target); ok && !slices.ContainsFunc(strings.Split(strings.TrimPrefix(target, dir), string(filepath.Separator)), leftOut) {
		return
	}
	covered := s.trustedHere(target)
	if !covered {
		s.skills(target, false)
		s.commands(target)
	}
	if _, ok := in(s.bounds, target); ok {
		s.walked = append(s.walked, s.Stat(target))
		s.walk(target, covered)
	}
}

// in returns the nearest folder at or above p, a real path, that is one of dirs. The disk decides: a path can be spelled in two
// ways, and a disk can have two names.
func in(dirs []fs.FileInfo, p string) (string, bool) {
	for _, d := range trust.Parents(p) {
		if st, err := os.Stat(d); err == nil && slices.ContainsFunc(dirs, func(dir fs.FileInfo) bool { return os.SameFile(dir, st) }) {
			return d, true
		}
	}
	return "", false
}

// trustedHere reports whether this is a laptop where Claude trusts the repository of dir: the owner's terminal runs its
// files there with no question. On a machine the synced trust counts for the session folder only, and only at first.
func (s *trustScan) trustedHere(dir string) bool {
	if s.a.opts.Role != contract.DeviceLaptop {
		return false
	}
	repos, _ := s.Repos(dir)
	starts, _ := s.claudeTrusts(dir)
	return len(repos) > 0 && starts
}

// ignored reports whether git ignores the node_modules folder p: Claude Code then loads no skill from it. Claude Code asks git
// in the session folder, and loads the skill when git fails, as it does in no repository, for a path outside of the session's
// own, and in a submodule.
func (s *trustScan) ignored(p string) bool {
	if s.repo == nil {
		return false
	}
	rel, err := filepath.Rel(s.repo.Root, p)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	rel = filepath.ToSlash(rel)
	tracks, unclear := s.index()
	return !tracks && !slices.ContainsFunc(unclear, func(dir string) bool { return strings.HasPrefix(strings.ToLower(rel)+"/", dir) }) &&
		lfsync.GitIgnores(s.repo.Root, rel)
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
