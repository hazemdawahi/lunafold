package engine

import (
	"bytes"
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// tuiLeases answers lease.request with an active lease of the requested kind at epoch.
func (h *harness) tuiLeases(epoch int64) {
	h.on(contract.TypeLeaseRequest, func(m contract.Message) (any, error) {
		req := m.(*contract.LeaseRequestMsg)
		l := h.lease(req.SessionID, epoch, req.Kind)
		l.Status = contract.LeaseActive
		return contract.LeaseRequestResult{Lease: l}, nil
	})
}

func (h *harness) nextEvent(id string) WrapperEvent {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitMax)
	defer cancel()
	ev, err := h.e.Wrappers().Next(ctx, id)
	if err != nil {
		h.t.Fatalf("wrapper event: %v", err)
	}
	return ev
}

func (h *harness) wrapper(child int64, sid string) string {
	h.t.Helper()
	w := h.e.Wrappers()
	reg, err := w.Register(context.Background(), contract.WrapperHello{PID: int64(os.Getpid()), Cwd: h.root, Argv: []string{"claude"}})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := w.Report(reg.WrapperID, contract.WrapperStateReport{ChildPID: child, State: "started"}); err != nil {
		h.t.Fatal(err)
	}
	if !w.MatchChild(child, sid) {
		h.t.Fatal("wrapper child not matched")
	}
	if ev := h.nextEvent(reg.WrapperID); ev.Name != contract.WrapperEventSession || ev.Data.(contract.WrapperSessionEvent).SessionID != sid {
		h.t.Fatalf("first event %+v", ev)
	}
	return reg.WrapperID
}

// A terminal lease request on the holding device stops its ACP agent (handoff.md §10).
func TestRequestLeaseTUIStopsACPAgent(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(3)
	h.ready(sidA, 2)
	l, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt")
	if err != nil || l.Epoch != 3 || l.Kind != contract.RunnerTUI {
		t.Fatalf("RequestLease: %+v %v", l, err)
	}
	req := testrouterLast[*contract.LeaseRequestMsg](h)
	if req.Reason != "tui_prompt" || req.Kind != contract.RunnerTUI {
		t.Fatalf("lease.request %+v", req)
	}
	h.waitGone(sidA)
	select {
	case <-waitDone(h.proc(0)):
	case <-time.After(waitMax):
		t.Fatal("ACP agent still running")
	}
	if ep, ok := h.leases.Held(sidA); !ok || ep != 3 {
		t.Fatalf("held %d %v", ep, ok)
	}
	if _, err := h.prompt(sidA, 3, "prm_1", "hi"); !contract.IsCode(err, contract.CodeOpenInTerminal) {
		t.Fatalf("prompt to a terminal session: %v", err)
	}
	if !h.e.tuiBusy(sidA) {
		t.Fatal("tui_prompt did not mark the terminal turn")
	}
	if at := h.e.placeOf(sidA); at.spaceID != "" {
		if got := h.e.Working(); len(got) != 1 || got[0] != (contract.DataProject{SpaceID: at.spaceID, Root: at.cwd}) {
			t.Fatalf("something works in %v", got)
		}
	}
	h.adapter.setTurn(sidA, contract.TurnIdle)
	if got := h.e.Working(); len(got) != 0 {
		t.Fatalf("something works in %v after the reply", got)
	}
	if h.e.tuiBusy(sidA) {
		t.Fatal("idle transcript did not end the terminal turn")
	}
}

func TestRequestLeaseRefused(t *testing.T) {
	h := newHarness(t)
	h.on(contract.TypeLeaseRequest, func(contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeLeaseHeld, "held elsewhere")
	})
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_started"); !contract.IsCode(err, contract.CodeLeaseHeld) {
		t.Fatalf("err %v", err)
	}
	if _, ok := h.leases.Held(sidA); ok {
		t.Fatal("lease recorded after a refusal")
	}
}

