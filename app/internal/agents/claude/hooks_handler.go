package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// HookDeps are the hook handler's collaborators; A3 wires them.
type HookDeps struct {
	Adapter *Adapter                // required
	Leases  contract.LeaseRequester // required
	Oracle  contract.LeaseOracle    // required
	Events  contract.EventSink      // required
	// Permissions relays PermissionRequest; nil leaves permission prompts to the terminal.
	Permissions contract.PermissionRelay
	// Router sends session.register (SessionStart, SessionEnd); nil skips registering.
	Router contract.RouterClient
	// Registration returns this device's registration of a session (AgentStateSync.Registrations);
	// nil or a nil result: built from the transcript and Profile.
	Registration func(ctx context.Context, sessionID string) (*contract.SessionRegistration, error)
	// Profile returns the path profile; its Spaces decide which sessions Lunafold manages. Required.
	Profile func() contract.PathProfile
	// DeviceName returns a device's display name ("" when unknown) for the guard texts.
	DeviceName func(deviceID string) string
	// Wrapped reports whether a claude pid is the child of a `lunafold claude` wrapper.
	Wrapped func(pid int64) bool
	// Returning reports whether the lease of a session at an epoch is the one a tui grant is bringing
	// back into the session's wrappers now: A3 owns it (the wrappers restart their claude), so the
	// hooks neither release nor keep it. nil: never.
	Returning func(sessionID string, epoch int64) bool
	// Waiting is the attachment of a `lunafold claude` terminal that waits for a session to come back
	// from the cloud machine (its claude was stopped by stop {reason: in_cloud}, D-129); nil: none.
	// SessionEnd registers it rather than no terminal, so the router still grants the session to that
	// terminal. nil: never.
	Waiting func(sessionID string) *contract.RegistrationAttached
	// Closed gives back this device's terminal lease of a session at epoch after an unwrapped claude
	// that had it exited and no process has it open any more, as at a wrapped terminal's close: A3
	// flushes the session first and keeps a lease a wrapper, an ACP agent, a terminal turn or a
	// return still has (D-128). nil: never.
	Closed func(sessionID string, epoch int64)
	// OnAuthFailed is called when a terminal turn failed authenticating (CR-18).
	OnAuthFailed func(sessionID string)
	// OnReply is called with the time a terminal turn began when it ended by itself: the sign-in worked (agents.md §3.6).
	OnReply func(began time.Time)
	// Ahead knows whether another computer said more in a session than the copy here has. nil: nobody does.
	Ahead contract.StoredAhead
	Clock contract.Clock
}

// HookCaller describes the `lunafold hook` process: PID is the claude process that ran it (the
// hook's parent). A3 passes it with WithHookCaller when it knows it.
type HookCaller struct {
	PID int64
}

type hookCallerKey struct{}

// WithHookCaller attaches the hook caller to ctx.
func WithHookCaller(ctx context.Context, c HookCaller) context.Context {
	return context.WithValue(ctx, hookCallerKey{}, c)
}

// HookHandler answers Claude Code hooks (agents.md §4.1, §4.3).
type HookHandler struct {
	d        HookDeps
	base     context.Context
	stop     context.CancelFunc
	wg       sync.WaitGroup // queued work
	watchers sync.WaitGroup // watchers of what is asked in a terminal (watchAnswer)
	unwatch  func()

	// quiet and quietMax bound the wait for the transcript after Stop (agents.md §3.4).
	quiet, quietMax time.Duration
	pollEvery       time.Duration
	// closeMax bounds Close's wait for the queued work.
	closeMax time.Duration
	// exitMax bounds the wait for an exiting claude's process after its SessionEnd (closed); exits
	// ends those waits, which run off the session's hook queue, at Close.
	exitMax time.Duration
	// goneMax is how long a terminal may still say that it waits after it took the answer and ended the hook (stillAsked).
	goneMax   time.Duration
	exits     context.Context
	stopExits context.CancelFunc
	// The terminals without sessions of our own (hooks_typed.go): all steps of a prompt, the wait for one answer, for a
	// connection that comes back after a sleep, a rest before the lease goes back, the looks at it, and the least time
	// before a prompt counts as sent again.
	promptMax, fast, comeBack, rest, watchEvery, again time.Duration

	mu       sync.Mutex
	sessions map[string]*hookSession
	typed    map[string]*typedSession
	hooked   map[int64]time.Time // by the pid of a person's claude: when it ran a hook last
	// ready is when the connection was ready last, away since when it is gone, zero while it is here; backBy is until when
	// prompts wait for it, in the break that began at breakOf.
	ready, away, breakOf, backBy time.Time

	qmu    sync.Mutex
	queues map[string]*taskQueue
}

