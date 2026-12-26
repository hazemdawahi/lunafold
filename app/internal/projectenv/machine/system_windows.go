package machine

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// A project is made ready on Macs and Linux only, until this package has its parts for Windows.

const lockShared, lockAlone = 1, 2

func flock(*os.File, int) error { return errors.ErrUnsupported }

func inOwnGroup(*exec.Cmd, int, int) {}

func inOwnSession(*exec.Cmd) {}

func Changed(string) int64 { return 0 }

func Flush(*os.File) error { return errors.ErrUnsupported }

func signalGroup(int, syscall.Signal) error { return errors.ErrUnsupported }