// The terminal of a session that goes on with another agent hears which one, and it stays so without the router, until the
// session is this device's again (agents.md §4.4).
func TestTheTerminalHearsWhichAgentGoesOn(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.HolderOf = func(context.Context, string) (contract.DeviceKind, string) { return contract.DeviceMachine, "gpu-box" }
	})
	h.tuiLeases(3)
	wid := h.wrapper(200, sidA)
	ask := func() string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), waitMax)
		defer cancel()
		_, err := h.e.RequestLease(ctx, sidA, contract.RunnerTUI, "tui_prompt")
		return contract.HeldByAgent(err, "claude")
	}
	if got := ask(); got != "" {
		t.Fatalf("its own session: %s", got)
	}
	h.adapter.setTurn(sidA, contract.TurnIdle)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: "owner", When: "turn_end", Agent: "opencode"})
	if ev := h.nextEvent(wid); ev.Data != any(contract.WrapperLeaseLostEvent{SessionID: sidA, Reason: string(revokeContinuation("owner")), Agent: "opencode"}) {
		t.Fatalf("event %+v", ev)
	}
	h.on(contract.TypeLeaseRequest, func(contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeUnavailable, "router not connected")
	})
	const goesOn = "Lunafold: you picked OpenCode for this session. To write with Claude again, pick it in the app."
	if got := ask(); got != goesOn {
		t.Errorf("without the router: %q", got)
	}
	h.on(contract.TypeLeaseRequest, func(contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeLeaseHeld, "held").WithDetails(map[string]any{"agent": "claude", "sessionId": sidB})
	})
	if got := ask(); got != `Lunafold: this session goes on in another one. Exit, then run "lunafold claude --resume `+sidB+`" to continue here.` {
		t.Errorf("with the first agent again: %q", got)
	}
	h.tuiLeases(7)
	if got := ask(); got != "" || h.e.hasOther(sidA) != nil {
		t.Errorf("back here: %q, %v", got, h.e.hasOther(sidA))
	}
}

func testrouterLast[T contract.Message](h *harness) T {
	var zero T
	for _, m := range slices.Backward(h.r.Sent()) {
		if v, ok := m.(T); ok {
			return v
		}
	}
	h.t.Fatalf("no %T sent", zero)
	return zero
}

