package sync

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	gosync "sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
)

// opTimeout bounds one background router operation; the Storage client retries inside it. A round
// that failed with a retryable error, ran out of time or lost its caller scans again what it took
// after the backoff (scanRound); a commit it sends again unchanged keeps its idempotency key, and
// CR-39 covers one that changed. The puts of an upload are not one operation: see uploadBlobs.
// (A variable so tests can shorten it.)
var opTimeout = 2 * time.Minute

// rootPollInterval is how often a missing space root is looked for again.
const rootPollInterval = 5 * time.Second

// task is work run on the engine goroutine. A first task (a call the runtime or the owner waits
// on, a reconnect, a lease loss) ends a running retry round and goes before the next one
// (retryRound).
type task struct {
	fn    func(ctx context.Context)
	first bool
}

// engine syncs one space. One goroutine owns the local tree, the records and the meta; the other
// methods only post work to it or read the status fields guarded by mu.
type engine struct {
	s    *Syncer
	ns   string
	root string
	log  *slog.Logger
	// outside is what of the folder is not for this disk (outside.go).
	outside outside
	keeping

	// Owned by the run goroutine.
	fs        *localFS
	watch     watcher
	foldFS    bool
	foldWide  bool // the disk that folds names is not APFS: the path rules use the wide key (D-114)
	recs      map[string]*record
	meta      spaceMeta
	dirtyRecs map[string]bool
	metaDirty bool
	rules     *rules
	upRules   *ruleView
	results
	downRules *ruleView
	ruleLooks map[string]ruleLook // rule file → what the uploads read in it last (steady)
	// unreadRules are the folders that wait for one of their rule files, which a Windows PC cannot read now (childFrame).
	unreadRules map[string]string
	blocked     map[string]blockedLock
	owners      map[string]*ownerLock
	refused     map[string]refusal
	onlyAdds    map[string]lookedAt // held rules files whose local copy takes nothing back (takeBack)
	deferred    map[string]applyItem
	inHand      []applyItem                // what applyItems is at: a save in the middle keeps those that wait nowhere else (persist)
	coming      map[string]*contract.Entry // what the first copy that runs brings (restore.go)
	noOwn       map[string]int64           // protected path → the machine's version for which no computer's was found (firstOwn)
	gitWait     map[string]time.Time
	got         map[string]bool // what reached the disk in the apply that runs
	refetch     map[string]bool // path → force (overwrite local .git file)
	urgent      map[string]bool // space paths to scan without debounce
	// links: this user may make symlinks here (linksHere). nil: not tried yet.
	links *bool
	// gitGoes are the deletes inside .git of the changes that are being applied, and gitStays what repoStays found for a
	// .git folder in the phase that runs.
	gitGoes, gitStays map[string]bool
	gitUnseen         map[string]bool // those of gitGoes whose writer may not have seen what is here; true: nobody can tell (hidden)
	gitKept           map[string]bool // the objects that are in kept/files by now (keepObjects)
	// linkless are the submodules and worktrees that stay, or come back, for what somebody did in them (noteLinks).
	linkless map[string]bool
	// listed is what the folders of this disk hold, by path, while one phase is applied or one list of changes is looked at (otherName); nil: nothing is kept.
	listed map[string]folderNames
	// becomes are the files of the phase that runs which get the place of one that goes, by their key on this disk (applyPhase).
	becomes map[string]applyItem
	// gitLed is what stays in the phase that runs of the objects that another device deleted, by repository, and gitLooks what the last
	// look said where the disk did not let some of them go (objectsLedTo).
	gitLed, gitLooks map[string]ledTo
	// By repository: gitMissing are the files of objects that git here deleted (pruned), gitAwaits is a file on its way without which nobody
	// knows what leads to them, and gitNews counts the refs, logs and indexes that came from the router (lastLook). gitNewer are the versions
	// of those files, by path (unsettled).
	gitMissing map[string]*missing
	gitAwaits  map[string]string
	gitNews    map[string]int
	gitNewer   map[string]newerGit
	gitEnds    map[string][]string // what the file shallow said before the one of another device takes its place (mendShallow)
	// gitOwn are git's three keys of the stored configs that have no record with them yet: of one whose folder moved
	// (comesAlong), and of one that this device meets (learnGitOwn). The next record takes them (setRec).
	gitOwn map[string]*gitOwn
	// takesIn: a .lunafoldignore on a PC brings something back, so the watcher tells of ignored folders too (skipWatch).
	takesIn atomic.Bool
	// watchTries counts the watches that ended by themselves (watchAgain), and watchAt is when the next one may start.
	watchTries int
	watchAt    time.Time
	quietAt    time.Time // the next quiet look (quietDue)
	quiet      bool      // it is one that runs: it asks the router for nothing again
	quietTold  bool      // the log says why there are any (beforeQuiet)
	applying   bool      // applyPhase runs (persist)
	// urgentLater are scanned on the next retry tick (changes waiting for index.lock, …).
	urgentLater map[string]bool
	// inUse are the changed files that another program keeps from being read (D-424, holdBack), and heldUp the
	// paths whose changes wait until one of them can be read (true: a new version, which a handoff names).
	inUse   map[string]heldFile
	heldUp  map[string]bool
	shut    map[string]bool // the folders that this user may not look into (leaveShut)
	oneName map[string]bool // the entries that normalizeNames may not rename, as the disk spells them
	// tooLarge are the files in a .git that are over maxFileBytes (tooLargeAt).
	tooLarge map[string]bool
	// former are the records dropped or replaced lately (keepFormer), and dirtyFormer those to store or to delete;
	// scans counts the full scans begun, seen the records made for another inode than the one before (record.since).
	former      map[string]formerRecord
	dirtyFormer map[string]bool
	scans, seen int
	// agreed are the moves that the last looks agreed on (scan), ruled those of the last look, and onWay what the rule files
	// of the folders in them said (takeRules).
	agreed     map[string]origin
	ruled      map[string]origin
	onWay      map[origin]map[string]ruleLook
	feedPos    int64
	checkedAt  atomic.Int64 // welcomeAt of the connection on which the last feed record that was used was looked at again (lastRecord)
	pullForced bool
	anews      int // how often a look at the whole index was asked for (lookAnew)
	fullDue    bool
	// welcomeScan: a scan found changes before the router's welcome, which commits need
	// (errNoWelcome). The welcome wakes no engine and the scan took its triggers, so the first
	// round once it came scans everything again.
	welcomeScan bool
	forceGuard  bool
	rootIssue   string // "", "missing" or "empty"
	noRight     string // the root is there and may not be read: contract.NoRightSystem or NoRightUser, with "missing"
	foldsSaid   bool   // keepCase has said that the hub says something else now
	rescanAt    time.Time
	retryAt     time.Time
	deferAt     time.Time
	backoff     time.Duration
	// hinted: the backoff is the router's retryAfterMs, which a reconnect does not end.
	hinted bool
	// pullsOn: the failed round got past its pull, so its backoff holds its retry, not the pulls.
	pullsOn bool
	pending []change
	// left are the files that changed while a round read or sent them, busy those that never stand still and went up
	// lately (tooBusy): both wait for a later round, busyAt at the earliest without a new event. wentUp is when a file
	// went up last, of those of the last busyFileSyncMs or of all while they are no more than a commit takes.
	left, busy map[string]bool
	busyAt     time.Time
	wentUp     map[string]time.Time
	// movePuts are the content ids the upload round being committed puts: its deletes of the same
	// content are moves and stay out of the guard window (CR-35); nil outside upload.
	movePuts map[string]bool
	// unsure is the last commit a retryable failure left with an unknown outcome (the router may
	// have applied it); a commit with the same changes reuses its idempotency key until the pull
	// moves on.
	unsure sentCommit
	// runCtx is the context of the engine goroutine: it ends with Stop.
	runCtx context.Context
	// first are the paths a running Flush commits first (CR-7); nil otherwise.
	first []string
	// confirmed are the held commits the owner confirmed whose commit the pull has not read yet,
	// and keptRefresh the folders refused with dir_not_empty since the last pull: their delete_kept
	// warnings name what is in them once a pull is through (keptAfterPull).
	confirmed   []confirmedGuard
	keptRefresh []string
	// putBackHere are the files whose delete was left out since then, as they are here again (stillIncluded): no other device put them there.
	putBackHere map[string]bool
	// noRoomFor is the size of the folder for which this machine had no room, and noRoomAt when it asked for it (checkSpace).
	noRoomFor int64
	noRoomAt  time.Time
	// noSpace are the waiting remote versions whose last write failed on a full disk.
	noSpace map[string]bool
	// packed are the packed-refs files as last read, by their .git directory (packedRefs).
	packed map[string]packedFile
	// lostReports are the lease losses OnLeaseLost reported that are not in meta.Losses yet, openLosses
	// the ones that no SettleLoss has named, and settledLosses the others of this process (true: the
	// session stayed here). lossCut ends the running round for a report (lossRound), and wentAt is when
	// the watcher found a local path gone that no round has gone through since (all guarded by mu).
	lostReports   []loss
	openLosses    []contract.LostLease
	settledLosses map[lossKey]bool
	lossCut       context.CancelCauseFunc
	wentAt        map[string]time.Time
	// nestedFold, nestedWide: a volume mounted below the root folds names (nestedWide: one that is
	// not APFS), so the path rules fold like it (checkVolumes). volumes lists them; tests replace it.
	nestedFold bool
	nestedWide bool
	volumes    func(root string) []volume
	mounts     []string // their space paths, as this step found them (away)

	putOffAt time.Time // when putOff looked last, and what it found
	putOffN  int64

	firstCopies
	dataHand
	truth
	stand stillness // standstill.go
	dbs   databases
	trees treeNotes // worktree.go
	// leftKeys are the paths of spaceMeta.LeftOut as the disk compares them (staysBack). nil: not made yet.
	leftKeys map[string]bool
	projectsHere

	downloaded atomic.Int64
	begun      gosync.Map // by the temp file of a download: what a cut request brought of a piece (begunPiece, state.md §5.5)

	mu         gosync.Mutex
	queue      []task
	wakeCh     chan struct{}
	done       chan struct{}
	dirty      map[string]bool // local relative paths from the watcher
	ruledOut   map[string]bool // the folders that the last look left out by the rules, on a Windows PC: notify notes nothing in them
	taken      []string        // those that the running round took out of dirty, and busy
	dirtyAll   bool
	debounceAt time.Time
	dirtySince time.Time
	notedAt    time.Time     // when the watcher named a path last
	marker     string        // the file whose event caughtUp waits for
	marked     chan struct{} // closed when it came
	applied    int64
	head       int64
	// feedSaid is feedPos at the last advanceApplied, and heldAt what waited then: path to seq, 0 when nobody knows it (appliedIn).
	feedSaid  int64
	heldAt    map[string]int64
	paused    string
	appliedCh chan struct{}
	st        statusData
	// unsent are the files that the router does not have, by path (Syncer.Unsent). looked: a scan has looked at
	// everything since the last Flush began.
	unsent map[string]contract.UnsentFile
	looked bool
	// saidKeys: the first look at everything named the keys in files that went up before this start (sayKeys).
	saidKeys bool
	home     map[string]contract.HomeWhy // what stays here for good, by path, a folder with "/" behind it (Syncer.AtHome)
	env      map[string]bool             // the environment files that are here, nil before the first look (noteHome)
	asides   []contract.FlushConflict    // the versions that lie beside another one, the newest last (Syncer.Conflicts)
	// Files that git tracks under a never-synced name: what the indexes say now, and what this device wrote (gitnames.go).
	inGitNow inGitNow
	gave     map[string]gaveText
	moved    []applyItem // what came just now and says where the folder of a worktree is (giveMoved)
	// theirDBs are the open databases for which another device's version waits: those of dbs.waits, for Syncer.InUseIn.
	theirDBs map[string]bool
	back     backCounts // restore.go
	// While a retry round runs (retryRound): retryCut ends it, retryWaits ends the Storage client's
	// waits between the failed attempts of an operation in it. pulled: the running round got past
	// its pull, which read the feed up to pulledTo.
	retryCut   context.CancelCauseFunc
	retryWaits context.CancelFunc
	pulled     bool
	pulledTo   int64
	halves     map[string]lastWrite // the new folders that may be copies of a kept one (halfCopies)

	signedIn // signed_in.go
}

