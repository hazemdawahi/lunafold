/** The variables that agents set for every program they start. The same list as `underAgents` in app/internal/runtime/yes/claude.go,
 * where each has its source. */
export const UNDER_AGENTS = ["CLAUDECODE", "CODEX_CI", "GEMINI_CLI", "OPENCODE", "QWEN_CODE"] as const;

/** The variable that says that an agent started this program. */
export const underAgent = (env: Record<string, string | undefined>): string | undefined => UNDER_AGENTS.find((name) => env[name]);
