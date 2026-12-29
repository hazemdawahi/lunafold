package engine

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// logFolder is a Syncer over one file that a program appends to: it knows what the file holds and what went up, and it
// names the file while the two differ.
type logFolder struct {
	*fakes.Syncer
	exited func() bool   // the agent is gone
	clk    *fakes.Clock  // of each
	each   time.Duration // what a flush takes
	hang   chan struct{} // FlushRest comes back only once it is closed, whatever its time

	mu       sync.Mutex
	written  int64
	sent     int64
	looked   int64 // what the last flush saw, also one that failed
	fail     int   // so many flushes fail first
	early    bool  // FlushRest ran beside the agent
	restRuns int
}

const logFile = "proj/run.log"

func (f *logFolder) write() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.written++
}

// flush sends what was written, with rest only what was written since the last look: what that one saw and did not send
// stays here.
func (f *logFolder) flush(ctx context.Context, rest bool) (int64, error) {
	if f.each > 0 {
		timer := f.clk.NewTimer(f.each)
		defer timer.Stop()
		select {
		case <-timer.C():
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := f.looked
	f.looked = f.written
	if f.fail > 0 {
		f.fail--
		return 0, errors.New("the network broke")
	}
	if !rest || f.sent == seen {
		f.sent = f.written
	}
	return 100 + f.sent, nil
}

func (f *logFolder) Flush(ctx context.Context, ns string, first ...string) (int64, error) {
	_, _ = f.Syncer.Flush(ctx, ns, first...)
	return f.flush(ctx, false)
}

func (f *logFolder) FlushRest(ctx context.Context, _ string) (int64, error) {
	gone := f.exited()
	f.mu.Lock()
	f.restRuns++
	f.early = f.early || !gone
	f.mu.Unlock()
	if f.hang != nil {
		<-f.hang
	}
	return f.flush(ctx, true)
}

func (f *logFolder) UnsentPaths(string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.written > f.sent {
		return []string{logFile}
	}
	return nil
}

func (f *logFolder) PendingPaths(ns string) []string {
	return append(f.Syncer.PendingPaths(ns), f.UnsentPaths(ns)...)
}

// withFolder is a harness whose folder is f.
func withFolder(t *testing.T) (*harness, *logFolder) {
	f := &logFolder{}
	h := newHarness(t, func(d *Deps) {
		f.Syncer = d.Syncer.(*fakes.Syncer)
		d.Syncer = f
	})
	f.exited = h.agentExited
	return h, f
}

// names tells whether c says that logFile is not up.
func names(c contract.Continuation) bool {
	return incomplete(c) && slices.Contains(c.PendingPaths, logFile)
}

// flushes are the namespaces flushed so far, the first flush of a release only.
func flushes(h *harness) []string {
	out, _, _ := h.syncer.Recorded()
	return out
}

func incomplete(c contract.Continuation) bool { return c.SpaceComplete != nil && !*c.SpaceComplete }

// What a command writes while its agent stops goes up before the release, whether the computer has 20 s or logind's
// 4.5 s to say it: the folder is flushed once more when the agent is gone, and the release names that flush.
func TestWhatIsWrittenDuringTheStopGoesUp(t *testing.T) {
	for name, tc := range map[string]struct{ budget, stop time.Duration }{
		"20 s":  {20 * time.Second, 1500 * time.Millisecond},
		"4.5 s": {linuxBudget, 1500 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			h, f := withFolder(t)
			slowStopper(h, tc.stop, true)
			h.ready(sidA, 2)
			h.mustPrompt(sidA, 2, "prm_1", "work")
			h.waitFor("turn", func([]contract.Message) bool { return h.running(sidA) })
			start := h.clk.Now()
			written := make(chan struct{})
			go func() { // appends until 700 ms after the stop began
				defer close(written)
				for h.clk.Now().Sub(start) < 700*time.Millisecond {
					f.write()
					timer := h.clk.NewTimer(100 * time.Millisecond)
					<-timer.C()
				}
				f.write()
			}()
			go h.e.Sleep(contract.ContinuationSleep, "system_sleep", tc.budget)
			h.waitFor("the first flush", func([]contract.Message) bool { return len(flushes(h)) > 0 })
			h.advanceUntil("release", 100*time.Millisecond, tc.budget, func() bool { return len(h.releases(sidA)) > 0 })
			<-written
			f.mu.Lock()
			early, runs, sent, all := f.early, f.restRuns, f.sent, f.written
			f.mu.Unlock()
			if early || runs != 1 || sent != all {
				t.Fatalf("second flush beside the agent: %v, second flushes %d, up %d of %d", early, runs, sent, all)
			}
			r := h.releases(sidA)[0]
			if c := r.Continuation; c.SpaceComplete != nil || len(c.PendingPaths) != 0 {
				t.Fatalf("continuation %+v", c)
			}
			if got := r.ResumeFrom.SpaceSeqs[spaceID]; got != 100+sent {
				t.Fatalf("the release names flush %d, the last one was %d", got, 100+sent)
			}
		})
	}
}

// A stop that takes all the time there is leaves no room for the second flush: the release then says so and names what
// the watcher saw, and it names the flush that did work.
func TestWhatTheStopLeftNoTimeForIsNamed(t *testing.T) {
	h, f := withFolder(t)
	slowStopper(h, -1, false) // only SIGKILL ends it, at the flush deadline
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "work")
	h.waitFor("turn", func([]contract.Message) bool { return h.running(sidA) })
	go h.e.Sleep(contract.ContinuationSleep, "system_sleep", linuxBudget)
	h.waitFor("the first flush", func([]contract.Message) bool { return len(flushes(h)) > 0 })
	settle()
	f.write()
	h.advanceUntil("release", 100*time.Millisecond, linuxBudget, func() bool { return len(h.releases(sidA)) > 0 })
	r := h.releases(sidA)[0]
	if c := r.Continuation; !incomplete(c) || !slices.Equal(c.PendingPaths, []string{logFile}) {
		t.Fatalf("continuation %+v", c)
	}
	if got := r.ResumeFrom.SpaceSeqs[spaceID]; got != 100 {
		t.Fatalf("the release names flush %d", got)
	}
}