func newEngine(s *Syncer, ns, root string) *engine {
	e := &engine{s: s, ns: ns, root: root, log: s.log.With("namespace", ns),
		recs: map[string]*record{}, dirtyRecs: map[string]bool{}, blocked: map[string]blockedLock{},
		owners: map[string]*ownerLock{}, refused: map[string]refusal{}, onlyAdds: map[string]lookedAt{}, deferred: map[string]applyItem{},
		gitWait: map[string]time.Time{}, refetch: map[string]bool{}, urgent: map[string]bool{}, urgentLater: map[string]bool{},
		gitLooks: map[string]ledTo{}, gitMissing: map[string]*missing{}, gitAwaits: map[string]string{}, gitNews: map[string]int{},
		gitEnds: map[string][]string{}, gitNewer: map[string]newerGit{}, linkless: map[string]bool{},
		noSpace: map[string]bool{}, inUse: map[string]heldFile{}, heldUp: map[string]bool{}, putBackHere: map[string]bool{}, shut: map[string]bool{}, oneName: map[string]bool{}, unreadRules: map[string]string{}, former: map[string]formerRecord{}, dirtyFormer: map[string]bool{}, packed: map[string]packedFile{},
		wakeCh: make(chan struct{}, 1), done: make(chan struct{}), dirty: map[string]bool{}, ruledOut: map[string]bool{}, wentAt: map[string]time.Time{}, settledLosses: map[lossKey]bool{},
		appliedCh: make(chan struct{}), unsent: map[string]contract.UnsentFile{}, home: map[string]contract.HomeWhy{}, volumes: mountsBelow}
	e.st.warnings, e.gitOwn = map[string]contract.Warning{}, map[string]*gitOwn{}
	e.firsts, e.told, e.there = map[waitKey]waitChange{}, map[string]bool{}, map[string]bool{}
	e.lone, e.balked, e.unwhole, e.tooLarge = map[string]bool{}, map[string]bool{}, map[string]time.Time{}, map[string]bool{}
	e.firstSums, e.halves = map[string]firstSum{}, map[string]lastWrite{}
	e.edits = pace.NewHold(contract.UploadHoldRetryMs*time.Millisecond, s.spread)
	e.owed, e.refusals, e.unreadOwed, e.lossCopies = map[string]*owedChange{}, map[string]*refusedUpload{}, map[string]bool{}, map[string][]string{}
	e.largeIn = map[string]int64{}
	e.online = s.deps.Router.State() == contract.ConnReady
	e.upRules = &ruleView{e: e, own: true}
	e.downRules = &ruleView{e: e, down: true}
	e.resultRules, e.toLand = &ruleView{e: e, own: true, noGit: true}, map[string]string{}
	e.sideCopies = map[string]bool{}
	e.unsentResults = map[string]localItem{}
	e.keeping, e.outside.private = newKeeping(contract.LocalSpace{SpaceID: ns, Path: root}), e.private
	e.left, e.busy, e.wentUp = map[string]bool{}, map[string]bool{}, map[string]time.Time{}
	e.dataHand = newDataHand()
	e.stand = stillness{still: map[string]stillName{}, barred: map[string]bool{}, later: map[string]bool{}, wrote: map[string]string{}, unread: map[string]bool{}}
	e.ruleLooks, e.onWay = map[string]ruleLook{}, map[origin]map[string]ruleLook{}
	e.signedIn = newSignedIn(s, ns, e.private)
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
func (e *engine) post(fn func(ctx context.Context)) { e.enqueue(task{fn: fn}) }

// postFirst is post for a task a retry round gives way to: it ends a running one.
func (e *engine) postFirst(fn func(ctx context.Context)) { e.enqueue(task{fn: fn, first: true}) }

func (e *engine) enqueue(t task) {
	e.mu.Lock()
	e.queue = append(e.queue, t)
	if t.first && e.retryCut != nil {
		e.retryCut(errGiveWay)
	}
	e.mu.Unlock()
	e.signal()
}

// call runs fn on the engine goroutine and waits for it; fn's context ends with ctx or Stop.
func (e *engine) call(ctx context.Context, fn func(ctx context.Context) error) error {
	return e.callAs(ctx, false, fn)
}

// callFirst is call for what the runtime and the owner wait on (Flush, Rescan, Apply, a review
// decision): a retry round gives way to it.
func (e *engine) callFirst(ctx context.Context, fn func(ctx context.Context) error) error {
	return e.callAs(ctx, true, fn)
}

func (e *engine) callAs(ctx context.Context, first bool, fn func(ctx context.Context) error) error {
	res := make(chan error, 1)
	e.enqueue(task{first: first, fn: func(run context.Context) {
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
	}})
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
	e.runCtx = ctx
	e.init()
	close(ready)
	e.mu.Lock()
	e.telling = true
	e.mu.Unlock()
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
	recs, former, meta, err := e.s.store.load(e.ns)
	if err != nil {
		e.log.Error("sync database unreadable; re-materializing", "err", err)
		recs, former, meta = map[string]*record{}, nil, spaceMeta{}
		e.metaDirty = true
	}
	e.recMu.Lock()
	e.recs, e.meta = recs, meta
	for p, r := range recs {
		e.noteResultAt(p, r)
		e.noteCopyAt(p, r)
	}
	for p := range meta.ResultCopies {
		e.sideCopies[p] = false
	}
	e.recMu.Unlock()
	if e.meta.Materialized && e.meta.First == nil {
		e.meta.First, e.metaDirty = map[string]bool{}, true // from before D-806: the router has every project with a record
	}
	for p, r := range former {
		e.former[p] = formerRecord{record: r}
	}
	maps.Copy(e.refetch, meta.Refetch)
	for p := range meta.Refetch {
		e.stand.unread[p] = true
	}
	maps.Copy(e.frees, meta.Ended)
	e.loadUsed()
	e.restoreSkipped()
	e.restoreUnseen()
	e.loadDBs()
	e.feedPos = meta.Applied
	head := max(meta.Head, meta.Applied)
	// The welcome's heads stand for the commits that landed while this device was away (state.md
	// §6). A machine starts its Syncer after its first welcome, when no engine could note them.
	if w, ok := e.s.deps.Router.Welcome(); ok {
		head = max(head, w.Heads[e.ns])
		_, says := w.Heads[e.ns]
		e.lower = says && e.signs() && w.Heads[e.ns] < meta.Applied
	}
	e.mu.Lock()
	e.applied, e.head, e.known, e.st.lastSyncAt = meta.Applied, head, max(meta.Applied, meta.Known), meta.LastSync
	e.mu.Unlock()
	e.advanceApplied()
	e.loadPause()
	e.fullDue = true
	e.rescanAt = e.clock().Now().Add(e.s.opts.FullRescanInterval)
	e.refreshRules()
	e.loadLosses()
	if err := e.ensureRoot(); err != nil && !errors.Is(err, errRootMissing) {
		e.log.Warn("space root", "err", err)
	}
	e.askStill()
	if e.fs != nil {
		e.noteGone()
	}
	e.publish()
}

// stopping reports that a Stop waits for this engine: it ends the write of each file that has begun, and begins no other.
func (e *engine) stopping() bool { return e.runCtx != nil && e.runCtx.Err() != nil }

func (e *engine) shutdown() {
	e.stopSigned()
	e.takeLosses() // one reported right before the stop
	e.takeSettled()
	e.metaDirty = true // LastSync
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

// work runs whatever background work is due: a round, or after a failed one its retry
// (retryRound) once the backoff passed. A failed upload backs off its retry, not the pulls: while
// it waits, a pull that came due (a sync.head, WaitApplied) runs at once, as when nothing failed.
func (e *engine) work(ctx context.Context) {
	e.lookForRoom()
	if e.wasPaused = e.pausedReason() != ""; e.wasPaused {
		e.lookPaused(ctx)
		return
	}
	e.goOn()
	e.lookAtBudget()
	e.lookAtDay()
	if at := e.refusedDue(); !at.IsZero() && !e.clock().Now().Before(at) {
		e.retryRefused(false)
	}
	e.retryFreed()
	switch {
	case e.clock().Now().Before(e.retryTime()):
		if e.pullsOn && e.pullDue() {
			e.lossRound(ctx, stepPull)
		}
	case e.backoff > 0:
		e.retryRound(ctx)
	default:
		e.lossRound(ctx, stepBackground)
	}
}

// lossRound is a background round that a lost lease ends (OnLeaseLost), as it ends a retry round: what
// is missing in the session's folder is looked at right away then (noteGone), not once a request on a
// dead connection gave up. The round runs again right after.
func (e *engine) lossRound(ctx context.Context, kind stepKind) {
	rctx, cut := context.WithCancelCause(ctx)
	defer cut(nil)
	e.mu.Lock()
	if len(e.lostReports) > 0 {
		e.mu.Unlock()
		return // reported after the loop took its tasks
	}
	e.lossCut = cut
	e.mu.Unlock()
	err := e.step(rctx, kind)
	e.mu.Lock()
	e.lossCut = nil
	e.mu.Unlock()
	switch {
	case err != nil && ctx.Err() == nil && errors.Is(context.Cause(rctx), errGiveWay):
	case err != nil || kind == stepBackground:
		e.noteResult(err)
	}
}

// errGiveWay is the cause that ends a retry round for a first task or a WaitApplied.
var errGiveWay = errors.New("sync: the retry gives way")

// retryRound is the background round after a failed one. It may fail again and again (a router
// away, a 5xx on one commit) while the runtime and the owner wait on the engine, so it gives way:
// a first task (Flush, Rescan, Apply, a review decision, a reconnect, a lease loss) ends it, and
// so does a WaitApplied for a head it did not pull; it runs again right after, its triggers given
// back (scanRound) and its backoff as it was. A sync.head ends the Storage client's waits between
// failed attempts in its upload, which then fails as at opTimeout, and the pull runs in the
// backoff (work). An attempt in progress (a slow upload) runs on for a sync.head.
func (e *engine) retryRound(ctx context.Context) {
	rctx, cut := context.WithCancelCause(ctx)
	defer cut(nil)
	waits, endWaits := context.WithCancel(context.Background())
	defer endWaits()
	e.mu.Lock()
	if slices.ContainsFunc(e.queue, func(t task) bool { return t.first }) {
		e.mu.Unlock()
		return // queued after the loop took its tasks: it runs first
	}
	e.retryCut, e.retryWaits, e.pulled = cut, endWaits, false
	e.mu.Unlock()
	err := e.step(withRetryWaits(rctx, waits), stepBackground)
	e.mu.Lock()
	e.retryCut, e.retryWaits = nil, nil
	e.mu.Unlock()
	if err != nil && ctx.Err() == nil && errors.Is(context.Cause(rctx), errGiveWay) {
		return
	}
	e.noteResult(err)
}

func (e *engine) setPulled(v bool) {
	e.mu.Lock()
	e.pulled = v
	e.mu.Unlock()
}

// pastPull marks the round past its pull. In a retry round, a head noted during the pull that the
// pull did not reach ends the Storage client's waits, as a sync.head after it does (pullWaits).
func (e *engine) pastPull() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pulled, e.pulledTo = true, e.feedPos
	if e.head > e.feedPos && e.retryWaits != nil {
		e.retryWaits()
	}
}

// pullWaits is the sync.head's part in a retry round past its pull: see retryRound.
func (e *engine) pullWaits() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pulled && e.retryWaits != nil {
		e.retryWaits()
	}
}

