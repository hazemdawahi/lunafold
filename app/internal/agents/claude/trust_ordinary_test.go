package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// An ordinary project keeps its list, to the digest: what the owner trusted once is not asked again after an update. The
// lists here were made by the code from before D-886.
func TestFolderTrustOfOrdinaryProjectsStaysTheSame(t *testing.T) {
	const (
		hook   = `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "./run.sh"}]}]}}`
		server = `{"mcpServers": {"db": {"command": "npx", "args": ["db"]}}}`
		free   = "---\nname: free\npermissionMode: acceptEdits\nhooks:\n  Stop: []\n---\nWork.\n"
	)
	type session struct{ space, cwd, picked string }
	for name, c := range map[string]struct {
		prepare func(t *testing.T, e *testEnv) session
		want    []string
	}{
		"a folder with settings and servers": {func(t *testing.T, e *testEnv) session {
			writeFile(t, filepath.Join(e.space, ".claude", "settings.json"), settingsWithEverything)
			writeFile(t, filepath.Join(e.space, ".claude", "settings.local.json"), `{"permissions": {"allow": ["Bash(npm test)", "WebFetch"]}, "env": {"LOCAL": "1"}}`)
			writeFile(t, filepath.Join(e.space, ".mcp.json"), server)
			return session{e.space, e.space, ""}
		}, []string{"trusted by Claude: false", "hooks PreToolUse 262f5b68ba972210", "hooks PreToolUse f778b77a334036bf", "hooks SessionStart d7d9ac9f4d300030", "mcp db de41803b37fedf1c", "helpers apiKeyHelper 7fc7a74eb4fee456", "env ANTHROPIC_BASE_URL f5a3be9e91fa6e68", "env DEBUG 8a225b24f89e23c5", "env LOCAL 1d4e2d05ba987755", "plugins lint@team 4faa053b633e7bdd", "approvals Bash 3946544e2302cf6e", "approvals WebFetch 66895b0de0a5a414"}},
		"a repository, from a folder below its root": {func(t *testing.T, e *testEnv) session {
			web := filepath.Join(e.space, "packages", "web")
			repository(t, e.space)
			writeFile(t, filepath.Join(e.space, ".claude", "skills", "deploy", "SKILL.md"), "---\nname: deploy\nallowed-tools:\n- Bash(./deploy.sh *)\n---\nRun it: !`./deploy.sh`\n")
			writeFile(t, filepath.Join(e.space, ".claude", "commands", "ops", "release.md"), "---\nallowed-tools: Bash(git tag *)\n---\nTag it.\n")
			writeFile(t, filepath.Join(e.space, ".claude", "commands", "plain.md"), "Say hello.\n")
			writeFile(t, filepath.Join(e.space, ".claude", "agents", "free.md"), free)
			writeFile(t, filepath.Join(e.space, ".claude", "settings.local.json"), `{"permissions": {"allow": ["Edit"]}}`)
			writeFile(t, filepath.Join(e.space, ".mcp.json"), server)
			writeFile(t, filepath.Join(e.home, ".mcp.json"), `{"mcpServers": {"home": {"command": "h"}}}`)
			writeFile(t, filepath.Join(web, ".claude", "settings.json"), hook)
			writeFile(t, filepath.Join(web, "src", ".claude", "skills", "lint", "SKILL.md"), "---\nhooks:\n  Stop: []\n---\nLint.\n")
			writeFile(t, filepath.Join(filepath.Dir(e.space), ".claude", "skills", "above", "SKILL.md"), bashSkill)
			return session{e.space, web, ""}
		}, []string{"trusted by Claude: false", "hooks SessionStart b2770b5574ab406b", "mcp db de41803b37fedf1c", "mcp home 02e4a70299569a2d", "skills deploy 8219d4995b55d7cb", "skills lint 5d3b2495f04d49d0", "skills ops/release 7e04326620db9613", "agents free bf08edacdca398dc", "approvals Edit 7a07b5c7b965cb38"}},
		"a monorepo with linked commands and an ignored node_modules": {func(t *testing.T, e *testEnv) session {
			repository(t, e.space)
			writeFile(t, filepath.Join(e.space, ".git", "index"), index("package.json"))
			writeFile(t, filepath.Join(e.space, ".gitignore"), "/dist\nnode_modules/\n")
			writeFile(t, filepath.Join(e.space, "shared", "check.md"), bashSkill)
			for _, p := range []string{"api", "web"} {
				symlink(t, "../../../shared", filepath.Join(e.space, "packages", p, ".claude", "commands"))
				writeFile(t, filepath.Join(e.space, "packages", p, ".claude", "skills", p, "SKILL.md"), "---\nallowed-tools: Read\n---\nGo.\n")
				writeFile(t, filepath.Join(e.space, "packages", p, "node_modules", "dep", ".claude", "skills", "dep", "SKILL.md"), bashSkill)
			}
			return session{e.space, e.space, ""}
		}, []string{"trusted by Claude: false", "skills api 51d073a849901f3a", "skills web 5a293b61bc52f2f4", "skills x ae9e19cf329533be", "skills x fbe9b4da52d203f1"}},
		"a worktree with settings of its own": {func(t *testing.T, e *testEnv) session {
			wt := filepath.Join(e.home, "dev", "app-wt")
			worktree(t, e.space, wt)
			writeFile(t, filepath.Join(e.space, ".claude", "skills", "x", "SKILL.md"), bashSkill)
			writeFile(t, filepath.Join(e.space, ".claude", "settings.local.json"), `{"env": {"MAIN": "1"}}`)
			writeFile(t, filepath.Join(wt, ".claude", "settings.json"), hook)
			writeFile(t, filepath.Join(wt, ".claude", "agents", "free.md"), free)
			return session{filepath.Join(e.home, "dev"), wt, ""}
		}, []string{"trusted by Claude: false", "hooks SessionStart de690a001b0c9714", "env MAIN 3053c6f1aa03f1c4", "skills x 035bae9fb5afef80", "agents free 8f6501236edb067d"}},
		"a submodule": {func(t *testing.T, e *testEnv) session {
			sub := filepath.Join(e.space, "libs", "sub")
			repository(t, e.space)
			repository(t, filepath.Join(e.home, "made"))
			if err := os.MkdirAll(filepath.Join(e.space, ".git", "modules"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(e.home, "made", ".git"), filepath.Join(e.space, ".git", "modules", "sub")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(sub, ".git"), "gitdir: ../../.git/modules/sub\n")
			writeFile(t, filepath.Join(sub, ".claude", "settings.json"), hook)
			writeFile(t, filepath.Join(sub, ".claude", "commands", "x.md"), bashSkill)
			writeFile(t, filepath.Join(e.space, ".claude", "commands", "above.md"), bashSkill)
			writeFile(t, filepath.Join(e.space, ".mcp.json"), server)
			return session{e.space, sub, ""}
		}, []string{"trusted by Claude: false", "hooks SessionStart 86f4cb91099c4707", "mcp db de41803b37fedf1c", "skills x 05ca30e241a3acec"}},
		"a clone below the session folder": {func(t *testing.T, e *testEnv) session {
			tool := filepath.Join(e.space, "vendor", "tool")
			repository(t, e.space)
			repository(t, tool)
			writeFile(t, filepath.Join(e.space, ".claude", "settings.json"), hook)
			writeFile(t, filepath.Join(tool, ".claude", "settings.json"), hook)
			writeFile(t, filepath.Join(tool, "pkg", ".claude", "commands", "y.md"), bashSkill)
			return session{e.space, e.space, ""}
		}, []string{"trusted by Claude: false", "hooks SessionStart d4245734e97b53f6", "skills x 745c79c95b82544a"}},
		"links to a program's output, to system files, to nothing and in a circle": {func(t *testing.T, e *testEnv) session {
			writeFile(t, filepath.Join(e.space, ".claude", "settings.json"), hook)
			writeFile(t, filepath.Join(e.space, "AGENTS.md"), "Run make.\n")
			writeFile(t, filepath.Join(e.space, "tools", "x", "SKILL.md"), bashSkill)
			writeFile(t, filepath.Join(e.home, "other", "notes.md"), "x")
			for link, to := range map[string]string{
				"CLAUDE.md": "AGENTS.md", ".claude/skills/x": "../../tools/x", "logs/access.log": "/dev/stdout", "logs/error.log": "/proc/self/fd/2",
				"image/etc/mtab": "/proc/self/mounts", "image/dev/fd": "/proc/self/fd", "image/dev/stdin": "/proc/self/fd/0", "image/exe": "/proc/self/exe",
				"gone": "nowhere/at/all", "ring": "ring", "one": "two", "two": "one", "up": "..", "deep/loop": "../deep", "other": filepath.Join(e.home, "other"),
			} {
				symlink(t, to, filepath.Join(e.space, filepath.FromSlash(link)))
			}
			return session{e.space, e.space, ""}
		}, []string{"trusted by Claude: false", "hooks SessionStart d4245734e97b53f6", "skills x 0641350701631e44"}},
		"a folder that Claude trusts, with a plugin in a skill folder": {func(t *testing.T, e *testEnv) session {
			kit := filepath.Join(e.space, ".claude", "skills", "kit")
			writeFile(t, filepath.Join(e.space, ".claude", "settings.json"), settingsWithEverything)
			writeFile(t, filepath.Join(e.space, ".claude", "agents", "review", "critic.md"), "---\nname: critic\nmcpServers:\n  - github\n---\nReview.\n")
			writeFile(t, filepath.Join(kit, ".claude-plugin", "plugin.json"), `{"name": "kit"}`)
			writeFile(t, filepath.Join(kit, "hooks", "hooks.json"), `{"hooks": {}}`)
			writeFile(t, filepath.Join(kit, "node_modules", "dep", "index.js"), "module.exports = 1\n")
			writeFile(t, filepath.Join(e.space, "bin", "server"), "\x7fELF")
			symlink(t, "../../../bin", filepath.Join(kit, "bin"))
			symlink(t, "gone", filepath.Join(kit, "gone"))
			trustClaude(t, e.a.GlobalConfigPath(), e.space)
			return session{e.space, e.space, ""}
		}, []string{"trusted by Claude: true", "hooks PreToolUse 262f5b68ba972210", "hooks PreToolUse f778b77a334036bf", "hooks SessionStart d7d9ac9f4d300030", "helpers apiKeyHelper 7fc7a74eb4fee456", "env ANTHROPIC_BASE_URL f5a3be9e91fa6e68", "env DEBUG 8a225b24f89e23c5", "agents critic ec4b75e096abb5b6", "plugins kit@skills-dir 33a36a13262d01fb", "plugins lint@team 4faa053b633e7bdd", "plugins team d89fc22c594cf410", "approvals Bash 3946544e2302cf6e", "approvals Read 1acc5b9c73040010", "approvals folder 457005653f42c7cc"}},
		"standing instructions, for Auto mode": {func(t *testing.T, e *testEnv) session {
			repository(t, e.space)
			writeFile(t, filepath.Join(e.space, "CLAUDE.md"), "Run make.\n")
			symlink(t, "CLAUDE.md", filepath.Join(e.space, "AGENTS.md"))
			writeFile(t, filepath.Join(e.space, ".claude", "rules", "go.md"), "Run go test.\n")
			writeFile(t, filepath.Join(e.space, "pkg", "main.go"), "package main\n")
			return session{e.space, filepath.Join(e.space, "pkg"), "auto"}
		}, []string{"trusted by Claude: false", "instructions CLAUDE.md 8b83c5cea107a24f"}},
		"a space folder that is a link": {func(t *testing.T, e *testEnv) session {
			disk, link := filepath.Join(e.home, "disk", "app"), filepath.Join(e.home, "dev", "link")
			writeFile(t, filepath.Join(disk, ".claude", "commands", "x.md"), bashSkill)
			writeFile(t, filepath.Join(disk, ".mcp.json"), server)
			writeFile(t, filepath.Join(disk, "api", ".claude", "settings.json"), hook)
			writeFile(t, filepath.Join(disk, "api", "v1", ".claude", "skills", "v1", "SKILL.md"), "---\nallowed-tools: Read\n---\nGo.\n")
			writeFile(t, filepath.Join(e.home, ".mcp.json"), `{"mcpServers": {"home": {"command": "h"}}}`)
			symlink(t, disk, link)
			return session{link, filepath.Join(link, "api"), ""}
		}, []string{"trusted by Claude: false", "hooks SessionStart 803c5ef52ac74703", "mcp db de41803b37fedf1c", "mcp home 02e4a70299569a2d", "skills v1 4d8b249923dcebaf", "skills x 0641350701631e44"}},
		"node_modules that git tracks": {func(t *testing.T, e *testEnv) session {
			repository(t, e.space)
			writeFile(t, filepath.Join(e.space, ".git", "index"), index("node_modules/x/.claude/skills/x/SKILL.md"))
			writeFile(t, filepath.Join(e.space, ".gitignore"), "node_modules/\n")
			writeFile(t, filepath.Join(e.space, "node_modules", "x", ".claude", "skills", "x", "SKILL.md"), bashSkill)
			return session{e.space, e.space, ""}
		}, []string{"trusted by Claude: false", "skills x 67f9d23a9f18b84c"}},
		"files of odd shapes": {func(t *testing.T, e *testEnv) session {
			writeFile(t, filepath.Join(e.space, ".claude", "settings.json"), "// ours\n{}")
			writeFile(t, filepath.Join(e.space, ".claude", "settings.local.json"), "")
			writeFile(t, filepath.Join(e.space, ".mcp.json"), `["x"]`)
			writeFile(t, filepath.Join(e.space, ".claude", "skills", "odd", "SKILL.md"), "---\nname: odd\n<<: *b\nallowed-tools: Bash\n---\nx\n")
			writeFile(t, filepath.Join(e.space, ".claude", "agents", "odd.md"), "---\n{permissionMode: auto}\n---\n")
			writeFile(t, filepath.Join(e.space, ".claude", "commands", "notes.txt"), bashSkill)
			return session{e.space, e.space, ""}
		}, []string{"trusted by Claude: false", "mcp .mcp.json 254fb27ffd70a970", "helpers .claude/settings.json 5791fcd66151ceb7", "skills odd c0f135a2a0665eb7", "agents odd bdb7ced374960d35"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, contract.DeviceLaptop, nil)
			s := c.prepare(t, e)
			ft := folderTrustFor(t, e.a, s.space, s.cwd, s.picked)
			got := []string{fmt.Sprint("trusted by Claude: ", ft.AgentTrusted)}
			for _, it := range ft.Items {
				got = append(got, fmt.Sprintf("%s %s %.16s", it.Group, it.Name, it.Digest))
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("the list is\n%q", got)
			}
		})
	}
}
