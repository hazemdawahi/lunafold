package claude

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// The hooks of a person's own terminal while Lunafold has no sessions of its own (agents.md §4.1, D-1097 to D-1100). A lease
// means that a reply runs. A prompt is held back for three reasons only, each once, and sent again it goes through.

// holdReason is why a prompt is held back; "": it is not.
type holdReason string

const (
	holdRunning holdReason = "running" // another computer answers in the session
	holdBehind  holdReason = "behind"  // another computer has messages that the router lacks
	holdOld     holdReason = "old"     // the stored conversation has messages that this terminal lacks
)

// oldNotice is what a terminal hears at its start; device has the newer messages. twice: another window of this computer has
// the session open too, and the file is not replaced before that one is closed as well.
func oldNotice(device, sessionID string, twice bool) string {
	how := ". Close it here and open it again: claude --resume "
	if twice {
		how = ". It is open in another window on this computer too. Close both, then open it again: claude --resume "
	}
	return "Lunafold: this session has newer messages from " + device + how + sessionID + "."
}

// holdText is what a prompt that is held back shows (agents.md §4.4).
func holdText(why holdReason, device, sessionID string, twice bool) string {
	switch why {
	case holdRunning:
		return "Lunafold: " + device + " is still answering in this session, or waits for your answer there. When it is done, close the session here" +
			" and open it again: claude --resume " + sessionID + ". To go on here now, send your message again."
	case holdBehind:
		return "Lunafold: the newest messages of this session are still on " + device + ". They come by themselves once it is on and online." +
			" Then close the session here and open it again: claude --resume " + sessionID + ". To go on without them, send your message again."
	}
	return oldNotice(device, sessionID, twice) + " To go on without them, send your message again."
}

// promptHeld holds a prompt back. Its words stay on the screen, since the text says to send them again.
func promptHeld(text string) contract.HookReply {
	return replyJSON(struct {
		Decision string       `json:"decision"`
		Reason   string       `json:"reason"`
		Specific hookSpecific `json:"hookSpecificOutput"`
	}{"block", text, hookSpecific{HookEventName: "UserPromptSubmit"}})
}

// way is what somebody who sends a message again has read, and what came of it.
type way struct {
	own  bool                     // it goes its own way: nothing holds it back, and it takes no lease
	held map[holdReason]time.Time // when each reason held a prompt back first, since one went through that nothing held back
}

// typedSession is what the handler knows of a session that people type in here.
type typedSession struct {
	terminals map[int64]*typedTerminal // by the pid of their claude; 0: unknown
	program   way                      // of the programs that send its messages: each can come from a claude of its own
	at        hookInput                // its id, folder and file, as its hooks named them
	known     bool                     // the router said yes to its registration
	idle      int64                    // the epoch under which it said that it rests; 0: not since the last prompt
	sent      fileStamp                // its file as it was before the upload at that rest; zero: nothing went up
	restAt    time.Time                // from then on its lease goes back
	resting   bool                     // the end of its reply is on its way (typedRests)
	watched   bool                     // watchTyped runs
	asking    bool                     // askTyped runs
	again     *int64                   // the terminal of a prompt or a tool that came meanwhile: it asks after it
}

// typedTerminal is one terminal of a session.
type typedTerminal struct {
	*way              // its own, new each time that it opens the session; of a program typedSession.program
	since   time.Time // when it was seen first
	opened  time.Time // it read the conversation after this; zero: nobody knows
	began   time.Time // when its prompt or tool was let through; ahead while a prompt is being looked at
	runs    bool      // a reply runs in it, or a prompt is being looked at
	prompt  bool      // that reply began with a prompt, not with a helper that works on
	refused bool      // another computer has the session, or newer words: this reply takes no lease
}

func (h *HookHandler) backgroundOnly() bool { return h.d.Adapter.opts.BackgroundOnly }

