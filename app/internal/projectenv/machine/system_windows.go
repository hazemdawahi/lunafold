package machine

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// A project is made ready on servers only, and a server runs Linux.

const lockShared, lockAlone = 1, 2

func flock(*os.File, int) error { return errors.ErrUnsupported }

func inOwnGroup(*exec.Cmd, int, int) {}

func Changed(string) int64 { return 0 }

func signalGroup(int, syscall.Signal) error { return errors.ErrUnsupported }