// retryTime is when the round after a failed one may run: once the backoff ended and, while the
// watcher's paths wait for their debounce, with them. A late edit the watcher reports after a wake
// keeps its debounce then, as when no round failed: time for a loss notice to come first (state.md
// §8.2).
func (e *engine) retryTime() time.Time {
	at := e.retryAt
	if e.backoff == 0 {
		return at
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if (len(e.dirty) > 0 || e.dirtyAll) && e.debounceAt.After(at) {
		at = e.debounceAt
	}
	return at
}

type stepKind int

const (
	stepBackground stepKind = iota
	stepFlush
	stepRescan
	stepPull // a pull during the backoff after a failed upload (work)
)

// step is one round: root check, initial materialization, pull, scan and upload; stepPull ends
// after the pull. A Flush or Rescan makes the full scan due first, so one that fails before its
// scan leaves it to the round after the backoff (changes the watcher did not report too).
func (e *engine) step(ctx context.Context, kind stepKind) error {
	e.inRound = true
	e.keepAgain()
	defer func() { e.inRound = false }()
	explicit := kind == stepFlush || kind == stepRescan
	if explicit {
		e.fullDue, e.landAt = true, time.Time{}
	}
	e.setPulled(false)
	e.askData()
	if err := e.ensureRoot(); err != nil {
		return err
	}
	e.askStill() // before anything is written (state.md §8.4)
	if err := e.allOrdinary(ctx); err != nil {
		return err
	}
	e.noteGone() // the root was missing when the loss came
	for i := range e.meta.Losses {
		if explicit {
			e.meta.Losses[i].look.next = time.Time{} // what a program held may be free by now
		}
	}
	if kind == stepRescan {
		e.tryWaitingNow()  // the owner's rescan tries what waits after a failed write at once (D-320)
		clear(e.ruleLooks) // and takes the rule files as they are (state.md §10.1)
	}
	if !e.meta.Materialized {
		if err := e.materialize(ctx); err != nil {
			return err
		}
		e.askStill()
	}
	if err := e.bring(ctx); err != nil {
		return err
	}
	if err := e.retryDeferred(ctx); err != nil {
		return err
	}
	if len(e.refetch) > 0 {
		if err := e.fetchPaths(ctx); err != nil {
			return err
		}
	}
	if e.pullDue() || explicit {
		if err := e.pull(ctx); err != nil {
			return err
		}
	}
	clear(e.stand.unread)
	e.pastPull()
	if err := e.landResults(ctx); err != nil {
		return err
	}
	if e.lossDue() {
		if err := e.handleLosses(ctx); err != nil {
			return err
		}
	}
	if kind == stepPull {
		return nil
	}
	if err := e.keepSigned(ctx); err != nil {
		return err
	}
	if err := e.dataRound(ctx); err != nil {
		return err
	}
	if e.welcomeScan {
		if !e.s.id.known() {
			return errNoWelcome // no scan before it: the same new files would be hashed on every retry
		}
		e.welcomeScan, e.fullDue = false, true
	}
	now := e.clock().Now()
	e.lookAtHeld(now)
	full := explicit || e.fullDue || !now.Before(e.rescanAt)
	if !full && e.quietDue(now) {
		e.quiet = true
		defer func() { e.quiet = false }()
		e.beforeQuiet()
		_, _ = e.takeDirty(true)
		return e.scanRound(ctx, true, nil, kind)
	}
	var dirty []string
	if full {
		_, _ = e.takeDirty(true)
	} else {
		dirty, full = e.takeDirty(false) // events that were lost make it a full scan, now: nothing else would wake the loop for it
	}
	if full {
		if err := e.lookAtNotes(); err != nil {
			return err
		}
		e.fullDue = false
		e.rescanAt = now.Add(e.s.opts.FullRescanInterval)
		return e.scanRound(ctx, true, nil, kind)
	}
	if len(dirty) > 0 || len(e.urgent) > 0 || len(e.busy) > 0 && !now.Before(e.busyDue()) || e.firstDue() {
		for p := range e.busy {
			dirty = append(dirty, e.localPath(p))
		}
		if err := e.scanRound(ctx, false, dirty, kind); err != nil {
			return err
		}
	}
	return e.maintainLocks(ctx)
}

// scanRound is scanAndUpload for a round that took its triggers: a full scan due, or the watcher's
// paths and the urgent paths. When it fails in a way a later round may get past (retryable: in the
// scan or in the upload; or the disk said no), it gives them back for the round after the backoff, which scans again
// what this one scanned, no more, and the paths of the changes it left uncommitted (pending): a
// round that commits in several requests (a new git repository, over commitMaxChanges) may fail
// after one went through, which made the new folders it walked known, and a scan of its own paths
// no longer goes into them (walk). Its paths come back as the watcher reports them (all of them
// for a full scan), so that round also waits for their debounce, as for a change made now: a
// lease loss notice has the same time to come first (state.md §8.2). A retry round that gave way
// gets them back as they were and runs again at once.
func (e *engine) scanRound(ctx context.Context, full bool, dirty []string, kind stepKind) error {
	defer func() {
		stuck, wrote := e.stuckNames(), e.wroteOn()
		e.mu.Lock()
		e.taken, e.st.unsent, e.st.wrote = nil, stuck, wrote
		e.mu.Unlock()
	}()
	var urgent []string
	if !full {
		for p := range e.urgent {
			urgent = append(urgent, p)
		}
	}
	start := e.clock().Now()
	err := e.scanAndUpload(ctx, full, dirty, kind)
	if err == nil {
		e.mu.Lock()
		maps.DeleteFunc(e.wentAt, func(p string, at time.Time) bool { return at.Before(start) && !e.dirty[p] })
		e.mu.Unlock()
	}
	if err == nil || !e.retryable(err) && !contract.IsRouterFull(err) && !ofDisk(err) {
		return err
	}
	e.fullDue = e.fullDue || full
	for _, p := range urgent {
		e.urgent[p] = true
	}
	back := slices.Clone(dirty)
	for _, c := range e.pending {
		back = append(back, c.name)
	}
	now := e.clock().Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case errors.Is(context.Cause(ctx), errGiveWay):
		for _, p := range back {
			e.dirty[p] = true
		}
		if len(back) > 0 && e.debounceAt.IsZero() {
			e.debounceAt = now
		}
	case full || len(back) > 0:
		e.noteDirty(back, full, now)
	}
	return err
}

