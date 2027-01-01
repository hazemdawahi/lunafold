package starts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/signedtest"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
)

// TestMain: the test program is lunafold-sh too, and a device that kills itself (kill_test.go).
func TestMain(m *testing.M) {
	switch {
	case beganHere():
		os.Exit(0)
	case filepath.Base(os.Args[0]) == contract.JobShellName:
		os.Exit(keeper.Main(os.Args[1:]))
	case device(), keepsDevice():
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const (
	here   = "dev_01m2h6rpe8nq3q1hhw4qwhkr9a"
	laptop = "dev_01m2h6rpe8nq3q1hhw4qwhkr9b"
	space  = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz"

	desktop = "dev_01m2h6rpe8nq3q1hhw4qwhkr9c"
)

// world is a device with one space, in which everything is ready until a test says otherwise. Its functions can be changed at
// any time with set.
type world struct {
	t                        testing.TB
	root, space, jobs, notes string
	log                      string // one line for each command that ran, written by the command itself
	o                        Options

	mu      sync.Mutex
	allowed bool
	applied int64
	holds   string
	inside  func(folder string) (int64, string) // what AppliedIn says of a folder; nil: applied and holds
	refused func(folder string) (path, rule string)
	largeIn *contract.LargeComing
	loaded  int64
	big     int64
	missing func() (contract.DataMissing, error)
	newer   func() error // what asking the router for newer lists says
	books   *signedtest.World
	flush   func() (int64, error)
	fresh   func() ([]contract.FreshFile, error)
	pending []string
	inUse   []string                                        // the databases for which another device's version waits
	placing func() (dbs []contract.UnsentFile, others bool) // of the big files, those whose version waits here for a program
	unsent  []contract.UnsentFile
	private []string // what Private names
	unsure  bool     // Unsent did not look at everything
	values  Step
	setup   Step
	list    []contract.Job                                                              // of memory
	check   func(project, path string, dir bool) (contract.ResultRefusal, error)        // nil: each path is a result
	send    func(paths []string, end contract.ResultsEnd) (contract.SentResults, error) // nil: they are not there
	coming  contract.MissingResults                                                     // what ResultsIn says

	first *string // what the output of the command begins with, in memory

	asked atomic.Int64 // how often data/missing was asked
	calls atomic.Int64 // how often lunafold-sh was called

	s    *Starts
	stop func()
}

// newWorld is one with the real lunafold-sh and the real store.
func newWorld(t testing.TB) *world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return worldIn(t, root)
}

func worldIn(t testing.TB, root string) *world {
	w := &world{t: t, root: root, space: filepath.Join(root, "dev"), jobs: filepath.Join(root, "jobs"), notes: filepath.Join(root, "starts"),
		log: filepath.Join(root, "starts.log"), allowed: true, applied: 7}
	must(t, os.MkdirAll(filepath.Join(w.space, "search-model", "src"), 0o755))
	must(t, os.MkdirAll(w.jobs, 0o700))
	w.missing = func() (contract.DataMissing, error) { return contract.DataMissing{}, nil }
	w.newer = func() error { return nil }
	w.books = signedtest.New(signedtest.Server(here, "gpu-box"), signedtest.Computer(laptop, "MacBook Air"), signedtest.Computer(desktop, "My PC"))
	w.flush = func() (int64, error) { return 9, nil }
	w.fresh = func() ([]contract.FreshFile, error) { return nil, nil }
	w.placing = func() ([]contract.UnsentFile, bool) { return nil, false }
	ready := func(context.Context, Start, func(State)) ([]string, error) { return nil, nil }
	w.values, w.setup = ready, ready
	self, err := os.Executable()
	must(t, err)
	w.o = Options{Notes: w.notes, BootID: "boot-1", Sync: w, Hub: hub{w}, Book: book{w.books.Book(here), w}, Refusals: &signed.Refusals{}, Moved: func(string, string) int64 { return get(w, &w.big) },
		InUse: func(context.Context, string, string) ([]contract.UnsentFile, bool) { return get(w, &w.placing)() },
		Spaces: func() []contract.LocalSpace {
			return []contract.LocalSpace{{SpaceID: space, Path: w.space, Name: "dev"}}
		},
		Host: Host{Dir: w.jobs, Store: store.New(w.jobs, store.Options{Spaces: []string{w.space}}), Shell: func(ctx context.Context, in io.Reader, args ...string) *exec.Cmd {
			w.calls.Add(1)
			c := exec.CommandContext(ctx, self, args...)
			c.Args[0], c.Stdin, c.Env = contract.JobShellName, in, []string{"PATH=" + os.Getenv("PATH"), "GORACE=atexit_sleep_ms=0"}
			return c
		}},
		Place: Place{
			Allowed: func(context.Context) bool { return get(w, &w.allowed) },
			Files:   func(_ context.Context, s Start) (int64, error) { return s.Seq, nil },
			Values: func(ctx context.Context, s Start, say func(State)) ([]string, error) {
				return get(w, &w.values)(ctx, s, say)
			},
			Packages: func(ctx context.Context, s Start, say func(State)) ([]string, error) {
				return get(w, &w.setup)(ctx, s, say)
			},
			Env: func(context.Context, Start) ([]string, string, error) {
				return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "STARTS=" + w.log, "GORACE=atexit_sleep_ms=0"}, "", nil
			},
			Said: func(context.Context, string, string) ([]contract.FreshFile, error) { return get(w, &w.fresh)() },
		}}
	return w
}

