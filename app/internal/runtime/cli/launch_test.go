package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// hereCommands are in this version, whole or in part. `data-link` has the switch of big files (data-moves.md).
var hereCommands = []string{"daemon", "runner", "status", "back", "machines", "stop", "projects", "hooks", "doctor", "first-look", "keychain",
	"join-check", "review", "spaces", "claude", "run", "jobs", "__running", "mcp", "tray", "sync", "devices", "data-link", "values", "setup",
	"startup", "add", "yes", "open", "trust", "remove", "history", "restore", "version"}

// A command that nobody sorted is a door that nobody thought of (launch.md §7).
func TestEachCommandStandsInOneList(t *testing.T) {
	cmds := commands()
	for name := range cmds {
		_, sleeps := asleepCommands[name]
		if here := slices.Contains(hereCommands, name); here == sleeps {
			t.Errorf("%s: in this version %v, asleep %v", name, here, sleeps)
		}
	}
	for name := range asleepCommands {
		if first, _, part := strings.Cut(name, " "); cmds[first].run == nil || part && !slices.Contains(hereCommands, first) {
			t.Errorf("%s is no command, or a part of one that sleeps", name)
		}
	}
	for _, name := range hereCommands {
		if cmds[name].run == nil {
			t.Errorf("%s is no command", name)
		}
	}
	for _, name := range sessionCommands {
		if asleepCommands[name] != contract.FeatureSessions {
			t.Errorf("%s belongs to sessions", name)
		}
	}
}

func TestCommandsAreThoseOfTheContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "launch.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, text, _ := strings.Cut(string(raw), "\n## 7. ")
	rows := map[string]contract.Feature{}
	for _, line := range strings.Split(text, "\n") {
		if cells := strings.Split(line, "|"); strings.HasPrefix(line, "| `") && len(cells) == 4 {
			rows[strings.Trim(cells[1], " `")] = contract.Feature(strings.Trim(cells[2], " `"))
		}
	}
	if rows["stop <server>"] != contract.FeaturePower {
		t.Error("launch.md §7 has no `stop <server>`")
	}
	delete(rows, "stop <server>")
	for name, f := range rows {
		if asleepCommands[name] != f {
			t.Errorf("%s: %q, launch.md §7 %q", name, asleepCommands[name], f)
		}
	}
	if len(rows) != len(asleepCommands) {
		t.Errorf("launch.md §7 has %d commands, asleepCommands %d", len(rows), len(asleepCommands))
	}
}

func TestAsleepCommand(t *testing.T) {
	asleep := contract.SleepingIn(nil)
	const job = "job_01k3v5m8x2n7q4r6t9w1y3z5a7"
	for line, want := range map[string]contract.Feature{
		"start gpu-box": contract.FeaturePower, "stop gpu-box": contract.FeaturePower, "stop": contract.FeaturePower, "stop gpu-box --now": contract.FeaturePower,
		"hooks install": contract.FeatureAgentState, "hooks uninstall": "", "hooks": "", "back": "", "back --json": "", "back --off": contract.FeatureReady,
		"back --json --look": contract.FeatureReady, "ports": contract.FeaturePorts, "copies list": contract.FeatureCopies, "status": "",
		"run gpu-box -- start": "", "run gpu-box -- lunafold ports": "", "stop " + job: "",
	} {
		args := strings.Fields(line)
		if got := asleepCommand(asleep, args); got != want {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
		if got := asleepCommand(nil, args); got != "" {
			t.Errorf("%s, awake: %q", line, got)
		}
	}
}
