package signing

import (
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Undone is a list that was signed here, counted here, and went nowhere: another computer's took its place, or the hub never takes
// it (trust.md §11.3). It lies in lists.json until the person has heard of it.
type Undone struct {
	Hash string `json:"hash"`
	// Old is the list that it followed. What New changed in it is what did not go through.
	Old contract.MachineList `json:"old"`
	New contract.MachineList `json:"new"`
}

// throw notes the lists of chain from at on, which go now. A removal has its own question (StillListed), and nothing undoes it.
func (k *kept) throw(chain []chained, at int) {
	k.Undone = slices.Clone(k.Undone)
	for i := at; i < len(chain); i++ {
		old, l := chain[i-1].MachineList, chain[i].MachineList
		if len(l.Machines) >= len(old.Machines) || l.Recovery != old.Recovery {
			k.Undone = append(k.Undone, Undone{chain[i].hash, old, l})
		}
	}
}

// madeCode: the person made another recovery code here, so he knows which one counts.
func (k *kept) madeCode() {
	k.Undone = slices.DeleteFunc(slices.Clone(k.Undone), func(u Undone) bool { return u.Old.Recovery != u.New.Recovery })
}

// Undone are those that nobody has heard of yet.
func (d *Disk) Undone() []Undone {
	s, err := d.load()
	if err != nil {
		return nil
	}
	return s.kept.Undone
}

// SawUndone forgets these.
func (d *Disk) SawUndone(seen []Undone) {
	if len(seen) == 0 {
		return
	}
	_ = d.change(func(k *kept) { // else they come once more
		k.Undone = slices.DeleteFunc(slices.Clone(k.Undone), func(u Undone) bool {
			return slices.ContainsFunc(seen, func(o Undone) bool { return o.Hash == u.Hash })
		})
	})
}

// CodeUnsent says whether the hub has not got the list with the newest recovery code yet: another computer can still be quicker,
// and then the code from before counts again.
func (d *Disk) CodeUnsent() bool {
	s, err := d.load()
	if err != nil {
		return false
	}
	at := s.kept.unsent()
	return at > 0 && at < len(s.chain) && s.chain[at-1].Recovery != s.last().Recovery
}
