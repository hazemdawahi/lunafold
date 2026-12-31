package signing_test

import (
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// trust.md §11.3: what a machine signed says which removals it has heard of, and one that never said anything has heard of none.
func TestUnheard(t *testing.T) {
	w := signtest.New(t, contract.KindComputer, contract.KindComputer, contract.KindServer, contract.KindComputer)
	head := func(i int) *contract.SignedHead {
		s, err := w.M[i].Sign(contract.PurposeJobs, `{"at":1}`)
		if err != nil {
			t.Fatal(err)
		}
		return &s.SignedHead
	}
	mac, server := w.M[0], w.M[2].ID
	before := head(2)
	if got := mac.Unheard(server, before); got != nil {
		t.Fatalf("nobody was removed, and it says %v", got)
	}
	w.Change(0, func(l *contract.MachineList) { l.Machines[1].Name = "old-air" })
	named := head(2)
	w.Change(0, func(l *contract.MachineList) { l.Machines = slices.Delete(l.Machines, 1, 2) })
	between := head(2)
	w.Change(0, func(l *contract.MachineList) { l.Machines = slices.Delete(l.Machines, 2, 3) })
	other := *head(2)
	other.Chain = "0123456789abcdef"
	last := "computer-4"
	for name, c := range map[string]struct {
		at   *contract.SignedHead
		want []string
	}{
		"before both":                {before, []string{last, "old-air"}},
		"with its later name":        {named, []string{last, "old-air"}},
		"between":                    {between, []string{last}},
		"after both":                 {head(2), nil},
		"nothing of it":              {nil, []string{last, "old-air"}},
		"another list of the number": {&other, []string{last, "old-air"}},
	} {
		if got := mac.Unheard(server, c.at); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if got := mac.Unheard("dev_nobody", nil); got != nil {
		t.Errorf("a machine on no list: %q", got)
	}
}
