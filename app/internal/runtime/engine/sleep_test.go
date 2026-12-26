package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
)

// linuxBudget is the sleep budget under logind's default limit of 5 s (D-184).
const linuxBudget = 4500 * time.Millisecond

// slowStopper makes every agent of h hold its prompt until session/cancel, then answer it
// cancelAfter later on the fake clock (never when negative). exitOnClose: the agent ends when its
// stdin closes; otherwise only SIGKILL ends it.
func slowStopper(h *harness, cancelAfter time.Duration, exitOnClose bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.script = func(p *fakes.Process) {
		s := &scripted{p: p}
		var mu sync.Mutex
		var prompt json.RawMessage
		handle := basic(func(_ *scripted, m rpcIn) {
			mu.Lock()
			prompt = m.ID
			mu.Unlock()
		})
		go func() {
			r := bufio.NewReader(p.AgentIn())
			for {
				line, err := r.ReadBytes('\n')
				var m rpcIn
				if len(line) > 0 && json.Unmarshal(line, &m) == nil && m.Method != "" {
					if m.Method == "session/cancel" && cancelAfter >= 0 {
						go func() {
							t := h.clk.NewTimer(cancelAfter)
							<-t.C()
							mu.Lock()
							id := prompt
							mu.Unlock()
							s.reply(id, map[string]any{"stopReason": "cancelled"})
						}()
					}
					go handle(s, m)
				}
				if err != nil {
					if exitOnClose {
						p.Exit(nil)
					}
					return
				}
			}
		}()
	}
}

// agentExited tells whether the first agent has exited; the fake clock does not move meanwhile.
func (h *harness) agentExited() bool { return h.proc(0).Exited() }

// A sleep with logind's budget of 4.5 s and an agent that answers the cancel after 2.4 s, which the
// contract allows (R1 of the review): presence.sleeping goes out first, through Announce, and
// lease.release only once the agent is gone. Half the budget (2.25 s) used to send it while the
// agent still ran, so the next holder started beside it (D-185).
func TestSleepAnnouncesFirstAndReleasesOnceTheAgentIsGone(t *testing.T) {
	h := newHarness(t)
	slowStopper(h, 2400*time.Millisecond, true)
	var running atomic.Int32
	h.on("lease.release", func(contract.Message) (any, error) {
		if !h.agentExited() {
			running.Add(1)
		}
		return nil, nil
	})
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "work")
	h.waitFor("turn", func([]contract.Message) bool { return h.running(sidA) })
	before := len(h.r.Sent())
	start := h.clk.Now()
	slept := make(chan struct{})
	go func() {
		h.e.Sleep(contract.ContinuationSleep, "system_sleep", linuxBudget)
		close(slept)
	}()
	h.waitFor("presence.sleeping", func([]contract.Message) bool { return countType[*contract.PresenceSleepingMsg](h) == 1 })
	if a := h.r.Announced(); len(a) != 1 || a[0].MsgType() != "presence.sleeping" {
		t.Fatalf("presence.sleeping not written ahead of the releases: announced %v", a)
	}
	for _, m := range h.r.Sent()[before:] {
		if _, ok := m.(*contract.PresenceSleepingMsg); ok {
			break
		}
		switch m.(type) {
		case *contract.LeaseReleaseMsg, *contract.SessionEventsMsg, *contract.LeaseRenewMsg, *contract.SessionRegisterMsg:
			t.Fatalf("%s sent before presence.sleeping", m.MsgType())
		}
	}
	h.advanceWithin("release", start, 100*time.Millisecond, 2400*time.Millisecond, linuxBudget, func() bool { return len(h.releases(sidA)) > 0 })
	if running.Load() != 0 {
		t.Fatal("lease.release sent while the agent was still running")
	}
	if c := h.releases(sidA)[0].Continuation; !c.Needed || c.Reason != contract.ContinuationSleep {
		t.Fatalf("continuation %+v", c)
	}
	h.advance(time.Second, 100*time.Millisecond)
	select {
	case <-slept:
	case <-time.After(waitMax):
		t.Fatal("Sleep did not return")
	}
}

