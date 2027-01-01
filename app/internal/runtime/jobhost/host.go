// Package jobhost knows the jobs of this device (contracts/jobs.md §10, §12): their folder, their store, and the list of
// them that the router gets. The daemon and the runner both use it.
package jobhost

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

const (
	// askLimit is how long one question to the store, or the word of the ends in one look, may take.
	askLimit = contract.JobAnswerMs / 2 * time.Millisecond
	scan     = contract.JobScanMs * time.Millisecond
	// router is who has read the end of a job once a job.ended was acked, beside the sessions (JobStore.Seen): the job's own
	// folder remembers it, so the next daemon sends the ends that this one missed, and no other ones.
	router = "router"
)

// Options are what a daemon and a runner do differently. All but Clock and Log must be there.
type Options struct {
	// Dir is the folder of the jobs (jobs.md §2.1). On a computer it is not there before the first job.
	Dir string
	// Store reads and ends the jobs of Dir: in this process on a computer, behind a helper that runs as the agents' user on a
	// server.
	Store contract.JobStore
	// Shell makes a call of lunafold-sh, as Host.Shell says it.
	Shell func(ctx context.Context, stdin io.Reader, args ...string) *exec.Cmd
	// Spaces are the folders of this device's spaces now. A job outside all of them is in no list.
	Spaces func() []contract.LocalSpace
	// Book is the list of machines and this device's key (jobs.md §15). It must be there before the first message.
	Book signed.Book
	// Refusals counts the stops that nobody signed, for `lunafold status`; nil: nobody asks.
	Refusals *signed.Refusals
	// Send asks for a device.status soon, since List gives another list now. Tell sends a job.ended and waits for its ack.
	// Both are called only while Run runs, so they may need the node that is made after the Host.
	Send func()
	Tell func(ctx context.Context, m *contract.JobEndedSignedMsg) error

	Clock contract.Clock // nil: the real one
	Log   *slog.Logger   // nil: none
}

// Host is the kept commands of this device: their folder, their store and their list for the hub.
type Host struct {
	Dir    string
	Store  contract.JobStore
	Starts contract.JobStarts // nil: there are none. It is set before Run.

	o Options
	// turns has room for one: whoever looks and publishes (turn).
	turns chan struct{}
	// news: read the store again. poke: only look at what is known again.
	news, poke chan struct{}
	looked     chan struct{} // closed at the end of the first look, also of one that failed
	first      sync.Once

	mu     sync.Mutex
	jobs   []contract.Job    // of the store, at the last look; never changed
	list   []contract.JobRef // for the router; nil until the store was read, and never changed
	spaces []contract.LocalSpace
	busy   bool                 // a job runs or a start waits
	named  map[string]time.Time // since when the router knows a job from a list
	told   map[string]bool      // the jobs whose end the router has
	untold bool                 // an end waits for the next list, or for the connection
	saying <-chan struct{}      // closed when the last words of Say are out, or their time; nil before the first

	counting sync.Mutex
	count    int
	counted  []func(jobs int)
}

// New makes the Host. It touches no disk and starts nothing.
func New(o Options) *Host {
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &Host{Dir: o.Dir, Store: o.Store, o: o, turns: make(chan struct{}, 1), news: make(chan struct{}, 1), poke: make(chan struct{}, 1), looked: make(chan struct{}),
		named: map[string]time.Time{}, told: map[string]bool{}}
}

// Changed says that the list may be another one now.
func (h *Host) Changed() { wake(h.news) }

