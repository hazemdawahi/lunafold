// Package engine drives sessions on a device: router handlers, ACP agents, prompts, permissions
// and elicitations, handoff (handoff.md R1–R6, A1–A6), presence and status. The laptop daemon and
// the machine runner both run one Engine.
package engine

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/leases"
)

// Timing holds the engine's limits; zero values use config.md §9.
type Timing struct {
	LeaseIdleRelease   time.Duration
	AcpCancelWait      time.Duration
	AgentExitWait      time.Duration
	KillGrace          time.Duration
	ContinuationDetect time.Duration
	ResumeRetryDelay   time.Duration
	ResumeRetries      int
	HandoffSyncStall   time.Duration
	SleepBudget        time.Duration
	ShutdownBudget     time.Duration // of a sign-out or shutdown; 0: SleepBudget (D-867)
	RevokeDeadline     time.Duration
	ReleaseRetry       time.Duration
	RegistrationEvery  time.Duration
	StatusEvery        time.Duration
	OwnerCheck         time.Duration
	R6Margin           time.Duration
	AgentStart         time.Duration
	// HalfMargin: a release keeps half its budget for its own message where that is less than R6Margin (Windows, D-429).
	HalfMargin bool
}

// margin is how long before the end of a release's budget an agent that still runs is killed, and its flushes end, but
// where it is half of the budget: there they have half of what is left after the kill (handoff.md §2.1).
func (t Timing) margin(budget time.Duration) time.Duration {
	if t.HalfMargin {
		return min(t.R6Margin, budget/2)
	}
	return t.R6Margin
}

func (t *Timing) defaults() {
	set := func(p *time.Duration, ms int64) {
		if *p <= 0 {
			*p = time.Duration(ms) * time.Millisecond
		}
	}
	set(&t.LeaseIdleRelease, contract.LeaseIdleReleaseMs)
	set(&t.AcpCancelWait, contract.AcpCancelWaitMs)
	set(&t.AgentExitWait, contract.AgentExitWaitMs)
	set(&t.KillGrace, 2000)
	set(&t.ContinuationDetect, contract.ContinuationDetectMs)
	set(&t.ResumeRetryDelay, contract.ResumeRetryDelayMs)
	set(&t.HandoffSyncStall, contract.HandoffSyncStallMs)
	set(&t.SleepBudget, contract.SleepFlushBudgetMs)
	if t.ShutdownBudget <= 0 {
		t.ShutdownBudget = t.SleepBudget
	}
	set(&t.RevokeDeadline, contract.RevokeDeadlineMs)
	set(&t.ReleaseRetry, 1000)
	set(&t.RegistrationEvery, 30_000)
	set(&t.StatusEvery, 60_000)
	set(&t.OwnerCheck, contract.OwnerCheckIntervalMs)
	set(&t.R6Margin, 2000)
	set(&t.AgentStart, contract.AgentStartTimeoutMs)
	if t.ResumeRetries <= 0 {
		t.ResumeRetries = contract.ResumeRetryCount
	}
}

// BigFiles is what a session needs of the big files of its project (datasync.Loop).
type BigFiles interface {
	// Needed returns once every big file is here without which git is not whole in the project of cwd: a new holder waits for
	// these and for no other (handoff.md §2.2 A2). sync_timeout when none of them moved for handoffSyncStallMs.
	Needed(ctx context.Context, spaceID, cwd string) error
	// Coming lists what is on its way to that project, for contract.ComingFilesText.
	Coming(spaceID, cwd string) []contract.ComingFile
}