// typedLocked is the state of the session of a hook and of its terminal pid, made when there is none. h.mu is held.
func (h *HookHandler) typedLocked(in *hookInput, pid int64) (*typedSession, *typedTerminal) {
	ts := h.typed[in.SessionID]
	if ts == nil {
		ts = &typedSession{terminals: map[int64]*typedTerminal{}, at: hookInput{SessionID: in.SessionID, Cwd: in.Cwd}}
		h.typed[in.SessionID] = ts
	}
	if in.TranscriptPath != "" {
		ts.at.TranscriptPath = in.TranscriptPath
	}
	t := ts.terminals[pid]
	if t == nil {
		t = &typedTerminal{way: &way{}, since: time.Now(), opened: h.openedLocked(pid)}
		ts.terminals[pid] = t
	}
	if pid > 0 {
		h.hooked[pid] = time.Now()
	}
	return ts, t
}

// openedLocked is a time before which the claude pid cannot have read the session that it has open from now on: its start, or
// the last hook that it ran before, in whatever session. Zero: nobody knows. h.mu is held.
func (h *HookHandler) openedLocked(pid int64) time.Time {
	at, ok := proc.Started(int(pid))
	if !ok {
		return time.Time{}
	}
	// A Mac and a PC tell it by the wall clock alone, which somebody can set. With Go's own clock in it, it compares rightly
	// with the time at which a conversation came (overtaken).
	now := time.Now()
	at = now.Add(at.Sub(now))
	for p := range h.hooked {
		if !proc.Alive(int(p)) {
			delete(h.hooked, p)
		}
	}
	if last := h.hooked[pid]; last.After(at) {
		return last
	}
	return at
}

// overtaken reports whether a conversation from another computer took the place of the one here after a terminal read it: what
// it writes stands behind words that it never showed, though the two files are the same.
func (h *HookHandler) overtaken(sid string, opened time.Time) bool {
	p, ok := h.d.Ahead.(contract.SessionPlaced)
	return ok && !opened.IsZero() && opened.Before(p.PlacedAt(sid))
}

// openTwice reports whether another claude of this computer has the session open too.
func (h *HookHandler) openTwice(sid string, pid int64) bool {
	_, pids := h.d.Adapter.SessionOpen(sid)
	return pid > 0 && slices.ContainsFunc(pids, func(p int) bool { return int64(p) != pid })
}

// runs reports whether a reply runs in a terminal of the session that may have its lease, but for the terminal except.
func (ts *typedSession) runs(except *typedTerminal) bool {
	for _, t := range ts.terminals {
		if t != except && t.runs && !t.own && !t.refused {
			return true
		}
	}
	return false
}

// said reports whether the router heard under epoch that the session rests, with every word that its file has now.
func (ts *typedSession) said(epoch int64, now fileStamp) bool {
	return ts.idle == epoch && (ts.sent == fileStamp{} || ts.sent == now)
}

func (h *HookHandler) typedPID(ctx context.Context, sid string) int64 {
	if att := h.attachment(ctx, sid); att.PID != nil {
		return *att.PID
	}
	return 0
}

// computerName is the name of a device for the texts.
func (h *HookHandler) computerName(id string) string { return h.nameOf(id, "another computer") }

// inTime is the answer of fn, or false when ctx ended first.
func inTime[T any](ctx context.Context, fn func() T) (out T, ok bool) {
	ch := make(chan T, 1)
	go func() { ch <- fn() }()
	select {
	case out = <-ch:
		return out, true
	case <-ctx.Done():
		return out, false
	}
}

type aheadAnswer struct {
	ahead  bool
	device string
	err    error
}

// isAhead asks whether the stored conversation has words that the copy here lacks (contract.StoredAhead).
func (h *HookHandler) isAhead(ctx context.Context, sid string, stored *contract.TranscriptRef) aheadAnswer {
	if h.d.Ahead == nil {
		return aheadAnswer{}
	}
	a, ok := inTime(ctx, func() (a aheadAnswer) {
		a.ahead, a.device, a.err = h.d.Ahead.StoredAhead(ctx, sid, stored)
		return a
	})
	if !ok {
		a.err = ctx.Err()
	}
	return a
}

// knownAhead is isAhead for what this device knows is stored, within hookFastPathMs.
func (h *HookHandler) knownAhead(ctx context.Context, sid string) aheadAnswer {
	ctx, cancel := context.WithTimeout(ctx, h.fast)
	defer cancel()
	return h.isAhead(ctx, sid, nil)
}