// PermissionRelay: a terminal prompt is relayed with source tui_hook; the first answer wins.
func TestAskAnsweredByViewer(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(4)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	type result struct {
		out contract.AcpRequestPermissionOutcome
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := h.e.Ask(context.Background(), sidA, 4, contract.AcpToolCallUpdate(`{"toolCallId":"t1","title":"rm -rf build"}`), []contract.AcpPermissionOption{
			contract.AcpPermissionOption(`{"optionId":"allow-once","name":"Allow","kind":"allow_once"}`)})
		done <- result{out, err}
	}()
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	req := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
	if req.Source != "tui_hook" {
		t.Fatalf("source %s", req.Source)
	}
	outcome := contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"allow-once"}`)
	if _, err := h.deliver(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 3, RequestID: req.RequestID, Outcome: outcome}); !contract.IsCode(err, contract.CodeUnknownRequest) {
		t.Fatalf("answer for another epoch: %v", err)
	}
	h.mustAck(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 4, RequestID: req.RequestID, Outcome: outcome})
	select {
	case r := <-done:
		if r.err != nil || string(r.out) != string(outcome) {
			t.Fatalf("Ask: %s %v", r.out, r.err)
		}
	case <-time.After(waitMax):
		t.Fatal("Ask did not return")
	}
	h.mustAck(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 4, RequestID: req.RequestID, Outcome: outcome})
}

func TestAskResolvedInTerminalAndLost(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(4)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	ask := func() chan error {
		ch := make(chan error, 1)
		go func() {
			_, err := h.e.Ask(context.Background(), sidA, 4, contract.AcpToolCallUpdate(`{"toolCallId":"t1"}`), nil)
			ch <- err
		}()
		return ch
	}
	first := ask()
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	if err := h.e.Resolve(sidA, "", "terminal"); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err == nil {
		t.Fatal("Ask returned an answer after the terminal decided")
	}
	res := lastOf[*contract.PermissionResolvedData](t, h, sidA, contract.EventPermissionResolved)
	if res.By != contract.ResolvedByTerminal {
		t.Fatalf("resolved %+v", res)
	}
	if err := h.e.Resolve(sidA, "", "terminal"); !contract.IsCode(err, contract.CodeUnknownRequest) {
		t.Fatalf("second Resolve: %v", err)
	}
	second := ask()
	h.waitFor("second request", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventPermissionRequested)) == 2 })
	h.mustAck(&contract.LeaseLostMsg{SessionID: sidA, Epoch: 4, Reason: "expired"})
	select {
	case err := <-second:
		if !contract.IsCode(err, contract.CodeNotLeaseHolder) {
			t.Fatalf("Ask after loss: %v", err)
		}
	case <-time.After(waitMax):
		t.Fatal("Ask kept waiting after the lease was lost")
	}
	if _, err := h.e.Ask(context.Background(), sidA, 4, nil, nil); !contract.IsCode(err, contract.CodeNotLeaseHolder) {
		t.Fatalf("Ask without lease: %v", err)
	}
}

// A hook that is gone takes no answer any more, so its request closes: claude ends its hooks when the owner says no or
// presses Esc in the terminal. Else the router would go on asking, and ring for a question that is over (push.md §1).
func TestAskClosesItsRequestWhenTheHookIsGone(t *testing.T) {
	for name, c := range map[string]struct {
		hook func() (context.Context, context.CancelFunc)
		by   contract.ResolvedBy
	}{
		"ended by its claude": {func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }, contract.ResolvedByTerminal},
		"waited long enough": {func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 200*time.Millisecond)
		}, contract.ResolvedByRunner},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.tuiLeases(4)
			if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
				t.Fatal(err)
			}
			ctx, end := c.hook()
			defer end()
			done := make(chan error, 1)
			go func() {
				_, err := h.e.Ask(ctx, sidA, 4, contract.AcpToolCallUpdate(`{"toolCallId":"t1"}`), nil)
				done <- err
			}()
			h.waitEvent(sidA, contract.EventPermissionRequested, nil)
			if c.by == contract.ResolvedByTerminal {
				end()
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("Ask returned an answer nobody gave")
				}
			case <-time.After(waitMax):
				t.Fatal("Ask kept waiting")
			}
			req := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
			res := lastOf[*contract.PermissionResolvedData](t, h, sidA, contract.EventPermissionResolved)
			if res.RequestID != req.RequestID || res.By != c.by || string(res.Outcome) != `{"outcome":"cancelled"}` {
				t.Fatalf("resolved %+v, want %s by %s", res, req.RequestID, c.by)
			}
			if err := h.e.Resolve(sidA, "t1", "terminal"); !contract.IsCode(err, contract.CodeUnknownRequest) {
				t.Fatalf("a second end: %v", err)
			}
			if n := len(h.eventsOf(sidA, contract.EventPermissionResolved)); n != 1 {
				t.Fatalf("%d permission.resolved", n)
			}
		})
	}
}

// ask starts a terminal's question about toolCallID under epoch 4, which ends with ctx.
func (h *harness) ask(ctx context.Context, toolCallID string) chan error {
	done := make(chan error, 1)
	go func() {
		_, err := h.e.Ask(ctx, sidA, 4, contract.AcpToolCallUpdate(`{"toolCallId":"`+toolCallID+`"}`), nil)
		done <- err
	}()
	return done
}

func (h *harness) waitAsk(done chan error) error {
	h.t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(waitMax):
		h.t.Fatal("Ask kept waiting")
		return nil
	}
}

func (h *harness) cut() {
	h.r.SetState(contract.ConnConnecting)
	h.e.OnDisconnect()
}

// confirm is a reconnect: the welcome lists the lease again.
func (h *harness) confirm(l contract.Lease) {
	l.Status = contract.LeaseActive
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{l}})
	h.r.SetState(contract.ConnReady)
}

// A relayed permission outlives a cut of the connection (modes.md §5.5, D-685; before that decision the cut ended it, and
// this test, TestAskDeniedWithoutAConnectionCloses, wanted its end). Its hook can end meanwhile: the router, which kept
// the question, hears so once it has confirmed the lease. It hears nothing of a question that was over before it went out.
func TestAskWaitsWithoutAConnection(t *testing.T) {
	for name, c := range map[string]struct {
		before bool // it was asked before the cut
		end    func(cancel context.CancelFunc)
		ctx    func() (context.Context, context.CancelFunc)
		by     contract.ResolvedBy
	}{
		"asked before, its hook ended": {before: true, by: contract.ResolvedByTerminal, end: func(cancel context.CancelFunc) { cancel() }},
		"asked before, its time ran out": {before: true, by: contract.ResolvedByRunner, ctx: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 3*time.Second)
		}},
		"asked without a connection, its hook ended": {end: func(cancel context.CancelFunc) { cancel() }},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.tuiLeases(4)
			l, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt")
			if err != nil {
				t.Fatal(err)
			}
			if c.ctx == nil {
				c.ctx = func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }
			}
			ctx, end := c.ctx()
			defer end()
			var done chan error
			if c.before {
				done = h.ask(ctx, "t1")
				h.waitEvent(sidA, contract.EventPermissionRequested, nil)
				h.cut()
			} else {
				h.cut()
				done = h.ask(ctx, "t1")
			}
			settle()
			if len(done) != 0 {
				t.Fatalf("the cut ended the question: %v", <-done)
			}
			if c.end != nil {
				c.end(end)
			}
			if err := h.waitAsk(done); err == nil || contract.IsCode(err, contract.CodeNotLeaseHolder) {
				t.Fatalf("Ask: %v", err)
			}
			settle()
			if n := len(h.eventsOf(sidA, contract.EventPermissionResolved)); n != 0 {
				t.Fatalf("%d permission.resolved without a connection", n)
			}
			h.confirm(l)
			if c.before {
				h.waitEvent(sidA, contract.EventPermissionResolved, nil)
				req := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
				res := lastOf[*contract.PermissionResolvedData](t, h, sidA, contract.EventPermissionResolved)
				if res.RequestID != req.RequestID || res.By != c.by || string(res.Outcome) != `{"outcome":"cancelled"}` {
					t.Fatalf("resolved %+v, want %s by %s", res, req.RequestID, c.by)
				}
			}
			settle()
			want := 0
			if c.before {
				want = 1
			}
			if a, b := len(h.eventsOf(sidA, contract.EventPermissionRequested)), len(h.eventsOf(sidA, contract.EventPermissionResolved)); a != want || b != want {
				t.Fatalf("%d questions and %d ends, want %d of each", a, b, want)
			}
		})
	}
}

// Each of two questions of one session closes alone, and the end never overtakes its question.
func TestAskTwiceInOneSession(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(4)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	first, second := h.ask(context.Background(), "t1"), h.ask(context.Background(), "t2")
	h.waitFor("two questions", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventPermissionRequested)) == 2 })
	if err := h.e.Resolve(sidA, "t2", "terminal"); err != nil {
		t.Fatal(err)
	}
	if err := h.waitAsk(second); err == nil {
		t.Fatal("Ask returned an answer nobody gave")
	}
	settle()
	if len(first) != 0 || len(h.eventsOf(sidA, contract.EventPermissionResolved)) != 1 {
		t.Fatal("the first question ended with the second")
	}
	if err := h.e.Resolve(sidA, "t1", "terminal"); err != nil {
		t.Fatal(err)
	}
	if err := h.waitAsk(first); err == nil {
		t.Fatal("Ask returned an answer nobody gave")
	}
}

// While the computer falls asleep the hook must not take the lease back, so Ask does not say that it is gone (D-685).
func TestAskEndsWithTheSleep(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(4)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	done := h.ask(context.Background(), "t1")
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	go h.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second)
	end := time.Now().Add(waitMax)
	for len(done) == 0 && time.Now().Before(end) { // an unwrapped terminal's reply is cut on this clock
		h.advance(time.Second, 250*time.Millisecond)
	}
	if err := h.waitAsk(done); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("Ask: %v", err)
	}
}

// The questions of an agent that Lunafold runs hold over a cut in the same way (modes.md §5.5): one card, one answer.
func TestPermissionOfAnAgentOverACut(t *testing.T) {
	allow := contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"allow-once"}`)
	t.Run("answered after it", func(t *testing.T) {
		h := newHarness(t)
		h.ready(sidA, 2)
		h.mustPrompt(sidA, 2, "prm_1", "fake:permission")
		h.waitEvent(sidA, contract.EventPermissionRequested, nil)
		req := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
		h.cut()
		h.advance(20*time.Second, time.Second)
		if ans := h.acpAgent(0).Answers(); h.leases.Fenced(sidA) || len(ans) != 0 {
			t.Fatalf("after 20 s without a connection: fenced or answered %s", ans)
		}
		h.confirm(h.lease(sidA, 2, contract.RunnerACP))
		for range 2 { // the router sends it again when its ack was lost
			h.mustAck(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: req.RequestID, Outcome: allow})
		}
		h.waitEvent(sidA, contract.EventTurnEnded, nil)
		if ans := h.acpAgent(0).Answers(); len(ans) != 1 || !bytes.Contains(ans[0], []byte(`"optionId":"allow-once"`)) {
			t.Fatalf("the agent got %s", ans)
		}
	})
	t.Run("asked in it", func(t *testing.T) {
		h := newHarness(t)
		h.ready(sidA, 2)
		h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 100\nfake:permission")
		h.cut()
		time.Sleep(400 * time.Millisecond)
		if n := len(h.eventsOf(sidA, contract.EventPermissionRequested)); n != 0 {
			t.Fatalf("%d questions without a connection", n)
		}
		h.confirm(h.lease(sidA, 2, contract.RunnerACP))
		h.waitEvent(sidA, contract.EventPermissionRequested, nil)
		h.waitState(sidA, contract.HolderAwaitingPermission)
	})
	t.Run("past the self-fence", func(t *testing.T) {
		h := newHarness(t)
		h.ready(sidA, 2)
		h.mustPrompt(sidA, 2, "prm_1", "fake:permission")
		h.waitEvent(sidA, contract.EventPermissionRequested, nil)
		l := h.lease(sidA, 2, contract.RunnerACP)
		h.cut()
		h.advanceUntil("the self-fence", time.Second, 60*time.Second, func() bool { return h.leases.Fenced(sidA) })
		h.confirm(l)
		if c := h.waitRelease(sidA).Continuation; !c.Needed || c.Reason != contract.ContinuationSelfFence || c.TurnState != contract.TurnAwaitingPermission {
			t.Fatalf("continuation %+v", c)
		}
	})
}

