package leases

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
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

// A1 commits space changes once CheckDeadlines returned, trusting that every overdue lease is fenced and that its loss
// hooks queued Syncer.OnLeaseLost (architecture.md §5.6). A self-fence Run's deadline goroutine found first counts too:
// CheckDeadlines returns only after its hooks ran. It does not wait for its watchers, which stop the session and can
// block on the agent (an ACP cancel write) or the router (HolderOf, up to 5 s): every space commit would wait with them.
func TestCheckDeadlinesWaitsForTheLossHooksNotTheWatchers(t *testing.T) {
	for _, slow := range []string{"hook", "watcher"} {
		t.Run(slow, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, "")
				inSlow, proceed := make(chan struct{}), make(chan struct{})
				if slow == "hook" {
					r.m.OnLoss(func(Loss) {
						close(inSlow)
						<-proceed
					})
				} else {
					r.m.Watch(func(c contract.LeaseChange) {
						if c.Kind == contract.LeaseChangeFenced {
							close(inSlow)
							<-proceed
						}
					})
				}
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				go func() {
					r.m.Run(ctx)
					close(done)
				}()
				r.m.Grant(lease("s1", 1)) // kicks a renew (acked without result)
				synctest.Wait()
				r.advance(45 * time.Second)
				<-inSlow // a goroutine of Run fenced s1 and tells its hooks or its watchers
				checked := make(chan struct{})
				go func() {
					r.m.CheckDeadlines()
					close(checked)
				}()
				synctest.Wait()
				select {
				case <-checked:
					if slow == "hook" {
						t.Error("CheckDeadlines returned before the loss hooks of the self-fence ran")
					}
				default:
					if slow == "watcher" {
						t.Error("CheckDeadlines waits for the watchers of a self-fence another goroutine tells")
					}
				}
				close(proceed)
				<-checked
				cancel()
				<-done
			})
		})
	}
}

// The loss hooks of a self-fence another goroutine tells count however its lease ends meanwhile: a lease.lost or a
// welcome without it removes the lease, a newer grant replaces it. CheckDeadlines returns only after they ran, so A1
// commits no edit made after the last ack before Syncer.OnLeaseLost is queued (modes.md §5.5, state.md §8.2).
func TestCheckDeadlinesWaitsForTheHooksOfAFenceWhoseLeaseEnded(t *testing.T) {
	for _, how := range []string{"lost", "regranted"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, "")
				r.m.Grant(lease("s1", 1))
				inHook, proceed := make(chan struct{}), make(chan struct{})
				var hookedMu sync.Mutex
				var hooked []Loss
				r.m.OnLoss(func(l Loss) {
					hookedMu.Lock()
					hooked = append(hooked, l)
					hookedMu.Unlock()
					if l.Kind == contract.LeaseChangeFenced {
						close(inHook)
						<-proceed
					}
				})
				r.advance(45 * time.Second)
				fenced := make(chan struct{})
				go func() {
					r.m.fenceDue(false) // as Run's deadline goroutine does
					close(fenced)
				}()
				<-inHook
				if how == "lost" {
					r.m.Lost("s1", 1) // lease.lost, or a welcome without the lease, lands meanwhile
				} else {
					r.m.Grant(lease("s1", 2))
				}
				checked := make(chan struct{})
				go func() {
					r.m.CheckDeadlines()
					close(checked)
				}()
				synctest.Wait()
				select {
				case <-checked:
					t.Error("CheckDeadlines returned while the loss hooks of the self-fence of s1 epoch 1 still ran")
				default:
				}
				close(proceed)
				<-checked
				<-fenced
				want := []Loss{{SessionID: "s1", Epoch: 1, Kind: contract.LeaseChangeFenced, LastAck: t0}}
				if how == "lost" {
					want = append(want, Loss{SessionID: "s1", Epoch: 1, Kind: contract.LeaseChangeLost, LastAck: t0})
				}
				hookedMu.Lock()
				defer hookedMu.Unlock()
				if len(hooked) != len(want) {
					t.Fatalf("loss hooks heard %+v, want %+v", hooked, want)
				}
				for i := range want {
					if hooked[i].SessionID != want[i].SessionID || hooked[i].Epoch != want[i].Epoch || hooked[i].Kind != want[i].Kind || !hooked[i].LastAck.Equal(want[i].LastAck) {
						t.Fatalf("loss hooks heard %+v, want %+v", hooked, want)
					}
				}
			})
		})
	}
}

