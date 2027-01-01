package sync

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
)

// Options tune a Syncer beyond contract.SyncDeps. Zero values mean the config.md §9 defaults; the
// laptop-overridable values (kind O) come from config.md §1 `overrides`.
type Options struct {
	// FileSyncDebounce is fileSyncDebounceMs.
	FileSyncDebounce time.Duration
	// FullRescanInterval is fullRescanIntervalS.
	FullRescanInterval time.Duration
	// GoneLook is goneLookMs.
	GoneLook time.Duration
	// UploadConcurrency is uploadConcurrency; downloads use it too.
	UploadConcurrency int
	// NoWatcher disables FSEvents/inotify (scans then come from Rescan, Flush and the interval).
	NoWatcher bool
	// Logger receives sync logs (paths and codes, never file contents or tokens); nil: SyncDeps.Logger.
	Logger *slog.Logger
	// windows takes the disks for a Windows PC's (localFS.windows), so that tests show its rules on
	// every system.
	windows bool
	// gitAsStored leaves git's configs as the hub has them, so that a test on a Windows PC can have a Mac too.
	gitAsStored bool
	// BigFolderWait is how long a file waits for the big files in the folder at its place to be deleted (engine.bigBelow).
	BigFolderWait time.Duration
}

func (o Options) withDefaults() Options {
	if o.FileSyncDebounce <= 0 {
		o.FileSyncDebounce = contract.FileSyncDebounceMs * time.Millisecond
	}
	if o.FullRescanInterval <= 0 {
		o.FullRescanInterval = contract.FullRescanIntervalS * time.Second
	}
	if o.GoneLook <= 0 {
		o.GoneLook = contract.GoneLookMs * time.Millisecond
	}
	if o.BigFolderWait <= 0 {
		o.BigFolderWait = roomRetry
	}
	if o.UploadConcurrency <= 0 {
		o.UploadConcurrency = contract.UploadConcurrency
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return o
}

// Syncer implements contract.Syncer for this device's space folders.
type Syncer struct {
	deps contract.SyncDeps
	opts Options
	log  *slog.Logger

	mu      gosync.Mutex
	started bool
	stopped bool
	store   *store
	engines map[string]*engine
	cancel  context.CancelFunc
	wg      gosync.WaitGroup
	unwatch func()
	// ended is closed once the engines of the run Stop ended are gone.
	ended chan struct{}

	// hold says when first copies are tried again, spread what this device waits after the end of a used-up day.
	hold   *pace.Hold
	spread time.Duration

	id      identity
	devices *deviceKinds
	// born is the wall time this syncer was made: a temp file last modified before it is an earlier
	// process's (file times are the OS clock's, not deps.Clock's).
	born time.Time
}

var (
	_ contract.NewSyncer = New
	_ contract.Syncer    = (*Syncer)(nil)
)

// New builds the Syncer from its dependencies (architecture.md §5.3); deps.Overrides tune it.
func New(deps contract.SyncDeps) (contract.Syncer, error) {
	return NewWithOptions(deps, Options{})
}

// withOverrides fills the options not set explicitly from the config.md §1 overrides (positive
// values only; the rest keep the §9 defaults).
func (o Options) withOverrides(ov contract.Overrides) Options {
	if v := ov.FileSyncDebounceMs; o.FileSyncDebounce <= 0 && v != nil && *v > 0 {
		o.FileSyncDebounce = time.Duration(*v) * time.Millisecond
	}
	if v := ov.FullRescanIntervalS; o.FullRescanInterval <= 0 && v != nil && *v > 0 {
		o.FullRescanInterval = time.Duration(*v) * time.Second
	}
	if v := ov.UploadConcurrency; o.UploadConcurrency <= 0 && v != nil && *v > 0 {
		o.UploadConcurrency = int(*v)
	}
	return o
}

// NewWithOptions is New with test knobs; options left zero come from deps.Overrides, then the
// defaults.
func NewWithOptions(deps contract.SyncDeps, opts Options) (*Syncer, error) {
	switch {
	case deps.Storage == nil:
		return nil, contract.NewError(contract.CodeInvalidRequest, "sync: Storage is required")
	case deps.Router == nil:
		return nil, contract.NewError(contract.CodeInvalidRequest, "sync: Router is required")
	case deps.StateDir == "":
		return nil, contract.NewError(contract.CodeInvalidRequest, "sync: StateDir is required")
	case deps.Role != contract.DeviceLaptop && deps.Role != contract.DeviceMachine:
		return nil, contract.Errorf(contract.CodeInvalidRequest, "sync: invalid role %q", deps.Role)
	}
	if deps.Clock == nil {
		deps.Clock = contract.SystemClock
	}
	if opts.Logger == nil {
		opts.Logger = deps.Logger // the daemon's log (D-324); with neither, the lines are discarded
	}
	opts = opts.withOverrides(deps.Overrides).withDefaults()
	s := &Syncer{deps: deps, opts: opts, log: opts.Logger, engines: map[string]*engine{}, born: time.Now(),
		hold: HoldOf(deps.Storage), spread: holdSpread()}
	s.id.router = deps.Router
	s.id.clock = deps.Clock
	s.devices = newDeviceKinds(deps.Storage, deps.Clock, opts.FullRescanInterval)
	return s, nil
}

// Start opens the sync database, then scans, watches, pulls and uploads every space until Stop.
// It returns once each space's first scan is queued. After a Stop it starts again with the spaces
// and profile it gets then (a machine's space folders moved, D-337): a space whose root is another
// folder now is materialized there from the index (state.md §9), the others go on with the work
// pending in the database. Start while running, or before a Stop has finished, is invalid_state.
func (s *Syncer) Start(ctx context.Context, spaces []contract.LocalSpace, profile contract.PathProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started && !s.stopped {
		return contract.NewError(contract.CodeInvalidState, "sync: already started")
	}
	if s.store != nil {
		return contract.NewError(contract.CodeInvalidState, "sync: the last run has not stopped yet")
	}
	st, err := openStore(s.deps.StateDir)
	if err != nil {
		return err
	}
	s.store = st
	s.started, s.stopped = true, false
	s.engines = map[string]*engine{}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.cancel = cancel
	s.unwatch = s.deps.Router.OnState(func(cs contract.ConnState) {
		for _, e := range s.engineList() {
			e.setOnline(cs == contract.ConnReady)
		}
		if cs == contract.ConnReady {
			s.id.refresh()
			for _, e := range s.engineList() {
				e.postFirst(func(context.Context) { e.reconnected() })
			}
		}
	})
	s.id.refresh()
	var ready []chan struct{}
	for _, sp := range spaces {
		root := sp.Path
		if p, ok := profile.Spaces[sp.SpaceID]; ok && p != "" {
			root = p
		}
		e := newEngine(s, sp.SpaceID, root)
		e.space.Kept = sp.Kept
		s.engines[sp.SpaceID] = e
		r := make(chan struct{})
		ready = append(ready, r)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			e.run(runCtx, r)
		}()
	}
	for _, r := range ready {
		select {
		case <-r:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s *Syncer) engineList() []*engine {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*engine, 0, len(s.engines))
	for _, e := range s.engines {
		out = append(out, e)
	}
	return out
}

// otherRoots are the resolved roots of every space this Syncer syncs.
func (s *Syncer) otherRoots() []string {
	var out []string
	for _, e := range s.engineList() {
		if real, err := filepath.EvalSymlinks(e.root); err == nil {
			out = append(out, real)
		}
	}
	return out
}

func (s *Syncer) engine(ns string) *engine {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.engines[ns]
}

// Stop stops watching and syncing; pending work stays in the database for the next Start. From
// its call on, the spaces are unknown (calls for them fail with not_found) until Start. A Stop
// whose ctx ends before the spaces have stopped returns ctx's error; the next Stop waits again.
func (s *Syncer) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.store == nil {
		s.mu.Unlock()
		return nil
	}
	if !s.stopped {
		s.stopped = true
		s.cancel()
		if s.unwatch != nil {
			s.unwatch()
		}
		s.engines = map[string]*engine{}
		s.ended = make(chan struct{})
		go func(ended chan struct{}) {
			s.wg.Wait()
			close(ended)
		}(s.ended)
	}
	done := s.ended
	s.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store == nil {
		return nil // a Stop that ran beside this one closed it
	}
	err := s.store.close()
	s.store = nil
	return err
}

