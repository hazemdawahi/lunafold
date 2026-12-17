package cli

import (
	"context"
	"os"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/wrapper"
)

// exitStatus passes a child's exit code through (`lunafold claude`).
type exitStatus int

func (s exitStatus) Error() string { return "exit status" }

// runClaude is `lunafold claude [args]` (agents.md §4.5): claude in a PTY attached to the daemon.
// Without a config it still runs claude (the daemon is unreachable then anyway).
func runClaude(ctx context.Context, e *Env, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	o := wrapper.Options{Args: args, Daemon: e.client(), In: e.Stdin, Out: e.Stdout, Err: e.Stderr, Cwd: cwd, PID: os.Getpid(), Env: e.Environ}
	if cfg, err := e.loadConfig(); err == nil {
		o.DeviceID, o.DeviceName = cfg.DeviceID, cfg.DeviceName
		if v, ok := cfg.Agents.Claude.Executable.Get(); ok {
			o.Claude = v
		}
		o.BringBack = func(ctx context.Context, sid string) error {
			api, _, err := e.api(ctx)
			if err == nil {
				_, _, err = api.BringBack(ctx, sid)
			}
			return err
		}
	}
	if e.Interactive {
		o.Ask = func(q string) bool {
			a, err := e.ask(q)
			a = strings.ToLower(strings.TrimSpace(a))
			return err == nil && (a == "" || a == "y" || a == "yes")
		}
	}
	if code := wrapper.Run(ctx, o); code != 0 {
		return exitStatus(code)
	}
	return nil
}