// takeDirty returns the watcher's paths once the debounce passed (all: regardless), and whether it lost events: only a full
// scan makes up for that.
func (e *engine) takeDirty(all bool) (out []string, lost bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !all && (len(e.dirty) == 0 && !e.dirtyAll || e.clock().Now().Before(e.debounceAt)) {
		return nil, false
	}
	lost = e.dirtyAll
	out = make([]string, 0, len(e.dirty))
	for p := range e.dirty {
		out = append(out, p)
	}
	e.taken = slices.Clone(out)
	for p := range e.busy {
		e.taken = append(e.taken, e.localPath(p))
	}
	clear(e.dirty)
	e.dirtyAll = false
	e.debounceAt, e.dirtySince = time.Time{}, time.Time{}
	sort.Strings(out)
	return out, lost
}

// busyDue is when the files that never stand still are looked at again, for lack of a round before: they do now.
func (e *engine) busyDue() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	if at := e.notedAt.Add(e.s.opts.FileSyncDebounce); at.After(e.busyAt) {
		return at
	}
	return e.busyAt
}

// notify is the watcher callback (watcher goroutine): the engine notes the paths, and the data layer hears of them. On a Windows PC
// what is in a folder that the rules leave out is the data layer's alone: nothing of it goes up, and each look opens files.
func (e *engine) notify(rel []string, all bool) {
	if rel = e.withoutMarker(rel); len(rel) == 0 && !all {
		return
	}
	e.mu.Lock()
	mine := rel
	if len(e.ruledOut) > 0 {
		mine = slices.DeleteFunc(slices.Clone(rel), func(p string) bool {
			return skippedBelow(nfc(p), func(dir string) bool { return e.ruledOut[dir] })
		})
	}
	e.mu.Unlock()
	if len(mine) > 0 || all {
		e.notePaths(mine, all)
	}
	if d := e.s.deps.Data; d != nil {
		var paths []string // none: anything
		if !all {
			paths = make([]string, len(rel))
			for i, p := range rel {
				paths[i] = nfc(p)
			}
		}
		d.Changed(e.ns, paths)
	}
}

