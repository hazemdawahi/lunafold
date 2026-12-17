package leases

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

var t0 = time.Unix(1_800_000_000, 0)

type rig struct {
	m       *Manager
	clock   *fakes.Clock
	mono    time.Duration
	monoMu  sync.Mutex
	router  *testrouter.Router
	changes []contract.LeaseChange
	chMu    sync.Mutex
}

func newRig(t *testing.T, dir string) *rig {
	r := &rig{clock: fakes.NewClock(t0), router: testrouter.New()}
	r.m = New(Config{Router: r.router, Clock: r.clock, StateDir: dir, Mono: func() time.Duration {
		r.monoMu.Lock()
		defer r.monoMu.Unlock()
		return r.mono
	}})
	r.m.Watch(func(c contract.LeaseChange) {
		r.chMu.Lock()
		r.changes = append(r.changes, c)
		r.chMu.Unlock()
	})
	return r
}

// advance moves wall and monotonic time together (awake).
func (r *rig) advance(d time.Duration) {
	r.monoMu.Lock()
	r.mono += d
	r.monoMu.Unlock()
	r.clock.Advance(d)
}

func (r *rig) kinds() []contract.LeaseChangeKind {
	r.chMu.Lock()
	defer r.chMu.Unlock()
	var out []contract.LeaseChangeKind
	for _, c := range r.changes {
		out = append(out, c.Kind)
	}
	return out
}

func lease(sid string, epoch int64) contract.Lease {
	return contract.Lease{SessionID: sid, Epoch: epoch, Kind: contract.RunnerACP, Status: contract.LeaseGranted}
}

func TestGrantHeldAndSelfFenceAt45s(t *testing.T) {
	r := newRig(t, "")
	if !r.m.Grant(lease("s1", 3)) {
		t.Fatal("grant refused")
	}
	if e, ok := r.m.Held("s1"); !ok || e != 3 {
		t.Fatal("not held")
	}
	if r.m.Grant(lease("s1", 2)) {
		t.Fatal("older epoch accepted")
	}
	r.advance(44 * time.Second)
	r.m.CheckDeadlines()
	if _, ok := r.m.Held("s1"); !ok {
		t.Fatal("fenced before 45 s")
	}
	r.advance(time.Second)
	r.m.CheckDeadlines()
	if _, ok := r.m.Held("s1"); ok || !r.m.Fenced("s1") {
		t.Fatal("not fenced at ttl - margin")
	}
	if got := r.m.HeldForHello(); len(got) != 1 || got[0].Epoch != 3 {
		t.Fatalf("hello.held must keep fenced leases: %v", got)
	}
	if k := r.kinds(); len(k) != 2 || k[0] != contract.LeaseChangeGranted || k[1] != contract.LeaseChangeFenced {
		t.Fatalf("changes %v", k)
	}
}

func TestFenceWhenEitherClockPassed(t *testing.T) {
	// Wall clock jumps (sleep) while the monotonic clock stood still.
	r := newRig(t, "")
	r.m.Grant(lease("s1", 1))
	r.clock.Advance(50 * time.Second)
	r.m.CheckDeadlines()
	if !r.m.Fenced("s1") {
		t.Fatal("wall clock deadline ignored")
	}
	// Monotonic passes while the wall clock was set back.
	r2 := newRig(t, "")
	r2.m.Grant(lease("s2", 1))
	r2.monoMu.Lock()
	r2.mono += 46 * time.Second
	r2.monoMu.Unlock()
	r2.m.CheckDeadlines()
	if !r2.m.Fenced("s2") {
		t.Fatal("monotonic deadline ignored")
	}
}

