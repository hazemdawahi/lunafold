package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// The wait for a session's project (environment.md §10.1): the message goes to the agent once, after the project is ready,
// and no end of the wait loses it or gives it twice. The agents here write their messages into the session's file, as real
// ones do.

// The clock of a test runs far ahead of an agent on a slow machine. So it goes on for soon until something comes, and patient
// gives an agent's file minutes instead of acpCancelWaitMs: what comes soon did not wait for that limit.
const soon = 2 * time.Minute

func patient(d *Deps) { d.Timing.AcpCancelWait = 10 * time.Minute }

// project is a fake of what makes projects ready: each call says its first line, waits for free, and says its last one.
type project struct {
	free chan struct{}
	err  error

	mu    sync.Mutex
	asked []ReadyRequest
	begin ReadyStep // "" title: says nothing
	end   ReadyStep
	ended int // calls that ran to their end
	left  int // calls whose session waits no longer: the work goes on without them
}

func newProject() *project {
	return &project{free: make(chan struct{}), begin: ReadyStep{Title: "Getting shop ready", Description: "Node 22, packages (npm)"},
		end: ReadyStep{Shown: true, Title: "shop is ready", Description: "It took 3 s."}}
}

func (p *project) ready(ctx context.Context, r ReadyRequest, say func(ReadyStep)) error {
	p.mu.Lock()
	p.asked = append(p.asked, r)
	begin, end := p.begin, p.end
	p.mu.Unlock()
	if begin.Title != "" {
		say(begin)
	}
	select {
	case <-p.free:
	case <-ctx.Done():
		p.mu.Lock()
		p.left++
		p.mu.Unlock()
		return ctx.Err()
	}
	if end.Title != "" && !errors.Is(p.err, ErrNotYet) {
		say(end)
	}
	p.mu.Lock()
	p.ended++
	p.mu.Unlock()
	return p.err
}

func (p *project) calls() []ReadyRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}

func (p *project) gone() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.left
}

func (p *project) finished() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ended
}

// told is what the agents of a harness got: each prompt with the events that the router had by then.
type told struct {
	whole bool // a prompt counts with all its blocks, else with the first one

	mu   sync.Mutex
	got  []string
	seen [][]string
	in   []string // every method, in order
	file []contract.CanonicalEventInput
}

// write puts a message into the file of sid.
func (a *told) write(h *harness, sid, text string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.file = append(a.file, userEvent(h.t, fmt.Sprintf("u%d", len(a.file)), text))
	a.saveLocked(h, sid)
}

// saveLocked gives h the file of sid as a has it; a.mu is held.
func (a *told) saveLocked(h *harness, sid string) {
	path := filepath.Join(h.state, "file-"+sid)
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		h.t.Error(err)
	}
	h.adapter.mu.Lock()
	h.adapter.files[sid], h.adapter.tail = path, slices.Clone(a.file)
	h.adapter.mu.Unlock()
}

// noteStop writes the agent's note that its reply was stopped into the file of sid: no agent goes on by itself after it.
func (a *told) noteStop(h *harness, sid string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.file = append(a.file, h.e.event(fmt.Sprintf("sys:u%d", len(a.file)), &contract.AcpUpdateData{Source: "transcript",
		Update: contract.AcpSessionUpdate(`{"sessionUpdate":"notice","severity":"info","title":"` + interruptedTitle + `"}`)}))
	a.saveLocked(h, sid)
	h.adapter.setTurn(sid, contract.TurnIdle)
}

// lastKey is the event key of the last record in the file.
func (a *told) lastKey() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.file[len(a.file)-1].EventKey
}

func (a *told) texts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.got)
}

func (a *told) methods() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.in)
}

func (a *told) times(text string) int { return countOf(a.texts(), text) }

// serve answers one message after the other. A prompt that starts with "hold" runs until its cancel.
func (a *told) serve(h *harness, p *fakes.Process) {
	s := &scripted{p: p}
	var held json.RawMessage
	r := bufio.NewReader(p.AgentIn())
	for {
		raw, err := r.ReadBytes('\n')
		var m rpcIn
		if len(raw) > 0 && json.Unmarshal(raw, &m) == nil && m.Method != "" {
			a.mu.Lock()
			a.in = append(a.in, m.Method)
			a.mu.Unlock()
			switch m.Method {
			case "session/cancel":
				if held != nil {
					var d struct{ SessionID string }
					_ = json.Unmarshal(m.Params, &d)
					a.noteStop(h, d.SessionID)
					s.reply(held, map[string]any{"stopReason": "cancelled"})
					held = nil
				}
			default:
				basic(func(s *scripted, m rpcIn) {
					var d struct {
						SessionID string
						Prompt    []struct{ Text string }
					}
					_ = json.Unmarshal(m.Params, &d)
					text, last := d.Prompt[0].Text, d.Prompt[0].Text
					for _, more := range d.Prompt[1:] {
						if a.whole {
							text, last = text+"\n"+more.Text, more.Text
						}
					}
					a.write(h, d.SessionID, text)
					keys := chatOf(h, sidA)
					a.mu.Lock()
					a.got = append(a.got, text)
					a.seen = append(a.seen, keys)
					a.mu.Unlock()
					if strings.HasPrefix(last, "hold") {
						held = m.ID
						return
					}
					s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
				})(s, m)
			}
		}
		if err != nil {
			p.Exit(nil)
			return
		}
	}
}

