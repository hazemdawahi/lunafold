package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// watched are two parts, a and b, that write down each moment they are called at (handoff.md §2.4).
type watched struct {
	h *harness

	mu  sync.Mutex
	log []string // "<moment> <part> <what it was told>"

	// Set before the engine runs anything: more of part a than the notes.
	arrives func(ctx context.Context) error
	first   func()
	gone    func(ctx context.Context)
}

// watch gives h's engine the two parts in the place of its own.
func watch(h *harness) *watched {
	w := &watched{h: h}
	h.e.parts = []part{w.part("a"), {}, w.part("b")} // one between them that adds nothing
	h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) { w.add("release"); return nil, nil })
	return w
}

func (w *watched) add(words ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log = append(w.log, strings.TrimSpace(fmt.Sprintln(words...)))
}

// note writes down moment. It takes both locks that no part may be called under: a test in which one is held never ends.
func (w *watched) note(s *session, moment, name string, words ...any) {
	if s != nil {
		s.currentEpoch()
	}
	w.h.e.Sessions()
	w.add(append([]any{moment, name}, words...)...)
}

func (w *watched) part(name string) part {
	return part{
		welcomed: func(_ *Engine, m *contract.DeviceWelcomeMsg) {
			_, held := w.h.leases.Lease(sidA)
			w.note(nil, "welcomed", name, held)
		},
		arrives: func(ctx context.Context, s *session, c *contract.Continuation) error {
			w.note(s, "arrives", name, c.Reason)
			if name == "a" && w.arrives != nil {
				return w.arrives(ctx)
			}
			return nil
		},
		options: func(_ *Engine, s *session, id string, o *contract.SpawnOptions) {
			w.note(s, "options", name, id, s != nil, o.LogName != "")
			o.ExtraEnv = append(o.ExtraEnv, "PART="+name)
		},
		first: func(_ context.Context, s *session, _ *turn, cont *contract.Continuation) ([]contract.PromptContentBlock, func()) {
			w.note(s, "first", name, cont != nil)
			if name == "a" && w.first != nil {
				w.first()
			}
			return []contract.PromptContentBlock{contract.TextBlock("from " + name)}, func() { w.note(s, "had", name) }
		},
		update: func(s *session, u contract.AcpSessionUpdate) {
			var h struct {
				Title string `json:"title"`
			}
			if json.Unmarshal(u, &h) == nil && h.Title != "" {
				s.mu.Lock()
				known, _ := s.snapshot.Title.Get()
				s.mu.Unlock()
				w.note(s, "update", name, h.Title, known)
			}
		},
		ended: func(_ context.Context, s *session, t *turn, how contract.TurnEndReason) {
			out := w.h.hasEvent(s.id, contract.EventTurnEnded, func(d contract.EventData) bool { return d.(*contract.TurnEndedData).TurnID == t.id })
			w.note(s, "ended", name, how, out)
		},
		asked: func(s *session, leaves bool) { w.note(s, "asked", name, leaves) },
		gone: func(ctx context.Context, s *session) {
			if name == "a" && w.gone != nil {
				w.gone(ctx)
			}
			w.note(s, "gone", name, len(w.h.e.agentsOf(s.id, nil)))
		},
		leaves: func(_ context.Context, s *session, cut bool, c *contract.Continuation) {
			w.note(s, "leaves", name, cut, c.Needed)
			c.PendingPaths = append(c.PendingPaths, "from/"+name)
		},
		registers: func(_ *Engine, r *contract.SessionRegistration) {
			w.note(nil, "registers", name)
			title := "from " + name
			if r.Title != nil {
				title = *r.Title + ", " + title
			}
			r.Title = &title
		},
		status: func(_ *Engine, st *contract.DeviceRuntimeStatus) {
			w.note(nil, "status", name)
			st.UptimeS = st.UptimeS*10 + 7
			st.Warnings = append(st.Warnings, contract.Warning{Message: name})
		},
	}
}

// seen is who was called at moment and with what, in order.
func (w *watched) seen(moment string) (out []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, l := range w.log {
		if m, rest, _ := strings.Cut(l, " "); m == moment {
			out = append(out, rest)
		}
	}
	return out
}

func (w *watched) expect(moment string, want ...string) {
	w.h.t.Helper()
	if got := w.seen(moment); !slices.Equal(got, want) {
		w.h.t.Errorf("%s: got %q, want %q", moment, got, want)
	}
}

