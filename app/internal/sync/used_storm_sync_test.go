//go:build darwin || linux

package sync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Two computers and a server with the whole folder, and sixty steps of people, programs, restarts, cut lines, an expired feed and a
// full disk between them. Whatever their order: no content goes that nobody took away, the server has the hub's tree, whole, with all
// that git keeps in it, a restart at rest changes nothing, and it never sends a delete of what it was never given. One part in four has
// a third computer in the place of the server.
//
// LUNAFOLD_TEST_STORM is how long it looks for a seed that fails (2m), LUNAFOLD_TEST_SEED the first seed. A failure prints
// its seed and the shortest list of steps that still fails.
func TestServerProjectsStorm(t *testing.T) { projectsStorm(t, true) }

// TestServerProjectsListStorm is the same with a server that holds only the projects that are used on it (contracts/server-projects.md):
// it has the hub's tree cut by its list, and no record of anything else. No server has a list at the launch (D-1369), so only the
// nightly run plays it, with LUNAFOLD_TEST_LIST_STORM=1.
func TestServerProjectsListStorm(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_LIST_STORM") == "" {
		t.Skip("LUNAFOLD_TEST_LIST_STORM is not set: no server has a list of projects at the launch")
	}
	projectsStorm(t, false)
}

func projectsStorm(t *testing.T, whole bool) {
	long, seed := 2*time.Minute, uint64(1)
	if testing.Short() {
		long = 20 * time.Second
	}
	if d, err := time.ParseDuration(os.Getenv("LUNAFOLD_TEST_STORM")); err == nil {
		long = d
	}
	if n, err := strconv.ParseUint(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 64); err == nil {
		seed = n
	}
	real := diskFree
	diskFree = func(l *localFS) (int64, error) {
		if free, ok := stormDisks.Load(l.root); ok && free.(*atomic.Int64).Load() >= 0 {
			return free.(*atomic.Int64).Load(), nil
		}
		return real(l)
	}
	t.Cleanup(func() { diskFree = real })

	end := time.Now().Add(long)
	var next, done, used, joined, out atomic.Int64
	var failed atomic.Bool
	t.Cleanup(func() {
		t.Logf("%d seeds from %d on: %d projects came by Use, %d folders joined by themselves, %d stayed on the server",
			done.Load(), seed, used.Load(), joined.Load(), out.Load())
	})
	for worker := range min(8, runtime.GOMAXPROCS(0)) {
		t.Run(fmt.Sprint("part ", worker), func(t *testing.T) {
			t.Parallel()
			for i := next.Add(1) - 1; i == 0 || time.Now().Before(end) && !failed.Load(); i = next.Add(1) - 1 {
				at := seed + uint64(i)
				how := stormHow{whole: whole, computer: whole && worker%4 == 3}
				w := serverStorm(t, at, how, nil)
				done.Add(1)
				used.Add(int64(w.used))
				joined.Add(int64(w.joined))
				out.Add(int64(w.out))
				if len(w.wrong) > 0 && !failed.Swap(true) { // the first one is enough to read
					steps, wrong := shortest(t, at, w)
					t.Fatalf("LUNAFOLD_TEST_SEED=%d breaks a promise (%+v):\n- %s\nThe shortest list of steps that still fails:\n%s", at, how,
						strings.Join(wrong, "\n- "), stepList(steps))
				}
			}
		})
	}
}

// stormDisks is the free space of a server's folder in a storm (*atomic.Int64, below 0 the disk's own), by its root.
var stormDisks gosync.Map

const stormSteps = 60

// stormHow is what the third device of a storm is: a server with the whole folder or with a list, or one more computer.
type stormHow struct{ whole, computer bool }

// act is one step, complete in itself: the same list of them is the same storm.
type act struct {
	who  int // 0 and 1 are computers, 2 is the server
	what string
	a, b string
	n    int
}

func (a act) String() string {
	return strings.TrimRight(fmt.Sprintf("%-3s %-8s %q %q #%d", [...]string{"Ada", "Bob", "srv"}[a.who], a.what, a.a, a.b, a.n), " ")
}

func stepList(steps []act) string {
	var b strings.Builder
	for i, a := range steps {
		fmt.Fprintf(&b, "%3d %s\n", i+1, a)
	}
	return b.String()
}

// shortest leaves out steps as long as the storm still fails, for a minute.
func shortest(t *testing.T, seed uint64, w *world) ([]act, []string) {
	steps, wrong := w.steps, w.wrong
	end := time.Now().Add(time.Minute)
	for size := len(steps) / 2; size > 0; size /= 2 {
		for i := 0; i < len(steps) && time.Now().Before(end); {
			less := slices.Delete(slices.Clone(steps), i, min(i+size, len(steps)))
			if s := serverStorm(t, seed, w.how, less); len(s.wrong) > 0 {
				steps, wrong = less, s.wrong
			} else {
				i += size
			}
		}
	}
	return steps, wrong
}

// stormTB keeps a failure of the harness inside of one storm, so that a shorter one can be tried.
type stormTB struct {
	testing.TB
	dir     string
	n       atomic.Int64
	cleanup []func()
}

type stormFailed string

func (t *stormTB) Helper()           {}
func (t *stormTB) Cleanup(fn func()) { t.cleanup = append(t.cleanup, fn) }
func (t *stormTB) Fatal(args ...any) { panic(stormFailed(fmt.Sprint(args...))) }
func (t *stormTB) Fatalf(format string, args ...any) {
	panic(stormFailed(fmt.Sprintf(format, args...)))
}
func (t *stormTB) Errorf(format string, args ...any) { t.Fatalf(format, args...) }
func (t *stormTB) TempDir() string {
	dir := filepath.Join(t.dir, fmt.Sprint(t.n.Add(1)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// stormClock is the clock of all devices. It goes ahead at rest, so that nobody waits for what git may hold for a minute.
type stormClock struct{ ahead atomic.Int64 }

func (c *stormClock) NewTicker(d time.Duration) contract.Ticker {
	return contract.SystemClock.NewTicker(d)
}
func (c *stormClock) Now() time.Time { return time.Now().Add(time.Duration(c.ahead.Load())) }
func (c *stormClock) NewTimer(d time.Duration) contract.Timer {
	return contract.SystemClock.NewTimer(d)
}

// world is one storm.
type world struct {
	how   stormHow
	t     *stormTB
	c     *cluster
	r     *rand.Rand
	devs  [3]*device
	srv   *stormLine
	n     int // the last number of a content
	free  atomic.Int64
	clock stormClock

	steps []act

	must   map[string]bool   // the contents that no step took away
	gone   map[string]bool   // those that one did
	commit map[string]string // the commits, and who made them
	roots  map[string]string // of each commit the first one of its repository
	moved  map[string]bool   // the first commits of repositories that a step moved: what another device commits meanwhile stays at the old place, as files of git without a repository
	razed  map[string]bool   // the first commits of repositories that a step took away: another device can commit there meanwhile
	took   [][2]string       // what the server moved, from where to where: while it stays out there, the old one stays in the hub
	over   []string          // where something new came at such an old place
	put    []string          // where the computers moved, cloned or checked out something
	fresh  []string          // where the server did
	asked  map[string]int64  // the hub's head when the server asked for a name
	left   []string          // the repositories that were moved or deleted, by their old places
	twins  map[string]bool   // contents that a device had below one of two names that differ in case only
	apart  map[string]bool   // contents and branches that the server made at a place that is not on its list
	kept   map[string]string // contents that a step took away in what stays out, and where: the hub has them as long as that is there

	ended map[[2]string]stormEnd // the contents that a step took from a path where every device had the same, by both
	twice map[string]bool        // the paths that a step changed while another device had something else there: two edits can meet

	mu     gosync.Mutex
	wrong  []string
	inHub  map[string]bool // contents that the hub had at some time
	known  map[string]bool // paths that the server was given, or sent itself
	seen   map[string]bool // entries of the server's list so far
	last   []string        // the server's list
	engine *engine         // the server's, also while it stops
	using  string          // the folder of the Use that runs; "-" when none does

	used, joined, out int
}

func (w *world) bad(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := fmt.Sprintf(format, args...); !slices.Contains(w.wrong, s) && len(w.wrong) < 12 {
		w.wrong = append(w.wrong, s)
	}
}

// serverStorm runs one: steps of its own by the seed, or the given ones on the tree of that seed.
func serverStorm(t *testing.T, seed uint64, how stormHow, steps []act) (w *world) {
	dir, err := os.MkdirTemp(t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	tb := &stormTB{TB: t, dir: dir}
	if !how.whole {
		withoutBook(tb, "a server with a list of projects")
	}
	w = &world{how: how, t: tb, c: newCluster(tb), r: rand.New(rand.NewPCG(seed, 1050)), must: map[string]bool{}, gone: map[string]bool{},
		commit: map[string]string{}, roots: map[string]string{}, razed: map[string]bool{}, moved: map[string]bool{}, apart: map[string]bool{}, twins: map[string]bool{}, asked: map[string]int64{}, kept: map[string]string{}, ended: map[[2]string]stormEnd{}, twice: map[string]bool{}, inHub: map[string]bool{}, known: map[string]bool{}, seen: map[string]bool{}, using: "-"}
	w.free.Store(-1)
	defer func() {
		if why := recover(); why != nil {
			failed, ok := why.(stormFailed)
			if !ok {
				panic(why)
			}
			w.bad("%s", failed)
		}
		for _, fn := range slices.Backward(tb.cleanup) {
			func() {
				defer func() { _ = recover() }()
				fn()
			}()
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	}()
	for i, name := range []string{"Ada", "Bob", "Srv"} {
		w.devs[i] = w.device(name, i == 2)
	}
	w.plant()
	for i := 0; len(w.wrong) == 0 && (steps == nil && i < stormSteps || i < len(steps)); i++ {
		var a act
		if steps == nil {
			a = w.next()
		} else {
			a = steps[i]
		}
		w.steps = append(w.steps, a)
		w.do(a)
	}
	if len(w.wrong) == 0 {
		w.rest()
		w.look()
	}
	if how.whole && len(w.wrong) == 0 { // the server's program ends and begins again: that changes nothing
		head := w.c.base.Head(testNS)
		w.devs[2].stop()
		w.start(w.devs[2])
		w.rest()
		w.look()
		if now := w.c.base.Head(testNS); now != head {
			w.bad("a restart at rest sent something: the hub was at %d, and is at %d", head, now)
		}
	}
	return w
}

func (w *world) device(name string, server bool) *device {
	kind := contract.DeviceLaptop
	if server && !w.how.computer {
		kind = contract.DeviceMachine
	}
	d := &device{t: w.t, c: w.c, id: "dev_" + strings.ToLower(name), name: name, kind: kind, stateDir: filepath.Join(w.t.TempDir(), "state"),
		cfg: deviceConfig{debounce: 20 * time.Millisecond, rescan: time.Hour, rules: allowLists{}}}
	d.root = filepath.Join(w.t.TempDir(), name)
	if err := errors.Join(os.Mkdir(d.root, 0o755), os.Mkdir(d.stateDir, 0o700)); err != nil {
		w.t.Fatal(err)
	}
	w.c.mu.Lock()
	w.c.kinds[d.id] = kind
	w.c.mu.Unlock()
	d.st = &testStorage{Storage: w.c.base.As(d.id, name), c: w.c, id: d.id}
	d.st.onCommitted = func(req contract.CommitRequest, _ contract.CommitResult) { w.sent(req) }
	d.router = fakes.NewRouter()
	d.router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: d.id, DeviceName: name, Kind: kind, ServerTime: time.Now().UnixMilli(),
		Spaces: []contract.Space{{SpaceID: testNS, Name: "test", CaseInsensitive: true}}})
	if server {
		w.srv = &stormLine{testStorage: d.st, w: w}
		stormDisks.Store(d.root, &w.free)
		w.t.Cleanup(func() { stormDisks.Delete(d.root) })
	}
	w.start(d)
	w.t.Cleanup(d.stop)
	return d
}

// start is device.start, for a server that keeps a list.
func (w *world) start(d *device) {
	var storage contract.Storage = d.st
	if d.st == w.srv.of() {
		storage = w.srv
	}
	opts := Options{FileSyncDebounce: d.cfg.debounce, FullRescanInterval: d.cfg.rescan, NoWatcher: true, gitAsStored: true}
	if os.Getenv("LUNAFOLD_SYNC_TEST_LOG") != "" {
		opts.Logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})).With("device", d.name)
	}
	s, err := NewWithOptions(contract.SyncDeps{Storage: storage, Router: d.router, Clock: &w.clock, Role: d.kind,
		Book:     w.c.book(d.id, d.name, d.kind),
		StateDir: d.stateDir, Rules: d.cfg.rules, OnlyUsed: !w.how.whole && d.kind == contract.DeviceMachine,
		Settings: func() contract.Settings { return contract.Settings{} },
		Spaces:   func() []contract.LocalSpace { return []contract.LocalSpace{d.localSpace()} }},
		opts)
	if err != nil {
		w.t.Fatal(err)
	}
	d.s, d.stopped = s, false // before its first round, whose requests are looked at
	if err := s.Start(context.Background(), []contract.LocalSpace{d.localSpace()}, contract.PathProfile{}); err != nil {
		w.t.Fatal(err)
	}
	_ = s.Rescan(testCtx(w.t), testNS)
}

