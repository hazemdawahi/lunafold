package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
)

// stopWait bounds `lunafold daemon stop`: the flush budget plus the exit.
const stopWait = time.Duration(contract.SleepFlushBudgetMs)*time.Millisecond + 10*time.Second

func runDaemon(ctx context.Context, e *Env, args []string) error {
	switch {
	case len(args) == 1 && args[0] == "stop":
		return stopDaemon(ctx, e)
	case len(args) != 0:
		return usageError{"unexpected arguments"}
	}
	return daemon.Run(ctx, daemon.Options{Paths: e.paths(), Home: e.Home, UID: os.Getuid(), Version: e.Version, Components: e.Components,
		Secrets: e.Secrets, HTTPClient: e.HTTPClient, StartPower: e.StartPower, TestHooks: e.getenv(control.TestHooksEnv) == "1",
		Review: e.Review, Env: e.Environ, Doctor: daemon.DoctorProbes{Command: e.Command}})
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
	if len(args) == 1 && args[0] == "health" {
		data := e.getenv(runner.EnvData)
		if data == "" {
			data = "/data"
		}
		if err := runner.CheckHealth(filepath.Join(data, "state", "health.json"), e.Now()); err != nil {
			fmt.Fprintln(e.Stderr, err)
			return errSilent
		}
		e.printf("healthy\n")
		return nil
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
	return runner.Run(ctx, runner.Options{Env: env, Version: e.Version, Components: e.Components, HTTPClient: e.HTTPClient})
}

func hostOS() contract.OS {
	if runtime.GOOS == "darwin" {
		return contract.OSDarwin
	}
	return contract.OSLinux
}

func hostArch() contract.Arch {
	if runtime.GOARCH == "arm64" {
		return contract.ArchARM64
	}
	return contract.ArchAMD64
}
