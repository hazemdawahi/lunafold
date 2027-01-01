package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/leases"
)

// typedHub is the router of a person who types in one session on several computers, while Lunafold has no sessions of its own
// (modes.md §5.7): one lease that means a reply, one stored conversation, and who has more of it.
type typedHub struct {
	clk       *fakes.Clock
	calls     sync.WaitGroup // its lease.lost and sync.head on their way
	mu        sync.Mutex
	computers map[string]*computer
	holder    string // "": the lease is free
	epoch     int64
	ends      time.Time
	running   bool
	behind    string // the computer with messages that are not here
	stored    string
	version   int64
	writer    string
	known     bool           // a registration of the session came
	asked     map[string]int // lease.request by computer
}

func newTypedHub() *typedHub {
	return &typedHub{clk: fakes.NewClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)), computers: map[string]*computer{}, asked: map[string]int{}}
}

func (b *typedHub) leaseLocked() contract.Lease {
	return contract.Lease{SessionID: testSID, HolderDeviceID: b.holder, Epoch: b.epoch, Kind: contract.RunnerTUI, Status: contract.LeaseActive,
		ExpiresAt: b.ends.UnixMilli()}
}

// expireLocked ends a lease that ran out: a reply that was cut leaves its computer behind.
func (b *typedHub) expireLocked() {
	if b.holder == "" || b.clk.Now().Before(b.ends) {
		return
	}
	if b.running {
		b.behind = b.holder
	}
	b.holder, b.running = "", false
}

func (b *typedHub) take(from string, msg contract.Message) (json.RawMessage, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expireLocked()
	held := func(who, why string) error {
		return contract.NewError(contract.CodeLeaseHeld, "held").WithDetails(map[string]any{"holderDeviceId": who, "why": why})
	}
	ttl := contract.LeaseTtlMs * time.Millisecond
	switch m := msg.(type) {
	case *contract.LeaseRequestMsg:
		b.asked[from]++
		switch {
		case !b.known:
			return nil, contract.NewError(contract.CodeSessionNotFound, "no such session")
		case b.holder != "" && b.holder != from && b.running:
			return nil, held(b.holder, "running")
		case b.behind != "" && b.behind != from && !m.Anyway:
			return nil, held(b.behind, "behind")
		case b.holder != from:
			if c, epoch := b.computers[b.holder], b.epoch; c != nil {
				b.calls.Go(func() {
					_, _ = c.net.Deliver(context.Background(), &contract.LeaseLostMsg{SessionID: testSID, Epoch: epoch})
				})
			}
			b.epoch++
			b.holder, b.running, b.ends = from, true, b.clk.Now().Add(ttl)
			if b.behind != from {
				b.behind = ""
			}
		}
		res := contract.LeaseRequestResult{Lease: b.leaseLocked()}
		if b.version > 0 {
			res.Transcript = &contract.TranscriptRef{Version: b.version, Size: int64(len(b.stored)), ContentID: "c" + strconv.FormatInt(b.version, 10), DeviceID: b.writer}
		}
		return contract.Marshal(res)
	case *contract.LeaseReleaseMsg:
		if b.holder != from || b.epoch != m.Epoch {
			return contract.Marshal(contract.LeaseReleaseResult{Stale: true})
		}
		if m.Continuation.Needed {
			b.behind = from
		}
		b.holder, b.running = "", false
	case *contract.LeaseRenewMsg:
		var out contract.LeaseRenewResult
		for _, l := range m.Leases {
			ok := b.holder == from && l.Epoch == b.epoch
			if ok {
				b.ends = b.clk.Now().Add(ttl)
			}
			end := b.ends.UnixMilli()
			out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: l.SessionID, Epoch: l.Epoch, OK: ok, ExpiresAt: &end})
		}
		return contract.Marshal(out)
	case *contract.SessionStateMsg:
		if b.holder == from && b.epoch == m.Epoch {
			b.running = m.State != contract.HolderIdle
		}
	case *contract.SessionRegisterMsg:
		b.known = true
		if !m.Session.Behind && b.behind == from {
			b.behind = ""
		}
	}
	return nil, nil
}

// commit stores the conversation of one computer, when it goes on from the stored one.
func (b *typedHub) commit(from, text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !strings.HasPrefix(text, b.stored) {
		return contract.NewError(contract.CodeConflict, "the stored conversation has other words")
	}
	if text != b.stored {
		b.stored, b.writer = text, from
		b.version++
		for id, c := range b.computers { // sync.head
			if id != from {
				b.calls.Go(func() { c.state.OnHead("", 0) })
			}
		}
	}
	if b.behind == from {
		b.behind = ""
	}
	return nil
}

func (b *typedHub) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stored
}

func (b *typedHub) knows() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.known
}

// free reports whether nobody has the lease; answering is the computer whose reply runs.
func (b *typedHub) free() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.holder == ""
}

func (b *typedHub) answering() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running {
		return b.holder
	}
	return ""
}

func (b *typedHub) requests(from string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.asked[from]
}

// pass moves the clocks of the hub and of its computers.
func (b *typedHub) pass(d time.Duration) {
	b.clk.Advance(d)
	for _, id := range slices.Sorted(maps.Keys(b.computers)) {
		b.computers[id].clk.Advance(d)
	}
}

// typedNet is the connection of one computer.
type typedNet struct {
	*fakes.Router
	hub *typedHub
	id  string
	mu  sync.Mutex
	on  func(contract.Message) error // runs before the hub hears a message, and an error is the answer; nil: nothing
	air sync.RWMutex                 // held while the hub hears a message
}

func (n *typedNet) set(on func(contract.Message) error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.on = on
}

// asking has do run for every lease.request.
func asking(do func() error) func(contract.Message) error {
	return func(m contract.Message) error {
		if _, asks := m.(*contract.LeaseRequestMsg); asks {
			return do()
		}
		return nil
	}
}

func refused(code contract.ErrorCode) func(contract.Message) error {
	return asking(func() error { return contract.NewError(code, "no") })
}

