package sync

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	gosync "sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// opTimeout bounds one background router operation; the Storage client retries inside it, and an
// operation that runs out is retried by the engine with a new idempotency key (CR-39 covers the
// unknown outcome).
const opTimeout = 2 * time.Minute

// rootPollInterval is how often a missing space root is looked for again.
const rootPollInterval = 5 * time.Second

// task is work run on the engine goroutine.
type task struct{ fn func(ctx context.Context) }

// engine syncs one space. One goroutine owns the local tree, the records and the meta; the other
// methods only post work to it or read the status fields guarded by mu.
type engine struct {
	s    *Syncer
	ns   string
	root string
	log  *slog.Logger

	// Owned by the run goroutine.
	fs        *localFS
	watch     watcher
	foldFS    bool
	recs      map[string]*record
	meta      spaceMeta
	dirtyRecs map[string]bool
	metaDirty bool
	rules     *rules
	upRules   *ruleView
	downRules *ruleView
	blocked   map[string]blockedLock
	owners    map[string]*ownerLock
	refused   map[string]refusal
	deferred  map[string]applyItem
	gitWait   map[string]time.Time
	refetch   map[string]bool // path → force (overwrite local .git file)
	urgent    map[string]bool // space paths to scan without debounce
	// urgentLater are scanned on the next retry tick (changes waiting for index.lock, …).
	urgentLater map[string]bool
	feedPos     int64
	pullForced  bool
	fullDue     bool
	// welcomeScan: a scan found changes before the router's welcome, which commits need
	// (errNoWelcome). The welcome wakes no engine and the scan took its triggers, so the first
	// round once it came scans everything again.
	welcomeScan bool
	forceGuard  bool
	rootIssue   string // "", "missing" or "empty"
	rescanAt    time.Time
	retryAt     time.Time
	deferAt     time.Time
	backoff     time.Duration
	pending     []change
	// movePuts are the content ids the upload round being committed puts: its deletes of the same
	// content are moves and stay out of the guard window (CR-35); nil outside upload.
	movePuts map[string]bool
	// first are the paths a running Flush commits first (CR-7); nil otherwise.
	first []string
	// noSpace are the waiting remote versions whose last write failed on a full disk.
	noSpace map[string]bool
	// lostPending counts, per session folder, the lease losses OnLeaseLost queued whose conflict
	// copies are not made yet (guarded by mu).
	lostPending map[string]int

	downloaded atomic.Int64

	mu         gosync.Mutex
	queue      []task
	wakeCh     chan struct{}
	done       chan struct{}
	dirty      map[string]bool // local relative paths from the watcher
	dirtyAll   bool
	debounceAt time.Time
	dirtySince time.Time
	applied    int64
	head       int64
	paused     string
	appliedCh  chan struct{}
	st         statusData
}

func newEngine(s *Syncer, ns, root string) *engine {
	e := &engine{s: s, ns: ns, root: root, log: s.log.With("namespace", ns),
		recs: map[string]*record{}, dirtyRecs: map[string]bool{}, blocked: map[string]blockedLock{},
		owners: map[string]*ownerLock{}, refused: map[string]refusal{}, deferred: map[string]applyItem{},
		gitWait: map[string]time.Time{}, refetch: map[string]bool{}, urgent: map[string]bool{}, urgentLater: map[string]bool{},
		noSpace: map[string]bool{},
		wakeCh:  make(chan struct{}, 1), done: make(chan struct{}), dirty: map[string]bool{},
		appliedCh: make(chan struct{}), lostPending: map[string]int{}}
	e.st.warnings = map[string]contract.Warning{}
	e.upRules = &ruleView{e: e, own: true}
	e.downRules = &ruleView{e: e}
	return e
}

func (e *engine) clock() contract.Clock { return e.s.deps.Clock }

func (e *engine) laptop() bool { return e.s.deps.Role == contract.DeviceLaptop }

// signal wakes the run loop without blocking.
func (e *engine) signal() {
	select {
	case e.wakeCh <- struct{}{}:
	default:
	}
}

// post queues fn on the engine goroutine. Never blocks.
func (e *engine) post(fn func(ctx context.Context)) {
	e.mu.Lock()
	e.queue = append(e.queue, task{fn: fn})
	e.mu.Unlock()
	e.signal()
}

// call runs fn on the engine goroutine and waits for it; fn's context ends with ctx or Stop.
func (e *engine) call(ctx context.Context, fn func(ctx context.Context) error) error {
	res := make(chan error, 1)
	e.post(func(run context.Context) {
		if err := ctx.Err(); err != nil {
			res <- err
			return
		}
		cctx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(run, cancel)
		err := fn(cctx)
		stop()
		cancel()
		// The caller sees the state its call produced (Report, Reviews, Status).
		e.persist()
		e.publish()
		res <- err
	})
	select {
	case err := <-res:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-e.done:
		select {
		case err := <-res:
			return err
		default:
			return contract.NewError(contract.CodeUnavailable, "sync: stopped")
		}
	}
}

