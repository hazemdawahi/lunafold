package engine

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// restState is an agent state that sends one conversation up at the rest of a terminal.
type restState struct {
	*fakes.AgentState
	mu     sync.Mutex
	fail   error
	hangs  bool
	behind bool
	looks  int
}

func (s *restState) FlushConversation(ctx context.Context, _ string, _ int64) (contract.FlushResult, error) {
	s.mu.Lock()
	fail, hangs := s.fail, s.hangs
	s.mu.Unlock()
	if hangs {
		<-ctx.Done()
		return contract.FlushResult{}, contract.NewError(contract.CodeUnavailable, "no answer")
	}
	return contract.FlushResult{AgentSeq: 41}, fail
}

func (s *restState) Registrations(context.Context) ([]contract.SessionRegistration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj", Kind: contract.RunnerTUI,
		StateSync: contract.StateSyncFull, Behind: s.behind}}, nil
}

func (s *restState) OnHead(ns string, _ int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ns == contract.AgentNamespace("claude") {
		s.looks++
	}
}

func (s *restState) set(fn func(s *restState)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

// typedHarness is a computer without sessions of our own, whose terminal has the lease of epoch 3.
func typedHarness(t *testing.T) (*harness, *restState) {
	t.Helper()
	st := &restState{}
	h := newHarness(t, func(d *Deps) {
		st.AgentState = d.Agent.(*fakes.AgentState)
		d.Agent, d.BackgroundOnly = st, true
	})
	h.tuiLeases(3)
	if res, err := h.e.AskLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt", false); err != nil || res.Lease.Epoch != 3 {
		t.Fatalf("AskLease: %+v %v", res, err)
	}
	h.waitFor("the registration", func([]contract.Message) bool { return len(h.said()) == 1 })
	return h, st
}

// said is what the router heard of sidA besides its lease requests: its registrations and releases, in order.
func (h *harness) said() []string {
	var out []string
	for _, m := range h.r.Sent() {
		switch m := m.(type) {
		case *contract.SessionRegisterMsg:
			s := "register"
			if m.Session.Behind {
				s += "/behind"
			}
			out = append(out, s)
		case *contract.LeaseReleaseMsg:
			s := "release"
			if m.Continuation.Needed {
				s += "/behind"
			}
			out = append(out, s)
		}
	}
	return out
}

// hears waits for exactly these, a repeated one counted once: the loop of the registrations can send the first one again.
func (h *harness) hears(want ...string) {
	h.t.Helper()
	h.waitFor(strings.Join(want, ", "), func([]contract.Message) bool { return len(slices.Compact(h.said())) >= len(want) })
	time.Sleep(20 * time.Millisecond) // nothing may follow
	if got := slices.Compact(h.said()); !slices.Equal(got, want) {
		h.t.Fatalf("the router heard %v, want %v", got, want)
	}
}

// The release at the rest of a reply says whether the conversation is up. When it is not, the registration says so before,
// and one more comes after, since the release sets the mark once more.
func TestTypedRelease(t *testing.T) {
	ctx := context.Background()
	t.Run("up", func(t *testing.T) {
		h, _ := typedHarness(t)
		if _, err := h.e.FlushConversation(ctx, sidA, 3); err != nil {
			t.Fatal(err)
		}
		if err := h.e.ReleaseLease(ctx, sidA, 3); err != nil {
			t.Fatal(err)
		}
		h.hears("register", "release")
		rel := h.waitRelease(sidA)
		if rel.Continuation.Reason != contract.ContinuationNone || rel.ResumeFrom.AgentSeq != 41 {
			t.Fatalf("%+v", rel)
		}
		if _, held := h.leases.Held(sidA); held {
			t.Fatal("the lease is still here")
		}
		if got := h.syncer.RestFlushed; len(got) != 0 {
			t.Fatalf("files of the project were waited for: %v", got)
		}
	})
	t.Run("not up", func(t *testing.T) {
		h, st := typedHarness(t)
		st.set(func(s *restState) { s.fail, s.behind = contract.NewError(contract.CodeUnavailable, "no"), true })
		if _, err := h.e.FlushConversation(ctx, sidA, 3); err == nil {
			t.Fatal("no error")
		}
		if !slices.Contains(h.said(), "register/behind") {
			t.Fatalf("FlushConversation returned, and the router heard %v", h.said())
		}
		_ = h.e.ReleaseLease(ctx, sidA, 3)
		h.waitFor("a registration after the release", func([]contract.Message) bool {
			got := h.said()
			at := slices.Index(got, "release/behind")
			return at > 0 && at < len(got)-1 && got[len(got)-1] == "register/behind"
		})
	})
	t.Run("no file yet", func(t *testing.T) { // the first prompt was stopped: there is nothing to be behind with
		h, st := typedHarness(t)
		st.set(func(s *restState) { s.fail = contract.NewError(contract.CodeNotFound, "no file") })
		_, _ = h.e.FlushConversation(ctx, sidA, 3)
		_ = h.e.ReleaseLease(ctx, sidA, 3)
		h.hears("register", "release")
	})
	t.Run("the router is away", func(t *testing.T) {
		h, _ := typedHarness(t)
		h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) { return nil, contract.NewError(contract.CodeInvalidState, "no") })
		_ = h.e.ReleaseLease(ctx, sidA, 3)
		if _, held := h.leases.Held(sidA); !held {
			t.Fatal("a release that did not arrive ended the lease")
		}
		h.on(contract.TypeLeaseRelease, nil)
		_ = h.e.ReleaseLease(ctx, sidA, 3)
		if _, held := h.leases.Held(sidA); held {
			t.Fatal("the lease is still here")
		}
	})
}