// Deps are the engine's collaborators; every one is injected.
type Deps struct {
	Role contract.DeviceKind
	// BackgroundOnly: no sessions of our own (config.md §3); the zero value is with them.
	BackgroundOnly bool
	Version        string
	// DeviceID returns this device's id (from config or welcome).
	DeviceID func() string
	Router   contract.RouterClient
	Leases   *leases.Manager
	Events   *events.Sink
	Syncer   contract.Syncer
	// Adapter and Agent are the adapter and the state sync of the agent that is always here, and whose sessions the
	// terminals of this device have; others come and go (AddAgent, RemoveAgent).
	Agent   contract.AgentStateSync
	Adapter contract.AgentAdapter
	Clock   contract.Clock
	Logger  *slog.Logger
	// StateDir keeps engine state (session.create request ids).
	StateDir string
	// Spaces returns this device's spaces with local root paths.
	Spaces func() []contract.LocalSpace
	// SpawnOptions returns the spawn options of a session's agent, of the kind agent, in cwd (env, credential,
	// executable, HOME/CLAUDE_CONFIG_DIR/CLAUDE_CODE_TMPDIR).
	SpawnOptions func(agent, sessionID, cwd string, trusted bool) (contract.SpawnOptions, error)
	// Prepare runs step A4 on the machine for the agent of Adapter (Claude Code version, credential); nil on laptops.
	// The adapter of any other agent has its software ready before it is added.
	Prepare func(ctx context.Context) error
	// Values are the steps of a session for its project's environment values.
	Values Values
	// Ready makes the project of a session's folder ready for its agent and says how that goes (ready.go). Sessions of one
	// project call it at the same time. ctx ends with the wait of the session; the work goes on. nil: nothing waits
	// (computers).
	Ready func(ctx context.Context, r ReadyRequest, say func(ReadyStep)) error
	// BigFiles are the big files of this device; nil: it has none of its own.
	BigFiles BigFiles
	// SpaceCheck refuses a grant whose space this device cannot hold before anything is
	// materialized (machine: SpaceTooLarge); nil accepts every space.
	SpaceCheck func(spaceID string) error
	// RemoteModes returns the agent modes this device accepts from the web (nil, or a nil list:
	// DefaultRemoteSessionModes, a machine's list; modeAllowed). A laptop reads its own list again when its config.json
	// changed, so it runs under session locks as Covers does.
	RemoteModes func() []string
	// Covers reports whether this device takes a mode of OwnerYesModes for a session that the owner picked it for: his yes
	// covers it, as this device checked it (auth.md §4.5), and a laptop's own list does not leave it out; nil: none. YesUnknown
	// reports that it does not only since it does not know the passkey of the router's yes. Both run under session locks.
	Covers     func(mode string) bool
	YesUnknown func(mode string) bool
	// Hints is the gate of a machine without work; nil: every hint leads to a pull at once.
	Hints Hints
	// KeptHere is how many folders this computer keeps that the router has no row of (keep-here.md §5); nil: it keeps none.
	KeptHere func() *int
	// Hardware is what this device is made of, nil until it is read; DiskFree is what is free on the linked folder's disk, nil
	// when nobody knows, and can take diskReadTimeoutMs. nil: device.status says neither (tests).
	Hardware func() *contract.Hardware
	DiskFree func() *int64
	// Power is a server's report of its own stop, nil while it is not known. Powers are the servers that a laptop has
	// adopted: nil while it has not looked, empty for none (power.md §10.1). nil: device.status says neither. Whoever
	// changes them calls RefreshStatus.
	Power  func() *contract.PowerReport
	Powers func() []contract.PowerAdopted
	// Restore is what is back on a computer that joined, nil once everything was (state.md §13.8).
	Restore func() *contract.RestoreReport
	// GPU is how far the setup of a server's graphics card is, nil while nobody knows (machine.md §7.11). As Power.
	GPU func() *contract.GPUReport
	// Report signs what this device says of itself, with its kept commands (jobs.md §15.6). As Power, and it must not wait for
	// a disk. A nil Report: this device keeps none.
	Report func(contract.ReportText) *contract.Signed
	// Settings returns the deployment settings (welcome, settings.changed).
	Settings func() contract.Settings
	// SetOnline closes or reopens the router socket (dark wake); nil when unsupported.
	SetOnline func(bool)
	// OwnerIdle is how long nobody has used this computer or typed in the terminals of pids (power.OwnerIdle); false: not
	// known. nil (machines, test hooks): the router hears nothing about it.
	OwnerIdle func(pids []int64) (time.Duration, bool)
	// Storage fetches image prompt blocks offloaded to blobs (agents.md §2.4); nil: sent as is.
	Storage contract.Storage
	// Offset is the router's time less this device's clock, false while nobody knows; nil: never known.
	Offset func() (time.Duration, bool)
	// TerminalTurn is the reply that runs in a session's terminal, "" when the last one ended; false: nobody here saw either.
	// nil: nobody ever does.
	TerminalTurn func(sessionID string) (turnID string, known bool)
	// HolderOf names the other device that has a session now (wrapper lease_lost banner, D-454): kind ""
	// when none has; nil: none is named.
	HolderOf func(ctx context.Context, sessionID string) (contract.DeviceKind, string)
	// Sessions lists the router's sessions (GET /v1/sessions): OfferSwitches asks the terminals of
	// those on the cloud machine whether to switch them to this laptop; nil: never asked.
	Sessions func(ctx context.Context) ([]contract.SessionSummary, error)
	// Session reads one of them, an archived one too (GET /v1/sessions/{id}): settleLosses reads who had
	// a lost session since; nil: only a new lease of the session says it.
	Session func(ctx context.Context, sessionID string) (contract.SessionDetail, error)
	// Ports are a machine's listening ports for device.status; nil on laptops.
	Ports func() []contract.ListeningPort
	// Warnings are this device's own warnings for device.status (mirror_unavailable, …); nil: none.
	Warnings func() []contract.Warning
	// MovingBig is how many big files of a space go out and come in now; nil: none.
	MovingBig func(spaceID string) (up, down int)
	// AgentWarnings are added to the auth status of the agent of Adapter (claude_version_skew); nil: none.
	AgentWarnings func() []contract.WarningCode
	// AgentStates completes the statuses of all agents with where each stands (agents.md §3.12); nil: they stay as they are.
	AgentStates func([]contract.AgentAuthStatus) []contract.AgentAuthStatus
	// RedactText takes the secrets out of a text (an agent's own words in an error); nil: it stays as it is.
	RedactText func(string) string
	Handovers  Handovers
	Timing     Timing
}

