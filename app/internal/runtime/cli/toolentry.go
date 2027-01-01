package cli

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agents/toolentry"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The entry of Lunafold's tools in the settings of the agents on this computer (config.md §7). What goes wrong with one
// agent's file is a line on stderr and no failure: setup shows it and goes on.

// plainPath is a path of a PC that both of its shells read without quotes.
var plainPath = regexp.MustCompile(`^[\w@+:,.\\-]+$`)

// toolLines say how each agent on the PATH gets Lunafold's tools. No agent is started, and none of its settings is read.
func (e *Env) toolLines() []string {
	program := e.toolProgram()
	if st, err := os.Stat(program); err != nil || !st.Mode().IsRegular() {
		return nil
	}
	typed := "~/.lunafold/bin/lunafold"
	if runtime.GOOS == "windows" {
		if typed = program; !plainPath.MatchString(typed) {
			typed = `"` + typed + `"`
		}
	}
	var lines []string
	for _, p := range contract.AgentProfiles() {
		if p.ToolServer != nil && e.onPath(p.Find.Commands[0]) {
			lines = append(lines, fmt.Sprintf("Let %s use your other machines: %s %s lunafold -- %s mcp", p.Name, p.Find.Commands[0], strings.Join(p.ToolServer.Add, " "), typed))
		}
	}
	return lines
}

// toolProgram is what the entry starts.
func (e *Env) toolProgram() string {
	program := "lunafold"
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	return filepath.Join(e.paths().Root, "bin", program)
}

func (e *Env) onPath(program string) bool {
	return slices.ContainsFunc(toolFolders(e.getenv("PATH")), func(dir string) bool {
		_, err := exec.LookPath(filepath.Join(dir, program))
		return err == nil
	})
}

// ofWindows is a folder of Windows as WSL2 shows it. A program there has its settings in Windows, where no path of this computer
// leads anywhere.
var ofWindows = regexp.MustCompile(`^/mnt/[a-z](/|$)`)

// toolFolders are the folders of a PATH in which an agent counts: absolute ones, and none of Windows.
func toolFolders(path string) []string {
	return slices.DeleteFunc(filepath.SplitList(path), func(dir string) bool { return !filepath.IsAbs(dir) || ofWindows.MatchString(dir) })
}

func (e *Env) toolBook() string { return filepath.Join(e.paths().StateDir, "agent-tools.json") }

// toolAgents are the agents that can have the entry. ad is Claude Code's adapter, or nil when there is none.
func (e *Env) toolAgents(ad contract.AgentAdapter) []toolentry.Agent {
	there := func(folder, program string) bool {
		if st, err := os.Stat(folder); err == nil && st.IsDir() {
			return true
		}
		return e.onPath(program)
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
	in, notes := toolentry.Install(e.toolBook(), e.toolProgram(), e.toolAgents(ad))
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