func unknownNamespace(ns string) error {
	return contract.NewError(contract.CodeNotFound, "sync: unknown namespace "+ns).WithDetails(map[string]any{"namespace": ns})
}

// OnHead is the sync.head hint: pull now. Never blocks.
func (s *Syncer) OnHead(ns string, seq int64) {
	e := s.engine(ns)
	if e == nil {
		return
	}
	if e.newWelcome() {
		e.signal()
	}
	if e.noteHead(seq) {
		e.pullWaits()
	}
}

// Flush commits every pending local change of ns now and returns this device's last committed
// seq, or the applied seq when it never committed (handoff.md §2.1 R4–R5). Changes at or under
// the first paths (namespace-relative, the cut turn's paths) go out in the first commits (CR-7).
func (s *Syncer) Flush(ctx context.Context, ns string, first ...string) (int64, error) {
	return s.flushWith(ctx, ns, func(e *engine, ctx context.Context) (int64, error) { return e.flush(ctx, first) })
}

func (s *Syncer) flushWith(ctx context.Context, ns string, flush func(e *engine, ctx context.Context) (int64, error)) (int64, error) {
	e := s.engine(ns)
	if e == nil {
		return 0, unknownNamespace(ns)
	}
	seq := make(chan int64, 1)
	err := e.callFirst(ctx, func(ctx context.Context) error {
		n, err := flush(e, ctx)
		seq <- n
		return err
	})
	return received(seq), err
}