// One renew acks every lease it covers, so when the renews stop (network down, sleep, SIGSTOP) their fenceAt passes in
// the same check: a batch of self-fences. The loss hooks of all of them run before any watcher, so a CheckDeadlines on
// another goroutine (before every space commit) waits for no watcher of the batch, not even for those of its first
// session, which can wait on the agent's ACP pipe or on the router (architecture.md §5.6).
func TestCheckDeadlinesWaitsForNoWatcherOfABatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "")
		r.m.Grant(lease("a", 1))
		r.m.Grant(lease("b", 1))
		var hookedMu sync.Mutex
		hooked := map[string]bool{}
		r.m.OnLoss(func(l Loss) {
			hookedMu.Lock()
			hooked[l.SessionID] = true
			hookedMu.Unlock()
		})
		inA, proceed := make(chan struct{}), make(chan struct{})
		r.m.Watch(func(c contract.LeaseChange) {
			if c.Kind == contract.LeaseChangeFenced && c.SessionID == "a" {
				close(inA)
				<-proceed
			}
		})
		r.advance(45 * time.Second)
		fenced := make(chan struct{})
		go func() {
			r.m.fenceDue(false) // as Run's deadline goroutine does
			close(fenced)
		}()
		<-inA
		checked := make(chan struct{})
		go func() {
			r.m.CheckDeadlines()
			close(checked)
		}()
		synctest.Wait()
		select {
		case <-checked:
			hookedMu.Lock()
			hookedB := hooked["b"]
			hookedMu.Unlock()
			if !r.m.Fenced("b") || !hookedB {
				t.Errorf("CheckDeadlines returned with b fenced %v, its loss hooks run %v", r.m.Fenced("b"), hookedB)
			}
		default:
			t.Error("CheckDeadlines waits for the fence watcher of a, the first of the batch")
		}
		close(proceed)
		<-checked
		<-fenced
	})
}

// A watcher may call CheckDeadlines: every loss hook of the batch it hears of has returned before any watcher runs, so
// it waits for none of its own batch, however many leases fence together.
func TestAWatcherMayCallCheckDeadlines(t *testing.T) {
	for _, sids := range [][]string{{"a"}, {"a", "b"}, {"a", "b", "c"}} {
		r := newRig(t, "")
		for _, sid := range sids {
			r.m.Grant(lease(sid, 1))
		}
		r.m.Watch(func(c contract.LeaseChange) {
			if c.Kind == contract.LeaseChangeFenced && c.SessionID == "a" {
				r.m.CheckDeadlines()
			}
		})
		r.advance(45 * time.Second)
		done := make(chan struct{})
		go func() {
			r.m.fenceDue(false)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%d leases fenced together: a fence watcher calling CheckDeadlines waits for itself", len(sids))
		}
	}
}

