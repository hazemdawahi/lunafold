package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/acp"
)

type phase int

const (
	phaseAcquiring phase = iota
	phaseReady
	phaseReleasing
	phaseFenced
	phaseDone
)

// maxPendingPaths bounds continuation.pendingPaths (handoff.md §2.1).
const maxPendingPaths = contract.PendingPathsMax

// session is one ACP session held by this device under one epoch.
type session struct {
	e      *Engine
	ag     Agent // the agent of the session's kind, the same for as long as the session is here
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{} // closed when the session ended (released, lost)

	mu         sync.Mutex
	epoch      int64
	spaceID    string
	cwdRel     string
	cwdAbs     string
	phase      phase
	agent      *agentProc
	turn       *turn
	turnEnd    time.Time // when the last turn of this lease ended (zero: none did)
	inputs     map[string]*input
	revokeEnd  *contract.ContinuationReason
	idleStop   chan struct{}
	started    map[string]bool
	snapshot   contract.SessionSnapshot
	options    []contract.AcpSessionConfigOption // as the agent sent them; the snapshot has them with the names of its models
	answered   string                            // the model of the last reply since the chosen one was chosen (models.go)
	state      contract.HolderState
	grantCont  *contract.Continuation
	crashCont  *contract.Continuation // a reply whose agent crashed, until it goes on here or a prompt runs (announce)
	grantTrust *contract.TrustGrant   // lease.granted's trust: the router's records of the folder (nil: none)
	fenceCut   *contract.Continuation
	touched    []string
	lastUsage  json.RawMessage
	restarts   int
	detect     chan struct{}
	replacing  bool // a new agent takes the place of one that crashed, and the reply may go on (endTurn)
	// ended: the last reply in the conversation had its end when the agent started, which goes on with nothing by itself
	// then. wentOn: it did, before anybody watched for that (watchForBuiltIn).
	ended, wentOn bool
	lastUpdate    time.Time
	resumeFrom    contract.ResumeFrom
	lastHolder    bool
	moved         atomic.Bool // no prompt of this lease yet, and another device had the last one
	// stateSent: the cut reply that this lease came with is dealt with (handoff.md §11 rule 5): a running, an
	// awaiting_permission or an idle with cutReply done was acked; with none granted, any state was. Until then doRelease
	// hands grantCont on. cutDone: the holder looked, and nothing is left to go on with, which its next idle says.
	stateSent, cutDone bool
	// owed is the cut reply whose message still has to go to the agent (sendAgain); began are the replies that began under
	// this lease.
	owed  *contract.Continuation
	began []string
	asks  bool // the next prompt asks about the project's values (asksNext)
	// stopped: the owner's Stop came before the cut reply went on here (cancelTurn).
	stopped bool
	// handing is what the next prompt brings along of the conversation that another agent had, nil when nothing; before are
	// the sessions that had it, nil unless this lease made the session or finished its change of the agent.
	handing *handing
	before  []stint
	// taking is closed once the session takes work or ends: a question its agent asks before waits for it.
	taking     chan struct{}
	takingOnce sync.Once
	// modes is what the agent's updates say of its mode, modeCalls the session/set_mode calls under way. modeWanted is
	// the mode of this lease (session.create, session.set_mode, the one ensureMode set after a resume), or a mode this
	// device takes that the agent went to by itself since; it is set again on an agent that starts later. grantMode is
	// the mode the router knew at the grant. modeTail ends when the newest queued session.set_mode ended (mode.go).
	modes      modeSeen
	modeCalls  int
	modeWanted string
	grantMode  string
	modeSent   chan struct{} // closes when the newest record of a mode went out, or failed: one goes after the other (update)
	modeTail   chan struct{}
	// picked is the owner's pick among OwnerYesModes for this lease, "" for every other mode (modes.md §6.1): nothing but
	// session.create, session.set_mode and lease.granted sets it, and only while his yes covers it here. planned: he put
	// the session into Plan under his pick, so only his answer or his next pick leads back into the picked mode.
	// unprompted: made here and no prompt ran yet, so there is no transcript that another agent could resume.
	picked     string
	planned    bool
	unprompted bool
	// startMu lets one caller at a time start the agent: a turn, a restart and a mode change can
	// each find none running (ensureAgent).
	startMu  sync.Mutex
	arriving func() // ends the arrives of a part that runs, and waits for its end (partArrives); guarded by mu
	relOnce  sync.Once
	doneOnce sync.Once // closes done
	// sendMu orders session.state sends: each one reads the state current when its turn comes,
	// so a send that waited (suspended lease, reconnect) never lands after a newer state.
	sendMu sync.Mutex
}

