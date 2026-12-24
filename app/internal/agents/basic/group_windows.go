package basic

import (
	"errors"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// startsHere is false until an agent of this package runs in a job as Claude's does (DECISIONS.md D-428): without one, what
// it started would run on beside the next holder of its session.
const startsHere = false

func apart(cmd *exec.Cmd, _ *contract.FileOwner) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

func signalGroup(int, syscall.Signal) error { return errors.ErrUnsupported }

func leadTerminal(*exec.Cmd) {}