// Hints holds back hints that other devices' commits send (runner.Quiet, D-612). Head calls deliver now or later; Release
// lets go what waits in ns and returns the newest seq that a hint named there; Reconnected lets the next ones through.
type Hints interface {
	Head(ns string, seq int64, state, leased bool, deliver func(ns string, seq int64))
	Release(ns string) int64
	Reconnected()
}

// Engine runs the sessions of one device.
type Engine struct {
	d   Deps
	log *slog.Logger
	// parts are allParts, never changed: read without mu.
	parts []part

	// createMu orders the lease a repeated session.create brings with what the attempt that still runs
	// does to it (create.go), and what a create or a grant (onGranted) records with the list of what a
	// release of everything releases (releaseAll).
	createMu sync.Mutex

	mu       sync.Mutex
	sessions map[string]*session
	kinds    []Agent                               // the agents of this device, that of Deps first (AddAgent)
	newer    map[string]*contract.SessionCreateMsg // the last repeat for one of creating; under createMu
	creating map[string]creation                   // each session.create that is being created, by request id
	// agents are the agent processes that run: one counts until it has ended, also while it is being
	// stopped (D-402).
	agents map[*agentProc]struct{}
	// stopped: the router will not serve this device again (StopForGood); no agent starts any more.
	stopped bool
	// terminals are the sessions whose lease a terminal has here; lossTold is the epoch of each session's
	// last lost lease, which the file sync hears of once; reports are the ends of losses still to be told.
	terminals map[string]*terminal
	lossTold  map[string]int64
	reports   sync.WaitGroup
	ctx       context.Context
	awake     bool
	draining  bool
	resting   bool                                 // EndSessions
	authFail  map[string]*contract.AgentAuthStatus // by kind: an agent that could not sign in
	authSince map[string]time.Time                 // by kind: when the credential last changed (ClearAuthFailure)
	// outAtStart are the kinds in authFail that a start found signed out, and no reply (startWorked).
	outAtStart map[string]bool
	retired    map[string]bool  // the kinds that leave (ReleaseAgent): nothing of them starts any more
	answered   map[string]error // permission/elicitation requests that are over; nil: an answer was taken, else what a later one hears
	wrappers   *Wrappers
	statusFns  []func()
	startedAt  time.Time
	regPass    sync.Mutex // one syncRegistrations at a time: the word of an older one never comes last
	kickReg    chan struct{}
	kickStat   chan struct{}
	kickSync   chan struct{} // SyncChanged
	kickOwn    chan struct{}
	ownerHere  bool       // the last presence.owner the router has
	statSend   sync.Mutex // one device.status at a time
	lastStat   time.Time
	sweptAt    time.Time // the last sweepHandovers
	sentWarn   string    // warningsKey of the last device.status sent
	sentAuth   string    // and its signInKey
	sentNews   string    // and its syncKeys
	sentCounts string
	regSent    map[string]string
	regForgot  int                   // counts what was taken out of regSent
	tuiClosed  map[string]int64      // the epoch whose terminal lease terminalClosed gave back last, by session
	rests      map[string]rested     // by session: the last upload at the rest of a terminal's reply (typed.go)
	clean      map[string]int64      // by session: the epoch that giveBack ends now, with nothing left to say
	hookIns    map[string]*hookInput // terminal permission prompts relayed to viewers

	// asks are the questions of terminals' hooks that are on their way, wokeAt is the last full wake (typed.go).
	asks   map[leaseQuestion]*typedAsk
	wokeAt time.Time

	// starting are the session.create requests that read their folder and have not registered yet (startIn).
	starting map[string]*createStart

	// handedOver are the sessions that go on with another agent, each with the refusal that says which: a terminal of such a
	// session hears it without the router too (agents.md §4.4).
	handedOver map[string]error

	// unnamed are the sessions of a session.create that the router has not heard of yet, by id (holdBack).
	unnamed map[string]bool

	// ownRules are the digests of allow rules the owner's answers wrote (trust.go); nil until first read.
	ownRules []string
	// lists are the lists of the folders this laptop's agent trusts, read again from listsDue on (attachLists).
	lists    map[folder]*contract.FolderTrust
	listsDue time.Time
	// readySaid is what each session said last of its project's wait (ready.go).
	readySaid map[string]ReadyStep
	// stopUploads ends the uploads that a display which went off started (uploadNow); nil: none runs.
	stopUploads context.CancelFunc
}