func wake(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// Shell makes a call of lunafold-sh: on a server as the agents' user with a clean environment, on a computer as the owner.
func (h *Host) Shell(ctx context.Context, stdin io.Reader, args ...string) *exec.Cmd {
	return h.o.Shell(ctx, stdin, args...)
}

// Running calls changed with how many jobs run and are not quiet, at once and after each change. changed must not call the
// Host.
func (h *Host) Running(changed func(jobs int)) {
	h.counting.Lock()
	defer h.counting.Unlock()
	h.counted = append(h.counted, changed)
	changed(h.count)
}

// Run keeps the list, sends the end of each job and cleans up, until ctx ends. While no job runs and no start waits it reads
// the store only after Changed, so an idle device pays nothing. A nil Host does nothing.
func (h *Host) Run(ctx context.Context) error {
	if h == nil {
		return nil
	}
	clean := h.o.Clock.NewTicker(contract.JobCleanMs * time.Millisecond)
	defer clean.Stop()
	rest := func() {} // ends the watch
	defer func() { rest() }()
	watching, logged := false, false
	h.clean(ctx)
	for read := true; ; {
		wait, err := h.turn(ctx, read)
		read = err != nil // then again, after a while
		if err != nil {
			wait = contract.JobAnswerMs * time.Millisecond
			if errors.Is(err, context.DeadlineExceeded) {
				wait = 1 // at once: a look goes on where the one before it ran out of time
			}
			if !logged && ctx.Err() == nil {
				h.o.Log.Warn("the jobs cannot be read", "error", err.Error())
			}
		}
		logged = err != nil
		if busy := h.isBusy(); busy != watching {
			if watching = busy; busy {
				rest = h.watch(ctx)
			} else {
				rest()
				rest = func() {}
			}
		}
		if err == nil {
			h.rest()
		}
		again := h.o.Clock.NewTimer(cmp.Or(wait, time.Hour))
		select {
		case <-ctx.Done():
			return nil
		case <-h.news:
			read = true
		case <-h.poke:
		case <-again.C():
		case <-clean.C():
			h.clean(ctx)
		}
		again.Stop()
	}
}

// watch hears of each change of a job until the function that it returns was called.
func (h *Host) watch(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = h.Store.Watch(ctx, h.Changed)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (h *Host) clean(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, askLimit)
	defer cancel()
	if err := h.Store.Clean(ctx); err != nil && ctx.Err() == nil {
		h.o.Log.Warn("the old jobs were not all removed", "error", err.Error())
	}
}

// rest lets the store's helper go while nothing runs: a server without a job has its memory for itself.
func (h *Host) rest() {
	if s, ok := h.Store.(interface{ Rest() }); ok && !h.isBusy() {
		s.Rest()
	}
}

func (h *Host) isBusy() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.busy
}

// turn looks at the jobs, with read anew in the store, and lets everybody know: first how many run, then the ends of those
// that the router knows, then the list. wait is how long an end has to wait for the list before it, 0 without one.
func (h *Host) turn(ctx context.Context, read bool) (wait time.Duration, err error) {
	select {
	case h.turns <- struct{}{}:
		defer func() {
			h.first.Do(func() { close(h.looked) })
			<-h.turns
		}()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	// The starts first: one that becomes a job meanwhile is in both lists then, and never in none.
	var starts []contract.JobRef
	if h.Starts != nil {
		starts = h.Starts.List()
	}
	h.mu.Lock()
	jobs, old := h.jobs, h.list
	h.mu.Unlock()
	if read {
		if jobs, err = h.stored(ctx); err != nil {
			return 0, err
		}
	}
	spaces, now := h.o.Spaces(), h.o.Clock.Now()
	working, busy := 0, false
	for _, j := range jobs {
		busy = busy || j.State == contract.JobRunning
		if j.State == contract.JobRunning && !j.Quiet(now) {
			working++
		}
	}
	next := h.refs(jobs, starts, spaces, now)
	busy = busy || slices.ContainsFunc(starts, func(r contract.JobRef) bool { return r.EndedAt == nil })
	keepCounts(old, next)

	h.mu.Lock() // still busy while the ends are told, or LastWords would find nothing left to say
	h.jobs, h.spaces, h.busy = jobs, spaces, h.busy || busy
	h.mu.Unlock()
	h.say(working)
	wait, untold := h.tellEnds(ctx, jobs, next)

	h.mu.Lock()
	h.list, h.busy, h.untold = next, busy, untold
	gone := func(id string) bool {
		return !slices.ContainsFunc(next, func(r contract.JobRef) bool { return r.JobID == id })
	}
	maps.DeleteFunc(h.named, func(id string, _ time.Time) bool { return gone(id) })
	maps.DeleteFunc(h.told, func(id string, _ bool) bool { return gone(id) })
	h.mu.Unlock()
	if old == nil || !reflect.DeepEqual(old, next) {
		h.o.Send()
	}
	return wait, nil
}

// Refresh looks at the store once more, now: whoever ended jobs himself calls it before he says what still runs. A look that
// is under way ends first, so none that is older takes the place of this one.
func (h *Host) Refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, askLimit)
	defer cancel()
	_, _ = h.turn(ctx, true)
}

