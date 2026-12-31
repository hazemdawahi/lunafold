package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/winstart"
)

// ExitAlreadyRunning is the status of `lunafold daemon` when another daemon runs (D-187).
const ExitAlreadyRunning = 3

// SuperviseOptions configure Supervise.
type SuperviseOptions struct {
	Paths config.Paths
	// Program is the lunafold that prints; the supervisor itself is the one without a console.
	Program string
	// Tray runs `lunafold tray` too.
	Tray bool
	Env  []string
}

// Supervise is `lunafold daemon --supervise`, which a Windows PC runs from sign-in to sign-out
// (D-427). The daemon and the tray are its children, with no window and their output appended to
// logs/daemon.out.log; one that crashed is started again. It ends once the daemon ended for good:
// stopped (status 0), or because another one runs.
func Supervise(ctx context.Context, o SuperviseOptions) error {
	if err := o.Paths.EnsureDirs(); err != nil {
		return err
	}
	release, err := lockDaemon(o.Paths.Supervisor)
	if errors.Is(err, ErrAlreadyRunning) {
		return contract.NewError(contract.CodeAlreadyExists, "another lunafold supervisor is running: it holds ~/.lunafold/run/supervisor.lock")
	}
	if err != nil {
		return err
	}
	defer release()
	_ = os.Remove(o.Paths.StopMark) // it was for the supervisor before this one

	for _, name := range []string{"lunafold.exe", "lunafoldw.exe"} { // those from before an update ended with the last supervisor
		winstart.RemoveOld(filepath.Join(filepath.Dir(o.Program), name))
	}
	out, err := os.OpenFile(o.Paths.OutLog, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("daemon: %w", err)
	}
	defer out.Close()
	s := &supervisor{now: time.Now, ending: sessionEnding,
		sleep: func(ctx context.Context, d time.Duration) error { return sleepUnlessTold(ctx, d, o.Paths.StopMark) },
		say: func(format string, a ...any) {
			fmt.Fprintf(out, "%s supervisor: %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, a...))
		}}
	s.run = func(ctx context.Context, name string) int {
		cmd := proc.Command(ctx, o.Program, name)
		cmd.Stdout, cmd.Stderr, cmd.Env = out, out, o.Env
		if name == "tray" {
			cmd.Args = append(cmd.Args, IconUntilEOF)
			in, err := cmd.StdinPipe()
			if err != nil {
				s.say("lunafold %s did not start: %v", name, err)
				return -1
			}
			defer in.Close()
		}
		if name == "daemon" { // told to end, the supervisor stops the daemon as `lunafold daemon stop` does
			cmd.Cancel = func() error { return control.NewClient(o.Paths.Socket).Shutdown(context.Background()) }
			cmd.WaitDelay = time.Duration(contract.SleepFlushBudgetMs)*time.Millisecond + 10*time.Second
		}
		if err := cmd.Start(); err != nil {
			s.say("lunafold %s did not start: %v", name, err)
			return -1
		}
		if name == "tray" { // the daemon runs on without a supervisor, and saves what it has when it ends
			if done, err := proc.EndWithThis(cmd.Process.Pid); err != nil {
				s.say("lunafold %s would run on without the supervisor: %v", name, err)
			} else {
				defer done()
			}
		}
		_ = cmd.Wait()
		return cmd.ProcessState.ExitCode()
	}
	trayCtx, endTray := context.WithCancel(ctx)
	var tray sync.WaitGroup
	if o.Tray {
		tray.Go(func() {
			for trayCtx.Err() == nil {
				s.keep(trayCtx, "tray", 0) // 0: its person quit it
				_ = os.Remove(o.Paths.IconMark)
				for sleepUnlessTold(trayCtx, time.Hour, o.Paths.IconMark) == nil { // `lunafold tray` brings it back
				}
			}
		})
	}
	s.keep(ctx, "daemon", 0, ExitAlreadyRunning)
	endTray()
	tray.Wait()
	return nil
}

type supervisor struct {
	// run runs `lunafold <name>` and returns its exit status; -1: it was killed or did not start.
	run    func(ctx context.Context, name string) int
	ending func() bool // the user's session is ending
	now    func() time.Time
	sleep  func(ctx context.Context, d time.Duration) error
	say    func(format string, a ...any)
}

// keep runs `lunafold <name>` until it ends with a final status or ctx ends. After a crash it waits
// supervisorRestartMinMs, twice as long after each further one, up to supervisorRestartMaxMs; a run
// longer than that starts the count again. While the session ends it starts nothing: Windows ends
// the programs then, and one that was started would only be ended too.
func (s *supervisor) keep(ctx context.Context, name string, final ...int) {
	shortest := time.Duration(contract.SupervisorRestartMinMs) * time.Millisecond
	longest := time.Duration(contract.SupervisorRestartMaxMs) * time.Millisecond
	for wait := shortest; ; wait = min(2*wait, longest) {
		started := s.now()
		status := s.run(ctx, name)
		if ctx.Err() != nil || slices.Contains(final, status) {
			return
		}
		if s.now().Sub(started) > longest {
			wait = shortest
		}
		s.say("lunafold %s ended with status %d and starts again in %s", name, status, wait)
		for again := true; again; again = s.ending() {
			if s.sleep(ctx, wait) != nil {
				return
			}
		}
	}
}

// StopSupervisor ends the supervisor of a PC, and waits for it until ctx ends (D-869). While its daemon crashes again and
// again there is no daemon to ask, so it finds an order in mark before the next start; a daemon that has just started is
// asked as soon as it answers. was: a supervisor ran. Where launchd or systemd has the daemon there is none.
func StopSupervisor(ctx context.Context, p config.Paths) (was bool, err error) {
	if _, err := os.Stat(p.Supervisor); err != nil {
		return false, nil
	}
	for {
		release, err := lockDaemon(p.Supervisor)
		if err == nil {
			_ = os.Remove(p.StopMark)
			release()
			return was, nil
		}
		if !errors.Is(err, ErrAlreadyRunning) {
			return was, err
		}
		was = true
		if err := os.WriteFile(p.StopMark, nil, 0o600); err != nil {
			return was, fmt.Errorf("daemon: %w", err)
		}
		sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = control.NewClient(p.Socket).Shutdown(sctx)
		cancel()
		if sleepCtx(ctx, 100*time.Millisecond) != nil {
			return was, errors.New("Lunafold's background program did not end in time")
		}
	}
}

// sleepUnlessTold is sleepCtx that ends early, with an error, once mark is there.
func sleepUnlessTold(ctx context.Context, d time.Duration, mark string) error {
	for end := time.Now().Add(d); ; {
		if _, err := os.Stat(mark); err == nil {
			return errors.New("told to end")
		}
		left := time.Until(end)
		if left <= 0 {
			return nil
		}
		if err := sleepCtx(ctx, min(left, contract.SupervisorRestartMinMs*time.Millisecond)); err != nil {
			return err
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
