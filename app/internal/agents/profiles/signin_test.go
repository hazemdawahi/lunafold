package profiles

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// agent-profiles.md §2.1: the exit status of the agent's own command or the models that it lists say it, or a key when it
// has no such command.
func TestSignedIn(t *testing.T) {
	const list = "echo %/a-model"
	for _, c := range []struct {
		name, kind, script, env string
		want                    contract.AuthKind // none: signed out
		err                     string
	}{
		{"exit 0", "claude", "echo '{\"authMethod\":\"claude.ai\"}'", "", contract.AuthOther, ""},
		{"exit 0 with a key", "claude", "exit 0", "ANTHROPIC_API_KEY=sk-ant-api03-x", contract.AuthAPIKey, ""},
		{"exit 1", "claude", "exit 1", "", contract.AuthNone, ""},
		{"exit 1 with a key it does not take", "codex", "exit 1", "OPENAI_API_KEY=sk-proj-x", contract.AuthNone, ""},
		{"another exit status", "codex", "exit 2", "", contract.AuthNone, ""},
		{"Node.js is missing", "codex", "echo env: node: No such file >&2; exit 127", "", contract.AuthNone, "exit status 127"},
		{"killed", "codex", "kill -9 $$", "", contract.AuthNone, "signal: killed"},
		{"no model", "opencode", "exit 0", "", contract.AuthNone, ""},
		{"a model", "opencode", strings.Replace(list, "%", "openai", 1), "", contract.AuthOther, ""},
		{"a model of his own settings", "opencode", "printf 'my-server.lan/llama4:70b\\r\\n'", "", contract.AuthOther, ""},
		{"a model with a key", "opencode", strings.Replace(list, "%", "openai", 1), "OPENAI_API_KEY=sk-proj-x", contract.AuthAPIKey, ""},
		{"only a provider that is never used", "opencode", strings.Replace(list, "%", "claude-agent", 1), "", contract.AuthNone, ""},
		{"that provider and another", "opencode", "echo claude-agent/opus; echo openai/a/model", "", contract.AuthOther, ""},
		{"a text", "opencode", "echo 'No models: see https://opencode.ai/docs/models'; echo https://opencode.ai/docs/models", "", contract.AuthNone, ""},
		{"a model and a failure", "opencode", strings.Replace(list, "%", "openai", 1) + "; echo secret-part >&2; exit 1", "", contract.AuthNone, "exit status 1"},
		{"no command and no key", "gemini", "exit 9", "", contract.AuthNone, ""},
		{"no command and a key", "gemini", "exit 9", "GEMINI_API_KEY=x", contract.AuthAPIKey, ""},
		{"no command and an empty key", "gemini", "exit 9", "GEMINI_API_KEY=", contract.AuthNone, ""},
		{"no command and another maker's key", "gemini", "exit 9", "GEMINI_API_KEY=sk-ant-api03-x", contract.AuthNone, ""},
		{"the person's own", "acme", "exit 9", "", contract.AuthOther, ""},
	} {
		t.Run(c.kind+": "+c.name, func(t *testing.T) {
			dir := t.TempDir()
			home, program := homeIn(t, dir), filepath.Join(dir, "agent")
			standIn(t, program, c.script)
			p, ok := contract.AgentProfileOf(c.kind)
			if !ok {
				p = own(t, c.kind)
			}
			st, err := SignedIn(t.Context(), p, []string{program}, []string{home, c.env})
			if st.OK != (c.want != contract.AuthNone) || st.Kind != c.want || st.Agent != p.Kind || st.CheckedAt == 0 {
				t.Errorf("%+v, want %s", st, c.want)
			}
			if b, _ := json.Marshal(st); !strings.Contains(string(b), `"warnings":[]`) {
				t.Errorf("on the wire: %s", b)
			}
			want := ""
			if c.err != "" {
				want = "internal: " + p.Name + " does not say whether it is signed in: " + c.err
			}
			if got := ""; err != nil && err.Error() != want || err == nil && got != want {
				t.Errorf("error %v, want %q", err, want)
			}
		})
	}
	if st, err := SignedIn(t.Context(), shipped(t, "opencode"), nil, nil); st.OK || err == nil {
		t.Errorf("with no program: %+v %v", st, err)
	}
}

// D-470: the token of a plan in a key's variable never reaches an agent, and does not count as a sign-in.
func TestSignedInWithoutPlanTokens(t *testing.T) {
	dir := t.TempDir()
	standIn(t, filepath.Join(dir, "opencode"), `echo "$ANTHROPIC_API_KEY|$OPENAI_API_KEY|$OTHER" > `+filepath.Join(dir, "saw"))
	env := []string{homeIn(t, dir), "ANTHROPIC_API_KEY=sk-ant-oat01-plan", "OPENAI_API_KEY=sk-proj-x", "OTHER=kept"}
	if _, err := SignedIn(t.Context(), shipped(t, "opencode"), []string{filepath.Join(dir, "opencode")}, env); err != nil {
		t.Fatal(err)
	}
	if saw, _ := os.ReadFile(filepath.Join(dir, "saw")); string(saw) != "|sk-proj-x|kept\n" {
		t.Errorf("the agent saw %q", saw)
	}
}
