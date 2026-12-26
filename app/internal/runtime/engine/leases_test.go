package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// lostSyncer waits for the losses the engine reports.
type lostSyncer struct{ *fakes.Syncer }

func (s *lostSyncer) calls() []fakes.LeaseLostCall { return s.Losses() }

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
	return func(d *Deps) { *ls = &lostSyncer{d.Syncer.(*fakes.Syncer)} }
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
// §2 Instances, CR-4). Every session stops at once, its edits count as another holder's, nothing is released.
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
	h.r.SetState(contract.ConnDisconnected)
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
	for _, c := range ls.expect(t, 3) {
		if len(c.Settled) == 0 || slices.Contains(c.Settled, true) {
			t.Fatalf("OnLeaseLost call %+v, want it settled as not kept", c)
		}
	}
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
			h := newHarness(t, slow)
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
			calls, lastAck := h.syncer.Losses(), h.leases.LastAck(sidA)
			if len(calls) == 0 {
				t.Fatal("CheckDeadlines returned before Syncer.OnLeaseLost was queued")
			}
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

// A lost session's edits wait until it is known who had it since (modes.md §5.5, D-450): its next lease here says so, or
// the router when it is asked, after a welcome. Nobody else had it: they are ordinary changes.
func TestALossIsSettledByWhoHadTheSessionSince(t *testing.T) {
	const machine = "dev_machine"
	known := func(last, holder string, epoch int64) *contract.SessionDetail {
		s := contract.SessionDetail{SessionSummary: contract.SessionSummary{SessionID: sidA, LastHolderDeviceID: &last}}
		if holder != "" {
			s.Lease = &contract.Lease{SessionID: sidA, HolderDeviceID: holder, Epoch: epoch}
		}
		return &s
	}
	for _, tc := range []struct {
		name    string
		granted int64                   // the epoch of the grant back, 0: none comes
		last    string                  // the last holder that the grant names
		asked   int64                   // the epoch of the lease that a prompt in the terminal gets, 0: none is typed
		known   *contract.SessionDetail // the router's answer, nil: it does not know the session
		kept    bool
	}{
		{name: "granted back", granted: 3, last: devID, kept: true},
		{name: "granted back after a grant that nobody took", granted: 4, last: devID, kept: true},
		{name: "granted back after the machine had it", granted: 4, last: machine},
		{name: "a prompt in the terminal got it", asked: 3, kept: true},
		{name: "a prompt in the terminal got it after the machine had it", asked: 4},
		{name: "nobody has it", known: known(devID, "", 0), kept: true},
		{name: "its grant is on its way", known: known(devID, devID, 3), kept: true},
		{name: "a later lease is on its way", known: known(devID, devID, 4)},
		{name: "the machine gets it", known: known(devID, machine, 3)},
		{name: "the machine had it", known: known(machine, "", 0)},
		{name: "the router does not know it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked atomic.Int32
			h := newHarness(t, func(d *Deps) {
				d.Session = func(_ context.Context, sid string) (contract.SessionDetail, error) {
					switch n := asked.Add(1); {
					case sid != sidA:
						return contract.SessionDetail{}, contract.Errorf(contract.CodeInternal, "asked for %q", sid)
					case n == 1:
						return contract.SessionDetail{}, contract.NewError(contract.CodeUnavailable, "not yet")
					case tc.known == nil:
						return contract.SessionDetail{}, contract.NewError(contract.CodeSessionNotFound, "no such session")
					}
					return *tc.known, nil
				}
			})
			h.ready(sidA, 2)
			h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
			h.r.SetState(contract.ConnDisconnected)
			h.e.OnDisconnect()
			h.leases.Fence(sidA)
			settled := func() []bool {
				calls := h.syncer.Losses()
				if len(calls) == 0 {
					t.Fatal("no loss reported")
				}
				return calls[0].Settled
			}
			settle()
			if got := settled(); len(got) != 0 {
				t.Fatalf("settled %v before the router was heard", got)
			}
			h.r.SetState(contract.ConnReady)
			switch {
			case tc.granted != 0:
				h.grant(sidA, tc.granted, func(m *contract.LeaseGrantedMsg) { m.Session.LastHolderDeviceID = &tc.last })
			case tc.asked != 0:
				h.tuiLeases(tc.asked)
				if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
					t.Fatal(err)
				}
			default:
				h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli()})
			}
			h.advanceUntil("settled", 100*time.Millisecond, 10*time.Second, func() bool { return len(settled()) > 0 })
			settle()
			if got := settled(); !slices.Equal(got, []bool{tc.kept}) {
				t.Fatalf("settled %v, want kept %v once", got, tc.kept)
			}
		})
	}
}

// gatedRegs names no session's folder before the gate opens.
type gatedRegs struct {
	*fakes.AgentState
	gate chan struct{}
}

