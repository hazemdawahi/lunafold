// Package codextest runs the published Codex in tests: with no account, in a home folder of its own, and with a scripted model on
// 127.0.0.1 in place of OpenAI's (e2e/codex/model.mjs), which takes the fake: lines of the fake agent. Only the nightly
// workflow does so (.github/workflows/codex.yml): without LUNAFOLD_REAL_CODEX there is no program, and `make test` runs none.
//
// By hand, with a copy so that no node_modules lands in the repository:
//
//	cp -R e2e/codex /tmp/codex && npm ci --prefix /tmp/codex --ignore-scripts
//	cd app && LUNAFOLD_REAL_CODEX=/tmp/codex go test -run 'TestCodexHabits|TestRealCodex' ./cmd/fake-acp-agent/ ./internal/agents/codex/
package codextest

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Program is a published Codex with its ACP adapter.
type Program struct {
	Version string // such as 0.171.0
	Codex   string // the program
	Prefix  string // the npm prefix that holds both
}

// Programs are those in the folders of LUNAFOLD_REAL_CODEX (separated as in PATH), each with the packages of e2e/codex.
func Programs(t testing.TB) (out []Program) {
	t.Helper()
	for _, dir := range filepath.SplitList(os.Getenv("LUNAFOLD_REAL_CODEX")) {
		found, _ := filepath.Glob(filepath.Join(dir, "node_modules", "@openai", "codex-*", "vendor", "*", "bin", "codex"))
		if len(found) != 1 {
			t.Fatalf("LUNAFOLD_REAL_CODEX: %d programs in %s", len(found), dir)
		}
		version, err := exec.Command(found[0], "--version").Output()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, Program{Version: strings.TrimPrefix(strings.TrimSpace(string(version)), "codex-cli "), Codex: found[0], Prefix: dir})
	}
	return out
}

// Model is the scripted model, for as long as the test runs.
type Model struct{ url, requests string }

// StartModel starts it.
func StartModel(t testing.TB) *Model {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	m := &Model{requests: t.TempDir()}
	cmd := exec.Command("node", filepath.Join(filepath.Dir(here), "../../../../../e2e/codex/model.mjs"), m.requests)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe() // the model ends when this closes, also when the test is killed
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("the scripted model did not start: %v", err)
	}
	m.url = strings.TrimSpace(line)
	return m
}

// Settings writes the config.toml of a Codex home that asks this model and no other.
func (m *Model) Settings(t testing.TB, home string) {
	t.Helper()
	conf := fmt.Sprintf(`model = "gpt-6-luna"
model_provider = "standin"
model_reasoning_effort = "low"
check_for_update_on_startup = false
[analytics]
enabled = false
[feedback]
enabled = false
[features]
apps = false
plugins = false
[model_providers.standin]
name = "standin"
base_url = "%s/v1"
wire_api = "responses"
requires_openai_auth = false
supports_websockets = false
`, m.url)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Offline is the environment in which nothing but this computer can be reached.
func Offline() []string {
	return []string{"HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "NO_PROXY=127.0.0.1"}
}

// Requests are the bodies of what the model was asked so far, the first one first.
func (m *Model) Requests(t testing.TB) (out []string) {
	t.Helper()
	for n := 1; ; n++ {
		raw, err := os.ReadFile(filepath.Join(m.requests, fmt.Sprintf("%d.json", n)))
		if os.IsNotExist(err) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(raw))
	}
}
