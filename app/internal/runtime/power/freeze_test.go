package power

import (
	"log/slog"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const sec = time.Second

func TestSleepBudget(t *testing.T) {
	limit := time.Duration(contract.SleepFlushBudgetMs) * time.Millisecond
	for _, c := range []struct{ delayMax, want time.Duration }{
		{5 * sec, 4500 * time.Millisecond}, // logind's default
		{30 * sec, 20 * sec},               // a raised limit: never more than a Mac gets
		{1200 * time.Millisecond, sec},     // never under 1 s
		{0, sec},
	} {
		if got := SleepBudget(limit, c.delayMax); got != c.want {
			t.Errorf("SleepBudget(%v) = %v, want %v", c.delayMax, got, c.want)
		}
	}
}

// WSL gets no logind source (D-186): its kernel release, its distribution's name, or Windows' interop.
func TestIsWSL(t *testing.T) {
	for _, c := range []struct {
		distro, release string
		interop, want   bool
	}{
		{"", "5.15.167.4-microsoft-standard-WSL2\n", false, true},
		{"", "4.4.0-19041-Microsoft\n", false, true},
		{"Ubuntu-24.04", "6.6.36-custom\n", false, true},
		{"", "6.6.36-custom\n", true, true},
		{"", "6.8.0-49-generic\n", false, false},
	} {
		if got := isWSL(c.distro, c.release, c.interop); got != c.want {
			t.Errorf("isWSL(%q, %q, %v) = %v", c.distro, c.release, c.interop, got)
		}
	}
}

// watchRig drives a freeze watch with three fake clocks and counts the wakes it dispatches.
type watchRig struct {
	t     *testing.T
	hub   *Hub
	w     *freezeWatch
	now   clockReading
	wakes chan contract.PowerEvent
}

func newWatchRig(t *testing.T) *watchRig {
	r := &watchRig{t: t, hub: NewHub(nil), wakes: make(chan contract.PowerEvent, 8)}
	r.hub.Subscribe(func(ev contract.PowerEvent) {
		if ev.Kind == contract.PowerDidWake {
			r.wakes <- ev
		}
	})
	r.w = &freezeWatch{hub: r.hub, limit: time.Duration(contract.FreezeDetectMs) * time.Millisecond, tick: freezeTick, log: slog.New(slog.DiscardHandler)}
	r.now = clockReading{mono: 100 * sec, boot: 200 * sec, wall: 1_800_000_000 * sec}
	r.w.step(r.now)
	return r
}

// tick moves the clocks by mono, boot and wall, then lets the watch read them.
func (r *watchRig) tick(mono, boot, wall time.Duration) {
	r.now = clockReading{mono: r.now.mono + mono, boot: r.now.boot + boot, wall: r.now.wall + wall}
	r.w.step(r.now)
}

// running ticks n seconds of a computer that runs.
func (r *watchRig) running(n int) {
	for range n {
		r.tick(sec, sec, sec)
	}
}

func (r *watchRig) expectWakes(n int) {
	r.t.Helper()
	got := 0
	for {
		select {
		case ev := <-r.wakes:
			if !ev.Unannounced {
				continue
			}
			got++
			continue
		case <-time.After(50 * time.Millisecond):
		}
		break
	}
	if got != n {
		r.t.Fatalf("%d unannounced wakes, want %d", got, n)
	}
}

// Each of the three signals finds a pause once; jitter under freezeDetectMs finds none (D-186).
func TestFreezeWatchFindsEachSignalOnce(t *testing.T) {
	for _, c := range []struct {
		name             string
		mono, boot, wall time.Duration
	}{
		{"a late tick (a stopped process)", 7 * sec, 7 * sec, 7 * sec},
		{"a boot clock ahead (a suspend nobody announced)", sec, 9 * sec, 9 * sec},
		{"a wall clock ahead (a paused virtual machine, its clock set afterwards)", sec, sec, 40 * sec},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newWatchRig(t)
			r.running(3)
			r.tick(5800*time.Millisecond, 5800*time.Millisecond, 5800*time.Millisecond) // 4.8 s late: under the limit
			r.expectWakes(0)
			r.tick(c.mono, c.boot, c.wall)
			r.running(3)
			r.expectWakes(1)
		})
	}
}

// A sleep logind announced is woken by logind; the watch adds no second wake, whether its tick
// comes before logind's wake or after it.
func TestFreezeWatchLeavesAnnouncedSleepsToLogind(t *testing.T) {
	r := newWatchRig(t)
	<-r.hub.Dispatch(contract.PowerWillSleep, 0)
	r.tick(sec, 3600*sec, 3600*sec) // the tick comes first
	r.hub.Dispatch(contract.PowerDidWake, 0)
	r.running(2)
	<-r.hub.Dispatch(contract.PowerWillSleep, 0)
	r.hub.Dispatch(contract.PowerDidWake, 0) // logind's wake comes first
	r.tick(sec, 3600*sec, 3600*sec)
	r.running(2)
	r.expectWakes(0)
}

// WSL 2 can resume its paused virtual machine with all three clocks where they stood (R2 of the
// review): the watch sees no pause at all. The stale leases end by the dead socket instead
// (handoff.md §4, D-186); this test pins down what the watch cannot do.
func TestFreezeWatchCannotSeeClocksThatDidNotMove(t *testing.T) {
	r := newWatchRig(t)
	r.running(2)
	r.tick(sec, sec, sec) // hours of pause, then the clocks go on from where they stood
	r.running(2)
	r.expectWakes(0)
}
