//go:build !unix

package gitwork

import "os/exec"

func ownSession(*exec.Cmd) {}
