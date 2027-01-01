// Package stay is the outer process of a server's runner: it keeps the container while a job runs (DECISIONS.md D-850).
package stay

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"sync/atomic"
	"syscall"
	"time"
)

// Options are the programs and the numbers of one Run. All but Log must be there.
type Options struct {
	// Work makes the inner process, anew for each start. Its outputs are files: Run would wait for a pipe that a job holds.
	Work func() *exec.Cmd
	// Running says whether a job runs. When it fails or takes too long, a keeper among the children says it. Like StopJobs
	// it has to return soon after its ctx ended: until then nobody collects the children that end.
	Running func(ctx context.Context) (bool, error)
	// StopJobs asks every job to stop, all at once, and returns when they have ended or ctx ends. It is asked more than
	// once. What it starts needs a process group of its own: a second stop signal goes to the whole group of this process.
	StopJobs func(ctx context.Context) error
	// Keeper says whether a child that Run did not start is a job's keeper, which nothing here may end.
	Keeper func(pid int) bool
	// Told changes each time that a computer of the owner's says over SSH whom this server follows (trust.md §17). A server that
	// the router refused starts again then.
	Told func() string

	Refused   int             // the inner one's status when the router refused this server for good
	Delays    []time.Duration // before each new start while a job runs, at least one; the last one repeats
	Calm      time.Duration   // an inner one that ran for so long starts Delays again
	Leave     time.Duration   // what is left of the agents has so long to end by itself, all of it together
	StopLimit time.Duration   // the longest StopJobs may take, after a stop signal in all
	AskLimit  time.Duration   // the longest Running may take
	Look      time.Duration   // between two looks at Told
	Log       *slog.Logger    // nil: none
}

// Run starts the inner process and stays until ctx ends (a stop signal) or the inner one ended and no job runs. It returns
// the status to end with: 0 after ctx, else the inner one's, 128 + n after signal n. An error only when the first start
// failed. It takes the children of the whole process: nothing else in it may start a program.
func Run(ctx context.Context, o Options) (status int, err error) {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	r := &run{Options: o, ended: make(chan os.Signal, 1)}
	defer adopt(r.ended, r.Log)()
	for first := true; ; first = false {
		again := false
		if ctx.Err() == nil {
			began := time.Now()
			if status, err = r.work(ctx); err != nil {
				if first {
					return 1, err
				}
				r.Log.Error("the runner did not start", "error", err)
				status = 1
			}
			again = ctx.Err() == nil && r.again(ctx, status, time.Since(began))
		}
		if ctx.Err() != nil {
			r.stopJobs(ctx) // also after work did: until the inner one ended, its agents could start one more
			return 0, nil
		}
		if !again {
			return status, nil
		}
	}
}

type run struct {
	Options
	ended chan os.Signal // a child has ended
	inner int            // the inner process, 0 while none runs
	busy  atomic.Int32   // how many of Running and StopJobs run: they wait for children of their own
	short int            // how many inner ones in a row ended before Calm
	told  string         // what Told said before the inner one started
	until time.Time      // when StopLimit is over after a stop signal, zero before one
}

// work runs the inner process once. After ctx it asks the inner one and the jobs to stop, at the same time.
func (r *run) work(ctx context.Context) (status int, err error) {
	r.told = r.Told()
	c := r.Work()
	if err := c.Start(); err != nil {
		return 0, err
	}
	r.inner = c.Process.Pid
	done := make(chan struct{})
	go func() {
		_ = c.Wait()
		close(done)
	}()
	r.wait(ctx, done)
	if ctx.Err() != nil {
		// tini signals the whole group, but a process that starts in that moment can miss it. A second signal changes nothing.
		_ = c.Process.Signal(syscall.SIGTERM)
		r.stopJobs(ctx)
		<-done // however long it takes: Docker has a limit of its own
	}
	r.inner = 0
	if s, ok := c.ProcessState.Sys().(syscall.WaitStatus); ok && s.Signaled() {
		return 128 + int(s.Signal()), nil
	}
	return c.ProcessState.ExitCode(), nil
}

