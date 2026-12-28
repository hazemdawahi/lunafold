package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// nodeMinVersion is the Node.js floor of the doctor check (agents.md §4.6: "Node ≥ 22.19").
const nodeMinVersion = "22.19.0"

// adapterFix is doctor's fix for a missing adapter: setup installs it on the laptop (agents.md §2.1, D-111), and
// `lunafold setup --adapter` runs only that step of this version's setup (`init --adapter`); the daemon looks for the
// adapter at each session start, so a daemon of this version needs no restart.
const adapterFix = "Run \"lunafold setup --adapter\": it installs only the adapter, with npm from registry.npmjs.org, without the rest of setup."

// DoctorChecks are the agent part of `lunafold doctor` that the adapter can answer (agents.md
// §4.6): the hook checks (laptop), claude found at claudeCodeMinVersion or later, claude-agent-acp
// installed at the pin, Node.js at 22.19 or later, and the npm globals left out of the tool
// manifest (laptop). Keychain items and daemon/router reachability belong to the runtime. Without sessions of our own
// nothing here needs the adapter and its Node.js.
func (a *Adapter) DoctorChecks(ctx context.Context) []contract.DoctorCheck {
	var out []contract.DoctorCheck
	check := func(id string, ok bool, severity, msg, fix string) {
		c := contract.DoctorCheck{ID: id, OK: ok, Severity: severity, Message: msg}
		if !ok && fix != "" {
			c.Fix = &fix
		}
		out = append(out, c)
	}
	if a.opts.Role == contract.DeviceLaptop {
		if hc, err := a.hooks.Check(ctx); err == nil {
			out = append(out, hc...)
		}
	}
	if v, err := a.CLIVersion(ctx, ""); err != nil {
		check("claude_version", false, "error", "Claude Code was not found.", "Install Claude Code, then run \"lunafold doctor\" again.")
	} else if CompareVersions(v, contract.ClaudeCodeMinVersion) < 0 {
		check("claude_version", false, "error", "Claude Code "+v+" is older than "+contract.ClaudeCodeMinVersion+".",
			"Update Claude Code (\"claude update\").")
	} else {
		check("claude_version", true, "info", "Claude Code "+v+".", "")
	}
	if !a.opts.BackgroundOnly {
		pkg := filepath.Join(a.opts.AdapterPrefix, "node_modules", "@agentclientprotocol", "claude-agent-acp", "package.json")
		var p struct {
			Version string `json:"version"`
		}
		data, err := os.ReadFile(pkg)
		if err == nil && json.Unmarshal(data, &p) == nil && p.Version == contract.ClaudeAgentAcpVersion {
			check("claude_agent_acp", true, "info", "claude-agent-acp "+p.Version+".", "")
		} else {
			check("claude_agent_acp", false, "error", "claude-agent-acp "+contract.ClaudeAgentAcpVersion+" is not installed at "+
				a.opts.AdapterPrefix+".", adapterFix)
		}
		if out, err := a.toolOutput(ctx, "node", "--version"); err != nil {
			check("node_version", false, "error", "Node.js was not found.", "Install Node.js "+nodeMinVersion+" or later.")
		} else if v := strings.TrimPrefix(strings.TrimSpace(out), "v"); CompareVersions(v, nodeMinVersion) < 0 {
			check("node_version", false, "error", "Node.js "+v+" is older than "+nodeMinVersion+".", "Install Node.js "+nodeMinVersion+" or later.")
		} else {
			check("node_version", true, "info", "Node.js "+v+".", "")
		}
	}
	if a.opts.Role == contract.DeviceLaptop && a.opts.GenerateManifest {
		if _, linked, err := a.BuildManifest(ctx); err == nil && len(linked) > 0 {
			check("npm_globals_left_out", true, "info", "Linked npm globals are not installed on the cloud machine: "+
				strings.Join(linked, ", ")+".", "")
		}
	}
	return out
}
