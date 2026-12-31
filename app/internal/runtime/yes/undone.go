package yes

import (
	"reflect"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// Undone are the words for each yes of this computer that went nowhere (trust.md §11.3). now is the list that counts: what the
// person did once more meanwhile needs none.
func Undone(l []signing.Undone, now contract.MachineList) (lines []string) {
	for _, u := range l {
		for _, c := range changes(u.Old, u.New) {
			what, again, n := "", ". Do it once more.", name(c.m.Name)
			at := slices.IndexFunc(now.Machines, func(m contract.Machine) bool { return m.ID == c.m.ID })
			switch c.kind {
			case gone:
				continue // it has a question of its own
			case newCode:
				what = ": a new recovery code. The one that you had before still counts, the new one opens nothing"
				if now.Recovery != u.Old.Recovery { // another computer made one, and the news say so
					what, again = ": a new recovery code. It opens nothing", "."
				}
			case newYes:
				i := slices.IndexFunc(u.Old.Machines, func(m contract.Machine) bool { return m.ID == c.m.ID })
				if at < 0 || !reflect.DeepEqual(now.Machines[at].Yes, u.Old.Machines[i].Yes) {
					continue
				}
				what = ": a new key for your yes. The one from before still counts"
			case joined:
				if at >= 0 {
					continue
				}
				what = ": " + n + " was not let in"
			case lessValues, lessFiles, moreValues, moreFiles:
				if at < 0 || reflect.DeepEqual(now.Machines[at].Values, c.m.Values) && now.Machines[at].Files == c.m.Files {
					continue
				}
				what = ": a right was not given: " + n
				if c.kind == lessValues || c.kind == lessFiles {
					what = ": a right was not taken back: " + n
				}
			}
			if line := "Your last yes on this computer did not go through" + what + again; !slices.Contains(lines, line) {
				lines = append(lines, line)
			}
		}
	}
	return lines
}

// CodeUnsent is said while the hub has not got the list with a new recovery code (signing.Disk.CodeUnsent).
const CodeUnsent = "Your new recovery code is not with your hub yet. Keep both codes until it is."