// A Stop that names its reply ends no other one (D-684): the owner's tap came again after a cut.
func TestAStopEndsOnlyItsReply(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	h.waitEvent(sidA, contract.EventTurnStarted, nil)
	turn := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted).TurnID
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner", TurnID: contract.NewID(contract.IDPrefixTurn, h.clk.Now())})
	settle()
	if n := h.received(0, "session/cancel"); n != 0 {
		t.Fatalf("%d session/cancel for the reply before", n)
	}
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner", TurnID: turn})
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndCancelled {
		t.Fatalf("turn.ended %+v", te)
	}
}

// A reply that begins in a terminal while the connection is away runs under the lease it had: a move that comes with the
// connection interrupts it and hands it on.
func TestAPromptWithoutAConnection(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(3)
	wid := h.wrapper(200, sidA)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_started"); err != nil {
		t.Fatal(err)
	}
	l, _ := h.leases.Lease(sidA)
	h.cut()
	h.on(contract.TypeLeaseRequest, func(contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeUnavailable, "no connection")
	})
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err == nil {
		t.Fatal("a lease without a connection")
	}
	h.adapter.setTurn(sidA, contract.TurnMidTurn)
	h.confirm(l)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeOwner, When: "now", DeadlineMs: new(int64(30000))})
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventInterrupt {
		t.Fatalf("event %+v", ev)
	}
	h.adapter.setTurn(sidA, contract.TurnIdle)
	h.advanceUntil("release", 250*time.Millisecond, 15*time.Second, func() bool { return len(h.releases(sidA)) == 1 })
	if c := h.releases(sidA)[0].Continuation; !c.Needed || c.TurnState != contract.TurnMidTurn {
		t.Fatalf("continuation %+v", c)
	}
}

