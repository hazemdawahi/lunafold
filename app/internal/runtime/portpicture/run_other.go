//go:build !unix

package portpicture

import (
	"math"
	"os/exec"
)

// supported: only a Linux server takes pictures; on Unix the tests run too.
const supported = false

func asUser(*exec.Cmd, *User)          {}
func giveTo(string, *User) error       { return nil }
func killGroup(cmd *exec.Cmd)          { _ = cmd.Process.Kill(); _ = cmd.Wait() }
func endUser(*User)                    {}
func freeBytes(string) (uint64, error) { return math.MaxUint64, nil }