// both is what for part a, then for part b.
func both(what string) []string { return []string{"a " + what, "b " + what} }

// releasedLast fails unless lease.release is the last of the release's moments, and went out once.
func (w *watched) releasedLast() {
	w.h.t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	at := slices.Index(w.log, "release")
	if at < 0 || slices.Index(w.log[at+1:], "release") >= 0 {
		w.h.t.Fatalf("not one lease.release: %q", w.log)
	}
	for _, l := range w.log[at:] {
		if strings.HasPrefix(l, "gone") || strings.HasPrefix(l, "leaves") {
			w.h.t.Fatalf("%q after lease.release: %q", l, w.log)
		}
	}
}

func (h *harness) revoke(when string) {
	h.t.Helper()
	m := &contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: when}
	if when == "now" {
		ms := int64(contract.RevokeDeadlineMs)
		m.DeadlineMs = &ms
	}
	h.mustAck(m)
}

// Each moment of a session comes once for each part, in the order of the parts, whatever way the reply ends.
func TestPartsAreCalledOnceAndInOrder(t *testing.T) {
	inUse := both(sidA + " true true")
	for _, c := range []struct {
		name, prompt string
		act          func(h *harness)
		ended        []string
		asked        []string
		cut          bool
	}{
		{name: "a reply that ends", prompt: "fake:echo hi", act: func(h *harness) {
			h.waitEvent(sidA, contract.EventTurnEnded, nil)
			h.waitState(sidA, contract.HolderIdle)
			h.revoke("turn_end")
		}, ended: both("end_turn true"), asked: both("true")},
		{name: "a reply that the lease waits for", prompt: "fake:sleep 200", act: func(h *harness) {
			h.revoke("turn_end")
		}, ended: both("end_turn true"), asked: both("true")},
		{name: "a reply that is cut", prompt: "fake:sleep 600000", act: func(h *harness) {
			h.revoke("now")
		}, cut: true},
		{name: "a reply that the owner stops", prompt: "fake:sleep 600000", act: func(h *harness) {
			h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
			h.waitEvent(sidA, contract.EventTurnEnded, nil)
			h.waitState(sidA, contract.HolderIdle)
			h.revoke("now")
		}, ended: both("cancelled true")},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			w := watch(h)
			h.ready(sidA, 2)
			h.mustPrompt(sidA, 2, "prm_1", c.prompt)
			c.act(h)
			rel := h.waitRelease(sidA)
			h.waitGone(sidA)
			w.expect("arrives", both("none")...)
			w.expect("options", inUse...)
			w.expect("first", both("false")...)
			w.expect("had", "a", "b")
			w.expect("ended", c.ended...)
			w.expect("asked", c.asked...)
			w.expect("gone", both("0")...)
			w.expect("leaves", both(fmt.Sprint(c.cut, " ", c.cut))...)
			w.releasedLast()
			if p := rel.Continuation.PendingPaths; !slices.Contains(p, "from/a") || !slices.Contains(p, "from/b") {
				t.Errorf("lease.release has not what the parts added: %q", p)
			}
		})
	}
}

// A reply whose agent crashed did not end: the next agent gets the options and the parts' blocks again, and the reply ends once.
func TestPartsAtACrash(t *testing.T) {
	h := newHarness(t)
	w := watch(h)
	h.script = func(p *fakes.Process) { // spawn holds h.mu
		first := len(h.procs) == 1
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			if first {
				h.adapter.midReply(t, sidA, "hello") // the message is written down, so the next agent goes on
				p.Exit(contract.NewError(contract.CodeAgentCrashed, "exit status 1"))
				return
			}
			s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
		}))
	}
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "hello")
	h.advanceUntil("the session's rest", 500*time.Millisecond, 20*time.Second, func() bool {
		st := h.states(sidA)
		return len(h.eventsOf(sidA, contract.EventTurnEnded)) > 1 && st[len(st)-1].State == contract.HolderIdle
	})
	inUse := both(sidA + " true true")
	w.expect("options", append(inUse, inUse...)...)
	w.expect("first", "a false", "b false", "a true", "b true")
	w.expect("had", "a", "b", "a", "b")
	w.expect("ended", both("end_turn true")...)
	w.expect("arrives", both("none")...)
	w.expect("gone")
}

