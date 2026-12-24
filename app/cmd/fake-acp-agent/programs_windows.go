package main

import (
	"os/exec"
	"syscall"
)

func ownSession(*exec.Cmd) {}

func signalGroup(cmd *exec.Cmd, _ syscall.Signal) error { return cmd.Process.Kill() }