// chatOf names what the chat of sid got, in order: the replies' starts and ends, and the lines of the wait.
func chatOf(h *harness, sid string) []string {
	var out, keys []string
	for _, ev := range h.events(sid) {
		switch {
		case ev.Type == contract.EventTurnStarted && slices.Contains(keys, ev.EventKey): // it stands there since the wait
		case ev.Type == contract.EventTurnStarted:
			out, keys = append(out, "words"), append(keys, ev.EventKey)
		case ev.Type == contract.EventTurnEnded:
			out = append(out, "end")
		case strings.HasPrefix(ev.EventKey, "notice:ready:"):
			var d struct {
				Update struct{ Title string }
			}
			_ = json.Unmarshal(ev.Data, &d)
			out = append(out, d.Update.Title)
		}
	}
	return out
}

// waiting is a harness of a machine whose projects p makes ready, and what its agents get. sidA had a message before.
func waiting(t *testing.T, p *project, mod ...func(*Deps)) (*harness, *told) {
	t.Helper()
	h := newHarness(t, append([]func(*Deps){onMachine, func(d *Deps) { d.Ready = p.ready }}, mod...)...)
	a := &told{}
	h.script = func(proc *fakes.Process) { go a.serve(h, proc) }
	a.write(h, sidA, "hello")
	return h, a
}

// waits sends a message to sidA and returns once the chat says that its project is made ready.
func (h *harness) waits(p *project, epoch int64, promptID, text string) {
	h.t.Helper()
	d, err := h.prompt(sidA, epoch, promptID, text)
	if err != nil {
		h.t.Fatal(err)
	}
	n := countOf(chatOf(h, sidA), p.begin.Title)
	h.advanceUntil("the line", 100*time.Millisecond, soon, func() bool { return countOf(chatOf(h, sidA), p.begin.Title) > n })
	select {
	case <-d.Done(): // the router sends a message again that waits long for its ack
	case <-time.After(waitMax):
		h.t.Fatal("not acked in the wait")
	}
}

// inQueue says what the router does with its queue: a message stays there until a turn.started names it.
func inQueue(t *testing.T, promptID string, hs ...*harness) bool {
	t.Helper()
	for _, h := range hs {
		for _, ev := range h.eventsOf(sidA, contract.EventTurnStarted) {
			if d := decode[*contract.TurnStartedData](t, ev); d.PromptID != nil && *d.PromptID == promptID {
				return false
			}
		}
	}
	return true
}

// again sends a message as the router does after the lease of its first delivery.
func (h *harness) again(sid string, epoch, before int64, promptID, text string) {
	h.t.Helper()
	if _, err := h.deliver(&contract.SessionPromptMsg{SessionID: sid, Epoch: epoch, Prompt: contract.QueuedPrompt{PromptID: promptID,
		Content: []contract.PromptContentBlock{contract.TextBlock(text)}, DeliveredEpoch: &before}}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) waitCalls(p *project, n int) {
	h.t.Helper()
	h.until("the project is asked for", func() bool { return len(p.calls()) >= n })
}

func wantList(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s: got %q, want %q", what, got, want)
	}
}

func revokeNow(sid string, epoch int64) *contract.LeaseRevokeMsg {
	deadline := int64(30_000)
	return &contract.LeaseRevokeMsg{SessionID: sid, Epoch: epoch, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline}
}

func TestAMessageWaitsForItsProject(t *testing.T) {
	p := newProject()
	h, a := waiting(t, p)
	h.ready(sidA, 2)
	h.waits(p, 2, "prm_1", "fix the bug")
	wantList(t, "after a second", chatOf(h, sidA), "words", "Getting shop ready")
	first := h.eventsOf(sidA, contract.EventTurnStarted)[0]
	if d := decode[*contract.TurnStartedData](t, first); d.PromptID != nil || d.Waits == nil || *d.Waits != "prm_1" || len(d.Prompt) != 1 {
		t.Fatalf("the reply that waits is %+v", d)
	}
	// A second message stays in the router's queue meanwhile.
	if _, err := h.prompt(sidA, 2, "prm_2", "and this"); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("a second message in the wait: %v", err)
	}
	if n := len(a.texts()); n != 0 {
		t.Fatalf("the agent got %d messages in the wait", n)
	}
	if got := h.e.Replies(); len(got) != 0 { // what the agent left running before is no part of a reply
		t.Fatalf("a message that waits counts as a reply: %v", got)
	}
	if got := h.e.Working(); len(got) != 0 {
		t.Fatalf("something works in %v while the message waits", got)
	}
	close(p.free)
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	wantList(t, "the agent got", a.texts(), "fix the bug")
	wantList(t, "before the agent's first word", a.seen[0], "words", "Getting shop ready", "shop is ready")
	starts := h.eventsOf(sidA, contract.EventTurnStarted)
	if d := decode[*contract.TurnStartedData](t, starts[1]); len(starts) != 2 || starts[1].EventKey != first.EventKey || starts[1].TS != first.TS || d.Waits != nil || d.PromptID == nil || *d.PromptID != "prm_1" {
		t.Fatalf("%d starts, the last one %+v", len(starts), d)
	}
	if got := p.calls(); len(got) != 1 || got[0].SpaceID != spaceID || got[0].Cwd != "proj" || got[0].SessionID != sidA || !got[0].Trusted(t.Context()) {
		t.Fatalf("asked for %+v", got)
	}
	h.waitState(sidA, contract.HolderIdle)
	h.mustPrompt(sidA, 2, "prm_2", "and this")
	h.waitFor("the second reply", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
	wantList(t, "the agent got", a.texts(), "fix the bug", "and this")
	if n := len(h.eventsOf(sidA, contract.EventTurnStarted)); n != 3 {
		t.Fatalf("%d starts of a reply that did not wait", n-2)
	}
}

