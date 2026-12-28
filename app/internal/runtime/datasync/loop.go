package datasync

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Options are what a Loop needs. Its functions may be called from any goroutine and answer at once, but for Pipe's Run.
type Options struct {
	Self string // this device's id
	// Spaces are the spaces that this device has.
	Spaces func() []string
	Hub    Hub
	Layer  Layer
	Store  Store
	// Pipe opens a laptop's line to a machine, one for what somebody waits for and one in the background; s is the Store of
	// its end. machineID is a device's id that Reach named. nil on a machine, whose runner serves the other end with Lookup and
	// Served.
	Pipe func(machineID string, background bool, s contract.DataStore) (Pipe, error)
	// Relay does this side of a transfer between two computers, over one tunnel of the router's (data-moves.md §5.8), and ends with
	// ctx; s is as with Pipe. nil: this device has no such line.
	Relay func(ctx context.Context, t contract.DataTransfer, s contract.DataStore) error
	// Reach, Busy and Costly are what data.report says of them. nil: none, and no.
	Reach  func() []contract.DataReach
	Busy   func() []contract.DataProject
	Costly func() bool
	// NoReach is what it says of that.
	NoReach bool
	// Runs reports whether a command of the owner's other computers runs in the project of a file, on a Windows PC: then nothing
	// there is read (data.md §5.2). nil: everything may be, at any time.
	Runs func(spaceID, path string) bool
	// Free is the free bytes of the disks of the spaces, one added to the other, and is asked often: when they changed by
	// dataBatchBytes, the loop looks at the disks. nil: it looks after what it did itself, after each look, and with a connection.
	Free func() int64
	// Elsewhere reports a path that is no part of this server's projects (contract.SyncerData): nothing is written there. nil: none is.
	Elsewhere func(spaceID, path string) bool
	// Awake keeps a laptop on power from going to sleep by itself until release is called. nil: it cannot.
	Awake func() (release func())
	// Tracked reports whether git tracks the file at a space path (data.md §2.1, row 5). nil: nobody knows.
	Tracked func(spaceID, path string) bool
	// Needed and Ordinary get what each look found of them, also when that is nothing. nil: nobody wants them.
	Needed, Ordinary func(spaceID string, paths []string)
	// Told gets the records that ended and that are the file sync's business (data-moves.md §4.5): one with an entry is an
	// ordinary file again, which the file sync takes over with Release, and of another one it can have an entry that nobody told
	// it is a big file.
	Told func(spaceID string, sets []contract.DataSet)
	// Bytes counts what goes over a line, in both directions. nil: nobody wants to know.
	Bytes *atomic.Int64
	// Began is called once the loop takes what it is told, and before its first look: whoever hears of a change has to know it by then,
	// or the word is lost and the next look comes a minute later, or an hour. nil: nobody waits for that.
	Began func()
	// Kept says how far a path is kept on one computer. It is called with locks held, and must not call the Loop. nil: nothing is.
	Kept func(spaceID, path string) contract.KeepState
	// Quiet takes the place of dataLookAfterEventMs and dataSettleMs in an end to end test. 0: they count.
	Quiet  time.Duration
	Clock  contract.Clock // nil: the real one
	Logger *slog.Logger   // gets paths at debug only; nil: none
}

// quiet is one of the two numbers that Quiet takes the place of.
func (o Options) quiet(ms int64) time.Duration {
	if o.Quiet > 0 {
		return o.Quiet
	}
	return time.Duration(ms) * time.Millisecond
}