// typedStart is SessionStart: the session is registered and takes no lease, and an old copy is said at once. It waits for
// nothing but that look: the registration goes from the session's queue.
func (h *HookHandler) typedStart(ctx context.Context, in *hookInput) contract.HookReply {
	sid := in.SessionID
	h.resolveAsks(sid)
	if !h.managed(ctx, in) {
		return contract.HookReply{}
	}
	h.d.Adapter.SetAttachment(sid, h.attachment(ctx, sid))
	h.session(sid, true)
	pid := h.typedPID(ctx, sid)
	h.mu.Lock()
	if ts := h.typed[sid]; ts != nil && in.Source != "compact" { // that is the same terminal, which may go its own way
		delete(ts.terminals, pid)
	}
	ts, t := h.typedLocked(in, pid)
	at, opened := ts.at, t.opened
	h.mu.Unlock()
	h.enqueue(sid, func(ctx context.Context) { h.typedRegister(ctx, &at) })
	if a := h.knownAhead(ctx, sid); a.err == nil && a.ahead || h.overtaken(sid, opened) {
		return systemMessage(oldNotice(h.computerName(a.device), sid, h.openTwice(sid, pid)))
	}
	return contract.HookReply{}
}

// typedRegister registers a session with the terminal that has it now, and reports whether the router said yes.
func (h *HookHandler) typedRegister(ctx context.Context, at *hookInput) bool {
	err := h.register(ctx, at, h.d.Adapter.Attachment(at.SessionID))
	h.mu.Lock()
	defer h.mu.Unlock()
	if ts := h.typed[at.SessionID]; ts != nil && err == nil {
		ts.known = true
	}
	return err == nil
}

// typedPrompt is UserPromptSubmit.
func (h *HookHandler) typedPrompt(ctx context.Context, in *hookInput) contract.HookReply {
	came, sid := time.Now(), in.SessionID
	h.resolveAsks(sid)
	if !h.managed(ctx, in) {
		return contract.HookReply{}
	}
	h.session(sid, true)
	pid := h.typedPID(ctx, sid)
	window, typed := h.d.Adapter.inWindow(pid), !scheduledPrompt[in.Source]
	h.mu.Lock()
	ts, t := h.typedLocked(in, pid)
	if !window {
		t.way = &ts.program
	}
	again := func(why holdReason) bool { // somebody has read the text and sends it again
		at, heard := t.held[why]
		return heard && typed && came.Sub(at) >= h.again
	}
	t.runs, t.prompt, t.refused, t.began = true, true, false, came.Add(h.promptMax) // a lease that is here stays from now on
	own, anyway, opened, most := t.own, !t.own && again(holdBehind), t.opened, h.promptMax
	h.mu.Unlock()
	if own { // nothing holds it back, so nothing is waited for
		most = h.fast
	}
	ctx, cancel := context.WithDeadline(ctx, came.Add(most))
	defer cancel()
	if !own {
		h.waitBack(ctx)
	}
	res, err := h.askLease(ctx, in, anyway)
	overtaken := h.overtaken(sid, opened)
	why, device := h.whyHold(ctx, sid, res, err, overtaken)

	h.mu.Lock()
	held := false
	switch {
	case why == "" && err == nil: // the terminal's text is the session's
		t.own, t.held = false, nil
	case why == "" || t.own: // nobody could say, or nothing holds it back any more
	case !typed: // nobody reads a text there, and a loop or a helper would end without a word
		t.refused = true
	case again(why):
		t.own = true
	default:
		held = true
		if _, heard := t.held[why]; !heard {
			if t.held == nil {
				t.held = map[holdReason]time.Time{}
			}
			t.held[why] = time.Now()
		}
	}
	t.runs, t.began = !held, time.Now()
	alone, back := t.own || t.refused, why != "" && err == nil && !ts.runs(t)
	h.mu.Unlock()
	if back {
		epoch := res.Lease.Epoch
		h.typedLeased(sid, epoch, in.TranscriptPath) // watched, for the case that the release does not arrive
		h.mu.Lock()
		ts.idle, ts.sent, ts.restAt = epoch, fileStamp{}, time.Now()
		h.mu.Unlock()
		h.background(func(ctx context.Context) {
			h.mu.Lock()
			rests := ts.idle == epoch && !ts.runs(nil) // no other prompt came meanwhile
			h.mu.Unlock()
			if rests {
				_ = h.d.Leases.ReleaseLease(ctx, sid, epoch)
			}
		})
	}
	if held {
		return promptHeld(holdText(why, h.computerName(device), sid, h.openTwice(sid, pid)))
	}
	if overtaken {
		h.d.Ahead.(contract.SessionPlaced).GoesOwnWay(sid)
	}
	switch {
	case alone: // no lease, so nothing to say of this reply
	case err == nil:
		h.typedLeased(sid, res.Lease.Epoch, in.TranscriptPath)
		h.startTurn(in, res.Lease.Epoch)
	default: // under a lease that only waits for the connection the reply has a name all the same
		h.startTurn(in, h.epochNow(sid))
		h.askTyped(in, pid)
	}
	return contract.HookReply{}
}

