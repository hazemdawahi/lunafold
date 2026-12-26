package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/portproc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/ports"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
)

// stopWait bounds `lunafold daemon stop`: the flush budget plus the exit.
const stopWait = time.Duration(contract.SleepFlushBudgetMs)*time.Millisecond + 10*time.Second

// exitDaemonRunning is the status of `lunafold daemon` when another daemon runs (D-187): the
// systemd unit names it in RestartPreventExitStatus=, and `lunafold daemon start` reads it as
// "already running" (config.md §7).
const exitDaemonRunning = daemon.ExitAlreadyRunning

// daemonStartWait bounds how long `lunafold daemon start` waits for the control socket.
const daemonStartWait = 10 * time.Second

// launchdLabel is the launchd agent setup installs on macOS (config.md §7).
const launchdLabel = "com.github.hazemdawahi.lunafold"

func runDaemon(ctx context.Context, e *Env, args []string) error {
	switch {
	case len(args) == 1 && args[0] == "stop":
		return stopDaemon(ctx, e)
	case len(args) == 1 && args[0] == "start", len(args) == 2 && args[0] == "start" && args[1] == "--quiet":
		return startDaemon(ctx, e, len(args) == 2)
	case len(args) == 1 && args[0] == "--supervise" && contract.HostOS() == contract.OSWindows:
		// lunafoldw.exe runs this (D-427); what it starts is lunafold.exe beside it, which can print.
		return e.daemonStatus(daemon.Supervise(ctx, daemon.SuperviseOptions{Paths: e.paths(), Env: e.Environ, Tray: hasTray,
			Program: filepath.Join(filepath.Dir(e.Executable), "lunafold.exe")}))
	case len(args) == 1 && args[0] == "ports": // the daemon starts this for the forwarded ports (D-524)
		return portproc.Serve(ctx, e.Stdin, e.Stdout, portproc.ServeOptions{HTTPClient: e.HTTPClient})
	case len(args) != 0:
		return usageError{"unexpected arguments"}
	}
	return e.daemonStatus(daemon.Run(ctx, daemon.Options{Paths: e.paths(), Home: e.Home, UID: os.Getuid(), Version: e.Version, Executable: e.Executable, Components: e.Components,
		BackgroundOnly: e.backgroundOnly(), Secrets: e.Secrets, HTTPClient: e.HTTPClient, StartPower: e.StartPower, TestHooks: e.getenv(control.TestHooksEnv) == "1",
		Review: e.Review, Env: e.Environ, Doctor: daemon.DoctorProbes{Command: e.Command}}))
}

// daemonStatus gives a daemon (or supervisor) that found another one running its own exit status.
func (e *Env) daemonStatus(err error) error {
	if contract.IsCode(err, contract.CodeAlreadyExists) {
		fmt.Fprintf(e.Stderr, "lunafold: %s\n", message(err))
		return exitStatus(exitDaemonRunning)
	}
	return err
}

// startDaemon is `lunafold daemon start [--quiet]` (D-187): a daemon that answers is enough; else
// the service manager starts it (the launchd agent, the systemd user unit); else this command
// starts `lunafold daemon` in a session of its own, input from /dev/null, output appended to
// logs/daemon.out.log. It waits up to daemonStartWait for the control socket. --quiet prints
// nothing unless the start fails.
func startDaemon(ctx context.Context, e *Env, quiet bool) error {
	say := func(format string, a ...any) {
		if !quiet {
			e.printf(format, a...)
		}
	}
	if e.daemonUp(ctx) {
		say("the daemon is already running\n")
		return nil
	}
	exited := make(chan int, 1)
	if !e.startManaged(ctx) {
		if err := e.spawnDaemon(exited); err != nil {
			return fmt.Errorf("the daemon did not start: %w", err)
		}
	}
	deadline := time.Now().Add(daemonStartWait)
	for !e.daemonUp(ctx) {
		select {
		case code := <-exited:
			if code == exitDaemonRunning {
				say("the daemon is already running\n")
				return nil
			}
			return fmt.Errorf("the daemon stopped at once (exit status %d): see %s", code, e.paths().OutLog)
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the daemon did not answer within %s: see %s", daemonStartWait, e.paths().LogFile)
		}
	}
	say("daemon started\n")
	return nil
}

func (e *Env) daemonUp(ctx context.Context) bool {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err := e.client().Status(pctx)
	return err == nil
}