// The owner picks the cloud machine, now: a wrapped busy terminal is interrupted and released
// mid_turn; its wrapper then shows lease_lost with the machine's name.
func TestRevokeWrappedTUI(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.HolderOf = func(context.Context, string) (contract.DeviceKind, string) { return contract.DeviceMachine, "cloud" }
	})
	h.tuiLeases(3)
	wid := h.wrapper(200, sidA)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	h.adapter.setTurn(sidA, contract.TurnMidTurn)
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventInterrupt {
		t.Fatalf("event %+v", ev)
	}
	h.adapter.setTurn(sidA, contract.TurnIdle)
	h.advanceUntil("release", 250*time.Millisecond, 15*time.Second, func() bool { return len(h.releases(sidA)) == 1 })
	c := h.releases(sidA)[0].Continuation
	if !c.Needed || c.TurnState != contract.TurnMidTurn || c.Reason != contract.ContinuationOwner {
		t.Fatalf("continuation %+v", c)
	}
	ev := h.nextEvent(wid)
	lost, ok := ev.Data.(contract.WrapperLeaseLostEvent)
	if ev.Name != contract.WrapperEventLeaseLost || !ok || lost.SessionID != sidA || lost.Holder != contract.DeviceMachine || lost.HolderName != "cloud" {
		t.Fatalf("event %+v", ev)
	}
}