// Loop keeps the big files of a device. It is safe for concurrent use.
type Loop struct {
	o      Options
	cancel context.CancelFunc // ends Run
	runs   chan struct{}      // closed once it runs
	ended  chan struct{}
	wg     sync.WaitGroup // the goroutines of Run

	// reporting is held while a report is made and sent, and while a transfer is taken: no report lacks one that was taken
	// before the router got it (data-moves.md §3.4).
	reporting sync.Mutex

	mu   sync.Mutex
	ctx  context.Context // of Run; nil: it does not run
	news chan struct{}   // closed and replaced when something changed that a goroutine can be waiting for

	// Looks. waiting counts the callers of Needed.
	spots   map[string]*spot
	looking string             // the space of the look that runs, "" for none
	stop    context.CancelFunc // ends that look
	urgent  bool               // somebody waits for that look (LookNow)
	asleep  bool
	// paused are the spaces that the owner paused: no look, no transfer, and nothing is placed there or said of it.
	paused map[string]bool

	// What the router has to hear.
	connected bool
	// hello counts the connections, and greeted is the last one that heard what this device holds.
	hello, greeted int
	quiet          time.Time // the router did not answer: not before then
	pending        map[string][]contract.DataChange
	stuck          map[key]contract.DataSet // copies that could not follow a move, with the version that they should be
	drops          []contract.DataChange    // what Lunafold removed here
	holds          map[string]bool          // spaces of which the router hears again what is here
	// Where Runs is set: owes are the spaces of which the router still counts copies that are gone here, and torn the versions of
	// which a file is another one by now, though no look says so.
	owes map[string]bool
	torn map[key]int64
	// refusals are the files that this device could not keep under their names, one for each data set, the newest last.
	refusals []refusal
	// waits are the files that the router has no way for (DataAnswer.Waits), and when it is asked about them again.
	waits  map[key]time.Time
	facts  facts
	stale  bool                 // the facts can be others by now: the loop looks at them before it says anything
	told   *contract.DataReport // the last one that the router got on this connection
	toldAt time.Time
	short  bool // something was refused for want of room here: the router hears what there is

	moves map[string]*move // by transferId
	lines map[lineOf]*line
	again int // counts the wakes and the connections: a transfer that waits goes on at once

	// What is to be placed, or to follow, by space and path. saying and putting are the paths that the router hears about and
	// that change now: never both, since a late answer about a version that was just replaced would hold the next one back.
	jobs            map[todo]*job
	saying, putting map[key]bool
	// asked are the ones of putting that the router wanted to hear again meanwhile.
	asked map[key]bool

	needs  map[*need]bool
	askers map[*asker]bool
}

type key struct{ spaceID, path string }

// spot is a space as the looks see it.
type spot struct {
	due time.Time // the next look
	// That one goes to paths, or everywhere with all, and in any case from full on.
	paths map[string]bool
	all   bool
	full  time.Time

	seen   int           // looks of this process that came to their end
	wait   time.Duration // after a look that failed
	again  bool          // something since the last look asked for the next one at once (lookNow)
	repeat int           // looks one after another because of that
	// asked counts the calls of LookNow, looked is the last one that had its look, and failed what came of that.
	asked, looked int
	failed        error
	fresh         map[string]time.Time // when a look found a new data set of an input folder that is not said yet, by path
	// unseen are the paths that somebody said changed, "" for anything, with how many looks had begun by then: they are out with a
	// look that began later. begun counts those.
	unseen map[string]int
	begun  int
}

// whole leaves out the new files of an input folder until the small ones beside them had the time to settle. A big file needs one
// look for that and a small one two, and what the router hears of alone, another device gets alone (data-moves.md §6).
func (s *spot) whole(found Look, now time.Time, settle time.Duration) (said []contract.DataChange, held []contract.FreshFile) {
	fresh := map[string]time.Time{}
	for _, c := range found.Changes {
		folder := contract.DataFolderIn("", contract.DataSet{Path: c.Path, Kind: c.Kind})
		if found.Waiting > 0 && c.Op == contract.DataPut && c.Base == 0 && folder != "" && contract.IsInputFolder(folder) {
			since, ok := s.fresh[c.Path]
			if !ok {
				since = now
			}
			if fresh[c.Path] = since; now.Sub(since) < settle {
				held = append(held, contract.FreshFile{Path: c.Path, Size: *c.Size, ChangedAt: now.UnixMilli() - *c.AgeMs})
				continue
			}
		}
		said = append(said, c)
	}
	s.fresh = fresh
	return said, held
}

