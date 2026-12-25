package engine

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
)

// What holds for Claude's sessions holds for those of the other kinds, and for the first message of a new agent that goes on
// with a conversation (handoff.md §13): the wait for a project (environment.md §10.1), a reply that a lost lease cut, and a
// message that comes a second time (§11).

// readyDevice is a machine with real agents, whose projects p makes ready. Its Claude is told.
func readyDevice(t *testing.T, store *fakes.Storage, id string, p *project, flavors ...string) (*kindsDevice, *told) {
	t.Helper()
	d := newKindsDevice(t, store, id, flavors, onMachine, func(o *Deps) { o.Ready = p.ready })
	a := &told{whole: true}
	d.mu.Lock()
	d.script = func(proc *fakes.Process) { go a.serve(d.harness, proc) }
	d.mu.Unlock()
	return d, a
}

// all are the messages that the agents of kind got, in the order of each session.
func (d *kindsDevice) all(kind string, claude *told) []string {
	d.t.Helper()
	if kind == "claude" {
		return claude.texts()
	}
	return slices.Concat(d.heard(kind)...)
}

// line waits until the chat of sid says that its project is made ready.
func (d *kindsDevice) line(sid string, p *project) {
	d.t.Helper()
	d.waitFor("the line", func([]contract.Message) bool { return slices.Contains(chatOf(d.harness, sid), p.begin.Title) })
}

// inOrder fails unless each part stands in text once, after the one before it.
func inOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	at := -1
	for _, part := range parts {
		i := strings.Index(text, part)
		if i <= at || strings.Count(text, part) != 1 {
			t.Fatalf("%q stands %d times in the text, first at %d, after a part at %d: %.3000q", part, strings.Count(text, part), i, at, text)
		}
		at = i
	}
}

// The new agent of a change hears the conversation and the owner's message once its project is ready, not before, and once.
// Without a message nothing says that a reply runs while it waits: there is no message of the owner's to show.
func TestANewAgentWaitsForTheProject(t *testing.T) {
	for _, kind := range []string{"opencode", "claude"} {
		for _, prompt := range []string{"make it blue", ""} {
			t.Run(fmt.Sprintf("%s, a message: %v", kind, prompt != ""), func(t *testing.T) {
				store, p := newStorage(), newProject()
				d, claude := readyDevice(t, store, "dev_a", p, "opencode")
				from := &contract.HandoverFrom{HandoverStint: ref("claude", sidA, putTranscript(t, store, "claude", sidA, claudeSaid(t, sidA, "make a page", "The page is index.html.")))}
				sid := d.made(d.begin(kind, prompt, from))
				d.line(sid, p)
				if got := d.all(kind, claude); len(got) != 0 {
					t.Fatalf("before the project is ready the agent got %q", got)
				}
				starts := d.eventsOf(sid, contract.EventTurnStarted)
				if prompt == "" && len(starts) != 0 {
					t.Fatalf("a reply runs that nobody asked for: %s", starts[0].Data)
				}
				if prompt != "" {
					if s := decode[*contract.TurnStartedData](t, starts[0]); len(starts) != 1 || s.PromptID != nil || s.Waits == nil {
						t.Fatalf("%d starts in the wait, the first %+v", len(starts), s)
					}
				}

				close(p.free)
				d.replies(sid, 1)
				got, last := d.all(kind, claude), handover.GoOn
				if prompt != "" {
					last = prompt
				}
				if len(got) != 1 || len(p.calls()) != 1 {
					t.Fatalf("the agent got %d messages, the project was asked for %d times", len(got), len(p.calls()))
				}
				inOrder(t, got[0], "make a page", "The page is index.html.", last)
				s := lastOf[*contract.TurnStartedData](t, d.harness, sid, contract.EventTurnStarted)
				if prompt == "" && (s.Source != "continuation" || s.PromptID != nil) || prompt != "" && (s.PromptID == nil || promptText(s.Prompt) != prompt) {
					t.Errorf("the reply is %+v", s)
				}
			})
		}
	}
}