// The router hears of the reply that waits before the ack of its message. A machine that ended between the two would leave a
// message that was delivered and began no reply: the next one could take the same words of the message before it for this one.
func TestAMessageThatWaitsIsAckedAfterItsStart(t *testing.T) {
	p := newProject()
	h, _ := waiting(t, p)
	h.ready(sidA, 2)
	takes := make(chan struct{})
	h.on(contract.TypeSessionEvents, func(contract.Message) (any, error) {
		<-takes
		return contract.SessionEventsResult{}, nil
	})
	d, err := h.prompt(sidA, 2, "prm_1", "hello")
	if err != nil {
		t.Fatal(err)
	}
	h.advanceUntil("the start", 100*time.Millisecond, soon, func() bool { return len(h.eventsOf(sidA, contract.EventTurnStarted)) == 1 })
	h.advance(time.Second, 100*time.Millisecond)
	select {
	case <-d.Done():
		t.Fatal("acked before the router took the start")
	default:
	}
	close(takes)
	select {
	case <-d.Done():
	case <-time.After(waitMax):
		t.Fatal("not acked in the wait")
	}
	close(p.free)
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
}

// A project that is ready at once shows nothing, and a failure is said once, however short the wait was. The message goes
// to the agent all the same.
func TestAShortWaitSaysOnlyAFailureAndOnce(t *testing.T) {
	const failed = "shop is ready, but for one thing"
	for _, fails := range []bool{false, true} {
		p := newProject()
		p.end = ReadyStep{}
		var want []string
		if fails {
			p.end, p.err = ReadyStep{Shown: true, Title: failed, Description: "Postgres: no room. The agent knows."}, errors.New("no room")
			want = []string{failed}
		}
		close(p.free)
		h, a := waiting(t, p)
		h.ready(sidA, 2)
		for i, text := range []string{"one", "two"} {
			h.mustPrompt(sidA, 2, "prm_"+text, text)
			h.waitFor("the reply", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == i+1 })
			h.waitState(sidA, contract.HolderIdle)
		}
		wantList(t, "the agent got", a.texts(), "one", "two")
		wantList(t, "before its first word", a.seen[0], append([]string{"words"}, want...)...)
		wantList(t, "in all", chatOf(h, sidA), append(append([]string{"words"}, want...), "end", "words", "end")...)
	}
}

func TestAWaitEndsAfterFiveMinutes(t *testing.T) {
	p := newProject()
	h, a := waiting(t, p)
	h.ready(sidA, 2)
	h.waits(p, 2, "prm_1", "fix the bug")
	took := h.advanceUntil("the message goes on", time.Second, 400*time.Second, func() bool { return a.times("fix the bug") == 1 })
	if took < (contract.ProjectReadyWaitMs-5000)*time.Millisecond {
		t.Fatalf("the wait ended after %v", took)
	}
	wantList(t, "before the agent's first word", a.seen[0], "words", "Getting shop ready", "shop is still getting ready")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	h.until("nobody listens any more", func() bool { return p.gone() == 1 })
	close(p.free)
	wantList(t, "in all", chatOf(h, sidA), "words", "Getting shop ready", "shop is still getting ready", "end")
}

// The project's work goes on, and nobody waits for it any longer: the message goes, with a line only when the chat already
// says that it waits.
func TestNobodyWaitsForALongJobTwice(t *testing.T) {
	for _, long := range []bool{true, false} {
		p := newProject()
		p.err = ErrNotYet
		h, a := waiting(t, p)
		h.ready(sidA, 2)
		want := []string{"words"}
		if long {
			h.waits(p, 2, "prm_1", "fix the bug")
			want = append(want, "Getting shop ready", "shop is still getting ready")
			close(p.free)
		} else {
			close(p.free)
			h.mustPrompt(sidA, 2, "prm_1", "fix the bug")
		}
		h.waitEvent(sidA, contract.EventTurnEnded, nil)
		wantList(t, "before the agent's first word", a.seen[0], want...)
	}
}

// What comes in the wait can run in the session, and nobody was asked about it. The chat says so once, as in a reply that
// moved here, and what only the machine runs is asked for with the next message.
func TestFilesThatComeInTheWait(t *testing.T) {
	setup := trustItem(contract.TrustSetup, "npm", "setup")
	p := newProject()
	h, a := waiting(t, p, patient)
	h.ready(sidA, 2)
	h.waits(p, 2, "prm_1", "hold the first")
	trusting(h, listing(hookPre, setup))
	if p.calls()[0].Trusted(t.Context()) {
		t.Fatal("the work is told that all is trusted")
	}
	close(p.free)
	h.until("the notice", func() bool {
		return slices.ContainsFunc(h.events(sidA), func(ev contract.CanonicalEventInput) bool {
			return strings.HasPrefix(ev.EventKey, "notice:trust:") && strings.Contains(string(ev.Data), "PreToolUse") && !strings.Contains(string(ev.Data), "npm")
		})
	})
	h.until("the message", func() bool { return a.times("hold the first") == 1 })
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	h.advanceUntil("the session goes back", 500*time.Millisecond, soon, func() bool { return len(h.releases(sidA)) == 1 })
	if c := h.releases(sidA)[0].Continuation; c.Needed {
		t.Fatalf("released with %+v", c)
	}
}