// need is a call of Needed. want are the versions that it waits for.
type need struct {
	spaceID, root string
	want          map[string]contract.DataSet
	since         time.Time // when one of them moved last
}

const (
	retry    = contract.DataRetryMs * time.Millisecond
	retryMax = contract.DataRetryMaxMs * time.Millisecond
	progress = contract.DataProgressMs * time.Millisecond
)

// longer is the wait after a wait.
func longer(d time.Duration) time.Duration { return min(max(2*d, retry), retryMax) }

// New returns a loop that does nothing before Run.
func New(o Options) *Loop {
	if o.Reach == nil {
		o.Reach = func() []contract.DataReach { return nil }
	}
	if o.Busy == nil {
		o.Busy = func() []contract.DataProject { return nil }
	}
	if o.Costly == nil {
		o.Costly = func() bool { return false }
	}
	if o.Elsewhere == nil {
		o.Elsewhere = func(string, string) bool { return false }
	}
	if o.Free == nil {
		o.Free = func() int64 { return 0 }
	}
	if o.Tracked == nil {
		o.Tracked = func(string, string) bool { return false }
	}
	if o.Told == nil {
		o.Told = func(string, []contract.DataSet) {}
	}
	if o.Bytes == nil {
		o.Bytes = new(atomic.Int64)
	}
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Loop{o: o, runs: make(chan struct{}), ended: make(chan struct{}), news: make(chan struct{}), spots: map[string]*spot{}, pending: map[string][]contract.DataChange{},
		moves: map[string]*move{}, lines: map[lineOf]*line{}, jobs: map[todo]*job{}, saying: map[key]bool{}, putting: map[key]bool{}, asked: map[key]bool{}, needs: map[*need]bool{}, askers: map[*asker]bool{},
		stuck: map[key]contract.DataSet{}, holds: map[string]bool{}, facts: facts{disks: true}, paused: map[string]bool{}, waits: map[key]time.Time{},
		owes: map[string]bool{}, torn: map[key]int64{}}
}

// Run looks, tells, moves and places until ctx or Close ends it, and returns when all of that has stopped. Once for a Loop.
func (l *Loop) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l.mu.Lock()
	if l.ctx != nil || l.cancel != nil {
		l.mu.Unlock()
		return contract.NewError(contract.CodeInvalidState, "the loop of the big files ran already")
	}
	l.ctx, l.cancel = ctx, cancel
	l.mu.Unlock()
	if l.o.Began != nil {
		l.o.Began()
	}
	l.wg.Go(func() { l.look(ctx) })
	l.wg.Go(func() { l.talk(ctx) })
	l.wg.Go(func() { l.place(ctx) })
	close(l.runs)
	<-ctx.Done()
	l.mu.Lock()
	l.ctx = nil // no transfer starts any more
	l.mu.Unlock()
	l.wg.Wait()
	for _, ln := range l.lines {
		ln.close()
	}
	close(l.ended)
	return nil
}

// Close ends Run and waits for it.
func (l *Loop) Close() {
	l.mu.Lock()
	cancel := l.cancel
	if cancel == nil {
		l.cancel = func() {} // Run does not start any more
	}
	l.mu.Unlock()
	if cancel != nil {
		cancel()
		<-l.ended
	}
}

// tell wakes every goroutine of the loop. l.mu is held.
func (l *Loop) tell() {
	close(l.news)
	l.news = make(chan struct{})
}

// wait returns when news closes, at the time until (zero: never), or with ctx, whose error it returns.
func (l *Loop) wait(ctx context.Context, news <-chan struct{}, until time.Time) error {
	var due <-chan time.Time
	if !until.IsZero() {
		t := l.o.Clock.NewTimer(max(until.Sub(l.o.Clock.Now()), time.Millisecond))
		defer t.Stop()
		due = t.C()
	}
	select {
	case <-news:
	case <-due:
	case <-ctx.Done():
	}
	return ctx.Err()
}