var _ contract.HookHandler = (*HookHandler)(nil)

// hookSession is what the handler knows about a session attached to a terminal here.
type hookSession struct {
	attachEpoch int64 // the epoch when the TUI attached or last held the lease
	elsewhere   bool  // attached while another device held the lease
	ours        map[int64]bool
	otherHolder string // last device seen holding the lease
	turnID      string
	rests       bool // the last reply was seen to end, and none began since
	turnEpoch   int64
	turnBegan   time.Time
	scheduled   bool          // no person sent that reply's prompt
	tools       []toolSeen    // recent PreToolUse calls (permission correlation)
	asks        []*pendingAsk // what waits for an answer now, the oldest first
	askedUnder  int64         // the epoch under which the session said last that it waits
}

type toolSeen struct{ fingerprint, id string }

type pendingAsk struct {
	kind       contract.TerminalAsk // what only the terminal can answer; "": a permission relayed to viewers
	toolCallID string               // "": Claude Code's notification named no tool
	under      int64                // the epoch it was asked under (stateEpoch)
	cancel     context.CancelFunc   // ends its watcher, and the wait for viewers of a relayed one
	// hookGone is when the hook of a relayed one ended without an answer of it. Its request is closed: the terminal took the
	// answer, or asks on alone, which Claude Code's list of live sessions tells (watchAnswer). Zero: it did not, or that is told.
	hookGone time.Time
}

const toolsKept = 64

// NewHookHandler checks deps and watches lease changes; Close stops it.
func NewHookHandler(deps HookDeps) (*HookHandler, error) {
	if deps.Adapter == nil || deps.Leases == nil || deps.Oracle == nil || deps.Events == nil || deps.Profile == nil {
		return nil, contract.NewError(contract.CodeInvalidRequest, "hook handler: Adapter, Leases, Oracle, Events and Profile are required")
	}
	if deps.Clock == nil {
		deps.Clock = contract.SystemClock
	}
	base, stop := context.WithCancel(context.Background())
	exits, stopExits := context.WithCancel(base)
	h := &HookHandler{d: deps, base: base, stop: stop, exits: exits, stopExits: stopExits, sessions: map[string]*hookSession{},
		queues: map[string]*taskQueue{}, quiet: contract.TranscriptSyncDebounceMs * time.Millisecond,
		quietMax: turnEndWaitMax, pollEvery: 100 * time.Millisecond, closeMax: 2 * turnEndWaitMax, exitMax: 5 * time.Second, goneMax: time.Second,
		typed: map[string]*typedSession{}, hooked: map[int64]time.Time{}, comeBack: contract.HookComeBackMs * time.Millisecond,
		rest:       contract.TerminalRestMs * time.Millisecond,
		promptMax:  contract.HookPromptMs * time.Millisecond * 15 / 16, // what is left is the way of the answer
		fast:       contract.HookFastPathMs * time.Millisecond,
		watchEvery: contract.TerminalWatchMs * time.Millisecond, again: contract.HookAgainMs * time.Millisecond}
	h.unwatch = deps.Oracle.Watch(h.onLease)
	if h.backgroundOnly() && deps.Router != nil {
		h.onConn(deps.Router.State())
		lease, conn := h.unwatch, deps.Router.OnState(h.onConn)
		h.unwatch = func() { lease(); conn() }
	}
	return h, nil
}

// Close stops the watchers of what is asked in a terminal, then finishes the queued work, theirs too (turn
// ends wait for the transcript, at most turnEndWaitMax each). What is left after closeMax waits for a
// connection that does not come, and is dropped. It does not wait for an exiting claude's process: the
// lease it had stays (closed).
func (h *HookHandler) Close() error {
	h.unwatch()
	h.mu.Lock() // no watcher of a lease begins after this (typedLeased)
	h.stopExits()
	h.mu.Unlock()
	h.watchers.Wait()
	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(h.closeMax):
	}
	h.stop()
	<-done
	return nil
}

