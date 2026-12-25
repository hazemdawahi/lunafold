package cli

import "context"

// Codex goes on by its own program: Lunafold has no terminal of its own for it.
func init() {
	terminals["codex"] = inTerminal{goOn: func(_ context.Context, e *Env, program, session string) error {
		return e.runMakers(program, "resume", session)
	}}
}