// Stop ends the wait and not the work: the reply ends as cancelled, its agent never hears of the message, and the next one
// waits for the same project. Also before the wait shows in the chat.
func TestStopInTheWait(t *testing.T) {
	for _, long := range []bool{true, false} {
		p := newProject()
		h, a := waiting(t, p, patient)
		h.ready(sidA, 2)
		want := []string{"words", "end"}
		if long {
			h.waits(p, 2, "prm_1", "hold the first")
			want = slices.Insert(want, 1, p.begin.Title)
		} else if _, err := h.prompt(sidA, 2, "prm_1", "hold the first"); err != nil {
			t.Fatal(err)
		} else {
			h.waitCalls(p, 1)
		}
		h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
		h.advanceUntil("the reply ends", 100*time.Millisecond, soon, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 1 })
		if d := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); d.StopReason != contract.TurnEndCancelled || inQueue(t, "prm_1", h) {
			t.Fatalf("ended with %s; in the queue: %v", d.StopReason, inQueue(t, "prm_1", h))
		}
		wantList(t, "in the chat", chatOf(h, sidA), want...)
		if n := countOf(a.methods(), "session/cancel"); n != 0 || p.finished() != 0 {
			t.Fatalf("%d cancels; the work ended with the wait: %v", n, p.finished() != 0)
		}
		h.waitState(sidA, contract.HolderIdle)
		if _, err := h.prompt(sidA, 2, "prm_2", "the second"); err != nil {
			t.Fatal(err)
		}
		h.waitCalls(p, 2)
		if a.times("the second") != 0 {
			t.Fatal("the second message did not wait")
		}
		close(p.free)
		h.waitFor("the second reply", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
		wantList(t, "the agents got", a.texts(), "the second")
	}
}

// A new session has no file before its first message, and no agent goes on with a session that has none. So the agent gets the
// message that the owner stopped, and its cancel once the message is in the file: the session can go on with the next one,
// also after it left. One that leaves before that takes the stopped message along in its file, and nobody goes on with it.
func TestStopInTheFirstWaitOfANewSession(t *testing.T) {
	for _, moves := range []bool{false, true} {
		p := newProject()
		h, a := waiting(t, p, patient)
		h.mustAck(h.createMsg("req_new", "", "hold the first"))
		h.waitCalls(p, 1)
		sid := h.registrations()[0].Session.SessionID
		h.advanceUntil("the line", 100*time.Millisecond, soon, func() bool { return len(chatOf(h, sid)) == 2 })
		h.mustAck(&contract.SessionCancelMsg{SessionID: sid, Epoch: 1, Reason: "owner"})
		if moves {
			h.mustAck(revokeNow(sid, 1))
		}
		done := func() bool { return len(h.eventsOf(sid, contract.EventTurnEnded)) == 1 }
		if moves {
			done = func() bool { return len(h.releases(sid)) == 1 }
		}
		h.advanceUntil("the reply ends", 100*time.Millisecond, soon, done)
		wantList(t, "the agent got", a.texts(), "hold the first")
		if n := countOf(a.methods(), "session/cancel"); n == 0 || p.finished() != 0 {
			t.Fatalf("moves %v: %d cancels; the work ended with the wait: %v", moves, n, p.finished() != 0)
		}
		if moves {
			if c := h.releases(sid)[0].Continuation; c.Needed {
				t.Fatalf("left with %+v", c)
			}
			continue
		}
		if d := lastOf[*contract.TurnEndedData](t, h, sid, contract.EventTurnEnded); d.StopReason != contract.TurnEndCancelled {
			t.Fatalf("ended with %s", d.StopReason)
		}
		close(p.free)
		h.waitState(sid, contract.HolderIdle)
		h.mustPrompt(sid, 1, "prm_2", "the second")
		h.waitFor("the second reply", func([]contract.Message) bool { return len(h.eventsOf(sid, contract.EventTurnEnded)) == 2 })
		wantList(t, "the agent got", a.texts(), "hold the first", "the second")
	}
}

// ends are the ways in which a session leaves in the wait: a move, the end of its lease while the router is away, a lease that
// the router gave to somebody else, and a stop of the runner.
var ends = map[string]func(h *harness, sid string, epoch int64){
	"a move": func(h *harness, sid string, epoch int64) {
		h.mustAck(revokeNow(sid, epoch))
		h.advanceUntil("the session leaves", 100*time.Millisecond, soon, func() bool { return len(h.releases(sid)) == 1 })
		if c := h.releases(sid)[0].Continuation; c.Needed {
			h.t.Fatalf("left with %+v", c)
		}
	},
	"the router is away": func(h *harness, sid string, epoch int64) {
		h.fenceOffline(sid)
		h.welcomeWith(h.lease(sid, epoch, contract.RunnerACP))
		h.advanceUntil("the release", 100*time.Millisecond, soon, func() bool { return len(h.releases(sid)) == 1 })
		if c := h.releases(sid)[0].Continuation; c.Needed {
			h.t.Fatalf("left with %+v", c)
		}
	},
	"the lease is another's": func(h *harness, sid string, epoch int64) {
		h.mustAck(&contract.LeaseLostMsg{SessionID: sid, Epoch: epoch, Reason: "expired"})
	},
}

// The message of a session that leaves in the wait was never its agent's: it stays in the router's queue, and the next
// holder runs it, once.
func TestTheSessionLeavesInTheWait(t *testing.T) {
	for how, leave := range ends {
		t.Run(how, func(t *testing.T) {
			p := newProject()
			h, a := waiting(t, p, patient)
			h.ready(sidA, 2)
			h.waits(p, 2, "prm_1", "fix the bug")
			leave(h, sidA, 2)
			h.waitGone(sidA)
			if n := len(a.texts()); n != 0 || !inQueue(t, "prm_1", h) || slices.Contains(chatOf(h, sidA), "end") {
				t.Fatalf("the agent got %d messages; in the queue: %v; chat %q", n, inQueue(t, "prm_1", h), chatOf(h, sidA))
			}
			close(p.free)
			h.ready(sidA, 3)
			h.again(sidA, 3, 2, "prm_1", "fix the bug")
			h.waitEvent(sidA, contract.EventTurnEnded, nil)
			wantList(t, "the agent got", a.texts(), "fix the bug")
		})
	}
}