func (g *gatedRegs) Registrations(ctx context.Context) ([]contract.SessionRegistration, error) {
	select {
	case <-g.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return g.AgentState.Registrations(ctx)
}

// The loss of a terminal's session is told once a registration names its folder. A newer lease that came before that
// settles it, and not the router, which only knows by then that this device had the session last.
func TestALossToldLateIsSettledByTheLeaseThatCameFirst(t *testing.T) {
	regs := &gatedRegs{gate: make(chan struct{})}
	last := devID
	h := newHarness(t, func(d *Deps) {
		regs.AgentState = d.Agent.(*fakes.AgentState)
		regs.Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
		d.Agent = regs
		d.Session = func(context.Context, string) (contract.SessionDetail, error) {
			return contract.SessionDetail{SessionSummary: contract.SessionSummary{SessionID: sidA, LastHolderDeviceID: &last}}, nil
		}
	})
	prompt := func(epoch int64) {
		t.Helper()
		h.tuiLeases(epoch)
		if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
			t.Fatal(err)
		}
	}
	prompt(3)
	h.mustAck(&contract.LeaseLostMsg{SessionID: sidA, Epoch: 3, Reason: "expired"})
	prompt(5) // the machine had it in between, under epoch 4
	if calls := h.syncer.Losses(); len(calls) != 0 {
		t.Fatalf("OnLeaseLost calls %+v before the folder is known", calls)
	}
	close(regs.gate)
	h.waitFor("the loss settled", func([]contract.Message) bool { return len(h.syncer.Settles()) > 0 })
	settle()
	if got := h.syncer.Settles(); !slices.Equal(got, []fakes.SettledLoss{{SessionID: sidA, Epoch: 3}}) {
		t.Fatalf("settled %+v, want epoch 3 as not kept", got)
	}
}

// A loss that an earlier process of this device left is settled once the file sync runs, which a machine starts only
// after its first welcome.
func TestALossOfAnEarlierProcessIsSettledOnceTheFileSyncRuns(t *testing.T) {
	last := devID
	h := newHarness(t, func(d *Deps) {
		d.Session = func(context.Context, string) (contract.SessionDetail, error) {
			return contract.SessionDetail{SessionSummary: contract.SessionSummary{SessionID: sidA, LastHolderDeviceID: &last}}, nil
		}
	})
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli()})
	settle()
	h.syncer.Leave(contract.LostLease{SessionID: sidA, Epoch: 7, SpaceID: spaceID, Cwd: "proj", LastAck: h.clk.Now()})
	h.e.SyncStarted()
	h.waitFor("the loss settled", func([]contract.Message) bool { return len(h.syncer.OpenLosses()) == 0 })
	if got := h.syncer.Settles(); !slices.Equal(got, []fakes.SettledLoss{{SessionID: sidA, Epoch: 7, Kept: true}}) {
		t.Fatalf("settled %+v", got)
	}
}

// A grant can come before the ack of this device's own release, after a self-fence and a reconnect within the router's
// TTL. The lease still in the table makes this device the last holder, so its last steps go up before the agent goes on
// (handoff.md §2.2 A3).
func TestAGrantBeforeTheAckOfItsOwnReleaseIsTheLastHolders(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.leases.Fence(sidA)
	h.grant(sidA, 3)
	h.waitFor("the second PrepareSession", func([]contract.Message) bool { return len(h.agentCalls("PrepareSession")) == 2 })
	if c := h.agentCalls("PrepareSession")[1]; c.Epoch != 3 || !c.LastHolder {
		t.Fatalf("PrepareSession %+v, want epoch 3 as the last holder", c)
	}
}

// The network goes right after a prompt from the phone, before its line in the transcript went up. When the session goes on
// here (D-450), the line goes up under the new lease and still carries the prompt's id, so the page shows the prompt once.
// Once all of it is at the router, or another device had the session, the same words are another message.
func TestAPromptThatWaitsForItsCopyOverALostLease(t *testing.T) {
	const words = "fake:sleep 600000"
	for _, tc := range []struct {
		name     string
		early    bool  // the network goes with the answer to its turn.started: the agent never gets it
		listed   bool  // the welcome still lists the fenced lease, so this device releases it
		flushErr error // of that release
		last     string
		want     string
	}{
		{name: "lost, goes on here", last: devID, want: "prm_1"},
		{name: "lost before the agent had it, goes on here", early: true, last: devID},
		{name: "lost, another device had it", last: "dev_machine"},
		{name: "released, its last lines did not go up", listed: true, flushErr: contract.NewError(contract.CodeUnavailable, "no network"), last: devID, want: "prm_1"},
		{name: "released with all of it", listed: true, last: devID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.ready(sidA, 2)
			sent, answer := make(chan struct{}), make(chan struct{})
			if tc.early {
				h.on(contract.TypeSessionEvents, func(m contract.Message) (any, error) {
					if m.(*contract.SessionEventsMsg).Events[0].Type != contract.EventTurnStarted {
						return nil, nil
					}
					close(sent)
					<-answer
					return nil, contract.NewError(contract.CodeUnavailable, "the connection closed")
				})
				d, err := h.prompt(sidA, 2, "prm_1", words)
				if err != nil {
					t.Fatal(err)
				}
				<-sent
				defer func() {
					ctx, cancel := context.WithTimeout(context.Background(), waitMax)
					defer cancel()
					if _, err := d.Wait(ctx); !contract.IsCode(err, contract.CodeInvalidState) || h.received(0, "session/prompt") != 0 {
						t.Errorf("the prompt was answered with %v, the agent got %d", err, h.received(0, "session/prompt"))
					}
				}()
			} else {
				h.mustPrompt(sidA, 2, "prm_1", words)
			}
			h.r.SetState(contract.ConnDisconnected)
			h.e.OnDisconnect()
			h.leases.Fence(sidA)
			close(answer)
			h.agent.Err["FlushSession"] = tc.flushErr
			h.r.SetState(contract.ConnReady)
			w := contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli()}
			if tc.listed {
				l := h.lease(sidA, 2, contract.RunnerACP)
				l.Status = contract.LeaseActive
				w.Leases = []contract.Lease{l}
			}
			h.e.OnWelcome(context.Background(), w)
			h.waitGone(sidA)
			h.ready(sidA, 4, func(m *contract.LeaseGrantedMsg) { m.Session.LastHolderDeviceID = &tc.last })
			u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": words}})
			ev, _ := contract.NewEvent("msg:u1:0", 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
			if _, err := h.e.d.Events.Canonical(context.Background(), sidA, 4, []contract.CanonicalEventInput{ev}); err != nil {
				t.Fatal(err)
			}
			d := lastOf[*contract.AcpUpdateData](t, h, sidA, contract.EventACPUpdate)
			if d.PromptID == nil {
				d.PromptID = new(string)
			}
			if *d.PromptID != tc.want {
				t.Fatalf("the copy carries the prompt %q, want %q", *d.PromptID, tc.want)
			}
		})
	}
}