// earlier is the first of two times; zero is none.
func earlier(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// ---------------------------------------------------------------------------------------------
// What the daemon and the runner say
// ---------------------------------------------------------------------------------------------

// Scanned says that the file sync went through all of a space: a look comes now.
func (l *Loop) Scanned(spaceID string) { l.lookIn(spaceID, 0) }

// Changed says that these files and folders of a space changed. None: anything can have.
func (l *Loop) Changed(spaceID string, paths []string) {
	l.lookIn(spaceID, l.o.quiet(contract.DataLookAfterEventMs), paths...)
}

// lookIn sees to a look at these paths of a space within d, or at all of it when there are none.
func (l *Loop) lookIn(spaceID string, d time.Duration, paths ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lookBy(spaceID, d, paths...)
	s := l.spot(spaceID)
	if len(paths) == 0 || len(s.unseen) > contract.DataBatchPieces {
		clear(s.unseen)
		paths = []string{""}
	}
	for _, p := range paths {
		s.unseen[p] = s.begun
	}
}

// changed reports whether something changed at, below or above a folder since the last look began that came to its end.
func (l *Loop) changed(spaceID, folder string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.ContainsFunc(slices.Collect(maps.Keys(l.spot(spaceID).unseen)), (&asker{root: folder}).concerns)
}

func (l *Loop) lookBy(spaceID string, d time.Duration, paths ...string) {
	s := l.spot(spaceID)
	s.all = s.all || len(paths) == 0
	s.goTo(paths...)
	if at := l.o.Clock.Now().Add(d); at.Before(s.due) {
		s.due = at
		l.tell()
	}
}

// goTo has the next look go to these paths as well.
func (s *spot) goTo(paths ...string) {
	if s.paths == nil {
		s.paths = map[string]bool{}
	}
	for _, p := range paths {
		s.paths[p] = true
	}
	if len(s.paths) > contract.DataBatchPieces { // a walk through all of it is the shorter way
		s.all = true
	}
	if s.all {
		clear(s.paths)
	}
}

// lookNow looks at these paths at once, since what became of the last look left something to say. It never goes round and round:
// after three looks like that the next one comes with an event or after dataLookEveryMs. l.mu is held.
func (l *Loop) lookNow(spaceID string, paths ...string) {
	s := l.spot(spaceID)
	if s.again, s.repeat = true, s.repeat+1; s.repeat <= 3 {
		l.lookBy(spaceID, 0, paths...)
	}
}

// spot is what is known of a space. One that nobody looked at yet is due.
func (l *Loop) spot(spaceID string) *spot {
	s := l.spots[spaceID]
	if s == nil {
		s = &spot{due: l.o.Clock.Now(), all: true, unseen: map[string]int{"": 0}}
		l.spots[spaceID] = s
		l.tell()
	}
	return s
}

// Pause takes all the spaces that the owner paused: what runs there stops, and what came stays. One that is not among them any
// more goes on at once. It may be called before Run.
func (l *Loop) Pause(spaceIDs []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	was := l.paused
	l.paused = map[string]bool{}
	for _, id := range spaceIDs {
		l.paused[id] = true
	}
	for id := range was {
		if !l.paused[id] {
			l.again++
			l.lookBy(id, 0)
		}
	}
	if maps.Equal(was, l.paused) {
		return
	}
	if l.stop != nil && l.paused[l.looking] {
		l.stop()
	}
	l.stale = true // the router hears it
	l.tell()
}

// LookNow looks at a space at once and takes the files as they are (How.Now), such as before a server stops. It returns when the
// router has answered all that the look found: unavailable when it does not, or while the space is paused.
func (l *Loop) LookNow(ctx context.Context, spaceID string) error {
	if !slices.Contains(l.o.Spaces(), spaceID) {
		return contract.NewError(contract.CodeNotFound, "this device does not have the workspace")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.spot(spaceID)
	s.asked++
	mine := s.asked
	if l.stop != nil && !l.urgent { // it goes on afterwards
		l.stop()
	}
	l.quiet = time.Time{}
	l.tell()
	for {
		looked := s.looked >= mine
		switch {
		case l.ctx == nil:
			return contract.NewError(contract.CodeUnavailable, "this device does not run")
		case l.paused[spaceID]:
			return contract.NewError(contract.CodeUnavailable, "the workspace is paused")
		case looked && s.failed != nil:
			return s.failed
		case looked && len(l.pending[spaceID]) == 0:
			return nil
		case looked && (!l.connected || l.quiet.After(l.o.Clock.Now())):
			return contract.NewError(contract.CodeUnavailable, "the router did not answer about the big files")
		}
		news := l.news
		l.mu.Unlock()
		err := l.wait(ctx, news, time.Time{})
		l.mu.Lock()
		if err != nil {
			return err
		}
	}
}

// Connected says that a connection to a router stands that knows big files (data-moves.md §2).
func (l *Loop) Connected() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.connected, l.quiet, l.told, l.stale = true, time.Time{}, nil, true
	l.hello++
	l.again++
	l.tell()
}

// Disconnected says that it is gone. What runs goes on.
func (l *Loop) Disconnected() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.connected = false
	l.tell()
}

