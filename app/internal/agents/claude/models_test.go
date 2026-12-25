package claude_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// agents.md §3.13: the exact model with its version, and an id in another form keeps its own word.
func TestModelNames(t *testing.T) {
	a := &claude.Adapter{}
	for _, c := range []struct{ value, name, description, want string }{
		{"claude-opus-5-6", "", "", "Opus 5.6"},
		{"claude-haiku-5-5-20261001", "", "", "Haiku 5.5"},
		{"claude-opus-5-6[1m]", "Opus (1M context)", "", "Opus 5.6"},
		{"claude-opus-4-20250514", "", "", "Opus 4"},
		{"us.anthropic.claude-opus-5-6-v1:0", "", "", "Opus 5.6"},
		{"anthropic/claude-sonnet-5.6", "", "", "Sonnet 5.6"},
		{"claude-sonnet-5-6@20261001", "", "", "Sonnet 5.6"},
		{"opus", "Opus 5.6", "For hard, long work", "Opus 5.6"}, // the agent's own name has the version
		{"opus", "Opus", "", "Opus"},                            // and no version is guessed
		{"claude-3-5-sonnet-20241022", "", "", "claude-3-5-sonnet-20241022"},
		{"my-gateway/large", "", "", "my-gateway/large"},
		{"gpt-6.3-astra", "6.3 Astra", "", "6.3 Astra"},
		{"default", "Default (recommended)", "Opus 5.6 with 1M context", "Default (Opus 5.6)"},
		{"default", "Default (recommended)", "claude-opus-5-6[1m]", "Default (Opus 5.6)"},
		{"default", "Default (recommended)", "Opus 5.6", "Default (Opus 5.6)"},
		{"default", "Default (recommended)", "Use the default model", "Default"},
		{"default", "", "", "Default"},
	} {
		if got := a.ModelName(contract.ListedModel{Value: c.value, Name: c.name, Description: c.description}); got != c.want {
			t.Errorf("%s (%s, %s) reads %q, want %q", c.value, c.name, c.description, got, c.want)
		}
	}
}

func TestLastModel(t *testing.T) {
	home := t.TempDir()
	a, err := claude.New(claude.Options{Role: contract.DeviceLaptop, Home: home})
	if err != nil {
		t.Fatal(err)
	}
	const sid = "0198c0de-0000-7000-8000-00000000000a"
	if got := a.LastModel(t.Context(), sid); got != "" {
		t.Errorf("without a transcript: %q", got)
	}
	dir := filepath.Join(home, ".claude", "projects", "-Users-me-dev-demo")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	says := func(model, more string) string {
		return `{"type":"assistant","uuid":"u","sessionId":"` + sid + `","cwd":"/Users/me/dev/demo"` + more + `,"message":{"id":"m","role":"assistant","model":"` + model + `","content":[]}}` + "\n"
	}
	lines := says("claude-sonnet-5-6", "") + says("claude-opus-5-6", "") + says("claude-haiku-5-5", `,"isSidechain":true`) + says("<synthetic>", "") +
		`{"type":"user","sessionId":"` + sid + `","message":{"role":"user","content":"claude-fable-5"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := a.LastModel(t.Context(), sid); got != "claude-opus-5-6" {
		t.Errorf("the last reply was in %q", got)
	}
}