// A lost lease of a busy wrapped terminal interrupts its turn before showing lease_lost.
func TestLeaseLostInterruptsWrappedTUI(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(3)
	wid := h.wrapper(200, sidA)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	h.adapter.setTurn(sidA, contract.TurnMidTurn)
	h.mustAck(&contract.LeaseLostMsg{SessionID: sidA, Epoch: 3, Reason: "expired"})
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventInterrupt {
		t.Fatalf("first event %+v", ev)
	}
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventLeaseLost {
		t.Fatalf("second event %+v", ev)
	}
}

func TestRevokeUnwrappedTUI(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(3)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	h.adapter.setTurn(sidA, contract.TurnMidTurn)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeBringBack, When: "now"})
	c := h.waitRelease(sidA).Continuation
	if !c.Needed || c.TurnState != contract.TurnUnknown {
		t.Fatalf("continuation %+v", c)
	}
	// An idle terminal: revoke turn_end releases at once without continuation.
	h.tuiLeases(5)
	if _, err := h.e.RequestLease(context.Background(), sidB, contract.RunnerTUI, "tui_started"); err != nil {
		t.Fatal(err)
	}
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidB, Epoch: 5, Reason: contract.RevokeOwner, When: "turn_end"})
	c = h.waitRelease(sidB).Continuation
	if c.Needed || c.TurnState != contract.TurnIdle {
		t.Fatalf("continuation %+v", c)
	}
}

