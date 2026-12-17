package power

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

func TestDispatchWaitsForEveryAllow(t *testing.T) {
	h := NewHub(nil)
	allow := make(chan func(), 2)
	h.Subscribe(func(ev contract.PowerEvent) { allow <- ev.Allow })
	h.Subscribe(func(ev contract.PowerEvent) { allow <- ev.Allow })
	done := h.Dispatch(contract.PowerWillSleep, time.Minute)
	a1, a2 := <-allow, <-allow
	a1()
	a1()
	select {
	case <-done:
		t.Fatal("done before every subscriber allowed")
	case <-time.After(30 * time.Millisecond):
	}
	a2()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("not done after all allowed")
	}
}

func TestDispatchBudgetEnds(t *testing.T) {
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	h := NewHub(clock)
	var got atomic.Int32
	cancel := h.Subscribe(func(ev contract.PowerEvent) { got.Add(1) })
	done := h.Dispatch(contract.PowerWillShutdown, 20*time.Second)
	time.Sleep(20 * time.Millisecond)
	clock.Advance(19 * time.Second)
	select {
	case <-done:
		t.Fatal("budget ended early")
	case <-time.After(20 * time.Millisecond):
	}
	clock.Advance(time.Second)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("budget did not end the wait")
	}
	cancel()
	if d := h.Dispatch(contract.PowerDidWake, 0); d == nil {
		t.Fatal("nil channel")
	}
	time.Sleep(10 * time.Millisecond)
	if got.Load() != 1 {
		t.Fatalf("deliveries %d", got.Load())
	}
}

func TestWakeEventsHaveNoAllowAndCompleteAtOnce(t *testing.T) {
	h := NewHub(nil)
	evs := make(chan contract.PowerEvent, 2)
	h.Subscribe(func(ev contract.PowerEvent) { evs <- ev })
	<-h.Dispatch(contract.PowerDidWake, 0)
	<-h.Dispatch(contract.PowerDarkWake, 0)
	for i := 0; i < 2; i++ {
		ev := <-evs
		if ev.Allow != nil {
			t.Fatalf("%s has Allow", ev.Kind)
		}
	}
}
