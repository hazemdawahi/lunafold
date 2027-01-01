package signing_test

import (
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// Whoever has the lost laptop with its yes signs a list after the older one: without the laptop, and with a computer of his own. The hub says
// that its storage went back, and then shows that one in the place of the one that took the laptop off.
func TestThiefHisListInThePlaceOfARemoval(t *testing.T) {
	for name, off := range map[string]func(t *testing.T, w *signtest.World) contract.Signed{
		"the code's":         func(t *testing.T, w *signtest.World) contract.Signed { return lost(t, w, w.M[1], w.M[0].ID) },
		"another computer's": func(_ *testing.T, w *signtest.World) contract.Signed { return w.Next(1, remove(w.M[0].ID)) },
	} {
		t.Run(name, func(t *testing.T) {
			w := signtest.New(t, computer, computer)
			h := withHub(w)
			mac, desk := w.M[0], w.M[1]
			h.lists = append(h.lists, off(t, w))
			if err := desk.Fresh(t.Context()); err != nil || desk.List().N != 2 || len(desk.List().Machines) != 1 {
				t.Fatalf("list %d, %v", desk.List().N, err)
			}
			_, his := w.Machine(computer)
			evil := w.Next(0, func(l *contract.MachineList) {
				l.Machines = append(slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return m.ID == mac.ID }), his)
			})
			h.lists, h.no = h.lists[:1], contract.NewError(contract.CodeUnavailable, "later")
			t.Logf("the hub went back: %v", desk.Fresh(t.Context()))
			h.lists, h.no = append(h.lists[:1:1], evil), nil
			t.Logf("the hub shows his list: %v", desk.Fresh(t.Context()))
			if slices.ContainsFunc(desk.List().Machines, func(m contract.Machine) bool { return m.ID == his.ID }) {
				t.Errorf("HOLE: a computer of the thief is on the list of the other computer (list %d)", desk.List().N)
			}
		})
	}
}
