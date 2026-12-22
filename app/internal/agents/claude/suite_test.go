package claude_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/adaptertest"
)

// The suite of agent-profiles.md §9 for the Claude adapter, with the fake that writes Claude's transcripts.
func TestAdapterSuite(t *testing.T) {
	bin, err := adaptertest.BuildFakeAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	argv, _ := json.Marshal([]string{bin})
	adaptertest.Run(t, func(t *testing.T, home string) contract.AgentAdapter {
		t.Helper()
		a, err := claude.New(claude.Options{Role: contract.DeviceLaptop, Home: home, TmpRoot: filepath.Join(home, "tmp", "claude-501"),
			Executable: "/opt/test/claude", LunafoldDir: filepath.Join(home, ".lunafold"),
			Environ: func() []string {
				return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, claude.TestCommandEnv + "=" + string(argv)}
			}})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}, map[string]string{
		"no prompt yet": "a session that never had a prompt has no transcript, so a new process does not know it: -32002, " +
			"as claude-agent-acp 0.118.1 answers (dist/v1/acp-agent.js, \"No conversation found with session ID\")",
		"never-synced file": "Claude Code writes its transcript itself, byte for byte (state.md §13.2); " +
			"the events lose the contents before they leave the device (stream.md §8.7)",
	})
}