// A new session has no file before its first message, and no agent could go on with it. So its agent gets the message when the
// session leaves, and a cancel once it is in the file: no agent goes on by itself with a message that is in the router's queue,
// where its owner can take it back. The next holder finds it in the file, waits for the project as with any message, and then
// goes on with it. Another leave there gives the agents nothing.
func TestANewSessionLeavesInTheWait(t *testing.T) {
	for how, leave := range ends {
		t.Run(how, func(t *testing.T) {
			p := newProject()
			h, a := waiting(t, p, patient, func(d *Deps) {
				d.Events = events.New(events.Config{Router: d.Router, Leases: d.Leases, Clock: d.Clock, Keys: &fakeKeys{keys: map[string]contract.EventKeyInfo{"turn:trn_x:start": {Seq: 5}}}})
			})
			h.mustAck(h.createMsg("req_new", "", "hold this"))
			h.waitCalls(p, 1)
			sid := h.registrations()[0].Session.SessionID
			h.advanceUntil("the line", 100*time.Millisecond, soon, func() bool { return len(chatOf(h, sid)) == 2 })
			leave(h, sid, 1)
			h.advanceUntil("the end of the agent", 100*time.Millisecond, soon, func() bool { return len(h.e.agentsOf(sid, nil)) == 0 })
			h.waitGone(sid)
			wantList(t, "the agent got", a.texts(), "hold this")
			if n := countOf(a.methods(), "session/cancel"); n != 1 || a.lastKey() != "sys:u2" || len(h.eventsOf(sid, contract.EventTurnEnded)) != 0 {
				t.Fatalf("%d cancels, the file ends with %s, chat %q", n, a.lastKey(), chatOf(h, sid))
			}

			for _, epoch := range []int64{2, 3} {
				h.ready(sid, epoch)
				h.again(sid, epoch, epoch-1, "prm_c1", "hold this")
				h.waitCalls(p, int(epoch))
				h.advanceUntil("the line", 100*time.Millisecond, soon, func() bool { return countOf(chatOf(h, sid), p.begin.Title) == int(epoch) })
				if d := lastOf[*contract.TurnStartedData](t, h, sid, contract.EventTurnStarted); d.PromptID != nil || d.Waits == nil || *d.Waits != "prm_c1" || len(a.texts()) != 1 {
					t.Fatalf("epoch %d: the reply is %+v, the agents got %q", epoch, d, a.texts())
				}
				if epoch == 2 {
					h.mustAck(&contract.LeaseLostMsg{SessionID: sid, Epoch: epoch, Reason: "expired"})
					h.waitGone(sid)
				}
			}
			close(p.free)
			h.waitEvent(sid, contract.EventTurnEnded, nil)
			wantList(t, "the agents got", a.texts(), "hold this", "Continue.")
			if d := lastOf[*contract.TurnStartedData](t, h, sid, contract.EventTurnStarted); d.PromptID == nil || *d.PromptID != "prm_c1" || promptText(d.Prompt) != "hold this" {
				t.Fatalf("the reply is %+v", d)
			}
		})
	}
}

// The next holder goes on with such a message where the file has it, also when its agent ends in that reply: no agent gets the
// words a second time.
func TestAMessageThatLeftInTheWaitIsNotSentAgain(t *testing.T) {
	w := newCutWorld()
	w.know("turn:trn_waited:start")
	w.say("u1", "deploy to staging")
	w.add("sys:u2", map[string]any{"sessionUpdate": "notice", "severity": "info", "title": interruptedTitle})
	w.know("msg:u1:0", "sys:u2")
	p := newProject()
	close(p.free)
	m := w.machine(t, func(d *Deps) { d.Ready = p.ready })
	m.hold = true
	m.ready(sidA, 3)
	m.again(sidA, 3, 2, "prm_1", "deploy to staging")
	for n := 1; n <= 2; n++ {
		m.advanceUntil("the agent", 250*time.Millisecond, soon, func() bool { return len(m.texts()) == n })
		m.sync(t)
		m.proc(n - 1).Exit(nil)
	}
	wantList(t, "the agents got", m.texts(), "Continue.", "Continue.")
}

// The agent of a new session ends in the wait, so there is no session to go on with. Its message stays with the router, which
// starts another session with it (files-api.md §10.7).
func TestTheAgentOfANewSessionEndsInTheWait(t *testing.T) {
	p := newProject()
	h, a := waiting(t, p)
	first, agents := h.script, 0
	h.script = func(proc *fakes.Process) {
		if agents++; agents == 1 {
			first(proc)
			return
		}
		serveScripted(proc, func(s *scripted, m rpcIn) {
			if m.Method == "session/resume" {
				s.fail(m.ID, contract.ACPResourceNotFound, "no such session")
				return
			}
			basic(nil)(s, m)
		})
	}
	h.mustAck(h.createMsg("req_new", "", "fix the bug"))
	h.waitCalls(p, 1)
	sid := h.registrations()[0].Session.SessionID
	h.proc(0).Exit(contract.NewError(contract.CodeAgentCrashed, "signal: killed"))
	close(p.free)
	h.advanceUntil("the release", 500*time.Millisecond, soon, func() bool { return len(h.releases(sid)) == 1 })
	d := lastOf[*contract.SessionErrorData](t, h, sid, contract.EventSessionError)
	if d.Error.Code != contract.CodeSessionNotFound || h.releases(sid)[0].Continuation.Needed || len(a.texts()) != 0 {
		t.Fatalf("%+v, released with %+v, the agents got %q", d, h.releases(sid)[0].Continuation, a.texts())
	}
	for _, ev := range h.eventsOf(sid, contract.EventTurnStarted) {
		if d := decode[*contract.TurnStartedData](t, ev); d.PromptID != nil {
			t.Fatal("the message is not in the router's queue any more")
		}
	}
}

