//go:build !windows

package cli

import "syscall"

// detached starts a program in a session of its own, apart from this terminal.
func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