// FlushRest commits what changed since the last Flush, with a look at the paths that the watcher named and not
// at the whole folder (contract.Syncer, handoff.md §2.1 R4). The conflict copies of that Flush stay named.
func (s *Syncer) FlushRest(ctx context.Context, ns string) (int64, error) {
	return s.flushWith(ctx, ns, (*engine).flushRest)
}

// received is the value a call's function sent, or 0 when the call returned before it: the
// caller's ctx ended while the function ran on (a variable shared with it would be a data race).
func received(ch chan int64) int64 {
	select {
	case v := <-ch:
		return v
	default:
		return 0
	}
}

// WaitApplied returns once the local tree reflects at least seq.
func (s *Syncer) WaitApplied(ctx context.Context, ns string, seq int64) error {
	e := s.engine(ns)
	if e == nil {
		return unknownNamespace(ns)
	}
	return e.waitApplied(ctx, seq)
}

// AppliedSeq is the seq the local tree reflects.
func (s *Syncer) AppliedSeq(ns string) int64 {
	if e := s.engine(ns); e != nil {
		return e.appliedSeq()
	}
	return 0
}

// AppliedIn is AppliedSeq as if ns had only the files at, below and above folder, so that a file which waits in another project
// holds nothing up; holds is the first of them that waits, "" with none (contract.SyncerIn).
func (s *Syncer) AppliedIn(ns, folder string) (seq int64, holds string) {
	if e := s.engine(ns); e != nil {
		return e.appliedIn(folder)
	}
	return 0, ""
}

// ComesNow is contract.SyncerComing.
func (s *Syncer) ComesNow(ns string) (largest *contract.LargeComing) {
	e := s.engine(ns)
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for p, n := range e.largeIn {
		if largest == nil || n > largest.Bytes || n == largest.Bytes && p < largest.Path {
			largest = &contract.LargeComing{Path: p, Bytes: n}
		}
	}
	return largest
}

