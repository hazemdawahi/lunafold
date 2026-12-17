package agentstate_test

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// suspendingLeases adds the lease manager's Suspended to the fake oracle: a fenced lease marked
// suspended waits for welcome.leases after a reconnect (modes.md §5.5); it is not held elsewhere.
type suspendingLeases struct {
	*fakes.Leases
	mu        sync.Mutex
	suspended map[string]bool
}

func (l *suspendingLeases) Suspended(sessionID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.suspended[sessionID]
}

func (l *suspendingLeases) suspend(sessionID string) {
	l.mu.Lock()
	l.suspended[sessionID] = true
	l.mu.Unlock()
	l.Fence(sessionID)
}

func (l *suspendingLeases) end(sessionID string) {
	l.mu.Lock()
	delete(l.suspended, sessionID)
	l.mu.Unlock()
}

// socketRouter answers no welcome while down, like the device socket between connections.
type socketRouter struct {
	contract.RouterClient
	down atomic.Bool
}

func (r *socketRouter) Welcome() (contract.DeviceWelcomeMsg, bool) {
	if r.down.Load() {
		return contract.DeviceWelcomeMsg{}, false
	}
	return r.RouterClient.Welcome()
}

// A lease lost while the socket is down (a 4409, a suspension that ends lost) still names the
// conflict branch after the device (state.md §13.4), not "device".
func TestABranchMadeWhileTheSocketIsDownKeepsTheDeviceName(t *testing.T) {
	w := newWorld()
	var router *socketRouter
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) {
		router = &socketRouter{RouterClient: d.Router}
		d.Router = router
	})
	lap.run(t)
	router.down.Store(true)
	base := prompt(t, "u1", lap.space, 1, "start")
	w.storage.SetSessionLease(sid, 2, machineID, "", "")
	w.commitAs(t, machineID, "cloud", 2, lap.logical(t, base+reply(t, "a1", "msg_1", lap.space, 2, text("remote"))))
	lap.writeTranscript(t, base+reply(t, "a2", "msg_2", lap.space, 3, text("local")))
	if err := lap.s.OnStaleEpoch(context.Background(), sid, 2); err != nil {
		t.Fatal(err)
	}
	want := []string{"conflicts/sessions/" + sid + "/MacBook-20261201T100000Z/transcript.jsonl"}
	if got := w.storedUnder(t, "conflicts/sessions/"+sid+"/"); !slices.Equal(got, want) {
		t.Fatalf("conflict branch = %v", got)
	}
}

func TestASuspendedLeaseNeitherUploadsNorBranches(t *testing.T) {
	w := newWorld()
	var leases *suspendingLeases
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) {
		leases = &suspendingLeases{Leases: d.Leases.(*fakes.Leases), suspended: map[string]bool{}}
		d.Leases = leases
	})
	l1 := prompt(t, "u1", lap.space, 1, "start")
	lap.writeTranscript(t, l1)
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.run(t)

	// the socket dropped: the agent keeps writing while the lease waits for welcome.leases
	leases.suspend(sid)
	l2 := reply(t, "a1", "msg_1", lap.space, 2, text("written while suspended"))
	lap.appendTranscript(t, l2)
	lap.run(t)
	if got, _ := w.stored(t, transcriptLP); got != lap.logical(t, l1) {
		t.Fatalf("committed while suspended: %q", got)
	}
	if b := w.storedUnder(t, "conflicts/"); len(b) != 0 {
		t.Fatalf("the holder's own lines went to a conflict branch while suspended: %v", b)
	}

	// confirmed at the same epoch: the buffered lines go up as the holder's
	leases.end(sid)
	lap.leases.Resume(sid)
	lap.run(t)
	if got, _ := w.stored(t, transcriptLP); got != lap.logical(t, l1+l2) {
		t.Fatalf("after the confirmation: %q", got)
	}
	if b, ws := w.storedUnder(t, "conflicts/"), lap.s.Warnings(); len(b) != 0 || len(ws) != 0 {
		t.Fatalf("branches %v, warnings %+v", b, ws)
	}

	// suspended again and then lost to the machine: the lines written meanwhile become a branch
	leases.suspend(sid)
	l3 := reply(t, "a2", "msg_2", lap.space, 3, text("written before the loss was known"))
	lap.appendTranscript(t, l3)
	lap.run(t)
	machineLine := reply(t, "a9", "msg_9", lap.space, 5, text("machine work"))
	w.storage.SetSessionLease(sid, 2, machineID, "", "")
	w.commitAs(t, machineID, "cloud", 2, lap.logical(t, l1+l2+machineLine))
	leases.end(sid)
	lap.leases.Lose(sid)
	if err := lap.s.RunOnce(context.Background()); !contract.IsCode(err, contract.CodeStaleEpoch) {
		t.Fatalf("RunOnce = %v, want stale_epoch", err)
	}
	b := w.storedUnder(t, "conflicts/sessions/"+sid+"/")
	if len(b) != 1 {
		t.Fatalf("conflict branch = %v", b)
	}
	if got, _ := w.stored(t, b[0]); got != lap.logical(t, l1+l2+l3) {
		t.Fatalf("branch content = %q", got)
	}
	if got := lap.readTranscript(t); got != l1+l2+machineLine {
		t.Fatalf("not re-materialized: %q", got)
	}
}