// memory is one whose jobs are only in the list of the world, for a test in a bubble of time.
func memory(t testing.TB) *world {
	w := newWorld(t)
	w.o.Store = memStore{w: w}
	w.o.Shell = func(ctx context.Context, in io.Reader, args ...string) *exec.Cmd {
		w.calls.Add(1)
		if b, err := io.ReadAll(in); w.first != nil {
			var begin keeper.Begin
			must(t, errors.Join(err, json.Unmarshal(b, &begin)))
			set(w, w.first, begin.First) // two commands can begin at once
		}
		return beginsAt(ctx, w.log)
	}
	return w
}

// in runs a test in a bubble of time, with a world of memory that runs there.
func in(t *testing.T, change func(*world), test func(*testing.T, *world)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		w := memory(t)
		if change != nil {
			change(w)
		}
		w.begin()
		defer func() { w.end() }()
		test(t, w)
	})
}

func get[T any](w *world, v *T) T {
	w.mu.Lock()
	defer w.mu.Unlock()
	return *v
}

func set[T any](w *world, v *T, to T) {
	w.mu.Lock()
	defer w.mu.Unlock()
	*v = to
}

// book is that of this device, with a router that answers as the test says.
type book struct {
	*signedtest.Book
	w *world
}

func (b book) Fresh(ctx context.Context) error {
	if err := get(b.w, &b.w.newer)(); err != nil {
		return err
	}
	return b.Book.Fresh(ctx)
}

func (w *world) AppliedIn(_, folder string) (int64, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.inside != nil {
		return w.inside(folder)
	}
	return w.applied, w.holds
}
func (w *world) RefusedIn(_, folder string) (path, rule string) {
	if f := get(w, &w.refused); f != nil {
		return f(folder)
	}
	return "", ""
}
func (w *world) ComesNow(string) *contract.LargeComing { return get(w, &w.largeIn) }
func (w *world) Unsent(string) ([]contract.UnsentFile, bool) {
	return get(w, &w.unsent), !get(w, &w.unsure)
}
func (w *world) Private(string, string) []string { return get(w, &w.private) }
func (w *world) DownloadedBytes(string) int64    { return get(w, &w.loaded) }
func (w *world) PendingPaths(string) []string    { return get(w, &w.pending) }
func (w *world) InUseIn(string, string) []string { return get(w, &w.inUse) }
func (w *world) Flush(ctx context.Context, _ string, _ ...string) (int64, error) {
	if _, ok := contract.FlushFolder(ctx); !ok {
		w.t.Error("a flush for every project that was never sent")
	}
	return get(w, &w.flush)()
}

