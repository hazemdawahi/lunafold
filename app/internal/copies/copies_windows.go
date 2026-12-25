// Package copies is the engine of own copies (contracts/copies.md). On Windows there are none yet: its scripts and its git
// run in process groups of their own, and its lock is a flock.
package copies

import "github.com/hazemdawahi/lunafold/app/internal/contract"

// New refuses: own copies do not work on Windows yet.
func New(contract.CopiesDeps) (contract.Copies, error) {
	return nil, contract.NewError(contract.CodeNotSupported, "own copies do not work on Windows yet")
}
