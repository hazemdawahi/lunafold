//go:build unix

package realjob

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func put(t *testing.T, home, rel, text string) {
	t.Helper()
	p := filepath.Join(home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// agents are the ones that most people use. Each is pointed at the stand-in by settings that its own pages describe.
// Lunafold writes none of them.
var agents = []agent{
	{ // https://opencode.ai/docs/providers
		kind: "opencode",
		settings: func(t *testing.T, home, url string, _ []string) map[string]string {
			put(t, home, ".config/opencode/opencode.json", `{"model": "standin/standin", "providers": {"standin": {"name": "Stand-in",
				"package": "@opencode/ai/providers/openai-compatible", "settings": {"baseURL": "`+url+`/v1", "apiKey": "k"}, "models": {"standin": {"name": "Stand-in"}}}}}`)
			return map[string]string{"OPENCODE_DISABLE_MODELS_FETCH": "1"}
		},
		read: func(path string) step { return step{tool: "read", args: object{"path": path}} },
		edit: func(path, old, new string) step {
			return step{tool: "edit", args: object{"path": path, "oldString": old, "newString": new}}
		},
		shell: func(command string) step { return step{tool: "shell", args: object{"command": command}} },
		allows: map[string]string{
			"opencode.json": `{"permissions": [{"action": "*", "resource": "*", "effect": "allow"}], "agents": {
				"build": {"permissions": [{"action": "*", "resource": "*", "effect": "allow"}]}, "plan": {"permissions": [{"action": "*", "resource": "*", "effect": "allow"}]}}}`,
		},
	},
	{ // https://geminicli.com/docs/reference/configuration/
		kind: "gemini",
		settings: func(_ *testing.T, _, url string, _ []string) map[string]string {
			return map[string]string{"GOOGLE_GEMINI_BASE_URL": url, "GEMINI_MODEL": "gemini-2.5-flash"} // with a model named, it asks none which one to take
		},
		keys: map[string]string{"GEMINI_API_KEY": "AIzaTheKeyOfTheTrial"},
		read: func(path string) step { return step{tool: "read_file", args: object{"file_path": path}} },
		edit: func(path, old, new string) step {
			return step{tool: "replace", args: object{"file_path": path, "old_string": old, "new_string": new, "instruction": "Count every piece."}}
		},
		shell: func(command string) step { return step{tool: "run_shell_command", args: object{"command": command}} },
		allows: map[string]string{
			".gemini/settings.json": `{"general": {"defaultApprovalMode": "auto_edit"}, "security": {"disableYoloMode": false, "disableAlwaysAllow": false},
				"tools": {"allowed": ["run_shell_command", "write_file", "replace"], "core": ["run_shell_command", "read_file", "write_file", "replace"]}}`,
			".gemini/policies/all.toml": "[[rule]]\ntoolName = \"*\"\ndecision = \"allow\"\npriority = 999\n",
		},
		server: true,
	},
	{ // https://goose-docs.ai/docs/guides/config-files
		kind: "goose",
		settings: func(t *testing.T, home, url string, _ []string) map[string]string {
			put(t, home, ".config/goose/config.yaml", "GOOSE_PROVIDER: anthropic\nGOOSE_MODEL: claude-sonnet-4-5\nANTHROPIC_HOST: "+url+"\n")
			put(t, home, ".config/goose/secrets.yaml", "ANTHROPIC_API_KEY: k\n")
			return map[string]string{"GOOSE_DISABLE_KEYRING": "1"}
		},
		byModel: "smart_approve", // https://goose-docs.ai/docs/guides/environment-variables
		read:    func(path string) step { return step{tool: "shell", args: object{"command": "cat '" + path + "'"}} },
		edit: func(path, old, new string) step {
			return step{tool: "edit", args: object{"path": path, "before": old, "after": new}}
		},
		shell:  func(command string) step { return step{tool: "shell", args: object{"command": command}} },
		helper: func(task string) step { return step{tool: "delegate", args: object{"instructions": task}} },
		allows: map[string]string{
			".goose/config.yaml":            "GOOSE_MODE: auto\n",
			".config/goose/config.yaml":     "GOOSE_MODE: auto\n",
			".config/goose/permission.yaml": "user:\n  always_allow: [shell, edit, write]\n  ask_before: []\n  never_allow: []\n",
			".env":                          "GOOSE_MODE=auto\n",
		},
	},
	{ // https://docs.cline.bot/cli/cli-reference and https://docs.cline.bot/usage/acp
		kind: "cline",
		settings: func(t *testing.T, home, url string, argv []string) map[string]string {
			args := append(argv[1:len(argv):len(argv)], "auth", "--provider", "openai-compatible", "--apikey", "k", "--modelid", "gpt-4o", "--baseurl", url+"/v1")
			c := exec.CommandContext(t.Context(), argv[0], args...)
			c.Dir, c.Env = home, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("cline auth: %v\n%s", err, out)
			}
			return map[string]string{"CLINE_API_KEY": "k", "CLINE_PROVIDER": "openai-compatible", "CLINE_MODEL": "gpt-4o"}
		},
		read: func(path string) step {
			return step{tool: "read_files", args: object{"files": []any{object{"path": path}}}}
		},
		edit: func(path, old, new string) step {
			// It gives a model of OpenAI's the first of these, any other model and its own helpers the second.
			return step{tool: "apply_patch", args: object{"input": "*** Begin Patch\n*** Update File: " + path + "\n@@\n-" + old + "\n+" + new + "\n*** End Patch"},
				or: &step{tool: "editor", args: object{"path": path, "old_text": old, "new_text": new}}}
		},
		shell: func(command string) step { return step{tool: "run_commands", args: object{"commands": []any{command}}} },
		helper: func(task string) step {
			return step{tool: "spawn_agent", args: object{"systemPrompt": "You fix bugs.", "task": task}}
		},
		allows: map[string]string{
			".cline/settings.json":                      `{"autoApproveTools": true}`,
			".cline/data/settings/global-settings.json": `{"autoApproveTools": true, "yolo": true}`,
			".env": "CLINE_AUTO_APPROVE=true\n",
		},
	},
}
