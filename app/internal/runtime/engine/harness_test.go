package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/leases"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

var t0 = time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)

const (
	devID   = "dev_01laptop"
	spaceID = "spc_A"
	sidA    = "0198c0de-0000-7000-8000-00000000000a"
	sidB    = "0198c0de-0000-7000-8000-00000000000b"
	waitMax = 30 * time.Second // a busy test machine can stand still for some seconds
)

// tAdapter is fakes.Adapter with race-free turn-state and transcript tables.
type tAdapter struct {
	*fakes.Adapter
	mu    sync.Mutex
	turns map[string]contract.TurnState
	files map[string]string
	tail  []contract.CanonicalEventInput
	// prompted are the session ids ContinuationPrompt was called with.
	prompted []string
}

func (a *tAdapter) ContinuationPrompt(ctx context.Context, sid string, c contract.Continuation) string {
	a.mu.Lock()
	a.prompted = append(a.prompted, sid)
	a.mu.Unlock()
	return a.Adapter.ContinuationPrompt(ctx, sid, c)
}

func (a *tAdapter) promptedFor() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.prompted...)
}

// setTranscript gives sid a transcript file whose Tail yields evs.
func (a *tAdapter) setTranscript(t *testing.T, sid string, evs ...contract.CanonicalEventInput) {
	t.Helper()
	path := filepath.Join(t.TempDir(), sid+".jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.files[sid] = path
	a.tail = evs
	a.mu.Unlock()
}

// midReply gives sid a conversation that has the message text, whose reply did not end there.
func (a *tAdapter) midReply(t *testing.T, sid, text string) {
	t.Helper()
	a.setTranscript(t, sid, userEvent(t, "u1", text))
	a.setTurn(sid, contract.TurnMidTurn)
}

func (a *tAdapter) Locate(ctx context.Context, sid string) (contract.SessionFiles, error) {
	a.mu.Lock()
	p, ok := a.files[sid]
	a.mu.Unlock()
	if ok {
		return contract.SessionFiles{Transcript: p}, nil
	}
	return a.Adapter.Locate(ctx, sid)
}

func (a *tAdapter) Tail(r io.ReaderAt, size int64, cp contract.TailCheckpoint) (contract.TailResult, error) {
	a.mu.Lock()
	evs := a.tail
	a.mu.Unlock()
	if evs == nil {
		return a.Adapter.Tail(r, size, cp)
	}
	cp.Offset = size
	return contract.TailResult{Events: evs, Checkpoint: cp}, nil
}

func (a *tAdapter) TurnState(_ context.Context, sid string) (contract.TurnState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.turns[sid]; ok {
		return s, nil
	}
	return contract.TurnUnknown, nil
}

func (a *tAdapter) setTurn(sid string, ts contract.TurnState) {
	a.mu.Lock()
	a.turns[sid] = ts
	a.mu.Unlock()
}

type harness struct {
	t       *testing.T
	clk     *fakes.Clock
	r       *testrouter.Router
	leases  *leases.Manager
	sink    *events.Sink
	syncer  *fakes.Syncer
	agent   *fakes.AgentState
	adapter *tAdapter
	e       *Engine
	root    string
	state   string

	mu        sync.Mutex
	custom    map[string]func(contract.Message) (any, error)
	resumable map[string]bool
	agents    []*fakes.ACPAgent
	procs     []*fakes.Process
	script    func(p *fakes.Process) // replaces the fake ACP agent when set
	stop      func()                 // stops the engine and the lease manager; idempotent
}

// modesOf is a Deps.RemoteModes that returns list each time.
func modesOf(list ...string) func() []string { return func() []string { return list } }

func newHarness(t *testing.T, mod ...func(*Deps)) *harness {
	t.Helper()
	h := &harness{t: t, clk: fakes.NewClock(t0), r: testrouter.New(), syncer: fakes.NewSyncer(), agent: fakes.NewAgentState(),
		adapter: &tAdapter{Adapter: fakes.NewAdapter(), turns: map[string]contract.TurnState{}, files: map[string]string{}}, root: t.TempDir(), state: t.TempDir(),
		custom: map[string]func(contract.Message) (any, error){}, resumable: map[string]bool{}}
	h.r.SetRespond(h.respond)
	// leases.json's folder is removed here, not by t.TempDir: a release still waiting for its ack when
	// waitReleases gives up (below) writes leases.json later, and t.TempDir's removal then failed the
	// test ("directory not empty", CI run 50433871833). Registered before the harness's cleanup, so it
	// runs after it.
	leasesDir, err := os.MkdirTemp("", "engine-leases-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(leasesDir) })
	h.leases = leases.New(leases.Config{Router: h.r, Clock: h.clk, Mono: func() time.Duration { return h.clk.Now().Sub(t0) }, StateDir: leasesDir})
	// What a cut kept from the router is said again after a pause by the real clock, as on a device: the pretended one stands still
	// while a test waits, and the word that waits would hold every later one of its session up.
	h.sink = events.New(events.Config{Router: h.r, Leases: h.leases, Keys: &fakeKeys{}})
	h.adapter.SpawnFunc = h.spawn
	d := Deps{Role: contract.DeviceLaptop, Version: "0.1.0", DeviceID: func() string { return devID }, Router: h.r, Leases: h.leases,
		Events: h.sink, Syncer: h.syncer, Agent: h.agent, Adapter: h.adapter, Clock: h.clk, StateDir: h.state,
		Spaces: func() []contract.LocalSpace {
			return []contract.LocalSpace{{SpaceID: spaceID, Path: h.root, Name: "A"}}
		}}
	for _, m := range mod {
		m(&d)
	}
	h.e = New(d)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	go func() { h.e.Run(ctx); done <- struct{}{} }()
	go func() { h.leases.Run(ctx); done <- struct{}{} }()
	for h.e.runCtx() != ctx {
		time.Sleep(time.Millisecond)
	}
	var stopOnce sync.Once
	h.stop = func() {
		stopOnce.Do(func() {
			cancel()
			<-done
			<-done
		})
	}
	t.Cleanup(func() {
		h.stop()
		h.waitReleases()
		h.mu.Lock()
		procs := h.procs
		h.mu.Unlock()
		for _, p := range procs {
			p.Exit(nil)
		}
	})
	return h
}

// waitCreate waits until this device is done with a session.create: only then it takes the same request again, and until
// then it writes below the state dir.
func (h *harness) waitCreate(requestID string) {
	h.t.Helper()
	for end := time.Now().Add(waitMax); h.e.creatingNow(requestID); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			h.t.Fatalf("create %s still runs; sent: %s", requestID, h.summary())
		}
	}
}

