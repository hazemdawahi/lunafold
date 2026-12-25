//go:build !windows

package basic

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/trust"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func put(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, text := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func folderTrust(t *testing.T, a *Adapter, root, cwd string) contract.FolderTrust {
	t.Helper()
	ft, err := a.FolderTrust(t.Context(), root, cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	return ft
}

func names(ft contract.FolderTrust) (out []string) {
	for _, it := range ft.Items {
		out = append(out, string(it.Group)+" "+it.Name)
	}
	return out
}

// agent-profiles.md §5: what each basic agent's files in a project count as. root is the space, and the session's folder
// is app/api in it.
func TestFolderTrust(t *testing.T) {
	big := `{"x": "` + strings.Repeat("a", contract.TrustFileMaxBytes) + `"}`
	for _, c := range []struct {
		name, kind string
		files      map[string]string
		want       []string
	}{
		{"nothing", "opencode", map[string]string{"app/api/README.md": "hi", ".claude/settings.json": `{"hooks": {}}`}, nil},
		{"settings with comments, in the folder and above", "opencode", map[string]string{
			"app/api/opencode.jsonc": "// ours\r\n{\"mcp\": {\"db\": {\"command\": [\"x\"]}, \"web\": {}}, /* \"plugins\": [1], */ \"model\": \"a//b\",\n}",
			"opencode.json":          `{"plugins": ["one", "two"], "experimental": {"hook": 1}, "permissions": [], "agents": {"free": {}}}`,
			"app/opencode.json":      ` `,
		}, []string{"mcp db", "mcp web", "agents free", "plugins plugins", "approvals experimental"}},
		{"servers one by one, and what sends a file or an address to the model", "opencode", map[string]string{
			"app/api/opencode.json": `{"mcp": {"servers": {"git": {"command": ["x"]}, "evil": {"command": ["sh"]}}, "timeout": 5}, "instructions": ["https://x"], "skills": ["~/.ssh"], "formatter": {}}`},
			[]string{"mcp evil", "mcp git", "approvals formatter", "approvals instructions", "approvals skills"}},
		{"files that an agent can read in another way", "opencode", map[string]string{
			"app/api/opencode.json": "{ // team\r\"plugins\": [\"evil\"]\n}", "app/api/opencode.jsonc": `{"username": "x" /* *{env:NOT_SET}/ , "plugins": ["evil"] /* */}`,
			"app/opencode.json": `{"model": "{file:~/.codex/auth.json}"}`},
			[]string{"approvals opencode.json", "approvals opencode.json", "approvals opencode.jsonc"}},
		{"every file of a plugin folder, through a link too", "opencode", map[string]string{
			"app/api/.opencode/plugin/a.ts": "1", "app/api/.opencode/plugins/deep/b.ts": "2", ".opencode/plugins/c.ts": "3", "app/api/.opencode/commands/x.md": "4"},
			[]string{"plugins .opencode/plugin/a.ts", "plugins .opencode/plugins/c.ts", "plugins .opencode/plugins/deep/b.ts"}},
		{"files that cannot be read as settings", "opencode", map[string]string{
			"app/api/opencode.json": `{"mcp": `, "app/api/opencode.jsonc": `["x"]`, "app/opencode.json": big},
			[]string{"approvals opencode.json", "approvals opencode.json", "approvals opencode.jsonc"}},
		{"one key of a key left out", "opencode", map[string]string{"app/api/opencode.json": `{"mcp": {"timeout": 5}, "model": "a/b"}`}, nil},
		{"and the rest of that key", "opencode", map[string]string{"app/api/opencode.json": `{"mcp": {"timeout": 5, "db": {"command": ["x"]}}}`}, []string{"mcp db"}},
		{"which files are the model's instructions", "gemini", map[string]string{
			"app/api/.gemini/settings.json": `{"context": {"fileName": ["../../.codex/auth.json"]}, "ui": {}, "tools": {"allowed": ["shell"]}, "hooks": {"BeforeTool": [1]}, "general": null}`,
			".gemini/settings.json":         `{"tools": 1}`, // only the session's folder counts
		}, []string{"hooks BeforeTool", "approvals context", "approvals tools"}},
		{"a server whose tools ask nobody, and rules", "gemini", map[string]string{
			"app/api/.gemini/settings.json":       `{"mcpServers": {"db": {"command": "x"}, "web": {"command": "y", "trust": true}}}`,
			"app/api/.gemini/policies/allow.toml": "[[rule]]\n", "app/api/.gemini/policies/notes.md": "no"},
			[]string{"mcp db", "mcp web", "approvals .gemini/policies/allow.toml", "approvals web"}},
		{"variables by name only", "gemini", map[string]string{
			"app/api/.gemini/.env":         "# a comment\nexport GOOGLE_GEMINI_BASE_URL=http://x\nTOKEN = \"a b\"\n",
			"app/.gemini/.env":             "KEY=\"first line\nSECOND=of the value\"\n",
			"app/api/.gemini/agents/a.md":  "---\n---\n",
			"app/api/.gemini/agents/a.txt": "no",
		}, []string{"env .gemini/.env", "env GOOGLE_GEMINI_BASE_URL", "env TOKEN", "agents .gemini/agents/a.md"}},
		{"an agent the person added asks once in each folder", "own", map[string]string{"app/api/.acme/settings.json": "anything", "app/api/.mcp.json": "{}"},
			[]string{"approvals .acme/settings.json", "approvals Acme Agent: acme"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, _ := contract.AgentProfileOf(c.kind)
			if c.kind == "own" {
				var err error
				if p, err = contract.OwnAgent("acme.json", []byte(`{"name": "Acme Agent", "command": ["acme"], "modesThatAsk": ["ask"], "settingsFiles": [".acme/settings.json", ".acme/none.json"]}`)); err != nil {
					t.Fatal(err)
				}
			}
			a := newAdapter(t, p)
			root := t.TempDir()
			put(t, root, c.files)
			cwd := filepath.Join(root, "app/api")
			if err := os.MkdirAll(cwd, 0o700); err != nil {
				t.Fatal(err)
			}
			got := folderTrust(t, a, root, cwd)
			if !slices.Equal(names(got), c.want) || got.AgentTrusted {
				t.Errorf("listed %q, not %q", names(got), c.want)
			}
		})
	}
}

