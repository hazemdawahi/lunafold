package setup

import "github.com/hazemdawahi/lunafold/app/internal/agents/claude"

// holdsKey reports a key in text, which stands at name, also one without a form of its own (state.md §13.7). The rule is one
// for the setup of every agent, and its code came with Claude's.
func holdsKey(name, text string) bool { return claude.HoldsKey(name, text) }