// creation is a session.create that is being created: the space and the kind of agent of its session.
type creation struct{ space, agent string }

// New wires the router handlers; call Run to start the loops.
func New(d Deps) *Engine {
	d.Timing.defaults()
	if d.Clock == nil {
		d.Clock = contract.SystemClock
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Settings == nil {
		d.Settings = func() contract.Settings { return contract.Settings{} }
	}
	e := &Engine{d: d, log: d.Logger, sessions: map[string]*session{}, creating: map[string]creation{}, newer: map[string]*contract.SessionCreateMsg{}, ctx: context.Background(), awake: true,
		kinds: []Agent{{Adapter: d.Adapter, State: d.Agent}}, authFail: map[string]*contract.AgentAuthStatus{}, authSince: map[string]time.Time{}, outAtStart: map[string]bool{}, retired: map[string]bool{},
		agents: map[*agentProc]struct{}{}, terminals: map[string]*terminal{}, handedOver: map[string]error{}, unnamed: map[string]bool{}, lossTold: map[string]int64{},
		answered: map[string]error{}, startedAt: d.Clock.Now(), kickReg: make(chan struct{}, 1), kickStat: make(chan struct{}, 1), kickSync: make(chan struct{}, 1),
		kickOwn: make(chan struct{}, 1), regSent: map[string]string{}, tuiClosed: map[string]int64{}, rests: map[string]rested{}, clean: map[string]int64{}, asks: map[leaseQuestion]*typedAsk{}, hookIns: map[string]*hookInput{}}
	e.wrappers = newWrappers(e)
	e.parts = allParts()
	e.register()
	d.Leases.Watch(e.onLeaseChange)
	d.Leases.OnLoss(e.onLeaseLoss)
	if d.BackgroundOnly {
		d.Leases.Watch(e.typedLeaseEnds)
	}
	return e
}

func (e *Engine) deviceID() string {
	if e.d.DeviceID == nil {
		return ""
	}
	return e.d.DeviceID()
}

func (e *Engine) now() time.Time { return e.d.Clock.Now() }

// withTimeout is context.WithTimeout on the engine's clock (budgets are measured on it).
func (e *Engine) withTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	if d <= 0 {
		cancel()
		return ctx, cancel
	}
	t := e.d.Clock.NewTimer(d)
	go func() {
		defer t.Stop()
		select {
		case <-t.C():
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// withDeadline is withTimeout until at; a zero at means no deadline.
func (e *Engine) withDeadline(parent context.Context, at time.Time) (context.Context, context.CancelFunc) {
	if at.IsZero() {
		return context.WithCancel(parent)
	}
	return e.withTimeout(parent, at.Sub(e.now()))
}

// Wrappers returns the PTY wrapper registry (control socket routes).
func (e *Engine) Wrappers() *Wrappers { return e.wrappers }

// Run starts the background loops and blocks until ctx ends.
func (e *Engine) Run(ctx context.Context) {
	e.mu.Lock()
	e.ctx = ctx
	e.mu.Unlock()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); e.registrationLoop(ctx) }()
	go func() { defer wg.Done(); e.statusLoop(ctx) }()
	if e.d.OwnerIdle != nil {
		wg.Go(func() { e.ownerLoop(ctx) })
	}
	<-ctx.Done()
	wg.Wait()
}

func (e *Engine) runCtx() context.Context {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.ctx
}

func (e *Engine) session(sid string) *session {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sessions[sid]
}

// addSession makes s the engine's session of its id and returns the one before it. EndYes finds only the engine's sessions,
// so a yes that ended since the pick of s was checked ends that pick here.
func (e *Engine) addSession(s *session) (old *session) {
	e.mu.Lock()
	old = e.sessions[s.id]
	e.sessions[s.id] = s
	e.mu.Unlock()
	s.endPick()
	return old
}

func (e *Engine) dropSession(s *session) {
	e.mu.Lock()
	if e.sessions[s.id] == s {
		delete(e.sessions, s.id)
	}
	e.mu.Unlock()
	e.kickStatus()
}

// Sessions lists the running sessions (ids).
func (e *Engine) Sessions() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.sessions))
	for id := range e.sessions {
		out = append(out, id)
	}
	return out
}

