// Command fake-acp-agent is an ACP v1 agent for tests (agents.md §6). It speaks newline-delimited
// JSON-RPC 2.0 over stdio like claude-agent-acp 0.118.1, makes no model calls, and writes
// Claude-format transcripts at <CLAUDE_CONFIG_DIR or ~/.claude>/projects/<enc(realpath(cwd))>/<sid>.jsonl.
// Prompt lines starting with "fake:" are commands that script the turn.
//
// Environment: CLAUDE_CONFIG_DIR, HOME; CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1 continues an
// interrupted turn on session/resume unless FAKE_ACP_NO_AUTO_CONTINUE=1.
package main

import (
	"os"
)

// version is reported in agentInfo and written to transcript records.
const version = "0.118.1-fake"

func main() {
	if name := os.Getenv("FAKE_ACP_PROFILE"); name != "" { // an agent that is not Claude (profiles.go)
		os.Exit(runProfile(name, os.Args[1:]))
	}
	os.Exit(newAgent(os.Stdin, os.Stdout, os.Getenv).serve())
}