// Call loses an answer that comes after ctx, as the daemon's connection does, and what was on its way when that broke.
func (n *typedNet) Call(ctx context.Context, msg contract.Message) (json.RawMessage, error) {
	if _, err := n.Router.Call(ctx, msg); err != nil {
		return nil, err
	}
	n.mu.Lock()
	on := n.on
	n.mu.Unlock()
	type answer struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		if on != nil {
			if err := on(msg); err != nil {
				ch <- answer{nil, err}
				return
			}
		}
		n.air.RLock()
		defer n.air.RUnlock()
		if n.State() != contract.ConnReady {
			ch <- answer{nil, contract.NewError(contract.CodeUnavailable, "the connection broke")}
			return
		}
		raw, err := n.hub.take(n.id, msg)
		ch <- answer{raw, err}
	}()
	select {
	case a := <-ch:
		return a.raw, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// typedState is the agent state of one computer, as far as a terminal sees it.
type typedState struct {
	*fakes.AgentState
	c        *computer
	mu       sync.Mutex
	failing  error         // FlushConversation's answer
	uploaded func()        // runs once after an upload, before FlushConversation answers
	compare  time.Duration // how long StoredAhead takes
	alarm    bool          // StoredAhead says yes whatever is stored
	unlisted bool          // Registrations does not name the session, as before its first message
	flushed  []int64       // the epochs of FlushConversation
	placed   time.Time     // when OnHead put a newer conversation in place
	ownWay   int           // calls of GoesOwnWay
	pass     sync.Mutex    // held during a pass
}

func (s *typedState) set(fn func(s *typedState)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

func (s *typedState) FlushConversation(_ context.Context, _ string, epoch int64) (contract.FlushResult, error) {
	s.mu.Lock()
	err, uploaded := s.failing, s.uploaded
	s.uploaded = nil
	s.flushed = append(s.flushed, epoch)
	s.mu.Unlock()
	if err == nil {
		if err = s.c.hub.commit(s.c.id, s.c.text()); contract.IsCode(err, contract.CodeConflict) {
			err = nil // an old copy is put aside, which is no error
		}
	}
	if uploaded != nil {
		uploaded()
	}
	return contract.FlushResult{}, err
}

func (s *typedState) PlacedAt(string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.placed
}

func (s *typedState) GoesOwnWay(string) { s.set(func(s *typedState) { s.ownWay++ }) }

func (s *typedState) StoredAhead(ctx context.Context, _ string, _ *contract.TranscriptRef) (bool, string, error) {
	s.mu.Lock()
	wait, alarm := s.compare, s.alarm
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return false, "", ctx.Err()
	case <-time.After(wait):
	}
	s.c.hub.mu.Lock()
	stored, writer := s.c.hub.stored, s.c.hub.writer
	s.c.hub.mu.Unlock()
	return alarm || !strings.HasPrefix(s.c.text(), stored), writer, nil
}

func (s *typedState) Registrations(context.Context) ([]contract.SessionRegistration, error) {
	s.mu.Lock()
	unlisted := s.unlisted
	s.mu.Unlock()
	if unlisted {
		return nil, nil
	}
	reg := contract.SessionRegistration{SessionID: testSID, Agent: Kind, SpaceID: "spc_a", Kind: contract.RunnerTUI, UpdatedAt: 1,
		Behind: s.c.text() != s.c.hub.text()}
	if at := s.c.e.a.Attachment(testSID); at != nil {
		reg.Attached = &contract.RegistrationAttached{Kind: "tui", PID: at.PID}
	}
	return []contract.SessionRegistration{reg}, nil
}

// OnHead is a pass at once: a newer conversation takes the place of a closed one.
func (s *typedState) OnHead(string, int64) {
	s.pass.Lock()
	defer s.pass.Unlock()
	if open, _ := s.c.e.a.SessionOpen(testSID); !open {
		if stored, here := s.c.hub.text(), s.c.text(); stored != here && strings.HasPrefix(stored, here) {
			now := time.Now() // before the write: who sees the new words comes after it
			_ = s.c.write(stored)
			s.set(func(s *typedState) { s.placed = now })
		}
	}
}

// computer is one of them, with the lease manager, the event sink, the engine and the hook handler wired as in the daemon.
type computer struct {
	*cutRig
	id    string
	hub   *typedHub
	net   *typedNet
	clk   *fakes.Clock
	state *typedState
	term  *liveClaude
	entry string // the entrypoint of its claudes in their list of live sessions; "": they are not in it
	turn  int
}

var typedNames = map[string]string{"dev_a": "MacBook Air", "dev_b": "My PC"}

// typedPC adds a computer whose clock is off by skew. Its copy of the session is the stored one, or first words of its own.
func typedPC(t *testing.T, hub *typedHub, id string, skew time.Duration) *computer {
	t.Helper()
	rig := newHookRig(t)
	_ = rig.h.Close()
	rig.e.a.opts.BackgroundOnly = true
	start := hub.clk.Now().Add(skew)
	c := &computer{cutRig: &cutRig{hookRig: rig}, id: id, hub: hub, clk: fakes.NewClock(start), entry: "cli"}
	if stored := hub.text(); stored != "" {
		if err := c.write(stored); err != nil {
			t.Fatal(err)
		}
	} else if err := hub.commit(id, c.text()); err != nil {
		t.Fatal(err)
	}
	c.net = &typedNet{Router: fakes.NewRouter(), hub: hub, id: id}
	c.state = &typedState{AgentState: fakes.NewAgentState(), c: c}
	c.lm = leases.New(leases.Config{Router: c.net, Clock: c.clk, Mono: func() time.Duration { return c.clk.Now().Sub(start) }})
	// What a break cut off is said again after a pause by the real clock: the pretended one stands still between two steps of a test.
	sink := events.New(events.Config{Router: c.net, Leases: c.lm})
	c.eng = engine.New(engine.Deps{Role: contract.DeviceLaptop, Version: "0.1.0", DeviceID: func() string { return id }, Router: c.net, Leases: c.lm, Events: sink,
		Agent: c.state, Adapter: rig.e.a, Clock: c.clk, StateDir: t.TempDir(), BackgroundOnly: true,
		TerminalTurn: func(sid string) (string, bool) { return c.h.Turn(sid) }})
	h, err := NewHookHandler(HookDeps{Adapter: rig.e.a, Leases: c.eng, Oracle: c.lm, Events: sink, Permissions: c.eng, Router: c.net, Ahead: c.state,
		Profile: func() contract.PathProfile {
			return contract.PathProfile{Home: rig.e.home, Spaces: map[string]string{"spc_a": rig.e.space}}
		},
		DeviceName: func(id string) string { return typedNames[id] }, Closed: c.eng.TerminalExited, Clock: c.clk})
	if err != nil {
		t.Fatal(err)
	}
	h.quiet, h.pollEvery, h.rest, h.watchEvery, h.again = 5*time.Millisecond, 5*time.Millisecond, 50*time.Millisecond, 10*time.Millisecond, 0
	h.fast = h.promptMax // a busy machine is no hub that is away; fastPath is the time of the contract
	c.h = h
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { c.lm.Run(ctx) })
	wg.Go(func() { c.eng.Run(ctx) })
	t.Cleanup(func() { hub.calls.Wait(); _ = h.Close(); stop(); wg.Wait() })
	hub.mu.Lock()
	hub.computers[id] = c
	hub.mu.Unlock()
	return c
}

// folder is the project's place on this computer as the conversation's lines have it. The hub stores another word for it.
func (c *computer) folder() string { return strings.Trim(jsonString(c.e.space), `"`) }

const storedFolder = "<the project>"

func (c *computer) text() string {
	data, _ := os.ReadFile(c.transcript)
	return strings.ReplaceAll(string(data), c.folder(), storedFolder)
}

func (c *computer) write(stored string) error {
	return os.WriteFile(c.transcript, []byte(strings.ReplaceAll(stored, storedFolder, c.folder())), 0o600)
}

// fastPath has its hooks wait for an answer as long as the contract says, for what is about that.
func (c *computer) fastPath() { c.h.fast = contract.HookFastPathMs * time.Millisecond }

func (c *computer) hook(t *testing.T, event string, extra map[string]any) string {
	t.Helper()
	return stdout(c.callFrom(t, WithHookCaller(t.Context(), HookCaller{PID: c.term.pid()}), event, extra))
}

// begins starts a claude: it reads the conversation, and its list of live sessions does not name it yet.
func (c *computer) begins(t *testing.T) {
	t.Helper()
	cmd := sleeper()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	c.term = &liveClaude{cmd: cmd}
}

