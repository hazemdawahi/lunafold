package agentstate

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Sync is the AgentStateSync of state.md §13 for one agent namespace (agt_<kind>).
type Sync struct {
	deps  contract.AgentDeps
	ns    string
	dir   string
	clock contract.Clock
	// log is deps.Logger (the daemon's log): codes and paths, never file contents or tokens.
	log *slog.Logger
	// debounce is transcriptSyncDebounceMs and conc uploadConcurrency (parallel blob downloads),
	// both after deps.Overrides.
	debounce time.Duration
	conc     int

	// work serializes the background loop and the API methods; it guards everything below it
	// except the fields under mu.
	work     sync.Mutex
	adapter  contract.AgentAdapter
	tok      contract.Tokenizer
	leases   contract.LeaseOracle
	events   contract.EventSink
	st       *persisted
	remote   map[string]contract.Entry
	indexed  bool
	asOf     int64 // the seq of the index that remote began with
	started  bool
	lastScan time.Time
	lastPull time.Time
	// cfgBusy is set while a config materialization (machine) or a config blob upload (laptop) runs
	// with work released between its steps; cfgDone is closed when it ends (state.md §13.6).
	cfgBusy bool
	cfgDone chan struct{}
	// pre holds the blobs read ahead for the files being written, by chunk hash, and preErr the
	// hashes whose read failed; download takes them from here first.
	pre    map[string][]byte
	preErr map[string]error
	// skippedRefused: the router refused config/skipped.json (one from before D-139); the laptop
	// does not send it again in this process.
	skippedRefused bool
	// id is this device's id in the last welcome, also one before a restart. The laptop's config class (state.md §13.7): cfgStays
	// says how many files this pass found to stay here, cfgHeld whether it found one as its record has it, emptied that evict
	// could not write what it noted, cfgGone since when each missing file is gone, one of the memory too (it is deleted after
	// deleteWait), noRules since when each joined file says that it has no rules (joinedPut). The class is held back after a
	// failed commit (cfgHold, joinHold for the joined files) and until cfgDue by the commits an hour.
	id         string
	cfgStays   int
	cfgHeld    bool
	emptied    bool
	cfgGone    map[string]time.Time
	noRules    map[string]time.Time
	deleteWait time.Duration
	cfgHold    hold
	joinHold   hold
	cfgDue     time.Time
	merge      setupTurn          // config_merge.go
	older      olderState         // older.go
	refused    map[string]noPlace // the stored conversations that cannot be put here, by session (placeTranscript)
	refusedAt  time.Time          // when they were last forgotten, so that each is asked about again
	made       map[string]made    // the files that a step for an older session has ready for filePut (backfill.go)
	keptOut    map[string]bool    // the folders whose project's values are replaced (keepOut)
	keptAll    bool               // the text at hand had those of the projects around looked at too (keepOutAround)
	partly     bool               // this pass put a step off, so it does not know of every file (clean)
	noList     string             // why the adapter made no list the last time: once in the log (generatedPut)
	// seen are the shared-class files this process has found or written on this device's disk. A
	// machine takes a recorded file that is missing for a delete only when it is one of them: its
	// trees can be lost while its records stay (state.md §13.6).
	seen map[string]bool
	// rewritten are the config files whose stored copy this process has made or checked. One that goes up sanitized
	// (settings.json) is read once more after a start, changed or not: a newer build may drop more from it (state.md §14).
	rewritten map[string]bool
	// keptParts are the folders that the setup files have parts for, "<file> <space>/<folder>", and whether each was kept
	// at the last look (lookAgain).
	keptParts sync.Map

	mu        sync.Mutex
	head      int64
	applied   int64
	known     int64 // up to here every change is on this device: applied, and its own commits after it
	lastErr   *contract.ErrorBody
	stand     standing // status.go
	pendingDn int64
	cfgLeft   int64 // files a running config materialization still has to fetch
	// The router has no room (noteRoom): until roomAt nothing is stored. roomErr is its refusal.
	// roomSeen and roomBudget are the room for this and storageBudgetBytes, both as they were then.
	roomAt     time.Time
	roomErr    error
	roomSeen   int64
	roomBudget int64
	spread     time.Duration // daySpread
	setup      setupWait     // the setup's first copy (hold.go)
	warnings   []contract.Warning
	wake       chan struct{}
	stopped    chan struct{} // closed when the loop of Start has ended

	// syncs are what the router has of the sessions as of the last save, for Registrations; unsent are those whose last flush
	// did not get work in time (setUnsent).
	syncs  map[string]synced
	unsent map[string]bool
	// bases are the stored versions that the copies here go on from, and stored what the router has of the conversations, as
	// far as this device knows: for StoredAhead.
	bases  map[string]base
	stored map[string]storedText
	// placed is when this process last wrote a stored conversation here. strays are those with which a window went on that has
	// not read it, until their record says so on the disk (rest.go).
	placed map[string]time.Time
	strays map[string]bool
	// kept are chunks of stored conversations that are not in place yet, by their hashes (keptChunk); keptTurn counts them.
	kept     map[string]*keptChunk
	keptTurn int64
	life     context.Context // of Start; nil: it did not start
	// inUse are the sessions that PrepareSession refused last, since a program has them open: Registrations name it, also
	// one that no terminal runs, or the router would give the session to this device again and again.
	inUse map[string]bool
	// passEnd ends the running background pass (RunOnce) at its next step; flushes counts the flushes that wait for work.
	passEnd context.CancelCauseFunc
	passAt  time.Time
	flushes atomic.Int32

	// welcome is the last welcome: this device's name and id, still used while the socket is down.
	welcome atomic.Pointer[welcomed]

	// changedDirs are the device folders whose entries were changed since the last save, by the
	// directory they live under (noteChanged, flushChanged).
	dirMu       sync.Mutex
	changedDirs map[string]map[string]struct{}
	// clearedDirs are the device folders without the temp files of an earlier process (dropTemps, under dirMu).
	clearedDirs map[string]bool

	// loggedCode and loggedAt are the last failure fail wrote to the log, and when (under mu).
	loggedCode contract.ErrorCode
	loggedAt   time.Time
}