// Sleeping says that the computer goes to sleep: a look that runs stops, and none starts until Woke. The transfers through the
// router's tunnel end, so that the other computer does not wait for one that sleeps.
func (l *Loop) Sleeping() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asleep = true
	l.endRelays()
	l.tell()
	if l.stop != nil {
		l.stop()
	}
}

// Woke says that the computer woke up, or that its network began or ceased to cost money. Every line is dead then, so the
// transfers go on over new ones, at once.
func (l *Loop) Woke() {
	l.mu.Lock()
	l.asleep, l.stale = false, true
	l.again++
	l.endRelays()
	var lines []*line
	for _, ln := range l.lines {
		if lines = append(lines, ln); ln.stop != nil {
			ln.stop()
		}
	}
	l.tell()
	l.mu.Unlock()
	for _, ln := range lines {
		ln.close()
	}
}

// Needed returns when every file is here that git needs to be whole in the project of cwd, a folder of the space, as far as the
// router ordered it: a new holder of a session waits for these and for no other big file (data.md §2.1, rows 3 and 5).
// sync_timeout when none of them moved for handoffSyncStallMs (handoff.md §2.2 A2). A look that would be in the way waits.
func (l *Loop) Needed(ctx context.Context, spaceID, cwd string) error {
	const stall = contract.HandoffSyncStallMs * time.Millisecond
	n := &need{spaceID: spaceID, root: l.root(spaceID, cwd), want: map[string]contract.DataSet{}}
	l.mu.Lock()
	defer l.mu.Unlock()
	n.since = l.o.Clock.Now()
	for _, m := range l.moves {
		n.add(m)
	}
	if len(n.want) == 0 {
		return nil
	}
	l.needs[n] = true
	defer func() {
		delete(l.needs, n)
		l.tell()
	}()
	if l.stop != nil && !l.urgent && (l.looking != spaceID || l.spot(spaceID).seen > 0) {
		l.stop()
	}
	l.tell()
	for {
		for path, set := range n.want {
			if h, ok := l.o.Layer.Here(spaceID, path); ok && (h.Version >= set.Version || h.ManifestID == set.ManifestID) {
				delete(n.want, path)
			}
		}
		if len(n.want) == 0 {
			return nil
		}
		for _, m := range l.moves {
			if _, ok := n.want[m.set.Path]; ok && m.set.SpaceID == spaceID && m.takes && m.last.After(n.since) {
				n.since = m.last
			}
		}
		until := n.since.Add(stall)
		if !l.o.Clock.Now().Before(until) {
			return contract.NewError(contract.CodeSyncTimeout, "a file that git needs does not come")
		}
		news := l.news
		l.mu.Unlock()
		err := l.wait(ctx, news, until)
		l.mu.Lock()
		if err != nil {
			return err
		}
	}
}

// add makes n wait for what m brings, when that is one of its project's.
func (n *need) add(m *move) {
	if m.takes && m.needed && m.state != contract.DataPlaced && m.set.SpaceID == n.spaceID && concerns(m.set, n.root) {
		n.want[m.set.Path] = m.set
	}
}