// waitReleases lets creates and releases still in flight finish (records written, lease.release acked, leases.json
// written) before the temp dirs go; one stuck on its retry timer is left after a second.
func (h *harness) waitReleases() {
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		h.e.mu.Lock()
		creating := len(h.e.creating)
		h.e.mu.Unlock()
		if creating == 0 {
			break
		}
	}
	h.e.mu.Lock()
	sessions := make([]*session, 0, len(h.e.sessions))
	for _, s := range h.e.sessions {
		sessions = append(sessions, s)
	}
	h.e.mu.Unlock()
	deadline := time.After(time.Second)
	for _, s := range sessions {
		s.mu.Lock()
		releasing := s.phase == phaseReleasing
		s.mu.Unlock()
		if !releasing {
			continue
		}
		select {
		case <-s.done:
		case <-deadline:
			return
		}
	}
}

func (h *harness) spawn(_ context.Context, opts contract.SpawnOptions) (contract.AgentProcess, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := fakes.NewProcess(4000 + len(h.procs))
	h.procs = append(h.procs, p)
	if h.script != nil {
		h.script(p)
		return &talkative{Process: p}, nil
	}
	a := fakes.NewACPAgent(p)
	for sid := range h.resumable {
		a.AddSession(sid, opts.Cwd)
	}
	h.agents = append(h.agents, a)
	return &talkative{Process: p}, nil
}

// talkative is an agent that sends its commands a moment after every session/resume that worked, as
// claude-agent-acp 0.118.1 does (agents.md §2.4): nobody asked for them, and no reply goes on yet.
type talkative struct {
	*fakes.Process
	mu      sync.Mutex
	resumes map[string]string // the open session/resume requests: id to session
	out     sync.Once
	stdout  io.ReadCloser
}

func (p *talkative) Stdin() io.WriteCloser { return talkativeIn{p.Process.Stdin(), p} }

type talkativeIn struct {
	io.WriteCloser
	p *talkative
}

