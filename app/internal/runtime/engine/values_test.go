package engine

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// The values of a session's project (values.md §4.5, §6.5): they are asked for before the agent starts, a session that
// starts without them says so once, and a computer sends what changed before a session leaves it.

var twoValues = trustItem(contract.TrustValues, "2 values in 1 file", "shop")

// valuesNotices are what a session said about missing values, in order.
func valuesNotices(h *harness, sid string) []string {
	var out []string
	for _, ev := range h.events(sid) {
		var d struct {
			Update struct {
				SessionUpdate, Severity, Title, Description string
			} `json:"update"`
		}
		if !strings.HasPrefix(ev.EventKey, "notice:values:") || json.Unmarshal(ev.Data, &d) != nil {
			continue
		}
		if ev.EventKey != "notice:values:"+contract.SHA256Hex([]byte(d.Update.Description))[:16] || d.Update.SessionUpdate != "notice" ||
			d.Update.Severity != "info" || d.Update.Title != "This session is missing .env values" {
			h.t.Fatalf("notice %s %+v", ev.EventKey, d.Update)
		}
		out = append(out, d.Update.Description)
	}
	return out
}

// The agent's software comes first, then the values of the session's own project, then the look at its folder: the machine
// asks the owner about values that it learned of just now.
func TestValuesComeBeforeTheFolderIsListed(t *testing.T) {
	order := make(chan string, 20)
	h := newHarness(t, onMachine, func(d *Deps) {
		d.Prepare = func(context.Context) error { order <- "software"; return nil }
		d.Values.Ready = func(_ context.Context, space, cwd string) { order <- "values of " + space + " " + cwd }
	})
	h.adapter.FolderTrustFunc = func(context.Context, string) (contract.FolderTrust, error) {
		order <- "list"
		return listing(), nil
	}
	starts := func(cwd string) {
		t.Helper()
		want := []string{"software", "values of " + spaceID + " " + cwd, "list"}
		if got := []string{<-order, <-order, <-order}; !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	m := h.createWith("req_v1", nil)
	h.mustAck(m)
	starts(m.Cwd)
	h.created()
	for len(order) > 0 {
		<-order
	}
	h.ready(sidA, 7)
	starts("proj")
}

// Values that are missing when the agent starts are said once, for a new session, an idle one and a reply that moved.
func TestASessionWithoutItsValuesSaysSo(t *testing.T) {
	const why = "The computer that has them is asleep or away."
	missing := func(d *Deps) {
		d.Values.Missing = func(space, cwd string) string {
			if space == spaceID && (cwd == "proj" || cwd == "new/dir") {
				return why
			}
			return "another folder: " + space + " " + cwd
		}
	}
	t.Run("new", func(t *testing.T) {
		h := newHarness(t, onMachine, missing)
		h.mustAck(h.createWith("req_v2", nil))
		sid := h.created().SessionID
		h.waitFor("the notice", func([]contract.Message) bool { return len(valuesNotices(h, sid)) == 1 })
		if got := valuesNotices(h, sid)[0]; got != why {
			t.Fatalf("said %q", got)
		}
	})
	for name, opts := range map[string][]func(*contract.LeaseGrantedMsg){"idle": nil, "moved": {cutReply}} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, onMachine, missing)
			h.grant(sidA, 3, opts...)
			h.waitFor("the notice", func([]contract.Message) bool { return len(valuesNotices(h, sidA)) == 1 })
			if got := valuesNotices(h, sidA)[0]; got != why || len(h.releases(sidA)) != 0 {
				t.Fatalf("said %q, %d releases", got, len(h.releases(sidA)))
			}
		})
	}
	t.Run("nothing is missing", func(t *testing.T) {
		h := newHarness(t, onMachine, func(d *Deps) { d.Values.Missing = func(string, string) string { return "" } })
		h.ready(sidA, 3)
		settle()
		if got := valuesNotices(h, sidA); len(got) != 0 {
			t.Fatalf("said %q", got)
		}
	})
}

