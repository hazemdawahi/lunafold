//go:build race

package keeper

// many is how often a test does a thing that must never go wrong. With the race detector each process takes several times as
// long, and a command is four of them, so there it does a tenth.
func many(n int) int { return max(n/10, 1) }
