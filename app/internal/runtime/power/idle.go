package power

import "time"

// OwnerIdle is how long nobody has used this computer (push.md §4): the shorter of the time its keyboard and mouse have
// been still and the time since a terminal of one of pids read what was typed there, which is all that shows over SSH
// and in WSL 2. false: neither is known.
func OwnerIdle(pids []int64) (time.Duration, bool) {
	idle, known := systemIdle()
	for _, pid := range pids {
		if d, ok := terminalIdle(pid); ok && (!known || d < idle) {
			idle, known = d, true
		}
	}
	return idle, known
}