// ---- The server's line ----

// stormLine is the server's way to the hub. It notes what the server is given, and breaks when it is told to.
type stormLine struct {
	*testStorage
	w          *world
	loseCommit atomic.Bool
	feedFrom   atomic.Int64 // the oldest change that the hub's feed still has
	cutAt      atomic.Int64 // the request that fails, counted down
	full       atomic.Bool
	blobAt     atomic.Int64 // the content at which atBlob is told, counted down
	atBlob     chan struct{}
}

// of is the storage of the server; nil before there is one.
func (l *stormLine) of() *testStorage {
	if l == nil {
		return nil
	}
	return l.testStorage
}

func (l *stormLine) cut() error {
	if l.cutAt.Load() > 0 && l.cutAt.Add(-1) == 0 {
		return contract.NewError(contract.CodeUnavailable, "the line is cut")
	}
	return nil
}

func (l *stormLine) given(within []string, p string, folder bool) {
	if l.w.how.whole {
		if within != nil {
			l.w.bad("a server with the whole folder asked for %q only", within)
		}
	} else if within == nil {
		l.w.bad("the server asked for the whole folder, and was given %s", p)
	} else if !contract.NewWithin(within, true).Has(p, folder) {
		l.w.bad("the server was given %s with the list %q", p, within)
	}
	l.w.mu.Lock()
	l.w.known[p] = true
	l.w.mu.Unlock()
}

func (l *stormLine) Index(ctx context.Context, ns string, o contract.IndexOptions) (contract.IndexPage, error) {
	if err := l.cut(); err != nil {
		return contract.IndexPage{}, err
	}
	l.w.mu.Lock()
	for _, p := range o.Within {
		if name, git := strings.CutSuffix(p, "/.git"); git { // the question for a name (inHub), not the list itself
			l.w.asked[strings.ToLower(name)] = l.w.c.base.Head(ns)
		}
	}
	l.w.mu.Unlock()
	page, err := l.testStorage.Index(ctx, ns, o)
	for _, e := range page.Entries {
		l.given(o.Within, e.Path, e.Kind == contract.EntryDir)
	}
	return page, err
}

func (l *stormLine) Changes(ctx context.Context, ns string, since int64, o contract.ChangesOptions) (contract.ChangesPage, error) {
	if err := l.cut(); err != nil {
		return contract.ChangesPage{}, err
	}
	if head := l.w.c.base.Head(ns); since < head && since+1 < l.feedFrom.Load() { // as the hub: for as long as it is that far behind
		return contract.ChangesPage{}, contract.NewError(contract.CodeFeedExpired, "the feed begins later")
	}
	page, err := l.testStorage.Changes(ctx, ns, since, o)
	for _, rec := range page.Changes {
		for _, it := range rec.Items {
			l.given(o.Within, it.Path, it.Entry == nil || it.Entry.Kind == contract.EntryDir)
			if it.MovedFrom != nil {
				l.given(o.Within, *it.MovedFrom, true)
			}
			if it.Entry == nil {
				l.w.mu.Lock()
				maps.DeleteFunc(l.w.known, func(p string, _ bool) bool { return inOrAt(p, it.Path) })
				l.w.mu.Unlock()
			}
		}
	}
	return page, err
}

func (l *stormLine) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	if l.blobAt.Load() > 0 && l.blobAt.Add(-1) == 0 {
		close(l.atBlob)
		<-ctx.Done() // the server stops here
		return nil, ctx.Err()
	}
	if l.full.Load() && toDisk() {
		return nil, &os.PathError{Op: "write", Path: "tmp", Err: syscall.ENOSPC} // as from the disk that the content goes to
	}
	if err := l.cut(); err != nil {
		return nil, err
	}
	return l.testStorage.GetBlob(ctx, sha, r)
}

// toDisk reports whether the content that is asked for goes to a file: one that is only read needs no room on the disk.
func toDisk() bool {
	at := make([]uintptr, 32)
	for frames := runtime.CallersFrames(at[:runtime.Callers(2, at)]); ; {
		f, more := frames.Next()
		if strings.Contains(f.Function, "writeTemp") || !more {
			return more
		}
	}
}

func (l *stormLine) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	w := l.w
	if err := l.cut(); err != nil {
		return contract.CommitResult{}, err
	}
	list, before := w.list(), w.hub()
	w.lookAtList(before)
	inside := contract.NewWithin(list, true)
	atOrBelow := func(p string) bool {
		return slices.ContainsFunc(list, func(at string) bool { return at == "" || inOrAt(strings.ToLower(p), strings.ToLower(at)) })
	}
	for _, ch := range req.Changes {
		from := ""
		switch ch.Op {
		case contract.OpDelete:
			from = ch.Path
		case contract.OpMove:
			from = ch.From
		}
		if ch.MovedFrom != "" && !atOrBelow(ch.MovedFrom) {
			w.bad("the server says that %s moved, with the list %q", ch.MovedFrom, list)
		}
		if from != "" && !atOrBelow(from) {
			w.bad("the server sends the delete of %s with the list %q", from, list)
		}
		if ch.Op != contract.OpDelete && !inside.Has(ch.Path, true) {
			w.bad("the server sends %s with the list %q", ch.Path, list)
		}
		if from != "" {
			w.notes(from, before, atOrBelow)
		}
	}
	res, err := l.testStorage.Commit(ctx, ns, req)
	if err != nil {
		return res, err
	}
	after := w.hub()
	w.mu.Lock()
	var took []string
	// The computers may commit in the same moment, so only what this commit names is looked at.
	named := func(p string) bool {
		return slices.ContainsFunc(req.Changes, func(ch contract.Change) bool {
			return ch.Op == contract.OpDelete && inOrAt(p, ch.Path) || ch.From != "" && inOrAt(p, ch.From) || ch.MovedFrom != "" && inOrAt(p, ch.MovedFrom)
		})
	}
	for p := range before {
		if _, there := after[p]; !there && !w.known[p] && named(p) {
			took = append(took, p)
		}
	}
	for p := range after {
		if _, there := before[p]; !there {
			w.known[p] = true
		}
	}
	w.mu.Unlock()
	if slices.Sort(took); len(took) > 0 {
		w.bad("the server's commit took %q from the hub, which it was never given: %+v", took, req.Changes)
	}
	if l.loseCommit.Swap(false) {
		return contract.CommitResult{}, contract.NewError(contract.CodeUnavailable, "the answer is lost")
	}
	return res, nil
}

var stormNotes = regexp.MustCompile(`^(.*/)?\.git/worktrees/[^/]+`)