// does has the list of live sessions say what the terminal does, in one step: no look in between misses the terminal.
func (c *computer) does(t *testing.T, status string) {
	t.Helper()
	if c.entry == "" {
		return
	}
	path := filepath.Join(c.e.cfg, "sessions", strconv.FormatInt(c.term.pid(), 10)+".json")
	writeFile(t, path+".new", fmt.Sprintf(`{"pid":%d,"sessionId":"%s","cwd":%s,"entrypoint":"%s","status":"%s"}`,
		c.term.pid(), testSID, jsonString(c.e.space), c.entry, status))
	if err := ownfile.Replace(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

// starts is the rest of a start, and returns what it shows.
func (c *computer) starts(t *testing.T) string {
	t.Helper()
	c.does(t, "idle")
	out := c.hook(t, "SessionStart", map[string]any{"source": "resume"})
	if c.h.connected() {
		c.until(t, "the hub knows the session", c.hub.knows)
	}
	return out
}

// open is claude --resume, and returns what it shows.
func (c *computer) open(t *testing.T) string {
	t.Helper()
	c.begins(t)
	return c.starts(t)
}

// close is /exit: the hook runs while claude lives.
func (c *computer) close(t *testing.T) {
	t.Helper()
	c.hook(t, "SessionEnd", map[string]any{"reason": "prompt_input_exit"})
	c.term.exit()
}

// prompt is what the terminal shows for a prompt; "": Claude took it, and it is in the conversation.
func (c *computer) prompt(t *testing.T, text string) string {
	t.Helper()
	return c.promptBy(t, "user", text)
}

func (c *computer) promptBy(t *testing.T, source, text string) string {
	t.Helper()
	c.does(t, "busy")
	out := c.hook(t, "UserPromptSubmit", map[string]any{"prompt": text, "source": source})
	if out != "" {
		c.does(t, "idle")
		return out
	}
	c.turn++
	c.transcriptGets(t, userPrompt(t, fmt.Sprintf("%s-u%d", c.id, c.turn), c.e.space, text, c.turn))
	return ""
}

func (c *computer) goes(t *testing.T, text string) {
	t.Helper()
	if out := c.prompt(t, text); out != "" {
		t.Fatalf("%q on %s is held back: %s", text, c.id, out)
	}
}

// held is a prompt that is held back with want and leaves its words on the screen. Whoever sends it again read that first:
// by then a lease that it took is back.
func (c *computer) held(t *testing.T, text, want string) {
	t.Helper()
	if out := c.prompt(t, text); out != heldJSON(want) {
		t.Fatalf("%q on %s: %q, want it held back with %q", text, c.id, out, want)
	}
	c.until(t, "the lease of a held prompt is back", func() bool { return c.hub.answering() != c.id })
}

func heldJSON(text string) string {
	g, _ := contract.Marshal(text)
	return `{"decision":"block","reason":` + string(g) + `,"hookSpecificOutput":{"hookEventName":"UserPromptSubmit"}}`
}

func noticeJSON(text string) string {
	g, _ := contract.Marshal(text)
	return `{"systemMessage":` + string(g) + `}`
}

// within fails when what takes longer than most, with room for a slow machine.
func (c *computer) within(t *testing.T, most time.Duration, what func()) {
	t.Helper()
	start := time.Now()
	what()
	if d := time.Since(start); d > most+most/2+time.Second {
		t.Fatalf("it took %v on %s, want %v at most", d, c.id, most)
	}
}

// answer is Claude's reply and its end.
func (c *computer) answer(t *testing.T, text string) {
	t.Helper()
	c.says(t, text)
	c.hook(t, "Stop", nil)
	c.does(t, "idle")
}

func (c *computer) says(t *testing.T, text string) {
	t.Helper()
	c.transcriptGets(t, assistant(t, fmt.Sprintf("%s-a%d", c.id, c.turn), fmt.Sprintf("msg_%s_%d", c.id, c.turn), c.turn, "end_turn", textBlk(text)))
}

func (c *computer) tool(t *testing.T) {
	t.Helper()
	if out := c.hook(t, "PreToolUse", map[string]any{"tool_name": "Read", "tool_use_id": "toolu_1", "tool_input": map[string]any{"file_path": "/x"}}); out != "" {
		t.Fatalf("PreToolUse prints %q", out)
	}
}

func (c *computer) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: never; %s said %v", what, c.id, c.sent())
		}
	}
}

// rests waits until the conversation is up and the lease is back.
func (c *computer) rests(t *testing.T) {
	t.Helper()
	c.until(t, "the lease goes back", func() bool { _, held := c.lm.Held(testSID); return !held && c.hub.free() })
	if c.hub.text() != c.text() {
		t.Fatalf("the hub lacks words of %s", c.id)
	}
}

// sent is what the hub heard of the session's lease, in order.
func (c *computer) sent() []string {
	var out []string
	for _, m := range c.net.Sent() {
		switch m := m.(type) {
		case *contract.LeaseRequestMsg:
			out = append(out, "ask")
		case *contract.LeaseReleaseMsg:
			s := "release"
			if m.Continuation.Needed {
				s = "release/behind"
			}
			out = append(out, s)
		case *contract.SessionStateMsg:
			out = append(out, string(m.State))
		case *contract.SessionRegisterMsg:
			s := "register"
			if m.Session.Behind {
				s = "register/behind"
			}
			out = append(out, s)
		}
	}
	return out
}

// replies is sent without the registrations.
func (c *computer) replies() []string {
	return slices.DeleteFunc(c.sent(), func(s string) bool { return strings.HasPrefix(s, "register") })
}

// offline breaks the connection: the hub hears nothing more once it returned.
func (c *computer) offline() {
	c.net.SetState(contract.ConnDisconnected)
	c.net.air.Lock()
	defer c.net.air.Unlock()
	c.eng.OnDisconnect()
}

// online is the welcome with the lease that the hub still has, and then the connection.
func (c *computer) online() {
	c.hub.mu.Lock()
	c.hub.expireLocked()
	w := contract.DeviceWelcomeMsg{ServerTime: c.hub.clk.Now().UnixMilli()}
	if c.hub.holder == c.id {
		w.Leases = []contract.Lease{c.hub.leaseLocked()}
	}
	c.hub.mu.Unlock()
	c.eng.OnWelcome(context.Background(), w)
	c.net.SetState(contract.ConnReady)
	c.eng.OnReady()
	c.h.Ready()
}

func wantRunning(name string) string {
	return "Lunafold: " + name + " is still answering in this session, or waits for your answer there. When it is done, close the session here" +
		" and open it again: claude --resume " + testSID + ". To go on here now, send your message again."
}

func wantBehind(name string) string {
	return "Lunafold: the newest messages of this session are still on " + name + ". They come by themselves once it is on and online. Then close" +
		" the session here and open it again: claude --resume " + testSID + ". To go on without them, send your message again."
}

const withoutThem = " To go on without them, send your message again."

func wantOpenAgain(name string) string {
	return "Lunafold: this session has newer messages from " + name + ". Close it here and open it again: claude --resume " + testSID + "."
}

// wantCloseBoth is wantOpenAgain when another window of this computer has the session open too.
func wantCloseBoth(name string) string {
	return "Lunafold: this session has newer messages from " + name + ". It is open in another window on this computer too. Close both, then" +
		" open it again: claude --resume " + testSID + "."
}

func wantOld(name string) string { return wantOpenAgain(name) + withoutThem }

// oldTerminal is a session with an open terminal on dev_a that lacks a reply of dev_b.
func oldTerminal(t *testing.T) (a, b *computer) {
	t.Helper()
	hub := newTypedHub()
	a, b = typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
	a.open(t)
	b.open(t)
	b.goes(t, "more on b")
	b.answer(t, "done on b")
	b.rests(t)
	return a, b
}

// A terminal that stays open on one computer stops nobody on the other one: fifty times back and forth, every prompt goes
// through at once, and every word is in the one conversation.
func TestTypedBackAndForth(t *testing.T) {
	hub := newTypedHub()
	a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
	for i := range 50 {
		c := []*computer{a, b}[i%2]
		if c.term != nil {
			c.close(t)
			c.until(t, "the newer conversation is in place", func() bool { return c.text() == hub.text() })
		}
		if out := c.open(t); out != "" {
			t.Fatalf("round %d: a terminal with every word shows %q", i, out)
		}
		c.goes(t, fmt.Sprintf("prompt %d.", i))
		if got := hub.answering(); got != c.id {
			t.Fatalf("round %d: the reply runs on %q", i, got)
		}
		c.tool(t)
		c.answer(t, fmt.Sprintf("answer %d.", i))
		c.until(t, "idle", func() bool { return hub.answering() == "" })
	}
	text, at := hub.text(), 0
	for i := range 50 {
		for _, s := range []string{fmt.Sprintf("prompt %d.", i), fmt.Sprintf("answer %d.", i)} {
			next := strings.Index(text[at:], s)
			if next < 0 || strings.Count(text, s) != 1 {
				t.Fatalf("%q is not once and in its place", s)
			}
			at += next
		}
	}
}