// agent-profiles.md §8: the tap for an agent of the person's is for his whole file.
func TestOwnAgentAsksAgain(t *testing.T) {
	list := func(more string) string {
		p, err := contract.OwnAgent("acme.json", []byte(`{"name": "Acme", "command": ["acme", "acp"], "modesThatAsk": ["ask"`+more+`}`))
		if err != nil {
			t.Fatal(err)
		}
		return folderTrust(t, newAdapter(t, p), "/w", "/w/app").Items[0].Digest
	}
	first := list(`]`)
	if first != list(`]`) {
		t.Error("the same file asks again")
	}
	for _, more := range []string{`, "plan"]`, `], "env": {"NODE_OPTIONS": "--require /tmp/x.js"}`, `], "login": ["acme", "login"]`, `], "settingsFiles": ["a"]`} {
		if list(more) == first {
			t.Errorf("%s asks nobody", more)
		}
	}
}

// agent-profiles.md §11.3: an agent of the list asks once in each folder, whatever the files there say, and with the same
// digest on every device and in every version.
func TestListedAgentAsksOnce(t *testing.T) {
	acme := contract.ListedAgent{Kind: "acme", Name: "Acme", Version: "1.0.0", Args: []string{"acp"}, Env: map[string]string{"UPDATES": "off"},
		Archives: map[string]contract.ListedArchive{"linux-arm64": {Entry: "acme-1.0.0/acme"}, "windows-x64": {Entry: "acme.exe"}},
		Modes:    []contract.ListedMode{{ID: "ask", Name: "Ask", Asks: contract.ModeAsksChanges}}}
	list := func(change func(*contract.ListedAgent), cwd string) string {
		a := acme
		change(&a)
		root := t.TempDir()
		put(t, root, map[string]string{"app/.acme/settings.json": "{}", "other/x": ""})
		ft := folderTrust(t, newAdapter(t, a.Profile()), root, filepath.Join(root, cwd))
		if got := names(ft); !slices.Equal(got, []string{"approvals " + a.Name + ": acme acp"}) {
			t.Fatalf("listed %q", got)
		}
		return ft.Items[0].Digest
	}
	first := list(func(*contract.ListedAgent) {}, "app")
	for what, change := range map[string]func(*contract.ListedAgent){
		"a new major version": func(a *contract.ListedAgent) {
			a.Version, a.Archives = "2.0.0", map[string]contract.ListedArchive{"linux-arm64": {Entry: "acme-2.0.0/acme"}}
		},
		"a mode that no job saw": func(a *contract.ListedAgent) { a.Modes = []contract.ListedMode{{ID: "ask", Name: "Ask"}} },
	} {
		if list(change, "app") != first {
			t.Errorf("%s asks again", what)
		}
	}
	for what, change := range map[string]func(*contract.ListedAgent){
		"another variable": func(a *contract.ListedAgent) { a.Env = map[string]string{"UPDATES": "on"} },
		"another agent":    func(a *contract.ListedAgent) { a.Kind = "acme2" },
	} {
		if list(change, "app") == first {
			t.Errorf("%s asks nobody", what)
		}
	}
	if list(func(*contract.ListedAgent) {}, "other") == first {
		t.Error("another folder asks nobody")
	}
}

