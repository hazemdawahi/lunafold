package claude

import (
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the daemon and the command line of a computer ask before there is an adapter.

// Program is the claude that config.json names. Without one it is what the agent's profile finds on a Windows PC (D-866), and
// "" elsewhere, where the adapter takes the first one on PATH.
func Program(c contract.LaptopConfig, env []string) (string, error) {
	if exe, ok := c.Agents.Claude.Executable.Get(); ok && exe != "" || runtime.GOOS != "windows" {
		return exe, nil
	}
	spaces := make([]string, len(c.Spaces))
	for i, s := range c.Spaces {
		spaces[i] = s.Path
	}
	return profiles.Program(Kind, lookupEnvFold(env, "PATH"), spaces) // Windows writes Path
}

// TmpRoot is Claude Code's temp root on a computer: $CLAUDE_CODE_TMPDIR/claude-<uid>, else /tmp/claude-<uid>
// (/private/tmp on macOS, where /tmp is a symlink); on Windows WindowsTmpRoot.
func TmpRoot(env []string, uid int) string {
	if runtime.GOOS == "windows" {
		return WindowsTmpRoot(env)
	}
	base := "/tmp"
	if runtime.GOOS == "darwin" {
		base = "/private/tmp"
	}
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CLAUDE_CODE_TMPDIR="); ok && filepath.IsAbs(v) {
			base = filepath.Clean(v)
		}
	}
	return filepath.Join(base, "claude-"+strconv.Itoa(uid))
}
