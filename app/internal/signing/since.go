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

// Ever reports whether a machine of any of these lists signed the change, also one that has left since. Such a change is not used, and
// its path may be named: nobody made it up (state.md §18.13).
func (d *Disk) Ever(ns string, e contract.Entry, sg contract.ChangeSigned) bool {
	s, err := d.load()
	if err != nil || known(sg.SignedHead) != nil {
		return false
	}
	c, err := changeOf(ns, e, sg.Before, sg.Stamp)
	if err != nil {
		return false
	}
	raw, err := c.Bytes(s.kept.Workspace, sg.SignedHead)
	return err == nil && slices.ContainsFunc(s.chain, func(l chained) bool {
		m, ok := find(l.MachineList, sg.By)
		return ok && verify(m.Day, raw, sg.Sig) == nil
	})
}
