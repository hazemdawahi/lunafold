package engine

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// lostSyncer records OnLeaseLost race-free.
type lostSyncer struct {
	*fakes.Syncer
	mu   sync.Mutex
	lost []fakes.LeaseLostCall
}

func (s *lostSyncer) OnLeaseLost(spaceID, cwd string, lastAck, until time.Time) {
	s.mu.Lock()
	s.lost = append(s.lost, fakes.LeaseLostCall{SpaceID: spaceID, Cwd: cwd, LastAck: lastAck, Until: until})
	s.mu.Unlock()
}

func (s *lostSyncer) calls() []fakes.LeaseLostCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]fakes.LeaseLostCall(nil), s.lost...)
}

// expect waits for n calls and fails when there are more, or when one names another folder or no last ack.
func (s *lostSyncer) expect(t *testing.T, n int) []fakes.LeaseLostCall {
	t.Helper()
	for deadline := time.Now().Add(waitMax); len(s.calls()) < n && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	settle()
	calls := s.calls()
	if len(calls) != n {
		t.Fatalf("OnLeaseLost calls %+v, want %d", calls, n)
	}
	for _, c := range calls {
		if c.SpaceID != spaceID || c.Cwd != "proj" || c.LastAck.IsZero() {
			t.Fatalf("OnLeaseLost calls %+v, want space %s, cwd proj and a last ack", calls, spaceID)
		}
	}
	return calls
}

func withLostSyncer(ls **lostSyncer) func(*Deps) {
	return func(d *Deps) {
		*ls = &lostSyncer{Syncer: d.Syncer.(*fakes.Syncer)}
		d.Syncer = *ls
	}
}

// lease.lost: stop driving at once, tell the syncer, never release (modes.md §5.5).
func TestLeaseLostStopsSession(t *testing.T) {
	var ls *lostSyncer
	h := newHarness(t, withLostSyncer(&ls))
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	h.mustAck(&contract.LeaseLostMsg{SessionID: sidA, Epoch: 2, Reason: "expired"})
	h.waitGone(sidA)
	select {
	case <-waitDone(h.proc(0)):
	case <-time.After(waitMax):
		t.Fatal("agent still running after lease.lost")
	}
	if h.received(0, "session/cancel") != 1 {
		t.Fatal("turn not cancelled")
	}
	if calls := ls.expect(t, 2); !calls[0].Until.IsZero() || !calls[1].Until.Equal(h.clk.Now()) {
		t.Fatalf("OnLeaseLost calls %+v, want one while the agent may write and one with its end", calls)
	}
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released a lost lease")
	}
	if ep, ok := h.leases.LastHolder(sidA); !ok || ep != 2 {
		t.Fatalf("last holder %d %v", ep, ok)
	}
	// A lease.lost for another epoch has no effect.
	h.ready(sidB, 5)
	h.mustAck(&contract.LeaseLostMsg{SessionID: sidB, Epoch: 4, Reason: "superseded"})
	settle()
	if h.e.session(sidB) == nil {
		t.Fatal("lost of an older epoch stopped the session")
	}
}

// A 4409: another process connected as this device and its hello ended this one's leases (modes.md
// §2 Instances, CR-4). Every session stops at once, its edits go to the syncer, nothing is released.
func TestReplacedLosesEveryLeaseAtOnce(t *testing.T) {
	var ls *lostSyncer
	h := newHarness(t, withLostSyncer(&ls))
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	h.ready(sidB, 7)
	h.waitFor("sidB's lease confirmed", func([]contract.Message) bool { return h.leases.Confirm(context.Background(), sidB, 7) })
	h.clk.Advance(time.Second)
	h.mustPrompt(sidB, 7, "prm_2", "fake:echo done")
	h.waitEvent(sidB, contract.EventTurnEnded, nil)
	h.e.OnDisconnect()
	h.e.OnReplaced()
	h.waitGone(sidA)
	h.waitGone(sidB)
	select {
	case <-waitDone(h.proc(0)):
	case <-time.After(waitMax):
		t.Fatal("agent still running after the 4409")
	}
	if h.received(0, "session/cancel") != 1 {
		t.Fatal("turn not cancelled")
	}
	// sidA's running reply twice, sidB's last reply, over since the last acknowledged renew, once.
	ls.expect(t, 3)
	if len(h.releases(sidA))+len(h.releases(sidB)) != 0 {
		t.Fatal("released a lease another instance ended")
	}
	if h.leases.Count() != 0 {
		t.Fatalf("%d leases still held", h.leases.Count())
	}
}

