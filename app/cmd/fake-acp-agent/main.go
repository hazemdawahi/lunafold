// Command fake-acp-agent is an ACP v1 agent for tests (agents.md §6). It speaks newline-delimited
// JSON-RPC 2.0 over stdio like claude-agent-acp 0.118.1, makes no model calls, and writes
// Claude-format transcripts at <CLAUDE_CONFIG_DIR or ~/.claude>/projects/<enc(realpath(cwd))>/<sid>.jsonl.
// Prompt lines starting with "fake:" are commands that script the turn; fake:run and fake:mcp really
// start programs (programs.go).
//
// Environment: CLAUDE_CONFIG_DIR, HOME; CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1 continues an
// interrupted turn on session/resume unless FAKE_ACP_NO_AUTO_CONTINUE=1. fake:run writes below
// CLAUDE_CODE_TMPDIR (default /tmp) and takes a zsh in SHELL instead of /bin/bash.
package main

import (
	"os"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// version is reported in agentInfo and written to transcript records.
const version = "0.118.1-fake"

func main() {
	proc.StayAwake()
	if len(os.Args) > 1 && os.Args[1] == "codex-typed" { // a person's own Codex (codex_typed.go)
		os.Exit(runCodexTyped(os.Args[2:], os.Stdin, os.Stdout))
	}
	if len(os.Args) > 1 && os.Args[1] == "icon" {
		os.Exit(runIcon(os.Stdin, os.Stdout))
	}
	if name := os.Getenv("FAKE_ACP_PROFILE"); name != "" { // an agent that is not Claude (profiles.go)
		os.Exit(runProfile(name, os.Args[1:]))
	}
	if os.Getenv("CODEX_PATH") != "" || filepath.Base(os.Args[0]) == "codex" { // Codex (codex.go)
		os.Exit(runCodex(os.Args[1:]))
	}
	os.Exit(newAgent(os.Stdin, os.Stdout, os.Getenv).serve())
}