// modeSeen is what an agent's updates said of its mode so far.
type modeSeen struct {
	named    int    // updates that named a mode: a current_mode_update, or a config option
	now      string // the last mode named
	updates  int    // the current_mode_update among them: the records the router gets
	recorded string // the last of those
}

type agentProc struct {
	proc     contract.AgentProcess
	acp      *acp.Client
	exited   chan struct{}
	stopping atomic.Bool
	started  time.Time    // before its credential was read
	opened   string       // the pick it was opened for (D-375); "": closed to every mode of OwnerYesModes, or to be replaced (pick)
	told     atomic.Int64 // when it got its first message, in Unix milliseconds (0: it has none)
	// cancelling is held from a cut until its session/cancel was written: whoever stops the agent meanwhile
	// closes its input only then.
	cancelling sync.Mutex
	// id is the session (or session.create request) it serves, s that session under the lease it was started
	// for (nil: a create's, until its session is there); both guarded by Engine.mu.
	id string
	s  *session
}

// serves reports whether the agent can go to mode: to one of OwnerYesModes only when it was opened for it, or for one
// after it in that list (modes.md §6.1).
func (ap *agentProc) serves(mode string) bool {
	return slices.Index(contract.OwnerYesModes, mode) <= slices.Index(contract.OwnerYesModes, ap.opened)
}

type turn struct {
	id    string
	began time.Time // when its prompt went to the agent, which has to sign in for it (AuthWorked); zero: none did
	// message is the message of a viewer that it answers (nil: none), and first the reply that first began with that one,
	// "" for one before this lease.
	message *contract.QueuedPrompt
	first   string
	source  string
	again   bool // the cut reply's message, sent again: its turn.started names it and shows no text
	done    chan struct{}
	cut     atomic.Bool
	// begun: the router took its turn.started, or it runs here (announce). One that was cut before is none to go on with: its
	// message is still in the router's queue, or the reply that was cut earlier still waits (handoff.md §11 rule 1). Guarded
	// by session.mu.
	begun    bool
	timedOut atomic.Bool
	// cancelled: session/cancel went to the agent for this turn (session.cancel or the turn limit).
	cancelled atomic.Bool
	// waits: its message has not gone to its agent yet, which gets blocks once the project is ready (ready.go). Guarded by
	// session.mu. since is when the chat got the reply, once that wait is a long one.
	waits  bool
	blocks []contract.PromptContentBlock
	since  int64
	// opens: its message is the first one of a session that was made here. An agent writes the session's file with it, and no
	// agent goes on with a session that has none (ready.go). Lunafold keeps the file of a simple one, and has it before; there
	// only the conversation of another agent, which comes along with that message, has to be in it (handing).
	opens bool
}

// opensLocked is opens for the message that comes now; s.mu is held.
func (s *session) opensLocked() bool {
	return s.handing != nil || s.unprompted && !s.ag.simple()
}

// goesOnByItself reports whether the agent can have gone on with its cut reply since it started: its file has no end of it.
func (s *session) goesOnByItself() bool {
	if !s.ag.caps().BuiltInContinuation {
		return false
	}
	ts, err := s.ag.Adapter.TurnState(s.ctx, s.id)
	return err != nil || ts != contract.TurnIdle
}

// stopped reports whether the owner stopped t: nobody goes on with it.
func (t *turn) stopped() bool { return t.cancelled.Load() && !t.timedOut.Load() }

// promptID is the id of the message that t answers, nil for none.
func (t *turn) promptID() *string {
	if t.message == nil {
		return nil
	}
	return &t.message.PromptID
}

type input struct {
	id     string
	kind   string // permission, elicitation
	answer chan json.RawMessage
	done   chan struct{} // closed when waitInput returns, after any *.resolved it sent
	// offered are the option ids of a permission question as the owner got it (offered); an answer that names another
	// one is refused.
	offered []string
}

