// Package power delivers system power transitions (contract.PowerEvents): IOKit on macOS, none on
// Linux, and Dispatch for the test-only control routes.
package power

import (
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Hub fans power events out to subscribers and collects their Allow calls.
type Hub struct {
	clock contract.Clock

	mu   sync.Mutex
	subs map[int]func(contract.PowerEvent)
	next int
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
	h.mu.Lock()
	fns := make([]func(contract.PowerEvent), 0, len(h.subs))
	for _, fn := range h.subs {
		fns = append(fns, fn)
	}
	h.mu.Unlock()
	done := make(chan struct{})
	needAllow := kind == contract.PowerWillSleep || kind == contract.PowerWillShutdown
	if !needAllow || len(fns) == 0 {
		for _, fn := range fns {
			go fn(contract.PowerEvent{Kind: kind, At: h.clock.Now()})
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
