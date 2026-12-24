package leases

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// The router may have withdrawn a pushed grant before its ack arrived (modes.md §5.4), so the ack alone confirms
// nothing: an agent starts only after an answer for that epoch, an ok renew or a welcome (§5.2 item 10, D-404).
func TestAPushedGrantIsConfirmedOnlyByAnAnswer(t *testing.T) {
	r := newRig(t, "")
	answer := func(ok bool, err error) {
		r.router.SetRespond(func(msg contract.Message) (any, error) {
			res := renewOK(msg)
			for i := range res.Leases {
				res.Leases[i].OK = ok
			}
			return res, err
		})
	}
	renews := func() int { return len(testrouter.OfType[*contract.LeaseRenewMsg](r.router)) }
	confirm := func(sid string) bool { return r.m.Confirm(context.Background(), sid, 1) }

	r.m.Grant(lease("s1", 1))
	answer(true, contract.NewError(contract.CodeUnavailable, "no answer"))
	if confirm("s1") {
		t.Fatal("confirmed without an answer")
	}
	if _, held := r.m.Held("s1"); !held {
		t.Fatal("no answer is not a loss")
	}
	answer(true, nil)
	if !confirm("s1") || renews() != 2 {
		t.Fatalf("an ok renew must confirm the grant (%d renews)", renews())
	}
	if !confirm("s1") || renews() != 2 {
		t.Fatal("asked again although the router has just answered")
	}

	r.m.Grant(lease("s2", 1))
	r.m.SuspendAll()
	r.m.Reconcile([]contract.Lease{{SessionID: "s2", Epoch: 1, Status: contract.LeaseActive}}, t0.UnixMilli())
	if !confirm("s2") || renews() != 2 {
		t.Fatal("a welcome that lists the lease confirms it")
	}

	r.m.Grant(lease("s3", 1))
	answer(false, nil)
	if confirm("s3") {
		t.Fatal("confirmed a grant that the router withdrew")
	}
	if _, known := r.m.Lease("s3"); known {
		t.Fatal("the withdrawn grant is still here")
	}
}

// Between the agent's session/new and the ack of session.register, which a dropped connection can delay, the router
// may know the lease by the request's id or by the session's. Both are named, and an answer to either counts.
func TestANewSessionsLeaseHasBothNamesUntilItIsRegistered(t *testing.T) {
	both := []contract.HeldLease{{SessionID: "req_1", Epoch: 1}, {SessionID: "sess", Epoch: 1}}
	made := func(t *testing.T) *rig {
		r := newRig(t, "")
		r.m.Grant(lease("req_1", 1))
		r.advance(20 * time.Second)
		l, ok := r.m.Rekey("req_1", "sess")
		if !ok || l.SessionID != "sess" || l.Epoch != 1 {
			t.Fatalf("rekey %+v %v", l, ok)
		}
		if got := r.m.LastAck("sess"); !got.Equal(t0) {
			t.Fatalf("last ack %v, want the grant's", got)
		}
		return r
	}
	names := func(r *rig) []contract.HeldLease {
		r.router.SetRespond(func(msg contract.Message) (any, error) { return renewOK(msg), nil })
		r.m.renewOnce(context.Background())
		sent := testrouter.OfType[*contract.LeaseRenewMsg](r.router)
		return slices.SortedFunc(slices.Values(sent[len(sent)-1].Leases), func(a, b contract.HeldLease) int {
			if a.SessionID < b.SessionID {
				return -1
			}
			return 1
		})
	}
	okFor := func(r *rig, ids ...string) {
		r.router.SetRespond(func(msg contract.Message) (any, error) {
			res := renewOK(msg)
			for i := range res.Leases {
				res.Leases[i].OK = slices.Contains(ids, res.Leases[i].SessionID)
			}
			return res, nil
		})
		r.m.renewOnce(context.Background())
	}

	t.Run("a renew", func(t *testing.T) {
		for _, known := range []string{"req_1", "sess"} {
			r := made(t)
			if got := r.m.HeldForHello(); !slices.Equal(got, both) {
				t.Fatalf("hello.held %v", got)
			}
			if got := names(r); !slices.Equal(got, both) {
				t.Fatalf("lease.renew %v", got)
			}
			r.advance(20 * time.Second)
			okFor(r, known)
			if _, held := r.m.Held("sess"); !held || !r.m.LastAck("sess").Equal(t0.Add(40*time.Second)) {
				t.Fatalf("lost although the router knows it as %s", known)
			}
		}
	})
	t.Run("neither", func(t *testing.T) {
		r := made(t)
		var hooked []Loss
		r.m.OnLoss(func(l Loss) { hooked = append(hooked, l) })
		okFor(r)
		if _, known := r.m.Lease("req_1"); known || len(hooked) != 1 || hooked[0].SessionID != "sess" {
			t.Fatalf("losses %+v, want one of the session", hooked)
		}
	})
	t.Run("a welcome", func(t *testing.T) {
		r := made(t)
		res := r.m.Reconcile([]contract.Lease{{SessionID: "req_1", Epoch: 1, Status: contract.LeaseActive}}, t0.UnixMilli())
		if len(res.Confirmed) != 1 || res.Confirmed[0].SessionID != "sess" || len(res.Lost)+len(res.Unknown) != 0 {
			t.Fatalf("reconcile %+v", res)
		}
	})
	t.Run("once registered", func(t *testing.T) {
		r := made(t)
		r.m.Registered("sess")
		if got := names(r); !slices.Equal(got, both[1:]) {
			t.Fatalf("lease.renew %v", got)
		}
		okFor(r, "req_1")
		if _, known := r.m.Lease("sess"); known {
			t.Fatal("kept although the router no longer knows the session's lease")
		}
	})
	t.Run("a lease that ended", func(t *testing.T) {
		r := newRig(t, "")
		r.m.Grant(lease("req_1", 1))
		r.m.Fence("req_1")
		if _, ok := r.m.Rekey("req_1", "sess"); ok {
			t.Fatal("moved a fenced lease")
		}
		r.m.Lost("req_1", 1)
		if _, ok := r.m.Rekey("req_1", "sess"); ok {
			t.Fatal("moved a lost lease")
		}
	})
}