// A second flush that does not come back in time leaves the folder incomplete, though the first one worked and nothing is
// known to be missing: nobody saw what came after that one.
func TestASecondFlushThatHangsLeavesTheFolderIncomplete(t *testing.T) {
	h, f := withFolder(t)
	f.hang = make(chan struct{})
	defer close(f.hang)
	h.ready(sidA, 2)
	go h.e.Sleep(contract.ContinuationSleep, "system_sleep", linuxBudget)
	h.advanceUntil("release", 100*time.Millisecond, linuxBudget, func() bool { return len(h.releases(sidA)) > 0 })
	if r := h.releases(sidA)[0]; !incomplete(r.Continuation) || r.ResumeFrom.SpaceSeqs[spaceID] != 100 {
		t.Fatalf("continuation %+v, from %+v", r.Continuation, r.ResumeFrom)
	}
}

// Without a budget it is the same without a deadline, and a first flush that failed is made up for by the second, which
// looks at everything again then.
func TestTheSecondFlushMakesUpForTheFirst(t *testing.T) {
	for name, fail := range map[string]int{"the first worked": 0, "the first failed": 1, "both failed": 2} {
		t.Run(name, func(t *testing.T) {
			h, f := withFolder(t)
			f.fail = fail
			f.write()
			h.ready(sidA, 2)
			go h.e.session(sidA).release(contract.ContinuationBringBack, 0, true)
			r := h.waitRelease(sidA)
			c := r.Continuation
			if fail == 2 {
				if !incomplete(c) || !slices.Contains(c.PendingPaths, logFile) {
					t.Fatalf("continuation %+v", c)
				}
				return
			}
			if c.SpaceComplete != nil || len(c.PendingPaths) != 0 || r.ResumeFrom.SpaceSeqs[spaceID] != 101 {
				t.Fatalf("continuation %+v, from %+v", c, r.ResumeFrom)
			}
		})
	}
}

// A file that has not gone up makes the folder incomplete. A conflict copy is named and doesn't: both versions are up.
func TestOnlyAnUnsentFileMakesTheFolderIncomplete(t *testing.T) {
	for name, unsent := range map[string][]string{"conflict copy": nil, "unsent file": {"proj/big.bin"}} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.syncer.SetPending(spaceID, "proj/a (conflict).txt")
			h.syncer.SetUnsent(spaceID, unsent...)
			h.ready(sidA, 2)
			go h.e.session(sidA).release(contract.ContinuationBringBack, 0, true)
			c := h.waitRelease(sidA).Continuation
			want := append([]string{"proj/a (conflict).txt"}, unsent...)
			if !slices.Equal(c.PendingPaths, want) || incomplete(c) != (len(unsent) > 0) {
				t.Fatalf("continuation %+v", c)
			}
		})
	}
}

