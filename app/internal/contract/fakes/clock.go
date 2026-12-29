package fakes

import (
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Clock is a manual contract.Clock: time moves only with Advance, which fires due timers and
// tickers in time order (channel sends never block; a full channel drops the tick like time.Ticker).
type Clock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

var _ contract.Clock = (*Clock)(nil)

// NewClock returns a Clock at start.
func NewClock(start time.Time) *Clock { return &Clock{now: start} }

// Now returns the current fake time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Due reports whether a timer waits for the moment at: from then on Advance can go there and nothing misses it.
func (c *Clock) Due(at time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.ContainsFunc(c.timers, func(t *fakeTimer) bool { return t.active && t.at.Equal(at) })
}

// Waits reports whether a timer or a ticker runs: while none does, nobody waits for this clock.
func (c *Clock) Waits() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.ContainsFunc(c.timers, func(t *fakeTimer) bool { return t.active })
}

// Advance moves time forward by d, firing due timers and tickers.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	target := c.now.Add(d)
	for {
		var due []*fakeTimer
		for _, t := range c.timers {
			if t.active && !t.at.After(target) {
				due = append(due, t)
			}
		}
		if len(due) == 0 {
			break
		}
		sort.SliceStable(due, func(i, j int) bool { return due[i].at.Before(due[j].at) })
		t := due[0]
		c.now = t.at
		select {
		case t.ch <- t.at:
		default:
		}
		if t.period > 0 {
			t.at = t.at.Add(t.period)
		} else {
			t.active = false
		}
	}
	c.now = target
}

// NewTimer returns a timer firing after d.
func (c *Clock) NewTimer(d time.Duration) contract.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, ch: make(chan time.Time, 1), at: c.now.Add(d), active: true}
	c.timers = append(c.timers, t)
	return t
}

// NewTicker returns a ticker firing every d.
func (c *Clock) NewTicker(d time.Duration) contract.Ticker {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, ch: make(chan time.Time, 1), at: c.now.Add(d), period: d, active: true}
	c.timers = append(c.timers, t)
	return tickerOf{t}
}

type fakeTimer struct {
	c      *Clock
	ch     chan time.Time
	at     time.Time
	period time.Duration
	active bool
}

func (t *fakeTimer) C() <-chan time.Time { return t.ch }

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := t.active
	t.active = false
	return was
}

func (t *fakeTimer) Reset(d time.Duration) bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := t.active
	t.at, t.active = t.c.now.Add(d), true
	if t.period > 0 {
		t.period = d
	}
	return was
}

type tickerOf struct{ t *fakeTimer }

func (k tickerOf) C() <-chan time.Time   { return k.t.ch }
func (k tickerOf) Stop()                 { k.t.Stop() }
func (k tickerOf) Reset(d time.Duration) { k.t.Reset(d) }