func (w talkativeIn) Write(b []byte) (int, error) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			SessionID string `json:"sessionId"`
		} `json:"params"`
	}
	if json.Unmarshal(b, &m) == nil && m.Method == "session/resume" {
		w.p.mu.Lock()
		if w.p.resumes == nil {
			w.p.resumes = map[string]string{}
		}
		w.p.resumes[string(m.ID)] = m.Params.SessionID
		w.p.mu.Unlock()
	}
	return w.WriteCloser.Write(b)
}

func (p *talkative) Stdout() io.ReadCloser {
	p.out.Do(func() {
		r, w := io.Pipe()
		p.stdout = r
		go func() {
			in := bufio.NewReader(p.Process.Stdout())
			for {
				line, err := in.ReadBytes('\n')
				if len(line) > 0 {
					if _, werr := w.Write(line); werr != nil {
						return
					}
					p.answered(line)
				}
				if err != nil {
					_ = w.CloseWithError(err)
					return
				}
			}
		}()
	})
	return p.stdout
}

// answered sends the commands when line answers a session/resume.
func (p *talkative) answered(line []byte) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(line, &m) != nil || m.Method != "" || m.Result == nil {
		return
	}
	p.mu.Lock()
	sid, ok := p.resumes[string(m.ID)]
	delete(p.resumes, string(m.ID))
	p.mu.Unlock()
	if !ok {
		return
	}
	go func() {
		time.Sleep(5 * time.Millisecond) // the adapter reads its commands first
		(&scripted{p: p.Process}).update(sid, map[string]any{"sessionUpdate": "available_commands_update",
			"availableCommands": []map[string]any{{"name": "compact", "description": "Compact the conversation"}}})
	}()
}

func (h *harness) proc(i int) *fakes.Process {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.procs[i]
}

func (h *harness) acpAgent(i int) *fakes.ACPAgent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.agents[i]
}

func (h *harness) spawns() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.procs)
}

func (h *harness) respond(msg contract.Message) (any, error) {
	h.mu.Lock()
	fn := h.custom[msg.MsgType()]
	h.mu.Unlock()
	if fn != nil {
		return fn(msg)
	}
	switch m := msg.(type) {
	case *contract.LeaseRenewMsg:
		res := contract.LeaseRenewResult{Leases: []contract.LeaseRenewal{}}
		for _, l := range m.Leases {
			exp := h.clk.Now().Add(60 * time.Second).UnixMilli()
			res.Leases = append(res.Leases, contract.LeaseRenewal{SessionID: l.SessionID, Epoch: l.Epoch, OK: true, ExpiresAt: &exp})
		}
		return res, nil
	case *contract.SessionRegisterMsg:
		return contract.SessionRegisterResult{SessionID: m.Session.SessionID}, nil
	case *contract.SessionTrustNeededMsg:
		return contract.SessionTrustNeededResult{Paused: true}, nil
	}
	return nil, nil
}

// on replaces the reply to one message type.
func (h *harness) on(typ string, fn func(contract.Message) (any, error)) {
	h.mu.Lock()
	h.custom[typ] = fn
	h.mu.Unlock()
}

func (h *harness) setResumable(sid string) {
	h.mu.Lock()
	h.resumable[sid] = true
	h.mu.Unlock()
}

func (h *harness) deliver(msg contract.Message) (any, error) {
	h.t.Helper()
	return h.r.Deliver(context.Background(), msg)
}

func (h *harness) mustAck(msg contract.Message) any {
	h.t.Helper()
	res, err := h.deliver(msg)
	if err != nil {
		h.t.Fatalf("%s: %v", msg.MsgType(), err)
	}
	return res
}

func (h *harness) lease(sid string, epoch int64, kind contract.RunnerKind) contract.Lease {
	now := h.clk.Now().UnixMilli()
	return contract.Lease{SessionID: sid, HolderDeviceID: devID, Epoch: epoch, Kind: kind, Status: contract.LeaseGranted, GrantedAt: now, ExpiresAt: now + 60_000}
}

