package sync

import (
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestZZCaps plays the seeds of ZZ_SEEDS (numbers with spaces) ZZ_TIMES times each, side by side, and prints the trace of a red one.
func TestZZCaps(t *testing.T) {
	if os.Getenv("ZZ_SEEDS") == "" {
		t.Skip("only for a trace")
	}
	times, _ := strconv.Atoi(os.Getenv("ZZ_TIMES"))
	most, _ := strconv.Atoi(os.Getenv("ZZ_LINES"))
	sky := newStormSky(t)
	for n := range times {
		for _, s := range strings.Fields(os.Getenv("ZZ_SEEDS")) {
			name := s + "x" + strconv.Itoa(n) + "e"
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				seed, _ := strconv.Atoi(s)
				w := newStorm(t, sky, int64(seed), false)
				steps := 80
				if v, err := strconv.Atoi(os.Getenv("ZZ_STEPS")); err == nil {
					steps = v
				} else {
					w.capitals, w.recased = rand.New(rand.NewSource(int64(seed)*15485863)), map[string]bool{}
					w.repository()
				}
				for range steps {
					w.step()
				}
				w.heal()
				w.check()
				zzMu.Lock()
				defer zzMu.Unlock()
				if len(w.problems) > 0 {
					said := zzSaid[name]
					if len(said) > most {
						said = said[len(said)-most:]
					}
					t.Errorf("seed %d:\n  %s\nwhat happened:\n  %s\n%s", seed, strings.Join(w.problems, "\n  "), strings.Join(w.trace, "\n  "), strings.Join(said, "\n"))
				}
				delete(zzSaid, name)
			})
		}
	}
}
