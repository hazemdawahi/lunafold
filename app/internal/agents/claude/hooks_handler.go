package claude

import (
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
	// OnAuthFailed is called when a terminal turn failed authenticating (CR-18).
	OnAuthFailed func(sessionID string)
	Clock        contract.Clock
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
	watchers sync.WaitGroup // transcript watchers of pending permission prompts
	unwatch  func()

	// quiet and quietMax bound the wait for the transcript after Stop (agents.md §3.4).
	quiet, quietMax time.Duration
	pollEvery       time.Duration

	mu       sync.Mutex
	sessions map[string]*hookSession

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
	turnEpoch   int64
	tools       []toolSeen // recent PreToolUse calls (permission correlation)
	ask         *pendingAsk
}

type toolSeen struct{ fingerprint, id string }

type pendingAsk struct {
	toolCallID string
	epoch      int64
	cancel     context.CancelFunc
	byTerminal bool
	leaseEnded bool // the lease it was asked under was lost, suspended or released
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
	h := &HookHandler{d: deps, base: base, stop: stop, sessions: map[string]*hookSession{},
		queues: map[string]*taskQueue{}, quiet: contract.TranscriptSyncDebounceMs * time.Millisecond,
		quietMax: turnEndWaitMax, pollEvery: 100 * time.Millisecond}
	h.unwatch = deps.Oracle.Watch(h.onLease)
	return h, nil
}

// Close finishes the queued work (turn ends wait for the transcript, at most turnEndWaitMax each),
// then stops the transcript watchers of pending permission prompts.
func (h *HookHandler) Close() error {
	h.unwatch()
	h.wg.Wait()
	h.stop()
	h.watchers.Wait()
	return nil
}

func (h *HookHandler) onLease(c contract.LeaseChange) {
	switch c.Kind {
	case contract.LeaseChangeGranted, contract.LeaseChangeResumed:
		h.mu.Lock()
		defer h.mu.Unlock()
		if s := h.sessions[c.SessionID]; s != nil {
			s.ours[c.Epoch] = true
		}
	case contract.LeaseChangeLost, contract.LeaseChangeFenced, contract.LeaseChangeReleased:
		h.endAsk(c.SessionID, c.Epoch)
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
}

// Handle answers one hook call. Malformed input and unknown events get exit 0 with no output
// (fail-open), never an error.
func (h *HookHandler) Handle(ctx context.Context, event string, input json.RawMessage) (contract.HookReply, error) {
	var in hookInput
	if json.Unmarshal(input, &in) != nil || !SessionIDRe.MatchString(in.SessionID) {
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
		h.endTurn(&in, contract.TurnEndEndTurn, nil)
	case "StopFailure":
		h.endTurn(&in, contract.TurnEndError, turnError(in.Error, in.ErrorDetails))
	case "Interrupt":
		h.endTurn(&in, contract.TurnEndInterrupted, nil)
	case "SessionEnd":
		h.sessionEnd(&in)
	case "Notification":
		h.notification(ctx, &in)
	}
	return contract.HookReply{}, nil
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

// managed: the session's cwd is inside a space (only those are registered and leased).
func (h *HookHandler) managed(ctx context.Context, in *hookInput) bool {
	cwd := in.Cwd
	if m, err := h.d.Adapter.Meta(ctx, in.SessionID); err == nil && m.Cwd != "" {
		cwd = m.Cwd
	}
	_, _, ok := agentstate.SpaceOf(h.d.Profile().Spaces, cwd)
	return ok
}

func (h *HookHandler) sessionStart(ctx context.Context, in *hookInput) contract.HookReply {
	h.resolveAsk(in.SessionID)
	if !h.managed(ctx, in) {
		return contract.HookReply{}
	}
	att := h.attachment(ctx, in.SessionID)
	h.d.Adapter.SetAttachment(in.SessionID, att)
	s := h.session(in.SessionID, true)
	h.register(ctx, in, att)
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
		return systemMessage(GuardElsewhere(h.deviceName(s.otherHolder), in.SessionID))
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
	h.resolveAsk(in.SessionID)
	if !h.managed(ctx, in) {
		return contract.HookReply{}
	}
	s := h.session(in.SessionID, true)
	lease, err := h.requestLease(ctx, in.SessionID, "tui_prompt")
	if guard, refused := h.refusal(s, in.SessionID, err); refused {
		return promptBlocked(guard)
	}
	if err != nil {
		return contract.HookReply{} // late or failed: fail open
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

func (h *HookHandler) preToolUse(ctx context.Context, in *hookInput) contract.HookReply {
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
	lease, err := h.requestLease(ctx, in.SessionID, "tui_prompt")
	if guard, refused := h.refusal(s, in.SessionID, err); refused {
		return toolDenied(guard)
	}
	if err != nil {
		return contract.HookReply{}
	}
	if guard, stale, returning := h.takeLease(ctx, s, in.SessionID, lease); stale {
		if !returning {
			h.release(in.SessionID, lease.Epoch)
		}
		return toolDenied(guard)
	}
	return contract.HookReply{}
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
		return GuardElsewhere(h.deviceName(holder), sessionID), true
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

func (h *HookHandler) deviceName(id string) string {
	if id != "" && h.d.DeviceName != nil {
		if n := h.d.DeviceName(id); n != "" {
			return n
		}
	}
	return "another device"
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

// register sends session.register with the attachment (nil detaches).
func (h *HookHandler) register(ctx context.Context, in *hookInput, att *contract.RegistrationAttached) {
	if h.d.Router == nil {
		return
	}
	reg := h.registration(ctx, in)
	if reg == nil {
		return
	}
	reg.Kind = contract.RunnerTUI
	reg.Attached = att
	_, _ = h.d.Router.Call(ctx, &contract.SessionRegisterMsg{Session: *reg})
}

func (h *HookHandler) registration(ctx context.Context, in *hookInput) *contract.SessionRegistration {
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
	spaceID, rel, ok := agentstate.SpaceOf(h.d.Profile().Spaces, cwd)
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

func (h *HookHandler) sessionEnd(in *hookInput) {
	h.resolveAsk(in.SessionID)
	h.d.Adapter.SetAttachment(in.SessionID, nil)
	h.mu.Lock()
	delete(h.sessions, in.SessionID)
	h.mu.Unlock()
	inCopy := *in
	h.enqueue(in.SessionID, func(ctx context.Context) {
		if h.managed(ctx, &inCopy) {
			h.register(ctx, &inCopy, nil)
		}
	})
}

func (h *HookHandler) notification(ctx context.Context, in *hookInput) {
	if in.NotificationType != "permission_prompt" {
		return
	}
	e, ok := h.d.Oracle.Held(in.SessionID)
	if !ok {
		return
	}
	h.enqueue(in.SessionID, func(ctx context.Context) {
		h.sendState(ctx, in.SessionID, e, contract.HolderAwaitingPermission)
	})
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