// A release that sends no files names what is only here (handoff.md §2.1 R4): the device was cut off, or started again, and
// what its agent or its terminal wrote before that has not gone up.
func TestAReleaseThatSendsNoFilesNamesThem(t *testing.T) {
	for name, leave := range map[string]func(t *testing.T) (*harness, string){
		"an agent's, after a fence": func(t *testing.T) (*harness, string) {
			h, f := withFolder(t)
			h.ready(sidA, 3)
			h.mustPrompt(sidA, 3, "prm_1", "work")
			f.write()
			h.fenceOffline(sidA)
			h.waitFor("the agent's end", func([]contract.Message) bool { return h.agentExited() })
			h.welcomeWith(h.lease(sidA, 3, contract.RunnerACP))
			return h, sidA
		},
		"a terminal's, after a fence": func(t *testing.T) (*harness, string) {
			h, f := terminalWithFolder(t, 0)
			f.write()
			h.fenceOffline(sidA)
			h.welcomeWith(h.lease(sidA, 3, contract.RunnerTUI))
			return h, sidA
		},
		"one that a restart forgot": func(t *testing.T) (*harness, string) {
			h, f := withFolder(t)
			h.agent.Regs = []contract.SessionRegistration{{SessionID: sidB, Agent: "claude", SpaceID: spaceID, Cwd: "proj", UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerACP, StateSync: contract.StateSyncFull}}
			f.write()
			h.welcomeWith(h.lease(sidB, 7, contract.RunnerACP))
			return h, sidB
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, sid := leave(t)
			h.advanceUntil("the release", time.Second, 30*time.Second, func() bool { return len(h.releases(sid)) > 0 })
			if c := h.releases(sid)[0].Continuation; !names(c) {
				t.Fatalf("continuation %+v", c)
			}
			if n := len(flushes(h)); n != 0 {
				t.Fatalf("%d flushes", n)
			}
		})
	}
}

// A reply that the owner stopped is over, whatever cuts it before its agent has said so: nothing goes on with it, here or on
// the next machine.
func TestAReplyTheOwnerStoppedIsNotGoneOnWith(t *testing.T) {
	for name, cut := range map[string]func(h *harness){
		"the computer sleeps": func(h *harness) { go h.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second) },
		"a fence": func(h *harness) {
			h.fenceOffline(sidA)
			h.welcomeWith(h.lease(sidA, 2, contract.RunnerACP))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			slowStopper(h, -1, false)
			h.ready(sidA, 2)
			h.mustPrompt(sidA, 2, "prm_1", "work")
			h.waitFor("turn", func([]contract.Message) bool { return h.running(sidA) })
			h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
			cut(h)
			h.advanceUntil("the release", 100*time.Millisecond, 40*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
			if c := h.releases(sidA)[0].Continuation; c.Needed || c.TurnID != nil {
				t.Fatalf("continuation %+v", c)
			}
			for _, ev := range h.eventsOf(sidA, contract.EventTurnEnded) {
				if d, err := ev.DecodeData(); err != nil || d.(*contract.TurnEndedData).StopReason != contract.TurnEndCancelled {
					t.Fatalf("turn.ended %s (%v)", ev.Data, err)
				}
			}
		})
	}
}

// heads counts the heads that an agent state is told of.
type heads struct {
	*fakes.AgentState
	n *atomic.Int32
}

func (a heads) OnHead(ns string, seq int64) {
	a.n.Add(1)
	a.AgentState.OnHead(ns, seq)
}

// The conversation goes up as soon as a reply has ended, not with the next tick: until then its message is only here.
func TestTheConversationGoesUpWhenAReplyEnds(t *testing.T) {
	var n atomic.Int32
	h := newHarness(t, func(d *Deps) { d.Agent = heads{d.Agent.(*fakes.AgentState), &n} })
	h.ready(sidA, 2)
	settle()
	before := n.Load()
	h.mustPrompt(sidA, 2, "prm_1", "work")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	h.waitFor("the look", func([]contract.Message) bool { return n.Load() > before })
}

