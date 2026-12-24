//go:build !race

package keeper

// many is how often a test does a thing that must never go wrong.
func many(n int) int { return n }