// A reply that moves to a machine where nobody was asked about the project's values goes on without them, and says that. When
// it has ended the session goes back, so that the next message lists the folder, and the owner is asked. The look at the
// folder can end before the reply does, or after it.
func TestAMovedReplyWithoutValuesMakesTheNextMessageAsk(t *testing.T) {
	for name, tc := range map[string]struct {
		cut  contract.TurnState
		late bool
	}{
		"while it runs":           {contract.TurnMidTurn, false},
		"after it ended":          {contract.TurnMidTurn, true},
		"it had ended before":     {contract.TurnUnknown, false},
		"it had ended, late look": {contract.TurnUnknown, true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, onMachine)
			look := make(chan struct{})
			h.adapter.FolderTrustFunc = func(context.Context, string) (contract.FolderTrust, error) {
				<-look
				return listing(hookPost, twoValues), nil
			}
			if tc.cut == contract.TurnUnknown {
				h.adapter.setTurn(sidA, contract.TurnIdle)
			}
			if !tc.late {
				close(look)
			}
			h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationBringBack, TurnState: tc.cut}))
			if tc.cut == contract.TurnMidTurn {
				h.advanceUntil("the reply's end", 250*time.Millisecond, time.Minute, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 1 })
			}
			if tc.late {
				h.waitState(sidA, contract.HolderIdle)
				if len(h.releases(sidA)) != 0 {
					t.Fatal("the session went back before the folder was looked at")
				}
				close(look)
			}
			rel := h.waitRelease(sidA)
			if c := rel.Continuation; c.Needed || c.Reason != contract.ContinuationNone && c.Reason != contract.ContinuationBringBack || c.TurnState != contract.TurnIdle {
				t.Fatalf("the session went back with %+v", c)
			}
			if got := valuesNotices(h, sidA); len(got) != 1 || !strings.Contains(got[0], "Your next message") {
				t.Fatalf("said %q", got)
			}
			if got := trustNotices(h, sidA); len(got) != 1 || !strings.HasSuffix(got[0], " 1 hook (PostToolUse).") {
				t.Fatalf("the hook's line: %q", got)
			}
			h.waitGone(sidA)
			h.grant(sidA, 4, func(m *contract.LeaseGrantedMsg) { m.Trust = grantOf(hookPost) })
			h.waitFor("the question", func([]contract.Message) bool {
				asked := testrouter.OfType[*contract.SessionTrustNeededMsg](h.r)
				return len(asked) == 1 && slices.Contains(asked[0].Trust.Items, twoValues)
			})
		})
	}
}

// The message of a cut reply is no next message: it runs here without the values too, also when the look for it needs a second
// try and an older reply goes on before it. Then the session goes back.
func TestTheMessageOfAMovedReplyRunsBeforeTheNextOneAsks(t *testing.T) {
	w := newCutWorld()
	w.know("msg:u0:0", "turn:"+firstTurn+":start")
	w.say("u0", "build it")
	w.turnIs(contract.TurnMidTurn)
	w.failKeys(contract.NewError(contract.CodeUnavailable, "away for a moment"))
	m := w.machine(t, onMachine)
	trusting(m.harness, listing(twoValues))
	m.grant(sidA, 3, withContinuation(cutText("deploy to staging")))
	m.resumed()
	m.waitFor("the news", func([]contract.Message) bool { return len(valuesNotices(m.harness, sidA)) == 1 })
	w.failKeys(nil)
	m.speaks()
	m.advanceUntil("the older reply", 250*time.Millisecond, 20*time.Second, func() bool { return len(m.states(sidA)) > 0 })
	m.adapter.setTurn(sidA, contract.TurnIdle)
	m.advanceUntil("the release", 250*time.Millisecond, 30*time.Second, func() bool { return len(m.releases(sidA)) > 0 })
	if got := m.texts(); !slices.Equal(got, []string{"deploy to staging + " + contract.SentAgainText}) {
		t.Fatalf("the agent got %q", got)
	}
	if c := m.releases(sidA)[0].Continuation; c.Needed || c.Reason != contract.ContinuationNone {
		t.Fatalf("the session went back with %+v", c)
	}
}

// Values that the owner decided on, either way, are no news.
func TestAMovedReplyWithDecidedValuesStays(t *testing.T) {
	h := newHarness(t, onMachine)
	trusting(h, listing(twoValues))
	h.grant(sidA, 3, cutReply, func(m *contract.LeaseGrantedMsg) { m.Trust = grantOf(twoValues) })
	h.advanceUntil("the reply's end", 250*time.Millisecond, time.Minute, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 1 })
	h.waitState(sidA, contract.HolderIdle)
	settle()
	if n, said := len(h.releases(sidA)), valuesNotices(h, sidA); n != 0 || len(said) != 0 {
		t.Fatalf("%d releases, said %q", n, said)
	}
}

// Before a session leaves, the changed environment files of this computer go out (handoff.md §2.1, R4). The release waits for
// that, as long as its budget lets it.
func TestASessionLeavesAfterItsValuesWentOut(t *testing.T) {
	var sent atomic.Int32
	went := make(chan struct{})
	h := newHarness(t, func(d *Deps) {
		d.Values.Send = func(ctx context.Context) {
			sent.Add(1)
			select {
			case <-went:
			case <-ctx.Done():
			}
		}
	})
	h.ready(sidA, 2)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, When: "turn_end", Reason: "handoff"})
	h.waitFor("the values", func([]contract.Message) bool { return sent.Load() == 1 })
	settle()
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released before the values went out")
	}
	close(went)
	h.waitRelease(sidA)

	went = make(chan struct{}) // a router that does not answer
	h.waitGone(sidA)
	h.ready(sidA, 3)
	start := h.clk.Now()
	go h.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second)
	h.waitFor("the values", func([]contract.Message) bool { return sent.Load() == 2 })
	h.advanceUntil("the release", time.Second, 20*time.Second, func() bool { return len(h.releases(sidA)) == 2 })
	if d := h.clk.Now().Sub(start); d > 19*time.Second {
		t.Fatalf("released after %v of 20 s", d)
	}
}