func (w *world) CheckResult(_ context.Context, _, project, path string, dir bool) (contract.ResultRefusal, error) {
	if f := get(w, &w.check); f != nil {
		return f(project, path, dir)
	}
	return "", nil
}
func (w *world) SendResults(_ context.Context, _ string, paths []string, end contract.ResultsEnd) (contract.SentResults, error) {
	if f := get(w, &w.send); f != nil {
		return f(paths, end)
	}
	return contract.SentResults{Named: paths}, nil
}
func (w *world) ResultsIn(string, []string, bool) contract.MissingResults { return get(w, &w.coming) }

type hub struct{ w *world }

func (h hub) DataMissing(ctx context.Context, _, _, on string) (contract.DataMissing, error) {
	if on != "" {
		return contract.DataMissing{}, errors.New("asked about another device")
	}
	h.w.asked.Add(1)
	return get(h.w, &h.w.missing)()
}

type memStore struct {
	contract.JobStore
	w *world
}

func (m memStore) List(context.Context) ([]contract.Job, error) {
	return slices.Clone(get(m.w, &m.w.list)), nil
}
func (m memStore) Watch(ctx context.Context, _ func()) error { <-ctx.Done(); return ctx.Err() }

// noLockStore is one whose first looks at a job fall into the moment in which its command has just deleted the keeper's lock.
type noLockStore struct {
	contract.JobStore
	dir   string
	looks int                    // how many of them are left
	then  func(dir string) error // what the command does next, after the last of them
}

func (s *noLockStore) List(ctx context.Context) ([]contract.Job, error) {
	for s.looks > 0 {
		_ = os.Remove(filepath.Join(s.dir, "alive"))
		l, err := s.JobStore.List(ctx)
		if err != nil || len(l) == 0 {
			return l, err
		}
		if l[0].State == contract.JobLost { // else its keeper was faster, and put it back
			if s.looks--; s.looks > 0 {
				return l, nil
			}
			return l, s.then(s.dir)
		}
	}
	return s.JobStore.List(ctx)
}

// begin starts the program of the device, and end is its end.
func (w *world) begin() {
	w.t.Helper()
	s, err := New(w.o)
	if err != nil {
		w.t.Fatal(err)
	}
	w.s = s // the file sync asks it from the first round on
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() { defer close(over); _ = s.Run(ctx) }()
	for ran := false; !ran; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		ran = s.run != nil
		s.mu.Unlock()
	}
	w.stop = func() { cancel(); <-over }
}

func (w *world) end() {
	if w.stop != nil {
		w.stop()
		w.stop = nil
	}
}

func (w *world) again() { w.end(); w.begin() }

// msg is a start of a command that writes its line.
func (w *world) msg() *contract.JobStartMsg {
	m := &contract.JobStartMsg{JobID: contract.NewID(contract.IDPrefixJob, time.Now()), SpaceID: space, Cwd: "search-model",
		Command: aLine, Seq: 5, From: contract.JobFrom{DeviceID: laptop, Agent: "Codex"}}
	return m
}

// sign is a start as the computer in its From sends it, good from now on.
func (w *world) sign(m *contract.JobStartMsg) *contract.JobStartMsg {
	w.t.Helper()
	now := time.Now
	if w.o.Clock != nil { // the computer has the same clock
		now = w.o.Clock.Now
	}
	at := now().UnixMilli()
	return w.signText(contract.StartText{Job: m.JobID, To: here, SpaceID: m.SpaceID, Cwd: m.Cwd, Command: m.Command, Seq: m.Seq,
		WithoutEnv: m.WithoutEnv, Live: m.Live, OlderFiles: m.OlderFiles, Results: m.Results, Stays: m.Stays, Git: m.Git, Agent: m.From.Agent, At: at, Until: at + contract.OrderValidMs}, m.From.DeviceID)
}

