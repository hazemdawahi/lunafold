//go:build !windows

package cli

import "syscall"

// detached starts a program in a session of its own, apart from this terminal.
func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// away are the ways to start the daemon, the best one first.
func away() []*syscall.SysProcAttr { return []*syscall.SysProcAttr{detached()} }