var (
	_ contract.AgentStateSync    = (*Sync)(nil)
	_ contract.NewAgentStateSync = New
)

// firstAgent is the kind that every device has and uses, so its namespace is looked at once in FullRescanIntervalS.
const firstAgent = "claude"

// onNews: the namespace of any other agent is read only when a head or a grant says that there is news in it, so an agent
// that nobody uses costs no request (agents.md §3.12, D-743).
func (s *Sync) onNews() bool { return s.ns != contract.AgentNamespace(firstAgent) }

// New is A2's contract.NewAgentStateSync. deps.Storage, deps.StateDir and deps.Role are required;
// Adapter, Tokenizer, Leases and Events may come later through Start.
func New(deps contract.AgentDeps) (contract.AgentStateSync, error) {
	s, err := NewSync(deps)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// NewSync is New returning the concrete type (RunOnce and Warnings for the runtime and tests).
func NewSync(deps contract.AgentDeps) (*Sync, error) {
	if deps.Storage == nil || deps.StateDir == "" || !filepath.IsAbs(deps.StateDir) {
		return nil, contract.NewError(contract.CodeInvalidRequest, "agent state: Storage and an absolute StateDir are required")
	}
	if deps.Role != contract.DeviceLaptop && deps.Role != contract.DeviceMachine {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "agent state: unknown role %q", deps.Role)
	}
	if deps.Clock == nil {
		deps.Clock = contract.SystemClock
	}
	kind := firstAgent
	if deps.Adapter != nil {
		kind = deps.Adapter.Kind()
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	s := &Sync{deps: deps, ns: contract.AgentNamespace(kind), dir: filepath.Join(deps.StateDir, "agentstate"), log: deps.Logger,
		clock: deps.Clock, adapter: deps.Adapter, tok: deps.Tokenizer, leases: deps.Leases, events: deps.Events,
		remote: map[string]contract.Entry{}, seen: map[string]bool{}, cfgGone: map[string]time.Time{}, rewritten: map[string]bool{}, inUse: map[string]bool{},
		noRules: map[string]time.Time{}, unsent: map[string]bool{}, wake: make(chan struct{}, 1),
		debounce: contract.TranscriptSyncDebounceMs * time.Millisecond, conc: contract.UploadConcurrency,
		deleteWait: contract.ConfigDeleteWaitMs * time.Millisecond, spread: daySpread(), setup: newSetupWait(deps.Storage)}
	if v := deps.Overrides.TranscriptSyncDebounceMs; v != nil && *v > 0 {
		s.debounce = time.Duration(*v) * time.Millisecond
	}
	if v := deps.Overrides.UploadConcurrency; v != nil && *v > 0 {
		s.conc = int(*v)
	}
	if v := deps.Overrides.ConfigDeleteWaitMs; v != nil && *v > 0 {
		s.deleteWait = time.Duration(*v) * time.Millisecond
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	s.applied, s.id = s.st.Applied, s.st.Device
	s.older.spent, s.older.dayMax = s.st.Spent, contract.SessionBackfillDayBytes
	s.noteSyncs()
	return s, nil
}

// Start wires the collaborators and starts the background loop (tail and upload sessions, pull
// the namespace); it returns at once and the loop runs until ctx ends.
func (s *Sync) Start(ctx context.Context, adapter contract.AgentAdapter, tok contract.Tokenizer,
	leases contract.LeaseOracle, events contract.EventSink) error {
	s.work.Lock()
	defer s.work.Unlock()
	if s.started {
		return contract.NewError(contract.CodeInvalidState, "agent state: already started")
	}
	s.mu.Lock() // Registrations reads them without work
	if adapter != nil {
		s.adapter = adapter
	}
	if tok != nil {
		s.tok = tok
	}
	if leases != nil {
		s.leases = leases
	}
	if events != nil {
		s.events = events
	}
	err := s.ready()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if s.ns != contract.AgentNamespace(s.adapter.Kind()) {
		s.ns = contract.AgentNamespace(s.adapter.Kind())
	}
	s.started = true
	done := make(chan struct{})
	s.mu.Lock()
	s.stopped, s.older.last, s.life = done, s.clock.Now(), ctx
	s.mu.Unlock()
	s.older.runs = s.deps.Role == contract.DeviceLaptop
	var loops sync.WaitGroup
	loops.Go(func() { s.loop(ctx) })
	if s.older.runs {
		loops.Go(func() { s.olderLoop(ctx) })
	}
	go func() {
		loops.Wait()
		close(done)
	}()
	return nil
}

// Stopped is closed when the background loop of Start has ended: ctx ended and the pass in flight
// finished, so nothing writes to StateDir afterwards (nil before Start).
func (s *Sync) Stopped() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

func (s *Sync) ready() error {
	if s.adapter == nil || s.tok == nil || s.leases == nil || s.events == nil {
		return contract.NewError(contract.CodeInvalidState, "agent state: adapter, tokenizer, leases and events are required")
	}
	return nil
}

func (s *Sync) loop(ctx context.Context) {
	t := s.clock.NewTicker(s.debounce)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		case <-s.wake:
		}
		if ctx.Err() != nil {
			return // select picks at random among ready cases: no pass after ctx ended
		}
		_ = s.RunOnce(ctx)
	}
}