// A batch of losses (another instance's hello ended every lease, CR-4; a renew answered ok:false for several; a welcome
// without them) is recorded in one hold of the lock: while the watchers of the first one run (stopping its session can
// wait on the agent), the others are no longer held, and a CheckDeadlines returns with their loss hooks run, so A1
// commits none of their edits made after the last ack as the holder's (state.md §8.2).
func TestALossBatchIsRecordedAtOnce(t *testing.T) {
	for _, how := range []string{"replaced", "renew", "welcome"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, "")
				r.m.Grant(lease("a", 1))
				r.m.Grant(lease("b", 1))
				r.router.SetRespond(func(msg contract.Message) (any, error) {
					var out contract.LeaseRenewResult
					for _, h := range msg.(*contract.LeaseRenewMsg).Leases {
						out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: h.SessionID, Epoch: h.Epoch, OK: false})
					}
					return out, nil
				})
				var hookedMu sync.Mutex
				hooked := map[string]bool{}
				r.m.OnLoss(func(l Loss) {
					hookedMu.Lock()
					hooked[l.SessionID] = true
					hookedMu.Unlock()
				})
				inA, proceed := make(chan struct{}), make(chan struct{})
				r.m.Watch(func(c contract.LeaseChange) {
					if c.Kind == contract.LeaseChangeLost && c.SessionID == "a" {
						close(inA)
						<-proceed
					}
				})
				lost := make(chan struct{})
				go func() {
					defer close(lost)
					switch how {
					case "replaced":
						r.m.LoseAll()
					case "renew":
						r.m.renewOnce(context.Background())
					default:
						r.m.Reconcile(nil, t0.UnixMilli())
					}
				}()
				<-inA
				checked := make(chan struct{})
				go func() {
					r.m.CheckDeadlines()
					close(checked)
				}()
				synctest.Wait()
				select {
				case <-checked:
				default:
					t.Error("CheckDeadlines waits for the watchers of a's loss")
				}
				_, held := r.m.Held("b")
				hookedMu.Lock()
				hookedB := hooked["b"]
				hookedMu.Unlock()
				if held || !hookedB {
					t.Errorf("while the watchers of a's loss run: Held(b) = %v, b's loss hooks ran %v", held, hookedB)
				}
				close(proceed)
				<-checked
				<-lost
			})
		})
	}
}

// A hook or watcher that panics while a batch of self-fences is told (the panic leaves through Run, or a caller that
// recovers it goes on) leaves no lease of the batch fenced but unannounced, which would go on driving, and holds no
// later CheckDeadlines, on which every space commit would wait for good.
func TestAPanicWhileFencingLeavesNoFenceUnannounced(t *testing.T) {
	for _, in := range []string{"hook", "watcher"} {
		t.Run(in, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, "")
				r.m.Grant(lease("a", 1))
				r.m.Grant(lease("b", 1))
				if in == "hook" {
					r.m.OnLoss(func(l Loss) {
						if l.SessionID == "a" {
							panic("failed")
						}
					})
				} else {
					r.m.Watch(func(c contract.LeaseChange) {
						if c.Kind == contract.LeaseChangeFenced && c.SessionID == "a" {
							panic("failed")
						}
					})
				}
				r.advance(45 * time.Second)
				func() {
					defer func() {
						if p := recover(); p != "failed" {
							t.Errorf("recovered %v, want the %s's panic", p, in)
						}
					}()
					r.m.fenceDue(false)
				}()
				heard := map[string]bool{}
				r.chMu.Lock()
				for _, c := range r.changes {
					if c.Kind == contract.LeaseChangeFenced {
						heard[c.SessionID] = true
					}
				}
				r.chMu.Unlock()
				if !r.m.Fenced("a") || !r.m.Fenced("b") || !heard["a"] || !heard["b"] {
					t.Errorf("fenced a %v, b %v; the watchers heard of a %v, b %v", r.m.Fenced("a"), r.m.Fenced("b"), heard["a"], heard["b"])
				}
				checked := make(chan struct{})
				go func() {
					r.m.CheckDeadlines()
					close(checked)
				}()
				synctest.Wait()
				select {
				case <-checked:
				default:
					t.Fatal("CheckDeadlines waits for good for the fence the panic interrupted")
				}
			})
		})
	}
}