func TestRenewExtendsAndOkFalseLoses(t *testing.T) {
	r := newRig(t, "")
	r.m.Grant(lease("s1", 1))
	r.m.Grant(lease("s2", 4))
	exp := t0.Add(90 * time.Second).UnixMilli()
	r.router.SetRespond(func(msg contract.Message) (any, error) {
		rn := msg.(*contract.LeaseRenewMsg)
		var out contract.LeaseRenewResult
		for _, h := range rn.Leases {
			out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: h.SessionID, Epoch: h.Epoch, OK: h.SessionID == "s1", ExpiresAt: &exp})
		}
		return out, nil
	})
	r.advance(30 * time.Second)
	r.m.renewOnce(context.Background())
	if _, ok := r.m.Held("s2"); ok {
		t.Fatal("ok:false must lose the lease")
	}
	if e, ok := r.m.LastHolder("s2"); !ok || e != 4 {
		t.Fatal("lost lease not recorded as last holder")
	}
	r.advance(40 * time.Second) // 70 s after grant, 40 s after the renew.
	r.m.CheckDeadlines()
	if _, ok := r.m.Held("s1"); !ok {
		t.Fatal("renewed lease fenced")
	}
	st := r.m.Status()
	if len(st) != 1 || st[0].ExpiresAt != exp {
		t.Fatalf("status %+v", st)
	}
	renews := testrouter.OfType[*contract.LeaseRenewMsg](r.router)
	if len(renews) != 1 || len(renews[0].Leases) != 2 {
		t.Fatalf("renews %+v", renews)
	}
}

func TestRenewSkippedOfflineAndForFenced(t *testing.T) {
	r := newRig(t, "")
	r.m.Grant(lease("s1", 1))
	r.router.SetState(contract.ConnDisconnected)
	r.m.renewOnce(context.Background())
	if len(r.router.Sent()) != 0 {
		t.Fatal("renew sent offline")
	}
	r.router.SetState(contract.ConnReady)
	r.m.Fence("s1")
	r.m.renewOnce(context.Background())
	if len(r.router.Sent()) != 0 {
		t.Fatal("fenced lease renewed")
	}
}

func TestRunLoopRenewsEvery20s(t *testing.T) {
	r := newRig(t, "")
	r.router.SetRespond(func(msg contract.Message) (any, error) {
		rn := msg.(*contract.LeaseRenewMsg)
		var out contract.LeaseRenewResult
		for _, h := range rn.Leases {
			out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: h.SessionID, Epoch: h.Epoch, OK: true})
		}
		return out, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.m.Run(ctx)
	r.m.Grant(lease("s1", 1)) // kicks an immediate renew
	if !r.router.WaitFor(2*time.Second, func(ms []contract.Message) bool { return len(ms) >= 1 }) {
		t.Fatal("no renew after grant")
	}
	for i := 0; i < 5; i++ {
		time.Sleep(5 * time.Millisecond)
		r.advance(20 * time.Second)
		want := i + 2
		if !r.router.WaitFor(2*time.Second, func(ms []contract.Message) bool { return len(ms) >= want }) {
			t.Fatalf("renew %d missing", want)
		}
	}
	if _, ok := r.m.Held("s1"); !ok {
		t.Fatal("lease fenced although renewed")
	}
}