// notes looks at a delete of git's notes of a worktree: its folder has to be on the server's list.
func (w *world) notes(p string, before map[string]contract.Entry, atOrBelow func(string) bool) {
	at := stormNotes.FindString(p)
	if at == "" || at != p && at+"/gitdir" != p {
		return
	}
	if g, _, _ := gitDirOf(at); !w.devs[2].exists(g + "/HEAD") {
		return // the whole repository went from there
	}
	gitdir, ok := before[at+"/gitdir"]
	if !ok {
		return
	}
	said := strings.TrimSuffix(strings.TrimSpace(w.text(gitdir)), "/.git")
	if !strings.HasPrefix(said, "/") {
		said = filepath.Join(w.devs[2].root, at, said)
	}
	for _, d := range w.devs {
		if rel, ok := strings.CutPrefix(said, d.root+"/"); ok && !atOrBelow(rel) {
			w.bad("the server deletes git's notes of the worktree %s, which is not there", rel)
		}
	}
}

// lookAtList looks at each new entry of the server's list: only Use brings a name that the hub has already.
func (w *world) lookAtList(hub map[string]contract.Entry) {
	if w.how.whole {
		return
	}
	list := w.list()
	w.mu.Lock()
	using := w.using
	var fresh []string
	for _, p := range list {
		if !w.seen[p] {
			w.seen[p] = true
			fresh = append(fresh, p)
		}
	}
	maps.DeleteFunc(w.seen, func(p string, _ bool) bool { return !slices.Contains(list, p) })
	w.mu.Unlock()
	for i, p := range list {
		for _, q := range list[i+1:] {
			if inOrAt(q, p) || inOrAt(p, q) || p == "" {
				w.bad("the server's list has %q and %q", p, q)
			}
		}
	}
	for _, p := range fresh {
		en, there := hub[p]
		for q, e := range hub {
			if !there && strings.EqualFold(p, q) {
				en, there = e, true
			}
		}
		if using != "-" && (inOrAt(using, p) || inOrAt(p, using) || p == "") {
			w.used++
			continue
		}
		w.joined++
		w.mu.Lock()
		asked, ok := w.asked[strings.ToLower(p)]
		w.mu.Unlock()
		if ok && en.Version > asked {
			continue // it came after the question
		}
		if there && en.Kind != contract.EntryFile && using == "-" { // Use brings the repository of a worktree, too
			w.bad("%q joined the server's list by itself, and the hub has it already", p)
		}
	}
}

// list is the list as the server's status says it. A server that stops has no status any more, and it still sends then.
func (w *world) list() []string {
	if w.how.whole {
		return []string{""}
	}
	srv := w.devs[2].s
	status, e := srv.Status(), srv.engine(testNS)
	w.mu.Lock()
	defer w.mu.Unlock()
	if e != nil {
		w.engine = e
	}
	if len(status) > 0 {
		w.last = status[0].Projects
	} else if w.engine != nil {
		w.last = w.engine.within()
	}
	return w.last
}

// ---- What there is ----

// hub is the hub's tree.
func (w *world) hub() map[string]contract.Entry {
	out := map[string]contract.Entry{}
	for o := (contract.IndexOptions{}); ; {
		page, err := w.c.base.Index(context.Background(), testNS, o)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, e := range page.Entries {
			out[e.Path] = e
		}
		if page.NextCursor == nil {
			return out
		}
		o.Cursor = *page.NextCursor
	}
}

func (w *world) text(e contract.Entry) string {
	var b strings.Builder
	for _, ch := range e.Chunks {
		data, _ := w.c.base.Blob(ch.SHA256)
		b.Write(data)
	}
	return b.String()
}

// inOrAt reports a path at or below a folder; everything is below the linked one.
func inOrAt(p, folder string) bool {
	return folder == "" || p == folder || strings.HasPrefix(p, folder+"/")
}

var stormMark = regexp.MustCompile(`tok-\d+-`)

// sent notes the contents that a commit brought into the hub.
func (w *world) sent(req contract.CommitRequest) {
	for _, ch := range req.Changes {
		if ch.Op != contract.OpPut || len(ch.Chunks) != 1 || inGit(ch.Path) {
			continue
		}
		data, _ := w.c.base.Blob(ch.Chunks[0].SHA256)
		if m := stormMark.FindString(string(data)); m != "" {
			w.mu.Lock()
			w.inHub[m] = true
			w.mu.Unlock()
		}
	}
}

// ignoredName is a path that the rule files of a storm leave out.
func ignoredName(p string) bool {
	return strings.Contains("/"+p+"/", "/out/") || strings.Contains("/"+p+"/", "/node_modules/") || strings.HasSuffix(p, ".log")
}

// stormTree is what is on a device's disk outside of git's own folders: the folders, the repositories and the files.
type stormTree struct {
	dirs, repos []string
	files       map[string]string // by path, their contents
}

func (d *device) stormLook() stormTree {
	out := stormTree{files: map[string]string{}}
	_ = filepath.WalkDir(d.root, func(at string, de fs.DirEntry, err error) error {
		p, _ := filepath.Rel(d.root, at)
		switch {
		case err != nil || p == ".":
			if _, no := os.Lstat(d.abs(".git")); p == "." && no == nil {
				out.repos = append(out.repos, "")
			}
		case de.Name() == ".git":
			out.repos = append(out.repos, parentOf(p))
			if de.IsDir() {
				return fs.SkipDir
			}
		case de.IsDir():
			out.dirs = append(out.dirs, p)
		default:
			out.files[p], _ = d.read(p)
		}
		return nil
	})
	return out
}

// syncs reports whether something at or below at is not left out.
func (t stormTree) syncs(at string) bool {
	return slices.ContainsFunc(slices.Concat(t.repos, slices.Collect(maps.Keys(t.files))), func(p string) bool {
		return inOrAt(p, at) && !ignoredName(p)
	})
}

// marks are the contents in a tree whose loss would be one.
func (t stormTree) marks() map[string][]string {
	out := map[string][]string{}
	for p, text := range t.files {
		if m := stormMark.FindString(text); m != "" && !ignoredName(p) {
			out[m] = append(out[m], p)
		}
	}
	return out
}

// ---- The steps ----

func (w *world) content() string { w.n++; return fmt.Sprintf("tok-%d-\n", w.n) }

const stormRules = "out/\n*.log\n# "

// plant makes the first tree on Ada's computer: some of everything that a linked folder can hold.
func (w *world) plant() {
	ada := w.devs[0]
	some := func(one int) bool { return w.r.IntN(one) > 0 }
	put := func(p, text string) { ada.write(p, text) }
	repo := func(p string) {
		w.do(act{0, "repo", p, "", w.r.IntN(1 << 20)})
		put(p+"/src/main.txt", w.content())
		if some(2) {
			put(p+"/out/built.txt", w.content())
		}
	}
	put(".gitignore", stormRules+w.content())
	put("readme.txt", w.content())
	for _, p := range []string{"work/api", "work/lib", "play/game", "solo", "play/deep/tool"} {
		if some(5) {
			repo(p)
		}
	}
	if some(2) {
		repo("work/api/plugins/ext") // a repository in another one
	}
	if some(2) {
		put("work/.gitignore", stormRules+w.content())
		put("work/.lunafoldignore", "*.log\n# "+w.content())
	}
	if some(2) {
		put("work/api/.gitignore", stormRules+w.content())
	}
	put("work/todo.txt", w.content())
	put("notes/ideas.txt", w.content())
	put("notes/more/deep.txt", w.content())
	put("play/scores.log", w.content())
	if ada.exists("work/api/.git") && some(3) {
		w.do(act{0, "worktree", "work/api", "work/api-fix", 1})
		w.do(act{0, "worktree", "work/api", "work/api/trees/in", 2})
	}
	if ada.exists("solo/.git") && ada.exists("work/lib/.git") && some(3) {
		_, _ = ada.tryGit("solo", "-c", "protocol.file.allow=always", "submodule", "add", "-q", ada.abs("work/lib"), "vendor/lib")
		_, _ = ada.tryGit("solo", "commit", "-q", "-m", "a submodule")
	}
	for m := range ada.stormLook().marks() {
		w.must[m] = true
	}
	w.do(act{0, "flush", "", "", 0})
	w.do(act{1, "apply", "", "", 0})
	if err := w.devs[2].s.Rescan(testCtx(w.t), testNS); err != nil {
		w.bad("the first look of an empty server: %v", err)
	}
	if w.how.whole { // it has everything after its first look
		for p, e := range w.hub() {
			w.same(w.devs[2], p, e)
		}
	} else if left := w.devs[2].names("."); len(slices.DeleteFunc(left, func(n string) bool { return n == ".gitignore" || n == ".lunafoldignore" })) > 0 {
		w.bad("a new server got %q", left)
	}
}

func pick[T any](r *rand.Rand, of []T) (one T) {
	if len(of) > 0 {
		one = of[r.IntN(len(of))]
	}
	return one
}