func (e *Engine) newSession(ag Agent, sid string, epoch int64, spaceID, cwdRel, cwdAbs string) *session {
	ctx, cancel := context.WithCancel(e.runCtx())
	return &session{e: e, ag: ag, id: sid, ctx: ctx, cancel: cancel, done: make(chan struct{}), taking: make(chan struct{}), epoch: epoch, spaceID: spaceID,
		cwdRel: cwdRel, cwdAbs: cwdAbs, inputs: map[string]*input{}, started: map[string]bool{}, state: contract.HolderIdle}
}

// takesWork marks the end of the session's start (taking).
func (s *session) takesWork() { s.takingOnce.Do(func() { close(s.taking) }) }

func (s *session) currentEpoch() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

// restsLocked reports whether the session is ready and no reply runs, starts again or may go on by itself; s.mu is held.
func (s *session) restsLocked() bool {
	return s.phase == phaseReady && s.turn == nil && s.detect == nil && !s.replacing
}

// cutReplyWaits reports whether the cut reply that this lease came with is not dealt with yet: from the grant until a
// state that deals with it was acked (stateSent).
func (s *session) cutReplyWaits() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cutReplyWaitsLocked()
}

func (s *session) cutReplyWaitsLocked() bool {
	return s.grantCont != nil && s.grantCont.Needed && !s.stateSent
}

// handsOnLocked is the cut reply that this lease came with, for the next holder when this one did not deal with it: nil when
// it did, or when the owner stopped it here. s.mu is held.
func (s *session) handsOnLocked() *contract.Continuation {
	if !s.cutReplyWaitsLocked() || s.stopped {
		return nil
	}
	return s.grantCont
}

// settleCutLocked notes that nothing is left to go on with, of the granted cut reply or of one whose agent crashed; s.mu
// is held.
func (s *session) settleCutLocked() {
	s.crashCont = nil
	if s.cutReplyWaitsLocked() {
		s.cutDone = true
		return
	}
	s.grantCont = nil
}

// agentGoesOnLocked tells the look for a reply that the agent goes on with by itself that there is one, or the look that comes
// next; s.mu is held.
func (s *session) agentGoesOnLocked() {
	if s.detect == nil {
		s.wentOn = s.wentOn || s.turn == nil
		return
	}
	select {
	case s.detect <- struct{}{}:
	default:
	}
}

// finish ends the session locally (after release or loss). A delivered prompt whose transcript copy is not at the router
// yet keeps its id: the copy goes up when the session goes on here (D-450).
func (s *session) finish() {
	s.mu.Lock()
	s.phase = phaseDone
	s.stopIdleLocked()
	s.mu.Unlock()
	s.takesWork()
	s.cancel()
	s.doneOnce.Do(func() { close(s.done) }) // a loss can end a session whose fenced lease is being released
	s.e.d.Events.DropEphemeral(s.id)
	s.e.dropSession(s)
}

// flushed says that all of the session's transcript is at the router, so no delivered prompt waits for its copy any more.
// It comes before the release: the router can give the session back to this device before the answer to that is here, and
// the next lease's prompt waits for a copy of its own.
func (s *session) flushed() { s.e.d.Events.SetTurnPrompt(s.id, "", "") }

// ---- agent process ----

// spawnOptions are the options of the agent that starts for id: the session s, or with a nil s a session.create request.
func (e *Engine) spawnOptions(ad contract.AgentAdapter, s *session, id, cwd string, trusted bool) (contract.SpawnOptions, error) {
	var opts contract.SpawnOptions
	if f := e.d.SpawnOptions; f != nil {
		o, err := f(ad.Kind(), id, cwd, trusted)
		if err != nil {
			return opts, err
		}
		opts = o
	}
	opts.Cwd = cwd
	opts.ExtraEnv = append(opts.ExtraEnv, ad.ContinuationEnv()...)
	if opts.LogName == "" {
		opts.LogName = "agent-" + filepath.Base(id) + ".log"
	}
	e.partsOptions(s, id, &opts)
	return opts, nil
}

