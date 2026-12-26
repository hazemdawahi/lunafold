package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/leases"
)

// hub is a router that gives the terminal its lease, a new one with the next epoch once the one before is over, or gives it to
// nobody (refuse).
type hub struct {
	*fakes.Router
	clk    *fakes.Clock
	mu     sync.Mutex
	epoch  int64
	refuse error
	sentAt time.Time // when the last renew that it took was sent
}

func (r *hub) lease() contract.Lease {
	return contract.Lease{SessionID: testSID, HolderDeviceID: "dev_l", Epoch: r.epoch, Kind: contract.RunnerTUI, Status: contract.LeaseActive,
		ExpiresAt: r.sentAt.Add(contract.LeaseTtlMs * time.Millisecond).UnixMilli()}
}

func (r *hub) Call(ctx context.Context, msg contract.Message) (json.RawMessage, error) {
	if _, err := r.Router.Call(ctx, msg); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch m := msg.(type) {
	case *contract.LeaseRequestMsg:
		if r.refuse != nil {
			return nil, r.refuse
		}
		if r.lease().ExpiresAt <= r.clk.Now().UnixMilli() {
			r.epoch++
		}
		r.sentAt = r.clk.Now()
		return contract.Marshal(contract.LeaseRequestResult{Lease: r.lease()})
	case *contract.LeaseReleaseMsg:
		if m.Epoch == r.epoch {
			r.sentAt = time.Time{}
		}
	case *contract.LeaseRenewMsg:
		var out contract.LeaseRenewResult
		for _, l := range m.Leases {
			r.sentAt = r.clk.Now()
			end := r.lease().ExpiresAt
			out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: l.SessionID, Epoch: l.Epoch, OK: l.Epoch == r.epoch, ExpiresAt: &end})
		}
		return contract.Marshal(out)
	}
	return nil, nil
}

// cutRig is a plain terminal in the middle of a reply, with the lease manager, the event sink, the engine and the hook
// handler wired as in the daemon, on a clock that the test moves. Only the router and Claude are played.
type cutRig struct {
	*hookRig
	hub    *hub
	lm     *leases.Manager
	eng    *engine.Engine
	goesOn bool // the connection is back, and the clock goes on while the test waits: what came too early is tried again
}

func newCutRig(t *testing.T) *cutRig {
	t.Helper()
	r := &cutRig{hookRig: newHookRig(t)}
	_ = r.h.Close()
	start := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	clk := fakes.NewClock(start)
	r.hub = &hub{Router: fakes.NewRouter(), clk: clk}
	r.lm = leases.New(leases.Config{Router: r.hub, Clock: clk, Mono: func() time.Duration { return clk.Now().Sub(start) }})
	sink := events.New(events.Config{Router: r.hub, Leases: r.lm, Clock: clk})
	r.eng = engine.New(engine.Deps{Role: contract.DeviceLaptop, Version: "0.1.0", DeviceID: func() string { return "dev_l" }, Router: r.hub, Leases: r.lm,
		Events: sink, Clock: clk, StateDir: t.TempDir(), TerminalTurn: func(sid string) (string, bool) { return r.h.Turn(sid) }})
	h, err := NewHookHandler(HookDeps{Adapter: r.e.a, Leases: r.eng, Oracle: r.lm, Events: sink, Permissions: r.eng, Router: r.hub,
		Profile: func() contract.PathProfile {
			return contract.PathProfile{Home: r.e.home, Spaces: map[string]string{"spc_a": r.e.space}}
		},
		DeviceName: func(id string) string { return map[string]string{"dev_x": "work-mac"}[id] }, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	h.quiet, h.pollEvery, h.closeMax = 5*time.Millisecond, 5*time.Millisecond, 50*time.Millisecond
	r.h = h
	t.Cleanup(func() { _ = h.Close() })
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { r.lm.Run(ctx) })
	t.Cleanup(func() { stop(); wg.Wait() })
	r.call(t, "SessionStart", map[string]any{"source": "startup"})
	r.call(t, "UserPromptSubmit", map[string]any{"prompt": "go", "source": "user"})
	r.waitTold(t, "running")
	return r
}

func (r *cutRig) cut() {
	r.goesOn = false
	r.hub.SetState(contract.ConnDisconnected)
	r.eng.OnDisconnect()
}

// pass moves the clock in steps, with a moment after each for what it wakes.
func (r *cutRig) pass(d time.Duration) {
	for ; d > 0; d -= time.Second {
		r.hub.clk.Advance(time.Second)
		time.Sleep(2 * time.Millisecond)
	}
}

// back is the welcome after a cut, which names the lease while the router still has it, and a moment later the ready
// connection, as the node tells it. What the welcome wakes finds no connection yet.
func (r *cutRig) back(t *testing.T) {
	t.Helper()
	r.hub.mu.Lock()
	w := contract.DeviceWelcomeMsg{ServerTime: r.hub.clk.Now().UnixMilli()}
	if l := r.hub.lease(); l.ExpiresAt > w.ServerTime {
		w.Leases = []contract.Lease{l}
	}
	r.hub.mu.Unlock()
	r.eng.OnWelcome(context.Background(), w)
	time.Sleep(5 * time.Millisecond)
	r.hub.SetState(contract.ConnReady)
	r.eng.OnReady()
	r.h.Ready()
	r.goesOn = true
}

// told is what the router heard of the session, in order: its states, and its questions with their ends.
func (r *cutRig) told() []string {
	var out []string
	for _, m := range r.hub.Sent() {
		switch m := m.(type) {
		case *contract.SessionStateMsg:
			s := string(m.State)
			if m.TerminalAsk != "" {
				s += "/" + string(m.TerminalAsk)
			}
			out = append(out, s)
		case *contract.SessionEventsMsg:
			for _, e := range m.Events {
				if e.Type == contract.EventPermissionRequested || e.Type == contract.EventPermissionResolved {
					out = append(out, string(e.Type))
				}
			}
		}
	}
	return out
}

// until waits for what the router has to hear, or the computer to have.
func (r *cutRig) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: never; the router heard %v", what, r.told())
		}
		if r.goesOn {
			r.hub.clk.Advance(10 * time.Millisecond)
		}
	}
}