// The router can give a session back to this device before the answer to its release is here, long before when the network
// went in between and the release goes out again. A prompt that was released with all of the transcript waits for nothing
// more, and the same words under the new lease are the new prompt's.
func TestALateAnswerToAReleaseTakesNoPromptOfTheNextLease(t *testing.T) {
	const words = "fake:sleep 600000"
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", words)
	old, answer := h.e.session(sidA), make(chan struct{})
	h.on("lease.release", func(contract.Message) (any, error) {
		<-answer
		return contract.LeaseReleaseResult{Stale: true}, nil
	})
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "now"})
	h.waitRelease(sidA)
	me := devID
	h.ready(sidA, 3, func(m *contract.LeaseGrantedMsg) { m.Session.LastHolderDeviceID = &me })
	h.mustPrompt(sidA, 3, "prm_2", words)
	close(answer)
	<-old.done
	settle()
	if h.e.session(sidA) == nil {
		t.Fatal("the late answer ended the session")
	}
	u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": words}})
	ev, _ := contract.NewEvent("msg:u2:0", 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
	if _, err := h.e.d.Events.Canonical(context.Background(), sidA, 3, []contract.CanonicalEventInput{ev}); err != nil {
		t.Fatal(err)
	}
	if d := lastOf[*contract.AcpUpdateData](t, h, sidA, contract.EventACPUpdate); d.PromptID == nil || *d.PromptID != "prm_2" {
		got, _ := json.Marshal(d)
		t.Fatalf("the copy of the second prompt is %s", got)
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
	for _, reply := range []time.Duration{100 * time.Millisecond, time.Second, 10 * time.Second} {
		if suspendedInAReply(t, reply) {
			return
		}
	}
	t.Fatal("no reply was still running at the disconnect")
}

// suspendedInAReply disconnects while a reply runs that takes that long. It reports false when the reply was over before that,
// on a machine that stood still in between: then what it sent says nothing.
func suspendedInAReply(t *testing.T, reply time.Duration) bool {
	h := newHarness(t)
	h.ready(sidA, 2)
	// The grant's renew goes out before the disconnect. In production none can go out after it
	// (node.go calls OnDisconnect once the socket is down); here the fake router stays up so that
	// a send while suspended would show, and a renew it answered then would confirm the lease.
	h.waitFor("the grant's renew", func(ms []contract.Message) bool {
		return slices.ContainsFunc(ms, func(m contract.Message) bool { return m.MsgType() == contract.TypeLeaseRenew })
	})
	h.mustPrompt(sidA, 2, "prm_1", fmt.Sprintf("fake:sleep %d\nfake:echo done", reply.Milliseconds()))
	h.e.OnDisconnect()
	settle()
	if len(h.eventsOf(sidA, contract.EventTurnEnded)) != 0 {
		return false
	}
	if _, err := h.prompt(sidA, 2, "prm_2", "x"); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("prompt while suspended: %v", err)
	}
	time.Sleep(reply + 200*time.Millisecond)
	if len(h.eventsOf(sidA, contract.EventTurnEnded)) != 0 {
		t.Fatal("events sent while suspended")
	}
	l := h.lease(sidA, 2, contract.RunnerACP)
	l.Status = contract.LeaseActive
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{l}})
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	h.waitState(sidA, contract.HolderIdle)
	h.mustPrompt(sidA, 2, "prm_2", "fake:echo next")
	return true
}
