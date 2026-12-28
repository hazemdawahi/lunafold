package contract

import (
	"testing"
	"time"
	"unsafe"
)

// moved is t with its wall time moved by wall and its monotonic reading by mono: a clock that somebody sets moves the first
// alone, and so does a computer that sleeps.
func moved(t *testing.T, at time.Time, wall, mono time.Duration) time.Time {
	t.Helper()
	type parts struct { // the fields of time.Time
		wall uint64
		ext  int64
		loc  *time.Location
	}
	w, m := at.Add(wall), at.Add(mono)
	(*parts)(unsafe.Pointer(&w)).ext = (*parts)(unsafe.Pointer(&m)).ext
	if w.Sub(at) != mono || w.Round(0).Sub(at.Round(0)) != wall {
		t.Fatal("this Go keeps a time in another way: moved needs a change")
	}
	return w
}

func TestRouterClock(t *testing.T) {
	const day = 24 * time.Hour
	hub := time.UnixMilli(1_800_000_000_000)
	for _, c := range []struct {
		name             string
		off              time.Duration // how wrong the clock was at the welcome
		wall, mono, want time.Duration // what the two clocks say passed, and what did
	}{
		{"a right clock", 0, time.Minute, time.Minute, time.Minute},
		{"two days ahead, and left so", 2 * day, time.Minute, time.Minute, time.Minute},
		{"two days ahead, then put right", 2 * day, time.Minute - 2*day, time.Minute, time.Minute},
		{"a night of sleep", 0, 8 * time.Hour, time.Minute, 8 * time.Hour},
	} {
		at := time.Now().Add(c.off)
		if got := NewRouterClock(hub.UnixMilli(), at).Now(moved(t, at, c.wall, c.mono)); !got.Equal(hub.Add(c.want)) {
			t.Errorf("%s: %v after the welcome, want %v", c.name, got.Sub(hub), c.want)
		}
	}
	if now := time.Now(); !(RouterClock{}).Now(now).Equal(now) {
		t.Error("without a welcome it is the device's own clock")
	}
}
