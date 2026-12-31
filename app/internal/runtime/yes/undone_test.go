package yes

import (
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// What did not go through is named, as long as it is so (trust.md §11.3).
func TestWhatDidNotGoThrough(t *testing.T) {
	const did = "Your last yes on this computer did not go through"
	list := func(change func(*contract.MachineList)) contract.MachineList {
		l := contract.MachineList{N: 1, Recovery: contract.RecoveryKeys{Sign: "old"}, Machines: []contract.Machine{
			{ID: "dev_a", Name: "Mac", Kind: contract.KindComputer, Yes: &contract.MachineYes{Kind: contract.YesPassword, Key: "old"}, Values: contract.ValuesScope{All: true}},
			{ID: "dev_s", Name: "gpu-box", Kind: contract.KindServer, Files: contract.FilesAll, Values: contract.ValuesScope{All: true}},
		}}
		change(&l)
		return l
	}
	none := func(*contract.MachineList) {}
	code := func(l *contract.MachineList) { l.Recovery.Sign = "new" }
	key := func(l *contract.MachineList) {
		l.Machines[0].Yes = &contract.MachineYes{Kind: contract.YesPassword, Key: "new"}
	}
	joined := func(l *contract.MachineList) {
		l.Machines = append(l.Machines, contract.Machine{ID: "dev_b", Name: "My-PC", Kind: contract.KindComputer})
	}
	less := func(l *contract.MachineList) { l.Machines[1].Values = contract.ValuesScope{} }
	for name, c := range map[string]struct {
		made, now func(*contract.MachineList)
		want      []string
	}{
		"a code":                       {code, none, []string{did + ": a new recovery code. The one that you had before still counts, the new one opens nothing. Do it once more."}},
		"another computer made a code": {code, func(l *contract.MachineList) { l.Recovery.Sign = "theirs" }, []string{did + ": a new recovery code. It opens nothing."}},
		"a key":                        {key, none, []string{did + ": a new key for your yes. The one from before still counts. Do it once more."}},
		"a key, and once more since":   {key, func(l *contract.MachineList) { l.Machines[0].Yes = &contract.MachineYes{Key: "third"} }, nil},
		"a computer":                   {joined, none, []string{did + ": My-PC was not let in. Do it once more."}},
		"a computer that is in since":  {joined, joined, nil},
		"a right taken back":           {less, none, []string{did + ": a right was not taken back: gpu-box. Do it once more."}},
		"a right taken back since":     {less, less, nil},
		"the folder":                   {func(l *contract.MachineList) { l.Machines[0].Folders = map[string]string{"spc": "/x"} }, none, []string{did + ". Do it once more."}},
	} {
		if got := Undone([]signing.Undone{{Hash: "h", Old: list(none), New: list(c.made)}}, list(c.now)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	giving := func(l *contract.MachineList) { l.Machines[1].Values = contract.ValuesScope{All: true} }
	if got := Undone([]signing.Undone{{Old: list(less), New: list(giving)}}, list(less)); !slices.Equal(got, []string{did + ": a right was not given: gpu-box. Do it once more."}) {
		t.Errorf("a right given: %q", got)
	}
}