// The first part that cannot let the session arrive ends the acquire like a failed A3: no agent starts, no further part is
// asked, and the lease goes back with what it came with.
func TestAPartThatCannotLetASessionArrive(t *testing.T) {
	h := newHarness(t)
	w := watch(h)
	w.arrives = func(context.Context) error { return contract.NewError(contract.CodeInternal, "no room for the copy") }
	from := contract.ResumeFrom{SpaceSeqs: map[string]int64{}, Transcript: &contract.TranscriptRef{Version: 3, Size: 12}}
	h.grant(sidA, 2, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationOwner, TurnState: contract.TurnMidTurn}), withFrom(from))
	rel := h.waitRelease(sidA)
	h.waitGone(sidA)
	if c := rel.Continuation; !c.Needed || c.Reason != contract.ContinuationOwner || c.TurnState != contract.TurnMidTurn {
		t.Errorf("continuation %+v", c)
	}
	if ref := rel.ResumeFrom.Transcript; ref == nil || *ref != *from.Transcript {
		t.Errorf("resumeFrom %+v", rel.ResumeFrom)
	}
	if n := h.spawns(); n != 0 {
		t.Errorf("%d agents started", n)
	}
	if len(h.eventsOf(sidA, contract.EventSessionError)) != 1 {
		t.Errorf("not one session.error; sent: %s", h.summary())
	}
	w.expect("arrives", "a owner")
	w.expect("options")
	w.expect("gone", both("0")...)
	w.expect("leaves", both("false true")...)
	w.releasedLast()
}

// A session that the router wants back and then leaves here says both, also while it is still on its way in.
func TestPartsHearThatTheSessionStays(t *testing.T) {
	for _, arriving := range []bool{false, true} {
		t.Run(fmt.Sprintf("arriving %v", arriving), func(t *testing.T) {
			h := newHarness(t)
			w := watch(h)
			on := make(chan struct{})
			if arriving {
				w.arrives = func(ctx context.Context) error {
					select {
					case <-on:
					case <-ctx.Done():
					}
					return ctx.Err()
				}
				h.grant(sidA, 2)
				h.waitFor("the session's way in", func([]contract.Message) bool { return len(w.seen("arrives")) == 1 })
			} else {
				h.ready(sidA, 2)
				h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 200")
			}
			h.mustAck(&contract.LeaseRevokeCancelMsg{SessionID: sidA, Epoch: 2}) // nothing to take back
			w.expect("asked")
			h.revoke("turn_end")
			h.mustAck(&contract.LeaseRevokeCancelMsg{SessionID: sidA, Epoch: 2})
			close(on)
			w.expect("asked", "a true", "b true", "a false", "b false")
			h.waitState(sidA, contract.HolderIdle)
			if len(h.releases(sidA)) != 0 {
				t.Fatal("released although the router took it back")
			}
		})
	}
}