func TestSuspendReconcile(t *testing.T) {
	r := newRig(t, "")
	r.m.Grant(lease("keep", 2))
	r.m.Grant(lease("gone", 5))
	r.m.Grant(lease("fenced", 7))
	r.m.Fence("fenced")
	r.m.SuspendAll()
	if _, ok := r.m.Held("keep"); ok || !r.m.Suspended("keep") {
		t.Fatal("suspended lease still held")
	}
	server := t0.UnixMilli() + 1000
	welcome := []contract.Lease{
		{SessionID: "keep", Epoch: 2, ExpiresAt: server + 60_000, Status: contract.LeaseActive},
		{SessionID: "fenced", Epoch: 7, Status: contract.LeaseActive},
		{SessionID: "other", Epoch: 1, Status: contract.LeaseActive},
	}
	res := r.m.Reconcile(welcome, server)
	if len(res.Confirmed) != 1 || res.Confirmed[0].SessionID != "keep" || len(res.Lost) != 1 || res.Lost[0].SessionID != "gone" ||
		len(res.FencedListed) != 1 || len(res.Unknown) != 1 || res.Unknown[0].SessionID != "other" {
		t.Fatalf("reconcile %+v", res)
	}
	if _, ok := r.m.Held("keep"); !ok {
		t.Fatal("confirmed lease not resumed")
	}
	if _, ok := r.m.Lease("gone"); ok {
		t.Fatal("lost lease kept")
	}
	// Fencing follows the router's expiresAt: 60 s left - 15 s margin.
	r.advance(44 * time.Second)
	r.m.CheckDeadlines()
	if _, ok := r.m.Held("keep"); !ok {
		t.Fatal("fenced early")
	}
	r.advance(2 * time.Second)
	r.m.CheckDeadlines()
	if !r.m.Fenced("keep") {
		t.Fatal("not fenced after the confirmed deadline")
	}
	kinds := r.kinds()
	want := []contract.LeaseChangeKind{"granted", "granted", "granted", "fenced", "fenced", "fenced", "resumed", "lost", "fenced"}
	if len(kinds) != len(want) {
		t.Fatalf("changes %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("changes %v", kinds)
		}
	}
}

func TestOkRenewResumesSuspended(t *testing.T) {
	r := newRig(t, "")
	r.m.Grant(lease("s1", 1))
	r.m.SuspendAll()
	r.router.SetRespond(func(msg contract.Message) (any, error) {
		return contract.LeaseRenewResult{Leases: []contract.LeaseRenewal{{SessionID: "s1", Epoch: 1, OK: true}}}, nil
	})
	r.m.renewOnce(context.Background())
	if _, ok := r.m.Held("s1"); !ok {
		t.Fatal("ok renew did not resume")
	}
}

func TestReleaseLastHolderRegistrarPersisted(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir)
	r.m.SetRegistrar("new")
	if !r.m.Registrar("new") {
		t.Fatal("registrar")
	}
	r.m.Grant(lease("s1", 3))
	r.m.MarkRevoking("s1", 3)
	if l, _ := r.m.Lease("s1"); l.Status != contract.LeaseRevoking {
		t.Fatal("revoking")
	}
	r.m.ClearRevoking("s1", 3)
	if r.m.Released("s1", 2) {
		t.Fatal("release of another epoch accepted")
	}
	if !r.m.Released("s1", 3) {
		t.Fatal("release failed")
	}
	if r.m.Grant(lease("s1", 3)) {
		t.Fatal("re-grant of a released epoch accepted")
	}
	r2 := newRig(t, dir)
	if e, ok := r2.m.LastHolder("s1"); !ok || e != 3 || !r2.m.Registrar("new") {
		t.Fatal("state not persisted")
	}
	r2.m.SeenEpoch("s1", 4)
	r2.m.SeenEpoch("new", 1)
	if _, ok := r2.m.LastHolder("s1"); ok || r2.m.Registrar("new") {
		t.Fatal("higher epoch must end last-holder and registrar rights")
	}
	r2.m.Grant(lease("req_1", 1))
	r2.m.Rekey("req_1", "sess-uuid")
	if e, ok := r2.m.Held("sess-uuid"); !ok || e != 1 {
		t.Fatal("rekey")
	}
}

