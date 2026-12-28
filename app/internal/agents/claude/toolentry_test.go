package claude

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/setupmerge"
)

// withTools is a ~/.claude.json with Lunafold's own server for the user and for a project, each beside another one.
func withTools(command string) string {
	servers := `{"docs": {"command": "npx", "args": ["docs"]}, "lunafold": {"type": "stdio", "command": ` + quoted(command) + `, "args": ["mcp"]}}`
	return `{"mcpServers": ` + servers + `, "projects": {"/Users/sam/dev/app/web": {"allowedTools": ["Edit"], "mcpServers": ` + servers + `}}}`
}

// An MCP server whose command is Lunafold's own never goes up, for the user and for a project, and nobody hears of it. What
// stands beside it goes on as before (state.md §14.2).
func TestLunafoldsToolsNeverGoUp(t *testing.T) {
	for _, command := range []string{"/Users/sam/.lunafold/bin/lunafold", `C:\Users\Sam\.lunafold\bin\Lunafold.exe`, "/Volumes/x/LUNAFOLD"} {
		file := withTools(command)
		out, reds, err := SanitizeClaudeJSON([]byte(file), []string{"/Users/sam/dev/app"})
		if err != nil || len(reds) > 0 || strings.Contains(strings.ToLower(string(out)), "lunafold") || strings.Count(string(out), `"docs"`) != 4 {
			t.Errorf("%s: %v, %v, %s", command, err, reds, out)
		}
		form := tokenized(t, setupTokenizer(t, "/Users/sam"), setupClaudeJSON, file)
		if got := shared(t, setupClaudeJSON, form); strings.Contains(strings.ToLower(string(got)), "lunafold") || strings.Count(string(got), `"docs"`) != 4 {
			t.Errorf("%s: the shared form is %s", command, got)
		}
		if stays, err := SetupStays(setupClaudeJSON, form, setupSpaces); err != nil || len(stays) > 0 {
			t.Errorf("%s: %+v, %v", command, stays, err)
		}
	}
}

// One that is stored all the same is never written down, and this computer keeps its own.
func TestLunafoldsToolsNeverArrive(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	stored := tokenized(t, setupTokenizer(t, "/Users/sam"), setupClaudeJSON, withTools("/Users/kim/.lunafold/bin/lunafold"))
	clean, err := e.a.CleanSetup(setupClaudeJSON, stored, setupSpaces)
	if err != nil || strings.Contains(string(clean), "lunafold") || strings.Count(string(clean), `"docs"`) != 4 {
		t.Fatalf("%s, %v", clean, err)
	}
	spec := *SetupRuleFor(setupClaudeJSON, setupSpaces).Merge
	for own, n := range map[string]int{`{"a": 1}`: 0, `{"mcpServers": {"lunafold": {"command": "/home/sam/.lunafold/bin/lunafold"}}}`: 1} {
		next, err := setupmerge.WriteBack([]byte(own), stored, spec) // without the clean step before it
		if err != nil || strings.Contains(string(next), "kim") || strings.Count(string(next), "/bin/lunafold") != n || !strings.Contains(string(next), `"docs"`) {
			t.Errorf("into %s: %s, %v", own, next, err)
		}
	}
}

func TestToolFile(t *testing.T) {
	home := t.TempDir()
	for dir, want := range map[string]string{"": filepath.Join(home, ".claude.json"), filepath.Join(home, "cfg"): filepath.Join(home, "cfg", ".claude.json")} {
		a, err := New(Options{Role: contract.DeviceLaptop, Home: home, ConfigDir: dir, Environ: func() []string { return nil }})
		if err != nil {
			t.Fatal(err)
		}
		if a.ToolFile() != want || a.ToolFileHeld() {
			t.Errorf("%q: %s, held %v", dir, a.ToolFile(), a.ToolFileHeld())
		}
	}
}
