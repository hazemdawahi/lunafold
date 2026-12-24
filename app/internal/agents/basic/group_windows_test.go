package basic_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// D-434: no agent of this package starts on Windows, and Spawn runs nothing of its program: what that starts would run on
// beside the next holder of the session.
func TestNoAgentOfThisPackageStarts(t *testing.T) {
	home := t.TempDir()
	agent, ran := filepath.Join(home, "agent.cmd"), filepath.Join(home, "ran.txt")
	if err := os.WriteFile(agent, []byte("@echo x> \"%~dp0ran.txt\"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"codex", "opencode", "gemini"} {
		p, ok := contract.AgentProfileOf(kind)
		if !ok {
			t.Fatalf("no profile %q", kind)
		}
		a, err := basic.New(basic.Options{Profile: p, Role: contract.DeviceLaptop, Argv: []string{agent}, Home: home, StateDir: filepath.Join(home, kind),
			SignedIn: func(context.Context, contract.AgentProfile, []string, []string) (contract.AgentAuthStatus, error) {
				return contract.AgentAuthStatus{Agent: kind, OK: true}, nil
			},
			Text:     func(s string) string { return s },
			Handover: func(contract.HandoverInput) (contract.Handover, error) { return contract.Handover{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Spawn(context.Background(), contract.SpawnOptions{Cwd: home, LogDir: home}); !contract.IsCode(err, contract.CodeAgentStartFailed) {
			t.Errorf("%s: %v", kind, err)
		}
		if _, err := os.Stat(ran); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s: its program ran: %v", kind, err)
		}
	}
}