// spawnAgent starts ag in cwd for the session (or session.create request) id, opened for the owner's pick, and sends
// initialize (agents.md §2.3, §2.4). h receives the agent's updates and requests, for h's session; onExit runs when the
// process ends. An agent that does not answer in time (startLimit) is stopped with its children and started once more.
func (e *Engine) spawnAgent(ctx context.Context, ag Agent, id, cwd, picked string, h *acpHandler, onExit func(*agentProc)) (*agentProc, error) {
	for again := false; ; again = true {
		ap, late, err := e.spawnOnce(ctx, ag, id, cwd, picked, h, onExit)
		if !late {
			return ap, err
		}
		e.log.Warn("the agent did not answer initialize; stopped", "agent", ag.Kind(), "sessionId", id, "again", !again)
		if again {
			return nil, e.notAnswering(ag, true)
		}
	}
}

// spawnOnce is one try of spawnAgent; late: its agent did not answer in time, and is gone.
func (e *Engine) spawnOnce(ctx context.Context, ag Agent, id, cwd, picked string, h *acpHandler, onExit func(*agentProc)) (_ *agentProc, late bool, _ error) {
	ad := ag.Adapter
	started, trusted := e.now(), true
	if s := h.s.Load(); s != nil && e.d.Ready != nil { // a cut reply goes on in a folder that nobody trusted here (noteTrust)
		trusted = s.trusted(ctx)
	}
	opts, err := e.spawnOptions(ad, h.s.Load(), id, cwd, trusted)
	if err != nil {
		return nil, false, contract.Errorf(contract.CodeAgentStartFailed, "agent environment: %v", err)
	}
	proc, err := ad.Spawn(ctx, opts)
	if err != nil {
		return nil, false, e.startError(ag, contract.CodeAgentStartFailed, "spawn", started, err)
	}
	ap := &agentProc{proc: proc, exited: make(chan struct{}), started: started, opened: picked, id: id, s: h.s.Load()}
	ap.acp = acp.New(proc.Stdin(), proc.Stdout(), h, e.log, acp.WithWriteTimeout(e.d.Timing.AgentExitWait), acp.WithSessionMeta(ad.SessionMeta(picked)))
	e.mu.Lock()
	e.agents[ap] = struct{}{}
	stopped := e.stopped
	e.mu.Unlock()
	go func() {
		_ = proc.Wait()
		e.mu.Lock()
		delete(e.agents, ap)
		e.mu.Unlock()
		close(ap.exited)
		onExit(ap)
	}()
	if stopped || e.leaves(id, h.s.Load()) { // what stops the agents (agentsOf) looked a moment before this one was listed
		ap.stopping.Store(true)
		_ = proc.Kill()
		return nil, false, contract.NewError(contract.CodeNotLeaseHolder, "the session does not run here any more")
	}
	go e.endStuck(id, ap)
	ictx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ictx, done, timedOut := e.startLimit(ictx, ag)
	defer done()
	if _, err := ap.acp.Initialize(ictx, contract.NewAcpInitializeParams(e.d.Version)); err != nil {
		ap.stopping.Store(true)
		_ = ap.acp.Close()
		if timedOut() {
			e.killAgent(ap)
			return nil, !e.leaves(id, h.s.Load()), e.notAnswering(ag, false)
		}
		_ = proc.Kill()
		return nil, false, e.startError(ag, contract.CodeAgentStartFailed, "initialize", started, err)
	}
	return ap, false, nil
}

