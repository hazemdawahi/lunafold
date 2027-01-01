package sync

import (
	"os"
	"strconv"
)

// firstSeed is 0, or what LUNAFOLD_TEST_SEED says. A random test with a fixed list of numbers adds it to each of them: the same
// stories on every push, and others in a long run. A failure names the number of its story, with this one in it.
func firstSeed() uint64 {
	n, _ := strconv.ParseUint(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 62)
	return n
}