// whyHold is why a prompt is to be held back after the answer to its lease.request, and the device that the text names. One
// of an overtaken terminal is, whatever the comparison says and also without an answer: the newer words are here. When the
// router is only slow, what this device knows is stored counts, as at a start.
func (h *HookHandler) whyHold(ctx context.Context, sid string, res contract.LeaseRequestResult, err error, overtaken bool) (holdReason, string) {
	if contract.IsCode(err, contract.CodeLeaseHeld) {
		var e *contract.Error
		if errors.As(err, &e) && e.Details["why"] == string(holdBehind) {
			return holdBehind, holderOf(err)
		}
		return holdRunning, holderOf(err)
	}
	switch {
	case overtaken && err == nil && res.Transcript != nil:
		return holdOld, res.Transcript.DeviceID
	case overtaken:
		return holdOld, h.knownAhead(ctx, sid).device
	case contract.IsCode(err, contract.CodeUnavailable) && h.connected():
		if a := h.knownAhead(ctx, sid); a.err == nil && a.ahead {
			return holdOld, a.device
		}
		return "", ""
	case err != nil || res.Transcript == nil:
		return "", ""
	}
	a, writer := h.isAhead(ctx, sid, res.Transcript), res.Transcript.DeviceID
	if writer == "" {
		writer = a.device
	}
	if a.ahead || a.err != nil && writer != "" && writer != res.Lease.HolderDeviceID {
		return holdOld, writer
	}
	return "", ""
}

// askLease asks for the lease within hookFastPathMs; a late answer is an unavailable error. A session that the router does not
// know, since its registration was lost, is registered first.
func (h *HookHandler) askLease(ctx context.Context, at *hookInput, anyway bool) (contract.LeaseRequestResult, error) {
	ctx, cancel := context.WithTimeout(ctx, h.fast)
	defer cancel()
	type result struct {
		res contract.LeaseRequestResult
		err error
	}
	r, ok := inTime(ctx, func() (r result) {
		for range 2 {
			r.res, r.err = h.d.Leases.AskLease(ctx, at.SessionID, contract.RunnerTUI, "tui_prompt", anyway)
			if !contract.IsCode(r.err, contract.CodeSessionNotFound) || !h.typedRegister(ctx, at) {
				break
			}
		}
		return r
	})
	if !ok {
		return r.res, contract.Errorf(contract.CodeUnavailable, "lease request: %v", ctx.Err())
	}
	return r.res, r.err
}

// typedLeased notes the lease of epoch for the session's reply, and has it watched until it ends.
func (h *HookHandler) typedLeased(sid string, epoch int64, transcript string) {
	s := h.session(sid, true)
	h.mu.Lock()
	defer h.mu.Unlock()
	s.ours[epoch], s.attachEpoch, s.elsewhere = true, epoch, false
	h.watchLocked(sid, transcript).idle = 0
}

