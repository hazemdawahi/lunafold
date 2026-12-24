package agentstate

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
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
	// The laptop's config class (state.md §13.7): id is this device's id in the last welcome, cfgStays
	// how many files this pass found to stay here, cfgHeld whether it found one as its record has it,
	// cfgGone since when each missing file is gone (it is deleted after deleteWait), noRules since when each
	// joined file says that it has no rules (joinedPut). The class is held back after a failed commit
	// (cfgHold, joinHold for the joined files) and until cfgDue by the commits an hour.
	id         string
	cfgStays   int
	cfgHeld    bool
	cfgGone    map[string]time.Time
	noRules    map[string]time.Time
	deleteWait time.Duration
	cfgHold    hold
	joinHold   hold
	cfgDue     time.Time
	// seen are the shared-class files this process has found or written on this device's disk. A
	// machine takes a recorded file that is missing for a delete only when it is one of them: its
	// trees can be lost while its records stay (state.md §13.6).
	seen map[string]bool
	// rewritten are the config files whose stored copy this process has made or checked. One that goes up sanitized
	// (settings.json) is read once more after a start, changed or not: a newer build may drop more from it (state.md §14).
	rewritten map[string]bool

	mu        sync.Mutex
	head      int64
	applied   int64
	lastErr   *contract.ErrorBody
	pendingUp int64
	pendingDn int64
	cfgLeft   int64 // files a running config materialization still has to fetch
	// The router has no room (noteRoom): until roomAt nothing is stored. roomErr is its refusal, roomWait the last wait.
	roomAt   time.Time
	roomErr  error
	roomWait time.Duration
	warnings []contract.Warning
	wake     chan struct{}
	stopped  chan struct{} // closed when the loop of Start has ended

	// welcome is the last welcome: this device's name and id, still used while the socket is down.
	welcome atomic.Pointer[contract.DeviceWelcomeMsg]

	// changedDirs are the device folders whose entries were changed since the last save, by the
	// directory they live under (noteChanged, flushChanged).
	dirMu       sync.Mutex
	changedDirs map[string]map[string]struct{}

	// loggedCode and loggedAt are the last failure fail wrote to the log, and when (under mu).
	loggedCode contract.ErrorCode
	loggedAt   time.Time
}

var (
	_ contract.AgentStateSync    = (*Sync)(nil)
	_ contract.NewAgentStateSync = New
)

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
	kind := "claude"
	if deps.Adapter != nil {
		kind = deps.Adapter.Kind()
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	s := &Sync{deps: deps, ns: contract.AgentNamespace(kind), dir: filepath.Join(deps.StateDir, "agentstate"), log: deps.Logger,
		clock: deps.Clock, adapter: deps.Adapter, tok: deps.Tokenizer, leases: deps.Leases, events: deps.Events,
		remote: map[string]contract.Entry{}, seen: map[string]bool{}, rewritten: map[string]bool{},
		noRules: map[string]time.Time{}, wake: make(chan struct{}, 1),
		debounce: contract.TranscriptSyncDebounceMs * time.Millisecond, conc: contract.UploadConcurrency,
		deleteWait: contract.ConfigDeleteWaitMs * time.Millisecond}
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
	s.applied = s.st.Applied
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
	if err := s.ready(); err != nil {
		return err
	}
	if s.ns != contract.AgentNamespace(s.adapter.Kind()) {
		s.ns = contract.AgentNamespace(s.adapter.Kind())
	}
	s.started = true
	done := make(chan struct{})
	s.mu.Lock()
	s.stopped = done
	s.mu.Unlock()
	go s.loop(ctx, done)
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

func (s *Sync) loop(ctx context.Context, done chan struct{}) {
	defer close(done)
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
func (s *Sync) RunOnce(ctx context.Context) error {
	s.work.Lock()
	defer s.work.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	s.lastWelcome()
	var errs []error
	now := s.clock.Now()
	// sync.head hints drive pulls; a full pull every FullRescanIntervalS covers lost hints
	full := now.Sub(s.lastPull) >= contract.FullRescanIntervalS*time.Second
	if err := s.pull(ctx, full); err != nil {
		errs = append(errs, err)
		if ctx.Err() == nil {
			// In the log and the status now, not when the pass ends: a laptop's pass still runs the owner's npm
			// (Generator), which takes seconds on a busy computer and may never answer.
			_ = s.fail(err)
		}
	} else {
		if full {
			s.lastPull = now
		}
		s.forgetLost()
	}
	locals, err := s.adapter.ListLocal(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	scanFiles := now.Sub(s.lastScan) >= contract.FileSyncDebounceMs*time.Millisecond
	unsaved := map[string]bool{} // what this device wrote there may be stored nowhere yet
	for _, ls := range locals {
		if err := ctx.Err(); err != nil {
			return s.fail(ctxError(ctx))
		}
		if _, _, ok := SpaceOf(s.tok.Profile().Spaces, ls.CwdAbs); !ok {
			continue
		}
		if err := s.syncLocalSession(ctx, ls, scanFiles); err != nil {
			errs = append(errs, err)
			unsaved[ls.SessionID] = true
		}
	}
	if err := s.materializeRecent(ctx, unsaved); err != nil {
		errs = append(errs, err)
	}
	if scanFiles {
		s.lastScan = now
		if err := s.syncSharedAndConfig(ctx, false); err != nil {
			errs = append(errs, err)
		}
	}
	if err := s.save(); err != nil {
		errs = append(errs, err)
	}
	return s.fail(errors.Join(errs...))
}

// logf is the logger; a Sync built without NewSync (tests of single steps) has none and discards.
func (s *Sync) logf() *slog.Logger {
	if s.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.log
}

// fail records err as the namespace's last error (nil clears it) and returns it.
func (s *Sync) fail(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		s.lastErr = nil
		return nil
	}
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
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Status is the namespace state for device.status.
func (s *Sync) Status() []contract.NamespaceSyncStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := contract.NamespaceSyncStatus{Namespace: s.ns, AppliedSeq: s.applied, PendingUploads: s.pendingUp,
		PendingDownloads: s.pendingDn + s.cfgLeft}
	if s.lastErr != nil {
		e := *s.lastErr
		st.LastError = &e
	}
	return []contract.NamespaceSyncStatus{st}
}

// Warnings are the current warnings (session_large, conflict_branch, config_files_skipped) for
// device.status.
func (s *Sync) Warnings() []contract.Warning {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]contract.Warning(nil), s.warnings...)
}

