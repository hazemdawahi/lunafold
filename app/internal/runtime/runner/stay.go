package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/joining"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/stay"
)

// StatusGone is how `lunafold runner work` ends after ErrGone: nothing starts it again (machine.md §1.5).
const StatusGone = 3

// ErrGone is ErrStopped by the router itself, with no token left to try. A proxy that says 401 or 403 is not that.
var ErrGone = fmt.Errorf("%w for good", ErrStopped)

// StayOptions are what the outer process of a server's runner needs.
type StayOptions struct {
	Env        Env
	Executable string   // this program
	Environ    []string // the container's variables: each inner process gets all of them
}

// Stay is `lunafold runner`, the outer process: it keeps the container while a job runs, and starts the inner one, Run in
// `lunafold runner work`, again (machine.md §1.5, D-850). It returns the status to end with.
func Stay(ctx context.Context, o StayOptions) (status int, err error) {
	log := slog.New(logsafe.Whole(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: o.Env.LogLevel})))
	jobs, luna := jobsDir(o.Env.Data), agentsUser()
	var delays []time.Duration
	for _, ms := range contract.RunnerRestartDelaysMs {
		delays = append(delays, time.Duration(ms)*time.Millisecond)
	}
	return stay.Run(ctx, stay.Options{
		Work: func() *exec.Cmd {
			cmd := exec.Command(o.Executable, "runner", "work")
			cmd.Env, cmd.Stdout, cmd.Stderr = o.Environ, os.Stdout, os.Stderr
			return cmd
		},
		Running: func(ctx context.Context) (bool, error) {
			// As the runner that is root starts it: the helper becomes the agents' user itself (jobs.md §6).
			helper := store.Connect(func() *exec.Cmd { return jobShell(ctx, o.Executable, nil, "__help", jobs) }, store.Options{Owner: luna, Log: log})
			defer helper.Close()
			all, err := helper.List(ctx)
			return slices.ContainsFunc(all, func(j contract.Job) bool { return j.State == contract.JobRunning }), err
		},
		StopJobs: func(ctx context.Context) error {
			return stopJobs(ctx, o.Executable, jobs, luna, contract.JobStopperMachine)
		},
		Keeper:  isKeeper,
		Told:    func() string { return joining.Told(filepath.Join(o.Env.Data, "state")) },
		Refused: StatusGone, Delays: delays, Calm: contract.RunnerCalmMs * time.Millisecond, Leave: contract.RunnerLeaveMs * time.Millisecond,
		StopLimit: contract.JobsStopMaxMs * time.Millisecond, AskLimit: contract.RunnerAskMs * time.Millisecond,
		Look: contract.RunnerToldMs * time.Millisecond, Log: log})
}

// jobsDir is the folder of a server's jobs (jobs.md §2.1), the local runner's too.
func jobsDir(data string) string { return filepath.Join(data, "jobs", "luna") }

// agentsUser is whom the jobs belong to, nil when that is this process's own user.
func agentsUser() *contract.FileOwner {
	if os.Geteuid() != 0 {
		return nil
	}
	return &contract.FileOwner{UID: LunaUID, GID: LunaGID}
}

// jobShell is a call of lunafold-sh (jobs.md §3) as owner, nil for this process's own user. It gets nothing of this process's
// environment, where the server's secrets are, and no signal that is for the runner's group.
func jobShell(ctx context.Context, exe string, owner *contract.FileOwner, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Args[0], cmd.Env, cmd.WaitDelay = contract.JobShellName, []string{}, time.Second
	asUser(cmd, owner)
	return cmd
}

// stopJobs asks every job to end and returns once they have. A job gets machineJobsStopS, or what is left until ctx ends,
// less the moment that Docker's limit keeps from jobsStopMaxMs.
func stopJobs(ctx context.Context, exe, jobs string, owner *contract.FileOwner, by contract.JobStopper) error {
	grace := contract.MachineJobsStopS * time.Second
	if end, ok := ctx.Deadline(); ok {
		grace = max(0, min(grace, time.Until(end)-(contract.MachineStopTimeoutS*time.Second-contract.JobsStopMaxMs*time.Millisecond)))
	}
	var said firstPart
	cmd := jobShell(ctx, exe, owner, "__stop", jobs, string(by), strconv.FormatInt(grace.Milliseconds(), 10))
	cmd.Stdout, cmd.Stderr = &said, &said
	if err := cmd.Run(); err != nil {
		return errors.Join(err, errors.New(strings.TrimSpace(string(said))))
	}
	return nil
}

// firstPart keeps the first hostPieceOutputMaxBytes of what a program prints, which prints on.
type firstPart []byte

func (f *firstPart) Write(p []byte) (int, error) {
	*f = append(*f, p[:min(len(p), contract.HostPieceOutputMaxBytes-len(*f))]...)
	return len(p), nil
}

// argsWait is for a program that has just started: while the system puts it in place it has no arguments. That is less than a
// millisecond, and more than 20 where the processor is full: a keeper that is not known would be ended, with its job.
const argsWait = 2 * time.Second

// isKeeper reports whether pid is the keeper of a job, or what starts one (jobs.md §4). A keeper has another name than
// lunafold-sh, but the same arguments.
func isKeeper(pid int) bool {
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	raw, err := os.ReadFile(filepath.Join(proc, "cmdline"))
	for end := time.Now().Add(argsWait); err == nil && len(raw) == 0 && !hasEnded(proc) && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
		raw, err = os.ReadFile(filepath.Join(proc, "cmdline"))
	}
	args := strings.Split(string(raw), "\x00")
	return slices.Contains(args, "__keep") || slices.Contains(args, "__launch") || slices.Contains(args, "__start")
}

// hasEnded reports whether a process of Linux's /proc ended and nobody took its status yet. It has no arguments any more.
func hasEnded(proc string) bool {
	stat, err := os.ReadFile(filepath.Join(proc, "stat"))
	return err != nil || strings.HasPrefix(string(stat[strings.LastIndexByte(string(stat), ')')+1:]), " Z")
}
