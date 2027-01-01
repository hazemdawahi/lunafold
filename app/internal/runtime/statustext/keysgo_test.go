package statustext

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestKeysGo(t *testing.T) {
	const (
		ssh    = ", and it goes to all your machines. Use SSH or a credential helper instead, then change the password."
		new    = " there instead, so that only the name goes. Then make a new key, since older versions keep this one."
		byName = " instead, so that only the name goes. Then make a new key, since older versions keep this one."
		out    = "Take the key out of the file, and give it by an environment variable. Then make a new key, since older versions keep this one."
		codex  = "~/dev/.codex/config.toml goes to all your machines with a key in it: "
	)
	for _, c := range []struct {
		found [][2]string // path, key path
		want  string
	}{
		{nil, ""},
		{[][2]string{{"shop/.git/config", "remote.origin.url"}}, "A Git address of ~/dev/shop has a password in it" + ssh},
		{[][2]string{{".git/config", "url.url"}}, "A Git address of ~/dev has a password in it" + ssh},
		{[][2]string{{"shop/.git/modules/lib/config", "http.extraheader"}}, "Git's settings of ~/dev/shop have a password in them" + ssh},
		{[][2]string{{"shop/.mcp.json", "/mcpServers/gh/env/GITHUB_TOKEN"}}, "~/dev/shop/.mcp.json goes to all your machines with a key in it: GITHUB_TOKEN. Write ${GITHUB_TOKEN}" + new},
		{[][2]string{{"shop/.mcp.json", "/mcpServers/gh/args/1"}, {"shop/.mcp.json", "/mcpServers/gh/env/A~1B"}},
			"~/dev/shop/.mcp.json goes to all your machines with a key in it: args and 1 more. Write ${API_KEY}" + new},
		{[][2]string{{"opencode.json", "/mcp/a/environment/GH_TOKEN"}}, "~/dev/opencode.json goes to all your machines with a key in it: GH_TOKEN. Write {env:GH_TOKEN}" + new},
		{[][2]string{{".codex/config.toml", "/mcp_servers/a/http_headers/Authorization"}, {"b/.mcp.json", "/x/API_KEY"}, {"c/.git/config", "remote.origin.url"}},
			"~/dev/.codex/config.toml goes to all your machines with a key in it: Authorization. Write env_http_headers = { Authorization = \"API_KEY\" } beside url" + byName + " The same is true of 2 more files."},
		// Codex starts with env_vars beside command alone, and with the other two beside url alone.
		{[][2]string{{".codex/config.toml", "/mcp_servers/a/env/gh_token"}}, codex + "gh_token. Write env_vars = [\"gh_token\"] beside command" + byName},
		{[][2]string{{".codex/config.toml", "/mcp_servers/a/experimental_bearer_token"}}, codex + "experimental_bearer_token. Write bearer_token_env_var = \"API_KEY\" beside url" + byName},
		{[][2]string{{".codex/config.toml", "/mcp_servers/a/args/1"}}, codex + "args. " + out},
		{[][2]string{{".codex/config.toml", "/mcp_servers/a/env/0"}}, codex + "env. " + out},
		{[][2]string{{".codex/config.toml", "/model_providers/a/http_headers/X-Key"}}, codex + "X-Key. " + out},
		{[][2]string{{".codex/config.toml", "mcp_servers.a.line 4"}}, codex + "line 4. " + out},
		{[][2]string{{"opencode (conflict from Air 2026-12-31 100000).json", "/mcp/a/environment/GH_TOKEN"}},
			"~/dev/opencode (conflict from Air 2026-12-31 100000).json goes to all your machines with a key in it: GH_TOKEN. Write {env:GH_TOKEN}" + new},
	} {
		var found []KeyThatGoes
		for _, f := range c.found {
			k, ok := KeyGoes(contract.Warning{Code: contract.WarnProjectFileSecret, Details: map[string]any{"path": f[0], "keyPath": f[1]}},
				func(p string) string { return strings.TrimSuffix("~/dev/"+p, "/") })
			if !ok {
				t.Fatal(f)
			}
			found = append(found, k)
		}
		got := KeysGo(found)
		if got != c.want {
			t.Errorf("%v:\n%s\nwant\n%s", c.found, got, c.want)
		}
		for _, sentence := range strings.Split(got, ". ") {
			if n := len(strings.Fields(sentence)); n > 25 {
				t.Errorf("%d words: %s", n, sentence)
			}
		}
	}
	if _, ok := KeyGoes(contract.Warning{Code: contract.WarnSettingsContainsSecret}, Safe); ok {
		t.Error("a file that waits is said to go")
	}
}