// A computer that falls asleep in the middle of a plain terminal's reply says so before it gives the session back with
// the reply unfinished: the router tells the owner a minute later, unless the computer is back (push.md §3).
func TestSleepInTheMiddleOfATerminalsReply(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(3)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	h.adapter.setTurn(sidA, contract.TurnMidTurn)
	go h.e.Sleep(contract.ContinuationSleep, "system_sleep", linuxBudget)
	c := h.waitRelease(sidA).Continuation
	if !c.Needed || c.Reason != contract.ContinuationSleep || c.TurnState != contract.TurnUnknown {
		t.Fatalf("continuation %+v", c)
	}
	asleep := indexOf(h, func(m contract.Message) bool { return m.MsgType() == contract.TypePresenceSleeping })
	released := indexOf(h, func(m contract.Message) bool { return m.MsgType() == contract.TypeLeaseRelease })
	if asleep < 0 || asleep > released {
		t.Fatalf("sent %s", h.summary())
	}
}

// An agent that ignores the cancel and its closed input would outlast logind's budget, and the
// computer sleeps when the budget ends: the sleep would freeze the agent mid-stop, to run on after
// the wake beside the next holder (or beside a release sent once a failed suspend reconnects). It
// is killed at the flush deadline, 2 s before the budget ends, and lease.release goes out only
// after it is gone (D-185).
func TestSleepKillsAnAgentThatWouldOutlastTheBudget(t *testing.T) {
	h := newHarness(t)
	slowStopper(h, -1, false)
	var running atomic.Int32
	h.on("lease.release", func(contract.Message) (any, error) {
		if !h.agentExited() {
			running.Add(1)
		}
		return nil, nil
	})
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "work")
	h.waitFor("turn", func([]contract.Message) bool { return h.running(sidA) })
	start := h.clk.Now()
	slept := make(chan struct{})
	go func() {
		h.e.Sleep(contract.ContinuationSleep, "system_sleep", linuxBudget)
		close(slept)
	}()
	h.waitFor("presence.sleeping", func([]contract.Message) bool { return countType[*contract.PresenceSleepingMsg](h) == 1 })
	exited := waitDone(h.proc(0))
	h.advanceWithin("agent killed", start, 100*time.Millisecond, linuxBudget-2*time.Second, linuxBudget, func() bool {
		select {
		case <-exited:
			return true
		default:
			return false
		}
	})
	if !slices.Contains(h.proc(0).Signals(), os.Signal(os.Kill)) {
		t.Fatalf("the agent ended without SIGKILL: %v", h.proc(0).Signals())
	}
	h.waitRelease(sidA) // once the agent is gone, however busy this computer is
	h.advance(linuxBudget, 100*time.Millisecond)
	select {
	case <-slept:
	case <-time.After(waitMax):
		t.Fatal("Sleep did not return at the end of its budget")
	}
	if n := len(h.releases(sidA)); n != 1 || running.Load() != 0 {
		t.Fatalf("%d lease.release, %d of them while the agent ran", n, running.Load())
	}
	if _, held := h.leases.Held(sidA); held {
		t.Fatal("lease still held here")
	}
}

// A lid that closes with no network: the release gets no answer, and when the budget ends this device forgets its
// leases as after a release (handoff.md §2.1). Kept, they would self-fence at the wake, and the edits of a session
// nobody else had would wait or become conflict copies.
func TestSleepWithoutANetworkForgetsItsLeases(t *testing.T) {
	h := newHarness(t)
	answer := make(chan struct{})
	defer close(answer)
	h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) {
		<-answer
		return nil, nil
	})
	h.ready(sidA, 2)
	var slept atomic.Bool
	go func() {
		h.e.Sleep(contract.ContinuationSleep, "system_sleep", linuxBudget)
		slept.Store(true)
	}()
	h.advanceUntil("the end of the budget", 100*time.Millisecond, 2*linuxBudget, slept.Load)
	if ep, ok := h.leases.LastHolder(sidA); !ok || ep != 2 {
		t.Fatalf("last holder %d %v, want epoch 2 forgotten as after a release", ep, ok)
	}
	h.clk.Advance(75 * time.Second)
	h.e.Wake(true)
	h.leases.CheckDeadlines()
	if calls := h.syncer.Losses(); len(calls) != 0 {
		t.Fatalf("OnLeaseLost calls %+v after the wake", calls)
	}
}