// watchLocked has the lease of a session watched (watchTyped). h.mu is held.
func (h *HookHandler) watchLocked(sid, transcript string) *typedSession {
	ts := h.typed[sid]
	if ts == nil { // its terminal closed meanwhile: the lease goes back
		ts = &typedSession{terminals: map[int64]*typedTerminal{}, at: hookInput{SessionID: sid}}
		h.typed[sid] = ts
	}
	if transcript != "" {
		ts.at.TranscriptPath = transcript
	}
	if !ts.watched && h.exits.Err() == nil {
		ts.watched = true
		h.watchers.Add(1)
		go h.watchTyped(sid, ts)
	}
	return ts
}

// typedTool is PreToolUse. It stops no tool and holds none up: a reply that runs without a lease asks for one meanwhile.
func (h *HookHandler) typedTool(ctx context.Context, in *hookInput) contract.HookReply {
	h.rememberTool(in)
	sid := in.SessionID
	if _, held := h.d.Oracle.Held(sid); held || !h.connected() {
		return contract.HookReply{} // Ready asks once the connection is back
	}
	pid := h.typedPID(ctx, sid)
	h.mu.Lock()
	_, t := h.typedLocked(in, pid)
	asks := !t.own && !t.refused
	t.prompt = t.prompt && t.runs
	t.runs, t.began = true, time.Now()
	h.mu.Unlock()
	if asks && h.managed(ctx, in) {
		h.askTyped(in, pid)
	}
	return contract.HookReply{}
}

// askTyped asks in the background for the lease of the reply that runs in terminal pid, until there is an answer. One that
// this device had before has to be over first: it may only wait for the connection. Who comes while it asks has a question of
// its own after it: the one that is on its way can just be failing, and this may be the last tool of the reply.
func (h *HookHandler) askTyped(in *hookInput, pid int64) {
	sid := in.SessionID
	h.mu.Lock()
	ts, t := h.typedLocked(in, pid)
	if ts.asking {
		ts.again = &pid
		h.mu.Unlock()
		return
	}
	ts.asking = true
	at := ts.at
	h.mu.Unlock()
	h.background(func(context.Context) {
		defer func() {
			h.mu.Lock()
			again := ts.again
			ts.asking, ts.again = false, nil
			open := again != nil && ts.terminals[*again] != nil
			h.mu.Unlock()
			if open {
				h.askTyped(&at, *again)
			}
		}()
		ctx, cancel := context.WithTimeout(h.exits, contract.LeaseTtlMs*time.Millisecond)
		defer cancel()
		for wait := h.pollEvery; h.connected(); {
			h.mu.Lock()
			asks := ts.terminals[pid] == t && t.runs && !t.own && !t.refused
			h.mu.Unlock()
			if epoch, held := h.d.Oracle.Held(sid); held || !asks {
				if held { // the answer to a hook that waited no longer
					h.typedGoesOn(sid, t, epoch)
				}
				return
			}
			if h.private(ctx, sid, "") {
				return
			}
			if h.epochNow(sid) == 0 {
				res, err := h.askLease(ctx, &at, false)
				switch {
				case err == nil:
					h.typedLeased(sid, res.Lease.Epoch, at.TranscriptPath)
					h.typedGoesOn(sid, t, res.Lease.Epoch)
					return
				case contract.IsCode(err, contract.CodeLeaseHeld):
					h.mu.Lock()
					t.refused = true
					h.mu.Unlock()
					return
				case !contract.IsCode(err, contract.CodeUnavailable):
					return // the next tool asks again
				}
				wait = contract.TerminalWatchMs * time.Millisecond // the answer came too late
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	})
}

// typedGoesOn tells the router that the reply of t runs, under the lease that came in its middle.
func (h *HookHandler) typedGoesOn(sid string, t *typedTerminal, epoch int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sid]
	if s == nil || !t.runs || t.own || t.refused || s.turnEpoch == epoch {
		return // it ended meanwhile, and watchTyped gives the lease back; or the router knows it
	}
	untold := s.turnID != "" && s.turnEpoch == 0
	s.turnEpoch = epoch
	switch {
	case len(s.asks) > 0:
		h.sayAskedLocked(sid, s, epoch)
	case untold:
		h.sayStarted(sid, s.turnID, s.turnBegan, s.scheduled, epoch)
	default:
		h.enqueue(sid, func(ctx context.Context) { h.sendState(ctx, sid, epoch, contract.HolderRunning) })
	}
}

// typedReady registers every session that the router did not say yes to, and asks for the lease of every reply that runs
// without one, once the connection is back.
func (h *HookHandler) typedReady() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sid, ts := range h.typed {
		at := ts.at
		if !ts.known && len(ts.terminals) > 0 {
			h.enqueue(sid, func(ctx context.Context) { h.typedRegister(ctx, &at) })
		}
		for pid, t := range ts.terminals {
			if t.runs && !t.own && !t.refused {
				h.wg.Add(1)
				go func() {
					defer h.wg.Done()
					h.askTyped(&at, pid)
				}()
			}
		}
	}
}