// terminalLease gives sidA's lease to a plain terminal in proj, whose turn is over.
func terminalLease(t *testing.T, mod ...func(*Deps)) *harness {
	h := newHarness(t, append([]func(*Deps){func(d *Deps) {
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
	}}, mod...)...)
	h.agent.FlushResults[sidA] = contract.FlushResult{AgentSeq: 9}
	h.tuiLeases(3)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	h.adapter.setTurn(sidA, contract.TurnIdle)
	return h
}

// terminalWithFolder is terminalLease with a folder of its own, whose flush takes each.
func terminalWithFolder(t *testing.T, each time.Duration) (*harness, *logFolder) {
	f := &logFolder{each: each, exited: func() bool { return true }}
	return terminalLease(t, func(d *Deps) {
		f.Syncer, f.clk, d.Syncer = d.Syncer.(*fakes.Syncer), d.Clock.(*fakes.Clock), f
	}), f
}

// A terminal's release goes out in the time the computer has before it sleeps, however long its claude takes to end the
// reply and its folder to go up: what the first took is not there for the second, and half is kept for that one.
func TestATerminalsReleaseKeepsToItsTime(t *testing.T) {
	for _, c := range []struct {
		budget, ends, flush time.Duration
		up                  bool
	}{
		{linuxBudget, time.Second, 500 * time.Millisecond, true},
		{linuxBudget, 10 * time.Second, 100 * time.Millisecond, true},
		{20 * time.Second, 10 * time.Second, 16 * time.Second, false},
	} {
		t.Run(c.budget.String()+", the reply ends after "+c.ends.String()+", the folder takes "+c.flush.String(), func(t *testing.T) {
			h, f := terminalWithFolder(t, c.flush)
			wid := h.wrapper(200, sidA)
			h.adapter.setTurn(sidA, contract.TurnMidTurn)
			if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
				t.Fatal(err)
			}
			f.write()
			start := h.clk.Now()
			go h.e.Sleep(contract.ContinuationSleep, "system_sleep", c.budget)
			if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventInterrupt {
				t.Fatalf("event %+v", ev)
			}
			go func() {
				timer := h.clk.NewTimer(c.ends)
				<-timer.C()
				h.adapter.setTurn(sidA, contract.TurnIdle)
			}()
			h.advanceWithin("the release", start, 50*time.Millisecond, 0, c.budget, func() bool { return len(h.releases(sidA)) > 0 })
			cont := h.releases(sidA)[0].Continuation
			f.mu.Lock()
			up := f.sent == f.written
			f.mu.Unlock()
			if !cont.Needed || up != c.up || names(cont) == up {
				t.Fatalf("up %v, continuation %+v", up, cont)
			}
		})
	}
}

// The owner opens a closed terminal again and sends a message while its folder still goes up: that reply keeps the lease, and
// the terminal gives it back when it closes the next time.
func TestATerminalThatWorksAgainKeepsItsLease(t *testing.T) {
	for name, closes := range map[string]func(h *harness){
		"it closed":              func(h *harness) { h.e.TerminalExited(sidA, 3) },
		"it gave the lease back": func(h *harness) { _ = h.e.ReleaseLease(context.Background(), sidA, 3) },
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := terminalWithFolder(t, 10*time.Second)
			go closes(h)
			h.waitFor("the flush", func([]contract.Message) bool { return len(flushes(h)) == 1 })
			h.adapter.setTurn(sidA, contract.TurnMidTurn)
			if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
				t.Fatal(err)
			}
			h.advance(20*time.Second, 50*time.Millisecond)
			l, held := h.leases.Lease(sidA)
			if n := len(h.releases(sidA)); n != 0 || !held || l.Status != contract.LeaseActive {
				t.Fatalf("%d releases, lease %+v (held %v)", n, l, held)
			}
			h.adapter.setTurn(sidA, contract.TurnIdle)
			go closes(h)
			h.advanceUntil("the release", 50*time.Millisecond, 30*time.Second, func() bool { return len(h.releases(sidA)) == 1 })
		})
	}
}

// uploads is an agent state whose conversation is at the hub once it was flushed.
type uploads struct {
	*fakes.AgentState
	up *atomic.Bool
}