// notePaths remembers the watcher's paths and pushes the debounce.
func (e *engine) notePaths(rel []string, all bool) {
	now := e.clock().Now()
	gone := make([]bool, len(rel))
	for i, p := range rel {
		gone[i] = isGone(filepath.Join(e.root, filepath.FromSlash(p)))
	}
	e.mu.Lock()
	e.notedAt = now
	e.noteDirty(rel, all, now)
	for i, p := range rel {
		if _, known := e.wentAt[p]; !gone[i] {
			delete(e.wentAt, p)
		} else if !known {
			e.wentAt[p] = now
		}
	}
	e.mu.Unlock()
	e.signal()
}

// noteDirty notes the watcher's paths (all: everything) at now; the caller holds mu.
func (e *engine) noteDirty(rel []string, all bool, now time.Time) {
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
	e.mu.Lock()
	consider(e.tellAt)
	e.mu.Unlock()
	if e.pausedReason() != "" { // work waits for the end of the pause, or for Resume, which wakes the loop as posted calls do
		e.mu.Lock()
		defer e.mu.Unlock()
		if !e.pausedUntil.IsZero() {
			consider(e.pausedUntil)
			consider(now.Add(contract.ReconnectMaxMs * time.Millisecond)) // the computer may have slept over it
		}
		if e.paused == string(contract.PausedSpaceTooLarge) {
			consider(now.Add(contract.RootLookIntervalMs * time.Millisecond)) // lookForRoom
		}
		if e.rootIssue != "" {
			consider(now.Add(rootPollInterval))
		} else if e.meta.Materialized {
			consider(e.rescanAt)
			if len(e.dirty) > 0 || e.dirtyAll {
				consider(e.debounceAt)
			}
		}
		return next
	}
	if e.wasPaused {
		return now // it ended since work looked
	}
	if at := e.retryTime(); at.After(now) { // work waits for it: an earlier wake (a debounce that passed) would spin
		if next = minTime(next, at); e.denied {
			consider(now.Add(contract.ReconnectMaxMs * time.Millisecond)) // or once there is more room, or the computer slept
		}
		return next
	}
	consider(e.refusedDue())
	consider(e.rescanAt)
	consider(e.quietWake())
	consider(e.firstWake())
	consider(e.homeWake())
	consider(e.signedDue())
	e.mu.Lock()
	if len(e.dirty) > 0 || e.dirtyAll {
		consider(e.debounceAt)
	}
	if e.freed {
		consider(now)
	}
	e.mu.Unlock()
	if len(e.busy) > 0 {
		consider(e.busyDue())
	}
	if len(e.deferred) > 0 || len(e.urgentLater) > 0 {
		consider(e.deferAt)
	}
	consider(e.stand.laterAt)
	if !e.closedAt.IsZero() {
		consider(now.Add(max(gitRetry, now.Sub(e.closedAt)))) // after as long as it has waited so far
	}
	if e.rootIssue == "" {
		if len(e.toLand) > 0 {
			consider(e.landAt)
		}
		for _, h := range e.inUse {
			consider(h.next)
		}
		for _, w := range e.dbs.waits {
			if w.half && !w.asked {
				consider(w.next)
			}
		}
		if at, ok := e.lossTime(); ok {
			consider(at)
		}
		if len(e.urgent) > 0 || len(e.refetch) > 0 || len(e.toBring()) > 0 {
			consider(now)
		}
	}
	if e.rootIssue == "missing" {
		consider(now.Add(rootPollInterval))
	}
	consider(now.Add(contract.RootLookIntervalMs * time.Millisecond)) // nobody tells when its disk is taken out
	for _, b := range e.blocked {
		consider(time.UnixMilli(b.expiresAt).Add(-e.routerOffset()))
	}
	for _, o := range e.owners {
		consider(o.refreshAt)
	}
	return next
}