// clearWarn drops the warning of code that names no session.
func (s *Sync) clearWarn(code contract.WarningCode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warnings = slices.DeleteFunc(s.warnings, func(w contract.Warning) bool {
		return w.Code == code && w.Details["sessionId"] == nil
	})
}

// unlocked runs fn with work released; the caller holds work before and after. What fn touches
// must not be guarded by work.
func (s *Sync) unlocked(fn func()) {
	s.work.Unlock()
	defer s.work.Lock()
	fn()
}

func (s *Sync) setCfgLeft(n int64) {
	s.mu.Lock()
	s.cfgLeft = n
	s.mu.Unlock()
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

// Registrations are this device's sessions inside a space (stream.md §7.5).
func (s *Sync) Registrations(ctx context.Context) ([]contract.SessionRegistration, error) {
	s.work.Lock()
	defer s.work.Unlock()
	if err := s.ready(); err != nil {
		return nil, err
	}
	locals, err := s.adapter.ListLocal(ctx)
	if err != nil {
		return nil, err
	}
	var out []contract.SessionRegistration
	for _, ls := range locals {
		spaceID, rel, ok := SpaceOf(s.tok.Profile().Spaces, ls.CwdAbs)
		if !ok {
			continue
		}
		reg := contract.SessionRegistration{SessionID: ls.SessionID, Agent: s.adapter.Kind(), SpaceID: spaceID, Cwd: rel,
			UpdatedAt: ls.UpdatedAt, Kind: contract.RunnerACP, StateSync: contract.StateSyncMetadata}
		// Only the folder around cwd: the router uses no other one, and that one may be a folder that does not sync.
		if id, start, ok := SpaceOf(s.tok.Profile().Spaces, ls.StartAbs); ok && id == spaceID && start != rel && (start == "" || strings.HasPrefix(rel, start+"/")) {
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
		if k, ok := s.adapter.(KindReporter); ok {
			reg.Kind = k.SessionKind(ctx, ls.SessionID)
		}
		if a, ok := s.adapter.(Attacher); ok {
			reg.Attached = a.Attachment(ls.SessionID)
		}
		if r := s.st.Sessions[ls.SessionID]; r != nil && r.StateSync != "" {
			reg.StateSync = r.StateSync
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

// spaces are the local spaces of the path profile.
func (s *Sync) spaces() []contract.LocalSpace {
	var out []contract.LocalSpace
	for id, p := range s.tok.Profile().Spaces {
		out = append(out, contract.LocalSpace{SpaceID: id, Path: p})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SpaceID < out[j].SpaceID })
	return out
}

func (s *Sync) setPending(up, down int64) {
	s.mu.Lock()
	s.pendingUp, s.pendingDn = up, down
	s.mu.Unlock()
}