// RunOnce is one pass of the background loop: pull the namespace, upload changed session state
// of sessions this device may write, emit their events, materialize recent sessions held
// elsewhere and sync the shared and config classes.
//
// Its calls to the router end syncCallGiveUpMs after the first of them that failed, and the pass with them; so does a pass
// that a flush waits for (state.md §13.6). It saves what it has, and the next one goes on.
func (s *Sync) RunOnce(ctx context.Context) error {
	if err := s.lockCtx(ctx); err != nil {
		return err
	}
	defer s.work.Unlock()
	return s.pass(ctx, false)
}

// FlushAll is one pass for a server that powers off: it looks at every file, also at those that the last pass saw a
// moment ago, and brings no other device's sessions here. Without an error the router has all that this device may send.
// Like the flush of a session it ends the background pass that has the lock, and does not wait until there may be room again.
func (s *Sync) FlushAll(ctx context.Context) error {
	if err := s.lockNow(ctx); err != nil {
		return err
	}
	defer s.work.Unlock()
	s.tryNow()
	return s.pass(ctx, true)
}

// pass is RunOnce or FlushAll; the caller holds work.
func (s *Sync) pass(ctx context.Context, all bool) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(lfsync.WithRetryLimit(ctx, contract.SyncCallGiveUpMs*time.Millisecond))
	defer cancel(nil)
	s.setPassEnd(cancel)
	defer s.setPassEnd(nil)
	if !all && s.flushes.Load() > 0 { // asked once a flush can end this pass, so that none waits for all of it
		return nil // it goes first
	}
	s.partly, s.keptAll = false, false
	s.mu.Lock()
	clear(s.stand.later)
	s.mu.Unlock()
	var errs []error
	if len(s.newStrays()) > 0 { // before anything that waits: no text says it once it is forgotten
		if err := s.save(); err != nil {
			errs = append(errs, err)
		}
	}
	s.placeKept(ctx)
	now := s.clock.Now()
	// sync.head hints drive pulls; a full pull every FullRescanIntervalS covers lost hints
	full := !s.onNews() && now.Sub(s.lastPull) >= contract.FullRescanIntervalS*time.Second
	if err := s.pull(ctx, full); err != nil {
		errs = append(errs, err)
		if ctx.Err() == nil {
			// In the log and the status now, not when the pass ends: a laptop's pass still runs the owner's npm
			// (Generator), which takes seconds on a busy computer.
			_ = s.fail(err)
		}
	} else {
		if full {
			s.lastPull = now
		}
		if now.Sub(s.refusedAt) >= contract.FullRescanIntervalS*time.Second {
			s.refused, s.refusedAt = nil, now
		}
		s.forgetLost()
	}
	if !s.heard() {
		if all {
			errs = append(errs, errUnheard)
		}
		return s.fail(errors.Join(append(errs, s.save())...))
	}
	locals, err := locals(ctx, s.adapter, KeepsAny(s.tok.Profile()))
	if err != nil {
		errs = append(errs, err)
	}
	scanFiles := all || now.Sub(s.lastScan) >= contract.FileSyncDebounceMs*time.Millisecond
	unsaved := map[string]bool{} // by session listed: what this device wrote there may be stored nowhere yet
	var older []contract.LocalSession
	s.forgetWiped()
	for _, ls := range locals { // the setup can hold a value of any of them, and any text can name the folder of any
		s.addFolder(ls.StartAbs)
		s.addFolder(ls.CwdAbs)
		if _, _, ok := LinkedOf(s.tok.Profile().Spaces, ls.CwdAbs); ok { // a kept project's values stay out of chats too
			s.keepOut(ctx, ls.CwdAbs)
		}
	}
	look, stays, apart := foldersOf(s.tok.Profile()), map[string]bool{}, map[string]bool{}
	stay := func(ls contract.LocalSession, lasting bool) {
		unsaved[ls.SessionID], stays[ls.SessionID] = lasting, lasting
		if err := s.staysHere(ls, lasting); err != nil {
			errs = append(errs, err)
		}
	}
	for _, ls := range locals {
		if ctx.Err() != nil {
			errs = append(errs, ctxError(ctx))
			break
		}
		unsaved[ls.SessionID] = false
		if yes, lasting := look.private(ls); yes {
			stay(ls, lasting)
			continue
		}
		if _, _, ok := SpaceOf(s.tok.Profile(), ls.CwdAbs); !ok {
			apart[ls.SessionID] = true
			continue
		}
		welcome := s.lastWelcome().ServerTime
		if err := s.syncLocalSession(ctx, ls, scanFiles); errors.Is(err, errPrivate) {
			stay(ls, true) // it became so in the middle of the pass
			continue
		} else if err != nil {
			unsaved[ls.SessionID] = true
			if !s.typed() || !isStale(err) { // else a reply runs on another computer, which is no failure
				errs = append(errs, err)
			}
		} else if !s.suspended(ls.SessionID) {
			s.session(ls.SessionID).looked = &welcome
		}
		if s.session(ls.SessionID).Filtered && s.old(ls.UpdatedAt, 0) {
			older = append(older, ls)
		}
	}
	if ctx.Err() == nil {
		slices.SortFunc(older, func(a, b contract.LocalSession) int {
			return cmp.Or(cmp.Compare(b.UpdatedAt, a.UpdatedAt), cmp.Compare(a.SessionID, b.SessionID))
		})
		s.older.list, s.older.unsaved, s.older.stays, s.older.apart, s.older.folders = older, unsaved, stays, apart, nil
		s.countUp()
	}
	if !all && ctx.Err() == nil && !s.older.runs {
		if err := s.materializeRecent(ctx, unsaved); err != nil {
			errs = append(errs, err)
		}
	}
	if scanFiles && ctx.Err() == nil {
		s.lastScan = now
		if err := s.syncSharedAndConfig(ctx, false); err != nil {
			errs = append(errs, err)
		}
	}
	if err := s.save(); err != nil {
		errs = append(errs, err)
	}
	s.tellBack(ctx, false)
	switch {
	case all && ctx.Err() != nil:
		errs = append(errs, ctxError(ctx)) // it did not get to the end, whatever ended it: nobody may take that for saved
	case errors.Is(context.Cause(ctx), errFlush):
		return nil // no failure: the next pass does the rest
	}
	if err := errors.Join(errs...); err != nil || !scanFiles {
		return s.fail(err)
	}
	s.clean()
	s.tell()
	return nil
}