// stored is the store's list.
func (h *Host) stored(ctx context.Context) ([]contract.Job, error) {
	ctx, cancel := context.WithTimeout(ctx, askLimit)
	defer cancel()
	return h.Store.List(ctx)
}

func (h *Host) say(working int) {
	h.counting.Lock()
	defer h.counting.Unlock()
	if working == h.count {
		return
	}
	h.count = working
	for _, changed := range h.counted {
		changed(working)
	}
}

// refs is the list for the router (jobs.md §10): what waits or runs first, then the newest.
func (h *Host) refs(jobs []contract.Job, starts []contract.JobRef, spaces []contract.LocalSpace, now time.Time) []contract.JobRef {
	list, stored := []contract.JobRef{}, map[string]bool{}
	for _, j := range jobs {
		stored[j.JobID] = true
		if j.State != contract.JobRunning && now.UnixMilli()-store.EndedAt(j) > contract.JobKeepDays*24*time.Hour.Milliseconds() {
			continue // the next clean-up takes it
		}
		if r, ok := h.ref(j, spaces, now); ok {
			list = append(list, r)
		}
	}
	for _, r := range starts {
		if inside(spaces, r) && !stored[r.JobID] {
			list = append(list, r)
		}
	}
	over := func(r contract.JobRef) int {
		switch {
		case r.EndedAt == nil:
			return 0
		case r.From != nil && r.EndSeq == nil && !r.Lost && r.NotStarted == "": // what it wrote is not home yet
			return 1
		}
		return 2
	}
	slices.SortFunc(list, func(a, b contract.JobRef) int {
		return cmp.Or(over(a)-over(b), cmp.Compare(b.StartedAt, a.StartedAt), cmp.Compare(b.JobID, a.JobID))
	})
	return list[:min(len(list), contract.JobsReportMax)]
}

func rootsOf(spaces []contract.LocalSpace) map[string]string {
	roots := map[string]string{}
	for _, s := range spaces {
		roots[s.SpaceID] = s.Path
	}
	return roots
}

// sessionID is the form of every session's id (common.json SessionId).
var sessionID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// inside reports whether the router may hear of a job: its folder is in a space, and not kept on one computer.
func inside(spaces []contract.LocalSpace, r contract.JobRef) bool {
	i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == r.SpaceID })
	return i >= 0 && !spaces[i].Outside(r.Cwd)
}

// ref is a job of the store as the router knows it; false for one outside every space, and for a record that the router would
// refuse: a program of the agents' user can write one so long that the router takes no list of this device any more.
func (h *Host) ref(j contract.Job, spaces []contract.LocalSpace, now time.Time) (contract.JobRef, bool) {
	space, cwd, ok := agentstate.LinkedOf(rootsOf(spaces), j.Cwd)
	r := contract.JobRef{JobID: j.JobID, SpaceID: space, Cwd: cwd, StartedAt: j.StartedAt, Name: j.Name, Tests: j.Tests,
		Failed: j.Failed, Lost: j.State == contract.JobLost}
	if !ok || !inside(spaces, r) {
		return contract.JobRef{}, false
	}
	if j.SessionID != nil && !slices.ContainsFunc(spaces, func(s contract.LocalSpace) bool { return s.Kept != nil && s.Kept.Private(*j.SessionID, nil) }) {
		r.SessionID = *j.SessionID // of one that is private the router hears nothing, whichever folder it works in now
	}
	if j.Total > 0 {
		r.Done, r.Total = &j.Done, &j.Total
	}
	if j.State == contract.JobRunning {
		if j.Quiet(now) {
			r.QuietSince = &j.WorkedAt
		}
		if j.StopAsked != nil {
			r.StoppedBy = j.StopAsked.By
		}
	} else {
		at := store.EndedAt(j)
		r.EndedAt = &at
		if j.End != nil {
			r.StoppedBy = j.End.StoppedBy
		}
	}
	if r.Cwd != "" && !lfsync.ValidPath(r.Cwd) || r.SessionID != "" && !sessionID.MatchString(r.SessionID) || r.StoppedBy != "" && !slices.Contains(contract.JobStoppers, r.StoppedBy) {
		return contract.JobRef{}, false
	}
	if h.Starts == nil {
		return r, true
	}
	if s, ok := h.Starts.Of(j.JobID); ok {
		r.From, r.Notes, r.Results = &s.From, s.Notes, s.Results
		if r.EndedAt != nil {
			r.Behind = s.Behind
		}
		if s.EndSeq > 0 && r.EndedAt != nil {
			r.EndSeq, r.Databases = &s.EndSeq, s.Databases
		}
	}
	return r, true
}