// A release that comes while a session arrives: a part that is at it ends first, and no part hears of the arrival, or that
// the router wants the session, once gone came.
func TestAReleaseWhileASessionArrives(t *testing.T) {
	for _, during := range []string{"its files", "arrives"} {
		t.Run(during, func(t *testing.T) {
			files, taken := make(chan struct{}), make(chan struct{})
			at := make(chan string, 2)
			h := newHarness(t, func(d *Deps) {
				d.SpaceCheck = func(string) error {
					if at <- "its files"; during == "its files" {
						<-files
					}
					return nil
				}
			})
			w := watch(h)
			w.arrives = func(ctx context.Context) error {
				at <- "arrives"
				<-ctx.Done()
				w.add("arrived")
				return nil
			}
			h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) { w.add("release"); <-taken; return nil, nil })
			h.grant(sidA, 2)
			for <-at != during {
			}
			h.revoke("now")
			h.waitRelease(sidA)
			close(files)
			h.waitFor("the session's files", func([]contract.Message) bool { return len(h.agentCalls("PrepareSession")) == 1 })
			h.revoke("turn_end") // the router asks again, too late
			s := h.e.session(sidA)
			settle()
			close(taken)
			<-s.done
			want := []string{"gone a 0", "gone b 0", "leaves a false false", "leaves b false false", "release"}
			if during == "arrives" {
				want = append([]string{"arrives a none", "arrived"}, want...)
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			if got := slices.DeleteFunc(w.log, func(l string) bool { return strings.HasPrefix(l, "status ") }); !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

// A Stop or a move that comes while a part looks for its blocks counts: the message does not go to the agent any more, and
// the reply ends with no further wait.
func TestAStopWhileAPartLooksForItsBlocks(t *testing.T) {
	for _, moves := range []bool{false, true} {
		t.Run(fmt.Sprintf("moves %v", moves), func(t *testing.T) {
			h := newHarness(t)
			w := watch(h)
			looks, on := make(chan struct{}), make(chan struct{})
			w.first = func() { close(looks); <-on }
			h.ready(sidA, 2)
			if _, err := h.prompt(sidA, 2, "prm_1", "fake:sleep 600000"); err != nil {
				t.Fatal(err)
			}
			<-looks
			if moves {
				h.revoke("now")
			} else {
				h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
			}
			h.waitFor("session/cancel", func([]contract.Message) bool { return h.received(0, "session/cancel") == 1 })
			close(on)
			h.waitEvent(sidA, contract.EventTurnEnded, nil)
			if moves {
				h.waitRelease(sidA)
				h.waitGone(sidA)
			}
			if n := h.received(0, "session/prompt"); n != 0 {
				t.Errorf("the agent got the message %d times", n)
			}
			w.expect("first", both("false")...)
			w.expect("had")
		})
	}
}

// passes is the fake agent state that counts the passes it is asked for.
type passes struct {
	*fakes.AgentState
	n *atomic.Int32
}

func (p passes) OnHead(ns string, seq int64) { p.n.Add(1); p.AgentState.OnHead(ns, seq) }

// The conversation of a reply is on its way to the router before a part does something at its end: a device that goes away
// in between has asked for that already.
func TestAConversationIsStoredBeforeAPartHearsOfItsEnd(t *testing.T) {
	var n atomic.Int32
	h := newHarness(t, func(d *Deps) { d.Agent = passes{d.Agent.(*fakes.AgentState), &n} })
	asked := make(chan int32, 1)
	h.e.parts = []part{{ended: func(context.Context, *session, *turn, contract.TurnEndReason) { asked <- n.Load() }}}
	h.ready(sidA, 2)
	before := n.Load()
	h.mustPrompt(sidA, 2, "prm_1", "fake:echo hi")
	if got := <-asked; got <= before {
		t.Errorf("%d passes at the reply's end, %d before it", got, before)
	}
}

// A part that uses all of its time in a release gets no more than the flushes have, and lease.release still goes out inside
// the budget. leaves comes meanwhile.
func TestAReleaseGivesAPartNoMoreThanTheFlushes(t *testing.T) {
	h := newHarness(t)
	w := watch(h)
	var end time.Time
	w.gone = func(ctx context.Context) {
		<-ctx.Done()
		end = h.clk.Now()
	}
	h.ready(sidA, 2)
	start := h.clk.Now()
	go h.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second)
	h.advanceWithin("release", start, 500*time.Millisecond, 18*time.Second, 20*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	h.waitGone(sidA)
	w.expect("gone", both("0")...)
	w.expect("leaves", both("false false")...)
	w.releasedLast()
	if d := end.Sub(start); d < 18*time.Second {
		t.Errorf("the part had %v", d)
	}
}

// With a budget shorter than the agent's stop, gone comes once the agent was killed, and lease.release after it (D-185).
func TestPartsAtAReleaseThatKillsTheAgent(t *testing.T) {
	h := newHarness(t)
	w := watch(h)
	slowStopper(h, -1, false)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "work")
	h.waitFor("turn", func([]contract.Message) bool { return h.running(sidA) })
	var early bool
	w.gone = func(context.Context) { early = !killed(h.proc(0)) }
	start := h.clk.Now()
	go h.e.Sleep(contract.ContinuationSleep, "system_sleep", linuxBudget)
	h.advanceWithin("release", start, 100*time.Millisecond, linuxBudget-2*time.Second, linuxBudget, func() bool { return len(h.releases(sidA)) > 0 })
	h.waitGone(sidA)
	w.expect("gone", both("0")...)
	w.expect("leaves", both("true true")...)
	w.releasedLast()
	if early {
		t.Error("gone came while the agent still ran")
	}
}

// The parts' blocks stand before the message, in the order of the parts, and an agent that never took them got nothing.
func TestTheBlocksOfThePartsGoFirst(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Timing.AgentExitWait = 300 * time.Millisecond })
	w := watch(h)
	var mu sync.Mutex
	var got []string
	h.script = func(p *fakes.Process) { // spawn holds h.mu
		if len(h.procs) == 1 {
			readsNoPrompt(p)
			return
		}
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			var in struct{ Prompt []struct{ Text string } }
			_ = json.Unmarshal(m.Params, &in)
			mu.Lock()
			for _, b := range in.Prompt {
				got = append(got, b.Text)
			}
			mu.Unlock()
			s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
		}))
	}
	h.ready(sidA, 2)
	if _, err := h.prompt(sidA, 2, "prm_1", "hello"); err != nil {
		t.Fatal(err)
	}
	h.waitFor("the first agent's end", func([]contract.Message) bool { return len(h.proc(0).Signals()) > 0 })
	w.expect("first", both("false")...)
	w.expect("had")
	h.advanceUntil("the second agent's reply", 500*time.Millisecond, 20*time.Second, func() bool { return len(w.seen("ended")) == 2 })
	w.expect("had", "a", "b")
	mu.Lock()
	defer mu.Unlock()
	if len(got) < 3 || !slices.Equal(got[:3], []string{"from a", "from b", "hello"}) {
		t.Errorf("the agent got %q", got)
	}
}

