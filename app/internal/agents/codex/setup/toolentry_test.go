package setup

import (
	"reflect"
	"strings"
	"testing"
)

const tools = "[mcp_servers.lunafold]\ncommand = '/Users/sam/.lunafold/bin/lunafold'\nargs = [\"mcp\"]\n\n[mcp_servers.lunafold.tools.jobs]\napproval_mode = \"approve\"\n"

// An MCP server whose command is Lunafold's own never goes up, and nobody hears of it (state.md §14.2).
func TestLunafoldsToolsNeverGo(t *testing.T) {
	const docs = "[mcp_servers.docs]\ncommand = \"npx\"\n"
	for _, text := range []string{tools, strings.Replace(tools, "/Users/sam/.lunafold/bin/lunafold", `C:\Users\Sam\.lunafold\bin\Lunafold.EXE`, 1)} {
		got, named := clean(t, docs+text)
		if want := map[string]any{"mcp_servers": map[string]any{"docs": map[string]any{"command": "npx"}}}; !reflect.DeepEqual(got, want) || named != nil {
			t.Errorf("%v, %v", got, named)
		}
	}
	if got, named := clean(t, "[mcp_servers.lunafold]\ncommand = \"/opt/moon/fold\"\n"); len(got) != 1 || named != nil {
		t.Errorf("a person's own server of that name: %v, %v", got, named)
	}
}

// One that is stored all the same does not arrive, and what the server has stays.
func TestLunafoldsToolsNeverArrive(t *testing.T) {
	const own = "[mcp_servers.own]\ncommand = \"own\"\n"
	for _, base := range []string{"", known, known + tools} {
		want := merge(t, configLP, "model = \"a\"\n", own, base)
		if got := merge(t, configLP, "model = \"a\"\n"+tools, own, base); got != want || !strings.Contains(got, "own") {
			t.Errorf("base %q: %s", base, got)
		}
	}
}
