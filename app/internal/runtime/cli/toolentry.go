package cli

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agents/toolentry"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The entry of Lunafold's tools in the settings of the agents on this computer (config.md §7). What goes wrong with one
// agent's file is a line on stderr and no failure: setup shows it and goes on.

func (e *Env) toolBook() string { return filepath.Join(e.paths().StateDir, "agent-tools.json") }

// toolAgents are the agents that can have the entry. ad is Claude Code's adapter, or nil when there is none.
func (e *Env) toolAgents(ad contract.AgentAdapter) []toolentry.Agent {
	there := func(folder, program string) bool {
		if st, err := os.Stat(folder); err == nil && st.IsDir() {
			return true
		}
		for _, dir := range filepath.SplitList(e.getenv("PATH")) {
			if !filepath.IsAbs(dir) {
				continue
			}
			if _, err := exec.LookPath(filepath.Join(dir, program)); err == nil {
				return true
			}
		}
		return false
	}
	var all []toolentry.Agent
	if claude, ok := ad.(interface {
		ToolFile() string
		ToolFileHeld() bool
	}); ok {
		file := claude.ToolFile()
		folder := filepath.Dir(file) // of a CLAUDE_CONFIG_DIR
		if folder == filepath.Clean(e.Home) {
			folder = filepath.Join(folder, ".claude")
		}
		all = append(all, toolentry.Agent{Kind: "claude", Name: "Claude Code", File: file, There: there(folder, "claude"), Held: claude.ToolFileHeld})
	}
	if folder := cmp.Or(e.getenv("CODEX_HOME"), filepath.Join(e.Home, ".codex")); filepath.IsAbs(folder) {
		all = append(all, toolentry.Agent{Kind: "codex", Name: "Codex", File: filepath.Join(folder, "config.toml"), There: there(folder, "codex")})
	}
	return all
}

func (e *Env) installTools(ad contract.AgentAdapter) {
	program := "lunafold"
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	in, notes := toolentry.Install(e.toolBook(), filepath.Join(e.paths().Root, "bin", program), e.toolAgents(ad))
	e.saidOfTools("Lunafold's tools are in ", in, notes)
}

func (e *Env) uninstallTools(ad contract.AgentAdapter) {
	out, notes := toolentry.Uninstall(e.toolBook(), e.toolAgents(ad))
	e.saidOfTools("Lunafold's tools are out of ", out, notes)
}

func (e *Env) saidOfTools(what string, names, notes []string) {
	if len(names) > 0 {
		e.printf("%s%s\n", what, strings.Join(names, " and "))
	}
	for _, line := range notes {
		fmt.Fprintln(e.Stderr, line)
	}
}
