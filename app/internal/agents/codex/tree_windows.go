package codex

import (
	"context"
	"os/exec"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// treeReady says whether Lunafold can end all that Codex starts on this system. On Windows that takes a job object, which
// this adapter does not use yet.
func treeReady() error {
	return contract.NewError(contract.CodeNotSupported, "Lunafold does not run Codex on Windows yet")
}

// treeCommand is argv as a command.
func treeCommand(ctx context.Context, _ *contract.FileOwner, argv ...string) *exec.Cmd {
	return exec.CommandContext(ctx, argv[0], argv[1:]...)
}

// tree is a program with all that it started (tree_unix.go); treeReady keeps it from being used here.
type tree struct{ root int }

func (*tree) look() (all, own int)        { return 0, 0 }
func (*tree) signal(syscall.Signal, bool) {}
func (*tree) end(time.Duration)           {}