// keepCounts leaves a count as the list had it while nothing else of its job moved and it moved by less than one percent: a
// message, and a row in the router, for each step of a long job would use up a day.
func keepCounts(old, next []contract.JobRef) {
	for i, r := range next {
		k := slices.IndexFunc(old, func(o contract.JobRef) bool { return o.JobID == r.JobID })
		if k < 0 || r.Total == nil || old[k].Total == nil || store.Percent(*r.Done, *r.Total) != store.Percent(*old[k].Done, *old[k].Total) {
			continue
		}
		if r.Done, r.Total = old[k].Done, old[k].Total; reflect.DeepEqual(r, old[k]) {
			next[i] = r
		}
	}
}

// tellEnds sends a job.ended for each job that ended, before the list that names its end. The router takes one only for a job
// that it knows from a list, so for the others the list goes first. untold: some are left.
func (h *Host) tellEnds(ctx context.Context, jobs []contract.Job, list []contract.JobRef) (wait time.Duration, untold bool) {
	ctx, cancel := context.WithTimeout(ctx, askLimit)
	defer cancel()
	away := false
	for _, r := range list {
		if r.EndedAt == nil {
			continue
		}
		at := slices.IndexFunc(jobs, func(j contract.Job) bool { return j.JobID == r.JobID })
		h.mu.Lock()
		h.told[r.JobID] = h.told[r.JobID] || at >= 0 && jobs[at].SeenBy(router).End
		told := h.told[r.JobID]
		since, named := h.named[r.JobID]
		h.mu.Unlock()
		if told {
			continue
		}
		left := scan - h.o.Clock.Now().Sub(since) // the list was only on its way when it was asked for
		switch {
		case !named || away:
		case left > 0:
			wait = max(wait, left)
		default:
			done, err := h.tell(ctx, r, at >= 0)
			if done {
				continue
			}
			if away = err != nil; ctx.Err() != nil { // too many for one look
				away, wait = true, scan
			}
		}
		untold = true
	}
	return wait, untold
}

// tell sends the end of one job. done: nothing is left to do for it. An error is the router's: it is away.
func (h *Host) tell(ctx context.Context, r contract.JobRef, stored bool) (done bool, away error) {
	var end contract.JobKeptEnd
	if stored {
		out, err := h.Store.Read(ctx, r.JobID, contract.JobRead{Max: contract.JobEndKeepBytes})
		if err != nil { // an output that nobody can read holds up no other end
			return contract.IsCode(err, contract.CodeNotFound), nil
		}
		end = contract.JobKeptEnd{From: out.From, Size: out.Size, Text: out.Text}
	} else {
		text, _ := h.Starts.Said(ctx, r.JobID, 0)
		end.Text = h.masked(r, text, contract.JobEndKeepBytes)
	}
	s, err := signed.Sign(h.o.Book, contract.PurposeJobs, contract.ReportText{At: h.o.Clock.Now().UnixMilli(), Jobs: []contract.JobRef{r}, End: &end})
	if err != nil { // no key now: the end goes out once there is one
		return false, err
	}
	if err := h.o.Tell(ctx, &contract.JobEndedSignedMsg{JobID: r.JobID, Signed: s}); err != nil {
		var said *contract.Error
		if !errors.As(err, &said) || said.Retryable {
			return false, err
		}
		h.o.Log.Info("the router does not take the end of a job", "jobId", r.JobID, "code", string(said.Code))
	} else if stored { // on a full disk the next daemon sends it once more
		_ = h.Store.Seen(ctx, r.JobID, router, contract.JobSeen{UpTo: end.Size, End: true})
	}
	h.mu.Lock()
	h.told[r.JobID] = true
	h.mu.Unlock()
	return true, nil
}

