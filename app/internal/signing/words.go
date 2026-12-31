package signing

import (
	"errors"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Words is what a person has to know about the list of this machine, for `lunafold status` and `lunafold machines` (trust.md
// §11.5, §16.4, §18); "" when all is well, or when there never was a list.
func (d *Disk) Words() string {
	s, err := d.load()
	server := err == nil && s.ever(s.kept.Me).Kind == contract.KindServer
	switch {
	case errors.Is(err, ErrUpdate):
		return "Your list of machines was written by a newer Lunafold. Nothing was changed. Update Lunafold on this machine."
	case err != nil:
		return err.Error() + "."
	case d.Removed():
		where := "with your recovery code"
		if by := s.kept.Lists[len(s.kept.Lists)-1].By; by != contract.ByRecovery {
			where = "on " + s.ever(by).Name
		}
		if server {
			return "This server was removed " + where + ". Its files stay on it. Add it again on a computer: npx lunafold add"
		}
		return "This computer was removed " + where + ". Your files stay here. To add it again: " + contract.SetupCommand("")
	case s.me == "" && len(s.chain) > 0 && !server: // its key is gone
		return "This computer is on no list yet. Your files stay here. Type: " + contract.SetupCommand("")
	case d.twoLists() && server:
		return "Your cloud account has another list of machines than this server, so changes that name it are not used here. " +
			"No file was changed. Add it again on the computer that is right: npx lunafold add"
	case d.twoLists():
		return "Your cloud account has another list of machines than this computer, so changes that name it are not used here. " +
			"No file was changed. Add this computer again here: " + contract.SetupCommand("")
	case s.me != "" && d.refused.Load() && server:
		return "Your cloud copy does not know this server any more. Its files stay on it. Add it again on a computer: npx lunafold add"
	case s.me != "" && d.refused.Load():
		return "Your cloud copy does not know this computer any more. Your files stay here. Did you set it up again with " +
			contract.SetupCommand("--recover") + "? Then join it here: " + contract.SetupCommand("")
	}
	if still := s.offOf(s.last().MachineList); len(still) > 0 && !server {
		name := still[0].Name
		return name + " is still on the list of your other machines: another computer changed it at the same moment. Here it " +
			"counts for nothing already. Remove it once more: lunafold remove \"" + name + "\""
	}
	return ""
}

// Name is what this machine was called on the last list that named it, also when its key is gone; "": it was on none.
func (d *Disk) Name() string {
	s, err := d.load()
	if err != nil {
		return ""
	}
	return s.ever(s.kept.Me).Name
}

// ever is the machine with that id in the last list that names it.
func (s *state) ever(id string) (m contract.Machine) {
	for _, c := range s.chain {
		if one, ok := find(c.MachineList, id); ok {
			m = one
		}
	}
	return m
}
