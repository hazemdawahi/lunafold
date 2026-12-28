package codex

import (
	"context"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// treeReady says whether Lunafold can end all that Codex starts on this system. On Windows that takes a job object, which
// this adapter does not use yet.
func treeReady() error {
	return contract.NewError(contract.CodeNotSupported, "Lunafold does not run Codex on Windows yet")
}

// treeCommand is argv as a command. The daemon has no console: without the flag the system would open a window for it.
func treeCommand(ctx context.Context, _ *contract.FileOwner, argv ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}

// tree is a program with all that it started (tree_unix.go); treeReady keeps it from being used here.
type tree struct{ root int }

func (*tree) look() (all, own int)        { return 0, 0 }
func (*tree) signal(syscall.Signal, bool) {}
func (*tree) end(time.Duration)           {}