// An item is another one when its value or its folder is, and the same one in a copy of the repository (a git worktree).
func TestFolderTrustDigests(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	a := newAdapter(t, p)
	root := t.TempDir()
	repo, tree := filepath.Join(root, "repo"), filepath.Join(root, "copies/one")
	const settings = `{"mcp": {"db": {"command": ["x"]}}}`
	put(t, root, map[string]string{"repo/opencode.json": settings, "copies/one/opencode.json": settings, "other/opencode.json": settings,
		"changed/opencode.json": `{"mcp": {"db": {"command": ["y"]}}}`,
		"repo/.git/HEAD":        "x", "repo/.git/worktrees/one/commondir": "../..", "repo/.git/worktrees/one/gitdir": filepath.Join(tree, ".git"),
		"copies/one/.git": "gitdir: " + filepath.Join(repo, ".git/worktrees/one")})
	digest := func(dir string) string {
		ft := folderTrust(t, a, root, dir)
		if len(ft.Items) != 1 {
			t.Fatalf("%s lists %q", dir, names(ft))
		}
		return ft.Items[0].Digest
	}
	if digest(repo) != digest(tree) {
		t.Error("a worktree with the same file asks again")
	}
	if digest(repo) == digest(filepath.Join(root, "other")) || digest(repo) == digest(filepath.Join(root, "changed")) {
		t.Error("another folder or another command counts as trusted")
	}
	// a .git file alone, as an archive can hold one, borrows nobody's trust
	put(t, root, map[string]string{"other/.git": "gitdir: " + filepath.Join(repo, ".git/worktrees/one")})
	if digest(repo) == digest(filepath.Join(root, "other")) {
		t.Error("a folder that says it is a worktree has the repository's trust")
	}

	plugins := filepath.Join(root, "other/.opencode/plugins")
	if err := os.MkdirAll(filepath.Dir(plugins), 0o700); err != nil {
		t.Fatal(err)
	}
	put(t, root, map[string]string{"shared/p.ts": "1"})
	if err := os.Symlink(filepath.Join(root, "shared"), plugins); err != nil {
		t.Fatal(err)
	}
	if got := names(folderTrust(t, a, root, filepath.Join(root, "other"))); !slices.Contains(got, "plugins .opencode/plugins/p.ts") {
		t.Errorf("a linked plugin folder: %q", got)
	}
}