func (e *engine) routerOffset() time.Duration { return e.s.id.now().Sub(e.clock().Now()) }

// retryable reports whether a failed round, or a router operation in it, may succeed when done
// again unchanged: an error the catalog marks retryable (files-api.md §3.2; a network failure is
// unavailable) other than locked, which waits for its lock, or a context that ended while the
// engine runs on: an operation that ran out of time, or a Flush or Rescan whose caller gave up (the
// runtime's release and sleep budgets end with a cancel). Stop is not retried.
func (e *engine) retryable(err error) bool {
	var ce *contract.Error
	switch {
	case errors.As(err, &ce):
		return ce.Retryable && ce.Code != contract.CodeLocked
	case errors.Is(err, context.DeadlineExceeded):
		return true
	}
	return errors.Is(err, context.Canceled) && e.runCtx != nil && e.runCtx.Err() == nil
}

// ofDisk reports whether err came from this disk and not from the router, a context or a lost lease. Nobody knows then what is
// there, so a round that ended with it has looked at nothing.
func ofDisk(err error) bool {
	var ce *contract.Error
	return err != nil && !errors.As(err, &ce) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		!errors.Is(err, errLeaseLostPending)
}

// noteResult records the outcome of a round: errors back off, success clears them.
func (e *engine) noteResult(err error) {
	switch {
	case err == nil:
		e.backoff, e.hinted, e.pullsOn, e.full, e.denied = 0, false, false, false, false
		e.retryAt = time.Time{}
		// A round that was fine while remote versions wait for room on the disk leaves the status
		// at insufficient_storage: the owner sees why downloads wait (D-320).
		e.setLastError(e.waitingForSpace())
	case errors.Is(err, errRootMissing):
		e.retryAt = e.clock().Now().Add(rootPollInterval)
		e.pullsOn = false
	case errors.Is(err, context.Canceled) && !e.retryable(err), errors.Is(err, errLeaseLostPending):
		// Stop; a lease loss that was just reported wakes the loop, which records it first.
	default:
		if e.backoff == 0 {
			e.backoff = contract.ReconnectBaseMs * time.Millisecond
		} else {
			e.backoff = min(e.backoff*contract.ReconnectFactor, contract.ReconnectMaxMs*time.Millisecond)
		}
		var ce *contract.Error
		e.hinted = errors.As(err, &ce) && ce.RetryAfterMs > 0
		if e.hinted {
			e.backoff = max(e.backoff, time.Duration(ce.RetryAfterMs)*time.Millisecond)
		}
		wait := e.refusedNow(err)
		if e.denied = wait > 0; e.denied {
			e.backoff, e.hinted = wait, true
		}
		e.retryAt = e.clock().Now().Add(e.backoff)
		if e.denied && !e.full {
			e.retryAt = e.edits.Next() // a day ends by the clock on the wall: Go's own one stands still while a computer sleeps
		}
		e.mu.Lock()
		e.pullsOn = e.pulled
		e.mu.Unlock()
		if !errors.Is(err, errNoWelcome) { // the connection is on its way, and no error of the sync
			e.setLastError(err)
		}
		e.log.Warn("sync round failed", "err", err, "retryIn", e.backoff)
	}
}

// reconnected ends the backoff of a failed round once the router connection is ready again: the
// router answers now. A backoff of the router's retryAfterMs runs on.
func (e *engine) reconnected() {
	if e.backoff > 0 && !e.hinted {
		e.retryAt = time.Time{}
	}
	e.ordinary = e.ordinary && !e.meta.Marks // the router can be a newer one now (allOrdinary)
	e.retryRefused(true)
}

