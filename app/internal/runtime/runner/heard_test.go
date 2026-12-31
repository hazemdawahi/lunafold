//go:build !windows

package runner

import (
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
)

// A report goes out right after a new list was taken, also when no job changed: its `list` is how the others see that this server
// has heard of a removal (jobs.md §15.6).
func TestAReportAfterANewList(t *testing.T) {
	s := newStartRig(t)
	s.g.run(t)
	last := func() (n int64) {
		for _, m := range fakews.OfType[*contract.DeviceStatusMsg](s.g.router) {
			if m.Status.Report != nil {
				n = int64(m.Status.Report.List)
			}
		}
		return n
	}
	eventually(t, "the first report", func() bool { return s.g.health(t).State == StateReady && last() > 0 })
	// The first seconds of a server have news of their own: only one that is quiet proves that the list was the reason.
	sent := func() int { return len(fakews.OfType[*contract.DeviceStatusMsg](s.g.router)) }
	for n := -1; n != sent(); time.Sleep(contract.DeviceStatusMinIntervalMs * 3 / 2 * time.Millisecond) {
		n = sent()
	}
	next := s.by.Change(func(l *contract.MachineList) { l.Machines[0].Name = "Studio" })
	if err := s.g.router.Push(&contract.TrustChangedMsg{N: next.List}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a report with the new list", func() bool { return last() == int64(next.List) })
}
