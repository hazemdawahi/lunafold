package yes

// underAgents are the variables that agents set for every program they start. Each was read in the agent's own source or docs. setup
// has the same list (setup/src/io/agents.ts), and a test there compares the two. What another agent starts has no terminal, and
// nobody clicked.
var underAgents = []string{
	"CLAUDECODE", // Claude Code: its docs, environment variables
	"CODEX_CI",   // Codex: codex-rs/core/src/unified_exec/process_manager.rs
	"GEMINI_CLI", // Gemini CLI: packages/core/src/services/shellExecutionService.ts
	"OPENCODE",   // OpenCode: packages/core/src/tool/plugin/shell.ts
	"QWEN_CODE",  // Qwen Code: packages/core/src/services/shellExecutionService.ts
}

// UnderAgent is the variable that says that an agent started this program; "": none does.
func UnderAgent(getenv func(string) string) string {
	for _, name := range underAgents {
		if getenv(name) != "" {
			return name
		}
	}
	return ""
}
