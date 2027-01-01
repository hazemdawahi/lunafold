package contract

import "slices"

// lostAgainMs is how long a machine that was lost still counts for a computer that comes in with the recovery code after another one did:
// that one may have broken before it had signed everything again.
const lostAgainMs = HistoryRetentionDays * 24 * 3600 * 1000

// LostMachine is a machine that the person lost, as the list before the one of the code has it. Until is the time of the list that took it
// off: it saw nothing that was signed after that.
type LostMachine struct {
	Machine
	Until int64
}

// LostSince gives the lost machines of whose earlier work the machine me has not seen all (trust.md §16.1, state.md §18.8): those that a list of
// the recovery code names as lost, each as the list before that one has it. lists are all that me follows (ChangeBook.Since), and read is the
// number of the list at which me had looked at everything the hub has; 0: never.
//
// A list from before me counts only when the code brought me in as well, and not long after it.
func LostSince(lists []TakenList, me string, read int64) (lost []LostMachine) {
	find := func(l TakenList, id string) int {
		return slices.IndexFunc(l.Machines, func(m Machine) bool { return m.ID == id })
	}
	mine := slices.IndexFunc(lists, func(l TakenList) bool { return find(l, me) >= 0 })
	if mine < 0 {
		return nil
	}
	for i, l := range lists {
		if i == 0 || l.By != ByRecovery || l.N <= read {
			continue
		}
		if i < mine && (lists[mine].By != ByRecovery || lists[mine].At-l.At > lostAgainMs) {
			continue
		}
		for _, id := range l.Lost {
			if at := find(lists[i-1], id); at >= 0 && find(l, id) < 0 && id != me {
				lost = append(lost, LostMachine{lists[i-1].Machines[at], l.At})
			}
		}
	}
	return lost
}
