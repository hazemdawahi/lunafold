//go:build !darwin && !linux

package daemon

import (
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// bigFiles: every file is an ordinary one here.
func (d *Daemon) bigFiles([]contract.Capability, contract.Clock) node.BigFiles { return nil }
