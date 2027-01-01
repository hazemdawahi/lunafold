package runner

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/jobhost"
)

// This file joins the kept commands of a server to the runner (jobs.md §10, §12). They belong to the agents' user: the
// runner asks a helper for all that is in their folder, and opens nothing there itself.

// newJobs makes the Host, before the first node.
func (r *runner) newJobs() *jobhost.Host {
	dir, log := jobsDir(r.data), r.log.With("component", "jobs")
	o := store.Options{Owner: r.fileOwner(), Log: log, Fresh: func() (secrets, spaces []string) {
		token, _ := r.tok.get(context.Background())
		for _, s := range []string{token, r.env.MachineToken, r.credential} {
			if s != "" {
				secrets = append(secrets, s)
			}
		}
		for _, s := range r.spaces() {
			spaces = append(spaces, s.Path)
		}
		return secrets, spaces
	}}
	var jobs contract.JobStore = store.New(dir, o) // a test without a program of its own
	if exe := r.o.Executable; exe != "" {
		// As root: the helper becomes the agents' user itself, so that no other program of that user gets into it (jobs.md §6).
		jobs = store.Connect(func() *exec.Cmd { return jobShell(context.Background(), exe, nil, "__help", dir) }, o)
	}
	return jobhost.New(jobhost.Options{Dir: dir, Store: jobs, Shell: r.jobCall, Spaces: r.spaces, Clock: r.clock, Log: log,
		Send: func() { r.node().Engine.RefreshStatus() },
		Book: r.book, Refusals: &r.unsigned,
		Tell: func(ctx context.Context, m *contract.JobEndedSignedMsg) error {
			_, err := r.node().WS.Call(ctx, m)
			return err
		}})
}

// jobCall is Host.Shell: the agents' user, with the home and the PATH of an agent and nothing else of this process's
// environment.
func (r *runner) jobCall(ctx context.Context, stdin io.Reader, args ...string) *exec.Cmd {
	cmd := jobShell(ctx, r.o.Executable, r.fileOwner(), args...)
	cmd.Stdin, cmd.Env = stdin, r.programEnv(r.projects.path)
	return cmd
}

// startJobs runs the Host until stop is called, which is after the last words of a stop: ctx does not end it.
func (r *runner) startJobs(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.jobs.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
		if helper, ok := r.jobs.Store.(*store.Remote); ok {
			helper.Close()
		}
	}
}

// jobsBusy reports whether a command runs or a start waits, and also that nobody knows yet: then this server does not end by
// itself.
func (r *runner) jobsBusy() bool { return r.jobs.Busy() }

// lastWords tells the router how the jobs ended that somebody asks to end now, beside the end of the sessions. It returns
// when the last one of them has ended and the router knows it, or when ctx ends; at once on a server without a job.
func (r *runner) lastWords(ctx context.Context) {
	for began := time.Now(); ctx.Err() == nil; {
		r.jobs.LastWords(ctx)
		runs, _ := r.jobs.Runs()
		asked := slices.ContainsFunc(runs, func(j contract.Job) bool { return j.StopAsked != nil })
		if len(runs) == 0 || !asked && time.Since(began) > contract.RunnerLeaveMs*time.Millisecond {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(contract.JobScanMs / 5 * time.Millisecond):
		}
	}
}

// jobPrograms are the jobs that run, each as one program (power.md §11.5), and the keepers, which are none: the name of each
// by its process. The keeper of a job that has just ended lives on for a moment.
func (r *runner) jobPrograms() (programs []contract.PowerProgram, keepers map[int]string) {
	r.jobs.Look()
	jobs, _ := r.jobs.Jobs()
	for _, j := range jobs {
		if j.State != contract.JobRunning {
			continue
		}
		name := strings.Map(func(c rune) rune {
			if c < ' ' || c > '~' {
				return '?'
			}
			return c
		}, cmp.Or(j.Name, "a command"))
		programs = append(programs, contract.PowerProgram{Name: name, Since: j.StartedAt})
	}
	return programs, keepersOf("/proc", jobs)
}

// keepersOf looks in proc for the keepers of these jobs. That of any other job stays a program: the owner hears of it.
func keepersOf(proc string, jobs []contract.Job) map[int]string {
	keepers := map[int]string{}
	if len(jobs) == 0 {
		return keepers
	}
	entries, _ := os.ReadDir(proc)
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		raw, _ := os.ReadFile(filepath.Join(proc, e.Name(), "cmdline"))
		_, rest, found := strings.Cut(string(raw), "\x00__keep\x00")
		// A keeper takes the jobs folder out of its arguments: zeros are in its place, and the job's id is the first word left.
		id, _, _ := strings.Cut(strings.TrimLeft(rest, "\x00"), "\x00")
		if !found || !slices.ContainsFunc(jobs, func(j contract.Job) bool { return j.JobID == id }) {
			continue
		}
		name, _ := os.ReadFile(filepath.Join(proc, e.Name(), "comm"))
		keepers[pid] = strings.TrimSpace(string(name))
	}
	return keepers
}

// endJobs ends these jobs as the owner's Stop, once he agreed to the end of what still runs. A stop that is taken back does
// not wait for them any more.
func (r *runner) endJobs(ctx context.Context, runs []contract.Job) {
	if len(runs) == 0 || errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	var ids []string
	for _, j := range runs {
		ids = append(ids, j.JobID)
	}
	const grace = contract.MachineJobsStopS * time.Second
	on, back := context.WithCancel(context.WithoutCancel(ctx))
	defer back()
	defer context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.Canceled) { // not the end of the sessions' time
			back()
		}
	})()
	sctx, cancel := context.WithTimeout(on, grace+contract.JobStopGraceMs*time.Millisecond)
	defer cancel()
	if err := r.jobs.Store.Stop(sctx, ids, contract.JobStopperOwner, grace); err != nil {
		r.log.Warn("the jobs were not all stopped", "error", err.Error())
	}
	r.jobs.Refresh(on) // or "saved" would name a job that this stop has ended
	r.jobs.Changed()
}