// List is DeviceRuntimeStatus.Jobs: nil until the store was read once, empty when there is no job. The caller sends it to the
// router at once.
func (h *Host) List() []contract.JobRef {
	spaces := h.o.Spaces()
	h.mu.Lock()
	defer h.mu.Unlock()
	now, list := h.o.Clock.Now(), slices.Clone(h.list)
	list = slices.DeleteFunc(list, func(r contract.JobRef) bool { return !inside(spaces, r) }) // kept on one computer since the last look
	for _, r := range list {
		if _, ok := h.named[r.JobID]; !ok {
			h.named[r.JobID] = now
		}
	}
	// A list goes out only over a connection, so the ends that wait can go too.
	if h.untold || h.list != nil && !maps.Equal(rootsOf(spaces), rootsOf(h.spaces)) {
		wake(h.poke)
	}
	return list
}

// Look waits until the first look at the store is over, also when it failed. Whoever names what runs calls it before Runs, or
// right behind a start he names nothing.
func (h *Host) Look() {
	select {
	case <-h.looked:
	case <-time.After(askLimit):
	}
}

// Jobs are all jobs of the store at the last look, also those outside every space; known is false before the first.
func (h *Host) Jobs() (jobs []contract.Job, known bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.jobs, h.list != nil
}

// Runs are those of the Jobs that ran at the last look.
func (h *Host) Runs() (runs []contract.Job, known bool) {
	jobs, known := h.Jobs()
	for _, j := range jobs {
		if j.State == contract.JobRunning {
			runs = append(runs, j)
		}
	}
	return runs, known
}

// Busy reports whether a job runs or a start waits, and also that nobody knows it yet.
func (h *Host) Busy() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.busy || h.list == nil
}

// LastWords sends what the router should have before this device cannot be asked any more, a sleep or a stop: the ends that
// it has not heard of. It returns when they are there, when the router is away, or when ctx ends. It waits for no job.
func (h *Host) LastWords(ctx context.Context) {
	for {
		h.mu.Lock()
		some := h.busy || h.untold
		h.mu.Unlock()
		if !some {
			return
		}
		wait, err := h.turn(ctx, true)
		if err != nil || wait == 0 || pause(ctx, wait) != nil {
			return
		}
	}
}

// Say starts LastWords, for at most limit, and does not wait for them. Whoever ends the connection calls Said before. A nil Host
// says nothing.
func (h *Host) Say(limit time.Duration) {
	if h == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), min(limit, askLimit))
	h.mu.Lock()
	h.saying = ctx.Done()
	h.mu.Unlock()
	go func() {
		defer cancel()
		h.LastWords(ctx)
	}()
}

// Said waits until the last Say is over, or its time.
func (h *Host) Said() {
	if h == nil {
		return
	}
	h.mu.Lock()
	done := h.saying
	h.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Behind are the power events of p for the engine: at a sleep and at a shutdown the last words start before it hears of it,
// and the computer goes on only once they are out. limit is how long they may take.
func (h *Host) Behind(p contract.PowerEvents, limit time.Duration) contract.PowerEvents {
	return behind{p, h, limit}
}

type behind struct {
	contract.PowerEvents
	h     *Host
	limit time.Duration
}

func (b behind) Subscribe(fn func(contract.PowerEvent)) (cancel func()) {
	return b.PowerEvents.Subscribe(func(ev contract.PowerEvent) {
		if ev.Kind == contract.PowerWillSleep || ev.Kind == contract.PowerWillShutdown {
			b.h.Say(b.limit)
			if allow := ev.Allow; allow != nil {
				ev.Allow = func() {
					b.h.Said()
					allow()
				}
			}
		}
		fn(ev)
	})
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