// A resumed watcher that panics (the panic leaves through Run or OnWelcome, or a caller that recovers it goes on) leaves
// no fence or loss decided with it untold: their loss hooks ran, the watchers heard of them, and no later
// CheckDeadlines waits for them for good, on which every space commit would wait.
func TestAPanicOfAResumedWatcherLeavesNoLossUntold(t *testing.T) {
	for _, how := range []string{"welcome", "renew"} {
		t.Run(how, func(t *testing.T) {
			r := newRig(t, "")
			r.m.Grant(lease("f", 1)) // the welcome puts its fenceAt 5 s ago
			r.m.Grant(lease("l", 1)) // missing from the welcome, or answered ok:false
			r.m.Grant(lease("s", 1)) // confirmed: resumed
			r.m.SuspendAll()
			var hooked []string
			r.m.OnLoss(func(l Loss) { hooked = append(hooked, string(l.Kind)+" "+l.SessionID) })
			r.m.Watch(func(c contract.LeaseChange) {
				if c.Kind == contract.LeaseChangeResumed {
					panic("resumed watcher failed")
				}
			})
			r.router.SetRespond(func(msg contract.Message) (any, error) {
				var out contract.LeaseRenewResult
				for _, h := range msg.(*contract.LeaseRenewMsg).Leases {
					out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: h.SessionID, Epoch: h.Epoch, OK: h.SessionID != "l"})
				}
				return out, nil
			})
			r.chMu.Lock()
			before := len(r.changes)
			r.chMu.Unlock()
			want := "fenced f, lost l"
			func() {
				defer func() {
					if p := recover(); p != "resumed watcher failed" {
						t.Errorf("recovered %v, want the resumed watcher's panic", p)
					}
				}()
				if how == "renew" {
					want = "lost l"
					r.m.renewOnce(context.Background())
					return
				}
				server := t0.UnixMilli()
				r.m.Reconcile([]contract.Lease{
					{SessionID: "f", Epoch: 1, ExpiresAt: server + 10_000, Status: contract.LeaseActive},
					{SessionID: "s", Epoch: 1, ExpiresAt: server + 60_000, Status: contract.LeaseActive},
				}, server)
			}()
			var heard []string
			r.chMu.Lock()
			for _, c := range r.changes[before:] {
				if c.Kind == contract.LeaseChangeFenced || c.Kind == contract.LeaseChangeLost {
					heard = append(heard, string(c.Kind)+" "+c.SessionID)
				}
			}
			r.chMu.Unlock()
			if got := strings.Join(hooked, ", "); got != want {
				t.Errorf("loss hooks heard %q, want %q", got, want)
			}
			if got := strings.Join(heard, ", "); got != want {
				t.Errorf("watchers heard %q, want %q", got, want)
			}
			if _, held := r.m.Held("l"); held {
				t.Error("l still held")
			}
			checked := make(chan struct{})
			go func() {
				r.m.CheckDeadlines()
				close(checked)
			}()
			select {
			case <-checked:
			case <-time.After(5 * time.Second):
				t.Fatal("CheckDeadlines waits for good for a loss the panic left untold")
			}
		})
	}
}

// A loss hook or watcher that panics skips none registered after it: the hook that queues Syncer.OnLeaseLost and the
// watcher that stops the session still hear of the loss, and the panic goes on after them.
func TestAPanicSkipsNoLaterHookOrWatcher(t *testing.T) {
	for _, in := range []string{"hook", "watcher"} {
		t.Run(in, func(t *testing.T) {
			r := newRig(t, "")
			r.m.Grant(lease("a", 1))
			if in == "hook" {
				r.m.OnLoss(func(Loss) { panic("failed") })
			} else {
				r.m.Watch(func(c contract.LeaseChange) {
					if c.Kind == contract.LeaseChangeFenced {
						panic("failed")
					}
				})
			}
			hooked, heard := false, false
			r.m.OnLoss(func(Loss) { hooked = true })
			r.m.Watch(func(c contract.LeaseChange) {
				if c.Kind == contract.LeaseChangeFenced {
					heard = true
				}
			})
			func() {
				defer func() {
					if p := recover(); p != "failed" {
						t.Errorf("recovered %v, want the %s's panic", p, in)
					}
				}()
				r.m.Fence("a")
			}()
			if !hooked || !heard {
				t.Errorf("after the %s's panic: the later hook ran %v, the later watcher heard %v", in, hooked, heard)
			}
		})
	}
}

