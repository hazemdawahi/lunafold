package jobhost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// told is a Host over a store of the test, and what goes to the router: each Send is a device.status at the most.
type told struct {
	*Host
	store *fakes.JobStore
	clock *fakes.Clock
	sends int
	ends  []*contract.JobEndedMsg
	home  []contract.LocalSpace
}

// full is a folder as this system names it: on Windows a full path begins with a drive.
func full(path string) string {
	if runtime.GOOS == "windows" {
		return "C:" + filepath.FromSlash(path)
	}
	return path
}

func newTold(now time.Time) *told {
	h := &told{clock: fakes.NewClock(now), home: []contract.LocalSpace{{SpaceID: "spc_01a", Path: full("/work/a")}}}
	h.store = fakes.NewJobStore(h.clock.Now)
	h.Host = New(Options{Store: h.store, Clock: h.clock, Spaces: func() []contract.LocalSpace { return h.home }, Send: func() { h.sends++ },
		Tell: func(_ context.Context, m *contract.JobEndedSignedMsg) error {
			h.ends = append(h.ends, endOf(nil, m))
			return nil
		}, Book: machines.Book(devHere)})
	return h
}

// look is a look of the watch, and the status that it asked for.
func (h *told) look(t *testing.T) {
	t.Helper()
	before := h.sends
	if _, err := h.turn(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if h.sends > before {
		h.List()
	}
}

func running(id string, at time.Time) contract.Job {
	return contract.Job{JobRecord: contract.JobRecord{JobID: id, Cwd: full("/work/a/web"), Command: "python3 train.py", StartedAt: at.UnixMilli()},
		State: contract.JobRunning, WorkedAt: at.UnixMilli(), Name: "python3 train.py"}
}

func ask[T any](t testing.TB, h *Host, msg contract.Message) (T, error) {
	t.Helper()
	answer, err := h.Take(t.Context(), msg)
	if err == nil {
		answer, err = answer.(*wsclient.Deferred).Wait(t.Context())
	}
	if err != nil {
		var none T
		return none, err
	}
	if a, ok := answer.(contract.SignedAnswer); ok {
		return resultOf[T](t, a)
	}
	return *answer.(*T), nil
}

// A training of nine hours prints a line a second. The router hears of its start, of each percent, of its end, and of the end
// of its output: everything else would be a message and a row for nothing.
func TestNineHoursOfAJob(t *testing.T) {
	h := newTold(time.UnixMilli(1_800_000_000_000))
	const id, steps = "job_01nine", 9 * 60 * 60
	h.store.Put(running(id, h.clock.Now()))
	h.look(t)
	for i := range steps {
		h.clock.Advance(time.Second)
		h.store.Change(id, func(j *contract.Job) {
			j.Done, j.Total, j.Lines, j.Bytes, j.WorkedAt = int64(i+1), steps, int64(i), int64(i)*30, h.clock.Now().UnixMilli()
		})
		h.look(t)
	}
	if err := h.store.Stop(t.Context(), nil, contract.JobStopperOwner, 0); err != nil {
		t.Fatal(err)
	}
	h.look(t)
	h.look(t)
	// 1 for the start, 101 for 0 to 100 percent, 1 for the end.
	if h.sends > 103 || len(h.ends) != 1 {
		t.Errorf("%d lists and %d ends in nine hours", h.sends, len(h.ends))
	}
	t.Logf("%d lists and %d ends", h.sends, len(h.ends))
}

// A job without a count that prints all the time is no news at all.
func TestALineIsNoNews(t *testing.T) {
	h := newTold(time.UnixMilli(1_800_000_000_000))
	h.store.Put(running("job_01dev", h.clock.Now()))
	h.look(t)
	for i := range 1000 {
		h.clock.Advance(time.Second)
		h.store.SetOutput("job_01dev", fmt.Sprint("line ", i))
		h.look(t)
	}
	if h.sends != 1 {
		t.Errorf("%d lists", h.sends)
	}
}

// How many jobs are at work goes to whoever keeps the computer awake for them, at once and at each change, and a quiet one is
// none of them. The list says since when it is quiet.
func TestRunning(t *testing.T) {
	h := newTold(time.UnixMilli(1_800_000_000_000))
	var heard []int
	h.Running(func(n int) { heard = append(heard, n) })
	h.store.Put(running("job_01a", h.clock.Now()))
	h.store.Put(running("job_01b", h.clock.Now()))
	h.look(t)
	h.look(t)
	h.clock.Advance(contract.JobQuietMs*time.Millisecond - time.Second)
	h.store.Change("job_01b", func(j *contract.Job) { j.WorkedAt = h.clock.Now().UnixMilli() })
	h.clock.Advance(2 * time.Second)
	h.look(t)
	var quiet []string
	for _, r := range h.List() {
		if r.QuietSince != nil {
			quiet = append(quiet, r.JobID)
		}
	}
	h.Running(func(n int) { heard = append(heard, 100+n) })
	if err := h.store.Stop(t.Context(), []string{"job_01b"}, contract.JobStopperAgent, 0); err != nil {
		t.Fatal(err)
	}
	h.look(t)
	if !slices.Equal(quiet, []string{"job_01a"}) || !slices.Equal(heard, []int{0, 2, 1, 101, 0, 100}) {
		t.Errorf("quiet %v, heard %v", quiet, heard)
	}
}

// A count that takes part in another change is the one of now, and a workspace that comes brings its jobs.
func TestWhatTheListTakesAlong(t *testing.T) {
	h := newTold(time.UnixMilli(1_800_000_000_000))
	j := running("job_01a", h.clock.Now())
	j.Done, j.Total = 1000, 100_000
	other := running("job_01b", h.clock.Now())
	other.Cwd = full("/work/b")
	h.store.Put(j)
	h.store.Put(other)
	h.look(t)
	h.store.Change(j.JobID, func(j *contract.Job) { j.Done = 1500 })
	h.look(t)
	if l := h.List(); len(l) != 1 || *l[0].Done != 1000 || h.sends != 1 {
		t.Fatalf("%+v, %d lists", l, h.sends)
	}
	h.store.Change(j.JobID, func(j *contract.Job) { j.StopAsked = &contract.JobStop{By: contract.JobStopperAgent} })
	h.look(t)
	if l := h.List(); *l[0].Done != 1500 || l[0].StoppedBy != contract.JobStopperAgent || l[0].EndedAt != nil {
		t.Errorf("%+v", l)
	}
	h.home = append(h.home, contract.LocalSpace{SpaceID: "spc_01b", Path: full("/work/b")})
	h.List() // the status that comes anyway notices it
	if len(h.poke) != 1 {
		t.Fatal("nobody looks at the jobs again")
	}
	if _, err := h.turn(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if l := h.List(); len(l) != 2 || l[0].SpaceID == l[1].SpaceID {
		t.Errorf("%+v", l)
	}
	if runs, _ := h.Runs(); len(runs) != 2 {
		t.Errorf("%d jobs run", len(runs))
	}
}

// A job whose time is over and that still runs: the answer says so.
func TestAStopThatEndsNothing(t *testing.T) {
	id := contract.NewID(contract.IDPrefixJob, time.Now())
	h := newTold(time.Now())
	h.store.Put(running(id, h.clock.Now()))
	h.Store = stubborn{h.store}
	h.look(t)
	got, err := ask[contract.JobStopResult](t, h.Host, stopOf(t, id, devAir))
	if err != nil || got.Job.EndedAt != nil || got.Job.StoppedBy != contract.JobStopperOwner {
		t.Errorf("%+v, %v", got, err)
	}
}

type stubborn struct{ *fakes.JobStore }

func (s stubborn) Stop(_ context.Context, ids []string, by contract.JobStopper, _ time.Duration) error {
	for _, id := range ids {
		s.Change(id, func(j *contract.Job) { j.StopAsked = &contract.JobStop{By: by} })
	}
	return contract.NewError(contract.CodeUnavailable, "it still runs")
}

// Right behind a start nobody knows yet what runs, and whoever has to name it waits for the first look: once, also when the
// store gives no answer.
func TestLook(t *testing.T) {
	st := fakes.NewJobStore(time.Now)
	st.Put(contract.Job{JobRecord: contract.JobRecord{JobID: "job_01a"}, State: contract.JobRunning})
	for name, tc := range map[string]struct {
		store contract.JobStore
		runs  int
	}{"a store": {st, 1}, "no helper": {silent{st}, 0}} {
		t.Run(name, func(t *testing.T) {
			h := New(Options{Store: tc.store, Send: func() {}, Spaces: func() []contract.LocalSpace { return nil }})
			if runs, known := h.Runs(); known || len(runs) != 0 {
				t.Errorf("before the first look: %+v, %v", runs, known)
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- h.Run(ctx) }()
			select {
			case <-h.looked:
			case <-time.After(20 * time.Second):
				t.Error("the first look does not end")
			}
			h.Look()
			if runs, known := h.Runs(); known != (tc.runs > 0) || len(runs) != tc.runs {
				t.Errorf("%+v, %v", runs, known)
			}
			cancel()
			<-done
		})
	}
}

// Long outputs of old jobs can take more than one look behind a start, and each goes on where the last one ended. So the next
// one comes at once: until the list is there the page calls this device silent.
func TestALookThatRunsOutOfTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		listed := make(chan struct{}, 1)
		h := New(Options{Store: &slow{JobStore: fakes.NewJobStore(time.Now), looks: 2}, Send: func() { listed <- struct{}{} }, Spaces: func() []contract.LocalSpace { return nil }})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		began := time.Now()
		go func() { done <- h.Run(ctx) }()
		<-listed
		if took := time.Since(began).Round(time.Second); took != 2*askLimit {
			t.Errorf("the list is there after %v, want %v", took, 2*askLimit)
		}
		cancel()
		<-done
	})
}

// slow is a store whose first looks take longer than anybody waits.
type slow struct {
	contract.JobStore
	looks int
}

func (s *slow) List(ctx context.Context) ([]contract.Job, error) {
	if s.looks > 0 {
		s.looks--
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.JobStore.List(ctx)
}

// silent is a store whose helper does not start.
type silent struct{ contract.JobStore }

func (silent) List(context.Context) ([]contract.Job, error) { return nil, errors.New("no helper") }