func TestTypedTexts(t *testing.T) {
	old := maps.Clone(typedNames)
	t.Cleanup(func() { typedNames = old })
	for _, name := range []string{"My PC", strings.Repeat(" Büro-PC im 2. Stock", 3)[1:] + "s", `Hazel's "big" <PC> \ 100%`} {
		t.Run(name, func(t *testing.T) {
			if n := len([]rune(name)); n != 5 && n != 60 && n != 25 {
				t.Fatalf("a name of %d letters", n)
			}
			typedNames = map[string]string{"dev_a": "MacBook Air", "dev_b": name}
			hub := newTypedHub()
			a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
			a.open(t)
			b.open(t)
			b.goes(t, "go")
			a.held(t, "me too", wantRunning(name))

			b.state.set(func(s *typedState) { s.failing = errors.New("the upload stops") })
			b.answer(t, "done")
			b.until(t, "the lease is back", hub.free)
			a.held(t, "me too", wantBehind(name))

			b.state.set(func(s *typedState) { s.failing = nil })
			if err := hub.commit(b.id, b.text()); err != nil {
				t.Fatal(err)
			}
			a.held(t, "me too", wantOld(name))
			a.term.exit() // no hook says it: the old text stays
			if out := a.open(t); out != noticeJSON(wantOpenAgain(name)) {
				t.Fatalf("the start shows %q", out)
			}
			// That window is forgotten behind others, and the session is opened in one more.
			if out := a.open(t); out != noticeJSON(wantCloseBoth(name)) {
				t.Fatalf("the start shows %q", out)
			}
			a.held(t, "me too", wantCloseBoth(name)+withoutThem)
		})
	}
}

// A name that nobody knows is no gap in the sentence.
func TestTypedTextWithoutAName(t *testing.T) {
	a, b := oldTerminal(t)
	a.h.d.DeviceName = nil
	a.held(t, "x", wantOld("another computer"))
	a.until(t, "the lease of the held prompt is back", a.hub.free)
	b.goes(t, "y")
	a.held(t, "x", wantRunning("another computer"))
}

// Which computer has the newer words is never read from a clock.
func TestTypedClockAnHourOff(t *testing.T) {
	for _, skew := range []time.Duration{time.Hour, -time.Hour} {
		t.Run(skew.String(), func(t *testing.T) {
			hub := newTypedHub()
			a, b := typedPC(t, hub, "dev_a", skew), typedPC(t, hub, "dev_b", 0)
			a.open(t)
			a.goes(t, "one")
			b.open(t)
			b.held(t, "two", wantRunning("MacBook Air"))
			a.answer(t, "one done")
			a.rests(t)
			b.held(t, "two", wantOld("MacBook Air"))
			b.close(t)
			b.until(t, "in place", func() bool { return b.text() == hub.text() })
			b.open(t)
			b.goes(t, "two")
			b.answer(t, "two done")
			b.rests(t)
			a.held(t, "three", wantOld("My PC"))
			a.offline()
			a.online()
			a.goes(t, "three") // sent again
		})
	}
}

// After a wake a prompt waits for the connection that comes back, and at most hookComeBackMs. A computer that fell asleep
// without a word finds out only then that its connection is dead.
func TestTypedPromptAfterAWake(t *testing.T) {
	for back, told := range map[time.Duration]bool{time.Second: true, 4 * time.Second: false, 20 * time.Second: true} {
		t.Run(back.String(), func(t *testing.T) {
			t.Parallel()
			hub := newTypedHub()
			a := typedPC(t, hub, "dev_a", 0)
			a.open(t)
			if told {
				a.offline()
			}
			hub.pass(time.Hour) // the lid was closed
			a.eng.Wake(true)
			if !told {
				a.offline()
			}
			a.net.SetState(contract.ConnConnecting)
			came := time.Now()
			var line sync.WaitGroup
			line.Go(func() {
				time.Sleep(back)
				a.online()
			})
			defer line.Wait()
			a.goes(t, "good morning")
			took := time.Since(came)
			if back <= 4*time.Second {
				if took < back || hub.answering() != a.id {
					t.Fatalf("after %v the reply runs on %q", took, hub.answering())
				}
				return
			}
			if took < 5*time.Second || took > 2*a.h.promptMax { // twice what a prompt may take, and far from 20 s
				t.Fatalf("it waited %v", took)
			}
			again := time.Now()
			a.goes(t, "and one more")
			if d := time.Since(again); d > 2*time.Second {
				t.Fatalf("the same break made a second prompt wait %v", d)
			}
			line.Wait()
			a.until(t, "the reply has its lease once the connection is back", func() bool { return hub.answering() == a.id })
		})
	}
}

