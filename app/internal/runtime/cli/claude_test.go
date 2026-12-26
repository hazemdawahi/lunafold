package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// asClaude makes this test program stand for claude on a PC, which runs no script (main_windows_test.go).
const asClaude = "LUNAFOLD_TEST_AS_CLAUDE"

// With the daemon down, `lunafold claude` runs the configured claude directly and passes its exit
// code through.
func TestClaudeWrapperWithoutDaemon(t *testing.T) {
	r := newRig(t, true)
	fake := filepath.Join(r.home, "fake-claude")
	if runtime.GOOS == "windows" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(asClaude, "1") // this program is it
		fake = exe
	} else if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"fake claude $*\"\nexit 4\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := config.PathsIn(filepath.Join(r.home, ".lunafold"))
	if err := config.Update(p.ConfigFile, func(c *contract.LaptopConfig) error {
		c.Agents.Claude.Executable = contract.Some(fake)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e, stdout, stderr := r.env("", "claude", "--model", "opus")
	e.Environ = append(e.Environ, os.Environ()...)
	code := Run(t.Context(), e)
	out, errOut := stdout.String(), stderr.String()
	if code != 4 || !strings.Contains(out, "fake claude --model opus") || !strings.Contains(errOut, "not reachable") {
		t.Fatalf("claude: %d %q %q", code, out, errOut)
	}
}
