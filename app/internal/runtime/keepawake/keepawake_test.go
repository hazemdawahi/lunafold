//go:build darwin || linux

package keepawake

import (
	"context"
	"testing"
	"time"
)

// waitFor gives a busy computer a minute.
func waitFor(t *testing.T, what string, so func() bool) {
	t.Helper()
	for limit := time.Now().Add(time.Minute); !so(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatalf("%s did not come", what)
		}
	}
}

func hold(t *testing.T) (end context.CancelFunc, over <-chan struct{}) {
	t.Helper()
	old := lookEvery
	lookEvery = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Hold(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done; lookEvery = old })
	return cancel, done
}

// It holds on mains power, lets go on battery, holds again, and lets go with ctx: the system itself says so.
func TestHold(t *testing.T) {
	set := power(t)
	end, over := hold(t)
	waitFor(t, "the lock", func() bool { return len(holders(t)) == 1 })
	first := holders(t)
	time.Sleep(200 * time.Millisecond) // some looks later it is still the same one
	if now := holders(t); len(now) != 1 || len(first) != 1 || now[0] != first[0] {
		t.Errorf("held by %v, then by %v", first, now)
	}
	set(false)
	waitFor(t, "the end on battery", func() bool { return len(holders(t)) == 0 })
	set(true)
	waitFor(t, "the lock again", func() bool { return len(holders(t)) == 1 })
	end()
	<-over
	if left := holders(t); len(left) != 0 {
		t.Errorf("%v still hold", left)
	}
}

func TestHoldOnBattery(t *testing.T) {
	set := power(t)
	set(false)
	end, over := hold(t)
	time.Sleep(300 * time.Millisecond)
	if got := holders(t); len(got) != 0 {
		t.Errorf("held on battery by %v", got)
	}
	end()
	<-over
}

// A lock that somebody ended is not taken again, and a system without one is no error.
func TestHoldEnds(t *testing.T) {
	power(t)
	_, over := hold(t)
	waitFor(t, "the lock", func() bool { return len(holders(t)) == 1 })
	kill(t)
	select {
	case <-over:
	case <-time.After(time.Minute):
		t.Error("Hold goes on without a lock")
	}
	without(t)
	Hold(context.Background())
}