// Plainly offline nobody waits, whatever the clock says of a try in between.
func TestTypedOfflineCostsNothing(t *testing.T) {
	hub := newTypedHub()
	a := typedPC(t, hub, "dev_a", 0)
	a.open(t)
	a.offline()
	for range 3 { // the tries of a computer that stays awake
		hub.pass(25 * time.Second)
		a.net.SetState(contract.ConnConnecting)
		a.net.SetState(contract.ConnDisconnected)
	}
	start := time.Now()
	for i := range 10 {
		a.goes(t, fmt.Sprintf("prompt %d", i))
		a.tool(t)
		a.answer(t, "ok")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("ten prompts took %v", d)
	}
	if n := hub.requests(a.id); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

// Ten prompts in an old terminal: the first is held back, and the nine after it go through without a lease. Its tools ask
// for none either, and the other computer is held back by nothing.
func TestTypedOldTerminalGoesItsOwnWay(t *testing.T) {
	a, b := oldTerminal(t)
	a.held(t, "prompt 0", wantOld("My PC"))
	for i := 1; i < 10; i++ {
		a.goes(t, fmt.Sprintf("prompt %d", i))
		asked := a.hub.requests(a.id)
		a.tool(t)
		time.Sleep(5 * a.h.pollEvery)
		if n := a.hub.requests(a.id); n != asked {
			t.Fatalf("a tool of prompt %d asked for a lease", i)
		}
		a.until(t, "no lease stays", a.hub.free)
		if i == 5 {
			b.goes(t, "at the same time")
			b.answer(t, "fine")
			b.rests(t)
		}
		a.answer(t, "ok")
	}
	if got := a.sent(); slices.Contains(got, "running") || slices.Contains(got, "idle") {
		t.Fatalf("the hub heard of a reply that has no lease: %v", got)
	}
}

// Another reason than the last one is held back with its own text, and the same one once more goes through.
func TestTypedAnotherReason(t *testing.T) {
	hub := newTypedHub()
	a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
	a.open(t)
	b.open(t)
	b.goes(t, "go")
	a.held(t, "me", wantRunning("My PC"))
	b.answer(t, "done")
	b.rests(t)
	a.held(t, "me", wantOld("My PC"))
	a.goes(t, "me")
	a.until(t, "the lease of the held prompt is back", hub.free)
	a.answer(t, "own words")
	b.goes(t, "more")
	a.goes(t, "whatever the reason") // it goes its own way
}

// The end of its process ends a terminal's own way and forgets what was held back.
func TestTypedOwnWayEndsWithTheTerminal(t *testing.T) {
	a, _ := oldTerminal(t)
	a.held(t, "me", wantOld("My PC"))
	a.goes(t, "me")
	a.answer(t, "own words") // the copy has words of its own: nothing takes its place
	a.close(t)
	a.open(t)
	a.held(t, "me", wantOld("My PC"))
}

// A false alarm costs one prompt: the next one that finds the terminal's text to be the session's gets its lease, and a
// reason that comes later is held back as the first one.
func TestTypedFalseAlarm(t *testing.T) {
	hub := newTypedHub()
	a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
	a.open(t)
	b.open(t)
	a.state.set(func(s *typedState) { s.alarm = true })
	a.held(t, "one", wantOld("MacBook Air"))
	a.goes(t, "one")
	a.until(t, "its lease is back", hub.free)
	a.answer(t, "ok")
	a.state.set(func(s *typedState) { s.alarm = false })
	a.goes(t, "two")
	if got := hub.answering(); got != a.id {
		t.Fatalf("the reply runs on %q", got)
	}
	a.answer(t, "ok")
	a.rests(t)
	b.close(t)
	b.until(t, "in place", func() bool { return b.text() == hub.text() })
	b.open(t)
	b.goes(t, "three")
	b.answer(t, "ok")
	b.rests(t)
	a.held(t, "four", wantOld("My PC"))
}

// A comparison that takes too long holds a prompt back only when another computer wrote the stored conversation last.
func TestTypedSlowComparison(t *testing.T) {
	for writer, holds := range map[string]bool{"dev_b": true, "dev_a": false} {
		t.Run(writer, func(t *testing.T) {
			hub := newTypedHub()
			a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
			a.open(t)
			w := map[string]*computer{"dev_a": a, "dev_b": b}[writer]
			w.open(t)
			w.goes(t, "one")
			w.answer(t, "ok")
			w.rests(t)
			a.state.set(func(s *typedState) { s.compare = time.Minute })
			a.h.promptMax = 2 * time.Second
			start := time.Now()
			if holds {
				a.held(t, "two", wantOld("My PC"))
				a.until(t, "its lease is back", hub.free)
			} else {
				a.goes(t, "two")
				if got := hub.answering(); got != a.id {
					t.Fatalf("the reply runs on %q", got)
				}
			}
			if d := time.Since(start); d > 10*time.Second {
				t.Fatalf("it took %v", d)
			}
		})
	}
}

// The lid closes in a reply for longer than the lease lasts and opens again: the reply gets a lease without a prompt, the
// other computer hears that it runs, and nothing stopped it.
func TestTypedLidCloses(t *testing.T) {
	hub := newTypedHub()
	a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
	a.open(t)
	b.open(t)
	a.goes(t, "a long one")
	a.offline()
	hub.pass(10 * time.Minute)
	b.held(t, "me", wantBehind("MacBook Air")) // its reply was cut, as far as the hub knows
	a.online()
	a.until(t, "the reply has a lease again", func() bool { talk := a.replies(); return hub.answering() == a.id && talk[len(talk)-1] == "running" })
	b.held(t, "me", wantRunning("MacBook Air"))
	a.answer(t, "done")
	a.rests(t)
	b.held(t, "me", wantOld("MacBook Air"))
}

// A refusal counts until the next prompt: a hundred tools of a reply without a lease ask once.
func TestTypedToolsAskOnce(t *testing.T) {
	hub := newTypedHub()
	a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
	a.open(t)
	b.open(t)
	a.offline()
	hub.pass(time.Minute)
	a.goes(t, "offline")
	b.goes(t, "at the same time")
	a.net.SetState(contract.ConnReady)
	for range 100 {
		a.tool(t)
		time.Sleep(time.Millisecond)
	}
	if n := hub.requests(a.id); n != 1 {
		t.Fatalf("a hundred tools asked %d times", n)
	}
	a.answer(t, "done")
	b.answer(t, "done")
	b.rests(t)
	a.held(t, "next", wantOld("My PC"))
	if n := hub.requests(a.id); n != 2 {
		t.Fatalf("%d requests after the next prompt", n)
	}
}

// A tool of a reply whose lease never came asks for it, and the hub hears that the reply runs.
func TestTypedToolGetsALease(t *testing.T) {
	hub := newTypedHub()
	a := typedPC(t, hub, "dev_a", 0)
	a.open(t)
	var no atomic.Int32
	a.net.set(asking(func() error { no.Add(1); return contract.NewError(contract.CodeInternal, "no") }))
	a.goes(t, "go")
	a.until(t, "the prompt asks again behind its hook", func() bool { return no.Load() == 2 }) // else that one gets the lease, and not the tool
	a.net.set(nil)
	if !hub.free() {
		t.Fatal("a lease from nowhere")
	}
	a.tool(t)
	a.until(t, "the hub hears it", func() bool { return hub.answering() == a.id && slices.Contains(a.sent(), "running") })
	a.answer(t, "ok")
	a.rests(t)
}

// A tool that comes while the question before it is just failing asks for itself: it can be the last one of the reply.
func TestTypedToolBesideAQuestionThatFails(t *testing.T) {
	hub := newTypedHub()
	a := typedPC(t, hub, "dev_a", 0)
	a.open(t)
	var n atomic.Int32
	asked, fails := make(chan struct{}), make(chan struct{})
	a.net.set(asking(func() error {
		switch n.Add(1) {
		case 1:
			return contract.NewError(contract.CodeInternal, "no")
		case 2:
			close(asked)
			<-fails
			return contract.NewError(contract.CodeInternal, "no")
		}
		return nil
	}))
	a.goes(t, "go")
	<-asked
	a.tool(t)
	close(fails)
	a.until(t, "the hub hears it", func() bool { return hub.answering() == a.id && slices.Contains(a.sent(), "running") })
	if n := hub.requests(a.id); n != 1 {
		t.Fatalf("the hub took %d questions", n)
	}
	a.answer(t, "ok")
	a.rests(t)
}

// A hub that fails holds no prompt back.
func TestTypedHubFails(t *testing.T) {
	hub := newTypedHub()
	a := typedPC(t, hub, "dev_a", 0)
	a.open(t)
	for _, code := range []contract.ErrorCode{contract.CodeInternal, contract.CodeUnavailable, contract.CodeRateLimited, contract.CodeNotFound} {
		a.net.set(refused(code))
		a.goes(t, string(code))
		a.answer(t, "ok")
	}
	a.net.set(nil)
	a.goes(t, "again")
	a.answer(t, "ok")
	a.rests(t)
}

// The hub answers when the hook waits no longer. The reply that runs by then has the lease all the same, and when none runs
// it goes back: nobody is held back by a lease that its computer knows nothing of.
func TestTypedGrantComesLate(t *testing.T) {
	for name, runs := range map[string]bool{"a reply runs": true, "the reply is over": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hub := newTypedHub()
			a := typedPC(t, hub, "dev_a", 0)
			a.fastPath()
			a.open(t)
			comes := make(chan struct{})
			a.net.set(asking(func() error { <-comes; return nil }))
			a.within(t, time.Second, func() { a.goes(t, "go") })
			if !runs {
				a.answer(t, "ok")
			}
			time.Sleep(time.Second)
			close(comes)
			a.until(t, "the hub grants it", func() bool { hub.mu.Lock(); defer hub.mu.Unlock(); return hub.epoch == 1 })
			if runs {
				a.until(t, "the hub hears that the reply runs", func() bool { return hub.answering() == a.id && slices.Contains(a.sent(), "running") })
				a.answer(t, "ok")
			}
			a.rests(t)
			if n := count(a.sent(), "ask"); n != 1 {
				t.Fatalf("%d requests for one reply", n)
			}
		})
	}
}

// A hub that is only slow lets a prompt through, but not one of a window that this computer itself knows to be old: the newer
// messages come all the same. What the hub grants later goes back, and sent again the message goes through.
func TestTypedSlowHub(t *testing.T) {
	for name, holds := range map[string]bool{"an old window": true, "a window with every word": false, "no time to compare": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, b := oldTerminal(t)
			switch name {
			case "a window with every word":
				a.close(t)
				a.until(t, "in place", func() bool { return a.text() == b.hub.text() })
				a.open(t)
			case "no time to compare":
				a.state.set(func(s *typedState) { s.compare = time.Hour })
			}
			a.fastPath()
			comes := make(chan struct{})
			a.net.set(asking(func() error { <-comes; return nil }))
			if holds {
				a.within(t, time.Second, func() { a.held(t, "me", wantOld("My PC")) })
				close(comes)
				a.until(t, "the late grant goes back", func() bool { return slices.Contains(a.sent(), "release") && a.hub.free() })
				b.goes(t, "on b")
				b.answer(t, "ok")
				b.rests(t)
			} else {
				defer close(comes)
			}
			a.within(t, 2*time.Second, func() { a.goes(t, "me") })
		})
	}
}

// The registration at a start is lost on the way: a prompt registers its session once more and has its lease, and so does a
// connection that comes back.
func TestTypedRegistrationIsLost(t *testing.T) {
	a := typedPC(t, newTypedHub(), "dev_a", 0)
	a.state.set(func(s *typedState) { s.unlisted = true })
	var lost atomic.Bool
	a.net.set(func(m contract.Message) error {
		if _, ok := m.(*contract.SessionRegisterMsg); ok {
			lost.Store(true)
			return contract.NewError(contract.CodeUnavailable, "the line broke")
		}
		return nil
	})
	a.begins(t)
	a.does(t, "idle")
	a.hook(t, "SessionStart", map[string]any{"source": "startup"})
	a.until(t, "it is lost", lost.Load)
	a.net.set(nil)
	a.goes(t, "one")
	if got := a.hub.answering(); got != a.id {
		t.Fatalf("the reply runs on %q", got)
	}
	a.answer(t, "ok")
	a.rests(t)

	b := typedPC(t, newTypedHub(), "dev_b", 0)
	b.state.set(func(s *typedState) { s.unlisted = true })
	b.offline()
	b.open(t)
	b.until(t, "it was tried without a connection", func() bool { b.h.qmu.Lock(); defer b.h.qmu.Unlock(); return len(b.h.queues) == 0 })
	b.online()
	b.until(t, "the hub knows the session", b.hub.knows)
}