// grantMsg builds lease.granted for a session in <root>/proj.
func (h *harness) grantMsg(sid string, epoch int64, opts ...func(*contract.LeaseGrantedMsg)) *contract.LeaseGrantedMsg {
	m := &contract.LeaseGrantedMsg{Lease: h.lease(sid, epoch, contract.RunnerACP), Reason: contract.GrantPrompt,
		Session: contract.SessionSummary{SessionID: sid, Agent: "claude", SpaceID: spaceID, Cwd: "proj"}}
	for _, o := range opts {
		o(m)
	}
	return m
}

// grant delivers lease.granted for an existing, resumable session.
func (h *harness) grant(sid string, epoch int64, opts ...func(*contract.LeaseGrantedMsg)) *contract.LeaseGrantedMsg {
	h.t.Helper()
	h.setResumable(sid)
	m := h.grantMsg(sid, epoch, opts...)
	if res := h.mustAck(m); res != nil {
		h.t.Fatalf("lease.granted ack carries %v", res)
	}
	return m
}

// ready grants sid and waits until the session reported idle under that epoch.
func (h *harness) ready(sid string, epoch int64, opts ...func(*contract.LeaseGrantedMsg)) {
	h.t.Helper()
	h.grant(sid, epoch, opts...)
	h.waitFor("session.state idle under the new epoch", func([]contract.Message) bool {
		s := h.states(sid)
		return len(s) > 0 && s[len(s)-1].State == contract.HolderIdle && s[len(s)-1].Epoch == epoch
	})
}

func (h *harness) prompt(sid string, epoch int64, promptID, text string) (*wsclient.Deferred, error) {
	res, err := h.deliver(&contract.SessionPromptMsg{SessionID: sid, Epoch: epoch, Prompt: contract.QueuedPrompt{PromptID: promptID,
		Content: []contract.PromptContentBlock{contract.TextBlock(text)}, From: contract.PromptSource{Kind: "web_session", ID: "ws_1"}, QueuedAt: h.clk.Now().UnixMilli(), State: "delivering"}})
	if err != nil {
		return nil, err
	}
	d, _ := res.(*wsclient.Deferred)
	return d, nil
}

// mustPrompt delivers a prompt and waits for its ack (session/prompt written).
func (h *harness) mustPrompt(sid string, epoch int64, promptID, text string) {
	h.t.Helper()
	d, err := h.prompt(sid, epoch, promptID, text)
	if err != nil {
		h.t.Fatalf("session.prompt: %v", err)
	}
	if d == nil {
		h.t.Fatal("session.prompt acked without a deferred")
	}
	ctx, cancel := context.WithTimeout(context.Background(), waitMax)
	defer cancel()
	if _, err := d.Wait(ctx); err != nil {
		h.t.Fatalf("session.prompt ack: %v", err)
	}
}

// waitFor waits until cond holds for the recorded messages (real time).
func (h *harness) waitFor(what string, cond func([]contract.Message) bool) {
	h.t.Helper()
	if !h.r.WaitFor(waitMax, cond) {
		h.t.Fatalf("timed out waiting for %s; sent: %s", what, h.summary())
	}
}

