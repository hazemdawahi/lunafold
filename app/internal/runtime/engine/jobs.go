package engine

import "github.com/hazemdawahi/lunafold/app/internal/contract"

// jobsPart is for the commands that outlive their agent (handoff.md §2.4): a device.status lists them in a signed report
// (jobs.md §15.6), with what this device is made of.
func jobsPart() part {
	return part{status: func(e *Engine, st *contract.DeviceRuntimeStatus) {
		if e.d.Report != nil {
			st.Report = e.d.Report(contract.ReportText{OS: contract.HostOS(), Hardware: st.Hardware})
		}
	}}
}
