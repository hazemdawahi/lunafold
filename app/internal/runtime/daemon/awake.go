package daemon

import (
	"context"
	"log/slog"
	"maps"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// awake keeps this computer from going to sleep by itself for the commands of the owner's other computers (jobs.md §13.8):
// while one waits, while one runs and is not quiet, and after its end until its results are with the computer that asked.
type awake struct {
	store   contract.JobStore
	running func(changed func(jobs int)) // starts.Host.Running
	starts  interface {
		Waiting() int
		Of(jobID string) (contract.JobStart, bool)
	}
	// lack says how many files of what this computer made in a folder the computers that asked still lack.
	lack   func(ctx context.Context, spaceID, cwd string) (files int64, err error)
	spaces func() []contract.LocalSpace
	hold   func() (release func())
	clock  contract.Clock
	log    *slog.Logger
	every  time.Duration // runDataAskMs

	woken chan struct{}
	busy  atomic.Int64
	jobs  []contract.Job       // the last list
	home  map[string]bool      // the jobs whose results are there
	asked map[string]time.Time // the others, and when the router was asked last
}

// wake says that something can be another now. It does not block.
func (a *awake) wake() {
	select {
	case a.woken <- struct{}{}:
	default:
	}
}

// run holds this computer awake until ctx ends, whenever there is a reason.
func (a *awake) run(ctx context.Context) {
	a.home, a.asked = map[string]bool{}, map[string]time.Time{}
	a.running(func(jobs int) { a.busy.Store(int64(jobs)); a.wake() })
	var release func()
	defer func() {
		if release != nil {
			release()
		}
	}()
	again := time.NewTicker(a.every)
	defer again.Stop()
	for {
		wanted := a.busy.Load() > 0 || a.starts.Waiting() > 0 || a.results(ctx)
		if ctx.Err() != nil {
			return
		}
		switch {
		case wanted && release == nil:
			release = a.hold()
		case !wanted && release != nil:
			release()
			release = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-a.woken:
		case <-again.C:
		}
	}
}

// results reports whether a computer still has to get something that a job made here. A doubt counts as yes.
func (a *awake) results(ctx context.Context) (wait bool) {
	ctx, cancel := context.WithTimeout(ctx, contract.RunAskMs*time.Millisecond)
	defer cancel()
	if jobs, err := a.store.List(ctx); err == nil {
		a.jobs = jobs
	} else {
		a.log.Debug("the commands that ran here cannot be read", "error", err.Error())
	}
	roots := map[string]string{}
	for _, s := range a.spaces() {
		roots[s.SpaceID] = s.Path
	}
	now, there := a.clock.Now(), map[string]bool{}
	for _, j := range a.jobs {
		there[j.JobID] = true
		if a.home[j.JobID] {
			continue
		}
		if j.State == contract.JobRunning {
			wait = wait || !j.Quiet(now) // busy is from another look, which can have missed it
			continue
		}
		ended := j.WorkedAt // lost
		if j.End != nil {
			ended = j.End.EndedAt
		} else if j.Main != nil {
			ended = j.Main.EndedAt
		}
		if now.Sub(time.UnixMilli(ended)).Abs() >= contract.RunResultsAwakeMs*time.Millisecond {
			continue
		}
		start, ok := a.starts.Of(j.JobID)
		space, cwd, in := agentstate.LinkedOf(roots, j.Cwd)
		if !ok || !in {
			continue
		}
		if start.EndSeq > 0 {
			if last, ok := a.asked[j.JobID]; !ok || now.Sub(last).Abs() >= a.every {
				a.asked[j.JobID] = now
				if files, err := a.lack(ctx, space, cwd); err == nil && files == 0 {
					a.home[j.JobID] = true
					continue
				}
			}
		}
		wait = true
	}
	maps.DeleteFunc(a.home, func(id string, _ bool) bool { return !there[id] })
	maps.DeleteFunc(a.asked, func(id string, _ time.Time) bool { return !there[id] })
	return wait
}