// leaves reports whether s, or the session.create request id before there is a session, is on its way off this device.
func (e *Engine) leaves(id string, s *session) bool {
	if s == nil {
		l, ok := e.d.Leases.Lease(id)
		return !ok || l.Status == contract.LeaseRevoking
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phase == phaseDone || s.phase == phaseFenced || s.phase == phaseReleasing
}

// startAgent spawns the session's adapter, opened for its pick.
func (s *session) startAgent(ctx context.Context) (*agentProc, error) {
	h := &acpHandler{}
	h.s.Store(s)
	s.mu.Lock()
	picked := s.picked
	s.mu.Unlock()
	ts, err := s.ag.Adapter.TurnState(ctx, s.id)
	ended := err == nil && ts == contract.TurnIdle && !s.ag.interrupted(ctx, s.id)
	ap, err := s.e.spawnAgent(ctx, s.ag, s.id, s.cwdAbs, picked, h, s.onAgentExit)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	gone := s.phase == phaseDone || s.phase == phaseFenced || s.phase == phaseReleasing
	if !gone {
		s.agent, s.ended, s.wentOn = ap, ended, false
	}
	s.mu.Unlock()
	if gone {
		go s.e.stopAgent(ap)
		return nil, contract.NewError(contract.CodeNotLeaseHolder, "the session ended while its agent started")
	}
	return ap, nil
}

// confirmed waits until the router has confirmed the lease of sid at epoch (modes.md §5.2 item 10, D-404) and
// asks again until it answered. False when the lease was lost, fenced, released or replaced, or ctx ended:
// then nothing starts, and what ended the lease ends the session.
func (e *Engine) confirmed(ctx context.Context, sid string, epoch int64) bool {
	for !e.d.Leases.Confirm(ctx, sid, epoch) {
		if l, ok := e.d.Leases.Lease(sid); !ok || l.Epoch != epoch || e.d.Leases.Fenced(sid) || e.sleep(ctx, e.d.Timing.ReleaseRetry) != nil {
			return false
		}
	}
	return true
}

// resumeAgent starts the agent, once the router has confirmed the lease, and resumes the session, retrying
// -32002 (handoff.md A5), then puts the agent into the session's mode (ensureMode). not_lease_holder: the
// session is not this device's any more, and no agent runs for it.
func (s *session) resumeAgent(ctx context.Context) (*agentProc, error) {
	if !s.e.confirmed(ctx, s.id, s.currentEpoch()) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, contract.NewError(contract.CodeNotLeaseHolder, "the router did not confirm the lease")
	}
	ap, err := s.startAgent(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	pick := s.modeWanted // before the resume: the agent's own updates during it are no pick
	s.mu.Unlock()
	drop := func() {
		go s.e.stopAgent(ap)
		s.mu.Lock()
		if s.agent == ap {
			s.agent = nil
		}
		s.mu.Unlock()
	}
	for attempt := 0; ; attempt++ {
		rctx, done, late := s.e.startLimit(ctx, s.ag)
		res, err := ap.acp.ResumeSession(rctx, s.id, s.cwdAbs)
		if err != nil && late() {
			err = s.e.notAnswering(s.ag, false)
		}
		done()
		if err == nil {
			s.e.startWorked(s.ag.Kind())
			if err := s.ensureMode(ctx, ap, pick, s.noteStart(res), true); err != nil {
				drop()
				return nil, err
			}
			return ap, nil
		}
		if !isResourceNotFound(err) || attempt >= s.e.d.Timing.ResumeRetries {
			drop()
			if isResourceNotFound(err) {
				return nil, contract.Errorf(contract.CodeSessionNotFound, "session/resume: %v", err)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if contract.IsCode(err, contract.CodeAgentCrashed) && s.ag.Kind() != s.e.first().Kind() {
				return nil, err // it did not answer, or ended
			}
			return nil, s.e.startError(s.ag, contract.CodeResumeFailed, "session/resume", ap.started, err)
		}
		s.e.log.Info("session/resume not found; pulling again", "sessionId", s.id, "attempt", attempt+1)
		s.mu.Lock()
		from, last, epoch := s.resumeFrom, s.lastHolder, s.epoch
		s.mu.Unlock()
		if s.ag.State != nil {
			_, _ = s.ag.State.Apply(ctx)
			_ = s.ag.State.PrepareSession(ctx, s.id, epoch, from, last)
		}
		if err := s.e.sleep(ctx, s.e.d.Timing.ResumeRetryDelay); err != nil {
			return nil, err
		}
	}
}

// ensureAgent returns the running agent, resuming it after a crash or an earlier stop. A second
// caller waits for a start under way (session/resume included) and gets that agent: two starts
// would leave two agents on one session.
func (s *session) ensureAgent(ctx context.Context) (*agentProc, error) {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	s.mu.Lock()
	ap := s.agent
	s.mu.Unlock()
	if ap != nil {
		return ap, nil
	}
	s.e.stopAgents(s.e.agentsOf(s.id, nil)) // one that a failed start left stopping (D-402)
	if s.ag.State != nil {
		// The last agent can have ended in the middle of a compaction: this one would find an empty
		// conversation (state.md §15.4, D-409).
		if err := s.ag.State.PrepareSession(ctx, s.id, s.currentEpoch(), contract.ResumeFrom{}, true); err != nil {
			s.e.log.Info("transcript not prepared for the next agent", "sessionId", s.id, "code", string(contract.CodeOf(err)))
		}
	}
	return s.resumeAgent(ctx)
}

// stopAgent is R3: close stdin, wait agentExitWaitMs, SIGTERM, SIGKILL after 2 s.
func (e *Engine) stopAgent(ap *agentProc) {
	ap.stopping.Store(true)
	ap.cancelling.Lock() // waits for a cancel on its way
	ap.cancelling.Unlock()
	_ = ap.acp.Close()
	if e.waitExit(ap, e.d.Timing.AgentExitWait) {
		return
	}
	e.killAgent(ap)
}

// killAgent sends SIGTERM to the agent's process group, SIGKILL after the kill grace.
func (e *Engine) killAgent(ap *agentProc) {
	_ = ap.proc.Signal(syscall.SIGTERM)
	if e.waitExit(ap, e.d.Timing.KillGrace) {
		return
	}
	_ = ap.proc.Kill()
	e.waitExit(ap, e.d.Timing.KillGrace)
}

// endStuck ends an agent that stopped reading its stdin (a write to it made no progress for
// agentExitWaitMs, agents.md §2.3) as stopAgent does once agentExitWaitMs passed, so no caller of
// its client waits for it. Unless a stop is under way, its exit counts as a crash (onAgentExit).
func (e *Engine) endStuck(logID string, ap *agentProc) {
	select {
	case <-ap.exited:
		return
	case <-ap.acp.Stuck():
	}
	e.log.Warn("agent stopped reading its input; ending it", "sessionId", logID)
	e.killAgent(ap)
}

func (e *Engine) waitExit(ap *agentProc, d time.Duration) bool {
	t := e.d.Clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ap.exited:
		return true
	case <-t.C():
		return false
	}
}

func (s *session) onAgentExit(ap *agentProc) {
	if ap.stopping.Load() {
		return
	}
	s.mu.Lock()
	if s.agent == ap {
		s.agent = nil
	}
	s.mu.Unlock()
	s.e.log.Warn("agent exited unexpectedly", "sessionId", s.id)
}

// ---- ACP handler ----

// acpHandler serves the agent side for the session it is bound to; before binding (session.create
// before session/new returned) updates are dropped, but for the mode they name, and requests
// answered cancelled.
type acpHandler struct {
	s    atomic.Pointer[session]
	mode atomic.Pointer[string] // the last mode an update named before binding
}

func (h *acpHandler) SessionUpdate(_ string, u contract.AcpSessionUpdate) {
	if s := h.s.Load(); s != nil {
		s.onUpdate(u)
		return
	}
	var head updateHead
	if json.Unmarshal(u, &head) != nil {
		return
	}
	mode := ""
	switch head.SessionUpdate {
	case "current_mode_update":
		mode = head.CurrentModeID
	case "config_option_update":
		mode = modeOption(head.ConfigOptions)
	}
	if mode != "" {
		h.mode.Store(&mode)
	}
}

func (h *acpHandler) RequestPermission(ctx context.Context, _ string, tc contract.AcpToolCallUpdate, opts []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
	if s := h.s.Load(); s != nil {
		return s.askPermission(ctx, tc, opts)
	}
	return nil, context.Canceled
}

func (h *acpHandler) CreateElicitation(ctx context.Context, params json.RawMessage) (contract.AcpCreateElicitationResponse, error) {
	if s := h.s.Load(); s != nil {
		return s.askElicitation(ctx, params)
	}
	return nil, context.Canceled
}

type updateHead struct {
	SessionUpdate string                  `json:"sessionUpdate"`
	Locations     []struct{ Path string } `json:"locations"`
	AvailableCmds json.RawMessage         `json:"availableCommands"`
	ConfigOptions json.RawMessage         `json:"configOptions"`
	CurrentModeID string                  `json:"currentModeId"`
	Title         *string                 `json:"title"`
	Used          *int64                  `json:"used"`
	Size          *int64                  `json:"size"`
	Cost          *struct {
		Amount float64 `json:"amount"`
	} `json:"cost"`
}

// onUpdate relays one session/update: ephemeral, snapshot, continuation detection, cut-turn
// paths, and the canonical current_mode_update (agents.md §2.4). It never blocks.
func (s *session) onUpdate(u contract.AcpSessionUpdate) { s.update(u, "") }

// update is onUpdate; modeKey is the event key of a current_mode_update the device made itself
// after a session.set_mode ("" for the agent's own, keyed by the update).
func (s *session) update(u contract.AcpSessionUpdate, modeKey string) {
	var h updateHead
	_ = json.Unmarshal(u, &h)
	now := s.e.now()
	var before, sent chan struct{} // of a mode's record, which goes out after the one before it
	s.mu.Lock()
	epoch := s.epoch
	s.lastUpdate = now
	snapChanged, leave, unpicked := false, false, false
	switch h.SessionUpdate {
	case "available_commands_update":
		var cmds []contract.AcpAvailableCommand
		if json.Unmarshal(h.AvailableCmds, &cmds) == nil {
			s.snapshot.AvailableCommands = contract.Some(cmds)
			snapChanged = true
		}
	case "config_option_update":
		var opts []contract.AcpSessionConfigOption
		if json.Unmarshal(h.ConfigOptions, &opts) == nil {
			s.noteOptionsLocked(opts)
			snapChanged = true
		}
		if mode := modeOption(h.ConfigOptions); mode != "" {
			s.modes.named++
			s.modes.now = mode
		}
	case "current_mode_update":
		before, sent = s.modeSent, make(chan struct{})
		s.modeSent = sent
		s.snapshot.AgentModes = contract.Some(withCurrentMode(s.snapshot.AgentModes, h.CurrentModeID))
		s.modes = modeSeen{named: s.modes.named + 1, now: h.CurrentModeID, updates: s.modes.updates + 1, recorded: h.CurrentModeID}
		byItself := modeKey == "" && s.phase == phaseReady && s.modeCalls == 0
		switch {
		case modeKey != "":
		case s.straysLocked(h.CurrentModeID):
			leave = byItself
		default:
			if s.modeWanted != "" {
				// The agent left the picked mode by itself (an approved plan ends plan mode): an agent
				// that starts again is put into this mode, not back into the picked one.
				s.modeWanted = h.CurrentModeID
			}
			// That ends a pick of OwnerYesModes too, but for Plan, which the agent enters and leaves by itself, and for a
			// pick that waits for another agent (modes.md §6.1).
			if byItself && s.picked != "" && h.CurrentModeID != s.picked && h.CurrentModeID != planMode && !s.waitsLocked() {
				s.picked, unpicked = "", true
			}
		}
		snapChanged = true
	case "usage_update":
		s.lastUsage = json.RawMessage(u)
		if h.Used != nil && h.Size != nil {
			usage := contract.SessionUsage{Used: *h.Used, Size: *h.Size}
			if h.Cost != nil {
				c := h.Cost.Amount
				usage.CostUsd = &c
			}
			s.snapshot.Usage = contract.Some(usage)
			snapChanged = true
		}
	case "session_info_update":
		if h.Title != nil {
			s.snapshot.Title = contract.Some(*h.Title)
			snapChanged = true
		}
	case "agent_message_chunk", "agent_thought_chunk", "tool_call":
		s.agentGoesOnLocked()
	}
	if (h.SessionUpdate == "tool_call" || h.SessionUpdate == "tool_call_update") && s.turn != nil {
		for _, l := range h.Locations {
			if p := s.relPath(l.Path); p != "" {
				s.touched = addTouched(s.touched, p)
			}
		}
	}
	idle := s.turn == nil && s.phase == phaseReady // while a cut reply waits, sendState keeps it back
	s.mu.Unlock()
	s.e.d.Events.Ephemeral(s.id, epoch, []contract.EphemeralEvent{{TS: now.UnixMilli(), Update: u}})
	if h.SessionUpdate == "current_mode_update" {
		own := modeKey != ""
		if !own {
			modeKey = contract.ModeEventKey(u)
		}
		ev := s.e.event(modeKey, &contract.AcpUpdateData{Update: u, Source: "runner"})
		// In the order of the changes: when the way back out of a mode overtook the record of that mode (leaveMode), the
		// router would show the mode that the agent has left.
		send := func() {
			defer close(sent)
			if before != nil {
				<-before
			}
			_ = s.e.emit(s.ctx, s.id, epoch, ev)
		}
		if own {
			// The record of a session.set_mode goes out before that change ends, so the records of
			// two changes reach the router in their order (mode.go modeTurn).
			send()
		} else {
			go send()
		}
	}
	if leave {
		go s.leaveMode()
	}
	if unpicked {
		go s.giveBack()
	}
	if snapChanged && idle {
		go s.sendState()
	}
	s.partsUpdate(u)
}

func withCurrentMode(cur contract.Optional[contract.AcpSessionModeState], id string) contract.AcpSessionModeState {
	m := map[string]json.RawMessage{}
	if v, ok := cur.Get(); ok {
		_ = json.Unmarshal(v, &m)
	}
	raw, _ := contract.Marshal(id)
	m["currentModeId"] = raw
	out, _ := contract.Marshal(m)
	return out
}

// relPath maps an absolute path under the session's space to a space-relative path.
// addTouched keeps the maxPendingPaths smallest touched paths, sorted: exactly the ones the
// sorted pendingPaths can list (handoff.md §2.1), with bounded memory however much a turn touches.
func addTouched(touched []string, p string) []string {
	i, found := slices.BinarySearch(touched, p)
	if found || i >= maxPendingPaths {
		return touched
	}
	touched = slices.Insert(touched, i, p)
	if len(touched) > maxPendingPaths {
		touched = touched[:maxPendingPaths]
	}
	return touched
}

func (s *session) relPath(p string) string {
	root := ""
	for _, sp := range s.e.spaces() {
		if sp.SpaceID == s.spaceID {
			root = sp.Path
		}
	}
	if root == "" || p == "" {
		return ""
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || filepath.IsAbs(rel) || len(rel) >= 2 && rel[:2] == ".." {
		return ""
	}
	return filepath.ToSlash(rel)
}

func (e *Engine) spaces() []contract.LocalSpace {
	if e.d.Spaces == nil {
		return nil
	}
	return e.d.Spaces()
}

// sendState sends session.state with the snapshot (last value wins), and once more when the agent's mode changed while it
// was on its way: the router takes the mode from the record of a change (update) and from this message, whichever comes
// last, so one that the record overtook would show the mode before until the reply ends. While a cut reply waits, nothing
// goes out that does not deal with it (D-603): the agent says something after every resume, long before the reply goes on,
// and what it said goes with the first state that does.
func (s *session) sendState() {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	for again := true; again; {
		s.mu.Lock()
		if s.phase != phaseReady && s.phase != phaseAcquiring {
			s.mu.Unlock()
			return
		}
		msg := contract.SessionStateMsg{SessionID: s.id, Epoch: s.epoch, State: s.state}
		if s.cutReplyWaitsLocked() {
			switch {
			case s.state != contract.HolderIdle && s.turn != nil && s.turn.begun:
			case s.state == contract.HolderIdle && s.cutDone:
				msg.CutReply = contract.CutReplyDone
			default:
				s.mu.Unlock()
				return
			}
		}
		dealt := s.owed == nil // else an older reply goes on, and the message comes after it
		if s.turn != nil {
			id := s.turn.id
			msg.TurnID = &id
		}
		snap := s.snapshot
		msg.Snapshot = &snap
		changes := s.modes.updates
		s.mu.Unlock()
		ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
		err := s.e.d.Events.State(ctx, msg)
		cancel()
		if err != nil {
			s.e.log.Info("session.state not sent", "sessionId", s.id, "code", string(contract.CodeOf(err)))
			return
		}
		s.mu.Lock()
		if dealt {
			s.stateSent = true
		}
		if s.cutDone {
			s.grantCont = nil
		}
		again = s.modes.updates != changes
		s.mu.Unlock()
	}
}

// rests ends a reply, or the look for one: the message that is still owed goes to the agent, else the session is idle and
// goes back when it has a reason to (leavesLocked). The idle does not replace the state of a prompt that came meanwhile.
func (s *session) rests() {
	s.mu.Lock()
	s.detect, s.replacing = nil, false
	owes := s.owed != nil
	if !owes {
		s.settleCutLocked()
		if s.turn == nil {
			s.state = contract.HolderIdle
		}
	}
	leaves := s.leavesLocked()
	s.mu.Unlock()
	if owes && leaves == nil {
		go s.sendAgain()
		return
	}
	s.sendState()
	if leaves != nil {
		go s.release(*leaves, 0, false)
		return
	}
	s.armIdle()
}
