//go:build unix

package manager

import "syscall"

func stopProcess(pid int) { _ = syscall.Kill(pid, syscall.SIGTERM) }
