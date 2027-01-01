package statustext

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestZzWords(t *testing.T) {
	for _, k := range [][2]string{
		{"shop/.codex/config.toml", "mcp_servers.a.\"authorization: basic zmfrztpmywtl"},
		{"shop/.codex/config.toml", "/mcp_servers/a/env/GITHUB_TOKEN"},
		{"shop/.codex/config.toml", "/mcp_servers/a/http_headers/Authorization"},
		{"shop/.codex/config.toml", "/mcp_servers/a/experimental_bearer_token"},
		{"shop/.mcp.json", "/mcpServers/gh/args/1"}, {"shop/.mcp.json", "/mcpServers/a/headers/Authorization"},
		{"shop/.mcp.json", "/mcpServers/a/url"}, {"shop/.gemini/settings.json", "/mcpServers/a/env/X_TOKEN"}, {"shop/.git/config", "http.cookiefile"},
	} {
		g, _ := KeyGoes(contract.Warning{Code: contract.WarnProjectFileSecret, Details: map[string]any{"path": k[0], "keyPath": k[1]}}, func(p string) string { return "~/dev/" + p })
		t.Logf("%s\n   %s", k[1], KeysGo([]KeyThatGoes{g}))
	}
}