// again is called when an inner process has ended by itself. It says whether to start the next one, after the wait for it.
func (r *run) again(ctx context.Context, status int, ran time.Duration) bool {
	r.clear(ctx)
	if status == r.Refused {
		r.Log.Warn("the router refused this server for good: its jobs stop, and nothing starts again until a computer of yours lets it in")
		for ctx.Err() == nil {
			err := r.within(ctx, time.Now().Add(r.StopLimit), r.StopJobs)
			if err == nil {
				break
			}
			delay := r.delay(0)
			r.Log.Warn("the jobs were not all stopped", "error", err, "asksAgainIn", delay)
			r.pause(ctx, delay)
		}
		// To end would make Docker start it all again.
		for ctx.Err() == nil && r.Told() == r.told {
			r.pause(ctx, r.Look)
		}
		return ctx.Err() == nil
	}
	if !r.runs(ctx) {
		return false
	}
	delay := r.delay(ran)
	r.Log.Warn("the runner ended while a job runs", "status", status, "startsAgainIn", delay)
	r.pause(ctx, delay)
	return r.runs(ctx) // the job can have ended meanwhile
}

// delay is the wait before the next start, after an inner process that ran for so long.
func (r *run) delay(ran time.Duration) time.Duration {
	if ran >= r.Calm {
		r.short = 0
	}
	r.short++
	return r.Delays[min(r.short, len(r.Delays))-1]
}

// wait returns when ctx ends or done is closed, and collects the children that end until then.
func (r *run) wait(ctx context.Context, done <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-r.ended:
			r.others()
		}
	}
}

// pause waits so long, or until ctx ends.
func (r *run) pause(ctx context.Context, d time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	r.wait(ctx, nil)
}

var look = children // a test acts between a look and what follows it

// others collects the children that have ended and returns the living ones, without the inner process. It asks for each pid
// alone, and for none while Running or StopJobs waits for a child: nobody may lose the status of its own. After it collected
// some, one can be missing in the list: it was looked at while its parent still lived, and is a child of this process now.
func (r *run) others() (alive []int, some bool) {
	for _, pid := range look() {
		switch {
		case pid == r.inner:
		case r.busy.Load() > 0 || !collect(pid):
			alive = append(alive, pid)
		default:
			some = true
		}
	}
	return alive, some
}

// clear ends what the inner process left behind: every child that is no keeper, and what comes here when those end.
func (r *run) clear(ctx context.Context) {
	began, asked := time.Now(), map[int]bool{}
	for {
		alive, some := r.others()
		left := slices.DeleteFunc(alive, r.Keeper)
		if len(left) == 0 {
			if some {
				continue
			}
			return
		}
		ran := time.Since(began)
		if ran > 4*r.Leave { // one that the system cannot end must not keep the server away
			r.Log.Warn("programs of the runner did not end", "pids", left)
			return
		}
		for _, pid := range left {
			if ran >= r.Leave {
				send(pid, syscall.SIGKILL)
			} else if !asked[pid] {
				asked[pid] = true
				send(pid, syscall.SIGTERM)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-r.ended:
		case <-time.After(r.Leave / 10):
		}
	}
}

func send(pid int, s os.Signal) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Signal(s)
		_ = p.Release()
	}
}

// runs says whether a job runs. clear came first, so every keeper is a child of this process by now.
func (r *run) runs(ctx context.Context) (yes bool) {
	answer := make(chan bool, 1)
	err := r.within(ctx, time.Now().Add(r.AskLimit), func(ctx context.Context) error {
		does, err := r.Running(ctx)
		answer <- does
		return err
	})
	if err == nil {
		return <-answer
	}
	if ctx.Err() != nil {
		return false
	}
	alive, _ := r.others()
	yes = !adopts || slices.ContainsFunc(alive, r.Keeper)
	r.Log.Warn("cannot ask whether a job runs", "error", err, "keeper", yes)
	return yes
}

// stopJobs asks the jobs to stop after a stop signal, which does not cut it short. All its calls share one StopLimit.
func (r *run) stopJobs(ctx context.Context) {
	if r.until.IsZero() {
		r.until = time.Now().Add(r.StopLimit)
	}
	if err := r.within(context.WithoutCancel(ctx), r.until, r.StopJobs); err != nil {
		r.Log.Warn("the jobs were not all stopped", "error", err)
	}
}

// within calls f and waits for it no longer than until end, even when f does not look at its ctx.
func (r *run) within(ctx context.Context, end time.Time, f func(context.Context) error) error {
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	r.busy.Add(1)
	done := make(chan error, 1)
	go func() {
		err := f(ctx)
		r.busy.Add(-1)
		done <- err
		select { // what ended meanwhile is still to be collected
		case r.ended <- nil:
		default:
		}
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
