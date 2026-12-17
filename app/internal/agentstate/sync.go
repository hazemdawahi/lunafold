package agentstate

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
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
	started  bool
	lastScan time.Time
	lastPull time.Time

	mu        sync.Mutex
	head      int64
	applied   int64
	lastErr   *contract.ErrorBody
	pendingUp int64
	pendingDn int64
	warnings  []contract.Warning
	wake      chan struct{}
	stopped   chan struct{} // closed when the loop of Start has ended

	// name is the device name of the last welcome, still used while the socket is down.
	name atomic.Pointer[string]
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
	s := &Sync{deps: deps, ns: contract.AgentNamespace(kind), dir: filepath.Join(deps.StateDir, "agentstate"),
		clock: deps.Clock, adapter: deps.Adapter, tok: deps.Tokenizer, leases: deps.Leases, events: deps.Events,
		remote: map[string]contract.Entry{}, wake: make(chan struct{}, 1),
		debounce: contract.TranscriptSyncDebounceMs * time.Millisecond, conc: contract.UploadConcurrency}
	if v := deps.Overrides.TranscriptSyncDebounceMs; v != nil && *v > 0 {
		s.debounce = time.Duration(*v) * time.Millisecond
	}
	if v := deps.Overrides.UploadConcurrency; v != nil && *v > 0 {
		s.conc = int(*v)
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
	s.noteName()
	var errs []error
	now := s.clock.Now()
	// sync.head hints drive pulls; a full pull every FullRescanIntervalS covers lost hints
	full := now.Sub(s.lastPull) >= contract.FullRescanIntervalS*time.Second
	if err := s.pull(ctx, full); err != nil {
		errs = append(errs, err)
	} else if full {
		s.lastPull = now
	}
	locals, err := s.adapter.ListLocal(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	scanFiles := now.Sub(s.lastScan) >= contract.FileSyncDebounceMs*time.Millisecond
	for _, ls := range locals {
		if err := ctx.Err(); err != nil {
			return s.fail(ctxError(ctx))
		}
		if _, _, ok := SpaceOf(s.tok.Profile().Spaces, ls.CwdAbs); !ok {
			continue
		}
		if err := s.syncLocalSession(ctx, ls, scanFiles); err != nil {
			errs = append(errs, err)
		}
	}
	if err := s.materializeRecent(ctx, locals); err != nil {
		errs = append(errs, err)
	}
	if scanFiles {
		s.lastScan = now
		if err := s.syncSharedAndConfig(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if err := s.save(); err != nil {
		errs = append(errs, err)
	}
	return s.fail(errors.Join(errs...))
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
	return err
}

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
		PendingDownloads: s.pendingDn}
	if s.lastErr != nil {
		e := *s.lastErr
		st.LastError = &e
	}
	return []contract.NamespaceSyncStatus{st}
}

// Warnings are the current warnings (session_large, conflict_branch) for device.status.
func (s *Sync) Warnings() []contract.Warning {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]contract.Warning(nil), s.warnings...)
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
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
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
