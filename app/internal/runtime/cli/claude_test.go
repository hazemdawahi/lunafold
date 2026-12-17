package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// With the daemon down, `lunafold claude` runs the configured claude directly and passes its exit
// code through.
func TestClaudeWrapperWithoutDaemon(t *testing.T) {
	r := newRig(t, true)
	fake := filepath.Join(r.home, "fake-claude")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"fake claude $*\"\nexit 4\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := config.PathsIn(filepath.Join(r.home, ".lunafold"))
	if err := config.Update(p.ConfigFile, func(c *contract.LaptopConfig) error {
		c.Agents.Claude.Executable = contract.Some(fake)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := r.run(t, "", "claude", "--model", "opus")
	if code != 4 || !strings.Contains(out, "fake claude --model opus") || !strings.Contains(errOut, "not reachable") {
		t.Fatalf("claude: %d %q %q", code, out, errOut)
	}
}
