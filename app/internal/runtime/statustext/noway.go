package statustext

import (
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// NoList begins the line of a computer that is on no list of machines (trust.md §11.4).
const NoList = "This computer is on no list yet"

// Under is w for the files of st. Without a hub, or on no list, none of them goes, whatever the last answer was: each line says that, and
// the first ones say what to do.
func (w Words) Under(st contract.DaemonStatus) Words {
	switch {
	case HubGone(st.Router.LastError):
		w.NoWay = "your hub is gone"
	case slices.ContainsFunc(st.Unsigned, func(line string) bool { return strings.HasPrefix(line, NoList) }):
		w.NoWay = "this computer is on no list of machines"
	}
	return w
}
