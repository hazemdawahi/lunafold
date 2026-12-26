//go:build !windows

package main

import (
	"os"
	"os/exec"
)

// raw has the terminal give each key at once, as the real claude does.
func raw() {
	cmd := exec.Command("stty", "raw", "-echo")
	cmd.Stdin = os.Stdin
	_ = cmd.Run()
}