// A wake the freeze watch found (D-186) closes the socket before the wake's reconnect: it is dead
// after such a pause. presence.awake is written ahead of the renew (D-185).
func TestUnannouncedWakeClosesTheSocketFirst(t *testing.T) {
	online := &onlineLog{}
	h := newHarness(t, func(d *Deps) { d.SetOnline = online.set })
	hub := power.NewHub(h.clk)
	cancel := h.e.AttachPower(hub)
	defer cancel()
	h.ready(sidA, 2)
	hub.DispatchUnannouncedWake()
	h.waitFor("reconnect", func([]contract.Message) bool { return len(online.list()) == 2 })
	if got := online.list(); !slices.Equal(got, []bool{false, true}) {
		t.Fatalf("SetOnline calls %v, want [false true]", got)
	}
	hub.Dispatch(contract.PowerDidWake, 0)
	h.waitFor("announced wake", func([]contract.Message) bool { return len(online.list()) == 3 })
	if got := online.list(); got[2] != true {
		t.Fatalf("an announced wake closed the socket: %v", got)
	}
}

// A suspend that fails right after the sleep was allowed sends its wake at once (logind's
// PrepareForSleep(false)): the socket is closed before the sleep is allowed, so the wake's
// reconnect is the last word and the device stays online.
func TestAFailedSuspendEndsOnline(t *testing.T) {
	var mu sync.Mutex
	var calls []bool
	blocked, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h := newHarness(t, func(d *Deps) {
		d.SetOnline = func(on bool) {
			if !on {
				once.Do(func() { close(blocked); <-release })
			}
			mu.Lock()
			calls = append(calls, on)
			mu.Unlock()
		}
	})
	hub := power.NewHub(h.clk)
	cancel := h.e.AttachPower(hub)
	defer cancel()
	h.ready(sidA, 2)
	allowed := hub.Dispatch(contract.PowerWillSleep, linuxBudget)
	<-blocked // the socket is being closed
	select {
	case <-allowed:
		// The sleep was allowed with the socket still open: the failed suspend's wake comes now.
		hub.Dispatch(contract.PowerDidWake, 0)
		h.waitFor("the wake's reconnect", func([]contract.Message) bool {
			mu.Lock()
			defer mu.Unlock()
			return slices.Contains(calls, true)
		})
		close(release)
	case <-time.After(200 * time.Millisecond): // not allowed while the socket is still open
		close(release)
		<-allowed
		hub.Dispatch(contract.PowerDidWake, 0)
	}
	h.waitFor("the wake's reconnect", func([]contract.Message) bool {
		mu.Lock()
		defer mu.Unlock()
		return len(calls) == 2
	})
	settle()
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, []bool{false, true}) {
		t.Fatalf("SetOnline calls %v: the device ends offline", calls)
	}
}

// After a wake presence.awake goes out before the renew, so the router lifts the deadline of the
// announced sleep before it renews (D-185).
func TestWakeAnnouncesAwakeBeforeTheRenew(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	before := len(h.r.Sent())
	h.e.Wake(true)
	if a := h.r.Announced(); len(a) != 1 || a[0].MsgType() != "presence.awake" {
		t.Fatalf("presence.awake not written ahead: announced %v", a)
	}
	h.waitFor("renew", func([]contract.Message) bool { return countType[*contract.LeaseRenewMsg](h) > 0 })
	sent := h.r.Sent()[before:]
	awake := slices.IndexFunc(sent, func(m contract.Message) bool { _, ok := m.(*contract.PresenceAwakeMsg); return ok })
	renew := slices.IndexFunc(sent, func(m contract.Message) bool { _, ok := m.(*contract.LeaseRenewMsg); return ok })
	if awake < 0 || renew >= 0 && renew < awake {
		t.Fatalf("presence.awake at %d, first renew at %d", awake, renew)
	}
}

// flushTimes says of each flush of a conversation whether it began with time left.
type flushTimes struct {
	contract.AgentStateSync
	inTime chan bool
}

func (f *flushTimes) FlushSession(ctx context.Context, sid string, epoch int64) (contract.FlushResult, error) {
	f.inTime <- ctx.Err() == nil
	return f.AgentStateSync.FlushSession(ctx, sid, epoch)
}