func (e *engine) takeQueue() []task {
	e.mu.Lock()
	defer e.mu.Unlock()
	q := e.queue
	e.queue = nil
	return q
}

// run is the engine goroutine.
func (e *engine) run(ctx context.Context, ready chan<- struct{}) {
	defer close(e.done)
	e.init()
	close(ready)
	timer := e.clock().NewTimer(time.Hour)
	defer timer.Stop()
	for {
		for _, t := range e.takeQueue() {
			if ctx.Err() != nil {
				break
			}
			t.fn(ctx)
		}
		if ctx.Err() != nil {
			e.shutdown()
			return
		}
		e.work(ctx)
		e.persist()
		e.publish()
		wait := e.nextWake().Sub(e.clock().Now())
		timer.Reset(max(wait, time.Millisecond))
		select {
		case <-ctx.Done():
		case <-e.wakeCh:
		case <-timer.C():
		}
	}
}

func (e *engine) init() {
	recs, meta, err := e.s.store.load(e.ns)
	if err != nil {
		e.log.Error("sync database unreadable; re-materializing", "err", err)
		recs, meta = map[string]*record{}, spaceMeta{}
		e.metaDirty = true
	}
	e.recs, e.meta = recs, meta
	e.feedPos = meta.Applied
	head := max(meta.Head, meta.Applied)
	// The welcome's heads stand for the commits that landed while this device was away (state.md
	// §6). A machine starts its Syncer after its first welcome, when no engine could note them.
	if w, ok := e.s.deps.Router.Welcome(); ok {
		head = max(head, w.Heads[e.ns])
	}
	e.mu.Lock()
	e.applied, e.head = meta.Applied, head
	e.mu.Unlock()
	e.fullDue = true
	e.rescanAt = e.clock().Now().Add(e.s.opts.FullRescanInterval)
	e.refreshRules()
	if err := e.ensureRoot(); err != nil && !errors.Is(err, errRootMissing) {
		e.log.Warn("space root", "err", err)
	}
	e.publish()
}

func (e *engine) shutdown() {
	e.releaseOwnerLocks()
	if e.watch != nil {
		e.watch.Close()
		e.watch = nil
	}
	e.persist()
	if e.fs != nil {
		e.fs.Close()
		e.fs = nil
	}
	e.publish()
}

// work runs whatever background work is due.
func (e *engine) work(ctx context.Context) {
	if e.pausedReason() != "" || e.clock().Now().Before(e.retryAt) {
		return
	}
	e.noteResult(e.step(ctx, stepBackground))
}

type stepKind int

const (
	stepBackground stepKind = iota
	stepFlush
	stepRescan
)

// step is one round: root check, initial materialization, pull, scan and upload.
func (e *engine) step(ctx context.Context, kind stepKind) error {
	if err := e.ensureRoot(); err != nil {
		return err
	}
	if !e.meta.Materialized {
		if err := e.materialize(ctx); err != nil {
			return err
		}
	}
	if err := e.retryDeferred(ctx); err != nil {
		return err
	}
	if len(e.refetch) > 0 {
		if err := e.fetchPaths(ctx); err != nil {
			return err
		}
	}
	if e.pullDue() || kind != stepBackground {
		if err := e.pull(ctx); err != nil {
			return err
		}
	}
	if e.welcomeScan {
		if !e.s.id.known() {
			return errNoWelcome // no scan before it: the same new files would be hashed on every retry
		}
		e.welcomeScan, e.fullDue = false, true
	}
	now := e.clock().Now()
	full := kind != stepBackground || e.fullDue || !now.Before(e.rescanAt)
	if full {
		e.takeDirty(true)
		e.fullDue = false
		e.rescanAt = now.Add(e.s.opts.FullRescanInterval)
		return e.scanAndUpload(ctx, true, nil, kind)
	}
	if dirty := e.takeDirty(false); len(dirty) > 0 || len(e.urgent) > 0 {
		if err := e.scanAndUpload(ctx, false, dirty, kind); err != nil {
			return err
		}
	}
	return e.maintainLocks(ctx)
}

// takeDirty returns the watcher's paths once the debounce passed (all: regardless). A lost-events
// notice turns the next round into a full scan.
func (e *engine) takeDirty(all bool) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !all && (len(e.dirty) == 0 && !e.dirtyAll || e.clock().Now().Before(e.debounceAt)) {
		return nil
	}
	if e.dirtyAll && !all {
		e.fullDue = true
	}
	out := make([]string, 0, len(e.dirty))
	for p := range e.dirty {
		out = append(out, p)
	}
	clear(e.dirty)
	e.dirtyAll = false
	e.debounceAt, e.dirtySince = time.Time{}, time.Time{}
	sort.Strings(out)
	return out
}

