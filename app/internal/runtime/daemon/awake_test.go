package daemon

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// reasons is all that awake asks, in a bubble of synctest.
type reasons struct {
	contract.JobStore
	mu      sync.Mutex // the test changes what follows with now
	jobs    []contract.Job
	broken  bool
	waiting int
	starts  map[string]contract.JobStart
	lacks   int64
	noHub   bool
	asked   []string
	changed func(int)
	held    int // now
	times   int // how often it was taken
}

func (r *reasons) now(change func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change()
}

func (r *reasons) List(context.Context) ([]contract.Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken {
		return nil, errors.New("not now")
	}
	return r.jobs, nil
}
func (r *reasons) Waiting() (n int) { r.now(func() { n = r.waiting }); return n }
func (r *reasons) Of(id string) (contract.JobStart, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.starts[id]
	return s, ok
}

// dev is a workspace, and out a folder beside it.
var dev, out = "/home/me/dev", "/home/me/other"

func init() {
	if runtime.GOOS == "windows" {
		dev, out = `C:\home\me\dev`, `C:\home\me\other`
	}
}

const jobA, jobB = "job_01jzx5k8q2w3e4r5t6y7v8b9n1", "job_01jzx5k8q2w3e4r5t6y7v8b9n2"

func ran(id, cwd string, ended time.Time) contract.Job {
	return contract.Job{JobRecord: contract.JobRecord{JobID: id, Cwd: cwd}, State: contract.JobEnded, End: &contract.JobEnd{EndedAt: ended.UnixMilli()}}
}

// awaken runs an awake over r until the test ends.
func awaken(t *testing.T, r *reasons) *awake {
	a := &awake{store: r, starts: r, clock: contract.SystemClock, log: slog.New(slog.DiscardHandler), every: contract.RunDataAskMs * time.Millisecond,
		woken: make(chan struct{}, 1), running: func(changed func(int)) { r.changed = changed; changed(0) },
		spaces: func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: "spc_1", Path: dev}} },
		hold:   func() func() { r.held++; r.times++; return func() { r.held-- } },
		lack: func(_ context.Context, spaceID, cwd string) (int64, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.asked = append(r.asked, spaceID+" "+cwd)
			if r.noHub {
				return 0, errors.New("offline")
			}
			return r.lacks, nil
		}}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.run(ctx) }()
	t.Cleanup(func() {
		stop()
		<-done
		if r.held != 0 {
			t.Error("it holds after its end")
		}
	})
	synctest.Wait()
	return a
}

// From the start that waits until the results are with the computer that asked, it is held without a gap.
func TestAwakeForOneCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &reasons{starts: map[string]contract.JobStart{jobA: {}}, lacks: 2}
		a := awaken(t, r)
		is := func(what string, held int) {
			t.Helper()
			if synctest.Wait(); r.held != held {
				t.Errorf("%s: held %d times, want %d", what, r.held, held)
			}
		}
		is("nothing", 0)
		r.now(func() { r.waiting = 1 })
		a.wake()
		is("a start waits", 1)
		r.now(func() {
			r.jobs = []contract.Job{{JobRecord: contract.JobRecord{JobID: jobA, Cwd: filepath.Join(dev, "shop")}, State: contract.JobRunning}}
			r.waiting = 0
		})
		r.changed(1)
		is("it runs", 1)
		time.Sleep(3 * time.Hour)
		r.now(func() { r.jobs = []contract.Job{ran(jobA, filepath.Join(dev, "shop"), time.Now())} })
		r.changed(0)
		is("it ended", 1)
		time.Sleep(time.Hour)
		if is("its results are not said", 1); len(r.asked) != 0 {
			t.Errorf("the router was asked before endSeq: %v", r.asked)
		}
		r.now(func() { r.starts = map[string]contract.JobStart{jobA: {EndSeq: 7}} })
		a.wake()
		is("the caller lacks two files", 1)
		a.wake()
		a.wake()
		if synctest.Wait(); len(r.asked) != 1 || r.asked[0] != "spc_1 shop" {
			t.Errorf("asked %v", r.asked)
		}
		r.now(func() { r.noHub = true })
		time.Sleep(contract.RunDataAskMs * time.Millisecond)
		is("the router is away", 1)
		r.now(func() { r.noHub, r.lacks = false, 0 })
		time.Sleep(contract.RunDataAskMs * time.Millisecond)
		is("the results are there", 0)
		n := len(r.asked)
		time.Sleep(time.Hour)
		if is("later", 0); len(r.asked) != n || r.times != 1 {
			t.Errorf("asked %d times more, held %d times", len(r.asked)-n, r.times)
		}
	})
}

func TestAwakeForResults(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*reasons)
		held   int
	}{
		"they wait":                {func(*reasons) {}, 1},
		"a job that no start made": {func(r *reasons) { r.starts = nil }, 0},
		"another folder":           {func(r *reasons) { r.jobs[0].Cwd = out }, 0},
		"it is lost": {func(r *reasons) {
			r.jobs[0].State, r.jobs[0].End, r.jobs[0].WorkedAt = contract.JobLost, nil, time.Now().UnixMilli()
		}, 1},
		"one that runs and is quiet": {func(r *reasons) { r.jobs[0].State = contract.JobRunning }, 0},
		"one that runs and works, and was not counted": {func(r *reasons) {
			r.jobs[0].State, r.jobs[0].End, r.jobs[0].WorkedAt = contract.JobRunning, nil, time.Now().Add(contract.RunResultsAwakeMs*time.Millisecond-contract.JobQuietMs*time.Millisecond).UnixMilli()
		}, 1},
		"one is there, one is not yet": {func(r *reasons) {
			r.lacks = 0
			r.starts[jobA] = contract.JobStart{EndSeq: 1}
			r.jobs = append(r.jobs, ran(jobB, dev, time.Now()))
			r.starts[jobB] = contract.JobStart{}
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &reasons{starts: map[string]contract.JobStart{jobA: {}}, lacks: 1, jobs: []contract.Job{ran(jobA, filepath.Join(dev, "shop"), time.Now())}}
				c.change(r)
				awaken(t, r)
				if r.held != c.held {
					t.Errorf("held %d times, want %d", r.held, c.held)
				}
				time.Sleep(contract.RunResultsAwakeMs*time.Millisecond - time.Minute)
				if synctest.Wait(); r.held != c.held {
					t.Errorf("before the limit: held %d times, want %d", r.held, c.held)
				}
				r.now(func() { r.broken = true }) // the last list counts
				time.Sleep(time.Minute + contract.RunDataAskMs*time.Millisecond)
				if synctest.Wait(); r.held != 0 {
					t.Error("it holds longer than runResultsAwakeMs")
				}
			})
		})
	}
}