// endedTurn is a reply that ended.
type endedTurn struct {
	id      string
	epoch   int64
	began   time.Time
	reason  contract.TurnEndReason
	err     *contract.ErrorBody
	refused bool // it took no lease
}

// typedEnd is Stop, StopFailure and Interrupt.
func (h *HookHandler) typedEnd(ctx context.Context, in *hookInput, reason contract.TurnEndReason, errBody *contract.ErrorBody) {
	sid := in.SessionID
	h.resolveAsks(sid)
	s := h.session(sid, false)
	if s == nil {
		return
	}
	pid := h.typedPID(ctx, sid)
	h.mu.Lock()
	defer h.mu.Unlock()
	ts, t := h.typedLocked(in, pid)
	t.runs = false
	if t.own || ts.runs(t) {
		return // the session's reply is another one
	}
	turn := endedTurn{s.turnID, s.turnEpoch, s.turnBegan, reason, errBody, t.refused}
	s.turnID, s.turnEpoch, s.rests, ts.resting = "", 0, true, true
	h.enqueue(sid, func(ctx context.Context) { h.typedRests(ctx, sid, ts, in.TranscriptPath, &turn) })
}

// typedRests is the end of a reply, on the session's queue: once the file is quiet the conversation goes up, and then the
// session says that it rests, which lets any other computer go on (modes.md §5.7). A prompt that came meanwhile goes on
// under the same lease. turn is nil when nobody here saw it end.
func (h *HookHandler) typedRests(ctx context.Context, sid string, ts *typedSession, transcript string, turn *endedTurn) {
	defer func() {
		h.mu.Lock()
		ts.resting = false
		h.mu.Unlock()
	}()
	h.waitQuiet(ctx, h.transcriptOf(ctx, sid, transcript))
	var epoch int64
	if turn == nil || !turn.refused { // else a lease that is here now is another reply's
		epoch = h.confirmedEpoch(ctx, sid)
	}
	if h.private(ctx, sid, "") {
		return // watchTyped gives the lease back
	}
	if turn != nil && turn.id != "" && turn.epoch > 0 && epoch > 0 {
		ev, err := contract.NewEvent(contract.TurnEndEventKey(turn.id), h.d.Clock.Now().UnixMilli(),
			contract.TurnEndedData{TurnID: turn.id, StopReason: turn.reason, Error: turn.err})
		if err == nil {
			_, _ = h.d.Events.Canonical(ctx, sid, turn.epoch, []contract.CanonicalEventInput{ev})
		}
	}
	h.typedIdle(ctx, sid, ts, epoch)
	if turn == nil {
		return
	}
	if turn.err != nil && turn.err.Code == contract.CodeAgentAuthFailed && h.d.OnAuthFailed != nil {
		h.d.OnAuthFailed(sid)
	}
	if turn.id != "" && turn.reason == contract.TurnEndEndTurn && h.d.OnReply != nil {
		h.d.OnReply(turn.began)
	}
}

// typedIdle sends the conversation up and says idle under epoch, unless a reply runs.
func (h *HookHandler) typedIdle(ctx context.Context, sid string, ts *typedSession, epoch int64) {
	h.mu.Lock()
	runs := ts.runs(nil)
	h.mu.Unlock()
	if epoch == 0 || runs {
		return
	}
	h.mu.Lock()
	transcript := ts.at.TranscriptPath
	h.mu.Unlock()
	sent := stampOf(h.transcriptOf(ctx, sid, transcript))
	if r, ok := h.d.Leases.(contract.SessionResting); ok {
		_, _ = r.FlushConversation(ctx, sid, epoch) // the release says it when that failed
	}
	h.mu.Lock()
	if runs = ts.runs(nil); !runs {
		ts.idle, ts.sent, ts.restAt = epoch, sent, time.Now().Add(h.rest)
	}
	h.mu.Unlock()
	if !runs {
		h.stateMsg(ctx, sid, epoch, contract.HolderIdle, nil)
	}
}