func (w *world) signText(t contract.StartText, by string) *contract.JobStartMsg {
	w.t.Helper()
	s, err := signed.Sign(w.books.Book(by), contract.PurposeStart, t)
	must(w.t, err)
	return &contract.JobStartMsg{JobID: t.Job, Signed: &s, Ask: signed.NewAsk()}
}

// handle signs a start, gives it to the device, and reads its answer as the computer does.
func (w *world) handle(m *contract.JobStartMsg) (contract.JobStartResult, error) {
	return w.deliver(w.sign(m))
}

// deliver is what a hub does with something that is signed.
func (w *world) deliver(m *contract.JobStartMsg) (r contract.JobStartResult, err error) {
	w.t.Helper()
	a, err := w.s.Handle(context.Background(), m)
	if err != nil {
		return r, err
	}
	q := signed.Question{Machine: here, AnswerText: contract.AnswerText{Ask: m.Ask, Of: contract.OfStart, Job: m.JobID}}
	_, err = q.Read(context.Background(), w.books.Book(laptop), a.Answer, &r)
	return r, err
}

func (w *world) ask(m *contract.JobStartMsg) contract.JobStartResult {
	w.t.Helper()
	r, err := w.handle(m)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// starts asks for a start that has to wait then.
func (w *world) starts() string {
	w.t.Helper()
	m := w.msg()
	if r := w.ask(m); r.State != contract.JobStartWaits || r.JobID != m.JobID {
		w.t.Fatalf("the answer is %+v", r)
	}
	return m.JobID
}

func (w *world) note(id string) note {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if j := w.s.all[id]; j != nil {
		return j.note
	}
	return note{}
}

// waits checks what a start says while it waits.
func (w *world) waits(id, step, text string, canClose bool) {
	w.t.Helper()
	if n := w.note(id); n.State != waits || n.canClose() != canClose {
		w.t.Fatalf("it is %s, canClose %v; want %s, %v (%s)", n.State, n.canClose(), step, canClose, n.Text)
	}
	if said, ok := w.s.Said(context.Background(), id, 0); !ok || said != text {
		w.t.Fatalf("it says %q, %v; want %q", said, ok, text)
	}
	for _, r := range w.s.List() {
		if r.JobID == id && r.Waits == step && r.CanClose == canClose && r.EndedAt == nil && r.From.DeviceID == laptop {
			return
		}
	}
	w.t.Fatalf("the list has it not so: %+v", w.s.List())
}

// notStarted checks an end without a command.
func (w *world) notStarted(id, why, text string) {
	w.t.Helper()
	n := w.note(id)
	if said, _ := w.s.Said(context.Background(), id, 0); n.State != ended || n.Why != why || said != text || n.Command != "" {
		w.t.Fatalf("it is %s %s: %q; want %s: %q", n.State, n.Why, said, why, text)
	}
	w.ran(0)
}

// ran checks how many commands ran.
func (w *world) ran(want int) {
	w.t.Helper()
	count := func() int {
		b, _ := os.ReadFile(w.log)
		return strings.Count(string(b), "\n")
	}
	// A command that began has not done its first line yet.
	eventually(w.t, fmt.Sprintf("%d commands ran", want), func() bool { return count() >= want })
	if got := count(); got != want {
		w.t.Fatalf("%d commands ran, want %d", got, want)
	}
}

func (w *world) began(id string) {
	w.t.Helper()
	if n := w.note(id); n.State != started || n.Command != "" {
		w.t.Fatalf("it is %s %s %q, and over are %v", n.State, n.Why, n.Text, n.Over)
	}
	if _, ok := w.s.Of(id); !ok {
		w.t.Fatal("no start made it")
	}
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(time.Minute); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not within a minute: " + what)
		}
	}
}

func (w *world) logTo(b io.Writer) {
	w.o.Logger = slog.New(slog.NewTextHandler(b, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// cleanJobs ends what still runs, so that the folder of the test can go.
func (w *world) cleanJobs() {
	_ = jobs.StopJobs(context.Background(), w.jobs, nil, contract.JobStopperOwner, 0)
}