// notify is the watcher callback (watcher goroutine): remember the paths and push the debounce.
func (e *engine) notify(rel []string, all bool) {
	now := e.clock().Now()
	e.mu.Lock()
	for _, p := range rel {
		e.dirty[p] = true
	}
	if all {
		e.dirtyAll = true
	}
	if e.dirtySince.IsZero() {
		e.dirtySince = now
	}
	// Trailing debounce, but never later than ten debounce periods after the first event.
	e.debounceAt = minTime(now.Add(e.s.opts.FileSyncDebounce), e.dirtySince.Add(10*e.s.opts.FileSyncDebounce))
	e.mu.Unlock()
	e.signal()
}

// markDirty queues space paths for a scan without debounce.
func (e *engine) markDirty(paths ...string) {
	for _, p := range paths {
		e.urgent[p] = true
	}
	e.signal()
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// nextWake is when the loop has timed work next.
func (e *engine) nextWake() time.Time {
	now := e.clock().Now()
	next := now.Add(time.Hour)
	consider := func(t time.Time) {
		if !t.IsZero() && t.Before(next) {
			next = t
		}
	}
	consider(e.rescanAt)
	if !e.retryAt.IsZero() && e.retryAt.After(now) {
		consider(e.retryAt)
	}
	e.mu.Lock()
	if len(e.dirty) > 0 || e.dirtyAll {
		consider(e.debounceAt)
	}
	e.mu.Unlock()
	if len(e.deferred) > 0 || len(e.urgentLater) > 0 {
		consider(e.deferAt)
	}
	if (len(e.urgent) > 0 || len(e.refetch) > 0) && !now.Before(e.retryAt) && e.pausedReason() == "" && e.rootIssue == "" {
		consider(now)
	}
	if e.rootIssue == "missing" {
		consider(now.Add(rootPollInterval))
	}
	for _, b := range e.blocked {
		consider(time.UnixMilli(b.expiresAt).Add(-e.routerOffset()))
	}
	for _, o := range e.owners {
		consider(o.refreshAt)
	}
	return next
}

func (e *engine) routerOffset() time.Duration { return e.s.id.now().Sub(e.clock().Now()) }

// noteResult records the outcome of a background round: errors back off, success clears them.
func (e *engine) noteResult(err error) {
	switch {
	case err == nil:
		e.backoff = 0
		e.retryAt = time.Time{}
		e.setLastError(nil)
	case errors.Is(err, errRootMissing):
		e.retryAt = e.clock().Now().Add(rootPollInterval)
	case errors.Is(err, context.Canceled), errors.Is(err, errLeaseLostPending):
	default:
		if e.backoff == 0 {
			e.backoff = contract.ReconnectBaseMs * time.Millisecond
		} else {
			e.backoff = min(e.backoff*contract.ReconnectFactor, contract.ReconnectMaxMs*time.Millisecond)
		}
		var ce *contract.Error
		if errors.As(err, &ce) && ce.RetryAfterMs > 0 {
			e.backoff = max(e.backoff, time.Duration(ce.RetryAfterMs)*time.Millisecond)
		}
		e.retryAt = e.clock().Now().Add(e.backoff)
		e.setLastError(err)
		e.log.Warn("sync round failed", "err", err, "retryIn", e.backoff)
	}
}

// setRec stores a record change for the next persist.
func (e *engine) setRec(p string, r *record) {
	e.recs[p] = r
	e.dirtyRecs[p] = true
}

func (e *engine) delRec(p string) {
	if _, ok := e.recs[p]; ok {
		delete(e.recs, p)
		e.dirtyRecs[p] = true
	}
}

// delTree drops the records of p and everything below it.
func (e *engine) delTree(p string) {
	for q := range e.recs {
		if isUnder(q, p) {
			e.delRec(q)
		}
	}
}

// persist writes changed records and the meta in one transaction.
func (e *engine) persist() {
	e.mu.Lock()
	applied, head := e.applied, e.head
	e.mu.Unlock()
	if e.meta.Applied != applied || e.meta.Head != head {
		e.meta.Applied, e.meta.Head = applied, head
		e.metaDirty = true
	}
	if len(e.dirtyRecs) == 0 && !e.metaDirty {
		return
	}
	out := make(map[string]*record, len(e.dirtyRecs))
	for p := range e.dirtyRecs {
		out[p] = e.recs[p]
	}
	if err := e.s.store.save(e.ns, out, &e.meta); err != nil {
		e.log.Error("saving sync state", "err", err)
		return
	}
	clear(e.dirtyRecs)
	e.metaDirty = false
}

// appliedSeq is the seq the local tree reflects.
func (e *engine) appliedSeq() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.applied
}

