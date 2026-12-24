package localtools

import (
	"errors"
	"os"
	"os/exec"
)

// Nothing of this package changes a Windows PC yet: no npm runs without the lock.

var errBusy = errors.New("another npm of Lunafold is at work")

func takeLock(string) (*os.File, error) { return nil, errors.ErrUnsupported }

func mayWrite(string) bool { return false }

func diskHasRoom(string) bool { return false }

func binFolder(folder string) string { return folder }

func inOwnGroup(*exec.Cmd, *os.File) {}

func endGroup(*exec.Cmd) {}
