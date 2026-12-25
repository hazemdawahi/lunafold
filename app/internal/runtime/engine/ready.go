package engine

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The wait for a session's project (environment.md §10.1): a message, or a cut reply that goes on here, reaches the agent
// once the project's tools, packages and databases are there. A message is in the router's queue until its agent gets it.

// ErrNotYet is Ready's answer when the work goes on and nobody waits for it any longer.
var ErrNotYet = errors.New("the project is not ready yet")

// ReadyRequest names the project, that of the session's folder Cwd in the space, and the session that waits for it. Trusted
// looks at the folder once more: files can come in the wait, and nothing of the project's own runs without a yes to them. Old
// are paths of the space whose latest changes the holder of the cut reply could not send (pendingPaths of Continuation and of
// HandoverFrom).
type ReadyRequest struct {
	SpaceID, Cwd, SessionID string
	Trusted                 func(context.Context) bool
	Old                     []string
}

// ReadyStep is a line for the chat (§10.3). Shown false: the work begins, a line that the engine holds back until the wait
// has lasted projectReadyShowMs. Shown true: how it ended. After a shorter wait Ready says that only for a failure.
type ReadyStep struct {
	Shown              bool
	Title, Description string
}

// ready waits until the project of the session's folder is ready, at most projectReadyWaitMs. id names the wait in the keys
// of its lines, and old goes to Ready. begins goes before the first of them, and once the wait is a long one (nil: a cut
// reply); false: none may follow. cut: stop said so, or the session ended. The work goes on then: it is the project's, not the
// session's.
func (s *session) ready(ctx context.Context, id string, old []string, stop func() bool, begins func() bool) (cut bool) {
	e := s.e
	if e.d.Ready == nil || !s.trusted(ctx) {
		return false // the project's own scripts would run, and nobody trusted them here
	}
	said, end := make(chan ReadyStep), make(chan struct{})
	wait, over := context.WithCancel(context.WithoutCancel(e.runCtx()))
	defer over()
	var err error // read once end is closed
	go func() {
		defer close(end)
		err = e.d.Ready(wait, ReadyRequest{SpaceID: s.spaceID, Cwd: s.cwdRel, SessionID: s.id, Trusted: s.trusted, Old: old}, func(st ReadyStep) {
			select {
			case said <- st:
			case <-wait.Done():
			}
		})
		if err != nil && wait.Err() == nil && !errors.Is(err, ErrNotYet) {
			e.log.Warn("project not made ready", "sessionId", s.id, "code", string(contract.CodeOf(err)))
		}
	}()
	// What the chat gets goes out one after the other, beside the wait, since the router can be away. The agent's words come
	// after it.
	var out chan struct{} // closes when the newest is there; nil: nothing is on its way
	send := func(f func()) {
		before, now := out, make(chan struct{})
		out = now
		go func() {
			defer close(now)
			if before != nil {
				<-before
			}
			f()
		}()
	}
	quiet := false // read and written only by what goes out, one after the other
	long := func() {
		if first := begins; first != nil {
			send(func() { quiet = !first() })
			begins = nil
		}
	}
	line := func(which string, st ReadyStep) {
		long()
		send(func() {
			if quiet {
				return
			}
			notice, _ := contract.Marshal(map[string]string{"sessionUpdate": "notice", "severity": "info", "title": st.Title, "description": st.Description})
			_ = e.emit(ctx, s.id, s.currentEpoch(), e.event("notice:ready:"+id+":"+which, &contract.AcpUpdateData{Update: notice, Source: "runner"}))
		})
	}
	var begin ReadyStep
	began, steps, done := e.now(), said, end
	message, shown, ended, still := begins != nil, false, false, false
	for {
		if ctx.Err() != nil || stop() {
			if message && out != nil {
				<-out // what the turn says next comes after it
			}
			return true
		}
		waited := e.now().Sub(began)
		if done != nil && !ended && waited >= contract.ProjectReadyShowMs*time.Millisecond {
			long()
			if !shown && begin.Title != "" {
				shown = true
				line("begin", begin)
			}
		}
		if done != nil && waited >= contract.ProjectReadyWaitMs*time.Millisecond {
			still, steps, done = true, nil, nil
		}
		if still && shown && !ended {
			ended = true
			line("end", ReadyStep{Title: stillTitle(begin.Title), Description: "It goes on beside the reply."})
		}
		if done == nil && out == nil {
			return false
		}
		tick := e.d.Clock.NewTimer(contract.ProjectReadyPollMs * time.Millisecond)
		select {
		case st := <-steps:
			if !st.Shown {
				begin = st
			} else if !ended {
				ended = true
				if again := e.saidReady(s.id, st); shown || !again {
					line("end", st)
				}
			}
		case <-done:
			still, steps, done = errors.Is(err, ErrNotYet), nil, nil
		case <-out:
			out = nil
		case <-ctx.Done():
		case <-tick.C():
		}
		tick.Stop()
	}
}

// stillTitle is the title of a wait that ended before the work, from the one it began with: "Getting shop ready".
func stillTitle(begin string) string {
	return strings.TrimSuffix(strings.TrimPrefix(begin, "Getting "), " ready") + " is still getting ready"
}

// saidReady reports whether st is what the session said last of its project: a failure is said once (§10.3).
func (e *Engine) saidReady(sid string, st ReadyStep) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.readySaid == nil {
		e.readySaid = map[string]ReadyStep{}
	}
	again := e.readySaid[sid] == st
	e.readySaid[sid] = st
	return again
}

