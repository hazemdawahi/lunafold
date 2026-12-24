package sync

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// overdueLease is a lease oracle whose lease passed its fence deadline while the process was
// stopped: the first CheckDeadlines after due is set fences it, and fence loses it for the session
// folder as the runtime does (Syncer.OnLeaseLost).
type overdueLease struct {
	due   atomic.Bool
	fence func()
}

func (o *overdueLease) Held(string) (int64, bool)               { return 0, false }
func (o *overdueLease) LastHolder(string) (int64, bool)         { return 0, false }
func (o *overdueLease) Registrar(string) bool                   { return false }
func (o *overdueLease) Watch(func(contract.LeaseChange)) func() { return func() {} }
func (o *overdueLease) CheckDeadlines() {
	if o.due.CompareAndSwap(true, false) {
		o.fence()
	}
}

// A process stopped past a lease's fence deadline (SIGSTOP, a paused VM) wakes with its upload
// long due. The overdue fence goes first: the session folder's late edits become conflict copies
// and are never committed at their paths; edits elsewhere commit normally (modes.md §5.5, state.md
// §8.2).
func TestCommitWaitsForAnOverdueFence(t *testing.T) {
	c := newCluster(t)
	o := &overdueLease{}
	d := c.device("laptop", contract.DeviceLaptop, withLeases(o))
	lastAck := time.Now().Add(-time.Minute)
	o.fence = func() { d.s.OnLeaseLost(testNS, "proj", lastAck, time.Now()) }
	d.write("proj/late.txt", "written after the lease was lost")
	d.write("other.txt", "outside the session folder")
	o.due.Store(true)
	_ = d.s.Rescan(testCtx(t), testNS) // its commit waits for the loss; the rounds after it commit
	inProj := func() []string {
		var out []string
		for _, p := range c.remotePaths("proj") {
			if strings.HasPrefix(p, "proj/") {
				out = append(out, p)
			}
		}
		return out
	}
	eventually(t, 10*time.Second, "other.txt and one file under proj committed", func() bool {
		_, other := c.entry("other.txt")
		return other && len(inProj()) == 1
	})
	c.noEntry("proj/late.txt")
	if got := inProj(); !strings.HasPrefix(got[0], "proj/late (conflict from ") {
		t.Fatalf("proj holds %v; want only a conflict copy of late.txt", got)
	}
	if len(d.warnings(contract.WarnLeaseLostEdits)) != 1 {
		t.Fatal("no lease_lost_edits warning")
	}
}