// staleRules are the unsafe_path rules of a version that this disk could have and does not. Not among them: a name or a link that
// this system cannot hold at all, which would be there for good (disk_refused, name_collision, symlink_unsupported, windows_*),
// and what the system keeps somewhere else (not_syncable).
var staleRules = []string{ruleNewerElsewhere, "no_permission", "blob_missing", "write_failed", "in_use", "git_locked", "kept_local"}

// neverHere reports whether rule is one of those: this disk cannot hold what it names, so nothing waits for it.
func neverHere(rule string) bool {
	return rule == ruleComputersOnly || rule == "disk_refused" || rule == "name_collision" || rule == "symlink_unsupported" || strings.HasPrefix(rule, "windows_")
}

// RefusedIn is contract.SyncerRefused. An agent's settings that hold a secret stay as they are here by a rule of their own
// (state.md §10.3), and no command needs them.
func (s *Syncer) RefusedIn(ns, folder string) (path, rule string) {
	e := s.engine(ns)
	if e == nil {
		return "", ""
	}
	for p, c := range e.skippedChanges() {
		if slices.Contains(staleRules, c.Rule) && !c.Database && !settingsFile(p) && !e.resultAt(p) && (isUnder(p, folder) || isUnder(folder, p)) && (path == "" || p < path) {
			path, rule = p, c.Rule
		}
	}
	if path != "" || !e.signs() {
		return path, rule
	}
	notes, err := e.stamps.allNotes()
	if err != nil {
		return folder, contract.RuleNotUsed // nobody can say which ones
	}
	fs, err := openRoot(e.root, false)
	if err != nil {
		return folder, contract.RuleNotUsed
	}
	defer fs.Close()
	for p, n := range notes {
		if !slices.Contains(waitsForTrue, n.Reason) || !isUnder(p, folder) && !isUnder(folder, p) {
			continue
		}
		if st, err := fs.lstat(p); !n.Named && (err != nil || st.Kind == kindNone) {
			if n.Delete {
				continue // nothing is here, and nothing went
			}
			p = folder // the hub made the name up, and an agent reads this (state.md §18.13)
		}
		if path == "" || p < path {
			path, rule = p, contract.RuleNotUsed
		}
	}
	return path, rule
}

// waitsForTrue are the reasons of a change that was not used (state.md §18.13) for which another machine can have a newer file
// than this one. Not among them: an older state of the hub, and what a machine wrote that is not on the list or may not write it.
var waitsForTrue = []reason{reasonFormat, reasonList, reasonUnsigned, reasonContent, reasonSignature}

// InUseIn is contract.SyncerInUse.
func (s *Syncer) InUseIn(ns, folder string) []string {
	e := s.engine(ns)
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for db := range e.theirDBs {
		if isUnder(db, folder) {
			out = append(out, db)
		}
	}
	slices.Sort(out)
	return out
}

// Status is the per-namespace state for device.status and the control socket.
func (s *Syncer) Status() []contract.NamespaceSyncStatus {
	out := []contract.NamespaceSyncStatus{}
	for _, e := range s.sortedEngines() {
		out = append(out, e.shownStatus(e.status()))
	}
	return out
}

// OnGuardResolved restores the held deletes locally unless the decision is confirmed.
func (s *Syncer) OnGuardResolved(msg contract.GuardResolvedMsg) {
	if e := s.engine(msg.Namespace); e != nil {
		e.post(func(ctx context.Context) { e.guardResolved(ctx, msg) })
	}
}

// OnLockChanged refreshes the lock view and retries changes the lock blocked.
func (s *Syncer) OnLockChanged(msg contract.LockChangedMsg) {
	if e := s.engine(msg.Namespace); e != nil {
		e.post(func(ctx context.Context) { e.lockChanged(ctx, msg) })
	}
}

// Pause stops uploads and applies of ns until that time (zero: no end), also those of a background round that runs; local
// changes are found and counted, and stay queued. Never blocks.
func (s *Syncer) Pause(ns, reason string, until time.Time) {
	if e := s.engine(ns); e != nil {
		e.setPaused(reason, until)
		e.cutRound()
	}
}

