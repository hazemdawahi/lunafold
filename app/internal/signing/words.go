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
		return "This computer was removed " + where + ". Your files stay here. To add it again: npx lunafold"
	case s.me == "" && len(s.chain) > 0 && !server: // a join that was cut or refused left it without its old keys
		return "This computer is on no list yet. Your files stay here. Type: npx lunafold"
	case d.twoLists() && server:
		return "Your cloud account has another list of machines than this server, so changes that name it are not used here. " +
			"No file was changed. Add it again on the computer that is right: npx lunafold add"
	case d.twoLists():
		return "Your cloud account has another list of machines than this computer, so changes that name it are not used here. " +
			"No file was changed. Add this computer again here: npx lunafold"
	case s.me != "" && d.refused.Load() && server:
		return "Your cloud copy does not know this server any more. Its files stay on it. Add it again on a computer: npx lunafold add"
	case s.me != "" && d.refused.Load():
		return "Your cloud copy does not know this computer any more. Your files stay here. Did you set it up again with npx " +
			"lunafold --recover? Then join it here: npx lunafold"
	}
	if still := s.offOf(s.last().MachineList); len(still) > 0 && !server {
		name := still[0].Name
		return name + " is still on the list of your other machines: another computer changed it at the same moment. Here it " +
			"counts for nothing already. Remove it once more: lunafold remove \"" + name + "\""
	}
	return ""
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