// setRec stores a record change for the next persist.
func (e *engine) setRec(p string, r *record) {
	if old := e.recs[p]; old != nil && old.Local.Ino == r.Local.Ino {
		r.since, r.Mark, r.From = old.since, cmp.Or(r.Mark, old.Mark), old.From
	} else {
		e.keepFormer(p, old)
		e.seen++
		r.since, r.sought, r.From = e.seen, false, 0
		if old.observed() && old.Local.Kind == kindDir && r.Local.Kind == kindDir {
			r.From = e.headSeq() + 1 // all that is recorded by now was seen in the other one, or came along
		}
	}
	e.takePassed(p, r)
	if old := e.recs[p]; old.observed() && r.Local.Kind == kindDir {
		r.Out = cmp.Or(r.Out, old.Out) // what waits there still waits (used_kept.go)
	}
	if r.Refs == nil && r.observed() && isPackedRefs(p) {
		r.Refs = e.syncedRefs(p, r.ContentID)
	}
	if own := e.gitOwn[p]; own != nil {
		r.GitOwn = own
		delete(e.gitOwn, p)
	} else if old := e.recs[p]; r.GitOwn == nil && old != nil {
		r.GitOwn = old.GitOwn
	}
	if old := e.recs[p]; r.Got == nil && old != nil {
		r.Got = old.Got
	}
	e.recMu.Lock()
	e.recs[p] = r
	e.noteResultAt(p, r)
	e.noteCopyAt(p, r)
	e.recMu.Unlock()
	e.dirtyRecs[p] = true
	e.waitChanged(p, r)
	if r.observed() && r.remote() { // the disk is as the router has it
		e.stillCame(p, r.Version)
		e.mu.Lock()
		e.pay(p)
		e.mu.Unlock()
		e.clearWarn(contract.WarnGitdirOutsideSpace, p)
	}
}

func (e *engine) delRec(p string) {
	if r, ok := e.recs[p]; ok {
		e.keepFormer(p, r)
		e.recMu.Lock()
		delete(e.recs, p)
		e.noteCopyAt(p, nil)
		e.recMu.Unlock()
		e.dirtyRecs[p] = true
		e.freePlace(p)
		e.clearWarn(contract.WarnConflictBranch, p) // a kept git branch that is gone (warnBranch)
		e.clearWarn(contract.WarnGitdirOutsideSpace, p)
	}
}

// fetchAgain has the router's version of p put in place again, as if this disk had none.
func (e *engine) fetchAgain(p string) {
	r := *e.recs[p]
	r.Local, r.LocalName = localStat{}, ""
	e.setRec(p, &r)
	e.refetch[p] = false
	if repo, _ := objectFile(p); e.gitMissing[repo] != nil {
		delete(e.gitMissing[repo].files, p)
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
	e.shareOwnRules()
	e.mu.Lock()
	applied, head, known := e.applied, e.head, e.known
	e.mu.Unlock()
	if e.meta.Applied != applied || e.meta.Head != head || e.meta.Known != known {
		e.meta.Applied, e.meta.Head, e.meta.Known = applied, head, known
		e.metaDirty = true
	}
	e.keepPause()
	if skipped := e.skippedChanges(); !maps.Equal(skipped, e.meta.Skipped) {
		e.meta.Skipped, e.metaDirty = skipped, true
	}
	e.noteUnseen()
	refetch := maps.Clone(e.refetch)
	keep := func(p string, it applyItem) {
		if it.refetch || !it.block && e.meta.Materialized { // the feed brings it no more, nor does a first copy that is over
			refetch[p] = it.force
		}
	}
	for _, it := range e.inHand {
		if !e.got[it.path] { // else it is here already
			keep(it.path, it)
		}
	}
	for p, it := range e.deferred {
		keep(p, it)
	}
	for p, s := range e.stand.still {
		refetch[p] = s.force
	}
	if e.applying { // some of these paths are off both lists and not on the disk yet: they stay as saved (D-702)
		for p, force := range e.meta.Refetch {
			if _, listed := refetch[p]; !listed {
				refetch[p] = force
			}
		}
	}
	if !maps.Equal(refetch, e.meta.Refetch) {
		e.meta.Refetch, e.metaDirty = refetch, true
	}
	if !maps.Equal(e.frees, e.meta.Ended) {
		e.meta.Ended, e.metaDirty = maps.Clone(e.frees), true
	}
	if len(e.dirtyRecs) == 0 && len(e.dirtyFormer) == 0 && !e.metaDirty && !(e.signs() && e.stamps.unsaved()) {
		return
	}
	e.mu.Lock()
	e.touchSync()
	e.meta.LastSync = e.st.lastSyncAt
	e.mu.Unlock()
	// The folders this round changed go to disk before the records that say so (syncDirs). A
	// folder that cannot be flushed (a disk that does not take the call) does not stop the save.
	if e.fs != nil {
		if err := e.fs.syncDirs(); err != nil {
			e.log.Warn("flushing changed folders to disk", "err", err)
		}
	}
	recs, former := make(map[string]*record, len(e.dirtyRecs)), make(map[string]*record, len(e.dirtyFormer))
	for p := range e.dirtyRecs {
		recs[p] = e.recs[p]
	}
	for p := range e.dirtyFormer {
		former[p] = e.former[p].record
	}
	if err := e.s.store.save(e.ns, recs, former, &e.meta, e.stamps); err != nil {
		e.log.Error("saving sync state", "err", err)
		return
	}
	clear(e.dirtyRecs)
	clear(e.dirtyFormer)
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
		e.applied, e.known = seq, max(e.known, seq)
		close(e.appliedCh)
		e.appliedCh = make(chan struct{})
	}
	if seq > e.head {
		e.head = seq
	}
	e.mu.Unlock()
}

// noteHead is the sync.head hint; it reports whether seq is a newer head.
func (e *engine) noteHead(seq int64) bool {
	e.mu.Lock()
	more := seq > e.head
	if more {
		e.head = seq
	}
	less := e.signs() && seq < e.feedSaid
	e.lower = e.lower || less
	e.mu.Unlock()
	if more || less {
		e.signal()
	}
	return more
}

func (e *engine) waitApplied(ctx context.Context, seq int64) error {
	e.noteHead(seq)
	e.mu.Lock()
	if e.pulled && e.pulledTo < seq && e.retryCut != nil {
		// A retry round past a pull that did not read seq would upload before it pulls seq. One
		// whose pull read it runs on: a remote change that waits (deferred) holds the applied seq
		// below seq, and the acquire calls again every second.
		e.retryCut(errGiveWay)
	}
	e.mu.Unlock()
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
	e.goOn()
	return nil
}