func (e *engine) headSeq() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.head
}

func (e *engine) setApplied(seq int64) {
	e.mu.Lock()
	if seq > e.applied {
		e.applied = seq
		close(e.appliedCh)
		e.appliedCh = make(chan struct{})
	}
	if seq > e.head {
		e.head = seq
	}
	e.mu.Unlock()
}

// noteHead is the sync.head hint.
func (e *engine) noteHead(seq int64) {
	e.mu.Lock()
	more := seq > e.head
	if more {
		e.head = seq
	}
	e.mu.Unlock()
	if more {
		e.signal()
	}
}

func (e *engine) waitApplied(ctx context.Context, seq int64) error {
	e.noteHead(seq)
	for {
		e.mu.Lock()
		applied, ch, full := e.applied, e.appliedCh, e.st.noSpace
		e.mu.Unlock()
		if applied >= seq {
			return nil
		}
		if full {
			return e.noSpaceError()
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		case <-e.done:
			return contract.NewError(contract.CodeUnavailable, "sync: stopped")
		}
	}
}

func (e *engine) pausedReason() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.paused
}

func (e *engine) setPaused(reason string) {
	e.mu.Lock()
	e.paused = reason
	e.mu.Unlock()
	e.signal()
}

// checkActive fails explicit calls while the space is paused.
func (e *engine) checkActive() error {
	if r := e.pausedReason(); r != "" {
		if r == string(contract.PausedSpaceTooLarge) {
			return contract.NewError(contract.CodeInsufficientStorage, "sync: "+e.ns+" is too large for this machine").
				WithDetails(map[string]any{"namespace": e.ns, "pausedReason": r, "limitName": "machineSpaceMaxPercent", "spaceId": e.ns})
		}
		return contract.NewError(contract.CodeInvalidState, "sync: "+e.ns+" is paused ("+r+")").
			WithDetails(map[string]any{"namespace": e.ns, "pausedReason": r})
	}
	return nil
}

// flush scans everything now, pulls, commits every pending change (those at or under a first path
// in the first commits) and returns the last commit seq (else the applied seq).
func (e *engine) flush(ctx context.Context, first []string) (int64, error) {
	if err := e.checkActive(); err != nil {
		return 0, err
	}
	e.mu.Lock()
	e.st.flushCopies = nil
	e.mu.Unlock()
	e.first = cleanFirstPaths(first)
	defer func() { e.first = nil }()
	err := e.step(ctx, stepFlush)
	for i := 0; err == nil && i < 3 && (len(e.urgent) > 0 || len(e.refetch) > 0); i++ {
		err = e.followUp(ctx, stepFlush)
	}
	e.noteResult(err)
	if err != nil {
		return 0, err
	}
	if e.meta.LastCommit > 0 {
		return e.meta.LastCommit, nil
	}
	return e.appliedSeq(), nil
}

// applyNow pulls to the router head now.
func (e *engine) applyNow(ctx context.Context) (int64, error) {
	if err := e.checkActive(); err != nil {
		return 0, err
	}
	if err := e.ensureRoot(); err != nil {
		return 0, err
	}
	if !e.meta.Materialized {
		if err := e.materialize(ctx); err != nil {
			e.noteResult(err)
			return 0, err
		}
	}
	if err := e.retryDeferred(ctx); err != nil {
		return 0, err
	}
	e.pullForced = true
	if err := e.pull(ctx); err != nil {
		e.noteResult(err)
		return e.appliedSeq(), err
	}
	if len(e.noSpace) > 0 {
		return e.appliedSeq(), e.noSpaceError() // a version waits for disk space: no progress until freed
	}
	return e.appliedSeq(), nil
}

// rescan runs a full scan now; an explicit rescan also lifts a "suddenly empty" pause, whose
// deletes then go out with clientGuard (state.md §9).
func (e *engine) rescan(ctx context.Context) error {
	if err := e.checkActive(); err != nil {
		return err
	}
	if e.rootIssue == "empty" {
		e.rootIssue = ""
		e.forceGuard = true
	}
	err := e.step(ctx, stepRescan)
	for i := 0; err == nil && i < 3 && (len(e.urgent) > 0 || len(e.refetch) > 0); i++ {
		err = e.followUp(ctx, stepRescan)
	}
	e.noteResult(err)
	return err
}

// followUp materializes queued remote versions and commits the conflict copies just made.
func (e *engine) followUp(ctx context.Context, kind stepKind) error {
	if len(e.refetch) > 0 {
		if err := e.fetchPaths(ctx); err != nil {
			return err
		}
	}
	if len(e.urgent) > 0 {
		return e.scanAndUpload(ctx, false, nil, kind)
	}
	return nil
}
