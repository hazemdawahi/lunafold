//go:build !windows

package setup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/codex/codextest"
)

// testServer is a home of the published Codex on a server, after the owner's setup arrived there.
type testServer struct {
	*testing.T
	program   codextest.Program
	home, cwd string
}

func (s testServer) codex(args ...string) string {
	s.Helper()
	cmd := exec.CommandContext(s.Context(), s.program.Codex, args...)
	cmd.Dir = s.cwd
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + filepath.Dir(s.home), "CODEX_HOME=" + s.home}, codextest.Offline()...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.Fatalf("codex %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// arrives puts one file of the owner's on the server: cleaned on his computer, then joined with what stands there.
func (s testServer) arrives(lp, own string) {
	s.Helper()
	synced, _, err := Sanitize(lp, []byte(own))
	if err != nil {
		s.Fatal(err)
	}
	path, ok := Place(filepath.Dir(s.home), s.home, lp)
	if !ok {
		s.Fatalf("%s has no place", lp)
	}
	local, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		s.Fatal(err)
	}
	joined, err := Merge(lp, synced, local, []byte{})
	if err != nil {
		s.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.Fatal(err)
	}
	if err := os.WriteFile(path, joined, 0o600); err != nil {
		s.Fatal(err)
	}
}

// The published Codex takes what this package makes: it lists the MCP servers of both sides, asks the model as the
// owner's settings say, and obeys a rule of his and one of the server's (codextest says how to run this).
func TestRealCodexSetup(t *testing.T) {
	programs := codextest.Programs(t)
	if len(programs) == 0 {
		t.Skip("LUNAFOLD_REAL_CODEX names no published Codex")
	}
	for _, p := range programs {
		t.Run("codex "+p.Version, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			s := testServer{T: t, program: p, home: filepath.Join(dir, ".codex"), cwd: filepath.Join(dir, "app")}
			if err := os.MkdirAll(s.cwd, 0o755); err != nil {
				t.Fatal(err)
			}
			model := codextest.StartModel(t)
			model.Settings(t, s.home) // the server's own part: the scripted model, and a rule and a server of MCP
			conf := filepath.Join(s.home, "config.toml")
			own, err := os.ReadFile(conf)
			if err != nil {
				t.Fatal(err)
			}
			own = append(own, "[mcp_servers.here]\ncommand = \"true\"\nenabled = false\n"...)
			if err := os.WriteFile(conf, own, 0o600); err != nil {
				t.Fatal(err)
			}
			rules := filepath.Join(s.home, "rules", "default.rules")
			if err := os.MkdirAll(filepath.Dir(rules), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(rules, []byte("prefix_rule(pattern=[\"touch\", \"server\"], decision=\"forbidden\")\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			s.arrives("config/config.toml", `model = "gpt-6-luna"
model_reasoning_effort = "high"
approval_policy = "never"
notify = ["say", "done"]
[mcp_servers.docs]
enabled = false
url = "https://docs.example.com/mcp"
http_headers = { Authorization = "Bearer abcdefghijklmnop0123456789" }
`)
			s.arrives("config/rules/default.rules", "prefix_rule(pattern=[\"touch\", \"owner\"], decision=\"forbidden\")\n")

			var servers []struct{ Name string }
			if err := json.Unmarshal([]byte(s.codex("mcp", "list", "--json")), &servers); err != nil {
				t.Fatal(err)
			}
			names := map[string]bool{}
			for _, one := range servers {
				names[one.Name] = true
			}
			if len(names) != 2 || !names["docs"] || !names["here"] {
				t.Errorf("servers of MCP: %v", names)
			}

			s.codex("exec", "--skip-git-repo-check", "--sandbox", "workspace-write", "fake:run touch owner\nfake:run touch server\nfake:run touch free\nfake:echo done")
			asked := model.Requests(t)
			if len(asked) != 4 || !strings.Contains(asked[0], `"effort":"high"`) {
				t.Fatalf("%d requests, want 4 with the effort that the owner chose", len(asked))
			}
			last := asked[len(asked)-1]
			if strings.Contains(last, "abcdefghijklmnop0123456789") {
				t.Error("the header's value reached the server")
			}
			for name, want := range map[string]bool{"owner": false, "server": false, "free": true} {
				if _, err := os.Stat(filepath.Join(s.cwd, name)); (err == nil) != want {
					t.Errorf("touch %s ran: %v, want %v\n%s", name, err == nil, want, last)
				}
			}
		})
	}
}
