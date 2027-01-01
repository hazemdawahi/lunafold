package statustext

import (
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Ended says why the connection ended for good, and the way back; "" while it did not, and when a line of st.Unsigned says it: that one
// has the day too. of is the name that this computer and a copy of it both have; "": not known.
func Ended(st contract.DaemonStatus, of string) string {
	if !st.Router.Stopped {
		return ""
	}
	line := EndedBy(st.Router.LastError, of)
	if line == TakenOff && slices.ContainsFunc(st.Unsigned, func(l string) bool { return strings.HasSuffix(l, ": "+contract.SetupCommand("")) }) {
		return ""
	}
	return line
}

// EndedBy is Ended for the error that ended the connection. Setup knows whether this computer made its hub or joined it, and names the
// rest of the way.
func EndedBy(why *contract.ErrorBody, of string) string {
	code := contract.CodeUnauthorized
	if why != nil {
		code = why.Code
	}
	switch code {
	case contract.CodeUnauthorized, contract.CodeForbidden:
		return TakenOff
	case contract.ErrorCode(contract.WarnDuplicateInstance):
		as, not := "", ""
		if of != "" { // the hub says which of the two came first, so each of them can be the one that nobody knows
			as, not = " as "+of, " Is the other one not yours? Type on a third computer: `lunafold remove \""+of+"\"`."
		}
		return "Nothing syncs here: when this computer last looked, another one with its key was connected" + as + ". Your files stay. To give this " +
			"computer a place of its own: `" + contract.SetupCommand("") + "`." + not
	}
	return "Not connected any more: this Lunafold does not fit your hub. Nothing syncs until you update it: `" + contract.SetupCommand("") + "`."
}

const keyInIt = " a key in it, so it does not sync. Take the key out of the file, then it goes."

// Keys are the lines about files of the agents' settings that hold a key (WarnSettingsContainsSecret), by their names: three, and a number.
func Keys(names []string) (lines []string) {
	for _, n := range names[:min(len(names), manyLines)] {
		lines = append(lines, n+" has"+keyInIt)
	}
	if more := len(names) - len(lines); more > 0 {
		lines = append(lines, Count(int64(more), "more file has", "more files have")+map[bool]string{true: " a key in it, so it does", false: " a key in them, so they do"}[more == 1]+" not sync.")
	}
	return lines
}

// HubHolds says how full the hub is.
func HubHolds(h contract.HubUse) string {
	return "Your hub holds " + Size(h.UsedBytes) + " of " + Size(h.LimitBytes) + "."
}

// AlmostFull reports whether that is news.
func AlmostFull(h *contract.HubUse) bool {
	return h != nil && h.UsedBytes*100 >= h.LimitBytes*contract.StorageWarnPercent
}

// MoreNotes is the last line at the icon when there is more than it shows.
func MoreNotes(n int) string {
	return "And " + Number(int64(n)) + " more. To see all, type: lunafold status"
}