// flush scans everything now, pulls, commits every pending change (those at or under a first path
// in the first commits) and returns the last commit seq (else the applied seq). A first path in a project
// that goes on waiting (state.md §2.5) is one of PendingPaths; on a server all that waits is.
func (e *engine) flush(ctx context.Context, first []string) (int64, error) {
	e.mu.Lock()
	e.looked, e.st.whole = false, false
	e.mu.Unlock()
	if err := e.checkActive(); err != nil {
		return 0, err
	}
	e.mu.Lock()
	e.st.flushCopies = nil
	e.mu.Unlock()
	if device := contract.FlushFor(ctx); device != "" {
		folder, _ := contract.FlushFolder(ctx)
		e.commandOn(device, folder)
	}
	e.first = cleanFirstPaths(first)
	defer func() { e.first = nil }()
	return e.flushed(ctx, e.step(ctx, stepFlush))
}

// flushed ends a flush whose first round returned err: with what that round made to be sent, and its seq.
func (e *engine) flushed(ctx context.Context, err error) (int64, error) {
	for i := 0; err == nil && i < 3 && (len(e.urgent) > 0 || len(e.refetch) > 0); i++ {
		err = e.followUp(ctx, stepFlush)
	}
	e.noteResult(err)
	wrote := e.wroteOn()
	e.mu.Lock()
	e.st.wrote = wrote // the watcher may not have told of them yet, and who asks now can find the engine busy (unsentPaths)
	for _, c := range e.firsts {
		if c.op != contract.OpDelete && underAny(c.path, e.first) {
			e.st.flushCopies = append(e.st.flushCopies, c.path)
		}
	}
	e.mu.Unlock()
	if err = cmp.Or(err, e.stayed); err != nil {
		return 0, err
	}
	if e.meta.LastCommit > 0 {
		return e.meta.LastCommit, nil
	}
	return e.appliedSeq(), nil
}

// flushRest commits what changed since the last flush, without a look at the whole folder: the paths that the watcher
// named, those that wait, and the files that went up lately, since macOS names a file that a program holds open only
// when it closes it. It looks at the whole folder when no watcher can tell, or a full scan is due.
func (e *engine) flushRest(ctx context.Context) (int64, error) {
	if err := e.checkActive(); err != nil {
		return 0, err
	}
	if err := e.ensureRoot(); err != nil {
		return 0, err
	}
	e.stayed = nil // that was another session's: this one's first flush worked
	told := e.caughtUp(ctx)
	names, lost := e.takeDirty(true)
	if !told || lost || e.fullDue || !e.meta.Materialized || len(e.toBring()) > 0 {
		return e.flushed(ctx, e.step(ctx, stepFlush))
	}
	names = append(names, e.wrote()...)
	for _, c := range e.pending {
		names = append(names, c.name) // looked at again, or upload would forget that they wait
	}
	names = append(names, e.movingNames()...)
	for _, p := range e.unreadPaths() {
		names = append(names, e.localPath(p)) // a program may have let go of it by now
	}
	var err error
	if len(names) > 0 || len(e.urgent) > 0 {
		err = e.scanRound(ctx, false, names, stepFlush)
	}
	return e.flushed(ctx, err)
}

// wrote are the files that went up (wentUp) and are other ones on the disk by now.
func (e *engine) wrote() []string {
	var names []string
	if e.fs == nil { // its folder was not there yet
		return nil
	}
	for p := range e.wentUp {
		if r := e.recs[p]; r != nil { // one that grew over maxFileBytes is not observed any more
			if st, err := e.lstatPath(p); err == nil && !unchanged(st, r.Local) {
				names = append(names, e.localPath(p))
			}
		}
	}
	return names
}

// wroteOn are those of wrote that would go up: none that is ignored since, or on a drive that is gone.
func (e *engine) wroteOn() []string {
	names := e.wrote()
	if len(names) == 0 {
		return nil
	}
	defer e.endBig()
	in := e.projects()
	return slices.DeleteFunc(names, func(name string) bool { return !e.changed(in, name, false) })
}

// markerPrefix begins the name of the file that caughtUp makes.
const markerPrefix = tmpPrefix + "watch-"

// markerWait is watcherCatchUpMs, the time the watcher has to tell of it (a variable so tests can shorten it).
var markerWait = contract.WatcherCatchUpMs * time.Millisecond

// caughtUp waits until the watcher has told of all that was written before: it tells in order, so a file made now comes
// last. false: there is no watcher, or it does not tell.
func (e *engine) caughtUp(ctx context.Context) bool {
	if e.watch == nil || e.watchLimited() {
		return false
	}
	name, marked := markerPrefix+strings.TrimPrefix(tempName(), tmpPrefix), make(chan struct{})
	e.mu.Lock()
	e.marker, e.marked = name, marked
	e.mu.Unlock()
	remove, err := makeLock(e.fs.fd, name) // an empty file, as git's lock is
	if err != nil {
		return false
	}
	defer remove()
	wait := time.NewTimer(markerWait)
	defer wait.Stop()
	select {
	case <-marked:
		return true
	case <-ctx.Done():
	case <-wait.C:
	}
	return false
}

// withoutMarker takes caughtUp's files out of the watcher's paths, and tells it that its own came.
func (e *engine) withoutMarker(rel []string) []string {
	return slices.DeleteFunc(rel, func(p string) bool {
		if !strings.HasPrefix(p, markerPrefix) {
			return false
		}
		e.mu.Lock()
		if p == e.marker {
			close(e.marked)
			e.marker = ""
		}
		e.mu.Unlock()
		return true
	})
}

// applyNow pulls to the router head now.
func (e *engine) applyNow(ctx context.Context) (int64, error) {
	if err := e.checkActive(); err != nil {
		return 0, err
	}
	e.setPulled(false)
	if err := e.ensureRoot(); err != nil {
		return 0, err
	}
	if !e.meta.Materialized {
		if err := e.materialize(ctx); err != nil {
			e.noteResult(err)
			return 0, err
		}
	}
	e.askStill()
	if err := e.bring(ctx); err != nil {
		e.noteResult(err)
		return 0, err
	}
	if err := e.retryDeferred(ctx); err != nil {
		return 0, err
	}
	e.pullForced = true
	if err := e.pull(ctx); err != nil {
		e.noteResult(err)
		return e.appliedSeq(), err
	}
	return e.appliedSeq(), e.waitingForSpace() // no progress until the disk has room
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
	clear(e.said) // the router is asked again for each name that is taken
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
		return e.scanRound(ctx, false, nil, kind)
	}
	return nil
}
