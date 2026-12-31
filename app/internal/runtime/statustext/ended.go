package statustext

import (
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Ended says why the connection ended for good, and the way back; "" while it did not, and when a line of st.Unsigned says it: that one
// has the day too. Setup knows whether this computer made its hub or joined it, and names the rest of the way. of is the machine that this one is
// a copy of.
func Ended(st contract.DaemonStatus, of string) string {
	if !st.Router.Stopped {
		return ""
	}
	code := contract.CodeUnauthorized
	if why := st.Router.LastError; why != nil {
		code = why.Code
	}
	switch code {
	case contract.CodeUnauthorized, contract.CodeForbidden:
		if slices.ContainsFunc(st.Unsigned, func(l string) bool { return strings.HasSuffix(l, ": "+contract.SetupCommand("")) }) {
			return ""
		}
		return TakenOff
	case contract.ErrorCode(contract.WarnDuplicateInstance):
		return "This computer is a copy of " + of + ", which is connected and goes on. Nothing syncs here, and your files stay. To add this one as a computer " +
			"of its own: `" + contract.SetupCommand("") + "`."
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
