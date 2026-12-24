package proc

import (
	"runtime"
	"testing"
	"testing/synctest"
	"time"
)

// The timers come again and again, and leave nothing behind for the garbage collection that they are there for.
func TestStayAwake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		StayAwake()
		time.Sleep(10 * time.Second)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		time.Sleep(time.Hour)
		runtime.ReadMemStats(&after)
		if n := after.Mallocs - before.Mallocs; n > 3600 {
			t.Errorf("%d allocations in an hour of 7,200 timers", n)
		}
	})
}
