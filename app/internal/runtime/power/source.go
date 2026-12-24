package power

import (
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Source is the power source Start started (handoff.md §3, D-184, D-186).
type Source struct {
	// Name is iokit (macOS), logind (Linux), windows or none: nothing announces sleep (WSL 2, no
	// logind, a refused lock, a darwin build without cgo, a PC that gives no notices).
	Name string
	// Announces tells whether sleep is announced before it happens; hello.capabilities carries
	// sleep_events only then.
	Announces bool
	// Budget is how long a will_sleep may hold the sleep (SleepBudget); zero when nothing announces.
	Budget time.Duration
	// Fault is why Windows gives this PC no notices, for lunafold doctor (D-429).
	Fault string
}

// isWSL tells whether this Linux runs inside WSL: the distribution's name is set, Windows' interop
// is registered, or the kernel release names Microsoft (WSL 2 ends in microsoft-standard-WSL2, WSL 1
// in Microsoft). A kernel the owner built has another release, hence the other two signs.
func isWSL(distroName, osRelease string, interop bool) bool {
	return distroName != "" || interop || strings.Contains(strings.ToLower(osRelease), "microsoft")
}

// SleepBudget is the will_sleep budget under a system limit of delayMax (logind's
// InhibitDelayMaxUSec): the smaller of limit (sleepFlushBudgetMs) and delayMax less
// sleepBudgetMarginMs, never under 1 s (D-184).
func SleepBudget(limit, delayMax time.Duration) time.Duration {
	b := min(limit, delayMax-time.Duration(contract.SleepBudgetMarginMs)*time.Millisecond)
	return max(b, time.Second)
}