// A panic on Run's goroutine leaves Run at once also while its deadline goroutine is in a slow fence watcher (the
// engine's cancels the ACP turn and asks the router who holds the session, up to 5 s): Run does not wait for that
// goroutine then; it ends by itself once its check returns.
func TestRunLetsAPanicOutWhileAFenceWatcherBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := fakes.NewClock(t0)
		router := testrouter.New()
		router.SetRespond(func(msg contract.Message) (any, error) {
			var out contract.LeaseRenewResult
			for _, h := range msg.(*contract.LeaseRenewMsg).Leases {
				out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: h.SessionID, Epoch: h.Epoch, OK: h.SessionID != "p"})
			}
			return out, nil
		})
		m := New(Config{Router: router, Clock: clock, RenewEvery: time.Hour, Mono: func() time.Duration { return clock.Now().Sub(t0) }})
		inFence, proceed := make(chan struct{}), make(chan struct{})
		m.Watch(func(c contract.LeaseChange) {
			switch {
			case c.Kind == contract.LeaseChangeFenced && c.SessionID == "f":
				close(inFence)
				<-proceed
			case c.Kind == contract.LeaseChangeLost && c.SessionID == "p":
				panic("watcher failed")
			}
		})
		out := make(chan any, 1)
		go func() {
			defer func() { out <- recover() }()
			m.Run(context.Background())
		}()
		m.Grant(lease("f", 1)) // kicks a renew: ok
		synctest.Wait()
		clock.Advance(45 * time.Second) // f's fenceAt: the deadline goroutine fences it, and its watcher blocks
		<-inFence
		m.Grant(lease("p", 1)) // kicks a renew: ok:false for p, whose loss watcher panics on Run's goroutine
		synctest.Wait()
		select {
		case p := <-out:
			if p != "watcher failed" {
				t.Errorf("Run ended with %v, want the watcher's panic", p)
			}
		default:
			t.Error("Run holds the panic until the deadline goroutine's fence watcher returns")
		}
		close(proceed)
	})
}

// ackless is a router that never answers: a call waits for its context, as a renew whose ack does not come.
type ackless struct{ *testrouter.Router }

func (ackless) Call(ctx context.Context, _ contract.Message) (json.RawMessage, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A panic in a watcher on the deadline goroutine leaves through Run, as before the checks had a goroutine of their own,
// not through a goroutine nothing recovers (the process would end with no caller to see it): at once, also while Run
// waits for a renew's ack, and with the value and the stack where it began.
func TestRunRaisesAPanicOfItsDeadlineGoroutine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := fakes.NewClock(t0)
		m := New(Config{Router: ackless{testrouter.New()}, Clock: clock, RenewEvery: time.Hour, Mono: func() time.Duration { return clock.Now().Sub(t0) }})
		m.Watch(func(c contract.LeaseChange) {
			if c.Kind == contract.LeaseChangeFenced {
				panic("watcher failed")
			}
		})
		out := make(chan any, 1)
		go func() {
			defer func() { out <- recover() }()
			m.Run(context.Background())
		}()
		m.Grant(lease("s1", 1)) // kicks a renew, which waits for its ack
		synctest.Wait()
		clock.Advance(45 * time.Second) // s1's fenceAt: its watcher panics on the deadline goroutine
		synctest.Wait()
		select {
		case p := <-out:
			cp, ok := p.(checkPanic)
			if !ok || cp.value != "watcher failed" {
				t.Fatalf("Run ended with %v, want the watcher's panic", p)
			}
			if s := cp.Error(); !strings.Contains(s, "watcher failed") || !strings.Contains(s, "leases.(*Manager).fenceDue") {
				t.Fatalf("the panic's text lacks its value or its stack:\n%s", s)
			}
		default:
			t.Fatal("Run did not end with the panic of its deadline goroutine")
		}
	})
}

