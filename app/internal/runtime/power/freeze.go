package power

import (
	"log/slog"
	"time"
)

// freezeTick is how often the freeze watch reads the clocks.
const freezeTick = time.Second

// clockReading is one reading of the three clocks the freeze watch compares.
type clockReading struct {
	mono time.Duration // CLOCK_MONOTONIC: runs while the process is stopped, not while the kernel is suspended
	boot time.Duration // CLOCK_BOOTTIME: also counts a suspend of this kernel
	wall time.Duration // CLOCK_REALTIME: moves when the time is set
}

// freezeWatch notices that this computer did not run for freezeDetectMs while nothing announced a
// sleep (D-186): a tick that came that late (the process or its virtual machine stood still while
// the monotonic clock ran on), a boot clock that ran that much further than the monotonic clock (a
// suspend logind did not announce), or a wall clock that did (a paused virtual machine whose clock
// was set afterwards). It then dispatches a did_wake marked unannounced.
//
// What it cannot see: a pause after which none of the three clocks moved. WSL 2 can wake that way
// (its clock stays behind until Windows sets it). Then the dead socket ends the stale leases: at
// the next frame without an ack (ackTimeoutMs), the heartbeat or the watchdog (offlineAfterMs), and
// at the latest the fence by the monotonic clock (modes.md §5.5, handoff.md §4).
type freezeWatch struct {
	hub   *Hub
	limit time.Duration
	tick  time.Duration
	log   *slog.Logger

	last   clockReading
	wakes  uint64
	primed bool
}

// step takes the reading of one tick and dispatches the wake it finds.
func (w *freezeWatch) step(now clockReading) {
	sleeping, wakes := w.hub.powerState()
	last, lastWakes, primed := w.last, w.wakes, w.primed
	w.last, w.wakes, w.primed = now, wakes, true
	if !primed {
		return
	}
	ran := now.mono - last.mono
	gap := max(ran-w.tick, now.boot-last.boot-ran, now.wall-last.wall-ran)
	if gap < w.limit {
		return
	}
	if sleeping || wakes != lastWakes {
		// logind (or Windows) announced this sleep: its wake comes, or came, on its own.
		return
	}
	w.log.Warn("this computer did not run and nothing announced it; reconnecting", "pausedMs", gap.Milliseconds())
	w.hub.DispatchUnannouncedWake()
}