// needed reports a version without which git is not whole.
func (l *Loop) needed(set contract.DataSet) bool {
	facts := contract.DataFacts{Path: set.Path, Size: set.Size}
	_, class := contract.DataRule(facts)
	if class != contract.DataNeeded && set.Size > contract.MaxFileBytes && l.o.Tracked(set.SpaceID, set.Path) {
		facts.Git = contract.DataGitTracked
		_, class = contract.DataRule(facts)
	}
	return class == contract.DataNeeded
}

// root is the project that a folder of a space is in, as far as this device knows: the innermost one that Busy names, or else the
// folder itself.
func (l *Loop) root(spaceID, cwd string) string {
	root, found := cwd, false
	for _, p := range l.o.Busy() {
		if p.SpaceID == spaceID && isUnder(cwd, p.Root) && (!found || len(p.Root) > len(root)) {
			root, found = p.Root, true
		}
	}
	return root
}

// concerns reports whether a data set belongs to the project at root: it is below it, or in the store of a repository around it.
func concerns(set contract.DataSet, root string) bool {
	repo, _, inGit := strings.Cut("/"+set.Path, "/.git/")
	return isUnder(set.Path, root) || inGit && isUnder(root, strings.TrimPrefix(repo, "/"))
}

func isUnder(p, dir string) bool { return dir == "" || p == dir || strings.HasPrefix(p, dir+"/") }

// Coming is a big file, or a folder that appears whole, on its way to this device.
type Coming = contract.ComingFile

// Coming lists what is on its way to the project of cwd, by path, for the sentence that its agent gets.
func (l *Loop) Coming(spaceID, cwd string) []Coming {
	root, all := l.root(spaceID, cwd), map[string]Coming{}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.moves {
		if !m.takes || m.over() || m.set.SpaceID != spaceID || !concerns(m.set, root) {
			continue
		}
		path := m.set.Path
		if m.order.Together != nil {
			path = m.order.Together.Path
		}
		c := all[path]
		all[path] = Coming{Path: path, Size: c.Size + m.set.Size, Left: c.Left + m.left}
	}
	out := make([]Coming, 0, len(all))
	for _, c := range all {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Coming) int { return cmp.Compare(a.Path, b.Path) })
	return out
}

// Moving counts the versions of a space on their way from this device and to it.
func (l *Loop) Moving(spaceID string) (up, down int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.moves {
		switch {
		case m.set.SpaceID != spaceID || m.over() || m.state != contract.DataMoving || !m.given.IsZero():
		case m.takes:
			down++
		default:
			up++
		}
	}
	return up, down
}

// ---------------------------------------------------------------------------------------------
// Looks
// ---------------------------------------------------------------------------------------------