// A1 commits a space change once CheckDeadlines returned (architecture.md §5.6), so by then
// Syncer.OnLeaseLost must be queued for every self-fence and loss in progress, however slow their
// watchers are: stopping the session waits on the agent's ACP pipe, the terminal's banner on the
// router. The engine queues it from the lease manager's loss hook. Here a slow watcher holds the
// self-fence of sidA, and then also the lease.lost that removes the lease meanwhile.
func TestALossReachesTheSyncerBeforeSlowWatchers(t *testing.T) {
	for _, how := range []string{"fenced", "fenced then lost"} {
		t.Run(how, func(t *testing.T) {
			var ls *lostSyncer
			entered := make(chan contract.LeaseChangeKind, 2)
			proceed := make(chan struct{})
			var proceedOnce sync.Once
			letGo := func() { proceedOnce.Do(func() { close(proceed) }) }
			defer letGo()
			slow := func(d *Deps) {
				// Registered before the engine's watcher, so it runs first.
				d.Leases.Watch(func(c contract.LeaseChange) {
					if c.SessionID == sidA && (c.Kind == contract.LeaseChangeFenced || c.Kind == contract.LeaseChangeLost) {
						entered <- c.Kind
						<-proceed
					}
				})
			}
			h := newHarness(t, withLostSyncer(&ls), slow)
			h.ready(sidA, 2)
			h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
			wantEntered := func(kind contract.LeaseChangeKind) {
				t.Helper()
				select {
				case k := <-entered:
					if k != kind {
						t.Fatalf("the slow watcher heard %s, want %s", k, kind)
					}
				case <-time.After(waitMax):
					t.Fatalf("the slow watcher never heard of the %s change", kind)
				}
			}
			go h.leases.Fence(sidA)
			wantEntered(contract.LeaseChangeFenced)
			if how == "fenced then lost" {
				go h.leases.Lost(sidA, 2)
				wantEntered(contract.LeaseChangeLost)
			}
			checked := make(chan struct{})
			go func() {
				h.leases.CheckDeadlines()
				close(checked)
			}()
			select {
			case <-checked:
			case <-time.After(waitMax):
				t.Fatal("CheckDeadlines waits for the watchers of the self-fence")
			}
			calls := ls.calls()
			if len(calls) == 0 {
				t.Fatal("CheckDeadlines returned before Syncer.OnLeaseLost was queued")
			}
			lastAck := h.leases.LastAck(sidA)
			for _, c := range calls {
				if c.SpaceID != spaceID || c.Cwd != "proj" || !c.LastAck.Equal(lastAck) {
					t.Fatalf("OnLeaseLost calls %+v, want space %s, cwd proj, last ack %v", calls, spaceID, lastAck)
				}
			}
			letGo()
			if how == "fenced" {
				select {
				case <-waitDone(h.proc(0)):
				case <-time.After(waitMax):
					t.Fatal("agent still running after the self-fence")
				}
				return
			}
			h.waitGone(sidA)
		})
	}
}

// Self-fence while offline, then IM-10: the fenced lease listed in welcome is released with
// continuation self_fence.
func TestSelfFenceThenWelcomeReleases(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	started := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	h.r.SetState(contract.ConnDisconnected)
	h.e.OnDisconnect()
	if !h.leases.Suspended(sidA) {
		t.Fatal("lease not suspended after the disconnect")
	}
	h.advanceUntil("fenced", time.Second, 60*time.Second, func() bool { return h.leases.Fenced(sidA) })
	h.waitFor("turn cut", func([]contract.Message) bool { return h.received(0, "session/cancel") == 1 })
	select {
	case <-waitDone(h.proc(0)):
	case <-time.After(waitMax):
		t.Fatal("agent still running after the self-fence")
	}
	if h.e.session(sidA) == nil {
		t.Fatal("fenced session forgotten before welcome")
	}
	h.r.SetState(contract.ConnReady)
	l := h.lease(sidA, 2, contract.RunnerACP)
	l.Status = contract.LeaseActive
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{l}})
	rel := h.waitRelease(sidA)
	c := rel.Continuation
	if !c.Needed || c.Reason != contract.ContinuationSelfFence || c.TurnState != contract.TurnMidTurn || c.TurnID == nil || *c.TurnID != started.TurnID {
		t.Fatalf("continuation %+v", c)
	}
	h.waitGone(sidA)
	if len(h.eventsOf(sidA, contract.EventTurnEnded)) != 0 {
		t.Fatal("events emitted after the self-fence")
	}
}

// A lease listed in welcome that this process does not know (restart) is released with
// continuation {needed: true, turnState: unknown}.
func TestWelcomeUnknownLeaseReleased(t *testing.T) {
	h := newHarness(t)
	l := h.lease(sidB, 7, contract.RunnerACP)
	l.Status = contract.LeaseActive
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{l}})
	rel := h.waitRelease(sidB)
	if rel.Epoch != 7 || !rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationAgentRestarted || rel.Continuation.TurnState != contract.TurnUnknown {
		t.Fatalf("release %+v", rel)
	}
	h.waitFor("lease dropped", func([]contract.Message) bool { _, ok := h.leases.Held(sidB); return !ok })
}

// A held lease missing from welcome is lost.
func TestWelcomeWithoutLeaseLosesIt(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.e.OnDisconnect()
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{}})
	h.waitGone(sidA)
	settle()
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released a lease the router no longer lists")
	}
}

// Suspended leases take no prompts and send no events until welcome (or an ok renew) confirms them.
func TestSuspendedLeaseBuffersUntilConfirmed(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	// The grant's renew goes out before the disconnect. In production none can go out after it
	// (node.go calls OnDisconnect once the socket is down); here the fake router stays up so that
	// a send while suspended would show, and a renew it answered then would confirm the lease.
	h.waitFor("the grant's renew", func(ms []contract.Message) bool {
		return slices.ContainsFunc(ms, func(m contract.Message) bool { return m.MsgType() == contract.TypeLeaseRenew })
	})
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 100\nfake:echo done")
	h.e.OnDisconnect()
	if _, err := h.prompt(sidA, 2, "prm_2", "x"); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("prompt while suspended: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if len(h.eventsOf(sidA, contract.EventTurnEnded)) != 0 {
		t.Fatal("events sent while suspended")
	}
	l := h.lease(sidA, 2, contract.RunnerACP)
	l.Status = contract.LeaseActive
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{l}})
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	h.waitState(sidA, contract.HolderIdle)
	h.mustPrompt(sidA, 2, "prm_2", "fake:echo next")
}
