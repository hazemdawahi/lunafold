package login

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/codex/codextest"
)

// testShape is a part of the schema that the published Codex writes of its app server.
type testShape struct {
	Enum        []string
	OneOf       []testShape
	Properties  map[string]testShape
	Definitions map[string]testShape
}

// names are the words that a value may have, in one list or one by one.
func (s testShape) names() (out []string) {
	out = append(out, s.Enum...)
	for _, one := range s.OneOf {
		out = append(out, one.names()...)
	}
	return out
}

// kind is the variant whose "type" is this one.
func (s testShape) kind(name string) testShape {
	for _, one := range s.OneOf {
		if slices.Equal(one.Properties["type"].Enum, []string{name}) {
			return one
		}
	}
	return testShape{}
}

// Every message and field of the sign-in stands in the schema of the published Codex, which it writes without a network and
// without an account (codextest says how to run this).
func TestRealCodexSignInWords(t *testing.T) {
	programs := codextest.Programs(t)
	if len(programs) == 0 {
		t.Skip("LUNAFOLD_REAL_CODEX names no published Codex")
	}
	for _, p := range programs {
		t.Run("codex "+p.Version, func(t *testing.T) {
			dir := t.TempDir()
			home, out := filepath.Join(dir, "home"), filepath.Join(dir, "schema")
			if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), p.Codex, "app-server", "generate-json-schema", "--out", out)
			cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + filepath.Join(home, ".codex")}, codextest.Offline()...)
			if said, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, said)
			}
			text := func(name string) string {
				raw, err := os.ReadFile(filepath.Join(out, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(raw)
			}
			read := func(name string) (s testShape) {
				if err := json.Unmarshal([]byte(text(name)), &s); err != nil {
					t.Fatal(name, err)
				}
				return s
			}
			has := func(what string, s testShape, fields ...string) {
				t.Helper()
				for _, f := range fields {
					if _, ok := s.Properties[f]; !ok {
						t.Errorf("%s has no %q", what, f)
					}
				}
			}
			for file, methods := range map[string][]string{"ClientRequest.json": {"initialize", "account/login/start", "account/login/cancel"}, "ServerNotification.json": {newsCompleted, newsUpdated}} {
				for _, m := range methods {
					if !strings.Contains(text(file), `"`+m+`"`) {
						t.Errorf("no message %q", m)
					}
				}
			}
			s := read("v1/InitializeParams.json")
			has("initialize", s, "clientInfo", "capabilities")
			has("clientInfo", s.Definitions["ClientInfo"], "name", "title", "version")
			has("capabilities", s.Definitions["InitializeCapabilities"], "experimentalApi")
			s = read("v2/LoginAccountParams.json")
			has("the start by the browser", s.kind("chatgpt"), "type")
			has("the start by a code", s.kind("chatgptDeviceCode"), "type")
			s = read("v2/LoginAccountResponse.json")
			has("the answer for the browser", s.kind("chatgpt"), "loginId", "authUrl")
			has("the answer for a code", s.kind("chatgptDeviceCode"), "loginId", "verificationUrl", "userCode")
			s = read("v2/CancelLoginAccountParams.json")
			has("the cancel", s, "loginId")
			s = read("v2/AccountLoginCompletedNotification.json")
			has(newsCompleted, s, "loginId", "success", "error")
			s = read("v2/AccountUpdatedNotification.json")
			has(newsUpdated, s, "authMode")
			if !slices.Contains(s.Definitions["AuthMode"].names(), "chatgpt") {
				t.Errorf("%s: authMode is never chatgpt", newsUpdated)
			}
		})
	}
}