// A process that dies holding leases (crash, power loss) never ends them; the next process on the
// same state directory is their last holder, so A3 (handoff.md §2.2, §9) can commit the transcript
// tail the dead process had not uploaded (docs/chaos/chaos-power.md P5).
func TestLeasesHeldAtACrashMakeTheNextProcessTheLastHolder(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir)
	r.m.Grant(lease("s1", 4))
	r.m.Grant(lease("req_2", 1))
	r.m.Rekey("req_2", "s2")
	// The process dies here: nothing releases or loses the leases.
	r2 := newRig(t, dir)
	if e, ok := r2.m.LastHolder("s1"); !ok || e != 4 {
		t.Fatalf("LastHolder(s1) = %d, %v after a crash; want 4, true", e, ok)
	}
	if e, ok := r2.m.LastHolder("s2"); !ok || e != 1 {
		t.Fatalf("LastHolder(s2) = %d, %v after a crash; want 1, true (the rekeyed session.create lease)", e, ok)
	}
	if _, ok := r2.m.Held("s1"); ok {
		t.Fatal("the next process holds the dead process's lease")
	}
	if r2.m.Grant(lease("s1", 4)) {
		t.Fatal("a grant of the dead process's epoch was accepted")
	}
	if !r2.m.Grant(lease("s1", 5)) {
		t.Fatal("the next epoch was refused")
	}
	if _, ok := r2.m.LastHolder("s1"); ok {
		t.Fatal("a held lease is not a last-holder record")
	}
	r2.m.SeenEpoch("s2", 2)
	if _, ok := r2.m.LastHolder("s2"); ok {
		t.Fatal("a newer epoch elsewhere must end the last-holder record")
	}
	if !r2.m.Released("s1", 5) {
		t.Fatal("release failed")
	}
	r3 := newRig(t, dir)
	if e, ok := r3.m.LastHolder("s1"); !ok || e != 5 {
		t.Fatalf("LastHolder(s1) = %d, %v after a release and a restart; want 5, true", e, ok)
	}
	if _, ok := r3.m.LastHolder("s2"); ok {
		t.Fatal("the record ended by SeenEpoch came back after a restart")
	}
}

// A process that stalled through its renews confirms its lease before it commits as the holder
// (modes.md §5.6): a recent ok renew is enough, an old one is renewed now, ok:false loses it.
func TestConfirmRenewsWhenTheLastAckIsOld(t *testing.T) {
	r := newRig(t, "")
	r.m.Grant(lease("s1", 1))
	var gone sync.Mutex
	routerHasIt := true
	r.router.SetRespond(func(msg contract.Message) (any, error) {
		gone.Lock()
		ok := routerHasIt
		gone.Unlock()
		var out contract.LeaseRenewResult
		for _, h := range msg.(*contract.LeaseRenewMsg).Leases {
			out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: h.SessionID, Epoch: h.Epoch, OK: ok})
		}
		return out, nil
	})
	renews := func() int { return len(testrouter.OfType[*contract.LeaseRenewMsg](r.router)) }
	r.advance(15 * time.Second)
	if !r.m.Confirm(context.Background(), "s1", 1) || renews() != 0 {
		t.Fatalf("a lease acked 15 s ago must be confirmed without a renew (%d renews)", renews())
	}
	if r.m.Confirm(context.Background(), "s1", 2) {
		t.Fatal("another epoch confirmed")
	}
	r.advance(20 * time.Second) // 35 s after the ack: the process missed a renew
	if !r.m.Confirm(context.Background(), "s1", 1) || renews() != 1 {
		t.Fatalf("an ok renew must confirm (%d renews)", renews())
	}
	if got := r.m.LastAck("s1"); !got.Equal(t0.Add(35 * time.Second)) {
		t.Fatalf("last ack %v", got)
	}
	r.advance(25 * time.Second)
	r.router.SetState(contract.ConnDisconnected)
	if r.m.Confirm(context.Background(), "s1", 1) || renews() != 1 {
		t.Fatal("confirmed offline")
	}
	r.router.SetState(contract.ConnReady)
	gone.Lock()
	routerHasIt = false
	gone.Unlock()
	if r.m.Confirm(context.Background(), "s1", 1) {
		t.Fatal("confirmed a lease the router ended")
	}
	k := r.kinds()
	if _, held := r.m.Held("s1"); held || len(k) == 0 || k[len(k)-1] != contract.LeaseChangeLost {
		t.Fatalf("the lease was not lost: %v", k)
	}
}
