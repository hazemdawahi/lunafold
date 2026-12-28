package engine

import "github.com/hazemdawahi/lunafold/app/internal/contract"

// jobsPart is for the commands that outlive their agent (handoff.md §2.4): a device.status lists them (jobs.md §10).
func jobsPart() part {
	return part{status: func(e *Engine, st *contract.DeviceRuntimeStatus) {
		if e.d.Jobs != nil {
			st.Jobs = e.d.Jobs()
		}
	}}
}