// addFolder tells the tokenizer of a session's folder, as it was typed on this device (D-858).
func (s *Sync) addFolder(cwd string) {
	if t, ok := s.tok.(interface{ AddFolder(string) }); ok && cwd != "" {
		t.AddFolder(cwd)
	}
}

// errFlush ends a pass because a flush waits for the lock.
var errFlush = errors.New("a flush waits")

func (s *Sync) setPassEnd(end context.CancelCauseFunc) {
	s.mu.Lock()
	s.passEnd, s.passAt = end, s.clock.Now()
	s.mu.Unlock()
}

// endPass ends the background pass that runs, if one does.
func (s *Sync) endPass(why error) {
	s.mu.Lock()
	end := s.passEnd
	s.mu.Unlock()
	if end != nil {
		end(why)
	}
}

// answered takes the answer of a call to the router. The storage client sends a request again while that helps; what it
// gave up on, the next call of the same pass would only wait for again. An "internal" that comes sooner is of this device.
func (s *Sync) answered(err error) {
	if !tryAgain(err) {
		return
	}
	s.mu.Lock()
	long := s.clock.Now().Sub(s.passAt) >= contract.SyncCallGiveUpMs*time.Millisecond
	s.mu.Unlock()
	if long || !contract.IsCode(err, contract.CodeInternal) {
		s.endPass(err)
	}
}