// On a line that is there and brings nothing back a start and a prompt say what this computer knows, once, and no tool waits.
func TestTypedDeadLine(t *testing.T) {
	a, _ := oldTerminal(t)
	a.fastPath()
	a.term.exit()
	dead := make(chan struct{})
	defer close(dead)
	a.net.set(func(contract.Message) error { <-dead; return nil })
	a.begins(t)
	a.does(t, "idle")
	a.within(t, time.Second, func() {
		if out := a.hook(t, "SessionStart", map[string]any{"source": "resume"}); out != noticeJSON(wantOpenAgain("My PC")) {
			t.Errorf("the start shows %q", out)
		}
	})
	a.within(t, time.Second, func() { a.held(t, "x", wantOld("My PC")) })
	a.within(t, time.Second, func() { a.goes(t, "x") })
	a.within(t, 0, func() { a.tool(t) })
	a.within(t, 0, func() { a.answer(t, "ok") })
}

// A lease that comes when its hook just stopped waiting is watched like any other: its reply rests, and it goes back.
func TestTypedLeaseForNobody(t *testing.T) {
	a := typedPC(t, newTypedHub(), "dev_a", 0)
	a.open(t)
	if _, err := a.eng.AskLease(t.Context(), testSID, contract.RunnerTUI, "tui_prompt", false); err != nil {
		t.Fatal(err)
	}
	a.rests(t)
}

// /exit in an old terminal and open again within 300 ms: at the latest the second try has the new words.
func TestTypedExitAndOpenAgain(t *testing.T) {
	a, b := oldTerminal(t)
	a.h.pollEvery = 100 * time.Millisecond // as the daemon looks
	for i := range 10 {
		tries := 0
		for has := false; !has; tries++ {
			a.hook(t, "SessionEnd", map[string]any{"reason": "prompt_input_exit"})
			time.Sleep(50 * time.Millisecond) // claude takes a moment to end
			a.term.exit()
			time.Sleep(250 * time.Millisecond)
			before := a.text() == a.hub.text()
			out := a.open(t)
			has = out == ""
			if after := a.text() == a.hub.text(); before && !has || has && !after { // they can come while it opens
				t.Fatalf("round %d: it has the words before %v and after %v, and shows %q", i, before, after, out)
			}
		}
		if tries > 2 {
			t.Fatalf("round %d: the words came at try %d", i, tries)
		}
		a.goes(t, fmt.Sprintf("a%d", i))
		a.answer(t, "ok")
		a.rests(t)
		b.close(t)
		b.until(t, "in place", func() bool { return b.text() == b.hub.text() })
		b.open(t)
		b.goes(t, fmt.Sprintf("b%d", i))
		b.answer(t, "ok")
		b.rests(t)
	}
}

// Nobody reads a text under a prompt that nobody typed, and a loop would end without a word: it goes through without a
// lease, and what a person sends after it is held back once all the same. In a terminal with every word it is like any other.
func TestTypedPromptsThatNobodySendsAgain(t *testing.T) {
	a, b := oldTerminal(t)
	passes := func(c *computer, source string) {
		t.Helper()
		if out := c.promptBy(t, source, "check"); out != "" {
			t.Fatalf("%s: %q", source, out)
		}
	}
	for _, source := range []string{"loop_wakeup", "schedule_wakeup", "poll_event", "system", "loop_wakeup"} {
		passes(a, source)
		asked := a.hub.requests(a.id)
		a.tool(t)
		time.Sleep(5 * a.h.pollEvery)
		if n := a.hub.requests(a.id); n != asked {
			t.Fatalf("a tool of %s asked for a lease", source)
		}
		a.until(t, "no lease stays", a.hub.free)
		a.answer(t, "all is well")
	}
	slow := make(chan struct{})
	a.net.set(func(m contract.Message) error {
		if _, ok := m.(*contract.LeaseReleaseMsg); ok {
			<-slow
		}
		return nil
	})
	passes(a, "loop_wakeup") // it is over before its lease is back
	a.answer(t, "all is well")
	time.Sleep(20 * a.h.pollEvery)
	a.net.set(nil)
	close(slow)
	a.until(t, "no lease stays", a.hub.free)
	b.goes(t, "a long one")
	passes(a, "loop_wakeup")
	a.answer(t, "all is well")
	if got := a.sent(); slices.Contains(got, "running") || slices.Contains(got, "idle") {
		t.Fatalf("the hub heard of a reply that has no lease: %v", got)
	}
	a.held(t, "me", wantRunning("My PC"))
	b.answer(t, "done")
	b.rests(t)
	a.held(t, "me", wantOld("My PC"))
	passes(a, "loop_wakeup")
	a.answer(t, "all is well")
	a.goes(t, "me")
	a.until(t, "no lease stays", a.hub.free)

	passes(b, "loop_wakeup")
	if got := b.hub.answering(); got != b.id {
		t.Fatalf("the reply runs on %q", got)
	}
}

// Sent again means a moment after the text came first. However fast somebody sends, that moment passes.
func TestTypedFasterThanASecond(t *testing.T) {
	a, _ := oldTerminal(t)
	a.h.again = contract.HookAgainMs * time.Millisecond
	a.held(t, "x", wantOld("My PC"))
	heard := time.Now()
	for tries := 1; ; tries++ {
		time.Sleep(a.h.again * 2 / 5)
		sent := time.Now()
		out := a.prompt(t, "x")
		if out == "" {
			if tries == 1 && time.Since(heard) < a.h.again {
				t.Fatal("it went through at once")
			}
			return
		}
		if sent.Sub(heard) >= a.h.again {
			t.Fatalf("%v after the first text the message is held back again", sent.Sub(heard))
		}
	}
}

// The other computer answers again and again: each reason holds the same person back once, and then he goes on.
func TestTypedEachReasonOnce(t *testing.T) {
	a, b := oldTerminal(t)
	b.goes(t, "a long one")
	a.held(t, "me", wantRunning("My PC"))
	b.answer(t, "done")
	b.rests(t)
	a.held(t, "me", wantOld("My PC"))
	for i := range 3 {
		b.goes(t, fmt.Sprintf("b%d", i))
		a.goes(t, "me")
		b.answer(t, "done")
		b.rests(t)
		a.goes(t, "me")
		a.until(t, "no lease stays", a.hub.free)
	}
}

// The lid closes in a reply on the other computer, and it wakes and goes on: two texts, and then the message goes through.
func TestTypedLidClosesElsewhere(t *testing.T) {
	hub := newTypedHub()
	a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
	a.open(t)
	b.open(t)
	a.goes(t, "a long one")
	b.held(t, "me", wantRunning("MacBook Air"))
	a.offline()
	hub.pass(10 * time.Minute)
	b.held(t, "me", wantBehind("MacBook Air"))
	a.online()
	a.until(t, "the reply has a lease again", func() bool { return hub.answering() == a.id })
	b.goes(t, "me")
	a.answer(t, "done")
	a.rests(t)
	b.goes(t, "me") // it goes its own way
}

// Sent again after "behind", a message goes on without what is missing, as in any terminal: its reply has a lease, its words
// are the session's, and a reason that comes later is held back as the first one.
func TestTypedGoesOnWithoutTheRest(t *testing.T) {
	hub := newTypedHub()
	a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
	a.open(t)
	b.open(t)
	b.state.set(func(s *typedState) { s.failing = errors.New("the upload stops") })
	b.goes(t, "go")
	b.answer(t, "done")
	b.until(t, "the lease is back", hub.free)
	a.held(t, "me", wantBehind("My PC"))
	for range 2 {
		a.goes(t, "me")
		if got := hub.answering(); got != a.id {
			t.Fatalf("the reply runs on %q", got)
		}
		a.answer(t, "ok")
		a.rests(t)
	}
	b.state.set(func(s *typedState) { s.failing = nil })
	b.held(t, "more", wantOld("MacBook Air"))
	hub.mu.Lock()
	hub.behind = b.id
	hub.mu.Unlock()
	a.held(t, "me", wantBehind("My PC"))
}