// readsNoPrompt is an agent that reads nothing more once it resumed the session.
func readsNoPrompt(p *fakes.Process) {
	s := &scripted{p: p}
	go func() {
		dec := json.NewDecoder(p.AgentIn())
		for {
			var m rpcIn
			if dec.Decode(&m) != nil {
				return
			}
			switch m.Method {
			case "initialize":
				s.reply(m.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}})
			case "session/resume":
				s.reply(m.ID, resumed("default"))
				return
			}
		}
	}()
}

// A new session has its options too, with the request in the place of the session.
func TestPartsAtACreate(t *testing.T) {
	h := newHarness(t)
	w := watch(h)
	h.on(contract.TypeSessionRegister, func(m contract.Message) (any, error) {
		return contract.SessionRegisterResult{SessionID: m.(*contract.SessionRegisterMsg).Session.SessionID, Created: true}, nil
	})
	h.mustAck(h.createMsg("req_1", "", "fake:title Tides"))
	h.waitFor("the reply's end", func([]contract.Message) bool { return len(w.seen("ended")) == 2 })
	w.expect("options", both("req_1 false true")...)
	w.expect("first", both("false")...)
	w.expect("arrives")
	w.expect("update", both("Tides Tides")...)
	h.waitCreate("req_1")
}

// What a part adds to a registration and to device.status goes out, and the same registration only once.
func TestPartsAddToWhatTheDeviceSays(t *testing.T) {
	h := newHarness(t)
	w := watch(h)
	h.agent.Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj", Kind: contract.RunnerACP, StateSync: contract.StateSyncFull}}
	for range 2 {
		h.e.syncRegistrations(context.Background())
	}
	for i, name := range w.seen("registers") {
		if name != []string{"a", "b"}[i%2] {
			t.Fatalf("registers: %q", w.seen("registers"))
		}
	}
	regs := testrouter.OfType[*contract.SessionRegisterMsg](h.r)
	if len(regs) != 1 || regs[0].Session.Title == nil || *regs[0].Session.Title != "from a, from b" {
		t.Errorf("registrations %+v", regs)
	}
	h.e.sendDeviceStatus(context.Background(), func() bool { return true })
	w.expect("status", "a", "b")
	if st := testrouter.OfType[*contract.DeviceStatusMsg](h.r); len(st) != 1 || st[0].Status.UptimeS != 77 || len(st[0].Status.Warnings) != 2 {
		t.Errorf("device.status %+v", st)
	}
	if h.e.reportDue() {
		t.Error("a part's warning makes the device tell its status again and again")
	}
}

// welcomed comes before anything of the welcome counts: a lease that it does not list is still held.
func TestPartsHearOfAWelcomeFirst(t *testing.T) {
	h := newHarness(t)
	w := watch(h)
	h.ready(sidA, 2)
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{}})
	w.expect("welcomed", both("true")...)
	if _, held := h.leases.Lease(sidA); held {
		t.Error("the welcome changed nothing")
	}
	h.waitGone(sidA)
}

// Every session/cancel of the engine goes through cancelAgent, so that a part that has to know of one changes one place.
func TestOneWayToCancelAnAgent(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	cancel, found := regexp.MustCompile(`acp\.Cancel\(`), []string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for range cancel.FindAll(src, -1) {
			found = append(found, f)
		}
	}
	if !slices.Equal(found, []string{"turns.go"}) {
		t.Errorf("acp.Client.Cancel is called in %q: only cancelAgent in turns.go does", found)
	}
}