// tryAgain reports whether the router may take the same request later. A lack of room has its own wait (noteRoom).
func tryAgain(err error) bool {
	var e *contract.Error
	return errors.As(err, &e) && e.Retryable && !contract.IsNoRoom(e) && e.Code != contract.CodeLocked
}

// logf is the logger; a Sync built without NewSync (tests of single steps) has none and discards.
func (s *Sync) logf() *slog.Logger {
	if s.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.log
}

// fail records err as the namespace's last error and returns it. Without one the last stays: only a pass that looked at
// every file ends it (clean), so what a router refused does not come and go.
func (s *Sync) fail(err error) error {
	defer s.tell()
	if err == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var ce *contract.Error
	if errors.As(err, &ce) {
		b := ce.Body()
		s.lastErr = &b
	} else {
		s.lastErr = &contract.ErrorBody{Code: contract.CodeInternal, Message: err.Error()}
	}
	// One line when a failure begins or changes, then at most one a minute: a pass runs every
	// debounce, and on a slow link single passes fail between passes that work.
	if now := s.clock.Now(); s.loggedCode != s.lastErr.Code || now.Sub(s.loggedAt) >= failureLogEvery {
		s.loggedCode, s.loggedAt = s.lastErr.Code, now
		s.logf().Warn("agent state sync failed", "namespace", s.ns, "code", string(s.lastErr.Code), "err", err)
	}
	return err
}

