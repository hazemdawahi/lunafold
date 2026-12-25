package cli

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Claude goes on as `lunafold claude --resume` does.
func init() {
	terminals["claude"] = inTerminal{
		program: func(cfg contract.LaptopConfig) string { exe, _ := cfg.Agents.Claude.Executable.Get(); return exe },
		goOn: func(ctx context.Context, e *Env, program, session string) error {
			e.program = program
			return runClaude(ctx, e, []string{"--resume", session})
		},
	}
}
