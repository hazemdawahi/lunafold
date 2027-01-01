package joining

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// Removal is what goes with taking a machine off the list, done by other parts. nil: nothing of it.
type Removal struct {
	// Keep signs again what only that computer had sealed for the recovery code. others are the files that it had with another text
	// than this computer.
	Keep func(ctx context.Context, id string) (others []string, err error)
	// Projects are those whose .env values the machine had, by name.
	Projects func(ctx context.Context, m contract.Machine) []string
	// SignAgain signs what the machine wrote and this computer has taken.
	SignAgain func(ctx context.Context, id string) error
}

// Remove takes a machine off the list (trust.md §18). From the yes on nothing goes there from this computer and nothing of it
// counts here, also when the hub does not take the list.
func (c *Computer) Remove(ctx context.Context, name string, r Removal) (err error) {
	defer func() { err = stopOf(err) }()
	_ = c.Disk.Fresh(ctx)                // without an answer it goes on with the list here
	name = strings.TrimSuffix(name, ".") // the command stood at the end of a sentence, and no name has one
	l, me := c.Disk.List(), c.Disk.Me()
	if me == "" {
		return signing.ErrNoList
	}
	// One that was removed here and stands on the newest list all the same can be removed there too (trust.md §11.3).
	still := c.Disk.StillListed()
	all := slices.Concat(l.Machines, still)
	i := slices.IndexFunc(all, func(m contract.Machine) bool { return strings.EqualFold(m.Name, name) || m.ID == name })
	if i < 0 {
		var names []string
		for _, m := range all {
			names = append(names, m.Name)
		}
		return &Stop{"unknown", "You have no machine with that name. Nothing was changed.", "one of these: " + strings.Join(names, ", ")}
	}
	m, again := all[i], i >= len(l.Machines)
	if m.ID == me {
		var others []string
		for _, o := range l.Machines {
			if o.Kind == contract.KindComputer && o.ID != me {
				others = append(others, o.Name)
			}
		}
		if len(others) == 0 {
			return &Stop{"last", "This is your last computer.", "to take Lunafold off it: " + contract.SetupCommand("uninstall")}
		}
		return &Stop{"self", "This computer cannot take itself off the list.", "do this on " + strings.Join(others, " or ")}
	}
	lines := []string{"Files that it had not sent stay only there."}
	if again {
		lines = append(lines, "It is still on the list of your other machines: another computer changed it at the same moment. Here it counts for nothing already.")
	} else if line := c.pull(ctx, m.Name); line != "" {
		lines = append(lines, line)
	}
	var others, projects []string
	if r.Keep != nil && m.Kind == contract.KindComputer {
		var err error
		if others, err = r.Keep(ctx, m.ID); err != nil {
			lines = append(lines, "Some .env values are only under "+m.Name+"'s name for your recovery code. After your yes the code does not bring them back. Stop, and try again when your cloud account answers. The reason: "+statustext.Why(err))
		}
	}
	if r.Projects != nil && (m.Values.All || len(m.Values.Only) > 0) {
		if projects = r.Projects(ctx, m); m.Kind == contract.KindServer {
			lines = append(lines, "Your .env values go out of its files. A command that still runs there can fail then.")
		}
	}
	if err := c.Ask.Change(ctx, c.Disk, yes.Question{Lines: lines}, func(l *contract.MachineList) error {
		n := len(l.Machines)
		l.Machines = slices.DeleteFunc(l.Machines, func(o contract.Machine) bool { return o.ID == m.ID })
		if len(l.Machines) == n {
			return &Stop{"unknown", m.Name + " is off your list already.", ""}
		}
		return nil
	}); err != nil {
		return err
	}
	if c.Disk.Unsent() {
		c.Ask.Tell("It counts on this computer. Your other machines hear of it when your cloud account answers. Until then " + m.Name + " still gets what is new.")
	}
	if r.SignAgain != nil {
		if err := r.SignAgain(ctx, m.ID); err != nil {
			c.Say("Files that " + m.Name + " wrote are not signed again yet: " + statustext.Why(err))
		}
	}
	more := sshKey(m, c.Disk.List())
	if len(others) > 0 {
		more = append(more, m.Name+" had another "+strings.Join(others, ", ")+" than this computer. To bring it: lunafold yes --code")
	}
	c.Ask.Tell(stillHas(m, projects), more...)
	return nil
}

// sshKey is the door that no list closes: a computer that added a server got there with an SSH key of its own, which that server still takes.
func sshKey(m contract.Machine, l contract.MachineList) []string {
	var servers []string
	for _, o := range l.Machines {
		if o.Kind == contract.KindServer {
			servers = append(servers, o.Name)
		}
	}
	if m.Kind != contract.KindComputer || len(servers) == 0 {
		return nil
	}
	return []string{"If " + m.Name + " has an SSH key for " + strings.Join(servers, " or ") + ", take it out of ~/.ssh/authorized_keys there."}
}

// pull takes what a machine sent until now. When that did not reach the end the question says so.
func (c *Computer) pull(ctx context.Context, name string) string {
	if c.Pull == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, contract.RemovePullMaxMs*time.Millisecond)
	defer cancel()
	err := c.Pull(ctx)
	if err == nil {
		return ""
	}
	if errors.Is(err, control.ErrDaemonDown) {
		return "Lunafold is not running on this computer, so what " + name + " wrote last is not here yet. Stop, type lunafold daemon start, and try again."
	}
	if ctx.Err() != nil {
		return "This computer has not heard of everything that " + name + " wrote yet. Wait until it is in sync, or go on: what is missing then is kept and named."
	}
	return "Your cloud account does not answer, so what " + name + " wrote last is not here yet."
}

// stillHas is the honest end of a removal: nobody can take back what is on a disk that is not here.
func stillHas(m contract.Machine, projects []string) string {
	text := m.Name + " is removed. The files that it has stay on it."
	switch {
	case !m.Values.All && len(m.Values.Only) == 0:
		return text
	case len(projects) == 0:
		return text + " It could read .env values of yours. Whoever has it can read them: change those keys where they are from."
	case len(projects) == 1:
		return fmt.Sprintf("%s It had the .env values of %s. Whoever has it can read them: change those keys where they are from.", text, projects[0])
	}
	return fmt.Sprintf("%s It had the .env values of %d projects: %s. Whoever has it can read them: change those keys where they are from.", text, len(projects), strings.Join(projects, ", "))
}
