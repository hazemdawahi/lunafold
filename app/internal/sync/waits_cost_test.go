package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What it costs that many names wait for a command: WAITS_COST=<names>.
func TestWaitsCost(t *testing.T) {
	n := 0
	if _, err := fmt.Sscan(os.Getenv("WAITS_COST"), &n); err != nil {
		t.Skip("only when asked")
	}
	r, a, b, cmd := jobPair(t, contract.DeviceMachine)
	write := func(round int) {
		for i := range n {
			a.write(fmt.Sprintf("proj/data/part %d/file-%05d.json", i/500, i), fmt.Sprintf("{\"round\": %d, \"n\": %d}\n", round, i))
		}
	}
	a.write("proj/a.txt", "one\n")
	write(0)
	r.settle()
	heap := func() float64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return float64(m.HeapAlloc) / 1e6
	}
	disk := func() (out string) {
		_ = filepath.WalkDir(b.stateDir, func(p string, e os.DirEntry, err error) error {
			if st, err2 := e.Info(); err == nil && err2 == nil && e.Type().IsRegular() && st.Size() > 200_000 {
				out += fmt.Sprintf(" %s %.1f MB", filepath.Base(p), float64(st.Size())/1e6)
			}
			return nil
		})
		return out
	}
	say := func(what string, began time.Time) {
		took := time.Since(began)
		ahead, ways, still := 0, 0, 0
		b.inEngine(func(e *engine) { ahead, still = len(e.ahead), len(e.stand.still) })
		_ = ways
		fmt.Fprintf(os.Stderr, "COST %-46s %8.0f ms; ahead %d, still %d, heap %.0f MB,%s\n", what, float64(took.Microseconds())/1000, ahead, still, heap(), disk())
	}
	now := time.Now
	b0 := now()
	b.flush()
	say("a round without a command", b0)
	cmd.begin("proj")
	b0 = now()
	b.flush()
	say("a round, a command, nothing waits", b0)
	for round := 1; round <= 3; round++ {
		write(round)
		a.flush()
		b0 = now()
		b.apply()
		say(fmt.Sprintf("all names come, for the %d. time", round), b0)
		b0 = now()
		b.flush()
		say("a round in which nothing is new", b0)
		for i := range 3 {
			a.write("proj/a.txt", fmt.Sprintf("edit %d %d\n", round, i))
			a.flush()
			b0 = now()
			b.apply()
			say("one save elsewhere comes", b0)
		}
		b0 = now()
		b.write("proj/of the command.txt", fmt.Sprint(round))
		b.flush()
		say("one save here goes up", b0)
		b0 = now()
		b.onEngine(func(_ context.Context, e *engine) error { e.metaDirty = true; e.persist(); return nil })
		say("the state is saved", b0)
	}
	b0 = now()
	b.restart()
	say("a restart while they wait", b0)
	cmd.end("proj")
	b0 = now()
	b.apply()
	say("the command ends", b0)
	r.settle()
	say("the command ends, and all are in", b0)
	b0 = now()
	b.flush()
	say("a round after it", b0)
	if got := b.keptIn(); len(got) > 0 {
		t.Errorf("%d texts were put away", len(got))
	}
	b0 = now()
	b.restart()
	say("a restart after it", b0)
	b0 = now()
	a.write("proj/a.txt", "after it\n")
	a.flush()
	b.apply()
	say("one save elsewhere after it", b0)
	cmd.begin("proj")
	a.write("proj/a.txt", "in the next command\n")
	a.flush()
	b0 = now()
	b.apply()
	say("one save elsewhere in the next command", b0)
	cmd.end("proj")
	b.apply()
	say("the next command ended", b0)
}