// The owner picks another agent and another machine at once. The new agent starts on the files that the last one left, on a
// computer as on a server, however long they take. A wait in which nothing comes ends as that of a move does (D-980).
func TestANewAgentStartsOnTheFilesOfTheLastOne(t *testing.T) {
	const stall = contract.HandoffSyncStallMs * time.Millisecond
	for _, role := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, comes := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, the files come: %v", role, comes), func(t *testing.T) {
				h := newHarness(t, func(d *Deps) {
					if d.Role = role; role == contract.DeviceMachine {
						d.Hints = &shutGate{seqs: map[string]int64{}, held: map[string]func(){}}
					}
				})
				h.syncer.SetApplied(spaceID, 5)
				m := h.createMsg("req_1", "", "go on")
				m.HandoverFrom = &contract.HandoverFrom{HandoverStint: ref("opencode", sidB, nil), SpaceSeqs: map[string]int64{spaceID: 7}}
				h.mustAck(m)
				start := h.clk.Now()
				if !comes {
					h.advanceWithin("the end of the wait", start, time.Second, stall-time.Second, stall+2*time.Second, func() bool { return len(h.createFailures()) == 1 })
					if code := h.createFailures()[0].Error.Code; code != contract.CodeSyncTimeout || h.spawns() != 0 {
						t.Fatalf("it failed with %s after %d starts of an agent", code, h.spawns())
					}
					return
				}
				for h.clk.Now().Sub(start) < 3*stall {
					h.syncer.SetDownloaded(spaceID, int64(h.clk.Now().Sub(start)))
					h.advance(time.Second, time.Second)
				}
				settle()
				if n := h.spawns(); n != 0 || len(h.createFailures()) != 0 {
					t.Fatalf("%d agents and %d failures while the files came", n, len(h.createFailures()))
				}
				h.syncer.SetApplied(spaceID, 7)
				h.waitFor("the agent", func([]contract.Message) bool { return h.spawns() == 1 })
			})
		}
	}
}

// The device that cut the last reply could not send some of its files: the new agent hears which ones, whatever agent it is,
// before the owner's words, and the project's own part of the wait knows them too.
func TestANewAgentHearsOfLateFiles(t *testing.T) {
	for _, kind := range []string{"opencode", "claude"} {
		t.Run(kind, func(t *testing.T) {
			store, p := newStorage(), newProject()
			close(p.free)
			d, claude := readyDevice(t, store, "dev_a", p, "opencode")
			cut, late := true, []string{"src/cart.ts", "src/new.css"}
			from := &contract.HandoverFrom{HandoverStint: ref("claude", sidA, putTranscript(t, store, "claude", sidA, claudeSaid(t, sidA, "make a page", "The page is"))), Cut: &cut, PendingPaths: late}
			d.replies(d.made(d.begin(kind, "make it blue", from)), 1)
			got := d.all(kind, claude)
			if len(got) != 1 {
				t.Fatalf("the agent got %q", got)
			}
			inOrder(t, got[0], "These files may not have their latest changes: src/cart.ts, src/new.css.", "make a page", "make it blue")
			if asked := p.calls(); len(asked) != 1 || !slices.Equal(asked[0].Old, late) {
				t.Errorf("the project was asked for with %+v", asked)
			}
		})
	}
}

// The owner stops the first message of a change while it waits for the project. The change is over with that, so the next
// message has to go to an agent that knows the conversation.
func TestAStopInTheWaitOfAChange(t *testing.T) {
	for _, kind := range []string{"opencode", "claude"} {
		t.Run(kind, func(t *testing.T) {
			store, p := newStorage(), newProject()
			d, claude := readyDevice(t, store, "dev_a", p, "opencode")
			from := &contract.HandoverFrom{HandoverStint: ref("claude", sidA, putTranscript(t, store, "claude", sidA, claudeSaid(t, sidA, "make a page", "The page is index.html.")))}
			sid := d.made(d.begin(kind, "hold it blue\nfake:sleep 600000", from))
			d.line(sid, p)
			d.mustAck(&contract.SessionCancelMsg{SessionID: sid, Epoch: 1, Reason: "owner"})
			if end := d.replies(sid, 1); end.StopReason != contract.TurnEndCancelled || end.Error != nil {
				t.Fatalf("the reply ended with %+v", end)
			}
			close(p.free)
			d.waitState(sid, contract.HolderIdle)
			d.say(sid, 1, "and larger")
			inOrder(t, strings.Join(d.all(kind, claude), "\n"), "make a page", "The page is index.html.", "hold it blue", "and larger")
		})
	}
}

