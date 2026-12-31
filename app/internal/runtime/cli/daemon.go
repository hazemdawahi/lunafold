package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/portproc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/ports"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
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
		if !e.sleeping().Awake(contract.FeaturePorts) {
			return contract.Asleep(contract.FeaturePorts)
		}
		return portproc.Serve(ctx, e.Stdin, e.Stdout, portproc.ServeOptions{HTTPClient: e.HTTPClient})
	case len(args) != 0:
		return usageError{"unexpected arguments"}
	}
	ready, err := testComputer(e)
	if err != nil {
		return err
	}
	return e.daemonStatus(daemon.Run(ctx, daemon.Options{Ready: ready, Paths: e.paths(), Home: e.Home, UID: os.Getuid(), Version: e.Version, Executable: e.Executable, Components: e.Components,
		BackgroundOnly: e.backgroundOnly(), BigFiles: e.bigFiles(), Sleeping: e.sleeping(), Icon: e.keepsIcon(hasTray, runtime.GOOS), Secrets: e.Secrets, HTTPClient: e.HTTPClient, StartPower: e.StartPower, Apart: e.apart(), TestHooks: e.getenv(control.TestHooksEnv) == "1",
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

// apart finds out whether others can read what the owner's other computers send here. Under test hooks a variable says it,
// since a test cannot change who has admin rights on the computer it runs on.
func (e *Env) apart() func(context.Context) contract.ValuesApart {
	if e.getenv(control.TestHooksEnv) == "1" {
		return func(context.Context) contract.ValuesApart {
			return contract.ValuesApart(e.getenv("LUNAFOLD_TEST_VALUES_APART"))
		}
	}
	return values.Apart
}

// startDaemon is `lunafold daemon start [--quiet]` (D-187): a daemon that answers is enough; else
// the service manager starts it (the launchd agent, the systemd user unit, the scheduled task of a PC); else this command
// starts `lunafold daemon` in a session of its own, input from /dev/null, output appended to
// logs/daemon.out.log. It waits up to daemonStartWait for the control socket. --quiet prints
// nothing unless the start fails.
func startDaemon(ctx context.Context, e *Env, quiet bool) error {
	already, err := e.starter().start(ctx)
	switch {
	case err != nil:
		return err
	case quiet:
	case already:
		e.printf("the daemon is already running\n")
	default:
		e.printf("daemon started\n")
	}
	return nil
}

// starter brings a daemon up; a test has steps of its own.
type starter struct {
	up      func(ctx context.Context) bool // a daemon answers
	managed func(ctx context.Context) bool // the service manager took the order
	spawn   func(exited chan<- int) error  // starts one directly; exited gets its exit status
	doubt   time.Duration                  // a manager's daemon that does not answer after this is started directly; 0: never
	log     string                         // where a daemon says why it does not run
	out     string                         // where one that stopped at once does
}

func (e *Env) starter() starter {
	s := starter{up: e.daemonUp, managed: e.startManaged, spawn: e.spawnDaemon, log: e.paths().LogFile, out: e.paths().OutLog}
	if e.startTask != nil { // Windows says yes to a task and may start nothing (D-869)
		s.doubt = contract.WindowsTaskWaitMs * time.Millisecond
	}
	return s
}

// start returns once a daemon answers. already: this call started none.
func (s starter) start(ctx context.Context) (already bool, err error) {
	if s.up(ctx) {
		return true, nil
	}
	exited := make(chan int, 1)
	spawned := false
	spawn := func() error {
		spawned = true
		if err := s.spawn(exited); err != nil {
			return fmt.Errorf("the daemon did not start: %w", err)
		}
		return nil
	}
	managed := s.managed(ctx)
	if !managed {
		if err := spawn(); err != nil {
			return false, err
		}
	}
	for begun := time.Now(); !s.up(ctx); {
		select {
		case code := <-exited:
			if code != exitDaemonRunning {
				return false, fmt.Errorf("the daemon stopped at once (exit status %d): see %s", code, s.out)
			}
			if !managed {
				return true, nil
			}
			// The manager's daemon has the lock and was only slow: it answers soon.
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if !spawned && s.doubt > 0 && time.Since(begun) >= s.doubt {
			if err := spawn(); err != nil {
				return false, err
			}
		}
		if time.Since(begun) > daemonStartWait {
			return false, fmt.Errorf("the daemon did not answer within %s: see %s", daemonStartWait, s.log)
		}
	}
	return false, nil
}

func (e *Env) daemonUp(ctx context.Context) bool {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err := e.client().Status(pctx)
	return err == nil
}

// startManaged asks the service manager to start the daemon: launchd when its agent is installed
// (macOS), the systemd user manager when the unit is (Linux), the scheduled task (Windows). false: no such manager, or it
// failed.
func (e *Env) startManaged(ctx context.Context) bool {
	if e.startTask != nil {
		tctx, cancel := context.WithTimeout(ctx, contract.WindowsTaskWaitMs*time.Millisecond)
		defer cancel()
		return e.startTask(tctx) == nil
	}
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
	env := e.Environ
	if e.getenv(control.TestHooksEnv) != "1" { // a project can fill this environment, and no project turns sessions on (config.md §3) or wakes what sleeps (launch.md §2)
		env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
			return strings.HasPrefix(kv, contract.EnvSessions+"=") || strings.HasPrefix(kv, contract.EnvAwake+"=")
		})
	}
	var cmd *exec.Cmd
	for _, way := range away() {
		cmd = exec.Command(e.Executable, "daemon")
		cmd.Stdout, cmd.Stderr, cmd.Dir, cmd.Env, cmd.SysProcAttr = out, out, e.Home, env, way
		if err = cmd.Start(); !errors.Is(err, os.ErrPermission) {
			break
		}
	}
	if err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
		exited <- cmd.ProcessState.ExitCode()
	}()
	return nil
}

// stopDaemon is POST /v1/shutdown, then waits until the socket is gone, and on a PC the supervisor, which would start the
// daemon again.
func stopDaemon(ctx context.Context, e *Env) error {
	c := e.client()
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := c.Shutdown(sctx)
	cancel()
	if errors.Is(err, control.ErrDaemonDown) {
		was, err := e.stopSupervisor(ctx)
		switch {
		case err != nil:
			return err
		case was:
			e.printf("daemon stopped\n")
		default:
			e.printf("the daemon is not running\n")
		}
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
			if _, err := e.stopSupervisor(ctx); err != nil {
				return err
			}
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

func (e *Env) stopSupervisor(ctx context.Context) (was bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, stopWait)
	defer cancel()
	return daemon.StopSupervisor(ctx, e.paths())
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
		file := filepath.Join(data, "state", "health.json")
		err := check(file, e.Now())
		if err == nil {
			e.printf("%s\n", word)
		} else {
			fmt.Fprintln(e.Stderr, err)
			err = errSilent
		}
		// Docker reads only the exit code. The lines are for the person who asks what waits there.
		if st, home, ok := runner.StatusNow(file, e.Now()); ok && args[0] == "health" {
			level, lines := folderLines(st, statustext.Words{Now: e.Now(), Home: home}, runtime.GOOS)
			if level != "" && st.Router.Connected {
				lines = append([]string{level}, lines...)
			}
			for _, l := range append(lines, st.Unsigned...) {
				e.printf("%s\n", l)
			}
		}
		return err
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
	if len(args) == 1 && (args[0] == "keys" || args[0] == "trust") {
		return runRunnerTrust(e, args[0], false)
	}
	if len(args) == 2 && args[0] == "keys" && args[1] == "--new" {
		return runRunnerTrust(e, args[0], true)
	}
	if len(args) == 1 && args[0] == "port-labels" { // the runner starts it as the agents' user (machine.md §1.9)
		return ports.LabelsMain(e.Stdin, e.Stdout)
	}
	work := len(args) == 1 && args[0] == "work" // the inner of the two processes (machine.md §1.5)
	if len(args) != 0 && !work {
		return usageError{"unexpected arguments"}
	}
	env, err := runner.ParseEnv(e.Environ)
	if err != nil {
		return err
	}
	// No program that this one starts gets the enrollment secrets, but for the inner process, which the outer one gives them.
	_ = os.Unsetenv(runner.EnvMachineToken)
	_ = os.Unsetenv(runner.EnvEnrollCode)
	if !work {
		status, err := runner.Stay(ctx, runner.StayOptions{Env: env, Executable: e.Executable, Environ: e.Environ})
		if err != nil || status == 0 {
			return err
		}
		return exitStatus(status) // the inner one said why
	}
	project, err := testProject(e, env.Data)
	if err != nil {
		return err
	}
	err = runner.Run(ctx, runner.Options{Env: env, Version: e.Version, Components: e.Components, HTTPClient: e.HTTPClient, Executable: e.Executable, Project: project,
		BackgroundOnly: e.backgroundOnly(), BigFiles: e.bigFiles(), Sleeping: e.sleeping()})
	if errors.Is(err, runner.ErrGone) {
		fmt.Fprintf(e.Stderr, "lunafold: %s\n", message(err))
		return exitStatus(runner.StatusGone)
	}
	return err
}

func hostArch() contract.Arch {
	if runtime.GOARCH == "arm64" {
		return contract.ArchARM64
	}
	return contract.ArchAMD64
}