func (h *HookHandler) onLease(c contract.LeaseChange) {
	switch c.Kind {
	case contract.LeaseChangeGranted, contract.LeaseChangeResumed:
		h.mu.Lock()
		defer h.mu.Unlock()
		typed := h.backgroundOnly() && c.Kind == contract.LeaseChangeGranted
		if typed {
			h.watchLocked(c.SessionID, "") // also one that came after its hook stopped waiting
		}
		if s := h.sessions[c.SessionID]; s != nil {
			s.ours[c.Epoch] = true
			if typed {
				s.attachEpoch = c.Epoch
			}
			if s.terminalAsk() != "" && !s.staleAt(c.Epoch) { // what waits in the terminal outlives a lease (modes.md §5.5)
				h.sayAskedLocked(c.SessionID, s, c.Epoch)
			}
		}
	case contract.LeaseChangeLost, contract.LeaseChangeReleased:
		if h.backgroundOnly() { // another computer's lease in between makes no terminal old: the text says it
			h.mu.Lock()
			defer h.mu.Unlock()
			if s := h.sessions[c.SessionID]; s != nil && s.attachEpoch <= c.Epoch {
				s.attachEpoch = 0
			}
		}
	}
}

// Ready is called once the connection to the router is back. A question that its terminal asks alone by then lost its lease,
// or never had one: the session gets a lease again, with which the router hears of the question (modes.md §5.5).
func (h *HookHandler) Ready() {
	if h.backgroundOnly() {
		h.typedReady()
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for sid, s := range h.sessions {
		if s.terminalAsk() != "" {
			h.wg.Add(1)
			go func() {
				defer h.wg.Done()
				h.leaseForAsk(sid, s)
			}()
		}
	}
}

// leaseForAsk asks for the lease of a session until it has one, while its terminal asks. A lease that this device fenced
// goes back first, and by its end at the router every one of before is over.
func (h *HookHandler) leaseForAsk(sid string, s *hookSession) {
	ctx, cancel := context.WithTimeout(h.exits, contract.LeaseTtlMs*time.Millisecond)
	defer cancel()
	for wait := h.pollEvery; ; {
		h.mu.Lock()
		asks, never := h.sessions[sid] == s && s.terminalAsk() != "", s.attachEpoch == 0 // never: no lease was here yet
		h.mu.Unlock()
		if _, held := h.d.Oracle.Held(sid); held || !asks || h.private(ctx, sid, "") {
			return // onLease tells what is asked under a lease that came
		}
		if _, ended := h.d.Oracle.LastHolder(sid); ended || never {
			if _, refused := h.leaseAgain(ctx, s, sid); refused {
				return
			}
			wait = time.Second // an answer that came too late is asked for again
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// hookInput is the common and per-event hook input (claude-state.md §4).
type hookInput struct {
	SessionID             string          `json:"session_id"`
	TranscriptPath        string          `json:"transcript_path"`
	Cwd                   string          `json:"cwd"`
	PromptID              string          `json:"prompt_id"`
	Source                string          `json:"source"`
	ToolName              string          `json:"tool_name"`
	ToolInput             json.RawMessage `json:"tool_input"`
	ToolUseID             string          `json:"tool_use_id"`
	PermissionSuggestions json.RawMessage `json:"permission_suggestions"`
	Error                 json.RawMessage `json:"error"`
	ErrorDetails          json.RawMessage `json:"error_details"`
	NotificationType      string          `json:"notification_type"`
	// PermissionMode is the mode the terminal's Claude is in; the events of a reply carry it, SessionStart does not.
	PermissionMode string `json:"permission_mode"`
	// MessageDisplay: the hook's id of the message on screen (not the transcript's) and its new lines.
	MessageID string `json:"message_id"`
	Delta     string `json:"delta"`
}

// Handle answers one hook call. Malformed input and unknown events get exit 0 with no output
// (fail-open), never an error.
func (h *HookHandler) Handle(ctx context.Context, event string, input json.RawMessage) (contract.HookReply, error) {
	if h.d.Adapter.opts.BackgroundOnly && forPages(event) {
		return contract.HookReply{}, nil // whoever calls it: no page waits, so no terminal does (agents.md §4.1)
	}
	var in hookInput
	if json.Unmarshal(input, &in) != nil || !SessionIDRe.MatchString(in.SessionID) {
		return contract.HookReply{}, nil
	}
	if in.PermissionMode != "" {
		h.d.Adapter.sawTerminalMode(in.SessionID, in.PermissionMode)
	}
	if h.private(ctx, in.SessionID, in.Cwd) {
		h.leave(in.SessionID)
		return contract.HookReply{}, nil
	}
	switch event {
	case "SessionStart":
		return h.sessionStart(ctx, &in), nil
	case "UserPromptSubmit":
		return h.userPromptSubmit(ctx, &in), nil
	case "PreToolUse":
		return h.preToolUse(ctx, &in), nil
	case "PermissionRequest":
		return h.permissionRequest(ctx, &in), nil
	case "Stop":
		h.endTurn(ctx, &in, contract.TurnEndEndTurn, nil)
	case "StopFailure":
		h.endTurn(ctx, &in, contract.TurnEndError, turnError(in.Error, in.ErrorDetails))
	case "Interrupt":
		h.endTurn(ctx, &in, contract.TurnEndInterrupted, nil)
	case "SessionEnd":
		h.sessionEnd(ctx, &in)
	case "Notification":
		h.notification(ctx, &in)
	case "MessageDisplay":
		h.messageDisplay(&in)
	}
	return contract.HookReply{}, nil
}

// maxDisplayMessageID bounds the hook's message id (a UUID today).
const maxDisplayMessageID = 128

// messageDisplay relays the lines a terminal's Claude is about to show as live text of the session
// (agents.md §4.1, D-145): Claude Code runs the hook for each batch of completed lines of an
// assistant message. The reply is always empty, so the terminal shows the text unchanged. Only a
// session whose lease this device holds has viewers to tell.
func (h *HookHandler) messageDisplay(in *hookInput) {
	if in.MessageID == "" || len(in.MessageID) > maxDisplayMessageID || in.Delta == "" {
		return
	}
	epoch, ok := h.d.Oracle.Held(in.SessionID)
	if !ok {
		return
	}
	u, err := contract.Marshal(contract.TerminalLiveUpdate{SessionUpdate: contract.TerminalMessageChunk, MessageID: in.MessageID,
		Content: &contract.TerminalText{Type: "text", Text: in.Delta}})
	if err != nil {
		return
	}
	h.d.Events.Ephemeral(in.SessionID, epoch, []contract.EphemeralEvent{{TS: h.d.Clock.Now().UnixMilli(), Update: u}})
}

// session returns the tracked state of a session, creating it when create is set.
func (h *HookHandler) session(id string, create bool) *hookSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[id]
	if s == nil && create {
		s = &hookSession{ours: map[int64]bool{}}
		h.sessions[id] = s
	}
	return s
}

// managed: the session's cwd is inside a space, and it is not private (only those are registered and leased).
func (h *HookHandler) managed(ctx context.Context, in *hookInput) bool {
	cwd := in.Cwd
	if m, err := h.d.Adapter.Meta(ctx, in.SessionID); err == nil && m.Cwd != "" {
		cwd = m.Cwd
	}
	_, _, ok := agentstate.SpaceOf(h.d.Profile(), cwd)
	return ok && !h.private(ctx, in.SessionID, in.Cwd)
}

func (h *HookHandler) sessionStart(ctx context.Context, in *hookInput) contract.HookReply {
	if h.backgroundOnly() {
		return h.typedStart(ctx, in)
	}
	h.resolveAsks(in.SessionID)
	if !h.managed(ctx, in) {
		return contract.HookReply{}
	}
	att := h.attachment(ctx, in.SessionID)
	h.d.Adapter.SetAttachment(in.SessionID, att)
	s := h.session(in.SessionID, true)
	_ = h.register(ctx, in, att)
	lease, err := h.requestLease(ctx, in.SessionID, "tui_started")
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case err == nil:
		s.ours[lease.Epoch] = true
		s.attachEpoch, s.elsewhere = lease.Epoch, false
		return contract.HookReply{}
	case contract.IsCode(err, contract.CodeLeaseHeld):
		s.elsewhere = true
		s.otherHolder = holderOf(err)
		return systemMessage(h.heldGuard(err, s.otherHolder, in.SessionID))
	case contract.IsCode(err, contract.CodeModeForbids):
		s.elsewhere = true
		return systemMessage(GuardCloudMode)
	}
	// late or failed: fail open, remember what the oracle knows
	if e, ok := h.d.Oracle.Held(in.SessionID); ok {
		s.attachEpoch = e
	} else if e, ok := h.d.Oracle.LastHolder(in.SessionID); ok {
		s.attachEpoch = e
	}
	return contract.HookReply{}
}

func (h *HookHandler) userPromptSubmit(ctx context.Context, in *hookInput) contract.HookReply {
	if h.backgroundOnly() {
		return h.typedPrompt(ctx, in)
	}
	h.resolveAsks(in.SessionID)
	if !h.managed(ctx, in) {
		return contract.HookReply{}
	}
	s := h.session(in.SessionID, true)
	lease, err := h.requestLease(ctx, in.SessionID, "tui_prompt")
	if guard, refused := h.refusal(s, in.SessionID, err); refused {
		return promptBlocked(guard)
	}
	if err != nil { // late or failed: fail open. Under a lease that only waits for the connection the reply has a name all the same
		if e := h.epochNow(in.SessionID); e > 0 && !h.stale(s, e) {
			h.startTurn(in, e)
		}
		return contract.HookReply{}
	}
	if guard, stale, returning := h.takeLease(ctx, s, in.SessionID, lease); stale {
		if !returning {
			h.release(in.SessionID, lease.Epoch)
		}
		return promptBlocked(guard)
	}
	h.startTurn(in, lease.Epoch)
	return contract.HookReply{}
}

func (h *HookHandler) stale(s *hookSession, epoch int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return s.staleAt(epoch)
}

func (h *HookHandler) preToolUse(ctx context.Context, in *hookInput) contract.HookReply {
	if h.backgroundOnly() {
		return h.typedTool(ctx, in)
	}
	h.rememberTool(in)
	if !h.managed(ctx, in) {
		return contract.HookReply{}
	}
	s := h.session(in.SessionID, true)
	if e, ok := h.d.Oracle.Held(in.SessionID); ok {
		h.mu.Lock()
		stale := s.staleAt(e)
		other := s.otherHolder
		h.mu.Unlock()
		if stale {
			guard, _ := h.staleGuard(ctx, h.deviceName(other), in.SessionID, e)
			return toolDenied(guard)
		}
		return contract.HookReply{}
	}
	// not held here (an idle release, or the daemon restarted): ask, within the fast path
	if guard, refused := h.leaseAgain(ctx, s, in.SessionID); refused {
		return toolDenied(guard)
	}
	return contract.HookReply{}
}

// leaseAgain asks for the lease of a session whose reply goes on in the terminal without one. refused, with the guard's
// text: another device has the session, or had it since. Without an answer in time the reply goes on (fail-open).
func (h *HookHandler) leaseAgain(ctx context.Context, s *hookSession, sessionID string) (guard string, refused bool) {
	lease, err := h.requestLease(ctx, sessionID, "tui_prompt")
	if guard, refused := h.refusal(s, sessionID, err); refused {
		return guard, true
	}
	if err != nil {
		return "", false
	}
	if guard, stale, returning := h.takeLease(ctx, s, sessionID, lease); stale {
		if !returning {
			h.release(sessionID, lease.Epoch)
		}
		return guard, true
	}
	h.turnGoesOn(sessionID, lease.Epoch)
	return "", false
}

// takeLease records a grant; a stale TUI (the lease was elsewhere since it attached) gets the
// stale guard instead. returning: the lease is the one a return is bringing back into the session's
// wrappers, which A3 owns, so the caller must not release it.
func (h *HookHandler) takeLease(ctx context.Context, s *hookSession, sessionID string, lease contract.Lease) (guard string, stale, returning bool) {
	h.mu.Lock()
	if !s.staleAt(lease.Epoch) {
		s.ours[lease.Epoch] = true
		s.attachEpoch = lease.Epoch
		h.mu.Unlock()
		return "", false, false
	}
	other := s.otherHolder
	h.mu.Unlock()
	guard, returning = h.staleGuard(ctx, h.deviceName(other), sessionID, lease.Epoch)
	return guard, true, returning
}

// staleGuard is the guard of a stale TUI whose session's lease is at epoch. returning: that lease is
// the one a tui grant is bringing back into the session's wrappers now (agents.md §4.4); A3 owns it,
// whoever calls (a claude the return just stopped is no wrapper's child any more), and restarts their
// claude with the session's latest work. Only the text depends on the caller: GuardReturning in a
// wrapped TUI then, since the stale text's advice to exit and resume would be wrong; else GuardStale.
func (h *HookHandler) staleGuard(ctx context.Context, device, sessionID string, epoch int64) (guard string, returning bool) {
	returning = h.d.Returning != nil && h.d.Returning(sessionID, epoch)
	if returning && h.wrapped(ctx) {
		return GuardReturning(device), true
	}
	return GuardStale(device, sessionID), returning
}

// wrapped reports whether the hook's claude is the child of a `lunafold claude` wrapper.
func (h *HookHandler) wrapped(ctx context.Context) bool {
	c, ok := ctx.Value(hookCallerKey{}).(HookCaller)
	return ok && c.PID > 0 && h.d.Wrapped != nil && h.d.Wrapped(c.PID)
}

// staleAt: a grant at epoch e finds the TUI stale when it attached while the lease was elsewhere
// or an epoch between its attach epoch and e was not granted to this device.
func (s *hookSession) staleAt(e int64) bool {
	if s.elsewhere {
		return true
	}
	if s.attachEpoch == 0 || e <= s.attachEpoch {
		return false
	}
	if e-s.attachEpoch > 4096 {
		return true
	}
	for x := s.attachEpoch + 1; x < e; x++ {
		if !s.ours[x] {
			return true
		}
	}
	return false
}

// refusal maps a lease refusal to its guard text.
func (h *HookHandler) refusal(s *hookSession, sessionID string, err error) (string, bool) {
	switch {
	case contract.IsCode(err, contract.CodeLeaseHeld):
		holder := holderOf(err)
		h.mu.Lock()
		if holder != "" {
			s.otherHolder = holder
		}
		h.mu.Unlock()
		return h.heldGuard(err, holder, sessionID), true
	case contract.IsCode(err, contract.CodeModeForbids):
		return GuardCloudMode, true
	}
	return "", false
}

// requestLease asks within hookFastPathMs; a late answer is an unavailable error (fail-open).
func (h *HookHandler) requestLease(ctx context.Context, sessionID, reason string) (contract.Lease, error) {
	ctx, cancel := context.WithTimeout(ctx, contract.HookFastPathMs*time.Millisecond)
	defer cancel()
	type result struct {
		lease contract.Lease
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		l, err := h.d.Leases.RequestLease(ctx, sessionID, contract.RunnerTUI, reason)
		ch <- result{l, err}
	}()
	select {
	case r := <-ch:
		return r.lease, r.err
	case <-ctx.Done():
		return contract.Lease{}, contract.Errorf(contract.CodeUnavailable, "lease request: %v", ctx.Err())
	}
}

func (h *HookHandler) release(sessionID string, epoch int64) {
	h.background(func(ctx context.Context) {
		_ = h.d.Leases.ReleaseLease(ctx, sessionID, epoch)
	})
}

func holderOf(err error) string {
	var e *contract.Error
	if errors.As(err, &e) && e.Details != nil {
		if id, ok := e.Details["holderDeviceId"].(string); ok {
			return id
		}
	}
	return ""
}

// heldGuard is the guard of a lease_held refusal: another agent's, the cloud machine's (holderKind machine), else
// the elsewhere text naming the holder.
func (h *HookHandler) heldGuard(err error, holder, sessionID string) string {
	if guard := contract.HeldByAgent(err, Kind); guard != "" {
		return guard
	}
	var e *contract.Error
	if errors.As(err, &e) && e.Details != nil && e.Details["holderKind"] == string(contract.DeviceMachine) {
		return GuardCloud(sessionID)
	}
	return GuardElsewhere(h.deviceName(holder), sessionID)
}

func (h *HookHandler) deviceName(id string) string { return h.nameOf(id, "another device") }

// nameOf is the name of a device for a text that Claude reads. That device chose it, so it is one line, whatever it holds.
func (h *HookHandler) nameOf(id, unknown string) string {
	if id == "" || h.d.DeviceName == nil {
		return unknown
	}
	return cmp.Or(contract.OneLine(h.d.DeviceName(id), contract.DisplayNameMaxChars), unknown)
}

// attachment is the terminal attachment: the claude pid from the caller or the live registry.
func (h *HookHandler) attachment(ctx context.Context, sessionID string) *contract.RegistrationAttached {
	att := &contract.RegistrationAttached{Kind: "tui"}
	var pid int64
	if c, ok := ctx.Value(hookCallerKey{}).(HookCaller); ok && c.PID > 0 {
		pid = c.PID
	} else if _, pids := h.d.Adapter.SessionOpen(sessionID); len(pids) > 0 {
		pid = int64(pids[len(pids)-1])
	}
	if pid > 0 {
		att.PID = &pid
		att.Wrapped = h.d.Wrapped != nil && h.d.Wrapped(pid)
	}
	return att
}

// listedPID is the claude process of a session's terminal, 0 when Claude Code's list of live sessions does not have it:
// only what that list knows can say that a question is over.
func (h *HookHandler) listedPID(ctx context.Context, sessionID string) int64 {
	att := h.attachment(ctx, sessionID)
	for _, l := range h.d.Adapter.LiveSessions() {
		if att.PID != nil && int64(l.PID) == *att.PID {
			return *att.PID
		}
	}
	return 0
}

// register sends session.register with the attachment (nil detaches). nil: the router said yes, or there is nothing to say.
func (h *HookHandler) register(ctx context.Context, in *hookInput, att *contract.RegistrationAttached) error {
	if h.d.Router == nil {
		return nil
	}
	reg := h.registration(ctx, in)
	if reg == nil {
		return nil
	}
	reg.Kind = contract.RunnerTUI
	reg.Attached = att
	_, err := h.d.Router.Call(ctx, &contract.SessionRegisterMsg{Session: *reg})
	return err
}

func (h *HookHandler) registration(ctx context.Context, in *hookInput) *contract.SessionRegistration {
	if h.private(ctx, in.SessionID, in.Cwd) {
		return nil
	}
	if h.d.Registration != nil {
		if r, err := h.d.Registration(ctx, in.SessionID); err == nil && r != nil {
			c := *r
			return &c
		}
	}
	cwd := in.Cwd
	meta, metaErr := h.d.Adapter.Meta(ctx, in.SessionID)
	if metaErr == nil && meta.Cwd != "" {
		cwd = meta.Cwd
	}
	spaceID, rel, ok := agentstate.SpaceOf(h.d.Profile(), cwd)
	if !ok {
		return nil
	}
	reg := &contract.SessionRegistration{SessionID: in.SessionID, Agent: Kind, SpaceID: spaceID, Cwd: rel,
		UpdatedAt: h.d.Clock.Now().UnixMilli(), StateSync: contract.StateSyncMetadata}
	if metaErr != nil {
		return reg
	}
	if files, err := h.d.Adapter.Locate(ctx, in.SessionID); err == nil {
		if ls, err := h.d.Adapter.localSession(files.Transcript); err == nil {
			reg.UpdatedAt = ls.UpdatedAt
			bytes := ls.StateBytes
			reg.StateBytes = &bytes
		}
	}
	if meta.CreatedAt > 0 {
		created := meta.CreatedAt
		reg.CreatedAt = &created
	}
	if t, err := h.d.Adapter.Title(ctx, in.SessionID); err == nil && t != "" {
		reg.Title = &t
	}
	return reg
}

func (h *HookHandler) sessionEnd(ctx context.Context, in *hookInput) {
	if h.backgroundOnly() {
		h.typedClose(ctx, in)
		return
	}
	h.resolveAsks(in.SessionID)
	h.d.Adapter.SetAttachment(in.SessionID, nil)
	h.mu.Lock()
	delete(h.sessions, in.SessionID)
	h.mu.Unlock()
	var pid int64
	if c, ok := ctx.Value(hookCallerKey{}).(HookCaller); ok && c.PID > 0 {
		pid = c.PID
	}
	wrapped := pid > 0 && h.d.Wrapped != nil && h.d.Wrapped(pid) // its wrapper gives the lease back at its close
	inCopy := *in
	h.enqueue(in.SessionID, func(ctx context.Context) {
		if h.managed(ctx, &inCopy) {
			var waiting *contract.RegistrationAttached // a terminal still waits for the session (in_cloud)
			if h.d.Waiting != nil {
				waiting = h.d.Waiting(inCopy.SessionID)
			}
			_ = h.register(ctx, &inCopy, waiting)
			if !wrapped {
				h.closed(inCopy.SessionID, pid)
			}
		}
	})
}

// closed gives the terminal lease back after an unwrapped claude exited (D-128): once its process
// (pid; 0: unknown) is gone and no other process has the session open, A3 gives back the lease of
// the epoch this device holds, as at a wrapped terminal's close (flush and transcript first). The
// lease of the epoch a tui grant brings back stays the return's (D-121); a suspended lease is given
// back when the router confirms it (D-120). The wait for the process runs off the session's hook
// queue (later hook work, as of a claude reopened at once, does not wait for it) and ends at Close;
// the lease goes back on the queue, after that work, if still no process has the session open.
// Called from a queued task.
func (h *HookHandler) closed(sid string, pid int64) {
	if h.d.Closed == nil {
		return
	}
	epoch, ok := h.d.Oracle.Held(sid)
	if !ok || h.d.Returning != nil && h.d.Returning(sid, epoch) {
		return
	}
	h.wg.Add(1) // the queued task calling closed keeps the count above zero
	go func() {
		defer h.wg.Done()
		if !h.unopened(h.exits, sid, pid, h.exitMax) {
			return
		}
		h.enqueue(sid, func(ctx context.Context) {
			if h.exits.Err() == nil && h.unopened(ctx, sid, pid, 0) {
				h.d.Closed(sid, epoch)
			}
		})
	}()
}

// unopened waits up to wait for pid (0: unknown) to be gone with no other process having sid open:
// false once another process has it open, after wait, or when ctx ends.
func (h *HookHandler) unopened(ctx context.Context, sid string, pid int64, wait time.Duration) bool {
	for start := time.Now(); ; {
		_, pids := h.d.Adapter.SessionOpen(sid)
		if len(pids) == 0 {
			return true
		}
		for _, p := range pids {
			if pid > 0 && int64(p) != pid {
				return false // another terminal has the session open: the lease stays
			}
		}
		if time.Since(start) >= wait {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(h.pollEvery):
		}
	}
}

// notification takes the types of hookMatcher: a prompt that no PermissionRequest hook reports, and the forms and pages of
// MCP servers (agents.md §4.1, D-367).
func (h *HookHandler) notification(ctx context.Context, in *hookInput) {
	switch in.NotificationType {
	case "permission_prompt":
		h.askInTerminal(ctx, in, contract.TerminalAskPermission, "", false)
	case "elicitation_dialog", "elicitation_url_dialog":
		h.askInTerminal(ctx, in, contract.TerminalAskQuestion, "", false)
	case "elicitation_response", "elicitation_complete":
		h.mu.Lock()
		var ask *pendingAsk
		if s := h.sessions[in.SessionID]; s != nil {
			for _, a := range s.asks {
				if a.kind == contract.TerminalAskQuestion && a.toolCallID == "" {
					ask = a
				}
			}
		}
		h.mu.Unlock()
		h.answered(in.SessionID, ask, contract.HolderRunning, true)
	}
}

// background runs fn after the reply, until Close.
func (h *HookHandler) background(fn func(ctx context.Context)) {
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		fn(h.base)
	}()
}

// enqueue runs fn after the reply, in order with the session's other queued work (turn.started
// before turn.ended), until Close.
func (h *HookHandler) enqueue(sessionID string, fn func(ctx context.Context)) {
	h.qmu.Lock()
	q := h.queues[sessionID]
	if q == nil {
		q = &taskQueue{}
		h.queues[sessionID] = q
	}
	q.tasks = append(q.tasks, fn)
	if q.running {
		h.qmu.Unlock()
		return
	}
	q.running = true
	h.wg.Add(1)
	h.qmu.Unlock()
	go func() {
		defer h.wg.Done()
		for {
			h.qmu.Lock()
			if len(q.tasks) == 0 {
				q.running = false
				if h.queues[sessionID] == q {
					delete(h.queues, sessionID)
				}
				h.qmu.Unlock()
				return
			}
			next := q.tasks[0]
			q.tasks = q.tasks[1:]
			h.qmu.Unlock()
			next(h.base)
		}
	}()
}

type taskQueue struct {
	tasks   []func(context.Context)
	running bool
}
