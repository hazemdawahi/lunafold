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

// advance moves wall and monotonic time together (awake). Mono waits until both moved, so a check that finds a
// deadline passed by the new monotonic time reads the new wall time after it (the time of its change).
func (r *rig) advance(d time.Duration) {
	r.monoMu.Lock()
	defer r.monoMu.Unlock()
	r.clock.Advance(d)
	r.mono += d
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

// renewOK answers every lease of a lease.renew ok.
func renewOK(msg contract.Message) contract.LeaseRenewResult {
	var out contract.LeaseRenewResult
	for _, h := range msg.(*contract.LeaseRenewMsg).Leases {
		out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: h.SessionID, Epoch: h.Epoch, OK: true})
	}
	return out
}

// A renew waits for its ack up to ackTimeoutMs, as long as the whole fence margin, and the deadline check must not wait
// behind it (modes.md §5.5: at fenceAt the device stops driving the session at once). The router holds the renew sent at
// 20 s while the clock reaches fenceAt (45 s after the grant's renew): the lease is fenced at that check, before the
// router answers, and the ok that comes later does not unfence it.
func TestFenceWhileARenewWaitsForItsAck(t *testing.T) {
	r := newRig(t, "")
	release := make(chan struct{})
	var callsMu sync.Mutex
	calls := 0
	r.router.SetRespond(func(msg contract.Message) (any, error) {
		callsMu.Lock()
		calls++
		held := calls > 1
		callsMu.Unlock()
		if held {
			<-release // the router answers when the test lets it
		}
		return renewOK(msg), nil
	})
	// The fenced change itself: Fenced turns true when the lease is marked, before its watchers hear of it.
	fenced := make(chan contract.LeaseChange, 1)
	r.m.Watch(func(c contract.LeaseChange) {
		if c.Kind == contract.LeaseChangeFenced {
			select {
			case fenced <- c:
			default:
			}
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		r.m.Run(ctx)
		close(done)
	}()
	var answerOnce sync.Once
	answer := func() { answerOnce.Do(func() { close(release) }) }
	defer func() {
		answer()
		cancel()
		<-done
	}()
	renews := func(n int) bool {
		return r.router.WaitFor(2*time.Second, func(ms []contract.Message) bool { return len(ms) >= n })
	}
	r.m.Grant(lease("s1", 1)) // kicks a renew, answered at once: fenceAt is 45 s
	if !renews(1) {
		t.Fatal("no renew after grant")
	}
	r.advance(20 * time.Second)
	if !renews(2) {
		t.Fatal("no renew at 20 s")
	}
	r.advance(25 * time.Second) // fenceAt; the renew sent at 20 s still waits for its ack
	select {
	case c := <-fenced:
		if c.SessionID != "s1" || !c.At.Equal(t0.Add(45*time.Second)) {
			t.Fatalf("fenced change %+v, want s1 at 45 s", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("not fenced at fenceAt: the deadline check waited for the renew's ack")
	}
	answer()
	cancel()
	<-done
	if _, ok := r.m.Held("s1"); ok || !r.m.Fenced("s1") {
		t.Fatal("the late ok renew unfenced the lease")
	}
	if got := r.m.LastAck("s1"); !got.Equal(t0) {
		t.Fatalf("the late ok renew was applied to the fenced lease: last ack %v", got)
	}
}

// An ok renew that lands while CheckDeadlines fences the leases it found due is applied before the check (the lease is
// not due) or after it (a late ok never unfences): no lease is fenced on a deadline an applied ok renew had replaced.
// Here the ok to the renew sent at 30 s lands while the check at 45 s fences a, before it comes to b.
func TestNoFenceOnADeadlineAnOkRenewReplaced(t *testing.T) {
	r := newRig(t, "")
	r.m.Grant(lease("a", 1))
	r.m.Grant(lease("b", 1))
	release := make(chan struct{})
	r.router.SetRespond(func(msg contract.Message) (any, error) {
		<-release
		return renewOK(msg), nil
	})
	r.advance(30 * time.Second)
	renewed := make(chan struct{})
	go func() {
		r.m.renewOnce(context.Background())
		close(renewed)
	}()
	if !r.router.WaitFor(2*time.Second, func(ms []contract.Message) bool { return len(ms) == 1 }) {
		t.Fatal("no renew")
	}
	var once sync.Once
	r.m.Watch(func(c contract.LeaseChange) {
		if c.Kind == contract.LeaseChangeFenced && c.SessionID == "a" {
			once.Do(func() {
				close(release)
				<-renewed // the ok is applied before the check goes on
			})
		}
	})
	r.advance(15 * time.Second)
	r.m.CheckDeadlines()
	if !r.m.Fenced("a") {
		t.Fatal("a not fenced at its deadline")
	}
	if ack := r.m.LastAck("b"); r.m.Fenced("b") && ack.After(t0) {
		t.Fatalf("b fenced at 45 s on a replaced deadline: the ok renew sent at %v had moved it to %v", ack.Sub(t0), ack.Sub(t0)+45*time.Second)
	}
}

// A1 commits space changes once CheckDeadlines returned, trusting that every overdue lease is fenced and that its
// watchers ran Syncer.OnLeaseLost (architecture.md §5.6). A self-fence Run found first and is still announcing counts
// too: CheckDeadlines returns only after its watchers ran.
func TestCheckDeadlinesWaitsForAFenceBeingAnnounced(t *testing.T) {
	r := newRig(t, "")
	inWatcher, proceed := make(chan struct{}), make(chan struct{})
	var inOnce, proceedOnce sync.Once
	r.m.Watch(func(c contract.LeaseChange) {
		if c.Kind == contract.LeaseChangeFenced {
			inOnce.Do(func() { close(inWatcher) })
			<-proceed
		}
	})
	letGo := func() { proceedOnce.Do(func() { close(proceed) }) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		r.m.Run(ctx)
		close(done)
	}()
	defer func() {
		letGo()
		cancel()
		<-done
	}()
	r.m.Grant(lease("s1", 1)) // kicks a renew (acked without result)
	if !r.router.WaitFor(2*time.Second, func(ms []contract.Message) bool { return len(ms) >= 1 }) {
		t.Fatal("no renew after grant")
	}
	r.advance(45 * time.Second)
	select {
	case <-inWatcher:
	case <-time.After(2 * time.Second):
		t.Fatal("not fenced at fenceAt")
	}
	checked := make(chan struct{})
	go func() {
		r.m.CheckDeadlines()
		close(checked)
	}()
	select {
	case <-checked:
		t.Fatal("CheckDeadlines returned before the watchers heard of the self-fence")
	case <-time.After(100 * time.Millisecond):
	}
	letGo()
	select {
	case <-checked:
	case <-time.After(2 * time.Second):
		t.Fatal("CheckDeadlines still waits after the watchers ran")
	}
}

// A panic on Run's goroutine, here in a watcher of the loss a renew's ok:false reports, leaves Run at once, as before
// the deadline checks had a goroutine of their own: held until ctx ends, the process would stop renewing while it
// neither crashes nor gets restarted.
func TestRunLetsAPanicOutAtOnce(t *testing.T) {
	r := newRig(t, "")
	r.router.SetRespond(func(msg contract.Message) (any, error) {
		var out contract.LeaseRenewResult
		for _, h := range msg.(*contract.LeaseRenewMsg).Leases {
			out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: h.SessionID, Epoch: h.Epoch, OK: false})
		}
		return out, nil
	})
	r.m.Watch(func(c contract.LeaseChange) {
		if c.Kind == contract.LeaseChangeLost {
			panic("watcher failed")
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := make(chan any, 1)
	go func() {
		defer func() { out <- recover() }()
		r.m.Run(ctx)
	}()
	r.m.Grant(lease("s1", 1)) // kicks a renew; the router answers ok:false, and the loss's watcher panics
	select {
	case p := <-out:
		if p != "watcher failed" {
			t.Fatalf("Run ended with %v, want the watcher's panic", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run holds the panic until ctx ends")
	}
}

// time.Now() also carries a monotonic reading, which Before and Sub use alone when both times have one, and on a Mac
// that clock stops while it sleeps (Go's monotonic clock there is mach_absolute_time). The fence deadline and the last
// ack keep wall readings only, so a Mac that slept past fenceAt fences at wake (modes.md §5.5: a clock that keeps
// running during system sleep). fakes.Clock times carry no monotonic reading, so this uses the system clock.
func TestDeadlinesKeepWallReadingsOnly(t *testing.T) {
	router := testrouter.New()
	router.SetRespond(func(msg contract.Message) (any, error) { return renewOK(msg), nil })
	m := New(Config{Router: router, Clock: contract.SystemClock})
	wallOnly := func(after string) {
		t.Helper()
		m.mu.Lock()
		fence, ack := m.leases["s1"].fenceWall, m.lastAck["s1"]
		m.mu.Unlock()
		if fence != fence.Round(0) || ack != ack.Round(0) { // == compares the monotonic readings too
			t.Fatalf("after the %s: fenceAt %v, last ack %v carry a monotonic reading (m=)", after, fence, ack)
		}
	}
	m.Grant(lease("s1", 1))
	wallOnly("grant")
	m.renewOnce(context.Background())
	if n := len(testrouter.OfType[*contract.LeaseRenewMsg](router)); n != 1 {
		t.Fatalf("%d renews, want 1", n)
	}
	wallOnly("ok renew")
	server := time.Now().UnixMilli()
	m.Reconcile([]contract.Lease{{SessionID: "s1", Epoch: 1, ExpiresAt: server + 60_000, Status: contract.LeaseActive}}, server)
	wallOnly("welcome")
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

// A renew sent before a suspension answers for a time before the disconnect or the sleep: its ok
// does not confirm the lease; a renew sent after it (or welcome.leases) does (modes.md §5.5).
// Engine TestSuspendedLeaseBuffersUntilConfirmed failed in CI on this: the grant's renew was
// answered after the disconnect, and the turn.ended held back meanwhile went out.
func TestRenewSentBeforeASuspensionDoesNotConfirmIt(t *testing.T) {
	r := newRig(t, "")
	first, second := make(chan struct{}), make(chan struct{})
	var callsMu sync.Mutex
	calls := 0
	r.router.SetRespond(func(msg contract.Message) (any, error) {
		callsMu.Lock()
		calls++
		n := calls
		callsMu.Unlock()
		switch n {
		case 1:
			<-first // the grant's renew, answered after the suspension
		case 2:
			<-second // the renew sent while suspended
		}
		return renewOK(msg), nil
	})
	resumed := make(chan struct{}, 4)
	r.m.Watch(func(c contract.LeaseChange) {
		if c.Kind == contract.LeaseChangeResumed {
			resumed <- struct{}{}
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		r.m.Run(ctx)
		close(done)
	}()
	var once1, once2 sync.Once
	answer1 := func() { once1.Do(func() { close(first) }) }
	answer2 := func() { once2.Do(func() { close(second) }) }
	defer func() {
		answer1()
		answer2()
		cancel()
		<-done
	}()
	renews := func(n int) bool {
		return r.router.WaitFor(2*time.Second, func(ms []contract.Message) bool { return len(ms) >= n })
	}
	r.m.Grant(lease("s1", 1)) // kicks a renew, which waits for its answer
	if !renews(1) {
		t.Fatal("no renew after grant")
	}
	r.m.SuspendAll() // the socket drops, or the Mac wakes, while it waits
	r.m.RenewNow()   // Run sends this one once the first answer is applied
	answer1()
	if !renews(2) {
		t.Fatal("no renew after the suspension")
	}
	if !r.m.Suspended("s1") {
		t.Fatal("the ok of a renew sent before the suspension confirmed the lease")
	}
	answer2()
	select {
	case <-resumed:
	case <-time.After(2 * time.Second):
		t.Fatal("the ok of a renew sent while suspended did not confirm the lease")
	}
	if r.m.Suspended("s1") {
		t.Fatal("still suspended after an ok renew sent while suspended")
	}
}
