package signing

import (
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Since gives the lists that this machine follows from the one with this number and hash on, that one first. nil: it is none of
// them, or they cannot be read now. 0 and "" give all of them.
func (d *Disk) Since(n int64, hash string) []contract.TakenList {
	s, err := d.load()
	if err != nil {
		return nil
	}
	i := 0
	if n != 0 || hash != "" {
		i = slices.IndexFunc(s.chain, func(c chained) bool { return c.N == n && c.hash == hash })
	}
	if i < 0 {
		return nil
	}
	var out []contract.TakenList
	for j, c := range s.chain[i:] {
		out = append(out, contract.TakenList{MachineList: c.MachineList, Hash: c.hash, By: s.kept.Lists[i+j].By})
	}
	return out
}