// SettingsChanged has every space try again what the router refused: a limit may be higher now. Never blocks.
func (s *Syncer) SettingsChanged() {
	for _, e := range s.engineList() {
		e.post(func(context.Context) { e.retryRefused(true) }) // and lookAtBudget, for want of room
	}
}

// Resume undoes Pause. Never blocks.
func (s *Syncer) Resume(ns string) {
	if e := s.engine(ns); e != nil {
		e.setPaused("", time.Time{})
	}
}

// Paused is why ns is paused now, "" when it is not. Never blocks.
func (s *Syncer) Paused(ns string) string {
	if e := s.engine(ns); e != nil {
		return e.pausedReason()
	}
	return ""
}

// Rescan runs a full scan of ns now; it also lifts paused_root_missing once the root is back.
func (s *Syncer) Rescan(ctx context.Context, ns string) error {
	e := s.engine(ns)
	if e == nil {
		return unknownNamespace(ns)
	}
	return e.callFirst(ctx, func(ctx context.Context) error { return e.rescan(ctx) })
}

// Apply pulls ns to the router head now and returns the applied seq.
func (s *Syncer) Apply(ctx context.Context, ns string) (int64, error) {
	e := s.engine(ns)
	if e == nil {
		return 0, unknownNamespace(ns)
	}
	seq := make(chan int64, 1)
	err := e.callFirst(ctx, func(ctx context.Context) error {
		n, err := e.applyNow(ctx)
		seq <- n
		return err
	})
	return received(seq), err
}

// OnLeaseLost holds what is in the session's folder until SettleLoss (state.md §8.2, loss); a zero
// Until says that the agent may still write.
func (s *Syncer) OnLeaseLost(l contract.LostLease) {
	e := s.engine(l.SpaceID)
	if e == nil {
		return
	}
	r := loss{Root: lostRoot(l.Cwd), Session: l.SessionID, Epoch: l.Epoch, LastAck: l.LastAck.UnixNano()}
	if !l.Until.IsZero() {
		r.Until = l.Until.UnixNano()
	}
	e.mu.Lock()
	kept, settled := e.settledLosses[r.key()]
	if kept {
		e.mu.Unlock()
		return // the agent is gone now; the folder is an ordinary one already
	}
	e.lostReports = append(e.lostReports, r)
	if !settled && !slices.ContainsFunc(e.openLosses, func(o contract.LostLease) bool { return keyOf(o) == r.key() }) {
		e.openLosses = append(e.openLosses, l)
	}
	if e.lossCut != nil {
		e.lossCut(errGiveWay)
	}
	e.mu.Unlock()
	e.postFirst(func(context.Context) { e.takeLosses() })
}

func keyOf(l contract.LostLease) lossKey { return lossKey{l.SessionID, l.Epoch} }

// OpenLosses are the lost leases that wait to hear who had their session since, of every space.
func (s *Syncer) OpenLosses() []contract.LostLease {
	var out []contract.LostLease
	for _, e := range s.sortedEngines() {
		e.mu.Lock()
		out = append(out, e.openLosses...)
		e.mu.Unlock()
	}
	return out
}

// SettleLoss ends that wait (state.md §8.2). A lease that does not wait changes nothing.
func (s *Syncer) SettleLoss(sessionID string, epoch int64, kept bool) {
	k := lossKey{sessionID, epoch}
	for _, e := range s.sortedEngines() {
		e.mu.Lock()
		n := len(e.openLosses)
		e.openLosses = slices.DeleteFunc(e.openLosses, func(o contract.LostLease) bool { return keyOf(o) == k })
		open := len(e.openLosses) < n
		if open {
			e.settledLosses[k] = kept
		}
		e.mu.Unlock()
		if open {
			e.postFirst(func(context.Context) { e.settle(k, kept) })
		}
	}
}