// dropped takes out the copies that went with the folder that they were in: a server got a new container. The layer forgets them at
// once, so what a program writes there is a file of its own and no change of theirs (data.md §4.3), however late the router
// hears of it. It hears what is left here.
func (l *Loop) dropped(spaceID string, changes []contract.DataChange) []contract.DataChange {
	return slices.DeleteFunc(changes, func(c contract.DataChange) bool {
		if c.Op != contract.DataDrop {
			return false
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if !l.stands(c) || l.o.Layer.Answer(c, contract.DataSet{}) != nil {
			return false
		}
		l.holds[spaceID], l.owes[spaceID] = true, l.o.Runs != nil
		return true
	})
}

// look looks at one space after another, whichever is due first.
func (l *Loop) look(ctx context.Context) {
	for {
		spaces := l.o.Spaces()
		l.mu.Lock()
		now := l.o.Clock.Now()
		var next string
		var due time.Time
		urgent := false
		for _, id := range spaces {
			s := l.spot(id)
			held := l.asleep || l.paused[id]
			if !held && s.asked > s.looked {
				next, due, urgent = id, now, true
				break
			}
			for n := range l.needs { // but the first look at a space, before which nothing is placed there
				held = held || n.spaceID != id || s.seen > 0
			}
			if !held && (due.IsZero() || s.due.Before(due)) {
				next, due = id, s.due
			}
		}
		news := l.news
		if next == "" || due.After(now) {
			l.mu.Unlock()
			if l.wait(ctx, news, due) != nil {
				return
			}
			continue
		}
		s := l.spots[next]
		how, all := How{Now: urgent}, urgent || s.all || len(s.paths) == 0 || !now.Before(s.full)
		if all {
			s.full = now.Add(contract.DataLookEveryMs * time.Millisecond)
		} else {
			how.Paths = slices.Sorted(maps.Keys(s.paths))
		}
		s.due, s.all, s.paths = s.full, false, nil // what changes from now on makes it earlier
		s.begun++
		one, stop := context.WithCancel(ctx)
		l.looking, l.stop, l.urgent = next, stop, urgent
		asked := s.asked
		if len(how.Paths) == 0 {
			l.lookBegins(next)
		}
		l.mu.Unlock()

		found, err := l.o.Layer.Look(one, next, how)
		stopped := one.Err() != nil
		stop()
		if err == nil {
			found.Changes = l.dropped(next, found.Changes)
		}

		l.mu.Lock()
		l.looking, l.stop, l.urgent = "", nil, false
		if urgent && (err == nil || !stopped) {
			s.looked, s.failed = asked, err
		}
		if err != nil { // the next one goes where this one should have gone
			s.all = s.all || all
			s.goTo(how.Paths...)
		}
		s.goTo(found.Again...)
		switch {
		case ctx.Err() != nil:
			l.mu.Unlock()
			return
		case err != nil && stopped:
			s.due = now // it goes on when it may
		case err != nil:
			s.wait = longer(s.wait)
			l.lookBy(next, s.wait, how.Paths...)
			l.lookEnds(next, nil, nil, nil, err)
			l.o.Logger.Debug("a look at the big files failed", "spaceId", next, "err", err)
		default:
			s.wait = 0
			s.seen++
			if found.Other { // also when no file is missing in it (dropped)
				l.holds[next] = true
			}
			if !s.again {
				s.repeat = 0
			}
			s.again = false
			maps.DeleteFunc(s.unseen, func(_ string, begun int) bool { return begun < s.begun })
			if found.Waiting > 0 || found.Open {
				d := l.o.quiet(contract.DataSettleMs)
				if rested := found.Next.Sub(l.o.Clock.Now()); rested > 0 {
					d = min(d, rested)
				}
				l.lookBy(next, d, found.Again...)
			}
			said, held := found.Changes, []contract.FreshFile(nil)
			if !urgent && l.o.Runs == nil { // on a PC a small file rests no longer than a big one
				said, held = s.whole(found, l.o.Clock.Now(), l.o.quiet(contract.DataSettleMs))
			}
			if !urgent {
				said = slices.DeleteFunc(said, func(c contract.DataChange) bool {
					waits := l.o.Clock.Now().Before(l.waits[key{c.SpaceID, c.Path}])
					if waits {
						held = append(held, freshOf(c))
					}
					return waits
				})
			}
			said = slices.DeleteFunc(said, func(c contract.DataChange) bool { return l.keptAs(c.SpaceID, c.Path) != contract.KeepNone })
			l.pending[next] = said
			l.lookEnds(next, slices.Concat(found.Fresh, held), said, found.Ran, nil)
			for k, j := range l.jobs {
				if k.spaceID == next && j.looks { // its version met something that the look may have settled
					j.looks, j.at = false, time.Time{}
				}
			}
			l.facts.disks = true
		}
		l.tell()
		l.mu.Unlock()
		if err != nil && stopped {
			continue
		}
		if err == nil && l.o.Needed != nil {
			l.o.Needed(next, found.Needed)
		}
		if err == nil && l.o.Ordinary != nil {
			l.o.Ordinary(next, found.Ordinary)
		}
		if err := l.o.Store.Tidy(ctx); err != nil && !errors.Is(err, context.Canceled) {
			l.o.Logger.Debug("the clean-up of the big files failed", "err", err)
		}
	}
}
