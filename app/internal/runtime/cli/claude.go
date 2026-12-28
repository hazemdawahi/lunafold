package cli

import (
	"context"
	"errors"
	"os"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wrapper"
)

// exitStatus passes a child's exit code through (`lunafold claude`).
type exitStatus int

func (s exitStatus) Error() string { return "exit status" }

// adapter builds the agent adapter from config.json (hooks, doctor without a daemon).
func (e *Env) adapter(cfg contract.LaptopConfig) (contract.AgentAdapter, error) {
	if e.Components.Adapter == nil {
		return nil, errors.New("this build has no agent adapter")
	}
	exe, _ := claude.Program(cfg, e.Environ) // the hooks go away without it too, and doctor says that it is missing
	dir, _ := cfg.Agents.Claude.ConfigDir.Get()
	return e.Components.Adapter(contract.DeviceLaptop, exe, dir)
}

// runClaude is `lunafold claude [args]` (agents.md §4.5): claude in a PTY attached to the daemon.
// Without a config it still runs claude (the daemon is unreachable then anyway), and without sessions of our own claude
// itself.
func runClaude(ctx context.Context, e *Env, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	o := wrapper.Options{Args: args, Daemon: e.client(), In: e.Stdin, Out: e.Stdout, Err: e.Stderr, Cwd: cwd, PID: os.Getpid(), Env: e.Environ}
	cfg, cfgErr := e.loadConfig()
	if o.Claude, err = claude.Program(cfg, e.Environ); err != nil {
		return err
	}
	if cfgErr == nil {
		o.DeviceID, o.DeviceName = cfg.DeviceID, cfg.DeviceName
		if o.Claude == "" {
			o.Claude = e.program
		}
		router := e.terminalAPI()
		o.BringBack = func(ctx context.Context, sid, when string) (*contract.SessionSummary, error) {
			api, err := router(ctx)
			if err != nil {
				return nil, err
			}
			_, s, err := api.BringBack(ctx, sid, when)
			return s, err
		}
		o.Session = func(ctx context.Context, sid string) (*contract.SessionSummary, error) {
			api, err := router(ctx)
			if err != nil {
				return nil, err
			}
			d, err := api.Session(ctx, sid)
			if err != nil {
				return nil, err
			}
			return &d.SessionSummary, nil
		}
		o.DeviceNameOf = func(ctx context.Context, id string) string {
			api, err := router(ctx)
			if err != nil {
				return ""
			}
			devs, err := api.Devices(ctx)
			if err != nil {
				return ""
			}
			for _, d := range devs {
				if d.DeviceID == id {
					return d.Name
				}
			}
			return ""
		}
	}
	if e.backgroundOnly() {
		if code := wrapper.Direct(o); code != 0 {
			return exitStatus(code)
		}
		return nil
	}
	if e.Interactive {
		o.Ask = e.ask
	}
	if code := wrapper.Run(ctx, o); code != 0 {
		return exitStatus(code)
	}
	return nil
}

// terminalAPI is the router client of one terminal: built at its first use, with the device token
// read from the Keychain once (the wrapper reads the session every few seconds while it waits).
func (e *Env) terminalAPI() func(ctx context.Context) (*routerapi.Client, error) {
	var mu sync.Mutex
	var api *routerapi.Client
	return func(ctx context.Context) (*routerapi.Client, error) {
		mu.Lock()
		defer mu.Unlock()
		if api != nil {
			return api, nil
		}
		a, _, err := e.api(ctx)
		if err != nil {
			return nil, err
		}
		token, err := a.Token(ctx)
		if err != nil {
			return nil, err
		}
		a.Token = func(context.Context) (string, error) { return token, nil }
		api = a
		return api, nil
	}
}