func TestTheAgentEndsInTheWait(t *testing.T) {
	p := newProject()
	h, a := waiting(t, p)
	h.ready(sidA, 2)
	h.waits(p, 2, "prm_1", "fix the bug")
	s := h.e.session(sidA)
	h.proc(0).Exit(contract.NewError(contract.CodeAgentCrashed, "exit status 1"))
	h.until("the agent is gone", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.agent == nil })
	close(p.free)
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	wantList(t, "the agents got", a.texts(), "fix the bug")
	if d := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); d.StopReason != contract.TurnEndEndTurn || h.spawns() != 2 {
		t.Fatalf("ended with %+v, %d agents", d, h.spawns())
	}
}

// A message that ran in an earlier epoch goes on, without a wait and without being sent again.
func TestAMessageThatRanDoesNotWait(t *testing.T) {
	p := newProject()
	h, a := waiting(t, p)
	h.adapter.setTurn(sidA, contract.TurnMidTurn)
	h.ready(sidA, 5)
	h.again(sidA, 5, 3, "prm_1", "fix the bug")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	wantList(t, "the agent got", a.texts(), "Continue.")
	if n := len(p.calls()); n != 0 {
		t.Fatalf("the project was asked for %d times", n)
	}
}

// A message that waited runs, also when the reply before it was cut and never went on: that one is older than the reply that
// the router knows of.
func TestAMessageThatWaitedIsNoCutReply(t *testing.T) {
	for _, waited := range []bool{true, false} {
		p := newProject()
		close(p.free)
		keys := &fakeKeys{keys: map[string]contract.EventKeyInfo{"turn:trn_0:start": {Seq: 3}, "msg:u0:0": {Seq: 4}}}
		if waited {
			keys.keys["turn:trn_1:start"] = contract.EventKeyInfo{Seq: 7}
		}
		h, a := waiting(t, p, func(d *Deps) {
			d.Events = events.New(events.Config{Router: d.Router, Leases: d.Leases, Clock: d.Clock, Keys: keys})
		})
		h.adapter.setTurn(sidA, contract.TurnMidTurn)
		h.ready(sidA, 5)
		h.again(sidA, 5, 3, "prm_1", "fix the bug")
		h.waitEvent(sidA, contract.EventTurnEnded, nil)
		if want := map[bool]string{true: "fix the bug", false: "Continue."}[waited]; a.times(want) != 1 || len(a.texts()) != 1 {
			t.Fatalf("waited %v: the agent got %q", waited, a.texts())
		}
	}
}

// The owner's Stop reaches a cut reply that waits here: it does not go on. After the wait, while its agent starts, too.
func TestStopWhileACutReplyWaits(t *testing.T) {
	for _, starting := range []bool{false, true} {
		p := newProject()
		h, a := waiting(t, p)
		if starting {
			close(p.free)
		}
		h.grant(sidA, 3, cutReply)
		h.waitCalls(p, 1)
		if starting {
			h.until("the agent looks whether it goes on by itself", func() bool {
				s := h.e.session(sidA)
				s.mu.Lock()
				defer s.mu.Unlock()
				return s.detect != nil
			})
		}
		h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 3, Reason: "owner"})
		if starting {
			h.advanceUntil("the session rests", 500*time.Millisecond, soon, func() bool { return len(h.states(sidA)) > 0 })
			h.waitState(sidA, contract.HolderIdle)
		} else {
			h.advanceUntil("the session leaves", 100*time.Millisecond, soon, func() bool { return len(h.releases(sidA)) == 1 })
			if c := h.releases(sidA)[0].Continuation; c.Needed || h.spawns() != 0 {
				t.Fatalf("released with %+v, %d agents", c, h.spawns())
			}
			close(p.free)
		}
		if n := len(a.texts()) + len(h.eventsOf(sidA, contract.EventTurnStarted)); n != 0 {
			t.Fatalf("starting %v: the reply went on", starting)
		}
	}
}

// Nothing is made in a folder that nobody trusted. A cut reply goes on there without a wait and without a word about it, and
// the session goes back after it, so that the next message asks.
func TestAnUntrustedProjectIsLeftAlone(t *testing.T) {
	p := newProject()
	var starts []bool
	h, a := waiting(t, p, func(d *Deps) {
		d.SpawnOptions = func(_, _, cwd string, trusted bool) (contract.SpawnOptions, error) {
			starts = append(starts, trusted)
			return contract.SpawnOptions{Cwd: cwd}, nil
		}
	})
	trusting(h, listing(trustItem(contract.TrustSetup, "npm", "setup")))
	h.grant(sidA, 3, cutReply)
	h.advanceUntil("the session goes back", 500*time.Millisecond, soon, func() bool { return len(h.releases(sidA)) == 1 })
	wantList(t, "the agent got", a.texts(), "Continue.")
	if n, c := len(p.calls()), h.releases(sidA)[0].Continuation; n != 0 || c.Needed || !slices.Equal(starts, []bool{false}) {
		t.Fatalf("the project was asked for %d times, released with %+v; agents that started in a trusted folder: %v", n, c, starts)
	}
	for _, ev := range h.events(sidA) {
		if strings.HasPrefix(ev.EventKey, "notice:") {
			t.Fatalf("said %s", ev.EventKey)
		}
	}
}

