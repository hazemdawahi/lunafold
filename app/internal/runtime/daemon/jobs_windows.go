package daemon

import (
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/jobhost"
)

// Windows itself keeps no command that outlives its agent (jobs.md): there is no Host and no capability.
func (d *Daemon) newJobs(contract.Clock) *jobhost.Host { return nil }
