package runner

import (
	"context"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	spaceGap = contract.MachineSpaceIdlePullIntervalMs * time.Millisecond
	stateGap = contract.MachineIdlePullIntervalMs * time.Millisecond
)

// wallClock is a clock that somebody sets: its times have no monotonic part.
type wallClock struct {
	contract.Clock
	mu  sync.Mutex
	off time.Duration
}

func (c *wallClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Round(0).Add(c.off)
}

func (c *wallClock) set(off time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.off = off
}

type pass struct {
	ns  string
	seq int64
	at  time.Duration
}

// gate is a Quiet in a bubble of its own time, with what it let through.
type gate struct {
	*Quiet
	clock *wallClock
	start time.Time
	mu    sync.Mutex
	list  []pass
}

func inQuiet(t *testing.T, f func(t *testing.T, g *gate)) {
	synctest.Test(t, func(t *testing.T) {
		ctx, end := context.WithCancel(t.Context())
		defer end()
		g := &gate{clock: &wallClock{Clock: contract.SystemClock}, start: time.Now()}
		g.Quiet = NewQuiet(ctx, g.clock)
		f(t, g)
	})
}

func (g *gate) deliver(ns string, seq int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.list = append(g.list, pass{ns, seq, time.Since(g.start)})
}

func (g *gate) passes() []pass {
	synctest.Wait()
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.list)
}

func (g *gate) want(t *testing.T, want ...pass) {
	t.Helper()
	if got := g.passes(); !slices.Equal(got, want) {
		t.Fatalf("passes %v, want %v", got, want)
	}
}

func TestQuietHoldsBackAnHourOfHints(t *testing.T) {
	const hints = 10_000
	for _, c := range []struct {
		ns    string
		state bool
		gap   time.Duration
		most  int
	}{
		{"space", false, spaceGap, 60},
		{"agent", true, stateGap, 12},
	} {
		inQuiet(t, func(t *testing.T, g *gate) {
			for seq := range int64(hints) {
				g.Head(c.ns, seq+1, c.state, false, g.deliver)
				time.Sleep(time.Hour / hints)
			}
			inHour := 0
			for _, p := range g.passes() {
				if p.at < time.Hour { // the last one that waits can go on as the hour ends
					inHour++
				}
			}
			if inHour != c.most {
				t.Errorf("%s: %d passes in an hour, want %d", c.ns, inHour, c.most)
			}
			time.Sleep(c.gap)
			got := g.passes()
			if last := got[len(got)-1]; last.seq != hints {
				t.Errorf("%s: the last pass is %v, want hint %d", c.ns, last, hints)
			}
			for i, p := range got[1:] {
				if p.at-got[i].at < c.gap || p.seq <= got[i].seq {
					t.Errorf("%s: %v follows %v", c.ns, p, got[i])
				}
			}
		})
	}
}

// Nothing waits with a lease, the agent state neither: a permission that is taken back is for an agent that runs, too.
func TestQuietWithALease(t *testing.T) {
	for state, gap := range map[bool]time.Duration{false: spaceGap, true: stateGap} {
		inQuiet(t, func(t *testing.T, g *gate) {
			g.Head("a", 1, state, true, g.deliver)
			g.Head("a", 2, state, true, g.deliver)
			g.Head("a", 3, state, false, g.deliver)
			g.Head("b", 7, state, false, g.deliver) // another namespace has its own time
			g.Head("b", 8, state, false, g.deliver)
			g.want(t, pass{"a", 1, 0}, pass{"a", 2, 0}, pass{"b", 7, 0})

			time.Sleep(10 * time.Second)
			g.Release("a") // a lease arrives while 3 waits
			g.Release("a")
			g.Release("unknown")
			g.want(t, pass{"a", 1, 0}, pass{"a", 2, 0}, pass{"b", 7, 0}, pass{"a", 3, 10 * time.Second})

			g.Head("a", 6, state, false, g.deliver)
			g.Head("a", 5, state, true, g.deliver) // the newest one, though an older one opens the gate
			time.Sleep(2 * gap)
			g.want(t, pass{"a", 1, 0}, pass{"a", 2, 0}, pass{"b", 7, 0}, pass{"a", 3, 10 * time.Second},
				pass{"a", 6, 10 * time.Second}, pass{"b", 8, gap})
		})
	}
}