// A panic of a deadline check while Run's goroutine is held in a loss watcher (stopping a session waits on its agent's
// ACP pipe): the checks go on meanwhile, so a lease whose fenceAt passes then fences at once (modes.md §5.5), and Run
// raises the panic once its goroutine is back.
func TestDeadlineChecksGoOnAfterTheirPanicWhileRunIsHeld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := fakes.NewClock(t0)
		router := testrouter.New()
		router.SetRespond(func(msg contract.Message) (any, error) {
			var out contract.LeaseRenewResult
			for _, h := range msg.(*contract.LeaseRenewMsg).Leases {
				if h.SessionID == "f" {
					continue // no answer for f: its fenceAt stays 45 s, the grant's
				}
				out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: h.SessionID, Epoch: h.Epoch, OK: h.SessionID != "p"})
			}
			return out, nil
		})
		m := New(Config{Router: router, Clock: clock, RenewEvery: time.Hour, Mono: func() time.Duration { return clock.Now().Sub(t0) }})
		inLost, proceed := make(chan struct{}), make(chan struct{})
		m.Watch(func(c contract.LeaseChange) {
			switch {
			case c.Kind == contract.LeaseChangeLost && c.SessionID == "p":
				close(inLost)
				<-proceed // Run's goroutine waits on the agent
			case c.Kind == contract.LeaseChangeFenced && c.SessionID == "f":
				panic("fence watcher failed")
			}
		})
		out := make(chan any, 1)
		go func() {
			defer func() { out <- recover() }()
			m.Run(context.Background())
		}()
		m.Grant(lease("f", 1))
		synctest.Wait()
		clock.Advance(30 * time.Second)
		m.Grant(lease("g", 1)) // fenceAt 75 s
		m.Grant(lease("p", 1)) // the renew answers ok:false for p, whose loss watcher holds Run's goroutine
		<-inLost
		clock.Advance(15 * time.Second) // f's fenceAt: its fence watcher panics on the deadline goroutine
		synctest.Wait()
		clock.Advance(30 * time.Second) // g's fenceAt
		synctest.Wait()
		if !m.Fenced("g") {
			t.Error("g not fenced at its fenceAt: the deadline checks ended with the panic while Run's goroutine was held")
		}
		select {
		case p := <-out:
			t.Fatalf("Run ended with %v while its goroutine was held in a watcher", p)
		default:
		}
		close(proceed)
		synctest.Wait()
		select {
		case p := <-out:
			if cp, ok := p.(checkPanic); !ok || cp.value != "fence watcher failed" {
				t.Errorf("Run ended with %v, want the fence watcher's panic", p)
			}
		default:
			t.Error("Run did not raise the panic of its deadline goroutine once its own goroutine was back")
		}
	})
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

// A welcome that lists a lease with at most the fence margin left (expiresAt − serverTime) confirms nothing: the
// fenceAt it gives has passed, so the lease self-fences at once (the engine then releases it, IM-10), instead of
// driving and sending what it buffered while suspended until the next deadline check (modes.md §5.5).
func TestReconcileFencesALeasePastItsFenceAt(t *testing.T) {
	r := newRig(t, "")
	r.m.Grant(lease("s1", 1))
	r.m.Grant(lease("s2", 1))
	r.m.SuspendAll()
	var hooked []Loss
	r.m.OnLoss(func(l Loss) { hooked = append(hooked, l) })
	server := t0.UnixMilli()
	res := r.m.Reconcile([]contract.Lease{
		{SessionID: "s1", Epoch: 1, ExpiresAt: server + 10_000, Status: contract.LeaseActive}, // fenceAt 5 s ago
		{SessionID: "s2", Epoch: 1, ExpiresAt: server + 16_000, Status: contract.LeaseActive}, // fenceAt in 1 s
	}, server)
	if _, held := r.m.Held("s1"); held || !r.m.Fenced("s1") {
		t.Fatalf("s1 held %v, fenced %v after a welcome that puts its fenceAt 5 s ago", held, r.m.Fenced("s1"))
	}
	if len(res.Confirmed) != 1 || res.Confirmed[0].SessionID != "s2" || len(res.FencedListed) != 1 || res.FencedListed[0].SessionID != "s1" {
		t.Fatalf("reconcile %+v", res)
	}
	if _, held := r.m.Held("s2"); !held {
		t.Fatal("s2 not resumed")
	}
	if len(hooked) != 1 || hooked[0].SessionID != "s1" || hooked[0].Kind != contract.LeaseChangeFenced {
		t.Fatalf("loss hooks heard %+v", hooked)
	}
	r.chMu.Lock()
	defer r.chMu.Unlock()
	last := r.changes[len(r.changes)-1]
	for _, c := range r.changes {
		if c.SessionID == "s1" && c.Kind == contract.LeaseChangeResumed {
			t.Fatalf("s1 resumed: %+v", r.changes)
		}
	}
	if last.SessionID != "s1" || last.Kind != contract.LeaseChangeFenced {
		t.Fatalf("changes %+v, want s1 fenced last", r.changes)
	}
}

