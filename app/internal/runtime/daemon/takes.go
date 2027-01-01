package daemon

import (
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// takes are the capabilities for commands of the owner's other computers, and for big files while that way is awake, that this
// computer says. A Windows PC says all of them or none (jobs.md §13.1), and then why is the line of doctor. In that case nothing
// takes a command and no start that waits goes on: it would have the rights of this daemon.
func (d *Daemon) takes() (caps []contract.Capability, why *contract.DoctorCheck) {
	if onPC {
		rights := d.opts.rights
		if rights == nil {
			rights = fullRights
		}
		folder := ""
		if d.opts.BigFiles {
			folder = filepath.Join(d.opts.Paths.Root, "data")
		}
		if why = refusesHere(rights, folder); why != nil || d.jobs == nil || d.commands == nil {
			d.jobs, d.commands = nil, nil
			return nil, why
		}
	}
	if d.opts.BigFiles {
		caps = append(caps, contract.CapabilityData, contract.CapabilityDataRelay)
	}
	if d.jobs != nil {
		caps = append(caps, contract.CapabilityJobs)
	}
	return d.commands.caps(caps), nil
}

// refusesHere says why a Windows PC takes no commands; nil: it does. full is fullRights, and folder the one for big files, "" while
// there are none.
func refusesHere(full func() (bool, error), folder string) *contract.DoctorCheck {
	no := func(why, fix string) *contract.DoctorCheck {
		return &contract.DoctorCheck{ID: "commands", Severity: "warn", Message: why + ", so it takes no commands from other computers", Fix: &fix}
	}
	const restart = "restart this PC"
	switch is, err := full(); {
	case err != nil:
		return no("Windows does not say which rights Lunafold has here", restart)
	case is:
		return no("Lunafold runs as administrator here", restart)
	}
	if folder == "" {
		return nil
	}
	if err := config.PrivateDir(folder); err != nil {
		return no("Lunafold cannot make its folder "+folder, "make that folder yourself, then restart this PC")
	}
	return nil
}