// A program that starts a claude for each message has no window to close: what holds its session back is said once, and then
// its messages go through. After one that nothing held back it is said again.
func TestTypedAProgramForEachMessage(t *testing.T) {
	for _, entry := range []string{"sdk-cli", ""} {
		t.Run("in the list as "+entry, func(t *testing.T) {
			hub := newTypedHub()
			a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
			a.entry = entry
			b.open(t)
			b.goes(t, "a long one")
			message := func(send func()) {
				t.Helper()
				a.open(t)
				send()
				a.hook(t, "SessionEnd", map[string]any{"reason": "other"})
				a.term.exit()
				a.until(t, "its claude is gone", func() bool {
					a.h.mu.Lock()
					defer a.h.mu.Unlock()
					return a.h.sessions[testSID] == nil
				})
			}
			message(func() { a.held(t, "me", wantRunning("My PC")) })
			for range 10 {
				message(func() { a.goes(t, "me"); a.answer(t, "ok") })
			}
			if got := hub.answering(); got != b.id {
				t.Fatalf("the reply runs on %q", got)
			}
			b.answer(t, "done")
			b.rests(t)
			if err := a.write(hub.text()); err != nil { // the program's words became a session of their own
				t.Fatal(err)
			}
			message(func() { a.goes(t, "me"); a.answer(t, "ok"); a.rests(t) })
			b.close(t)
			b.until(t, "in place", func() bool { return b.text() == hub.text() })
			b.open(t)
			b.goes(t, "a long one")
			message(func() { a.held(t, "me", wantRunning("My PC")) })
		})
	}
}

// A claude that began before the newer conversation took the place of the file shows the old one, though the file has every
// word: its window is old, also while the hub is away. What it writes all the same becomes a session of its own.
func TestTypedWindowOlderThanItsFile(t *testing.T) {
	hub := newTypedHub()
	a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
	a.begins(t)
	first := a.term
	a.begins(t)
	time.Sleep(50 * time.Millisecond) // a system may tell the start of a process in hundredths of a second
	b.open(t)
	b.goes(t, "more on b")
	b.answer(t, "done on b")
	b.rests(t)
	a.until(t, "the newer conversation is in place", func() bool { return a.text() == hub.text() && !a.state.PlacedAt(testSID).IsZero() })
	for _, claude := range []*liveClaude{a.term, first} {
		a.term = claude
		if out := a.starts(t); out != noticeJSON(wantOpenAgain("My PC")) {
			t.Fatalf("the start shows %q", out)
		}
		a.held(t, "x", wantOld("My PC"))
		a.goes(t, "x")
		a.until(t, "no lease stays", hub.free)
		claude.exit()
		a.offline()
		hub.pass(time.Minute)
	}
	own := 0
	a.state.set(func(s *typedState) { own = s.ownWay })
	if own != 2 {
		t.Fatalf("the agent state heard %d times that the window goes its own way", own)
	}
}

// A claude that runs for long opens the session with /resume: it reads the file then. Of a claude whose start nobody knows
// nothing is said.
func TestTypedResumeInALongRunningClaude(t *testing.T) {
	hub := newTypedHub()
	a, b := typedPC(t, hub, "dev_a", 0), typedPC(t, hub, "dev_b", 0)
	other := map[string]any{"session_id": "0b9f1c5e-7d42-4a57-9a3e-1f2d3c4b5a69", "transcript_path": filepath.Join(a.e.home, "other.jsonl"), "source": "startup"}
	a.begins(t)
	a.hook(t, "SessionStart", other)
	b.open(t)
	b.goes(t, "more on b")
	b.answer(t, "done on b")
	b.rests(t)
	a.until(t, "the newer conversation is in place", func() bool { return a.text() == hub.text() && !a.state.PlacedAt(testSID).IsZero() })
	other["reason"] = "resume"
	a.hook(t, "SessionEnd", other)
	if out := a.starts(t); out != "" {
		t.Fatalf("the start shows %q", out)
	}
	a.goes(t, "x")
	if got := hub.answering(); got != a.id {
		t.Fatalf("the reply runs on %q", got)
	}
	if a.h.overtaken(testSID, time.Time{}) {
		t.Fatal("a window whose start nobody knows is taken for an old one")
	}
}

// Somebody can put this computer's clock right between a conversation that comes and a window that opens. So the start of a
// window has Go's own clock in it, as the time has at which the conversation came: they compare by what passed in between.
func TestTypedWindowBeginsByGosOwnClock(t *testing.T) {
	h := newHookRig(t).h
	h.mu.Lock()
	defer h.mu.Unlock()
	if at := h.openedLocked(int64(os.Getpid())); at.IsZero() || at == at.Round(0) {
		t.Fatalf("a window began at %v, by the wall clock alone", at)
	}
}

// A break that no sleep made: its first prompt waits a second at most for the connection, and the ones after it for nothing.
func TestTypedPromptInATunnel(t *testing.T) {
	hub := newTypedHub()
	a := typedPC(t, hub, "dev_a", 0)
	a.fastPath()
	a.open(t)
	for range 2 {
		a.offline()
		hub.pass(3 * time.Second)
		say := func(i int) {
			a.goes(t, fmt.Sprintf("prompt %d", i))
			a.answer(t, "ok")
		}
		a.within(t, time.Second, func() { say(0) })
		start := time.Now()
		for i := range 4 {
			say(1 + i)
		}
		if d := time.Since(start); d >= 4*time.Second { // also a slow computer is quicker than four that wait
			t.Fatalf("the four prompts after it took %v", d)
		}
		a.goes(t, "one more")
		a.online()
		a.until(t, "the reply has a lease", func() bool { return hub.answering() == a.id })
		a.answer(t, "ok")
		a.rests(t)
	}
}

// A terminal that goes its own way is held back by nothing, so it waits for nothing: not for a comparison that does not end,
// and not for a connection that comes back.
func TestTypedOwnWayWaitsForNothing(t *testing.T) {
	a, _ := oldTerminal(t)
	a.held(t, "me", wantOld("My PC"))
	a.goes(t, "me")
	a.answer(t, "ok")
	a.fastPath()
	a.state.set(func(s *typedState) { s.compare = time.Hour })
	a.within(t, time.Second, func() { a.goes(t, "a line on which nothing ends") })
	a.answer(t, "ok")
	a.offline()
	a.hub.pass(time.Hour)
	a.eng.Wake(true)
	a.within(t, time.Second, func() { a.goes(t, "good morning") })
}

// Two terminals of one session on one computer: the lease stays until the last reply ended, and each has its own word on
// what it sends again.
func TestTypedTwoTerminals(t *testing.T) {
	a, _ := oldTerminal(t)
	first := a.term
	a.held(t, "one", wantOld("My PC"))
	a.open(t)
	a.held(t, "one in the other", wantCloseBoth("My PC")+withoutThem)
	a.term = first
	a.goes(t, "one")
	a.answer(t, "ok")

	hub := newTypedHub()
	a = typedPC(t, hub, "dev_a", 0)
	a.open(t)
	first = a.term
	a.open(t)
	second := a.term
	a.goes(t, "in the second")
	a.term = first
	a.goes(t, "in the first")
	a.answer(t, "the first is done")
	time.Sleep(4 * a.h.rest)
	if got := hub.answering(); got != a.id {
		t.Fatalf("while the second one answers, the reply runs on %q", got)
	}
	a.close(t)
	time.Sleep(4 * a.h.rest)
	if got := hub.answering(); got != a.id {
		t.Fatalf("after the first one closed, the reply runs on %q", got)
	}
	a.term = second
	a.answer(t, "the second too")
	a.rests(t)
}

// ---- the rest of a reply ----

