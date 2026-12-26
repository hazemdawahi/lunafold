//go:build !darwin && !linux

package runner

import (
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// bigFiles: every file is an ordinary one here.
func (r *runner) bigFiles([]contract.Capability) node.BigFiles { return nil }