// socket is the harness's router as the daemon's client has it: an answer that comes when nobody waits any more is gone.
type socket struct{ contract.RouterClient }

func (s socket) Call(ctx context.Context, msg contract.Message) (json.RawMessage, error) {
	type answer struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		raw, err := s.RouterClient.Call(ctx, msg)
		ch <- answer{raw, err}
	}()
	select {
	case a := <-ch:
		return a.raw, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// The router grants after the hook stopped waiting: the lease is this computer's all the same, and its watchers hear of it. The
// second one who asked meanwhile sent no second question. Asking with anyway is another question.
func TestTypedAnswerComesLate(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.BackgroundOnly, d.Router = true, socket{d.Router} })
	answer := make(chan struct{})
	h.on(contract.TypeLeaseRequest, func(m contract.Message) (any, error) {
		<-answer
		l := h.lease(sidA, 3, contract.RunnerTUI)
		l.Status = contract.LeaseActive
		return contract.LeaseRequestResult{Lease: l}, nil
	})
	granted := make(chan contract.LeaseChange, 4)
	defer h.leases.Watch(func(c contract.LeaseChange) { granted <- c })()
	ask := func(anyway bool) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		_, err := h.e.AskLease(ctx, sidA, contract.RunnerTUI, "tui_prompt", anyway)
		return err
	}
	for range 3 {
		if err := ask(false); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Fatalf("nobody answered, and AskLease says %v", err)
		}
	}
	if n := h.questions(); n != 1 {
		t.Fatalf("%d questions are on their way for one session", n)
	}
	_ = ask(true)
	if n := h.questions(); n != 2 {
		t.Fatalf("%d questions, one of them with anyway", n)
	}
	close(answer)
	h.waitFor("the lease of the late answer", func([]contract.Message) bool { e, ok := h.leases.Held(sidA); return ok && e == 3 })
	if c := <-granted; c.Kind != contract.LeaseChangeGranted || c.Epoch != 3 {
		t.Fatalf("the watchers hear %+v", c)
	}
	if err := ask(false); err != nil { // the question is over: a new one is asked
		t.Fatal(err)
	}
}

func (h *harness) questions() (n int) {
	for _, m := range h.r.Sent() {
		if _, ok := m.(*contract.LeaseRequestMsg); ok {
			n++
		}
	}
	return n
}

// The connection broke before the answer came, and the welcome names a lease that nobody here knows: it is one of a terminal,
// and the hook handler gives it back once no reply runs. The engine does not end it, as if an agent had died with it.
func TestTypedWelcomeWithALeaseThatNobodyKnows(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.BackgroundOnly = true })
	h.welcomeWith(h.lease(sidA, 5, contract.RunnerTUI))
	h.waitFor("the lease", func([]contract.Message) bool { e, ok := h.leases.Held(sidA); return ok && e == 5 })
	time.Sleep(50 * time.Millisecond)
	if n := len(h.releases(sidA)); n != 0 {
		t.Fatalf("%d releases", n)
	}
}

// Only a full wake is one that a person sees.
func TestTypedWokeAt(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.BackgroundOnly = true })
	h.clk.Advance(time.Hour)
	h.e.Wake(false)
	if at := h.e.WokeAt(); !at.IsZero() {
		t.Fatalf("a dark wake counts: %v", at)
	}
	h.e.Wake(true)
	if at := h.e.WokeAt(); !at.Equal(h.clk.Now()) {
		t.Fatalf("it woke at %v, now is %v", at, h.clk.Now())
	}
}

// An upload that hangs holds the end of a reply up for terminalFlushMs.
func TestTypedFlushHasAnEnd(t *testing.T) {
	h, st := typedHarness(t)
	st.set(func(s *restState) { s.hangs, s.behind = true, true })
	done, start := make(chan error, 1), h.clk.Now()
	go func() {
		_, err := h.e.FlushConversation(context.Background(), sidA, 3)
		done <- err
	}()
	var err error
	h.advanceUntil("the end of the upload", time.Second, 15*time.Second, func() bool {
		select {
		case err = <-done:
			return true
		default:
			return false
		}
	})
	if took := h.clk.Now().Sub(start); err == nil || took < contract.TerminalFlushMs*time.Millisecond {
		t.Fatalf("%v after %v", err, took)
	}
	if !slices.Contains(h.said(), "register/behind") {
		t.Fatalf("the router heard %v", h.said())
	}
}

// A terminal that lost its lease in a reply goes on: nothing interrupts it, and its edits are ordinary work, no late ones of
// a former holder. The session is registered once more, which ends what the router noted.
func TestTypedLossStopsNothing(t *testing.T) {
	h, _ := typedHarness(t)
	id := h.wrapper(4242, sidA)
	before := len(h.said())
	h.mustAck(&contract.LeaseLostMsg{SessionID: sidA, Epoch: 3, Reason: "expired"})
	h.waitFor("one more registration", func([]contract.Message) bool { return len(h.said()) > before })
	if got := h.syncer.Losses(); len(got) != 0 {
		t.Fatalf("the file sync heard of a loss: %+v", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	for {
		ev, err := h.e.Wrappers().Next(ctx, id)
		if err != nil {
			break
		}
		if ev.Name != contract.WrapperEventSession {
			t.Fatalf("the terminal hears %+v", ev)
		}
	}
}

// Once its claude is gone, with or without a lease, the agent state looks at the session at once.
func TestTypedExitWakesALook(t *testing.T) {
	h, st := typedHarness(t)
	h.e.TerminalExited(sidA, 0)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.looks == 0 {
		t.Fatal("no look")
	}
	if _, held := h.leases.Held(sidA); !held || len(h.releases(sidA)) != 0 {
		t.Fatal("the lease of a reply went with it")
	}
}