// Busy reports whether any lease, agent, pending grant or drain exists (idle exit, machine.md §1.6).
func (e *Engine) Busy() bool {
	e.mu.Lock()
	n, draining := len(e.sessions), e.draining || e.resting
	e.mu.Unlock()
	return n > 0 || draining || e.d.Leases.Count() > 0
}

// emit sends canonical events for s under its epoch.
func (e *Engine) emit(ctx context.Context, sid string, epoch int64, evs ...contract.CanonicalEventInput) error {
	if len(evs) == 0 {
		return nil
	}
	_, err := e.d.Events.Canonical(ctx, sid, epoch, evs)
	if err != nil {
		e.log.Warn("events not sent", "sessionId", sid, "code", string(contract.CodeOf(err)))
		if contract.IsCode(err, contract.CodeStaleEpoch) {
			if cur, ok := currentEpoch(err); ok {
				if st := e.agentOf(sid).State; st != nil {
					_ = st.OnStaleEpoch(ctx, sid, cur)
				}
			}
		}
	}
	return err
}

func currentEpoch(err error) (int64, bool) {
	var ce *contract.Error
	if !asErr(err, &ce) || ce.Details == nil {
		return 0, false
	}
	switch v := ce.Details["currentEpoch"].(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	case int:
		return int64(v), true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	}
	return 0, false
}

func (e *Engine) event(key string, data contract.EventData) contract.CanonicalEventInput {
	ev, err := contract.NewEvent(key, e.now().UnixMilli(), data)
	if err != nil {
		e.log.Error("event encode failed", "key", key)
	}
	return ev
}

// errorReasons are the session.error codes (stream.json ErrorReason, modes.md §3.2), plus
// insufficient_storage for a space too large for the machine (stream.md §8.3).
var errorReasons = map[contract.ErrorCode]bool{
	contract.ErrorCode(contract.ErrorReasonResumeFailed): true, contract.ErrorCode(contract.ErrorReasonSessionNotFound): true,
	contract.ErrorCode(contract.ErrorReasonSyncTimeout): true, contract.ErrorCode(contract.ErrorReasonAgentStartFailed): true,
	contract.ErrorCode(contract.ErrorReasonAgentCrashed): true, contract.ErrorCode(contract.ErrorReasonInstallFailed): true,
	contract.ErrorCode(contract.ErrorReasonCreateFailed): true, contract.ErrorCode(contract.ErrorReasonInternal): true,
	contract.CodeInsufficientStorage: true,
}

// sessionError emits a canonical session.error; its code is an ErrorReason (others become
// internal, the original code kept in details.cause).
func (e *Engine) sessionError(ctx context.Context, sid string, epoch int64, err error) {
	body := asContractError(err).Body()
	if !errorReasons[body.Code] {
		details := map[string]any{"cause": string(body.Code)}
		for k, v := range body.Details {
			details[k] = v
		}
		body.Code, body.Details = contract.CodeInternal, details
	}
	_ = e.emit(ctx, sid, epoch, e.event(contract.ErrorEventKey(contract.NewULID(e.now())), &contract.SessionErrorData{Error: body}))
}

func (e *Engine) kickStatus() {
	select {
	case e.kickStat <- struct{}{}:
	default:
	}
	e.tellWatchers()
}

// tellWatchers calls those of OnStatusChange.
func (e *Engine) tellWatchers() {
	e.mu.Lock()
	fns := append([]func(){}, e.statusFns...)
	e.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// RefreshStatus sends device.status (rate-limited) and notifies status watchers.
func (e *Engine) RefreshStatus() { e.kickStatus() }

// OnStatusChange registers fn for local status changes (control socket SSE).
func (e *Engine) OnStatusChange(fn func()) {
	e.mu.Lock()
	e.statusFns = append(e.statusFns, fn)
	e.mu.Unlock()
}

func (e *Engine) kickRegistrations() {
	select {
	case e.kickReg <- struct{}{}:
	default:
	}
}
