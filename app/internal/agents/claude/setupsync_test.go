package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The setup lists the hooks folder, and no file that a file manager made.
func TestTheSetupListsHooksAndNoJunk(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	cfg := e.a.opts.ConfigDir
	for _, rel := range []string{"hooks/check.sh", "hooks/lib/a.py", "agents/a.md", "agents/.DS_Store", "skills/pdf/SKILL.md", "skills/pdf/._SKILL.md",
		"skills/Thumbs.db", "commands/desktop.ini"} {
		writeFile(t, filepath.Join(cfg, filepath.FromSlash(rel)), "x")
	}
	files, err := e.a.SharedAndConfigMap(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range files {
		if f.DevicePath != "" {
			got = append(got, f.LogicalPath)
			if dp, ok := e.a.SharedDevicePath(f.LogicalPath, nil); !ok || dp != f.DevicePath {
				t.Errorf("%s is placed at %q, and lies at %q", f.LogicalPath, dp, f.DevicePath)
			}
		}
	}
	slices.Sort(got)
	want := []string{"config/agents/a.md", "config/hooks/check.sh", "config/hooks/lib/a.py", "config/skills/pdf/SKILL.md"}
	if !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
}

// Only the tool list of a computer has a place here.
func TestWhereTheListsOfAComputerGo(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	dir := filepath.Join(e.a.opts.LunafoldDir, filepath.FromSlash(contract.ToolListsDir))
	if dp, ok := e.a.SharedDevicePath("config/devices/dev_1/manifest.json", nil); !ok || dp != filepath.Join(dir, "dev_1.json") {
		t.Errorf("the tool list goes to %q, %v", dp, ok)
	}
	for _, lp := range []string{"config/devices/dev_1/skipped.json", "config/devices/dev_1/redactions.json", "config/devices/dev_1", "config/devices/../manifest.json"} {
		if dp, ok := e.a.SharedDevicePath(lp, nil); ok {
			t.Errorf("%s goes to %q", lp, dp)
		}
	}
}

// A list says where each tool comes from, and a server installs the highest version of what any computer has.
func TestTheToolsOfAllComputers(t *testing.T) {
	list := func(claude, node string, tools ...string) []byte {
		m := ToolManifest{ClaudeCodeVersion: claude}
		m.Node.Version = node
		for _, tool := range tools {
			name, version, _ := strings.Cut(tool, " ")
			m.NpmGlobals = append(m.NpmGlobals, NpmGlobal{Name: name, Version: version, Source: contract.ToolPublic})
		}
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	e := newEnv(t, contract.DeviceMachine, nil)
	names := func(m ToolManifest) (out []string) {
		for _, g := range m.NpmGlobals {
			out = append(out, g.Name+" "+g.Version)
		}
		return out
	}
	want := []string{"@scope/a 1.0.0", "bun 1.10.0", "typescript 5.7.0"}
	lists := [][]byte{list("2.1.9", "22.1.0", "bun 1.9.0", "typescript 5.7.0"), list("2.1.10", "20.0.0", "bun 1.10.0", "@scope/a 1.0.0"), []byte("no list")}
	data, err := e.a.AllTools(lists)
	if err != nil {
		t.Fatal(err)
	}
	var all ToolManifest
	if err := json.Unmarshal(data, &all); err != nil || !slices.Equal(names(all), want) || all.ClaudeCodeVersion != "2.1.10" || all.Node.Version != "22.1.0" ||
		all.NpmGlobals[0].Source != contract.ToolPublic {
		t.Errorf("all tools: %s (%v)", data, err)
	}
	// git's author is the one of the newest list that names one.
	author := func(name string, at int64) []byte {
		data, err := json.Marshal(ToolManifest{GeneratedAt: at, Git: &contract.GitAuthor{Name: name, Email: "a@example.com"}})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if m := allTools([][]byte{author("Ada", 10), author("Bea", 20), list("2.1.9", "22.1.0"), author("Old", 5)}, 30); m.Git == nil || m.Git.Name != "Bea" {
		t.Errorf("the author of all lists: %+v", m.Git)
	}

	old := filepath.Join(e.a.opts.LunafoldDir, "tooling", "manifest.json")
	writeFile(t, old, string(list("2.1.9", "22.1.0", "old 1.0.0")))
	if m, ok := e.a.toolLists(); !ok || !slices.Equal(names(m), []string{"old 1.0.0"}) {
		t.Errorf("a hub with one list: %v, %v", m, ok)
	}
	for i, data := range lists {
		writeFile(t, filepath.Join(e.a.opts.LunafoldDir, filepath.FromSlash(contract.ToolListsDir), fmt.Sprintf("dev_%d.json", i)), string(data))
	}
	if m, ok := e.a.toolLists(); !ok || !slices.Equal(names(m), want) {
		t.Errorf("a hub with the list of each computer: %v, %v", names(m), ok)
	}
}

func TestAToolListNamesTheSource(t *testing.T) {
	root := filepath.Join(t.TempDir(), "lib", "node_modules")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	binDir, _ := fakeTools(t, root)
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + pathWith(binDir)})
	e.a.opts.Executable = programIn(binDir, "claude")
	e.a.opts.ToolSource = func(_ context.Context, name, version string) contract.ToolSource {
		if name == "typescript" && version == "5.6.3" {
			return contract.ToolPublic
		}
		return ""
	}
	m, _, err := e.a.BuildManifest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range m.NpmGlobals {
		if want := map[string]contract.ToolSource{"typescript": contract.ToolPublic}[g.Name]; g.Source != want {
			t.Errorf("%s comes from %q, want %q", g.Name, g.Source, want)
		}
	}
}

// Only a Claude Code that writes back what it read at its start keeps ~/.claude.json from being written.
func TestWhoHoldsClaudesOwnFile(t *testing.T) {
	for version, held := range map[string]bool{"2.1.258": true, "2.1.259": false, "2.2.0": false, "": false} {
		e := newEnv(t, contract.DeviceLaptop, nil)
		writeFile(t, filepath.Join(e.a.opts.ConfigDir, "sessions", fmt.Sprintf("%d.json", os.Getpid())),
			fmt.Sprintf(`{"pid":%d,"sessionId":"0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b","cwd":"/x","version":%q}`, os.Getpid(), version))
		if got := e.a.SetupHeld("config/claude.json"); got != held {
			t.Errorf("Claude Code %q holds the file: %v, want %v (%+v)", version, got, held, e.a.LiveSessions())
		}
		if e.a.SetupHeld("config/settings.json") {
			t.Errorf("Claude Code %q holds settings.json", version)
		}
	}
	if e := newEnv(t, contract.DeviceLaptop, nil); e.a.SetupHeld("config/claude.json") {
		t.Error("nothing runs, and the file is held")
	}
}

// The last look at what leaves: a clean form is itself, byte for byte, also with a project of another computer.
func TestCleanSetup(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	const project = `{"projects":{"@@LF_SPACE:spc_other@@/x":{"allowedTools":["Bash(ls)"]}},"mcpServers":{"docs":{"command":"npx","args":["-y","docs-mcp"]}}}`
	for lp, form := range map[string]string{"config/CLAUDE.md": "any text\n", "config/settings.json": `{"model":"opus"}`, "config/claude.json": project} {
		got, err := e.a.CleanSetup(lp, []byte(form), []string{"spc_app"})
		if err != nil || string(got) != form {
			t.Errorf("%s: %s, %v; want it as it was", lp, got, err)
		}
	}
	key := "sk-ant-api03-" + strings.Repeat("a", 40)
	for lp, form := range map[string]string{"config/settings.json": `{"model":"opus","apiKeyHelper":"x","env":{"ANTHROPIC_API_KEY":"` + key + `"}}`,
		"config/claude.json": `{"oauthAccount":{"accessToken":"` + key + `"},"mcpServers":{"docs":{"command":"npx","env":{"DOCS_API_KEY":"` + key + `"}}}}`} {
		got, err := e.a.CleanSetup(lp, []byte(form), nil)
		if err != nil || strings.Contains(string(got), key) || string(got) == form {
			t.Errorf("%s: %s, %v", lp, got, err)
		}
	}
}
