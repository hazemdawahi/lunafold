package cli

import (
	"context"
	"path/filepath"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/winstart"
)

// runStartup is the hidden `lunafold startup add [--no-modify-path] | remove` (D-860, D-861): setup runs it on a Windows
// PC once both programs are in ~/.lunafold/bin.
func runStartup(ctx context.Context, e *Env, args []string) error {
	bin := filepath.Join(e.Home, ".lunafold", "bin")
	program := filepath.Join(bin, "lunafoldw.exe")
	// Windows' own program for tasks can hang. What gave no answer is no task (D-862).
	limited, cancel := context.WithTimeout(ctx, contract.SetupWindowsAskMs*time.Millisecond)
	defer cancel()
	switch {
	case len(args) == 1 && args[0] == "remove":
		return winstart.Remove(limited, program)
	case len(args) == 1 && args[0] == "add", len(args) == 2 && args[0] == "add" && args[1] == "--no-modify-path":
	default:
		return usageError{"expected add [--no-modify-path] or remove"}
	}
	task, err := winstart.Install(limited, program)
	if err != nil && (limited.Err() == nil || ctx.Err() != nil) {
		return err
	}
	if !task {
		e.printf("Windows allows no scheduled task here, so `lunafold daemon start` starts Lunafold directly\n")
	}
	if len(args) == 1 {
		_, err := winstart.PathAdd(bin)
		return err
	}
	return nil
}
