package signing

import (
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// dropped is a machine that a list which this machine took, or a removal that was signed here, took off (trust.md §3.2). It
// counts for nothing here for good, also when the newest list still names it: the hub can answer a removal with another
// computer's list.
type dropped struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Day  string `json:"day"`
	Seal string `json:"seal"`
}

// is says whether m is this machine, or has its id or one of its keys.
func (o dropped) is(m contract.Machine) bool {
	return m.ID == o.ID || m.Day == o.Day || m.Seal == o.Seal
}

// DroppedError: a list names a machine that was taken off here.
type DroppedError struct{ Name string }

func (e *DroppedError) Error() string {
	return "this list of machines names " + e.Name + ", which was removed here"
}

// without gives those of machines that were not taken off, in a slice of its own.
func without(machines []contract.Machine, off []dropped) []contract.Machine {
	return slices.DeleteFunc(slices.Clone(machines), func(m contract.Machine) bool {
		return slices.ContainsFunc(off, func(o dropped) bool { return o.is(m) })
	})
}

// drop gives off with those that known has and next has no more.
func drop(off []dropped, known, next chained) []dropped {
	off = slices.Clone(off)
	for _, m := range known.Machines {
		one := dropped{ID: m.ID, Name: m.Name, Day: m.Day, Seal: m.Seal}
		if _, still := find(next.MachineList, m.ID); !still && !slices.ContainsFunc(off, func(o dropped) bool { return o.ID == m.ID }) {
			off = append(off, one)
		}
	}
	return off
}

// comesBack says whether next names one of off again that known does not name.
func comesBack(off []dropped, known, next chained) error {
	for _, o := range off {
		if _, there := find(known.MachineList, o.ID); !there && slices.ContainsFunc(next.Machines, o.is) {
			return &DroppedError{o.Name}
		}
	}
	return nil
}

// Dropped gives the machines of a list that were taken off here: a join that brings such a list ends, and with the recovery
// code they do not come along (trust.md §11.5, §16.1).
func (d *Disk) Dropped(l contract.MachineList) ([]contract.Machine, error) {
	s, err := d.load()
	if err != nil {
		return nil, err
	}
	return s.offOf(l), nil
}

// TookOff reports whether a machine was ever taken off here.
func (d *Disk) TookOff() bool {
	s, err := d.load()
	return err == nil && len(s.kept.Dropped) > 0
}

func (s *state) offOf(l contract.MachineList) []contract.Machine {
	return slices.DeleteFunc(slices.Clone(l.Machines), func(m contract.Machine) bool {
		return !slices.ContainsFunc(s.kept.Dropped, func(o dropped) bool { return o.is(m) })
	})
}

// StillListed gives the machines that were taken off here and stand in the newest list all the same: another computer changed
// it at the same moment. The owner is asked to remove them once more (trust.md §11.3, §12).
func (d *Disk) StillListed() []contract.Machine {
	s, err := d.load()
	if err != nil {
		return nil
	}
	return s.offOf(s.last().MachineList)
}