// The conversation goes up, then the session says idle, and after a rest its lease goes back. No file sync is asked, no
// terminal has to close, and SessionStart asked for nothing.
func TestTypedRest(t *testing.T) {
	hub := newTypedHub()
	a := typedPC(t, hub, "dev_a", 0)
	a.h.rest = 700 * time.Millisecond
	a.open(t)
	time.Sleep(10 * a.h.watchEvery)
	if n := hub.requests(a.id); n != 0 {
		t.Fatal("SessionStart asked for a lease")
	}
	a.goes(t, "one")
	a.answer(t, "ok")
	a.until(t, "idle", func() bool { return hub.answering() == "" })
	idle := time.Now()
	if hub.text() != a.text() {
		t.Fatal("it said idle before the conversation was up")
	}
	a.goes(t, "two") // within the rest: the same lease goes on
	time.Sleep(a.h.rest + 10*a.h.watchEvery)
	if e, held := a.lm.Held(testSID); !held || e != 1 || hub.answering() != a.id {
		t.Fatalf("%v after idle the second reply has epoch %d (%v)", time.Since(idle), e, held)
	}
	a.answer(t, "ok")
	a.until(t, "idle", func() bool { return hub.answering() == "" })
	idle = time.Now()
	a.rests(t)
	if d := time.Since(idle); d < a.h.rest/2 {
		t.Fatalf("the lease went back %v after idle", d)
	}
	got := a.replies()
	if want := []string{"ask", "running", "idle", "ask", "running", "idle", "release"}; !slices.Equal(got, want) {
		t.Fatalf("the hub heard %v, want %v", got, want)
	}
}

// A conversation that did not go up is said before the lease goes, and the release says it too.
func TestTypedRestWithoutAnUpload(t *testing.T) {
	hub := newTypedHub()
	a := typedPC(t, hub, "dev_a", 0)
	a.open(t)
	a.state.set(func(s *typedState) { s.failing = contract.NewError(contract.CodeUnavailable, "no") })
	a.goes(t, "one")
	a.answer(t, "ok")
	a.until(t, "the lease goes back", hub.free)
	got := a.sent()
	at := slices.Index(got, "release/behind")
	if at < 0 || !slices.Contains(got[slices.Index(got, "running"):at], "register/behind") {
		t.Fatalf("the hub heard %v", got)
	}
	a.state.set(func(s *typedState) { s.failing = nil })
	if err := hub.commit(a.id, a.text()); err != nil {
		t.Fatal(err)
	}
}

// A line that comes between the upload and the end of the rest goes up too, before the lease goes back.
func TestTypedLineAfterTheUpload(t *testing.T) {
	for name, closes := range map[string]bool{"in the rest": false, "and the window closes": true} {
		t.Run(name, func(t *testing.T) {
			a := typedPC(t, newTypedHub(), "dev_a", 0)
			if closes {
				a.h.rest = time.Minute
			}
			a.open(t)
			a.goes(t, "one")
			a.state.set(func(s *typedState) { s.uploaded = func() { a.says(t, "one line more") } })
			a.answer(t, "ok")
			a.until(t, "idle", func() bool { return a.hub.answering() == "" })
			if closes {
				a.close(t)
			}
			a.rests(t)
			if !strings.Contains(a.hub.text(), "one line more") {
				t.Fatal("the line is not up")
			}
		})
	}
}

// Replies that end without a Stop rest as well: their claude was killed, another hook of the person stopped the prompt, or a
// helper worked on after the last Stop.
func TestTypedRestWithoutAStop(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, a *computer){
		"killed": func(t *testing.T, a *computer) {
			a.goes(t, "one")
			a.term.exit()
		},
		"stopped by another hook": func(t *testing.T, a *computer) {
			if out := a.hook(t, "UserPromptSubmit", map[string]any{"prompt": "x", "source": "user"}); out != "" {
				t.Fatal(out)
			}
		},
		"a helper": func(t *testing.T, a *computer) {
			a.goes(t, "one")
			a.answer(t, "ok")
			a.rests(t)
			a.tool(t)
			a.until(t, "the helper has a lease", func() bool { return a.hub.answering() == a.id })
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := typedPC(t, newTypedHub(), "dev_a", 0)
			a.open(t)
			end(t, a)
			a.rests(t)
			if got := a.sent(); !slices.Contains(got, "idle") {
				t.Fatalf("the hub heard %v", got)
			}
		})
	}
}

// Claude works on a prompt before the first line of it is in the file: its list of live sessions says so.
func TestTypedLongThought(t *testing.T) {
	a := typedPC(t, newTypedHub(), "dev_a", 0)
	a.open(t)
	a.does(t, "busy")
	if out := a.hook(t, "UserPromptSubmit", map[string]any{"prompt": "x", "source": "user"}); out != "" {
		t.Fatal(out)
	}
	time.Sleep(6 * a.h.rest)
	if got := a.hub.answering(); got != a.id {
		t.Fatalf("the reply runs on %q", got)
	}
	a.does(t, "idle")
	a.rests(t)
}

// A prompt that crosses the release on the wire loses its lease and no word: the reply runs, and its next tool asks.
func TestTypedPromptCrossesTheRelease(t *testing.T) {
	hub := newTypedHub()
	a := typedPC(t, hub, "dev_a", 0)
	a.open(t)
	a.goes(t, "one")
	leaves, goesOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	a.net.set(func(m contract.Message) error {
		if _, ok := m.(*contract.LeaseReleaseMsg); ok {
			once.Do(func() { close(leaves); <-goesOn })
		}
		return nil
	})
	a.answer(t, "ok")
	<-leaves
	a.goes(t, "two")
	close(goesOn)
	a.until(t, "the lease is gone", func() bool { _, held := a.lm.Held(testSID); return !held })
	a.tool(t)
	a.until(t, "the reply has a lease again", func() bool { _, held := a.lm.Held(testSID); return held && hub.answering() == a.id })
	a.answer(t, "ok too")
	a.rests(t)
	for _, s := range []string{"one", "two", "ok too"} {
		if !strings.Contains(hub.text(), `"`+s+`"`) {
			t.Fatalf("%q is lost", s)
		}
	}
}

// Every end that the hub notes as behind ends again, by a registration that comes after it.
func TestTypedBehindEnds(t *testing.T) {
	is := func(hub *typedHub, who string) func() bool {
		return func() bool { hub.mu.Lock(); defer hub.mu.Unlock(); return hub.behind == who }
	}
	upload := func(t *testing.T, a *computer) { // a pass of the agent state, which needs no lease
		t.Helper()
		if err := a.hub.commit(a.id, a.text()); err != nil {
			t.Fatal(err)
		}
	}
	for name, cut := range map[string]func(t *testing.T, a *computer){
		"claude ended, then the connection": func(t *testing.T, a *computer) {
			a.says(t, "half")
			a.net.set(func(m contract.Message) error {
				if _, ok := m.(*contract.LeaseReleaseMsg); ok {
					a.net.SetState(contract.ConnDisconnected)
				}
				return nil
			})
			a.close(t)
			upload(t, a)
			a.offline()
			a.hub.pass(2 * time.Minute)
			a.net.set(nil)
			a.online()
		},
		"the lease ran out on an open connection": func(t *testing.T, a *computer) {
			a.says(t, "half")
			upload(t, a)
			a.hub.pass(2 * time.Minute)
			a.hub.mu.Lock()
			a.hub.expireLocked()
			a.hub.mu.Unlock()
			_, _ = a.net.Deliver(t.Context(), &contract.LeaseLostMsg{SessionID: testSID, Epoch: 1})
		},
		"the release said it": func(t *testing.T, a *computer) {
			a.state.set(func(s *typedState) { s.failing = contract.NewError(contract.CodeUnavailable, "no") })
			a.answer(t, "ok")
			a.until(t, "behind", is(a.hub, a.id))
			a.state.set(func(s *typedState) { s.failing = nil })
			a.hub.mu.Lock() // the words are there, and the mark is what is left
			a.hub.stored, a.hub.version = a.text(), a.hub.version+1
			a.hub.mu.Unlock()
			a.offline()
			a.close(t)
			a.online()
		},
	} {
		t.Run(name, func(t *testing.T) {
			hub := newTypedHub()
			a := typedPC(t, hub, "dev_a", 0)
			a.open(t)
			a.goes(t, "one")
			cut(t, a)
			a.until(t, "behind ends", is(hub, ""))
		})
	}
}
