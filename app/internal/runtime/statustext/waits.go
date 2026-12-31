package statustext

import (
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// WaitLine is something that waits for the person, for `lunafold status`.
func WaitLine(w contract.WaitingYes) string {
	if w.Kind == contract.WaitsNews { // it can end with a command, which has no full stop
		return strings.TrimSuffix(Safe(w.Text), ".") + ". Seen it? Type: lunafold yes"
	}
	return Safe(w.Text) + " To answer, type: lunafold yes"
}

// Waits is all of it in the one line at Lunafold's icon, which opens the page; "" when nothing waits.
func Waits(all []contract.WaitingYes) string {
	questions := 0
	for _, w := range all {
		if w.Kind != contract.WaitsNews {
			questions++
		}
	}
	switch {
	case len(all) == 0:
		return ""
	case len(all) == 1:
		return Safe(all[0].Text)
	case questions == 0:
		return Count(int64(len(all)), "thing", "things") + " changed on your machines"
	}
	return Count(int64(questions), "thing waits", "things wait") + " for your yes"
}

// GuardLine says that deletions wait, by a guard of before the signed lists, or on a server the many changes that the hub holds.
func GuardLine(g contract.LocalGuard) string {
	if g.Reason == string(contract.GuardMassChange) {
		return Count(max(countOf(g.ChangeCount), 1), "changed file waits", "changed files wait") + " for a yes on one of your computers. To answer, type there: lunafold status"
	}
	return Count(g.DeleteCount, "deletion waits", "deletions wait") + " for your answer."
}

// Asked reports whether a warning of the file sync is about the very deletes that all has a question for.
func Asked(all []contract.WaitingYes, w contract.Warning) bool {
	if w.Code != contract.WarnChangeNotUsed || w.Details["reason"] != WaitingDeletes {
		return false
	}
	for _, a := range all {
		if a.Kind == contract.WaitsDeletes && a.ID == w.Details["spaceId"] {
			return true
		}
	}
	return false
}

// WaitingDeletes is the reason of the file sync's warning about deletes that wait for the person (state.md §18.7).
const WaitingDeletes = "deletes"