func count(list []string, what string) (n int) {
	for _, s := range list {
		if s == what {
			n++
		}
	}
	return n
}

// waitTold waits until the router heard what.
func (r *cutRig) waitTold(t *testing.T, what string) {
	t.Helper()
	r.until(t, what, func() bool { return count(r.told(), what) > 0 })
}

// ask is the PermissionRequest hook of one command, which ends with ctx.
func (r *cutRig) ask(t *testing.T, ctx context.Context, id, command string) chan string {
	t.Helper()
	in := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command}}
	r.call(t, "PreToolUse", map[string]any{"tool_name": "Bash", "tool_input": in["tool_input"], "tool_use_id": id})
	out := make(chan string, 1)
	go func() { out <- stdout(r.callFrom(t, ctx, "PermissionRequest", in)) }()
	return out
}

// card is the id of the last question that the router has.
func (r *cutRig) card(t *testing.T) string {
	t.Helper()
	r.waitTold(t, "permission.requested")
	id := ""
	for _, m := range r.hub.Sent() {
		if m, ok := m.(*contract.SessionEventsMsg); ok {
			for _, e := range m.Events {
				var d contract.PermissionRequestedData
				if e.Type == contract.EventPermissionRequested && json.Unmarshal(e.Data, &d) == nil {
					id = d.RequestID
				}
			}
		}
	}
	return id
}