// failureLogEvery is the least time between two log lines of the same failure (fail).
const failureLogEvery = time.Minute

func ctxError(ctx context.Context) error {
	return contract.Errorf(contract.CodeUnavailable, "agent state: %v", ctx.Err())
}

// OnHead records the router head of the agent namespace and wakes the loop; it never blocks.
func (s *Sync) OnHead(ns string, seq int64) {
	if ns != s.ns {
		return
	}
	s.mu.Lock()
	if seq > s.head {
		s.head = seq
	}
	s.mu.Unlock()
	s.tell()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Warnings are the current warnings (session_large, conflict_branch, config_files_skipped) for
// device.status.
func (s *Sync) Warnings() []contract.Warning {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append(slices.Clone(s.warnings), s.setupWarnings()...)
}

// clearWarn drops the warning of code that names no session.
func (s *Sync) clearWarn(code contract.WarningCode) { s.dropWarn(code, nil) }

// clearSessionWarn drops the one that names sid.
func (s *Sync) clearSessionWarn(code contract.WarningCode, sid string) { s.dropWarn(code, sid) }

func (s *Sync) dropWarn(code contract.WarningCode, sessionID any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warnings = slices.DeleteFunc(s.warnings, func(w contract.Warning) bool {
		return w.Code == code && w.Details["sessionId"] == sessionID
	})
}

// unlocked runs fn with work released; the caller holds work before and after. What fn touches
// must not be guarded by work.
func (s *Sync) unlocked(fn func()) {
	s.work.Unlock()
	defer s.work.Lock()
	fn()
}

func (s *Sync) warn(w contract.Warning) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, old := range s.warnings {
		if old.Code == w.Code && old.Details["sessionId"] == w.Details["sessionId"] {
			s.warnings[i] = w
			return
		}
	}
	s.warnings = append(s.warnings, w)
}

// Registrations are this device's sessions inside a space (stream.md §7.5). It never waits for the lock: the router
// hears of the sessions while a pass is stuck with it.
func (s *Sync) Registrations(ctx context.Context) ([]contract.SessionRegistration, error) {
	s.mu.Lock()
	err, adapter, tok, syncs, inUse, unsent := s.ready(), s.adapter, s.tok, s.syncs, maps.Clone(s.inUse), maps.Clone(s.unsent)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	locals, err := locals(ctx, adapter, KeepsAny(tok.Profile()))
	if err != nil {
		return nil, err
	}
	var out []contract.SessionRegistration
	look := foldersOf(tok.Profile())
	for _, ls := range locals {
		at := look.of(ls.CwdAbs)
		if private, _ := look.private(ls); private || !at.linked {
			continue
		}
		spaceID, rel := at.space, at.rel
		reg := contract.SessionRegistration{SessionID: ls.SessionID, Agent: adapter.Kind(), SpaceID: spaceID, Cwd: rel,
			UpdatedAt: ls.UpdatedAt, Kind: contract.RunnerACP, StateSync: contract.StateSyncMetadata}
		// Only the folder around cwd: the router uses no other one, and that one may be a folder that does not sync.
		if from := look.of(ls.StartAbs); from.linked && from.space == spaceID && from.rel != rel && (from.rel == "" || strings.HasPrefix(rel, from.rel+"/")) {
			start := from.rel
			reg.StartCwd = &start
		}
		if ls.Title != "" {
			t := ls.Title
			reg.Title = &t
		}
		if ls.CreatedAt > 0 {
			c := ls.CreatedAt
			reg.CreatedAt = &c
		}
		b := ls.StateBytes
		reg.StateBytes = &b
		if k, ok := adapter.(KindReporter); ok {
			reg.Kind = k.SessionKind(ctx, ls.SessionID)
		}
		if a, ok := adapter.(Attacher); ok {
			reg.Attached = a.Attachment(ls.SessionID)
		}
		if a, ok := adapter.(OpenChecker); ok && reg.Attached == nil && inUse[ls.SessionID] {
			if _, pids := a.SessionOpen(ls.SessionID); len(pids) > 0 {
				pid := int64(pids[0])
				reg.Attached = &contract.RegistrationAttached{Kind: "tui", PID: &pid}
			}
		}
		if st := syncs[ls.SessionID]; st.state != "" {
			reg.StateSync, reg.Behind = st.state, st.behind || unsent[ls.SessionID] || s.unseen(st)
		}
		out = append(out, reg)
	}
	// The shortest folder first: which of them are projects does not depend on the sessions' ids then (state.md §17.3).
	started := func(r contract.SessionRegistration) string {
		if r.StartCwd != nil {
			return *r.StartCwd
		}
		return r.Cwd
	}
	slices.SortFunc(out, func(a, b contract.SessionRegistration) int {
		return cmp.Or(cmp.Compare(len(started(a)), len(started(b))), cmp.Compare(a.SessionID, b.SessionID))
	})
	return out, nil
}