// With exactly the fence margin left, the fenceAt the welcome gives is now: the lease fences, as a check at its fenceAt
// does (modes.md §5.5: at most selfFenceMarginMs after serverTime).
func TestReconcileFencesALeaseAtItsFenceAt(t *testing.T) {
	r := newRig(t, "")
	r.m.Grant(lease("s1", 1))
	server := t0.UnixMilli()
	res := r.m.Reconcile([]contract.Lease{{SessionID: "s1", Epoch: 1, ExpiresAt: server + contract.SelfFenceMarginMs, Status: contract.LeaseActive}}, server)
	if !r.m.Fenced("s1") || len(res.FencedListed) != 1 || len(res.Confirmed) != 0 {
		t.Fatalf("fenced %v, reconcile %+v, with expiresAt selfFenceMarginMs after serverTime", r.m.Fenced("s1"), res)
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
// (modes.md §5.6): a recent answer of the router is enough, here the reply to lease.request, an old one
// is renewed now, ok:false loses it.
func TestConfirmRenewsWhenTheLastAckIsOld(t *testing.T) {
	r := newRig(t, "")
	reply := lease("s1", 1)
	reply.Status = contract.LeaseActive
	r.m.Grant(reply)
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

// stepAfterRead is a fake clock that moves by step right after its next read, as when timed sets the wall clock back
// after a wake: Confirm reads the time at its start, and the renew it then sends reads it step later.
type stepAfterRead struct {
	*fakes.Clock
	mu   sync.Mutex
	step time.Duration
}

func (c *stepAfterRead) Now() time.Time {
	now := c.Clock.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.step != 0 {
		c.Clock.Advance(c.step)
		c.step = 0
	}
	return now
}

// The wall clock set back while Confirm renews (timed corrects it after a wake, when Confirm is used most) must not
// make the ok renew Confirm sent count as older than Confirm: R4 would skip the space flush of a lease the router has
// just renewed (handoff.md §2.1 R4). Confirm compares the monotonic readings of its start and the renew's send.
func TestConfirmAfterTheWallClockSteppedBack(t *testing.T) {
	clock := &stepAfterRead{Clock: fakes.NewClock(t0)}
	var mono time.Duration // one goroutine: no Run
	router := testrouter.New()
	router.SetRespond(func(msg contract.Message) (any, error) { return renewOK(msg), nil })
	m := New(Config{Router: router, Clock: clock, Mono: func() time.Duration { return mono }})
	m.Grant(lease("s1", 1))
	clock.Advance(30 * time.Second)
	mono += 30 * time.Second // the last ack is 30 s old: Confirm renews
	clock.mu.Lock()
	clock.step = -2 * time.Second
	clock.mu.Unlock()
	if !m.Confirm(context.Background(), "s1", 1) {
		t.Fatalf("Confirm = false after the ok of the renew it sent, whose wall time (%v after the grant) the clock put 2 s before Confirm began", m.LastAck("s1").Sub(t0))
	}
	if n := len(testrouter.OfType[*contract.LeaseRenewMsg](router)); n != 1 {
		t.Fatalf("%d renews, want 1", n)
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