// The yes that came with a new session counts for its first message too.
func TestANewSessionWaitsUnderItsOwnYes(t *testing.T) {
	setup := trustItem(contract.TrustSetup, "npm", "setup")
	p := newProject()
	close(p.free)
	h, a := waiting(t, p)
	trusting(h, listing(setup))
	h.mustAck(h.createWith("req_ready", grantOf(setup)))
	h.created()
	if n := len(p.calls()); n != 1 || len(a.texts()) != 1 {
		t.Fatalf("the project was asked for %d times, the agent got %q", n, a.texts())
	}
}

// A cut reply waits before its agent starts, and leaves with what it was granted when the session is moved meanwhile.
func TestACutReplyWaitsBeforeItsAgentStarts(t *testing.T) {
	for _, when := range []string{"", "now", "turn_end"} {
		p := newProject()
		h, a := waiting(t, p)
		id := "trn_cut"
		cont := contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn, TurnID: &id, PendingPaths: []string{"proj/cart.ts"}}
		h.grant(sidA, 3, withContinuation(cont))
		h.waitCalls(p, 1)
		if old := p.calls()[0].Old; !slices.Equal(old, cont.PendingPaths) {
			t.Fatalf("the project part does not hear of the files that did not come: %q", old)
		}
		if when != "" {
			m := revokeNow(sidA, 3)
			m.When = when
			h.mustAck(m)
			h.advanceUntil("the session leaves", 100*time.Millisecond, soon, func() bool { return len(h.releases(sidA)) == 1 })
			if c := h.releases(sidA)[0].Continuation; !c.Needed || c.TurnID == nil || *c.TurnID != id || h.spawns() != 0 {
				t.Fatalf("%s: released with %+v, %d agents", when, c, h.spawns())
			}
			close(p.free)
			continue
		}
		h.advanceUntil("the line", 100*time.Millisecond, soon, func() bool { return len(chatOf(h, sidA)) == 1 })
		if h.spawns() != 0 {
			t.Fatal("the agent started in the wait")
		}
		close(p.free)
		h.advanceUntil("the reply goes on", 500*time.Millisecond, soon, func() bool { return len(a.texts()) == 1 })
		wantList(t, "before the agent's first word", a.seen[0], "Getting shop ready", "shop is ready", "words")
		if len(p.calls()) != 1 || !slices.ContainsFunc(h.events(sidA), func(ev contract.CanonicalEventInput) bool { return ev.EventKey == "notice:ready:e3:begin" }) {
			t.Fatalf("asked %d times; sent: %s", len(p.calls()), h.summary())
		}
	}
}

// Whatever comes in whatever order, the message reaches the agents exactly once, after the owner's words and the lines. Only
// one whose reply he stopped may reach none.
func TestNoOrderLosesOrDoublesTheMessage(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	failed := 0
	for i := range 200 {
		if !t.Run(strconv.Itoa(i), func(t *testing.T) { anyOrder(t, rand.New(rand.NewPCG(seed, uint64(i)))) }) {
			t.Logf("the seed is %d", seed)
			if failed++; failed == 3 { // each can wait for half a minute
				t.FailNow()
			}
		}
	}
}