// next makes up a step from what is there now.
func (w *world) next() act {
	r := w.r
	who := []int{0, 0, 1, 1, 2, 2, 2, 2, 2}[r.IntN(9)]
	d := w.devs[who]
	here := d.stormLook()
	usual := func(p string) bool {
		return !ignoredName(p) && !strings.Contains(p, ".git/") && !strings.Contains(p, tmpPrefix)
	}
	dirs := slices.DeleteFunc(slices.Clone(here.dirs), func(p string) bool { return !usual(p) })
	repos := slices.DeleteFunc(slices.Clone(here.repos), func(p string) bool { return p == "" })
	files := slices.DeleteFunc(slices.Sorted(maps.Keys(here.files)), func(p string) bool { return !usual(p) })
	var others []string // folders that the hub has, most of them unknown to the server
	for p, e := range w.hub() {
		if e.Kind == contract.EntryDir && !strings.Contains("/"+p+"/", "/.git/") && usual(p) {
			others = append(others, p)
		}
	}
	slices.Sort(others)
	// place is a name for something new: a free one, one that is taken here, or one that only others have.
	place := func() string {
		names := []string{"api", "lib", "game", "solo", "runs", "new", "tool", "todo.txt", "notes", "extra"}
		p := joinPath(pick(r, []string{"", "", "work", "work", "play", "play/deep", "runs", pick(r, dirs)}), pick(r, names))
		if r.IntN(3) == 0 && len(others) > 0 {
			p = pick(r, others)
		}
		if who == 2 && r.IntN(6) == 0 {
			p = joinPath(parentOf(p), capital(baseOf(p))) // another spelling of a name that the owner may have
		}
		return p
	}
	w.n++
	a := act{who: who, n: w.n}
	is := func(what, p, q string) act { a.what, a.a, a.b = what, p, q; return a }
	// A job takes a project to a name that only the owner has, goes on in what stays out, and starts anew where that was.
	if k, out := r.IntN(100), w.staysOut(); who == 2 && k < 8 && len(repos) > 0 {
		if to := slices.DeleteFunc(others, d.exists); len(to) > 0 {
			return is("move", pick(r, repos), pick(r, to))
		}
	} else if who == 2 && k < 30 && len(out) > 0 {
		at := pick(r, out)
		in := slices.DeleteFunc(slices.Clone(files), func(p string) bool { return !inOrAt(p, at) })
		var old []string
		for _, m := range w.took {
			if inOrAt(m[1], at) {
				old = append(old, m[0])
			}
		}
		switch {
		case k < 20 && len(in) > 0:
			return is("write", pick(r, in), "")
		case k < 23 && len(in) > 0:
			return is("delete", pick(r, in), "")
		case k < 26 && len(old) > 0:
			return is("write", joinPath(pick(r, old), pick(r, []string{"a.txt", "b.txt", "new/c.txt"})), "")
		case k < 28 && len(old) > 0:
			return is("repo", pick(r, old), "")
		}
	}
	switch k := r.IntN(100); {
	case k < 15:
		return is("flush", "", "")
	case k < 24:
		return is("apply", "", "")
	case k < 27:
		return is("scan", "", "")
	case k < 31:
		return is("restart", "", "")
	case k < 40:
		return is("write", joinPath(pick(r, append(dirs, "")), pick(r, []string{"a.txt", "b.txt", "new/c.txt", "out/x.txt", "runs/r1/log.txt"})), "")
	case k < 45 && len(files) > 0:
		return is("write", pick(r, files), "")
	case k < 49 && len(files) > 0:
		return is("delete", pick(r, files), "")
	case k < 53 && len(dirs) > 0:
		return is("delete", pick(r, dirs), "")
	case k < 60 && len(dirs) > 0:
		return is("move", pick(r, dirs), place())
	case k < 63 && len(files) > 0:
		return is("move", pick(r, files), place())
	case k < 66 && len(repos) > 0:
		return is("move", pick(r, repos), place())
	case k < 68:
		return is("mkdir", place(), "")
	case k < 71:
		return is("repo", place(), "")
	case k < 75 && len(repos) > 0:
		return is("commit", pick(r, repos), "")
	case k < 77 && len(repos) > 0:
		return is("branch", pick(r, repos), "")
	case k < 79 && len(repos) > 0:
		return is("worktree", pick(r, repos), place())
	case k < 82 && len(repos) > 0:
		return is("clone", pick(r, repos), place())
	case k < 84 && len(repos) > 0:
		return is("gc", pick(r, repos), "")
	case k < 86 && len(repos) > 0:
		return is("prune", pick(r, repos), "")
	}
	a.who = 2
	switch k := r.IntN(12); {
	case k < 5:
		return is("use", pick(r, append(others, "gone/for/good")), "")
	case k < 7:
		a.n = 1 + r.IntN(12)
		return is("use, cut", pick(r, append(others, "solo")), "")
	case k < 8:
		return is("lost", "", "")
	case k < 9:
		a.n = 1 + r.IntN(6)
		return is("cut", "", "")
	case k < 10:
		return is("feed", "", "")
	case k < 11:
		return is("full", "", "")
	}
	return is("room", "", "")
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// do does one step. What cannot be done, such as in a list from which steps were left out, is no step.
func (w *world) do(a act) {
	d := w.devs[a.who]
	switch a.what {
	case "flush":
		_, err := d.s.Flush(testCtx(w.t), testNS)
		w.may(a, err)
	case "apply":
		_, err := d.s.Apply(testCtx(w.t), testNS)
		w.may(a, err)
	case "scan":
		w.may(a, d.s.Rescan(testCtx(w.t), testNS))
	case "restart":
		d.stop()
		w.start(d)
	case "lost":
		w.srv.loseCommit.Store(true)
	case "cut":
		w.srv.cutAt.Store(int64(a.n))
	case "feed":
		w.srv.feedFrom.Store(w.c.base.Head(testNS) + 3) // so the next changes are not in it either
	case "full":
		w.srv.full.Store(true)
		w.free.Store(0)
	case "room":
		w.srv.full.Store(false)
		w.free.Store(-1)
	case "use":
		w.use(a.a)
	case "use, cut":
		w.useCut(a)
	default:
		w.change(d, a)
		return
	}
	if a.who == 2 {
		w.lookAtList(w.hub())
	}
}

// may looks at the error of a step: those of a cut line and a full disk, and of what waits for the owner.
func (w *world) may(a act, err error) {
	for _, code := range []contract.ErrorCode{contract.CodeUnavailable, contract.CodeInsufficientStorage, contract.CodeMassDeleteGuard,
		contract.CodeCaseConflict} { // the last until the next round: a folder came under another spelling
		if contract.IsCode(err, code) {
			return
		}
	}
	// Two devices moved the same repository in one moment: a device with the whole folder says this too, and goes on in the next
	// round. Or the last thing in a server's folder went. rest wants to see that.
	if err != nil && !errors.Is(err, errRootMissing) && !strings.Contains(err.Error(), "a commit kept failing") {
		w.bad("%s: %v", a, err)
	}
}

// change is a step on a disk.
func (w *world) change(d *device, a act) {
	before := d.stormLook()
	repos, had := before.repos, before.marks()
	held := map[string]bool{} // what the server knows to stay out
	if files, _ := d.s.Unsent(testNS); a.who == 2 {
		for _, f := range files {
			held[f.Path] = f.Held
		}
	}
	// takes notes that the step took m away. In what stays out on the server it did not: the hub has it as long as that is there.
	takes := func(m string) {
		w.mu.Lock()
		kept := w.must[m] && w.inHub[m] && len(had[m]) > 0 && !slices.ContainsFunc(had[m], func(p string) bool { return !held[p] })
		w.mu.Unlock()
		if kept {
			w.kept[m] = had[m][0]
			return
		}
		w.gone[m] = true
		delete(w.must, m)
	}
	for m, at := range w.kept {
		if a.who == 2 && (a.what == "delete" || a.what == "move") && inOrAt(at, a.a) {
			delete(w.kept, m)
			w.gone[m] = true
			delete(w.must, m)
		}
	}
	if a.who == 2 {
		out := w.staysOut()
		defer func() { // a folder with nothing left in it that syncs stays out no longer
			tree := d.stormLook()
			for m, at := range w.kept {
				if slices.ContainsFunc(out, func(o string) bool { return inOrAt(at, o) && !tree.syncs(o) }) {
					delete(w.kept, m)
					w.gone[m] = true
					delete(w.must, m)
				}
			}
		}()
	}
	if touched := map[string]map[string]bool{"delete": w.razed, "move": w.moved}[a.what]; touched != nil {
		for _, o := range w.devs { // not all of it may be here yet, not even its .git
			for _, r := range o.stormLook().repos {
				if inOrAt(r, a.a) && d.exists(a.a) {
					w.left = append(w.left, r)
					for _, id := range w.commitsIn(o, r) {
						touched[w.roots[id]] = true
					}
				}
			}
		}
	}
	apart := a.who == 2 && !contract.NewWithin(w.list(), true).Has(a.a, false)
	mark := fmt.Sprintf("tok-%d-\n", a.n)
	if w.how.whole {
		others, seen := w.others(d)
		defer func() { w.trace(a, d, before, d.stormLook(), others, seen) }()
	}
	try := func(dir string, args ...string) bool {
		_, err := d.tryGit(dir, args...)
		return err == nil
	}
	made := func(dir string) {
		if _, err := d.tryGit(dir, "rev-list", "--objects", "--quiet", "HEAD"); err != nil {
			return // the repository has not come whole yet: Use has said so, and no job works in it
		}
		id, err := d.tryGit(dir, "rev-parse", "HEAD")
		if root, gone := d.tryGit(dir, "rev-list", "--max-parents=0", "HEAD"); err == nil && gone == nil { // a delete can come in this moment
			w.commit[id], w.roots[id] = a.String(), root
			// What another device's late change leaves at the old place of a repository is none: a commit there has no parent.
			git, _ := d.tryGit(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
			if at, err := filepath.Rel(d.root, filepath.Dir(git)); err == nil && slices.Contains(w.left, at) {
				w.moved[w.roots[id]] = true
			}
		}
	}
	isRepo := func(p string) bool { return slices.Contains(repos, p) }
	hub := w.hub()
	listed := a.who != 2 || contract.NewWithin(w.list(), true).Has(cmp.Or(a.b, a.a), false)
	// Where the hub has a repository, a worktree is no step, nor the other way: a computer keeps the rules in its .git for the
	// owner to look at (state.md §10.1), and holds the change of the one into the other.
	other := func(p string, repo bool) bool {
		en, there := hub[p+"/.git"]
		return there && repo != (en.Kind == contract.EntryDir) && listed
	}
	// Two of these that two devices make with one name before either has the other's stay apart for good, or wait for the owner, also on
	// two computers: a file, a repository (or a folder with one in it) and a worktree. So do two repositories whose names differ in
	// case only.
	const file, repo, tree = "", "repository", "worktree"
	kind := func(o *device, p string) string {
		st, err := os.Lstat(o.abs(p + "/.git"))
		switch {
		case err != nil:
			return file
		case st.IsDir():
			return repo
		}
		return tree
	}
	clash := func(p, what string) bool {
		git := what != file || slices.ContainsFunc(repos, func(r string) bool { return inOrAt(r, a.a) })
		for q := range hub {
			if (a.who < 2 || w.how.whole) && q != p && strings.EqualFold(q, p) {
				return true
			}
		}
		if en, there := hub[p]; there && (en.Kind == contract.EntryFile || !listed) {
			return git && en.Kind == contract.EntryFile
		}
		return slices.ContainsFunc(w.devs[:], func(o *device) bool {
			beside, _ := os.ReadDir(filepath.Dir(o.abs(p)))
			if o != d && slices.ContainsFunc(beside, func(de fs.DirEntry) bool { return de.Name() != baseOf(p) && strings.EqualFold(de.Name(), baseOf(p)) }) {
				return true
			}
			st, err := os.Lstat(o.abs(p))
			if one, no := os.Lstat(d.abs(a.a)); o != d && err == nil && st.IsDir() && (a.what == "write" || no == nil && one.Mode().IsRegular()) &&
				slices.ContainsFunc(o.stormLook().repos, func(r string) bool { return inOrAt(r, p) }) {
				return true // a file for a folder with a repository in it
			}
			for up := parentOf(p); o != d && what != file && up != ""; up = parentOf(up) {
				if st, err := os.Lstat(o.abs(up)); err == nil && !st.IsDir() {
					return true // and the other way round
				}
			}
			is := kind(o, p)
			return o != d && err == nil && (st.Mode().IsRegular() && git || is != file && is != what)
		})
	}
	// over notes that something new takes a place that a program on the server had emptied before.
	over := func(at string) {
		if a.who == 2 && slices.ContainsFunc(w.took, func(m [2]string) bool { return inOrAt(m[0], at) || inOrAt(at, m[0]) }) {
			w.over = append(w.over, at)
		}
	}
	parent := func(p string) bool { return os.MkdirAll(filepath.Dir(d.abs(p)), 0o755) == nil }
	switch a.what {
	case "write":
		if st, err := os.Lstat(d.abs(a.a)); !clash(a.a, file) && parent(a.a) && (err != nil || st.Mode().IsRegular()) {
			if base := baseOf(a.a); base == ".gitignore" || base == ".lunafoldignore" {
				mark = stormRules + mark
			}
			if a.n%2 == 0 {
				_ = os.WriteFile(d.abs(a.a), []byte(mark), 0o644)
			} else if anew := d.root + " new"; os.WriteFile(anew, []byte(mark), 0o644) == nil { // as git and most editors do it
				_ = os.Rename(anew, d.abs(a.a))
			}
			over(a.a)
		}
	case "mkdir":
		_ = os.MkdirAll(d.abs(a.a), 0o755)
	case "delete":
		// The last thing in the folder is not deleted: a folder that is suddenly empty waits for the owner (state.md §9).
		if in, _ := os.ReadDir(d.root); len(in) > 1 || strings.Contains(a.a, "/") {
			// In one step, with what comes in the same moment: Use may still be at work in there.
			if bin := (&device{root: d.root + " deleted"}); os.MkdirAll(bin.root, 0o755) == nil && os.Rename(d.abs(a.a), bin.abs("it")) == nil {
				goes := slices.Collect(maps.Keys(bin.stormLook().marks()))
				w.mu.Lock()
				for p, e := range hub { // and what the server knows of in a folder, and has not written yet
					if a.who == 2 && w.known[p] && inOrAt(p, a.a) && !inGit(p) {
						goes = append(goes, stormMark.FindString(w.text(e)))
					}
				}
				w.mu.Unlock()
				for _, m := range goes {
					takes(m)
				}
				_ = os.RemoveAll(bin.root)
			}
		}
	case "move":
		if to := d.abs(a.b); d.exists(a.a) && !inOrAt(a.b, a.a) && parent(a.b) {
			if st, err := os.Stat(to); err == nil && st.IsDir() && !strings.EqualFold(a.a, a.b) {
				to = filepath.Join(to, baseOf(a.a)) // as mv does
			}
			at, _ := filepath.Rel(d.root, to)
			// Known limit: a round sends the delete of the old place before the new one. When the same thing goes on from there onto a
			// taken name between the two, it is here and in the hub's history only. So the round ends first.
			if a.who == 2 && slices.ContainsFunc(w.fresh, func(p string) bool { return inOrAt(p, a.a) || inOrAt(a.a, p) }) {
				for range 3 { // the line may be cut
					_, _ = d.s.Flush(testCtx(w.t), testNS)
				}
			}
			git, no := os.Stat(d.abs(a.a + "/.git"))
			if _, err := os.Lstat(to); (err != nil || strings.EqualFold(a.a, a.b)) && (no != nil || !other(at, git.IsDir())) && !clash(at, kind(d, a.a)) {
				if moved := os.Rename(d.abs(a.a), to) == nil; moved && a.who < 2 {
					w.put = append(w.put, at)
				} else if moved {
					w.fresh = append(w.fresh, at)
					over(at)
					for i, was := range w.took {
						if inOrAt(was[1], a.a) {
							w.took[i][1] = at + was[1][len(a.a):]
							w.took = append(w.took, [2]string{was[1], w.took[i][1]}) // the place in between was sent too
						} else if inOrAt(a.a, was[1]) { // out of a folder that moved before
							w.took = append(w.took, [2]string{was[0] + a.a[len(was[1]):], at})
						}
					}
					w.took = append(w.took, [2]string{a.a, at})
				}
			}
		}
	case "repo":
		if !isRepo(a.a) && !other(a.a, true) && !clash(a.a, repo) && os.MkdirAll(d.abs(a.a), 0o755) == nil && try(a.a, "init", "-q", "-b", "main") {
			_ = os.WriteFile(d.abs(a.a+"/first.txt"), []byte(mark), 0o644)
			if try(a.a, "add", "-A") && try(a.a, "commit", "-q", "-m", "first") {
				made(a.a)
			}
		}
	case "commit":
		if isRepo(a.a) && os.WriteFile(d.abs(fmt.Sprintf("%s/c%d.txt", a.a, a.n)), []byte(mark), 0o644) == nil &&
			try(a.a, "add", "-A") && try(a.a, "commit", "-q", "-m", "more") {
			made(a.a)
		}
	case "branch":
		if name := fmt.Sprintf("branch-%d-", a.n); isRepo(a.a) && try(a.a, "branch", name) && apart {
			w.apart[name] = true
		}
	case "worktree":
		if isRepo(a.a) && !d.exists(a.b) && !other(a.b, false) && !clash(a.b, tree) && parent(a.b) {
			args := []string{"worktree", "add", "-q", "-b", fmt.Sprintf("tree-%d-", a.n), d.abs(a.b)}
			if a.n%2 == 0 || !try(a.a, append([]string{"-c", "worktree.useRelativePaths=true"}, args...)...) {
				try(a.a, args...) // the way of the git before 2.48, too: the path of this device
			}
			if a.who < 2 {
				w.put = append(w.put, a.b)
			}
		}
	case "clone":
		if isRepo(a.a) && !d.exists(a.b) && !inOrAt(a.b, a.a) && !other(a.b, true) && !clash(a.b, repo) && parent(a.b) {
			if try("", "clone", "-q", "--no-hardlinks", d.abs(a.a), d.abs(a.b)); a.who < 2 {
				w.put = append(w.put, a.b)
			}
		}
	case "gc":
		if isRepo(a.a) {
			try(a.a, "gc", "-q")
		}
	case "prune":
		if isRepo(a.a) {
			try(a.a, "worktree", "prune", "--expire=now")
			// On a server of its own, git sees no folder of a computer: the notes that name one go, too.
			all, _ := os.ReadDir(d.abs(a.a + "/.git/worktrees"))
			for _, de := range all {
				notes := a.a + "/.git/worktrees/" + de.Name()
				if at, _ := d.read(notes + "/gitdir"); a.who == 2 && filepath.IsAbs(at) && !strings.HasPrefix(at, d.root+"/") {
					_ = os.RemoveAll(d.abs(notes))
				}
			}
		}
	default:
		w.t.Fatalf("no step %q", a.what)
	}
	now := d.stormLook()
	has := now.marks()
	// Of two names that differ in case only, a disk that keeps them apart can have both. The space has one, and what is in the other
	// one is left out without a word, also on a device with the whole folder (state.md §5.3).
	names := map[string]string{}
	for _, p := range slices.Concat(now.dirs, slices.Sorted(maps.Keys(now.files))) {
		first, there := names[strings.ToLower(p)]
		if names[strings.ToLower(p)] = p; !there {
			continue
		}
		for m, at := range has {
			if slices.ContainsFunc(at, func(q string) bool { return inOrAt(q, p) || inOrAt(q, first) }) {
				w.twins[m] = true
			}
		}
		for _, repo := range now.repos {
			if inOrAt(repo, p) || inOrAt(repo, first) {
				for _, id := range w.commitsIn(d, repo) {
					w.moved[w.roots[id]] = true
				}
			}
		}
	}
	for m := range had {
		if len(has[m]) < len(had[m]) { // a clone has it twice, and another step may take the other one
			takes(m)
		}
	}
	for m := range has {
		if had[m] == nil && !w.gone[m] {
			w.must[m] = true
			w.mu.Lock()
			came := w.inHub[m] // from a computer in the same moment
			w.mu.Unlock()
			if apart && !came {
				w.apart[m] = true
			}
		}
	}
}

// commitsIn are the commits of the storm that a repository on a device has.
func (w *world) commitsIn(d *device, repo string) (have []string) {
	ids := slices.Sorted(maps.Keys(w.commit))
	if len(ids) == 0 {
		return nil
	}
	cmd := exec.Command(gitProgram(), "cat-file", "--batch-check=%(objectname) %(objecttype)")
	cmd.Dir, cmd.Stdin = d.abs(repo), strings.NewReader(strings.Join(ids, "\n"))
	said, _ := cmd.Output()
	for line := range strings.Lines(string(said)) {
		if id, ok := strings.CutSuffix(strings.TrimSpace(line), " commit"); ok {
			have = append(have, id)
		}
	}
	return have
}

// heldRef reports whether the server says of the ref at p that its repository lacks the commit (commit_missing), while every device has that
// commit in a branch of another one: the server moved a project while its disk was full, and a part of it stayed at the old place.
func (w *world) heldRef(p string) bool {
	if !slices.ContainsFunc(w.devs[2].warnings(contract.WarnInvalidName), func(n contract.Warning) bool {
		return n.Details["path"] == p && n.Details["rule"] == ruleNoCommit
	}) {
		return false
	}
	id, _ := w.devs[2].read(p)
	return !slices.ContainsFunc(w.devs[:], func(d *device) bool { return !d.inABranch(strings.TrimSpace(id)) })
}

// inABranch reports whether a ref of a repository of d leads to the commit id. That of a submodule is one of its own, whose files can be gone.
func (d *device) inABranch(id string) (found bool) {
	_ = filepath.WalkDir(d.root, func(at string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() && de.Name() == "HEAD" {
			g := filepath.Dir(at)
			out, err := d.tryGit("", "--git-dir="+g, "--work-tree="+g, "for-each-ref", "--contains="+id)
			found = found || err == nil && out != ""
		}
		return nil
	})
	return found
}

// place is what a tree has at p: a file with its content, a folder, or the file that is where a folder of p would be; "" for nothing.
func (t stormTree) place(p string) string {
	if slices.Contains(t.dirs, p) {
		return p + "/"
	}
	for q := p; q != ""; q = parentOf(q) {
		if text, there := t.files[q]; there {
			return q + "\n" + text
		}
	}
	return ""
}

// others tells what d changes on top of, by path: the content that every other device and the hub have there. ok is false when they do not
// have the same, or d has not heard of the hub's version: what d does there now can meet an edit of another device. So it can when another
// one put the very same file there in a step of its own that nobody heard of yet: two that move one folder to the same place. And so can a
// file that d puts where a folder is or was, when d has not heard of something in there. seen is the last commit that d has.
func (w *world) others(d *device) (at func(p string, file bool) (mark string, ok bool), seen int64) {
	entries, hub := w.hub(), stormTree{files: map[string]string{}}
	for p, e := range entries {
		switch {
		case inGit(p) || baseOf(p) == ".git":
		case e.Kind == contract.EntryDir:
			hub.dirs = append(hub.dirs, p)
		default:
			hub.files[p] = w.text(e)
		}
	}
	trees, unheard := []stormTree{}, map[string]bool{}
	for _, o := range w.devs {
		if o == d {
			continue
		}
		tree := o.stormLook()
		trees = append(trees, tree)
		o.onEngine(func(_ context.Context, e *engine) error {
			for p := range tree.files {
				if r := e.recs[p]; r == nil || r.Version != entries[p].Version {
					unheard[p] = true
				}
			}
			return nil
		})
	}
	heard := map[string]int64{}
	d.onEngine(func(_ context.Context, e *engine) error {
		for p, r := range e.recs {
			heard[p] = r.Version
		}
		seen = e.appliedSeq()
		return nil
	})
	return func(p string, file bool) (string, bool) {
		for up := p; up != ""; up = parentOf(up) {
			if e := entries[up]; unheard[up] || heard[up] != e.Version && (up == p || e.Kind == contract.EntryFile) {
				return "", false
			}
		}
		for q, e := range entries {
			if file && isUnder(q, p) && heard[q] != e.Version {
				return "", false
			}
		}
		if slices.ContainsFunc(trees, func(t stormTree) bool { return t.place(p) != hub.place(p) }) {
			return "", false
		}
		return stormMark.FindString(hub.files[p]), true
	}, seen
}

// stormEnd is a step that took a content away from a path: top is what it deleted or moved, by whose step it was, and seen the last commit
// that this device had then.
type stormEnd struct {
	step, top, by string
	seen          int64
}

// wrote are the folders that a device wrote, by the hub's history.
func (w *world) wrote() (folders []stormFolder) {
	for since, head := int64(0), w.c.base.Head(testNS); since < head; {
		page, err := w.c.base.Changes(context.Background(), testNS, since, contract.ChangesOptions{})
		if err != nil || page.NextSince <= since {
			w.t.Fatalf("the hub's history ends at %d of %d: %v", since, head, err)
		}
		for _, rec := range page.Changes {
			for _, it := range rec.Items {
				if it.Entry != nil && it.Entry.Kind == contract.EntryDir {
					folders = append(folders, stormFolder{it.Path, rec.DeviceID, rec.Seq})
				}
			}
		}
		since = page.NextSince
	}
	return folders
}

// trace notes what step a did to the files of d, on top of what others and seen say.
func (w *world) trace(a act, d *device, before, now stormTree, others func(string, bool) (string, bool), seen int64) {
	for _, tree := range []stormTree{before, now} {
		for _, p := range slices.Concat(tree.dirs, slices.Collect(maps.Keys(tree.files))) {
			of := inOrAt(p, a.a) || inOrAt(p, a.b) && (a.b != "" || a.what == "move") || inOrAt(a.a, p) || inOrAt(a.b, p) // the folders around it too
			if !of || before.place(p) == now.place(p) || ignoredName(p) {
				continue
			}
			_, file := now.files[p]
			mark, ok := others(p, file)
			if !ok || originalOf(p) != "" { // a copy that a step took along is no new one
				w.twice[p] = true
			}
			delete(w.ended, [2]string{stormMark.FindString(now.files[p]), p})
			for _, m := range []string{mark, stormMark.FindString(before.files[p])} {
				if ok && m != "" && !strings.Contains(now.files[p], m) {
					w.ended[[2]string{m, p}] = stormEnd{a.String(), a.a, d.id, seen}
				}
			}
		}
	}
}

func (w *world) setUsing(folder string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.using = folder
}

// use is a job that starts in a folder. When Use says that the project is there, all of it is.
func (w *world) use(folder string) {
	srv := w.devs[2]
	if w.how.whole {
		w.begins(folder)
		return
	}
	had, before, hub := w.list(), srv.stormLook(), w.hub()
	w.setUsing(folder)
	err := srv.s.Use(testCtx(w.t), testNS, folder)
	w.lookAtList(hub)
	w.setUsing("-")
	list := w.list()
	covered := func(list []string) bool {
		return slices.ContainsFunc(list, func(p string) bool { return p == "" || inOrAt(strings.ToLower(folder), strings.ToLower(p)) })
	}
	switch {
	case err == nil:
		if !covered(list) {
			w.bad("Use(%q) says yes, and the list is %q", folder, list)
		}
		// What it had before may be changed or gone by a program there, and the computers send meanwhile.
		inside, old := contract.NewWithin(list, true), contract.NewWithin(had, true)
		for p, e := range w.hub() {
			if inOrAt(p, folder) && hub[p].Version == e.Version && !old.Has(p, true) && inside.Has(p, e.Kind == contract.EntryDir) && !srv.exists(p) && !ignoredName(p) && !w.leadsOut(srv, p, e) {
				w.bad("Use(%q) says yes, and %s is not there", folder, p)
			}
		}
	case contract.IsCode(err, contract.CodeInsufficientStorage) && !covered(list):
		// The server's next round can begin before this look, and bring what its list has, through a file of Lunafold's own. A loose
		// file can join before the refusal, and then it is kept beside the owner's of that name.
		inside, own := contract.NewWithin(slices.Concat(had, list), true), slices.Collect(maps.Values(before.files))
		for p, text := range srv.stormLook().files {
			_, was := before.files[p]
			passing := IsTemp(baseOf(p)) && (parentOf(p) == "" || slices.Contains(before.dirs, parentOf(p)))
			if !was && !passing && !inside.Has(p, false) && !slices.Contains(own, text) {
				w.bad("Use(%q) found no room and wrote %s", folder, p)
			}
		}
	case contract.IsCode(err, contract.CodeNotFound):
		// Use sends what a program did there first, and that can be the folder's own delete.
		// The computers change the hub meanwhile. A file is no folder of that name.
		if hub[folder].Kind == contract.EntryDir && w.hub()[folder].Kind == contract.EntryDir && w.srv.cutAt.Load() == 0 {
			w.bad("Use(%q) does not find what the hub has: %v", folder, err)
		}
	case contract.IsCode(err, contract.CodeAlreadyExists): // it names what stays out: a worktree comes with its repository only
		out := w.staysOut()
		for _, r := range before.repos { // or a repository that a program made where it had taken the project away
			if slices.ContainsFunc(w.took, func(m [2]string) bool { return inOrAt(r, m[0]) }) {
				out = append(out, r, r+"/.git")
			}
		}
		if !slices.ContainsFunc(out, func(p string) bool { return strings.Contains(err.Error(), "its own "+p+".") }) {
			w.bad("Use(%q) says that something of the server's own is there, and it does not stay out: %v", folder, err)
		}
	case errors.Is(err, errRootMissing): // the last thing there went, and that waits for the owner
	default:
		var ce *contract.Error
		if !errors.As(err, &ce) || !ce.Retryable && !contract.IsCode(err, contract.CodeInsufficientStorage) && !contract.IsCode(err, contract.CodeTooLarge) {
			w.bad("Use(%q): %v", folder, err)
		}
	}
}

// begins is a job that starts in a folder of a server with the whole one: when nothing of the folder waits there, all of it is there.
func (w *world) begins(folder string) {
	srv, hub, head := w.devs[2], w.hub(), w.c.base.Head(testNS)
	_, err := srv.s.Apply(testCtx(w.t), testNS)
	w.may(act{2, "use", folder, "", 0}, err)
	seq, holds := srv.s.AppliedIn(testNS, folder)
	if refused, _ := srv.s.RefusedIn(testNS, folder); err != nil || holds != "" || seq < head || refused != "" {
		return
	}
	pending := srv.s.PendingPaths(testNS) // what a program there deleted goes up first
	for p, e := range w.hub() {
		if hub[p].Version != e.Version || !inOrAt(p, folder) || srv.exists(p) || slices.ContainsFunc(pending, func(q string) bool { return inOrAt(p, q) }) {
			continue
		}
		srv.onEngine(func(_ context.Context, e *engine) error {
			if r := e.recs[p]; r.remote() && !r.observed() { // it was never here: nobody deleted it here
				defer w.same(srv, p, hub[p])
			}
			return nil
		})
	}
}

// useCut ends the server's program at a content of a project that comes, and starts it again.
func (w *world) useCut(a act) {
	srv := w.devs[2]
	w.setUsing(a.a)
	w.srv.atBlob = make(chan struct{})
	w.srv.blobAt.Store(int64(a.n))
	done := make(chan struct{})
	ctx := testCtx(w.t)
	go func() {
		defer close(done)
		if w.how.whole {
			_, _ = srv.s.Apply(ctx, testNS)
		} else {
			_ = srv.s.Use(ctx, testNS, a.a)
		}
	}()
	select {
	case <-w.srv.atBlob:
	case <-done:
	}
	w.srv.blobAt.Store(0)
	_ = w.list() // nobody can ask it any more while it stops, and it still sends then
	srv.stop()
	<-done
	w.start(srv)
	w.lookAtList(w.hub())
	w.setUsing("-")
}

// staysOut is what the server says that it keeps to itself.
func (w *world) staysOut() (out []string) {
	for _, m := range w.devs[2].warnings(contract.WarnStaysOnServer) {
		p, _ := m.Details["path"].(string)
		out = append(out, p)
	}
	return out
}

// ---- At rest ----

// rest lets every device send and take all that there is, with the line, the disk and the feed as they should be.
func (w *world) rest() {
	w.srv.full.Store(false)
	w.srv.cutAt.Store(0)
	w.srv.loseCommit.Store(false)
	w.free.Store(-1)
	calm, waited := 0, false
	var errs []string
	for pass, end := 0, time.Now().Add(30*time.Second); calm < 3; pass++ {
		if pass > 60 && time.Now().After(end) { // a busy computer makes few rounds in that time
			w.bad("the devices do not come to rest: %q", errs)
			return
		}
		head := w.c.base.Head(testNS)
		errs = nil
		for _, g := range w.c.base.Guards() {
			if g.State != contract.GuardPending {
				continue
			}
			conf, err := w.c.base.ResolveGuard(g.ConfirmationID, true)
			for _, d := range w.devs {
				if err == nil {
					d.s.OnGuardResolved(contract.GuardResolvedMsg{ConfirmationID: conf.ConfirmationID, Namespace: testNS, Decision: string(contract.GuardConfirmed)})
				}
			}
		}
		for _, d := range w.devs {
			// Nobody can take what is held below a path that is a file by now, or a worktree where this device still has a repository, on a
			// computer with the whole folder neither.
			reviews := slices.DeleteFunc(d.s.Reviews(testNS), func(r ReviewItem) bool {
				if d.repoHere(r.Path, w.hub()[r.Path]) {
					return true
				}
				for p := parentOf(r.Path); p != ""; p = parentOf(p) {
					if st, err := os.Lstat(d.abs(p)); err == nil && !st.IsDir() {
						return true
					}
				}
				return false
			})
			for _, r := range reviews {
				if err := d.s.AcceptReview(testCtx(w.t), testNS, r.Path); err != nil {
					errs = append(errs, fmt.Sprintf("%s does not take the rules of %s: %v", d.name, r.Path, err))
				}
			}
			if _, err := d.s.Flush(testCtx(w.t), testNS); err != nil {
				errs = append(errs, d.name+" flush: "+err.Error())
				if errors.Is(err, errRootMissing) { // the last thing in it went, and the owner says that this is so (state.md §9)
					_ = d.s.Rescan(testCtx(w.t), testNS)
				}
			}
			if _, err := d.s.Apply(testCtx(w.t), testNS); err != nil {
				errs = append(errs, d.name+" apply: "+err.Error())
			}
			pending := d.s.PendingPaths(testNS)
			hub := w.hub()
			kept := len(pending) > 0 && !slices.ContainsFunc(pending, func(p string) bool {
				g, _, git := gitDirOf(p)
				return !d.keptLocal(p) && !(git && d.repoHere(g, hub[g]))
			})
			if st := d.s.Status()[0]; st.PendingUploads+st.PendingDownloads > 0 && !kept || len(reviews) > 0 {
				errs = append(errs, fmt.Sprintf("%s: %d to send, %d to take, %q wait, %+v to look at", d.name, st.PendingUploads, st.PendingDownloads, pending, reviews))
			}
		}
		if calm++; len(errs) > 0 || w.c.base.Head(testNS) != head {
			if calm = 0; pass > 4 {
				w.clock.ahead.Add(int64(contract.GitLockMaxWaitMs/4) * int64(time.Millisecond))
			}
		}
		if calm == 3 && !waited { // a rule file that went counts for as long as git may take to write it again (steady)
			calm, waited = 0, true
			w.clock.ahead.Add(int64(contract.GitLockMaxWaitMs+1) * int64(time.Millisecond))
		}
		// Longer than the debounce: what a rule file that just came lets go up is only looked at after it (state.md §10.1).
		time.Sleep(25 * time.Millisecond)
	}
	w.lookAtList(w.hub())
}

// look checks what holds when all are at rest.
func (w *world) look() {
	hub := w.hub()
	hubMarks := map[string][]string{}
	for p, e := range hub {
		if e.Kind != contract.EntryFile || inGit(p) {
			continue
		}
		if m := stormMark.FindString(w.text(e)); m != "" {
			hubMarks[m] = append(hubMarks[m], p)
		}
	}
	srv := w.devs[2]
	list := w.list()
	inside := contract.NewWithin(list, true)
	out := w.staysOut()
	if w.out += len(out); w.how.whole && len(out) > 0 {
		w.bad("a server with the whole folder keeps %q to itself", out)
	}
	isOut := func(p string) bool {
		return slices.ContainsFunc(out, func(at string) bool {
			if runtime.GOOS == "darwin" { // its disk takes both spellings for one name
				p, at = strings.ToLower(p), strings.ToLower(at)
			}
			return inOrAt(p, at)
		})
	}

	// rest reports what is left of a repository, or of git's notes of a worktree, that one device moved or deleted while another one
	// worked in it.
	rest := func(p string) bool {
		g, _, git := gitDirOf(p)
		file := func(p string) bool { return hub[p].Kind == contract.EntryFile }
		notes := worktreeNotes(p, func(dir string) bool { return file(dir + "/HEAD") })
		return git && (!file(g+"/HEAD") || p == g+"/worktrees" || slices.ContainsFunc(notes, func(n string) bool { return !file(n + "/gitdir") }))
	}

	// waits reports what stays as it is in the hub as long as something of it stays out: its old place with the folders around it,
	// one of them under another spelling with all that is in it, and in turn the old places of what moved there.
	var old []string
	below := func(p string) bool {
		return slices.ContainsFunc(old, func(from string) bool {
			for d := parentOf(from); d != ""; d = parentOf(d) {
				if len(p) >= len(d) && p[:len(d)] != d && inOrAt(strings.ToLower(p), strings.ToLower(d)) {
					return true
				}
			}
			return inOrAt(strings.ToLower(p), strings.ToLower(from))
		})
	}
	old = append(old, w.lost(isOut)...)
	for range w.took {
		for _, m := range w.took {
			if srv.exists(m[1]) && (isOut(m[1]) || below(m[1])) && !slices.Contains(old, m[0]) {
				old = append(old, m[0])
			}
			for _, o := range out { // or only a part of it, the rule file of a folder that the owner has too
				if from := m[0] + strings.TrimPrefix(o, m[1]); inOrAt(o, m[1]) && !slices.Contains(old, from) {
					old = append(old, from)
				}
			}
		}
	}
	waits := func(p string) bool {
		return below(p) || slices.ContainsFunc(old, func(from string) bool { return inOrAt(strings.ToLower(from), strings.ToLower(p)) })
	}

	// 1. No content goes that no step took away.
	trees := [3]stormTree{}
	for i, d := range w.devs {
		trees[i] = d.stormLook()
	}
	unsent := map[string]bool{}
	for _, d := range w.devs {
		files, _ := d.s.Unsent(testNS)
		for _, f := range files {
			unsent[d.name+":"+strings.TrimSuffix(f.Path, "/")] = true
			if at := strings.TrimSuffix(f.Path, "/"); f.Held && d == srv && !isOut(at) && !waits(at) && !w.heldRef(at) {
				w.bad("the server holds %s back and no warning says so", f.Path)
			}
		}
	}
	said := func(d *device, at string) bool {
		if d == srv && isRuleFile(at) && !inside.Has(at, false) {
			return true // it is for what joins in its folder, comes with that, and is not named alone
		}
		for p := at; p != ""; p = parentOf(p) {
			if unsent[d.name+":"+p] {
				return true
			}
		}
		return d.twin(at) || d.keptLocal(at)
	}
	// A file that stays out now, and at whose old place another one was put: the hub has that one there, or had it until it was deleted.
	replaced := func(p string) bool {
		return slices.ContainsFunc(w.took, func(m [2]string) bool {
			if !inOrAt(p, m[1]) || !isOut(p) {
				return false
			}
			was := m[0] + p[len(m[1]):]
			return hub[was].Kind == contract.EntryFile || slices.ContainsFunc(w.over, func(at string) bool { return inOrAt(was, at) })
		})
	}
	for _, m := range slices.Sorted(maps.Keys(w.must)) {
		if hubMarks[m] != nil || w.twins[m] || slices.ContainsFunc(trees[2].marks()[m], replaced) {
			continue
		}
		if at := w.kept[m]; at != "" && (!isOut(at) || replaced(at)) {
			continue
		}
		var at []string
		held, twin := false, false
		for i, d := range w.devs {
			for _, p := range trees[i].marks()[m] {
				at = append(at, d.name+":"+p)
				held, twin = held || said(d, p), twin || d.twin(p)
			}
		}
		switch {
		case twin:
		case w.inHub[m]:
			w.bad("%s was in the hub, nobody took it away, and it is gone there (it is at %q)", m, at)
		case !held:
			w.bad("%s never came to the hub, and no device says so (it is at %q)", m, at)
		}
	}

	// And what a step ended stays so, whoever did it: it is not there again, nor beside it in a copy that no two edits explain. Only a folder
	// that another device wrote again meanwhile is another one, and comes whole (D-382).
	wrote := w.wrote()
	for p, e := range hub {
		m, of := stormMark.FindString(w.text(e)), originalOf(p)
		if !w.how.whole || e.Kind != contract.EntryFile || inGit(p) || ignoredName(p) || w.twins[m] || of != "" && w.twice[p] {
			continue
		}
		// Known limit: a worktree that a program moves to where another one was gets its file .git as a copy, and nobody else wrote there.
		if baseOf(of) == ".git" {
			continue
		}
		if end := w.ended[[2]string{m, cmp.Or(of, p)}]; end.step != "" && !slices.ContainsFunc(wrote, func(f stormFolder) bool {
			return f.by != end.by && f.seq > end.seen && inOrAt(f.path, end.top) && inOrAt(p, f.path)
		}) {
			w.bad("%s is back at %s, and this step had ended it there: %s", m, p, end.step)
		}
		if of != "" && !slices.ContainsFunc(slices.Collect(maps.Keys(w.twice)), func(q string) bool { return inOrAt(q, of) || inOrAt(of, q) }) {
			w.bad("no two edits met at %s, and there is a copy: %s", of, p)
		}
	}

	// 2. Every commit is there with all that belongs to it.
	left := maps.Clone(w.commit)
	maps.DeleteFunc(left, func(id, _ string) bool { return w.razed[w.roots[id]] || w.moved[w.roots[id]] })
	for i, d := range w.devs {
		for _, r := range trees[i].repos {
			if i == 2 && !isOut(r) && !waits(r) && !d.twin(r) {
				continue // what is on the list has to be on the computers
			}
			for _, id := range w.commitsIn(d, r) {
				if _, err := d.tryGit(r, "rev-list", "--objects", "--quiet", id); err == nil {
					delete(left, id)
				}
			}
		}
	}
	for id, by := range left {
		w.bad("the commit %s is gone or not whole (made by: %s)", id[:8], by)
	}

	// 3. Every device has the hub's tree, the server the part of its list, and nothing else that syncs.
	for i, d := range w.devs {
		for p, e := range hub {
			if i == 2 && (!inside.Has(p, e.Kind == contract.EntryDir) || waits(p)) {
				continue // what stands in its place by now waits too
			}
			if rest(p) {
				continue
			}
			w.same(d, p, e)
		}
		for p := range trees[i].files {
			if _, there := hub[p]; !there && !ignoredName(p) && !said(d, p) {
				w.bad("%s has %s, the hub does not, and nothing says so", d.name, p)
			}
			// Known limit: rule files stay when something is left in their folder, for whatever joins there, and nothing takes them away or
			// names them when that goes or the folder moves.
			rules := isRuleFile(p)
			if i == 2 && !inside.Has(p, false) && !ignoredName(p) && !isOut(p) && !rules && !d.twin(p) {
				w.bad("the server has %s beside its list %q, and no warning says so", p, list)
			}
		}
	}

	// 4. The server has no record of anything else.
	e := srv.s.engine(testNS)
	if err := e.call(testCtx(w.t), func(context.Context) error {
		for p, rec := range e.recs {
			if !inside.Has(p, rec.Kind == contract.EntryDir) {
				w.bad("the server has a record of %s with the list %q", p, list)
			}
		}
		return nil
	}); err != nil {
		w.bad("%v", err)
	}

	// 5. Nothing of what stays out came into the project of the same name.
	mixed := func(p string) bool {
		return isOut(p) && !slices.ContainsFunc(w.put, func(to string) bool { return inOrAt(p, to) || inOrAt(to, p) })
	}
	marks := trees[2].marks()
	for m := range w.apart {
		if strings.HasPrefix(m, "tok-") {
			for _, p := range hubMarks[m] {
				if len(marks[m]) > 0 && mixed(p) {
					w.bad("%s is the server's own at %q, and the hub has it at %s", m, marks[m], p)
				}
			}
			continue
		}
		for p, en := range hub {
			if inGit(p) && mixed(p) && (strings.HasSuffix(p, "/"+m) || baseOf(p) == "packed-refs" && strings.Contains(w.text(en), m)) {
				w.bad("the branch %s is the server's own, and the hub has it: %s", m, p)
			}
		}
	}
}

// lost are the old places of what the server took into something that stays out and cannot find again: a program deleted it there, or it
// went on to a name of its own with nothing in it as it was. The hub keeps them as long as the thing around stays out (markOf).
func (w *world) lost(isOut func(string) bool) (old []string) {
	type found struct {
		path string
		st   localStat
	}
	srv, here := w.devs[2], map[uint64]found{}
	e := srv.s.engine(testNS)
	if err := e.call(testCtx(w.t), func(context.Context) error {
		_ = filepath.WalkDir(srv.root, func(at string, _ fs.DirEntry, _ error) error {
			p, _ := filepath.Rel(srv.root, at)
			if st, err := e.lstatPath(p); err == nil && p != "." && !isOut(p) {
				here[st.Ino] = found{p, st}
			}
			return nil
		})
		for p, rec := range e.recs {
			known, at := rec.Out == nil, here[rec.Local.Ino].path
			if !known && at == p && rec.Local.Ino != rec.Out.Ino {
				at = "" // a pull made the folder anew in its old place
			}
			for q, r := range e.recs {
				f := here[r.Local.Ino]
				known = known || at != "" && inOrAt(q, p) && r.Local.Kind != kindDir && f.st.sameFile(r.Local) && inOrAt(f.path, at)
			}
			if !known {
				old = append(old, p)
			}
		}
		return nil
	}); err != nil {
		w.bad("%v", err)
	}
	return old
}

// twin reports whether p is in one of two folders whose names differ only in case. A disk that keeps them apart can have both, and
// a device gives one of them another name, but not when it holds something that never syncs, as each repository does (state.md §5.3).
func (d *device) twin(p string) bool {
	for ; p != ""; p = parentOf(p) {
		same := func(n string) bool { return strings.EqualFold(n, baseOf(p)) }
		if names := d.names(cmp.Or(parentOf(p), ".")); len(slices.DeleteFunc(names, func(n string) bool { return !same(n) })) > 1 {
			return true
		}
	}
	return false
}

// keptLocal reports whether p is, or is in, a folder with files that git ignores where the hub has a file: the device says so.
func (d *device) keptLocal(p string) bool {
	return slices.ContainsFunc(d.warnings(contract.WarnUnsafePath), func(m contract.Warning) bool {
		at, _ := m.Details["path"].(string)
		return m.Details["rule"] == "kept_local" && at != "" && inOrAt(p, at)
	})
}

// repoHere reports the .git file of a worktree in the hub where d has a repository: it holds the one for the other (state.md §10.1).
func (d *device) repoHere(p string, e contract.Entry) bool {
	st, err := os.Lstat(d.abs(p))
	return baseOf(p) == ".git" && e.Kind == contract.EntryFile && err == nil && st.IsDir()
}

// same checks that a device has an entry of the hub.
func (w *world) same(d *device, p string, e contract.Entry) {
	if ignoredName(p) {
		return // in the hub from a time without its rule file (state.md §10.1)
	}
	if d.keptLocal(p) {
		return
	}
	st, err := os.Lstat(d.abs(p))
	switch {
	case w.leadsOut(d, p, e), d.repoHere(p, e), err != nil && w.packed(d, p, e):
	case err != nil:
		w.bad("%s does not have %s, which the hub has", d.name, p)
	case e.Kind == contract.EntryDir && !st.IsDir(), e.Kind == contract.EntryFile && !st.Mode().IsRegular():
		w.bad("%s has %s as %s, the hub as %s", d.name, p, st.Mode(), e.Kind)
	case e.Kind == contract.EntryFile:
		if got, _ := d.read(p); got != w.text(e) {
			w.bad("%s has other bytes than the hub in %s: %.60q, %.60q", d.name, p, got, w.text(e))
		}
	}
}

// leadsOut reports the .git file of a worktree or a submodule that names a place outside of d's folder, as on another device or
// after a move, and git's notes of a worktree that is not on d: no device writes one (state.md §12.1).
func (w *world) leadsOut(d *device, p string, e contract.Entry) bool {
	if entry := treeEntry(p); w.how.whole && entry != "" { // what the notes say themselves, not what the device makes of it
		return !w.treeHere(d, entry)
	} else if d.notedElsewhere(p) {
		return true
	}
	at, link := strings.CutPrefix(strings.TrimSpace(w.text(e)), "gitdir: ")
	if !filepath.IsAbs(at) {
		at = filepath.Join(d.root, parentOf(p), at)
	}
	return link && baseOf(p) == ".git" && !strings.HasPrefix(at, d.root+"/")
}

// treeHere reports whether git's notes of a worktree belong to d: they lead to a folder in the linked one that no rule leaves out, and
// no other worktree there has their name.
func (w *world) treeHere(d *device, entry string) bool {
	en, there := w.hub()[entry+"/gitdir"]
	if !there {
		return false // the rest of notes that another device took away
	}
	said := strings.TrimSpace(w.text(en))
	at := said
	if !filepath.IsAbs(at) {
		at = filepath.Join(d.root, entry, at)
	}
	rel, inside := strings.CutPrefix(filepath.Dir(at), d.root+"/")
	here, own := d.read(entry + "/gitdir")
	return inside && !ignoredName(rel) && !strings.Contains("/"+rel+"/", "/.git/") && (!own || strings.TrimSpace(here) == said)
}

// packed reports a branch or an object that git on d has in a file for many of them (git gc). The hub keeps the single one.
func (w *world) packed(d *device, p string, e contract.Entry) bool {
	g, inner, ok := gitDirOf(p)
	if inSubmodule(inner) { // a repository of its own, with refs that git packs by themselves (state.md §12.3)
		at := max(strings.Index(inner, "/refs/"), strings.Index(inner, "/objects/"))
		if at < 0 {
			return false
		}
		g, inner = joinPath(g, inner[:at]), inner[at+1:]
	}
	if ref := strings.TrimPrefix(inner, "refs/"); ok && ref != inner {
		if e.Kind == contract.EntryDir {
			return true
		}
		refs, _ := d.read(joinPath(g, "packed-refs"))
		return strings.Contains(refs, strings.TrimSpace(w.text(e))+" "+inner)
	}
	if name := strings.TrimPrefix(inner, "objects/"); ok && name != inner {
		if e.Kind == contract.EntryDir {
			return true
		}
		_, err := d.tryGit("", "--git-dir="+d.abs(g), "cat-file", "-e", strings.ReplaceAll(name, "/", ""))
		return err == nil
	}
	return false
}