// A session of a change that leaves while its first message waits was not answered, so the router gives it up and makes
// another one. Its agent gets no word, and no reply of it was cut. The same holds when the owner wrote nothing.
func TestAChangeLeavesInTheWait(t *testing.T) {
	ends := maps.Clone(ends)
	ends["the server stops"] = func(h *harness, sid string, _ int64) {
		h.e.EndSessions(h.t.Context(), contract.ContinuationShutdown, 20*time.Second)
		if left := h.releases(sid); len(left) != 1 || left[0].Continuation.Needed {
			h.t.Fatalf("left with %+v", left)
		}
	}
	for _, kind := range []string{"opencode", "claude"} {
		for how, leave := range ends {
			for _, prompt := range []string{"make it blue", ""} {
				t.Run(fmt.Sprintf("%s, %s, a message: %v", kind, how, prompt != ""), func(t *testing.T) {
					store, p := newStorage(), newProject()
					d, claude := readyDevice(t, store, "dev_a", p, "opencode")
					from := &contract.HandoverFrom{HandoverStint: ref("claude", sidA, putTranscript(t, store, "claude", sidA, claudeSaid(t, sidA, "make a page", "The page is index.html.")))}
					sid := d.made(d.begin(kind, prompt, from))
					d.line(sid, p)
					leave(d.harness, sid, 1)
					d.waitGone(sid)
					d.waitFor("the end of the agent", func([]contract.Message) bool { return len(d.e.agentsOf(sid, nil)) == 0 })
					if got := d.all(kind, claude); len(got) != 0 || len(d.eventsOf(sid, contract.EventTurnEnded)) != 0 {
						t.Errorf("the agent got %q, the chat %q", got, chatOf(d.harness, sid))
					}
				})
			}
		}
	}
}

// A new session of a simple agent that leaves in the wait goes on elsewhere, also one whose agent has no modes: its message
// was never the agent's, so it comes from the router's queue, once.
func TestANewSimpleSessionLeavesInTheWait(t *testing.T) {
	for _, kind := range []string{"opencode", "no-modes"} {
		t.Run(kind, func(t *testing.T) {
			store, p, free := newStorage(), newProject(), newProject()
			close(free.free)
			a, _ := readyDevice(t, store, "dev_a", p, kind)
			b, _ := readyDevice(t, store, "dev_b", free, kind)
			sid := a.made(a.begin(kind, "make a page", nil))
			a.line(sid, p)
			left := a.leave(sid, 1, "now")
			if got := a.all(kind, nil); left.Continuation.Needed || len(got) != 0 {
				t.Fatalf("it left with %+v, its agent got %q", left.Continuation, got)
			}
			b.come(sid, kind, 2, left)
			b.again(sid, 2, 1, "prm_1", "make a page")
			b.replies(sid, 1)
			if got := b.all(kind, nil); !slices.Equal(got, []string{"make a page"}) {
				t.Errorf("the agents got %q", got)
			}
		})
	}
}

// A lease that runs out in the middle of a reply cuts it, and the record of a simple agent has the same end then as after the
// owner's Stop. The router knows that nobody stopped it, so the reply goes on, here and on another device. Its message is not
// sent again, also when the router did not hear that it ran.
func TestAFencedReplyOfASimpleAgentGoesOn(t *testing.T) {
	for _, tc := range []struct {
		name            string
		elsewhere, lost bool
	}{{"here", false, false}, {"on another device", true, false}, {"the router did not hear of it", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			store := newStorage()
			a, b := newKindsDevice(t, store, "dev_a", []string{"opencode"}), newKindsDevice(t, store, "dev_b", []string{"opencode"})
			sid := a.made(a.begin("opencode", "make a page\nfake:echo The page is index.html.", nil))
			a.replies(sid, 1)
			prompt := "make it blue\nfake:sleep 600000"
			a.mustPrompt(sid, 1, "prm_cut", prompt)
			a.waitFor("the message", func([]contract.Message) bool {
				return strings.Contains(strings.Join(a.all("opencode", nil), "\n"), "make it blue")
			})
			a.fenceOffline(sid)
			a.welcomeWith(a.lease(sid, 1, contract.RunnerACP))
			left := a.left(sid, 1)
			if !left.Continuation.Needed {
				t.Fatalf("nobody stopped the reply, and it left with %+v", left.Continuation)
			}
			on := a
			if tc.elsewhere {
				on = b
			}
			if tc.lost { // the message is in the queue, and goes out again with the epoch in which it did before
				left.Continuation.Needed = false
			}
			before := len(on.all("opencode", nil))
			on.come(sid, "opencode", 2, left)
			if tc.lost {
				on.again(sid, 2, 1, "prm_cut", prompt)
			}
			on.waitFor("the end of the reply", func([]contract.Message) bool {
				ends := on.eventsOf(sid, contract.EventTurnEnded)
				return len(ends) > 0 && decode[*contract.TurnEndedData](t, ends[len(ends)-1]).StopReason == contract.TurnEndEndTurn
			})
			got := on.all("opencode", nil)[before:]
			if len(got) != 1 || !strings.Contains(got[0], "Continue") && !strings.Contains(got[0], "continue") {
				t.Fatalf("the agent got %q", got)
			}
			if tc.elsewhere { // the conversation comes as text there, with the message that ran in it
				inOrder(t, got[0], "> The page is index.html.", "> make it blue")
			}
		})
	}
}