// A tui grant: the wrapper's stale child is stopped before materializing, with reason "return" (a
// restart follows, agents.md §4.4), then restarted with the continuation prompt; the first
// session.state consumes the continuation.
func TestTUIGrantRestartsWrapper(t *testing.T) {
	h := newHarness(t)
	wid := h.wrapper(300, sidA)
	h.setResumable(sidA)
	m := h.grantMsg(sidA, 4, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationReturnToLaptop, TurnState: contract.TurnMidTurn}))
	m.Lease.Kind = contract.RunnerTUI
	h.mustAck(m)
	ev := h.nextEvent(wid)
	if stop, ok := ev.Data.(contract.WrapperStopEvent); ev.Name != contract.WrapperEventStop || !ok || stop.Reason != "return" {
		t.Fatalf("event %+v", ev)
	}
	settle()
	if len(h.agentCalls("PrepareSession")) != 0 {
		t.Fatal("materialized before the wrapped child stopped")
	}
	if err := h.e.Wrappers().Report(wid, contract.WrapperStateReport{ChildPID: 300, State: "exited"}); err != nil {
		t.Fatal(err)
	}
	ev = h.nextEvent(wid)
	rs, ok := ev.Data.(contract.WrapperRestartEvent)
	if ev.Name != contract.WrapperEventRestart || !ok || !slices.Equal(rs.Args, []string{"-r", sidA}) || rs.Prompt == nil || *rs.Prompt != "Continue." {
		t.Fatalf("event %+v", ev)
	}
	if got := h.adapter.promptedFor(); !slices.Equal(got, []string{sidA}) {
		t.Fatalf("ContinuationPrompt session ids %v", got)
	}
	if len(h.agentCalls("PrepareSession")) != 1 {
		t.Fatal("not materialized")
	}
	h.waitState(sidA, contract.HolderIdle)
	if h.spawns() != 0 {
		t.Fatal("an ACP agent was started for a tui grant")
	}
}

// A tui grant with no wrapper to take it (the terminal is gone) is a return to no terminal: the
// granted continuation is handed on with no session.error, so the router grants the session again
// as acp and this daemon runs it (handoff.md §2.2 A5).
func TestTUIGrantWithoutWrapperReleases(t *testing.T) {
	h := newHarness(t)
	cont := contract.Continuation{Needed: true, Reason: contract.ContinuationReturnToLaptop, TurnState: contract.TurnMidTurn}
	m := h.grantMsg(sidA, 4, withContinuation(cont))
	m.Lease.Kind = contract.RunnerTUI
	h.mustAck(m)
	// It first gives a wrapper wrapperWait to register (one restarting with the daemon).
	if waited := h.advanceUntil("released", 250*time.Millisecond, 2*wrapperWait, func() bool { return len(h.releases(sidA)) > 0 }); waited < wrapperWait {
		t.Fatalf("released after %v", waited)
	}
	rel := h.releases(sidA)[0]
	if !rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationReturnToLaptop {
		t.Fatalf("release %+v", rel.Continuation)
	}
	settle()
	if n, st := len(h.eventsOf(sidA, contract.EventSessionError)), len(h.states(sidA)); n != 0 || st != 0 {
		t.Fatalf("%d session.error, %d session.state", n, st)
	}
}

// CR-5: an ACP grant first stops a wrapped terminal child that has the session open.
func TestACPGrantStopsWrappedChild(t *testing.T) {
	h := newHarness(t)
	wid := h.wrapper(400, sidA)
	h.grant(sidA, 2)
	ev := h.nextEvent(wid)
	if stop, ok := ev.Data.(contract.WrapperStopEvent); ev.Name != contract.WrapperEventStop || !ok || stop.Reason != "kind_switch" {
		t.Fatalf("event %+v", ev)
	}
	// The wrapper never reports: acquiring goes on after agentExitWaitMs.
	h.advanceUntil("acquired", 500*time.Millisecond, 15*time.Second, func() bool { return len(h.states(sidA)) > 0 })
	if h.spawns() != 1 {
		t.Fatal("agent not started")
	}
}