func anyOrder(t *testing.T, rnd *rand.Rand) {
	const text = "fix the bug"
	p := newProject()
	free := sync.OnceFunc(func() { close(p.free) })
	h, a := waiting(t, p)
	runners, agents := []*harness{h}, []*told{a} // the runners that this machine had, the last one runs
	epoch, regranted, prompted := int64(2), 0, false
	var ack *wsclient.Deferred
	var delivered *int64 // the epoch in which a runner took the message last
	send := func() {
		res, err := h.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: epoch, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
			Content: []contract.PromptContentBlock{contract.TextBlock(text)}, State: "delivering", DeliveredEpoch: delivered}})
		if prompted = err == nil; !prompted && !contract.IsCode(err, contract.CodeInvalidState) { // that one: back into the queue
			t.Fatal(err)
		}
		ack, _ = res.(*wsclient.Deferred)
	}
	// ends are how the replies of all runners ended, starts the ids of those that the router knows of.
	starts := func() (out []string) {
		for _, r := range runners {
			for _, ev := range r.eventsOf(sidA, contract.EventTurnStarted) {
				if id := decode[*contract.TurnStartedData](t, ev).TurnID; !slices.Contains(out, id) {
					out = append(out, id)
				}
			}
		}
		return out
	}
	ends := func() (out []contract.TurnEndReason) {
		for _, r := range runners {
			for _, ev := range r.eventsOf(sidA, contract.EventTurnEnded) {
				out = append(out, decode[*contract.TurnEndedData](t, ev).StopReason)
			}
		}
		return out
	}
	// first is the reply that began with the message, "" while that one is in the router's queue.
	first := func() string {
		for _, r := range runners {
			for _, ev := range r.eventsOf(sidA, contract.EventTurnStarted) {
				if d := decode[*contract.TurnStartedData](t, ev); d.PromptID != nil && *d.PromptID == "prm_1" {
					return d.TurnID
				}
			}
		}
		return ""
	}
	// open: the router shows a reply that did not end; it ends one itself with its lease (cutHere). stopped: the owner stopped
	// that one. gone: he stopped the message with it, or with the cut reply that waited for this lease and has not begun
	// again (waits, begun).
	stopped, gone, cutHere, waits, begun := false, false, 0, false, 0
	open := func() bool { return len(starts()) > len(ends())+cutHere }
	// The router's part: the next lease goes on with cont, which has the message of its reply. A message that no turn.started
	// names as its own is still in the queue. It gives one on, too, when a release for a move came before the end of its reply and
	// says that nothing is left (onRelease).
	next := func(cont *contract.Continuation) {
		id, runs := first(), open()
		if runs {
			cutHere++
			gone = gone || stopped
		}
		if gone {
			cont = nil
		}
		needed := cont != nil && (cont.Needed || id != "" && runs && cont.Reason != contract.ContinuationNone)
		stopped, waits, begun = false, needed, len(starts())
		if id != "" && needed {
			c := *cont
			if !c.Needed {
				c.Needed, c.TurnState = true, contract.TurnMidTurn
			}
			c.TurnID, c.Prompt = &id, &contract.QueuedPrompt{PromptID: "prm_1", Content: []contract.PromptContentBlock{contract.TextBlock(text)}}
			cont = &c
		}
		if ack != nil {
			now, cancel := context.WithTimeout(context.Background(), time.Millisecond)
			if _, err := ack.Wait(now); err == nil {
				before := epoch
				delivered = &before
			}
			cancel()
			ack = nil
		}
		prompted = gone || first() != ""
		epoch++
		h.grant(sidA, epoch, func(m *contract.LeaseGrantedMsg) { m.Continuation = cont })
	}
	h.ready(sidA, epoch)
	send()
	log := []string{}
	ops := []string{"stop", "move", "crash", "ready", "runner"}
	rnd.Shuffle(len(ops), func(i, j int) { ops[i], ops[j] = ops[j], ops[i] })
	for _, op := range ops[:1+rnd.IntN(len(ops))] {
		for range rnd.IntN(8) {
			h.clk.Advance(200 * time.Millisecond)
			time.Sleep(time.Duration(rnd.IntN(300)) * time.Microsecond)
		}
		log = append(log, op)
		switch op {
		case "stop":
			stopped = stopped || open()
			gone = gone || waits && len(starts()) == begun
			_, _ = h.deliver(&contract.SessionCancelMsg{SessionID: sidA, Epoch: epoch, Reason: "owner"})
		case "move":
			_, _ = h.deliver(revokeNow(sidA, epoch))
		case "crash":
			if n := h.spawns(); n > 0 { // a cut reply waits before its agent starts
				h.proc(n - 1).Exit(contract.NewError(contract.CodeAgentCrashed, "exit status 1"))
			}
		case "ready":
			free()
		case "runner":
			h.stop()
			h.until("the session ends", func() bool { return !h.running(sidA) })
			// As the router does it when a lease runs out (expire): a reply that runs names its turn, one between two turns after a
			// crash or a cut names none, and one that ended or waited needs nothing.
			me, on, off := devID, starts(), ends()
			cont := &contract.Continuation{Needed: true, Reason: contract.ContinuationAgentRestarted, TurnState: contract.TurnMidTurn, FromDeviceID: &me}
			if rel := h.releases(sidA); len(rel) > 0 {
				cont = &rel[len(rel)-1].Continuation
			} else if inQueue(t, "prm_1", runners...) {
				cont = nil
			} else if open() {
				cont.TurnID = &on[len(on)-1]
			} else if len(off) > 0 && off[len(off)-1] != contract.TurnEndError && off[len(off)-1] != contract.TurnEndHandoff {
				cont = nil
			}
			state, before := h.state, a
			h, a = waiting(t, p, func(d *Deps) { d.StateDir = state })
			before.mu.Lock()
			a.mu.Lock()
			a.file = before.file // it stays on the disk
			a.saveLocked(h, sidA)
			a.mu.Unlock()
			before.mu.Unlock()
			runners, agents = append(runners, h), append(agents, a)
			next(cont)
		}
	}
	free()
	times := func() (n int) {
		for _, a := range agents {
			n += a.times(text)
		}
		return n
	}
	// The owner stopped its reply before an agent had it.
	never := func() bool { return gone || first() != "" && slices.Contains(ends(), contract.TurnEndCancelled) }
	defer func() { // it was red once at GitHub (December 26, 2026: ready, crash, move, stop, runner) and in none of 6,400 tries here
		if t.Failed() {
			t.Logf("what the router's part of this test thinks: replies %q, ended %q, with the message %q, open %v, stopped %v, gone %v, ended here %d, waits %v from %d on, given %v, epoch %d, %d leases given on",
				starts(), ends(), first(), open(), stopped, gone, cutHere, waits, begun, prompted, epoch, regranted)
			for i, r := range runners {
				for _, rel := range r.releases(sidA) {
					t.Logf("runner %d gave the lease of epoch %d back: %+v", i, rel.Epoch, rel.Continuation)
				}
			}
		}
	}()
	h.advanceUntil("the message, after "+strings.Join(log, ", "), 200*time.Millisecond, 2*soon, func() bool {
		if rel := h.releases(sidA); len(rel) > regranted && h.e.session(sidA) == nil {
			regranted = len(rel)
			next(&rel[len(rel)-1].Continuation)
		}
		if s := h.states(sidA); !prompted && len(s) > 0 && s[len(s)-1].State == contract.HolderIdle && s[len(s)-1].Epoch == epoch {
			send()
		}
		return times() > 0 || never()
	})
	h.advance(8*time.Second, 200*time.Millisecond) // whatever goes on after it does not send it again
	if n := times(); n != 1 && !(n == 0 && never()) {
		t.Fatalf("%v: the message came %d times; sent: %s", log, n, h.summary())
	}
	for _, a := range agents {
		a.mu.Lock()
		if at := slices.Index(a.got, text); at >= 0 && len(agents) == 1 {
			if seen := a.seen[at]; seen[0] != "words" {
				t.Errorf("%v: the agent got the message after %q", log, seen)
			}
		}
		a.mu.Unlock()
	}
}
