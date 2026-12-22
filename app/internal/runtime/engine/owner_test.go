package engine

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// desk is a computer with terminals: an adapter that lists them, and how long nobody has used it.
type desk struct {
	*tAdapter
	mu    sync.Mutex
	pids  []int64
	idle  time.Duration
	known bool
	asked [][]int64 // the pids OwnerIdle was asked about
}

func (d *desk) Terminals([]contract.LocalSpace) []int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.pids)
}

func (d *desk) ownerIdle(pids []int64) (time.Duration, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = append(d.asked, pids)
	return d.idle, d.known
}

func (d *desk) set(idle time.Duration, known bool, pids ...int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.idle, d.known, d.pids = idle, known, pids
}

func newDesk(t *testing.T) (*harness, *desk) {
	t.Helper()
	d := &desk{}
	h := newHarness(t, func(deps *Deps) {
		d.tAdapter = deps.Adapter.(*tAdapter)
		deps.Adapter, deps.OwnerIdle = d, d.ownerIdle
	})
	return h, d
}

// owners lists the presence.owner the router got.
func (h *harness) owners() []bool {
	var out []bool
	for _, m := range testrouter.OfType[*contract.PresenceOwnerMsg](h.r) {
		out = append(out, m.Active)
	}
	return out
}

// look moves the clock by a few looks at the computer.
func (h *harness) look() {
	h.advance(3*time.Duration(contract.OwnerCheckIntervalMs)*time.Millisecond, 5*time.Second)
	settle()
}

func (h *harness) wantOwners(what string, want ...bool) {
	h.t.Helper()
	if got := h.owners(); !slices.Equal(got, want) {
		h.t.Fatalf("%s: presence.owner %v, want %v", what, got, want)
	}
}

// While a session is open in a terminal here the router learns when somebody starts and stops using the laptop, each
// once: used means within notifyTouchedMs. A computer that cannot tell counts as unused (push.md §4).
func TestOwnerChangesAreSentOnce(t *testing.T) {
	h, d := newDesk(t)
	touched := time.Duration(contract.NotifyTouchedMs) * time.Millisecond
	d.set(time.Second, true)
	h.look()
	h.wantOwners("no terminal is open")
	d.set(time.Second, true, 71, 72)
	h.look()
	h.wantOwners("a terminal opened", true)
	d.mu.Lock()
	if asked := d.asked[len(d.asked)-1]; !slices.Equal(asked, []int64{71, 72}) {
		t.Fatalf("asked about the terminals %v", asked)
	}
	d.mu.Unlock()
	d.set(touched-time.Second, true, 71)
	h.look()
	h.wantOwners("used a moment within the limit", true)
	d.set(touched, true, 71)
	h.look()
	h.wantOwners("nobody used it for notifyTouchedMs", true, false)
	d.set(0, false, 71)
	h.look()
	h.wantOwners("the computer cannot tell", true, false)
	d.set(0, true, 71)
	h.look()
	h.wantOwners("somebody is back", true, false, true)
	d.set(0, false, 71)
	h.look()
	h.wantOwners("the computer cannot tell any more", true, false, true, false)
}

// A terminal's lease request looks at once: a question can come seconds after the terminal opened. After a welcome and
// a sleep the router takes nobody to be here, so it hears again that somebody is; asleep, nothing is sent.
func TestOwnerIsToldAgainAfterAWelcomeAndASleep(t *testing.T) {
	h, d := newDesk(t)
	h.tuiLeases(3)
	d.set(time.Second, true, 71)
	told := func(what string, n int) {
		t.Helper()
		h.waitFor(what, func([]contract.Message) bool { return len(h.owners()) == n })
	}
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_started"); err != nil {
		t.Fatal(err)
	}
	told("presence.owner at the lease request", 1)
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{}})
	told("presence.owner after a welcome", 2)
	go h.e.Sleep(contract.ContinuationSleep, "system_sleep", linuxBudget)
	h.waitFor("presence.sleeping", func([]contract.Message) bool { return countType[*contract.PresenceSleepingMsg](h) == 1 })
	h.look()
	h.wantOwners("asleep", true, true)
	h.e.Wake(true)
	h.look()
	h.wantOwners("awake again", true, true, true)
}

// A presence.owner without an ack closes the socket, and the router takes nobody after the next hello: the next look
// tells it again.
func TestOwnerIsToldAgainWhenTheCallFailed(t *testing.T) {
	h, d := newDesk(t)
	h.on(contract.TypePresenceOwner, func(contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeUnavailable, "no ack")
	})
	d.set(time.Second, true, 71)
	h.look()
	failed := len(h.owners())
	if failed == 0 || slices.Contains(h.owners(), false) {
		t.Fatalf("presence.owner %v", h.owners())
	}
	h.on(contract.TypePresenceOwner, nil)
	h.look()
	if n := len(h.owners()); n != failed+1 {
		t.Fatalf("%d presence.owner after the router answered again, want one more than %d", n, failed)
	}
}
