package sync

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// TestZZOneStorm plays one seed of the server storm again and again, with a server or a third computer. It is never joined.
func TestZZOneStorm(t *testing.T) {
	seed, _ := strconv.ParseUint(os.Getenv("ZZ_SEED"), 10, 64)
	times, _ := strconv.Atoi(os.Getenv("ZZ_TIMES"))
	real := diskFree
	diskFree = func(l *localFS) (int64, error) {
		if free, ok := stormDisks.Load(l.root); ok && free.(*atomic.Int64).Load() >= 0 {
			return free.(*atomic.Int64).Load(), nil
		}
		return real(l)
	}
	t.Cleanup(func() { diskFree = real })
	red := 0
	for i := range times {
		fmt.Fprintf(os.Stderr, "PLAY %d\n", i)
		w := serverStorm(t, seed, stormHow{whole: true, computer: os.Getenv("ZZ_COMPUTER") != ""}, nil)
		if len(w.wrong) > 0 {
			red++
			t.Logf("STATUS play %d: %s", i, strings.Join(w.wrong, " | "))
			if red == 1 {
				t.Logf("STEPS\n%s", stepList(w.steps))
			}
		}
	}
	fmt.Fprintf(os.Stderr, "PLAY %d\n", times)
	t.Logf("STATUS seed %d: red %d of %d", seed, red, times)
}
