// Package power delivers system power transitions (contract.PowerEvents): IOKit on macOS, logind
// and the freeze watch on Linux (D-184, D-186), and Dispatch for the test-only control routes.
package power

import (
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Hub fans power events out to subscribers and collects their Allow calls.
type Hub struct {
	clock contract.Clock

	mu       sync.Mutex
	subs     map[int]func(contract.PowerEvent)
	next     int
	sleeping bool   // a will_sleep was dispatched and no did_wake since
	wakes    uint64 // did_wake events dispatched
}

var _ contract.PowerEvents = (*Hub)(nil)

// NewHub returns an empty hub.
func NewHub(clock contract.Clock) *Hub {
	if clock == nil {
		clock = contract.SystemClock
	}
	return &Hub{clock: clock, subs: map[int]func(contract.PowerEvent){}}
}

// Subscribe implements contract.PowerEvents.
func (h *Hub) Subscribe(fn func(contract.PowerEvent)) (cancel func()) {
	h.mu.Lock()
	id := h.next
	h.next++
	h.subs[id] = fn
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		delete(h.subs, id)
		h.mu.Unlock()
	}
}

// Dispatch delivers kind to every subscriber. For will_sleep and will_shutdown the returned
// channel closes when every subscriber called Allow or budget passed; for other kinds at once.
func (h *Hub) Dispatch(kind contract.PowerEventKind, budget time.Duration) <-chan struct{} {
	return h.dispatch(kind, budget, false)
}

// DispatchUnannouncedWake delivers a did_wake that no system event announced: the freeze watch
// found that the computer did not run (D-186).
func (h *Hub) DispatchUnannouncedWake() {
	h.dispatch(contract.PowerDidWake, 0, true)
}

// powerState tells whether a sleep was announced and not yet followed by a wake, and how many
// wakes were dispatched so far.
func (h *Hub) powerState() (sleeping bool, wakes uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sleeping, h.wakes
}

func (h *Hub) dispatch(kind contract.PowerEventKind, budget time.Duration, unannounced bool) <-chan struct{} {
	h.mu.Lock()
	fns := make([]func(contract.PowerEvent), 0, len(h.subs))
	for _, fn := range h.subs {
		fns = append(fns, fn)
	}
	switch kind {
	case contract.PowerWillSleep:
		h.sleeping = true
	case contract.PowerDidWake:
		h.sleeping = false
		h.wakes++
	}
	h.mu.Unlock()
	done := make(chan struct{})
	needAllow := kind == contract.PowerWillSleep || kind == contract.PowerWillShutdown
	if !needAllow || len(fns) == 0 {
		for _, fn := range fns {
			go fn(contract.PowerEvent{Kind: kind, At: h.clock.Now(), Unannounced: unannounced})
		}
		close(done)
		return done
	}
	var wg sync.WaitGroup
	wg.Add(len(fns))
	at := h.clock.Now()
	for _, fn := range fns {
		var once sync.Once
		ev := contract.PowerEvent{Kind: kind, At: at, Allow: func() { once.Do(wg.Done) }}
		go fn(ev)
	}
	allowed := make(chan struct{})
	go func() {
		wg.Wait()
		close(allowed)
	}()
	go func() {
		t := h.clock.NewTimer(budget)
		defer t.Stop()
		select {
		case <-allowed:
		case <-t.C():
		}
		close(done)
	}()
	return done
}