// confirmedEpoch is the epoch of the lease held here. One that waits for the connection is waited for; 0: there is none.
func (h *HookHandler) confirmedEpoch(ctx context.Context, sid string) int64 {
	for {
		if e, held := h.d.Oracle.Held(sid); held {
			return e
		}
		if h.epochNow(sid) == 0 {
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-h.exits.Done():
			return 0
		case <-time.After(h.pollEvery):
		}
	}
}

// fileStamp tells one state of a file from another; zero: there is no file.
type fileStamp struct{ size, at int64 }

func stampOf(path string) fileStamp {
	st, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{st.Size(), st.ModTime().UnixNano()}
}

// transcriptOf is the session's file, path when the hook named it.
func (h *HookHandler) transcriptOf(ctx context.Context, sid, path string) string {
	if path == "" {
		if f, err := h.d.Adapter.Locate(ctx, sid); err == nil {
			return f.Transcript
		}
	}
	return path
}

// watchTyped gives the lease of a session back once no reply runs in it, and ends with the lease. It also finds the replies
// that end without a hook: their claude is gone, or another hook of the person stopped the prompt.
func (h *HookHandler) watchTyped(sid string, ts *typedSession) {
	defer h.watchers.Done()
	var last fileStamp
	changed, idle := time.Now(), false
	for {
		select {
		case <-h.exits.Done():
			return
		case <-time.After(h.watchEvery):
		}
		h.mu.Lock()
		epoch, held := h.d.Oracle.Held(sid)
		if !held && h.stateEpoch(sid, h.sessions[sid].lastEpoch()) == 0 {
			ts.watched = false
			h.forgetTypedLocked(sid, ts)
			h.mu.Unlock()
			return
		}
		transcript := ts.at.TranscriptPath
		h.mu.Unlock()
		if !held {
			continue // the connection is away: nothing goes back before it is there
		}
		if h.private(h.exits, sid, "") {
			h.leave(sid)
			continue
		}
		now := stampOf(h.transcriptOf(h.exits, sid, transcript))
		if now != last {
			last, changed, idle = now, time.Now(), false
		}
		quiet := time.Since(changed)
		if quiet >= h.rest && !idle {
			state, err := h.d.Adapter.TurnState(h.exits, sid)
			idle = err != nil && now == fileStamp{} || state == contract.TurnIdle
		}
		h.mu.Lock()
		for pid, t := range ts.terminals {
			gone := pid > 0 && !proc.AliveSince(int(pid), t.since)
			// Claude Code works on a prompt before its first line is in the file: its list of live sessions says so.
			over := idle && quiet >= h.rest && time.Since(t.began) >= h.rest && !(t.prompt && h.d.Adapter.terminalStatus(pid) == "busy")
			if t.runs && (gone || over) {
				t.runs = false
			}
			if gone {
				delete(ts.terminals, pid)
			}
		}
		rests, said := !ts.runs(nil) && !ts.resting, ts.said(epoch, now)
		back := rests && said && !time.Now().Before(ts.restAt)
		if rests && !said && quiet >= h.quiet {
			ts.resting = true
			if s := h.sessions[sid]; s != nil {
				s.turnID, s.turnEpoch, s.rests = "", 0, true
			}
			h.enqueue(sid, func(ctx context.Context) { h.typedRests(ctx, sid, ts, transcript, nil) })
		}
		h.mu.Unlock()
		if back {
			_ = h.d.Leases.ReleaseLease(h.base, sid, epoch) // still held after it: once more
		}
	}
}

// lastEpoch is the lease that the session's terminal had last, 0 once it is over.
func (s *hookSession) lastEpoch() int64 {
	if s == nil {
		return 0
	}
	return s.attachEpoch
}