// allow is the phone's Allow, as the router passes it on.
func (r *cutRig) allow(id string) error {
	_, err := r.hub.Deliver(context.Background(), &contract.SessionPermissionResponseMsg{SessionID: testSID, Epoch: 1, RequestID: id,
		Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"allow-once"}`)})
	return err
}

func reply(t *testing.T, hook chan string) string {
	t.Helper()
	select {
	case out := <-hook:
		return out
	case <-time.After(10 * time.Second):
		t.Fatal("the hook still waits")
		return ""
	}
}

// The connection is cut while a plain terminal's question is on the phone (modes.md §5.5, D-685). Until the self-fence,
// which comes leaseTtlMs - selfFenceMarginMs after the last renew, it is one card, and one Allow runs the command once.
// After it the hook gives no decision, and the terminal asks: the late Allow is refused, never lost in silence, and once
// the connection is back the phone hears that the terminal waits, with no further word of Claude Code.
func TestHookPermissionOverACut(t *testing.T) {
	for _, away := range []time.Duration{3, 44, 46, 61} {
		t.Run(fmt.Sprintf("%d s", away), func(t *testing.T) {
			r := newCutRig(t)
			hook := r.ask(t, t.Context(), "toolu_1", "make deploy")
			id := r.card(t)
			r.waitTold(t, "awaiting_permission")
			r.cut()
			if away <= 44 {
				r.pass(away * time.Second)
				stillAsks(t, "only", hook)
				r.back(t)
				for range 2 { // the router sends it again when its ack was lost
					if err := r.allow(id); err != nil {
						t.Fatal(err)
					}
				}
				if out := reply(t, hook); out != allowedInLunafold {
					t.Fatalf("reply %q", out)
				}
				r.until(t, "it runs again", func() bool { return count(r.told(), "running") > 1 })
				if got := r.told(); count(got, "permission.requested") != 1 || count(got, "permission.resolved") != 0 || got[len(got)-1] != "running" {
					t.Fatalf("the router heard %v", got)
				}
				return
			}
			r.pass(44 * time.Second)
			stillAsks(t, "only", hook)
			r.pass((away - 44) * time.Second)
			if out := reply(t, hook); out != "" {
				t.Fatalf("a decision that nobody took: %q", out)
			}
			r.back(t)
			if err := r.allow(id); !contract.IsCode(err, contract.CodeUnknownRequest) {
				t.Fatalf("the late Allow: %v", err)
			}
			r.waitTold(t, "awaiting_permission/permission")
			if e, held := r.lm.Held(testSID); !held || e != 2 {
				t.Fatalf("held %v at epoch %d", held, e)
			}
			r.transcriptGets(t, toolResult(t, "u2", "toolu_1", "ok", 5))
			r.until(t, "it runs again", func() bool { got := r.told(); return got[len(got)-1] == "running" })
		})
	}
}

// What a cut meets. The router hears of a question that was asked meanwhile once the connection is back, and nothing of
// one that was over by then; and an answer that this computer took counts, whatever the connection does next.
func TestHookPermissionMeetsACut(t *testing.T) {
	t.Run("asked meanwhile", func(t *testing.T) {
		r := newCutRig(t)
		r.cut()
		hook := r.ask(t, t.Context(), "toolu_1", "make deploy")
		r.pass(20 * time.Second)
		stillAsks(t, "only", hook)
		if n := count(r.told(), "permission.requested"); n != 0 {
			t.Fatalf("%d questions without a connection", n)
		}
		r.back(t)
		if err := r.allow(r.card(t)); err != nil {
			t.Fatal(err)
		}
		if out := reply(t, hook); out != allowedInLunafold {
			t.Fatalf("reply %q", out)
		}
	})
	t.Run("asked and answered meanwhile", func(t *testing.T) {
		r := newCutRig(t)
		r.cut()
		hook := r.ask(t, t.Context(), "toolu_1", "make deploy")
		r.pass(5 * time.Second)
		r.transcriptGets(t, toolResult(t, "u2", "toolu_1", "ok", 5))
		if out := reply(t, hook); out != "" {
			t.Fatalf("reply %q", out)
		}
		r.back(t)
		r.until(t, "it runs again", func() bool { return count(r.told(), "running") > 1 })
		if got := r.told(); count(got, "permission.requested")+count(got, "permission.resolved") != 0 {
			t.Fatalf("the router heard %v", got)
		}
	})
	t.Run("Esc meanwhile", func(t *testing.T) {
		r := newCutRig(t)
		ctx, kill := context.WithCancel(t.Context())
		defer kill()
		hook := r.ask(t, ctx, "toolu_1", "make deploy")
		id := r.card(t)
		r.waitTold(t, "awaiting_permission")
		r.cut()
		r.pass(5 * time.Second)
		start := time.Now()
		kill()
		r.call(t, "Interrupt", map[string]any{"source": "user"})
		if took := time.Since(start); took > 2*time.Second {
			t.Fatalf("the terminal waited %v for the connection", took)
		}
		if out := reply(t, hook); out != "" {
			t.Fatalf("reply %q", out)
		}
		r.back(t)
		r.waitTold(t, "idle")
		r.waitTold(t, "permission.resolved")
		if got := r.told(); count(got, "permission.resolved") != 1 || count(got, "running") != 1 {
			t.Fatalf("the router heard %v", got)
		}
		if err := r.allow(id); !contract.IsCode(err, contract.CodeAlreadyResolved) { // the router takes it back
			t.Fatalf("the late Allow: %v", err)
		}
	})
	t.Run("yes in the terminal meanwhile", func(t *testing.T) {
		r := newCutRig(t)
		hook := r.ask(t, t.Context(), "toolu_1", "make deploy")
		id := r.card(t)
		r.cut()
		r.pass(5 * time.Second)
		r.transcriptGets(t, toolResult(t, "u2", "toolu_1", "ok", 5))
		if out := reply(t, hook); out != "" {
			t.Fatalf("reply %q", out)
		}
		r.back(t)
		for range 2 { // his No on the phone, and once more: the command ran, so neither counts
			if err := r.allow(id); !contract.IsCode(err, contract.CodeAlreadyResolved) {
				t.Fatalf("the phone's late answer: %v", err)
			}
		}
		r.waitTold(t, "permission.resolved")
	})
	t.Run("asked past the self-fence", func(t *testing.T) {
		r := newCutRig(t)
		r.cut()
		r.pass(50 * time.Second)
		if out := reply(t, r.ask(t, t.Context(), "toolu_1", "make deploy")); out != "" {
			t.Fatalf("reply %q", out)
		}
		r.pass(5 * time.Minute)
		if got := r.told(); count(got, "awaiting_permission/permission") != 0 {
			t.Fatalf("without a connection the router heard %v", got)
		}
		r.back(t)
		r.waitTold(t, "awaiting_permission/permission")
		r.transcriptGets(t, toolResult(t, "u2", "toolu_1", "ok", 5))
		r.until(t, "it runs again", func() bool { got := r.told(); return got[len(got)-1] == "running" })
	})
	t.Run("answered before the connection is back", func(t *testing.T) {
		r := newCutRig(t)
		hook := r.ask(t, t.Context(), "toolu_1", "make deploy")
		r.card(t)
		r.cut()
		r.pass(70 * time.Second)
		if out := reply(t, hook); out != "" {
			t.Fatalf("reply %q", out)
		}
		r.transcriptGets(t, toolResult(t, "u2", "toolu_1", "ok", 5))
		r.until(t, "the answer", func() bool {
			r.h.mu.Lock()
			defer r.h.mu.Unlock()
			return len(r.h.sessions[testSID].asks) == 0
		})
		r.back(t)
		time.Sleep(100 * time.Millisecond)
		if _, held := r.lm.Lease(testSID); held || count(r.told(), "awaiting_permission/permission") != 0 {
			t.Fatalf("nothing waits any more; the router heard %v", r.told())
		}
	})
	t.Run("a computer that stood still", func(t *testing.T) {
		r := newCutRig(t)
		hook := r.ask(t, t.Context(), "toolu_1", "make deploy")
		id := r.card(t)
		r.hub.SetState(contract.ConnDisconnected) // no renew gets through, and nobody here noticed
		r.hub.clk.Advance(50 * time.Second)
		if err := r.allow(id); !contract.IsCode(err, contract.CodeUnknownRequest) {
			t.Fatalf("an Allow after the lease ran out: %v", err)
		}
		if out := reply(t, hook); out != "" {
			t.Fatalf("reply %q", out)
		}
	})
	t.Run("the answer and the cut at once", func(t *testing.T) {
		r := newCutRig(t)
		hook := r.ask(t, t.Context(), "toolu_1", "make deploy")
		id := r.card(t)
		var wg sync.WaitGroup
		wg.Go(r.cut)
		if err := r.allow(id); err != nil {
			t.Error(err)
		}
		wg.Wait()
		if out := reply(t, hook); out != allowedInLunafold {
			t.Fatalf("reply %q", out)
		}
		r.back(t)
		r.until(t, "it runs again", func() bool { return count(r.told(), "running") > 1 })
	})
	t.Run("another computer took it", func(t *testing.T) {
		r := newCutRig(t)
		hook := r.ask(t, t.Context(), "toolu_1", "make deploy")
		r.card(t)
		r.hub.mu.Lock()
		r.hub.epoch, r.hub.refuse = 2, contract.NewError(contract.CodeLeaseHeld, "held").WithDetails(map[string]any{"holderDeviceId": "dev_x", "holderKind": "laptop"})
		r.hub.mu.Unlock()
		if _, err := r.hub.Deliver(t.Context(), &contract.LeaseLostMsg{SessionID: testSID, Epoch: 1, Reason: "expired"}); err != nil {
			t.Fatal(err)
		}
		if out, want := reply(t, hook), refusedJSON(GuardElsewhere("work-mac", testSID)); out != want {
			t.Fatalf("reply %q, want %q", out, want)
		}
	})
	t.Run("the computer goes to sleep", func(t *testing.T) {
		r := newCutRig(t)
		hook := r.ask(t, t.Context(), "toolu_1", "make deploy")
		r.card(t)
		asked := func() int {
			return len(slices.DeleteFunc(r.hub.Sent(), func(m contract.Message) bool { return m.MsgType() != contract.TypeLeaseRequest }))
		}
		before := asked()
		r.eng.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second)
		if out := reply(t, hook); out != "" {
			t.Fatalf("reply %q", out)
		}
		if _, held := r.lm.Lease(testSID); held || asked() != before {
			t.Fatal("the hook took the lease back while the computer falls asleep")
		}
		r.cut()
		r.pass(10 * time.Minute)
		r.eng.Wake(true)
		r.back(t)
		r.waitTold(t, "awaiting_permission/permission")
	})
	t.Run("two questions", func(t *testing.T) {
		r := newCutRig(t)
		first := r.ask(t, t.Context(), "toolu_A", "make deploy")
		a := r.card(t)
		r.cut()
		second := r.ask(t, t.Context(), "toolu_B", "make migrate")
		r.pass(20 * time.Second)
		r.back(t)
		r.until(t, "the second question", func() bool { return r.card(t) != a })
		b := r.card(t)
		if err := r.allow(b); err != nil {
			t.Fatal(err)
		}
		if out := reply(t, second); out != allowedInLunafold {
			t.Fatalf("reply %q", out)
		}
		stillAsks(t, "first", first)
		if n := count(r.told(), "running"); n != 1 {
			t.Fatalf("it runs while a question is open: %v", r.told())
		}
		if err := r.allow(a); err != nil {
			t.Fatal(err)
		}
		if out := reply(t, first); out != allowedInLunafold {
			t.Fatalf("reply %q", out)
		}
	})
}

// A Stop names the reply that he saw (D-684). In a terminal the next one can run by then: its Esc would end that one.
func TestAStopMeetsTheNextReply(t *testing.T) {
	r := newCutRig(t)
	w := r.eng.Wrappers()
	reg, err := w.Register(t.Context(), contract.WrapperHello{PID: int64(os.Getpid()), Cwd: r.e.space, Argv: []string{"claude"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Report(reg.WrapperID, contract.WrapperStateReport{ChildPID: 200, State: "started"}); err != nil || !w.MatchChild(200, testSID) {
		t.Fatalf("the terminal did not open: %v", err)
	}
	// turn is the reply that the router heard of last.
	turn := func() (id string) {
		for _, m := range r.hub.Sent() {
			if m, ok := m.(*contract.SessionEventsMsg); ok {
				for _, e := range m.Events {
					var d contract.TurnStartedData
					if e.Type == contract.EventTurnStarted && json.Unmarshal(e.Data, &d) == nil {
						id = d.TurnID
					}
				}
			}
		}
		return id
	}
	// stop is his Stop of a reply, and whether Esc reached the terminal.
	stop := func(id string) bool {
		t.Helper()
		if _, err := r.hub.Deliver(t.Context(), &contract.SessionCancelMsg{SessionID: testSID, Epoch: 1, Reason: "owner", TurnID: id}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		for {
			ev, err := w.Next(ctx, reg.WrapperID)
			if err != nil {
				return false
			}
			if ev.Name == contract.WrapperEventInterrupt {
				return true
			}
		}
	}
	prompt := map[string]any{"prompt": "next", "source": "user"}
	first := turn()
	r.call(t, "Stop", nil)
	if stop(first) {
		t.Fatal("Esc in a terminal that rests")
	}
	r.call(t, "UserPromptSubmit", prompt)
	if stop(first) {
		t.Fatal("Esc in the next reply")
	}
	r.until(t, "the next reply", func() bool { return turn() != first })
	second := turn()
	if !stop(second) {
		t.Fatal("no Esc in the reply that he stopped")
	}
	r.call(t, "Interrupt", map[string]any{"source": "user"})
	if stop(second) {
		t.Fatal("a second Esc for one Stop")
	}
	// The connection is away while the next one begins: it has its name all the same.
	r.cut()
	r.call(t, "UserPromptSubmit", prompt)
	r.pass(2 * time.Second)
	r.back(t)
	if stop(second) {
		t.Fatal("Esc in a reply that began without a connection")
	}
	r.until(t, "the third reply", func() bool { return turn() != second })
	if !stop(turn()) || !stop("") {
		t.Fatal("no Esc in the reply that he stopped")
	}
}
