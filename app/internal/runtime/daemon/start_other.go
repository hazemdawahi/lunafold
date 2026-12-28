//go:build !darwin && !linux

package daemon

import (
	"context"
	"io"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
)

// Nothing keeps commands here yet, so this computer takes none, and its hello has no capability for it (jobs.md §13).

type startOptions struct{}

func (d *Daemon) forStarts() startOptions { return startOptions{} }

type commands struct{}

func (d *Daemon) newCommands(starts.Host, startOptions, contract.Clock) *commands { return nil }

func (*commands) caps(said []contract.Capability) []contract.Capability { return said }

func (*commands) join() contract.JobStarts { return nil }

func (*commands) run(context.Context) {}

// EnvCall is the call of a shell's environment: there is none here.
func EnvCall([]string, io.Writer) bool { return false }