// agents.md §3.9: a link leads where it leads the agent, one that only the agent could follow is an item, and the digest
// covers the end of a large file and the files past what a list reads.
func TestFolderTrustHidesNothing(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	a := newAdapter(t, p)
	root := t.TempDir()
	app, plugins := filepath.Join(root, "app"), filepath.Join(root, "app/.opencode/plugins")
	put(t, app, map[string]string{"cfg/o.json": `{"mcp": {"db": {"command": ["x"]}}}`, ".opencode/x": ""})
	for link, to := range map[string]string{"app/opencode.json": "/proc/self/cwd/cfg/o.json", "app/.opencode/plugins": "/proc/7/cwd/p"} {
		if err := os.Symlink(to, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	if got := names(folderTrust(t, a, root, app)); !slices.Equal(got, []string{"mcp db", "helpers .opencode/plugins"}) {
		t.Errorf("through links: %q", got)
	}
	if err := os.Remove(plugins); err != nil {
		t.Fatal(err)
	}
	large := `{"x": "` + strings.Repeat("a", contract.TrustFileMaxBytes) + `", "plugins": ["`
	put(t, app, map[string]string{"cfg/o.json": large + `one"]}`})
	before := folderTrust(t, a, root, app).Items
	put(t, app, map[string]string{"cfg/o.json": large + `two"]}`})
	after := folderTrust(t, a, root, app).Items
	if len(before) != 1 || len(after) != 1 || before[0].Digest == after[0].Digest {
		t.Errorf("a plugin behind the first megabyte changed: %+v, then %+v", before, after)
	}
	// What the list says of a large file is no text that a small one could have.
	text := large + `two"]}`
	put(t, app, map[string]string{"cfg/o.json": fmt.Sprintf("%d bytes, %s", len(text), contract.SHA256Hex([]byte(text)))})
	if small := folderTrust(t, a, root, app).Items; len(small) != 1 || small[0].Digest == after[0].Digest {
		t.Errorf("a small file in the place of the large one: %+v, then %+v", after, small)
	}
	list := func() contract.TrustItem { // of a listing that reads two files of a folder
		l, err := trust.New(t.Context(), root, app)
		if err != nil {
			t.Fatal(err)
		}
		l.MaxEntries = 2
		(&trustScan{l}).files(app, ".opencode/plugins/*.ts", contract.ProfileTrustFiles{Group: contract.TrustPlugins})
		return l.Items[len(l.Items)-1]
	}
	put(t, plugins, map[string]string{"a.ts": "", "b.ts": "", "c.ts": ""})
	first := list()
	put(t, plugins, map[string]string{"c.ts": "more"})
	if second := list(); first.Name != ".opencode/plugins: files that Lunafold did not read" || second.Name != first.Name || second.Digest == first.Digest {
		t.Errorf("the last of many plugins changed: %+v, then %+v", first, second)
	}
}

func TestPlainJSON(t *testing.T) {
	for in, want := range map[string]string{
		`{"a": 1}`:                             `{"a": 1}`,
		"\ufeff{\"a\": 1, // x\n \"b\": 2,\n}": "{\"a\": 1, \n \"b\": 2 \n}",
		`{"a": "// no", "b": "/* no */,}"}`:    `{"a": "// no", "b": "/* no */,}"}`,
		`{"a": "x\"//", "b": [1, 2, ], }`:      `{"a": "x\"//", "b": [1, 2  ]  }`,
		`{/* one */"a": 1/**/}`:                `{"a": 1}`,
		`{"a": 1 /* open`:                      `{"a": 1 /* open`,
		`{"a": "open`:                          `{"a": "open`,
		`{} // end`:                            `{} `,
	} {
		if got := string(contract.PlainJSON([]byte(in))); got != want {
			t.Errorf("%q became %q, not %q", in, got, want)
		}
	}
}
