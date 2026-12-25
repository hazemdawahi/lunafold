package datasync

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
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
	// Reach, Busy and Costly are what data.report says of them. nil: none, and no.
	Reach  func() []contract.DataReach
	Busy   func() []contract.DataProject
	Costly func() bool
	// Free is the free bytes of the disks of the spaces, one added to the other, and is asked often: when they changed by
	// dataBatchBytes, the loop looks at the disks. nil: it looks after what it did itself, after each look, and with a connection.
	Free func() int64
	// Awake keeps a laptop on power from going to sleep by itself until release is called. nil: it cannot.
	Awake func() (release func())
	// Tracked reports whether git tracks the file at a space path (data.md §2.1, row 5). nil: nobody knows.
	Tracked func(spaceID, path string) bool
	// Needed and Ordinary get what each look found of them, also when that is nothing. nil: nobody wants them.
	Needed, Ordinary func(spaceID string, paths []string)
	Clock            contract.Clock // nil: the real one
	Logger           *slog.Logger   // gets paths at debug only; nil: none
}

// Loop keeps the big files of a device. It is safe for concurrent use.
type Loop struct {
	o      Options
	cancel context.CancelFunc // ends Run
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
	asleep  bool

	// What the router has to hear.
	connected bool
	// hello counts the connections, and greeted is the last one that heard what this device holds.
	hello, greeted int
	quiet          time.Time // the router did not answer: not before then
	pending        map[string][]contract.DataChange
	stuck          map[key]contract.DataSet // copies that could not follow a move, with the version that they should be
	drops          []contract.DataChange    // what Lunafold removed here
	holds          map[string]bool          // spaces of which the router hears again what is here
	facts          facts
	stale          bool                 // the facts can be others by now: the loop looks at them before it says anything
	told           *contract.DataReport // the last one that the router got on this connection
	toldAt         time.Time

	moves map[string]*move // by transferId
	lines map[lineOf]*line
	again int // counts the wakes and the connections: a transfer that waits goes on at once

	// What is to be placed, or to follow, by space and path. saying and putting are the paths that the router hears about and
	// that change now: never both, since a late answer about a version that was just replaced would hold the next one back.
	jobs            map[todo]*job
	saying, putting map[key]bool

	needs map[*need]bool
}

type key struct{ spaceID, path string }

// spot is a space as the looks see it.
type spot struct {
	due    time.Time            // the next look
	seen   int                  // looks of this process that came to their end
	wait   time.Duration        // after a look that failed
	repeat int                  // looks one after another because an answer left something to say
	fresh  map[string]time.Time // when a look found a new data set of an input folder that is not said yet, by path
}

// whole leaves out the new files of an input folder until the small ones beside them had the time to settle. A big file needs one
// look for that and a small one two, and what the router hears of alone, another device gets alone (data-moves.md §6).
func (s *spot) whole(found Look, now time.Time) (said []contract.DataChange) {
	fresh := map[string]time.Time{}
	for _, c := range found.Changes {
		folder := contract.DataFolderIn("", contract.DataSet{Path: c.Path, Kind: c.Kind})
		if found.Waiting > 0 && c.Op == contract.DataPut && c.Base == 0 && folder != "" && contract.IsInputFolder(folder) {
			since, ok := s.fresh[c.Path]
			if !ok {
				since = now
			}
			if fresh[c.Path] = since; now.Sub(since) < contract.DataSettleMs*time.Millisecond {
				continue
			}
		}
		said = append(said, c)
	}
	s.fresh = fresh
	return said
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
	if o.Free == nil {
		o.Free = func() int64 { return 0 }
	}
	if o.Tracked == nil {
		o.Tracked = func(string, string) bool { return false }
	}
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Loop{o: o, ended: make(chan struct{}), news: make(chan struct{}), spots: map[string]*spot{}, pending: map[string][]contract.DataChange{},
		moves: map[string]*move{}, lines: map[lineOf]*line{}, jobs: map[todo]*job{}, saying: map[key]bool{}, putting: map[key]bool{}, needs: map[*need]bool{},
		stuck: map[key]contract.DataSet{}, holds: map[string]bool{}, facts: facts{disks: true}}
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
	l.wg.Go(func() { l.look(ctx) })
	l.wg.Go(func() { l.talk(ctx) })
	l.wg.Go(func() { l.place(ctx) })
	l.mu.Unlock()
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

// Event says that something changed in a space.
func (l *Loop) Event(spaceID string) {
	l.lookIn(spaceID, contract.DataLookAfterEventMs*time.Millisecond)
}

// lookIn sees to a look at a space within d.
func (l *Loop) lookIn(spaceID string, d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lookBy(spaceID, d)
}

func (l *Loop) lookBy(spaceID string, d time.Duration) {
	s := l.spot(spaceID)
	if at := l.o.Clock.Now().Add(d); at.Before(s.due) {
		s.due = at
		l.tell()
	}
}

// spot is what is known of a space. One that nobody looked at yet is due.
func (l *Loop) spot(spaceID string) *spot {
	s := l.spots[spaceID]
	if s == nil {
		s = &spot{due: l.o.Clock.Now()}
		l.spots[spaceID] = s
		l.tell()
	}
	return s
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

// Sleeping says that the computer goes to sleep: a look that runs stops, and none starts until Woke.
func (l *Loop) Sleeping() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asleep = true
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
	if l.stop != nil && (l.looking != spaceID || l.spot(spaceID).seen > 0) {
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
type Coming struct {
	Path string // space path
	Size int64
	Left int64 // bytes still to come
}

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
		l.holds[spaceID] = true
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
		for _, id := range spaces {
			s := l.spot(id)
			held := l.asleep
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
		s.due = now.Add(contract.DataLookEveryMs * time.Millisecond) // what changes from now on makes it earlier
		one, stop := context.WithCancel(ctx)
		l.looking, l.stop = next, stop
		l.mu.Unlock()

		found, err := l.o.Layer.Look(one, next)
		stopped := one.Err() != nil
		stop()
		if err == nil {
			found.Changes = l.dropped(next, found.Changes)
		}

		l.mu.Lock()
		l.looking, l.stop = "", nil
		switch {
		case ctx.Err() != nil:
			l.mu.Unlock()
			return
		case err != nil && stopped:
			s.due = now // it goes on when it may
		case err != nil:
			s.wait = longer(s.wait)
			l.lookBy(next, s.wait)
			l.o.Logger.Debug("a look at the big files failed", "spaceId", next, "err", err)
		default:
			s.wait = 0
			s.seen++
			if found.Waiting > 0 {
				l.lookBy(next, contract.DataSettleMs*time.Millisecond)
			}
			l.pending[next] = s.whole(found, l.o.Clock.Now())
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
