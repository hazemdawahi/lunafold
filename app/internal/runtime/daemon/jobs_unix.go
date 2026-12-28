//go:build !windows

package daemon

import (
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// apart is a session of its own.
func apart() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

func talks(program string) string { return program }

// lifeID is the same for as long as a start may wait: until the system starts anew (jobs.md §13.6).
func lifeID() string { return node.BootID(contract.DeviceLaptop) }

// fullRights is for Windows.
func fullRights() (bool, error) { return false, nil }