// ---- the message that waits ----

// awaitReady holds a message back until its project is ready. A wait of projectReadyShowMs begins the reply in the chat, and
// that turn.started only names the prompt that waits: the router keeps it in its queue until announce says that its agent
// gets it, so a lease that ends in the wait takes nothing along (D-789). The answer is t's agent. An error: that one does
// not get the message here.
func (s *session) awaitReady(t *turn, ap *agentProc, content, blocks []contract.PromptContentBlock, written func(error)) (*agentProc, error) {
	var old []string
	s.mu.Lock()
	t.waits, t.blocks = true, blocks
	if s.handing != nil {
		old = s.handing.Old
	}
	s.mu.Unlock()
	began := s.e.now()
	begins := func() bool {
		if !s.tellWait(t, content) {
			return false
		}
		written(nil) // now, for the router sends a message again that waits long for its ack
		return true
	}
	if t.message == nil { // the agent is only told to go on (goOn): no message waits, as with a cut reply
		begins = nil
	}
	over := s.ready(s.ctx, t.id, old, func() bool { return t.cut.Load() || t.cancelled.Load() }, begins)
	if t.cut.Load() || s.ctx.Err() != nil {
		return nil, errLeaving
	}
	if t.since != 0 || begins == nil && s.e.now().Sub(began) >= contract.ProjectReadyShowMs*time.Millisecond {
		go s.noteTrust(s.ctx) // files can have come in the wait, and nobody was asked about them
	}
	if over {
		return ap, nil // the owner stopped it
	}
	return s.ensureAgent(s.ctx) // another one, when the agent ended in the wait
}

// tellWait begins the reply t in the chat while its message waits; false when the session is leaving, or the router did not
// take that. Like announce it holds every state back until that is out.
func (s *session) tellWait(t *turn, content []contract.PromptContentBlock) bool {
	s.sendMu.Lock()
	s.mu.Lock()
	stays, epoch := s.phase == phaseReady && !t.cut.Load(), s.epoch
	if stays {
		s.state = contract.HolderRunning
	}
	s.mu.Unlock()
	if stays {
		ev := s.e.event(contract.TurnStartEventKey(t.id), &contract.TurnStartedData{TurnID: t.id, Source: t.source, Prompt: content, Waits: t.promptID()})
		t.since = ev.TS
		stays = s.e.emit(s.ctx, s.id, epoch, ev) == nil
	}
	s.sendMu.Unlock()
	if stays {
		s.sendState()
	}
	return stays
}

// gives is the moment in which t's agent gets its message, unless the session leaves (cut) or the owner stopped t. From here
// on it is the agent that hears of a cut or of a Stop (doRelease, cancelTurn).
func (s *session) gives(t *turn) (cut, stopped bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut, stopped = t.cut.Load(), t.cancelled.Load()
	t.waits = t.waits && cut
	return cut, stopped
}

// waits reports whether t's message still waits: its agent has nothing of it yet.
func (s *session) waits(t *turn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return t.waits
}

// cancelFiled cancels the first message of a new session, which the owner stopped before its agent had it, once it is in the
// agent's file: the session has a conversation from then on (opens).
func (s *session) cancelFiled(t *turn, ap *agentProc, message []contract.PromptContentBlock) {
	s.filed(s.ctx, message)
	select {
	case <-t.done:
	default:
		s.tellStop(t, ap)
	}
}

// filed waits until the agent's file has the message, at most acpCancelWaitMs.
func (s *session) filed(ctx context.Context, message []contract.PromptContentBlock) {
	for end := s.e.now().Add(s.e.d.Timing.AcpCancelWait); s.e.now().Before(end); {
		users, _, _ := transcriptUsers(ctx, s.ag.Adapter, s.id)
		if n := len(users); n > 0 && s.e.isMessage(s.ag, users[n-1], message) || s.e.sleep(ctx, contract.ProjectReadyPollMs*time.Millisecond) != nil {
			return
		}
	}
}

// leaveWords gives a new session's first message to its agent when the session leaves before that one had it, so that the
// session has a file (opens), and cancels it there: the file ends with the agent's note that its reply was stopped, and no
// agent goes on with the message by itself. The router has it too, and its queue alone says what becomes of it. The next holder
// finds it in the file (alreadyRan). A session that goes on with another agent's conversation leaves nothing: its change ends
// with the lease, and the session before it has the message again (handoff.md §13).
func (s *session) leaveWords(t *turn, ap *agentProc) {
	s.mu.Lock()
	blocks, handing := t.blocks, s.handing
	s.mu.Unlock()
	if !t.opens || blocks == nil || handing != nil {
		return
	}
	ctx, cancel := s.e.withTimeout(context.WithoutCancel(s.ctx), s.e.d.Timing.AcpCancelWait)
	defer cancel()
	if users, _, _ := transcriptUsers(ctx, s.ag.Adapter, s.id); len(users) > 0 {
		return // it had it
	}
	s.tellPrompt(t, blocks)
	over := make(chan struct{})
	go func() {
		defer close(over)
		_, _ = ap.acp.PromptNotify(ctx, s.id, blocks, func(error) {})
	}()
	s.filed(ctx, blocks)
	_ = ap.acp.Cancel(s.id)
	<-over
	if ctx.Err() != nil { // no answer: it can work on the message still
		ap.stopping.Store(true)
		_ = ap.proc.Kill()
	}
}