// A session that starts waits for the number that Release says.
func TestQuietSaysTheNewestNumber(t *testing.T) {
	inQuiet(t, func(t *testing.T, g *gate) {
		release := func(ns string, want int64) {
			t.Helper()
			if got := g.Release(ns); got != want {
				t.Errorf("Release(%s) = %d, want %d", ns, got, want)
			}
		}
		release("a", 0)
		g.Head("a", 4, false, false, g.deliver)
		release("a", 4) // the hint went on, and its files need not be there yet
		g.Head("a", 5, false, false, g.deliver)
		g.Head("a", 7, false, false, g.deliver)
		release("a", 7)
		release("a", 7)
		release("b", 0)
		g.Reconnected()
		g.Head("a", 6, false, false, g.deliver) // a router that was set back: more than it has never comes
		release("a", 6)
		time.Sleep(2 * spaceGap)
		g.want(t, pass{"a", 4, 0}, pass{"a", 7, 0}, pass{"a", 6, 0})
	})
}

func TestQuietAfterAReconnect(t *testing.T) {
	inQuiet(t, func(t *testing.T, g *gate) {
		g.Head("a", 1, false, false, g.deliver)
		g.Head("a", 2, false, false, g.deliver)
		g.Head("agent", 1, true, false, g.deliver)
		g.Head("b", 1, false, false, g.deliver)
		g.Head("b", 2, false, false, g.deliver)
		time.Sleep(time.Second)
		g.Reconnected()
		g.Head("a", 3, false, false, g.deliver)
		g.Head("a", 4, false, false, g.deliver) // the gate opened once
		g.Head("agent", 2, true, false, g.deliver)
		time.Sleep(2 * spaceGap)
		g.want(t, pass{"a", 1, 0}, pass{"agent", 1, 0}, pass{"b", 1, 0}, pass{"a", 3, time.Second}, pass{"agent", 2, time.Second},
			pass{"b", 2, spaceGap}, // no welcome named it: it keeps its time
			pass{"a", 4, time.Second + spaceGap})
	})
}

func TestQuietWithAClockThatIsSet(t *testing.T) {
	inQuiet(t, func(t *testing.T, g *gate) {
		g.Head("a", 1, false, false, g.deliver)
		g.clock.set(-24 * time.Hour)
		g.Head("a", 2, false, false, g.deliver)
		g.Head("a", 3, false, false, g.deliver)
		time.Sleep(spaceGap)
		g.want(t, pass{"a", 1, 0}, pass{"a", 3, spaceGap}) // one gap, not a day
		g.clock.set(24 * time.Hour)
		g.Head("a", 4, false, false, g.deliver)
		g.want(t, pass{"a", 1, 0}, pass{"a", 3, spaceGap}, pass{"a", 4, spaceGap})
	})
}

func TestQuietEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // which fails when a goroutine stays
		ctx, end := context.WithCancel(t.Context())
		g := &gate{start: time.Now()}
		g.Quiet = NewQuiet(ctx, contract.SystemClock)
		g.Head("a", 1, false, false, g.deliver)
		g.Head("a", 2, false, false, g.deliver)
		end()
		time.Sleep(2 * spaceGap)
		g.want(t, pass{"a", 1, 0})
	})
}

// All at once, from many sides: the newest hint of each space still arrives, and deliver may call the gate again.
func TestQuietLosesNothing(t *testing.T) {
	inQuiet(t, func(t *testing.T, g *gate) {
		names := []string{"a", "b", "c"}
		var mu sync.Mutex
		newest := map[string]int64{}
		deliver := func(ns string, seq int64) {
			g.Release("nobody")
			mu.Lock()
			defer mu.Unlock()
			newest[ns] = max(newest[ns], seq)
		}
		var all sync.WaitGroup
		for w := range int64(8) {
			all.Go(func() {
				for i := range int64(500) {
					ns := names[rand.IntN(len(names))]
					g.Head(ns, 1+i*8+w, ns == "c", rand.IntN(20) == 0, deliver)
					if i%50 == w {
						g.Release(ns)
						g.Reconnected()
					}
					time.Sleep(time.Duration(rand.IntN(3000)) * time.Millisecond)
				}
			})
		}
		all.Wait()
		for i, ns := range names {
			g.Head(ns, int64(10_000+i), ns == "c", false, deliver)
		}
		time.Sleep(stateGap)
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		for i, ns := range names {
			if newest[ns] != int64(10_000+i) {
				t.Errorf("%s ended at %d, want %d", ns, newest[ns], 10_000+i)
			}
		}
	})
}

// The end to end tests have a gap of their own; without their switch it counts for nothing.
func TestQuietGapOfTheTests(t *testing.T) {
	for hooks, waits := range map[string]time.Duration{"1": time.Second, "": spaceGap} {
		t.Setenv("LUNAFOLD_TEST_HOOKS", hooks)
		t.Setenv(TestIdlePullEnv, "1000")
		inQuiet(t, func(t *testing.T, g *gate) {
			g.Head("space", 1, false, false, g.deliver)
			g.Head("space", 2, false, false, g.deliver)
			time.Sleep(spaceGap)
			g.want(t, pass{"space", 1, 0}, pass{"space", 2, waits})
		})
	}
}