// forgetTypedLocked drops what is known of a session that no terminal has open, but for what held a program's message back:
// the next one can come from a claude of its own. h.mu is held.
func (h *HookHandler) forgetTypedLocked(sid string, ts *typedSession) {
	if len(ts.terminals) > 0 || ts.watched || h.typed[sid] != ts {
		return
	}
	delete(h.sessions, sid)
	if !ts.program.own && len(ts.program.held) == 0 {
		delete(h.typed, sid)
	}
}

// typedClose is SessionEnd. The hook runs while its claude still lives, and an open file is never replaced: once the process
// is gone and no other one has the session open, the lease goes back, if there is one, and the agent state looks at once.
func (h *HookHandler) typedClose(ctx context.Context, in *hookInput) {
	sid, transcript := in.SessionID, in.TranscriptPath
	h.resolveAsks(sid)
	pid := h.typedPID(ctx, sid)
	h.d.Adapter.SetAttachment(sid, nil)
	h.mu.Lock()
	ts, _ := h.typedLocked(in, pid)
	delete(ts.terminals, pid)
	h.mu.Unlock()
	end := *in
	h.enqueue(sid, func(ctx context.Context) {
		if !h.managed(ctx, &end) {
			return
		}
		_ = h.register(ctx, &end, nil)
		h.wg.Add(1) // this task keeps the count above zero
		go func() {
			defer h.wg.Done()
			if !h.unopened(h.exits, sid, pid, h.exitMax) {
				return
			}
			h.enqueue(sid, func(ctx context.Context) {
				if h.exits.Err() != nil || !h.unopened(ctx, sid, pid, 0) {
					return
				}
				if epoch, held := h.d.Oracle.Held(sid); held {
					file := h.transcriptOf(ctx, sid, transcript)
					now := stampOf(file)
					h.mu.Lock()
					said := ts.said(epoch, now)
					h.mu.Unlock()
					if !said {
						h.waitQuiet(ctx, file)
						h.typedIdle(ctx, sid, ts, epoch)
					}
					_ = h.d.Leases.ReleaseLease(ctx, sid, epoch)
				}
				if h.d.Closed != nil {
					h.d.Closed(sid, 0)
				}
				h.mu.Lock()
				h.forgetTypedLocked(sid, ts)
				h.mu.Unlock()
			})
		}()
	})
}

// ---- the connection ----

func (h *HookHandler) connected() bool {
	return h.d.Router == nil || h.d.Router.State() == contract.ConnReady
}

// onConn notes when the connection was ready last, and since when it is away.
func (h *HookHandler) onConn(st contract.ConnState) {
	now := h.d.Clock.Now().Round(0) // by the wall clock: the other one stops in a sleep
	h.mu.Lock()
	defer h.mu.Unlock()
	if st == contract.ConnReady {
		h.ready, h.away = now, time.Time{}
	} else if h.away.IsZero() {
		h.away = now
	}
}

// waitBack waits for a connection that is just coming back.
func (h *HookHandler) waitBack(ctx context.Context) {
	for !h.connected() && time.Now().Before(h.backUntil()) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(h.pollEvery):
		}
	}
}

// backUntil is until when prompts wait for the connection: once for each break, hookComeBackMs when a sleep made it, else
// hookFastPathMs. After reconnectMaxMs without one the hub is plainly away, and nobody waits for it.
func (h *HookHandler) backUntil() time.Time {
	var woke time.Time
	if w, ok := h.d.Leases.(contract.WakeTeller); ok {
		woke = w.WokeAt().Round(0)
	}
	recent := contract.ReconnectMaxMs * time.Millisecond
	h.mu.Lock()
	defer h.mu.Unlock()
	since, most := h.away, h.fast
	if woke.After(h.ready) && h.away.Sub(woke) <= recent { // a dead line can show a moment after the wake
		since, most = woke, h.comeBack
	}
	if !since.Equal(h.breakOf) && h.d.Clock.Now().Round(0).Sub(since) <= recent {
		h.breakOf, h.backBy = since, time.Now().Add(most)
	}
	return h.backBy
}