// synced is a session's stateSync, and whether the last upload of its state did not go through. While sessions are typed
// also the transcript as the last look had it (sessRec).
type synced struct {
	state      contract.StateSync
	behind     bool
	path       string
	size, time int64
	looked     *int64
}

// base is a stored version of a conversation.
type base struct {
	version int64
	cid     string
}

// storedText is what the router has of a conversation: its content id, and the device that wrote it.
type storedText struct{ cid, by string }

// unseen reports whether the transcript is another one than at the last look, while no pass was done with it since this
// process runs and since the last welcome: a computer that wakes says so before its pass gets there (stream.md §7.5).
func (s *Sync) unseen(st synced) bool {
	if !s.typed() || st.path == "" || st.looked != nil && *st.looked == s.lastWelcome().ServerTime {
		return false
	}
	info, err := os.Lstat(st.path)
	return err == nil && (info.Size() != st.size || info.ModTime().UnixNano() != st.time)
}

// goesOnFrom notes the stored version that the copy of sid here goes on from.
func (s *Sync) goesOnFrom(sid string, version int64, cid string) {
	r := s.session(sid)
	t := &r.Transcript
	t.RemoteVersion, t.RemoteCID, r.whole = version, cid, cid
	if t.RemoteSize = t.LogicalSize; cid != contract.ContentID(t.Chunks) {
		t.RemoteSize = s.remote[transcriptLP(sid)].Size // the copy has more by now
	}
	s.dropKept(sid, nil)
	astray, by := s.astray(sid), s.id
	if e := s.remote[transcriptLP(sid)]; e.Version == version {
		by = e.DeviceID // else this device wrote it just now
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	note(&s.stored, sid, storedText{cid, by})
	if !astray {
		note(&s.bases, sid, base{version, cid})
	}
}

// noteSyncs notes them for Registrations.
func (s *Sync) noteSyncs() {
	syncs, bases := make(map[string]synced, len(s.st.Sessions)), make(map[string]base, len(s.st.Sessions))
	for sid, r := range s.st.Sessions {
		syncs[sid] = synced{r.StateSync, r.Behind, r.Transcript.LocalPath, r.LookSize, r.LookTime, r.looked}
		if r.Transcript.RemoteCID != "" && !r.Astray {
			bases[sid] = base{r.Transcript.RemoteVersion, r.Transcript.RemoteCID}
		}
	}
	s.mu.Lock()
	s.syncs, s.bases = syncs, bases
	s.mu.Unlock()
}

// spaces are the local spaces of the path profile.
func (s *Sync) spaces() []contract.LocalSpace {
	var out []contract.LocalSpace
	profile := s.tok.Profile()
	for id, p := range profile.Spaces {
		out = append(out, contract.LocalSpace{SpaceID: id, Path: p, Kept: profile.Kept})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SpaceID < out[j].SpaceID })
	return out
}