func TestWrapperRegistry(t *testing.T) {
	h := newHarness(t)
	w := h.e.Wrappers()
	ctx := context.Background()
	if _, err := w.Register(ctx, contract.WrapperHello{PID: 0, Cwd: h.root}); !contract.IsCode(err, contract.CodeBadRequest) {
		t.Fatalf("pid 0: %v", err)
	}
	if _, err := w.Register(ctx, contract.WrapperHello{PID: 5, Cwd: "relative"}); !contract.IsCode(err, contract.CodeBadRequest) {
		t.Fatalf("relative cwd: %v", err)
	}
	sid := sidB
	resume := contract.WrapperHello{PID: int64(os.Getpid()), Cwd: h.root, Argv: []string{"claude", "-r", sid}, SessionID: &sid}
	for _, code := range []contract.ErrorCode{contract.CodeLeaseHeld, contract.CodeModeForbids} {
		h.on(contract.TypeLeaseRequest, func(contract.Message) (any, error) { return nil, contract.NewError(code, "no") })
		if _, err := w.Register(ctx, resume); !contract.IsCode(err, code) {
			t.Fatalf("%s: %v", code, err)
		}
	}
	h.on(contract.TypeLeaseRequest, func(contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeSessionNotFound, "new")
	})
	if _, err := w.Register(ctx, resume); err != nil {
		t.Fatalf("unknown session: %v", err)
	}
	h.tuiLeases(4)
	reg, err := w.Register(ctx, resume)
	if err != nil {
		t.Fatal(err)
	}
	var reqs []*contract.LeaseRequestMsg
	for _, m := range h.r.Sent() {
		if lr, ok := m.(*contract.LeaseRequestMsg); ok {
			reqs = append(reqs, lr)
		}
	}
	if len(reqs) != 4 || reqs[3].SessionID != sid || reqs[3].Kind != contract.RunnerTUI || reqs[3].Reason != "local_resume" {
		t.Fatalf("lease requests %+v", reqs)
	}
	if l, ok := h.e.d.Leases.Lease(sid); !ok || l.Epoch != 4 {
		t.Fatalf("lease %+v", l)
	}
	if err := w.Report("wrp_missing", contract.WrapperStateReport{State: "started", ChildPID: 9}); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("unknown wrapper: %v", err)
	}
	if err := w.Report(reg.WrapperID, contract.WrapperStateReport{State: "paused"}); !contract.IsCode(err, contract.CodeBadRequest) {
		t.Fatalf("bad state: %v", err)
	}
	if a := w.attachment(sid, nil); a != nil {
		t.Fatal("attached before the child started")
	}
	if err := w.Report(reg.WrapperID, contract.WrapperStateReport{State: "started", ChildPID: 77}); err != nil {
		t.Fatal(err)
	}
	if a := w.attachment(sid, nil); a == nil || !a.Wrapped || a.PID == nil || *a.PID != 77 {
		t.Fatalf("attachment %+v", a)
	}
	for i := 0; i < maxWrapperQueue+10; i++ {
		w.Banner("hello", "info")
	}
	w.mu.Lock()
	n := len(w.byID[reg.WrapperID].queue)
	w.mu.Unlock()
	if n != maxWrapperQueue {
		t.Fatalf("queue length %d", n)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		for {
			if _, err := w.Next(ctx, reg.WrapperID); err != nil {
				got <- err
				return
			}
		}
	}()
	time.Sleep(20 * time.Millisecond)
	if err := w.Unregister(reg.WrapperID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-got:
		if !contract.IsCode(err, contract.CodeNotFound) {
			t.Fatalf("Next after unregister: %v", err)
		}
	case <-time.After(waitMax):
		t.Fatal("Next kept waiting")
	}
	cancel()
	if err := w.Unregister(reg.WrapperID); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("second unregister: %v", err)
	}
	if _, err := w.Next(context.Background(), reg.WrapperID); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("Next unknown: %v", err)
	}
}

// ReleaseLease gives an idle terminal lease back without continuation.
func TestReleaseLeaseFromTerminal(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(6)
	l, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_started")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.e.ReleaseLease(context.Background(), sidA, l.Epoch+1); err != nil {
		t.Fatal(err)
	}
	settle()
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released another epoch")
	}
	if err := h.e.ReleaseLease(context.Background(), sidA, l.Epoch); err != nil {
		t.Fatal(err)
	}
	c := h.waitRelease(sidA).Continuation
	if c.Needed || c.Reason != contract.ContinuationNone {
		t.Fatalf("continuation %+v", c)
	}
}