func (u uploads) FlushSession(ctx context.Context, sid string, epoch int64) (contract.FlushResult, error) {
	u.up.Store(true)
	return u.AgentState.FlushSession(ctx, sid, epoch)
}

func (u uploads) Registrations(ctx context.Context) ([]contract.SessionRegistration, error) {
	regs, err := u.AgentState.Registrations(ctx)
	for i := range regs {
		if regs[i].StateSync = contract.StateSyncMetadata; u.up.Load() {
			regs[i].StateSync = contract.StateSyncFull
		}
	}
	return regs, err
}

// A terminal's session goes to another machine with its folder too: the folder is flushed, the release carries that
// flush's own number and what is missing, and the hub hears that the conversation is there before the release.
func TestATerminalsReleaseBringsItsFolder(t *testing.T) {
	h := terminalLease(t, func(d *Deps) { d.Agent = uploads{AgentState: d.Agent.(*fakes.AgentState), up: new(atomic.Bool)} })
	h.syncer.FlushSeqs[spaceID] = 17
	h.syncer.SetApplied(spaceID, 12)
	h.syncer.SetUnsent(spaceID, "proj/big.bin")
	settle() // the registration of the terminal's start
	before := len(h.r.Sent())
	h.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second)
	r := h.waitRelease(sidA)
	if !slices.Equal(flushes(h), []string{spaceID}) {
		t.Fatalf("flushed %v", flushes(h))
	}
	if r.ResumeFrom.SpaceSeqs[spaceID] != 17 || r.ResumeFrom.AgentSeq != 9 {
		t.Fatalf("resumeFrom %+v", r.ResumeFrom)
	}
	if c := r.Continuation; !incomplete(c) || !slices.Equal(c.PendingPaths, []string{"proj/big.bin"}) {
		t.Fatalf("continuation %+v", c)
	}
	var known contract.StateSync
	for _, m := range h.r.Sent()[before:] {
		if reg, ok := m.(*contract.SessionRegisterMsg); ok {
			known = reg.Session.StateSync
		}
		if m.MsgType() == contract.TypeLeaseRelease {
			break
		}
	}
	if known != contract.StateSyncFull {
		t.Fatalf("the hub knew %q at the release; sent %s", known, h.summary())
	}
}

// Without the hub's word that the lease is still this computer's, a terminal's folder is not flushed as this session's
// last word, and the release doesn't call it complete.
func TestATerminalsFolderIsNotFlushedWithoutItsLease(t *testing.T) {
	h := terminalLease(t)
	h.on(contract.TypeLeaseRenew, func(contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeNotLeaseHolder, "gone")
	})
	h.advance(21*time.Second, time.Second) // the last word is older than one renew
	h.syncer.SetUnsent(spaceID, "proj/big.bin")
	flushed := len(flushes(h))
	go h.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second)
	h.advance(20*time.Second, 100*time.Millisecond)
	if n := len(flushes(h)); n != flushed {
		t.Fatalf("%d flushes without the lease", n-flushed)
	}
	for _, r := range h.releases(sidA) {
		if !incomplete(r.Continuation) {
			t.Fatalf("continuation %+v", r.Continuation)
		}
	}
}

// A session that never got ready here goes back as it came: its copy here has nothing new and may be an old one, so
// its conversation is not uploaded.
func TestASessionThatNeverGotReadyIsNotUploaded(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Agent.OnHead(contract.AgentNamespace("claude"), 40)
		d.Agent = prepFail{AgentState: d.Agent.(*fakes.AgentState), err: contract.NewError(contract.CodeOpenInTerminal, "session open in a local process")}
	})
	h.agent.FlushResults[sidA] = contract.FlushResult{AgentSeq: 3}
	from := contract.ResumeFrom{AgentSeq: 40, SpaceSeqs: map[string]int64{}}
	h.mustAck(h.grantMsg(sidA, 2, withFrom(from)))
	r := h.waitRelease(sidA)
	h.waitGone(sidA)
	if n := len(h.agentCalls("FlushSession")); n != 0 {
		t.Fatalf("%d uploads of the conversation", n)
	}
	if r.ResumeFrom.AgentSeq != 40 {
		t.Fatalf("resumeFrom %+v", r.ResumeFrom)
	}
}