// startManaged asks the service manager to start the daemon: launchd when its agent is installed
// (macOS), the systemd user manager when the unit is (Linux). false: no such manager, or it failed.
func (e *Env) startManaged(ctx context.Context) bool {
	switch runtime.GOOS {
	case "darwin":
		if _, err := os.Stat(filepath.Join(e.Home, "Library", "LaunchAgents", launchdLabel+".plist")); err != nil {
			return false
		}
		_, err := e.Command(ctx, "launchctl", "kickstart", "gui/"+strconv.Itoa(os.Getuid())+"/"+launchdLabel)
		return err == nil
	case "linux":
		dir := e.getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(e.Home, ".config")
		}
		if _, err := os.Stat(filepath.Join(dir, "systemd", "user", "lunafold.service")); err != nil {
			return false
		}
		_, err := e.Command(ctx, "systemctl", "--user", "start", "lunafold.service")
		return err == nil
	}
	return false
}

// spawnDaemon starts `lunafold daemon` detached from this terminal; exited gets its exit status
// if it ends.
func (e *Env) spawnDaemon(exited chan<- int) error {
	p := e.paths()
	if err := p.EnsureDirs(); err != nil {
		return err
	}
	out, err := os.OpenFile(p.OutLog, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	cmd := exec.Command(e.Executable, "daemon")
	cmd.Stdout, cmd.Stderr, cmd.Dir, cmd.Env = out, out, e.Home, e.Environ
	cmd.SysProcAttr = detached()
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
		exited <- cmd.ProcessState.ExitCode()
	}()
	return nil
}

// stopDaemon is POST /v1/shutdown, then waits until the socket is gone.
func stopDaemon(ctx context.Context, e *Env) error {
	c := e.client()
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := c.Shutdown(sctx)
	cancel()
	if errors.Is(err, control.ErrDaemonDown) {
		e.printf("the daemon is not running\n")
		return nil
	}
	if err != nil {
		return err
	}
	deadline := time.Now().Add(stopWait)
	for time.Now().Before(deadline) {
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := c.Status(pctx)
		cancel()
		if errors.Is(err, control.ErrDaemonDown) {
			e.printf("daemon stopped\n")
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return errors.New("the daemon did not stop in time")
}

func runRunner(ctx context.Context, e *Env, args []string) error {
	if runtime.GOOS == "windows" {
		return errors.New("a server runs Linux: lunafold runner does not run on Windows")
	}
	if len(args) == 1 && args[0] == "data-pipe" {
		return runDataPipe(ctx, e)
	}
	if len(args) == 1 && (args[0] == "health" || args[0] == "quiet") {
		data := e.getenv(runner.EnvData)
		if data == "" {
			data = "/data"
		}
		check, word := runner.CheckHealth, "healthy"
		if args[0] == "quiet" {
			check, word = runner.CheckQuiet, "quiet"
		}
		if err := check(filepath.Join(data, "state", "health.json"), e.Now()); err != nil {
			fmt.Fprintln(e.Stderr, err)
			return errSilent
		}
		e.printf("%s\n", word)
		return nil
	}
	if len(args) == 1 && args[0] == "who" {
		data := e.getenv(runner.EnvData)
		if data == "" {
			data = "/data"
		}
		who, err := runner.WhoNow(filepath.Join(data, "state"), e.getenv(runner.EnvEnrollCode))
		if err != nil {
			return errSilent
		}
		online := "no"
		if runner.CheckHealth(filepath.Join(data, "state", "health.json"), e.Now()) == nil {
			online = "yes"
		}
		e.printf("%sonline=%s\n", who, online)
		return nil
	}
	if len(args) > 0 && args[0] == "facts" {
		return runRunnerFacts(ctx, e, args[1:])
	}
	if len(args) > 0 && args[0] == "helper" {
		return runRunnerHelper(e, args[1:])
	}
	if len(args) == 1 && args[0] == "seal-key" {
		return runRunnerSealKey(e)
	}
	if len(args) == 1 && args[0] == "port-labels" { // the runner starts it as the agents' user (machine.md §1.9)
		return ports.LabelsMain(e.Stdin, e.Stdout)
	}
	if len(args) != 0 {
		return usageError{"unexpected arguments"}
	}
	env, err := runner.ParseEnv(e.Environ)
	if err != nil {
		return err
	}
	// The process keeps no copy of the enrollment secrets it no longer needs.
	_ = os.Unsetenv(runner.EnvMachineToken)
	_ = os.Unsetenv(runner.EnvEnrollCode)
	project, err := testProject(e, env.Data)
	if err != nil {
		return err
	}
	return runner.Run(ctx, runner.Options{Env: env, Version: e.Version, Components: e.Components, HTTPClient: e.HTTPClient, Executable: e.Executable, Project: project,
		BackgroundOnly: e.backgroundOnly()})
}

func hostArch() contract.Arch {
	if runtime.GOARCH == "arm64" {
		return contract.ArchARM64
	}
	return contract.ArchAMD64
}
