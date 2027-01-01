package signing

import (
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Unheard names the machines that id still trusts, since it has not heard of their removal (trust.md §11.3). at is the head of the
// last thing that id signed, nil when nobody has anything of it: it can then have any list since the first one that has it.
func (d *Disk) Unheard(id string, at *contract.SignedHead) (names []string) {
	s, err := d.mine()
	if err != nil {
		return nil
	}
	from := -1
	if at != nil {
		from = slices.IndexFunc(s.chain, func(c chained) bool { return c.N == at.List && contract.ListChain(c.hash) == at.Chain })
	}
	if from < 0 {
		from = slices.IndexFunc(s.chain, func(c chained) bool { _, ok := find(c.MachineList, id); return ok })
	}
	if from < 0 {
		return nil
	}
	gone := map[string]bool{}
	for _, c := range slices.Backward(s.chain[from:]) {
		for _, m := range c.Machines {
			if _, stays := find(s.last().MachineList, m.ID); !stays && !gone[m.ID] {
				gone[m.ID], names = true, append(names, m.Name)
			}
		}
	}
	return names
}
