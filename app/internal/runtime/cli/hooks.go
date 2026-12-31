package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// maxHookInput bounds what `lunafold hook` reads from Claude Code (the control socket's limit).
const maxHookInput = 16 << 20

// hookDisplayBudget is how long `lunafold hook MessageDisplay` waits for the daemon (agents.md §4.3).
const hookDisplayBudget = 200 * time.Millisecond

func runHooks(ctx context.Context, e *Env, args []string) error {
	if len(args) != 1 || (args[0] != "install" && args[0] != "uninstall") {
		return usageError{"expected install or uninstall"}
	}
	install := args[0] == "install"
	var ad contract.AgentAdapter
	cfg, err := e.loadConfig()
	if err == nil {
		ad, err = e.adapter(cfg)
	}
	if !install { // first: the entries lead to a program that setup removes after this, whatever happens to the hooks
		e.uninstallTools(ad)
	}
	if err != nil {
		return err
	}
	h := ad.Hooks()
	if h == nil {
		return errors.New("this agent has no terminal hooks")
	}
	if install {
		if e.Executable == "" {
			return errors.New("cannot find the lunafold binary's path")
		}
		err = h.Install(ctx, e.Executable)
	} else {
		err = h.Uninstall(ctx)
		// Setup calls this at an update too, and while agent_state sleeps nothing sets the number again: the agent would delete the
		// older conversations, which may be here only (agents.md §4.7).
		if k, ok := ad.(contract.SessionKeeper); ok && err == nil && e.sleeping().Awake(contract.FeatureAgentState) {
			err = k.ReleaseSessions(ctx)
		}
	}
	if err != nil {
		return err
	}
	if err := config.Update(e.paths().ConfigFile, func(c *contract.LaptopConfig) error {
		c.Hooks = &contract.HooksConfig{Installed: &install}
		return nil
	}); err != nil {
		return err
	}
	if install {
		e.printf("hooks installed in Claude Code's settings.json\n")
		e.installTools(ad)
	} else {
		e.printf("hooks removed from Claude Code's settings.json\n")
	}
	return nil
}

// hookBudget is how long `lunafold hook <event>` waits for the daemon (agents.md §4.3).
func hookBudget(event string) time.Duration {
	switch event {
	case "UserPromptSubmit", "PreToolUse":
		return time.Duration(contract.HookFastPathMs) * time.Millisecond
	case "PermissionRequest":
		return time.Duration(contract.HookPermissionTimeoutS) * time.Second
	case "SessionEnd":
		return time.Duration(contract.HookSessionEndBudgetMs) * time.Millisecond
	case "MessageDisplay":
		// Claude Code shows each batch of lines only once this hook returned: the terminal must not wait.
		return hookDisplayBudget
	}
	return 2 * time.Second
}

// runHookCommand forwards one hook to the daemon. Every failure exits 0 with no output
// (fail-open): the real guard against stale writers is the syncer's fencing.
func runHookCommand(ctx context.Context, e *Env, args []string) int {
	if len(args) != 1 || args[0] == "" {
		return exitOK
	}
	event := args[0]
	input, err := io.ReadAll(io.LimitReader(e.Stdin, maxHookInput+1))
	if err != nil || len(input) > maxHookInput {
		return exitOK
	}
	// A claude that Lunafold's ACP adapter runs loads the same user settings, so it runs these hooks too. Its runner
	// holds the session's lease and reports its turns; a terminal's lease request would refuse the agent's own prompt
	// (agents.md §4.3).
	if e.getenv(contract.ACPAgentEnv) == "1" {
		return exitOK
	}
	if len(input) == 0 {
		input = []byte("{}")
	}
	budget := hookBudget(event)
	if event == "UserPromptSubmit" && e.backgroundOnly() {
		budget = contract.HookPromptMs * time.Millisecond // it may wait for the connection and compare two conversations
	}
	hctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	rep, err := e.client().Hook(hctx, event, input)
	if errors.Is(err, control.ErrDaemonDown) && event == "SessionStart" && e.wakeDaemon(hctx) {
		rep, err = e.client().Hook(hctx, event, input)
	}
	if err != nil || event == "SessionEnd" {
		return exitOK
	}
	if rep.Stdout != nil {
		_, _ = io.WriteString(e.Stdout, *rep.Stdout)
	}
	if rep.Stderr != nil {
		_, _ = io.WriteString(e.Stderr, *rep.Stderr)
	}
	if rep.ExitCode == 2 {
		return 2
	}
	return exitOK
}

// wakeDaemon starts the daemon of a Windows PC when a Claude session begins and none runs (D-427): launchd and systemd
// keep it elsewhere. It waits for its answer as long as ctx lets a hook wait; the daemon starts on without it.
func (e *Env) wakeDaemon(ctx context.Context) bool {
	if e.startTask == nil {
		return false
	}
	if _, err := os.Stat(e.paths().ConfigFile); err != nil {
		return false // not set up any more
	}
	_, err := e.starter().start(ctx)
	return err == nil
}

func runHook(context.Context, *Env, []string) error { return nil } // dispatched by runHookCommand