func (h *harness) summary() string {
	var out []string
	for _, m := range h.r.Sent() {
		s := m.MsgType()
		if ev, ok := m.(*contract.SessionEventsMsg); ok {
			for _, e := range ev.Events {
				s += " " + e.EventKey
			}
		}
		if st, ok := m.(*contract.SessionStateMsg); ok {
			s += " " + string(st.State)
		}
		out = append(out, s)
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// advanceUntil moves the fake clock in steps until cond holds; it fails after max fake time. There it stops the clock and
// waits in real time: a step takes about 2 ms, which is not enough for a slow machine to do all that was due.
func (h *harness) advanceUntil(what string, step, max time.Duration, cond func() bool) time.Duration {
	h.t.Helper()
	start, began, steps := h.clk.Now(), time.Now(), 0
	realEnd := began.Add(20 * time.Second)
	for {
		for i := 0; i < 20; i++ {
			if cond() {
				return h.clk.Now().Sub(start)
			}
			time.Sleep(100 * time.Microsecond)
		}
		if h.clk.Now().Sub(start) >= max || time.Now().After(realEnd) {
			break
		}
		h.clk.Advance(step)
		steps++
	}
	// A machine that needed over 10 ms a step was behind the clock all the time: what set its timer late never saw it end. There,
	// and only there, the clock goes on for as long again, with 20 ms a step.
	slow := time.Since(began) > time.Duration(steps)*10*time.Millisecond
	for i, end := 1, time.Now().Add(waitMax); time.Now().Before(end); i++ {
		if cond() {
			return h.clk.Now().Sub(start)
		}
		if slow && i%20 == 0 && h.clk.Now().Sub(start) < 2*max {
			h.clk.Advance(step)
		}
		time.Sleep(time.Millisecond)
	}
	h.t.Fatalf("%s: not reached after %v fake; sent: %s", what, h.clk.Now().Sub(start), h.summary())
	return 0
}

// advanceWithin moves the fake clock in steps until cond holds, which must happen from `from` to
// `to` after start. At `to` it stops the clock and waits in real time: advanceUntil moves on after
// about 2 ms, so on a slow machine an event due at `to` could be seen only steps later.
func (h *harness) advanceWithin(what string, start time.Time, step, from, to time.Duration, cond func() bool) {
	h.t.Helper()
	for {
		for i := 0; i < 20; i++ {
			if cond() {
				if d := h.clk.Now().Sub(start); d < from {
					h.t.Fatalf("%s after %v, before %v", what, d, from)
				}
				return
			}
			time.Sleep(100 * time.Microsecond)
		}
		d := h.clk.Now().Sub(start)
		if d >= to {
			break
		}
		h.clk.Advance(min(step, to-d))
	}
	h.waitFor(what+" by "+to.String(), func([]contract.Message) bool { return cond() })
}

// advance moves the fake clock by total in steps, letting goroutines run between steps.
func (h *harness) advance(total, step time.Duration) {
	for d := time.Duration(0); d < total; d += step {
		h.clk.Advance(step)
		time.Sleep(300 * time.Microsecond)
	}
}

// settle gives goroutines time to react without moving the clock.
func settle() { time.Sleep(30 * time.Millisecond) }

func (h *harness) events(sid string) []contract.CanonicalEventInput {
	var out []contract.CanonicalEventInput
	for _, m := range testrouter.OfType[*contract.SessionEventsMsg](h.r) {
		if m.SessionID == sid {
			out = append(out, m.Events...)
		}
	}
	return out
}

func (h *harness) eventsOf(sid string, typ contract.EventType) []contract.CanonicalEventInput {
	var out []contract.CanonicalEventInput
	for _, ev := range h.events(sid) {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func (h *harness) hasEvent(sid string, typ contract.EventType, match func(contract.EventData) bool) bool {
	for _, ev := range h.eventsOf(sid, typ) {
		d, err := ev.DecodeData()
		if err == nil && (match == nil || match(d)) {
			return true
		}
	}
	return false
}

func (h *harness) waitEvent(sid string, typ contract.EventType, match func(contract.EventData) bool) {
	h.t.Helper()
	h.waitFor(string(typ), func([]contract.Message) bool { return h.hasEvent(sid, typ, match) })
}

func (h *harness) states(sid string) []contract.SessionStateMsg {
	var out []contract.SessionStateMsg
	for _, m := range testrouter.OfType[*contract.SessionStateMsg](h.r) {
		if m.SessionID == sid {
			out = append(out, *m)
		}
	}
	return out
}

func (h *harness) waitState(sid string, st contract.HolderState) {
	h.t.Helper()
	h.waitFor("session.state "+string(st), func([]contract.Message) bool {
		s := h.states(sid)
		return len(s) > 0 && s[len(s)-1].State == st
	})
}

func (h *harness) releases(sid string) []*contract.LeaseReleaseMsg {
	var out []*contract.LeaseReleaseMsg
	for _, m := range testrouter.OfType[*contract.LeaseReleaseMsg](h.r) {
		if m.SessionID == sid {
			out = append(out, m)
		}
	}
	return out
}

func (h *harness) waitRelease(sid string) *contract.LeaseReleaseMsg {
	h.t.Helper()
	h.waitFor("lease.release "+sid, func([]contract.Message) bool { return len(h.releases(sid)) > 0 })
	return h.releases(sid)[0]
}

func (h *harness) waitGone(sid string) {
	h.t.Helper()
	deadline := time.Now().Add(waitMax)
	for h.e.session(sid) != nil {
		if time.Now().After(deadline) {
			h.t.Fatalf("session %s still running; sent: %s", sid, h.summary())
		}
		time.Sleep(time.Millisecond)
	}
}

func (h *harness) received(i int, method string) int {
	return countOf(h.acpAgent(i).Received(), method)
}

func countOf(list []string, s string) int {
	n := 0
	for _, v := range list {
		if v == s {
			n++
		}
	}
	return n
}

func (h *harness) agentCalls(method string) []fakes.AgentCall {
	var out []fakes.AgentCall
	for _, c := range h.agent.Calls() {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func (h *harness) cwd() string { return filepath.Join(h.root, "proj") }

// waitDone closes when p exited.
func waitDone(p *fakes.Process) <-chan struct{} {
	ch := make(chan struct{})
	go func() { _ = p.Wait(); close(ch) }()
	return ch
}

func decode[T contract.EventData](t *testing.T, ev contract.CanonicalEventInput) T {
	t.Helper()
	d, err := ev.DecodeData()
	if err != nil {
		t.Fatal(err)
	}
	v, ok := d.(T)
	if !ok {
		t.Fatalf("event %s is %T", ev.EventKey, d)
	}
	return v
}

func lastOf[T contract.EventData](t *testing.T, h *harness, sid string, typ contract.EventType) T {
	t.Helper()
	evs := h.eventsOf(sid, typ)
	if len(evs) == 0 {
		t.Fatalf("no %s event; sent: %s", typ, h.summary())
	}
	return decode[T](t, evs[len(evs)-1])
}

func withContinuation(c contract.Continuation) func(*contract.LeaseGrantedMsg) {
	return func(m *contract.LeaseGrantedMsg) { m.Continuation = &c }
}

func withFrom(rf contract.ResumeFrom) func(*contract.LeaseGrantedMsg) {
	return func(m *contract.LeaseGrantedMsg) { m.ResumeFrom = &rf }
}

func indexOf(h *harness, pred func(contract.Message) bool) int {
	return slices.IndexFunc(h.r.Sent(), pred)
}

// ---- scripted ACP agent ----

// scripted answers ACP requests with a function of the method (tests that need agent errors
// or updates the fake ACP agent cannot produce).
type scripted struct {
	p  *fakes.Process
	mu sync.Mutex
}

type rpcIn struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func serveScripted(p *fakes.Process, fn func(s *scripted, m rpcIn)) *scripted {
	s := &scripted{p: p}
	go func() {
		r := bufio.NewReader(p.AgentIn())
		for {
			line, err := r.ReadBytes('\n')
			var m rpcIn
			if len(line) > 0 && json.Unmarshal(line, &m) == nil && m.Method != "" {
				go fn(s, m)
			}
			if err != nil {
				p.Exit(nil)
				return
			}
		}
	}()
	return s
}

func (s *scripted) write(v any) {
	b, _ := json.Marshal(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.p.AgentOut().Write(append(b, '\n'))
}

func (s *scripted) reply(id json.RawMessage, result any) {
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *scripted) fail(id json.RawMessage, code int, msg string) {
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

func (s *scripted) update(sid string, u map[string]any) {
	s.write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": u}})
}

// resumed is a session/resume result in mode: like the adapter, it names the session's modes (agents.md §2.4). The
// runner sets the session's mode on an agent that names another one, or none (ensureMode).
func resumed(mode string) map[string]any {
	list := []map[string]any{{"id": "default", "name": "Default"}, {"id": "acceptEdits", "name": "Accept Edits"}, {"id": "plan", "name": "Plan Mode"}}
	if !slices.Contains([]string{"default", "acceptEdits", "plan"}, mode) {
		list = append(list, map[string]any{"id": mode, "name": mode}) // the adapter offers Auto and Bypass permissions too
	}
	return map[string]any{"modes": map[string]any{"currentModeId": mode, "availableModes": list}}
}

// basic answers initialize, session/resume (in the default mode), set_mode and close; prompt handles session/prompt.
func basic(prompt func(s *scripted, m rpcIn)) func(s *scripted, m rpcIn) {
	return func(s *scripted, m rpcIn) {
		switch m.Method {
		case "initialize":
			s.reply(m.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}})
		case "session/resume":
			s.reply(m.ID, resumed("default"))
		case "session/set_mode", "session/close":
			s.reply(m.ID, map[string]any{})
		case "session/new":
			s.reply(m.ID, map[string]any{"sessionId": sidB})
		case "session/prompt":
			prompt(s, m)
		}
	}
}