// Windows gives 1.5 s before classic sleep and 3 s before Modern Standby (D-429, D-867). An agent that needs more than half
// of that to end is killed there. What it said and its folder go up once it is gone, and then the release, in the budget.
func TestWindowsShortSleepStillSavesAndReleases(t *testing.T) {
	for _, c := range []struct{ budget, stops time.Duration }{ // stops: when the agent ends by itself, 0: never
		{1500 * time.Millisecond, 300 * time.Millisecond},
		{1500 * time.Millisecond, time.Second},
		{1500 * time.Millisecond, 0},
		{3 * time.Second, 1600 * time.Millisecond},
		{3 * time.Second, 0},
	} {
		t.Run(c.budget.String()+" "+c.stops.String(), func(t *testing.T) {
			budget, ends := c.budget, c.budget/2
			var state *flushTimes
			h := newHarness(t, func(d *Deps) {
				d.Timing.HalfMargin, d.Timing.SleepBudget = true, budget
				state = &flushTimes{AgentStateSync: d.Agent, inTime: make(chan bool, 4)}
				d.Agent = state
			})
			if c.stops == 0 {
				slowStopper(h, -1, false)
			} else {
				slowStopper(h, c.stops, true)
				ends = min(ends, c.stops)
			}
			running := atomic.Int32{}
			h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) {
				if !h.agentExited() {
					running.Add(1)
				}
				return nil, nil
			})
			hub := power.NewHub(h.clk)
			defer h.e.AttachPower(hub)()
			h.ready(sidA, 2)
			h.mustPrompt(sidA, 2, "prm_1", "work")
			h.waitFor("turn", func([]contract.Message) bool { return h.running(sidA) })
			start := h.clk.Now()
			allowed := hub.Dispatch(contract.PowerWillSleep, budget)
			h.waitFor("its timers", func([]contract.Message) bool {
				return h.clk.Due(start.Add(budget/2)) && (c.stops == 0 || h.clk.Due(start.Add(c.stops)))
			})
			if h.agentExited() {
				t.Fatal("the agent got no time to end")
			}
			h.clk.Advance(ends)
			h.waitFor("the end of the agent", func([]contract.Message) bool { return h.agentExited() })
			if !receive(t, state.inTime, "the flush of the conversation") {
				t.Error("the last words had no time left to go up")
			}
			if cont := h.waitRelease(sidA).Continuation; !cont.Needed || cont.SpaceComplete != nil {
				t.Errorf("released with %+v", cont)
			}
			if n := running.Load(); n != 0 {
				t.Fatalf("%d releases while the agent ran", n)
			}
			h.advanceUntil("sleep allowed", 50*time.Millisecond, budget, func() bool {
				select {
				case <-allowed:
					return true
				default:
					return false
				}
			})
		})
	}
}

// The margin of a release: 2 s on macOS and Linux whatever the budget is, on Windows half of a short budget.
func TestReleaseMargin(t *testing.T) {
	for _, c := range []struct {
		budget, elsewhere, windows time.Duration
	}{
		{1500 * time.Millisecond, 2 * time.Second, 750 * time.Millisecond},
		{3 * time.Second, 2 * time.Second, 1500 * time.Millisecond},
		{linuxBudget, 2 * time.Second, 2 * time.Second},
		{contract.WindowsShutdownBudgetMs * time.Millisecond, 2 * time.Second, 2 * time.Second},
		{contract.SleepFlushBudgetMs * time.Millisecond, 2 * time.Second, 2 * time.Second},
	} {
		var timing Timing
		timing.defaults()
		if got := timing.margin(c.budget); got != c.elsewhere {
			t.Errorf("%s: %s, want %s", c.budget, got, c.elsewhere)
		}
		timing.HalfMargin = true
		if got := timing.margin(c.budget); got != c.windows {
			t.Errorf("%s on Windows: %s, want %s", c.budget, got, c.windows)
		}
	}
}

// A sign-out has a budget of its own, and without one that of a sleep (D-867).
func TestShutdownBudget(t *testing.T) {
	for _, c := range []struct{ shutdown, want time.Duration }{{0, linuxBudget}, {5 * time.Second, 5 * time.Second}} {
		h := newHarness(t, func(d *Deps) { d.Timing.SleepBudget, d.Timing.ShutdownBudget = linuxBudget, c.shutdown })
		hub := power.NewHub(h.clk)
		defer h.e.AttachPower(hub)()
		<-hub.Dispatch(contract.PowerWillShutdown, 5*time.Second)
		said := testrouter.OfType[*contract.PresenceSleepingMsg](h.r)
		if len(said) != 1 || said[0].Reason != "shutdown" || said[0].FlushBudgetMs != c.want.Milliseconds() {
			t.Errorf("%+v, want %s", said, c.want)
		}
	}
}

// A display that goes off is no sleep: what waits goes up, and the session stays here and awake (D-867).
func TestADisplayThatGoesOffOnlyUploads(t *testing.T) {
	h := newHarness(t)
	hub := power.NewHub(h.clk)
	defer h.e.AttachPower(hub)()
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	flushed, _, _ := h.syncer.Recorded()
	<-hub.Dispatch(contract.PowerDisplayOff, 0)
	h.waitFor("both uploads", func([]contract.Message) bool {
		now, _, _ := h.syncer.Recorded()
		return len(now) == len(flushed)+1 && now[len(now)-1] == spaceID && len(h.agentCalls("Upload")) == 1
	})
	if c := h.agentCalls("Upload")[0]; c.SessionID != sidA {
		t.Fatalf("uploaded %+v", c)
	}
	settle()
	if _, held := h.leases.Held(sidA); !held || !h.running(sidA) || !h.e.Awake() || len(h.releases(sidA)) != 0 ||
		countType[*contract.PresenceSleepingMsg](h) != 0 {
		t.Fatalf("something was given back; sent: %s", h.summary())
	}
}

// waitingSyncer's flushes last until their context ends.
type waitingSyncer struct {
	contract.Syncer
	begun, ended chan struct{}
}

func (s *waitingSyncer) Flush(ctx context.Context, _ string, _ ...string) (int64, error) {
	s.begun <- struct{}{}
	<-ctx.Done()
	s.ended <- struct{}{}
	return 0, ctx.Err()
}

// The notice of a sleep waits for nothing that the display's one started, and ends it: the release sends the same itself.
func TestASleepEndsTheUploadsOfTheDisplay(t *testing.T) {
	var s *waitingSyncer
	h := newHarness(t, func(d *Deps) {
		s = &waitingSyncer{Syncer: d.Syncer, begun: make(chan struct{}, 4), ended: make(chan struct{}, 4)}
		d.Syncer = s
	})
	hub := power.NewHub(h.clk)
	defer h.e.AttachPower(hub)()
	hub.Dispatch(contract.PowerDisplayOff, 0)
	receive(t, s.begun, "the upload of the display")
	receive(t, hub.Dispatch(contract.PowerWillSleep, linuxBudget), "the sleep")
	receive(t, s.ended, "the end of that upload")
}

func receive[T any](t *testing.T, ch <-chan T, what string) (v T) {
	t.Helper()
	select {
	case v = <-ch:
	case <-time.After(waitMax):
		t.Fatalf("no %s", what)
	}
	return v
}

// A PC that was paused without a notice: its lease ran out and the session went on elsewhere. After the wake it writes
// nothing as the holder before the hub has told it, and then its agent ends without a release (D-863, handoff.md §4).
func TestAPauseWithoutANoticeWritesNothingBeforeTheWelcome(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Timing.HalfMargin = true
		r := d.Router.(*testrouter.Router)
		d.SetOnline = func(on bool) {
			if !on {
				r.SetState(contract.ConnDisconnected)
			}
		}
	})
	hub := power.NewHub(h.clk)
	defer h.e.AttachPower(hub)()
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	h.waitFor("turn", func([]contract.Message) bool { return h.running(sidA) })
	flushed, _, _ := h.syncer.Recorded()
	before := len(h.r.Sent())
	h.clk.Advance(90 * time.Second)
	hub.DispatchUnannouncedWake()
	h.waitFor("the closed socket", func([]contract.Message) bool { return h.r.State() == contract.ConnDisconnected })
	h.waitFor("the end of the agent", func([]contract.Message) bool { h.leases.CheckDeadlines(); return h.agentExited() })
	settle()
	for _, m := range h.r.Sent()[before:] {
		switch m.(type) {
		case *contract.LeaseReleaseMsg, *contract.SessionEventsMsg:
			t.Fatalf("%s before the welcome", m.MsgType())
		}
	}
	if now, _, _ := h.syncer.Recorded(); len(now) != len(flushed) {
		t.Fatalf("the folder was flushed %d times before the welcome", len(now)-len(flushed))
	}
	h.welcomeWith()
	h.waitGone(sidA)
	if n := len(h.releases(sidA)); n != 0 {
		t.Fatalf("%d releases of a session that another device has", n)
	}
	if _, held := h.leases.Held(sidA); held {
		t.Fatal("the lease is still held here")
	}
}
