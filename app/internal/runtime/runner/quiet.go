package runner

import (
	"context"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Quiet holds back the hints that other devices' commits send to a machine without work (stream.md §7.6, D-612): each
// one costs the router a pull. The newest hint that waits always goes on in the end.
type Quiet struct {
	ctx   context.Context
	clock contract.Clock

	mu     sync.Mutex
	spaces map[string]*quietSpace // by namespace, the agent state's too
}

type quietSpace struct {
	head int64     // of the newest hint, whether it waits or not
	last time.Time // when a hint went on; zero: the next one goes at once
	wait *quietHint
}

type quietHint struct {
	deliver func(ns string, seq int64)
	gone    chan struct{} // closed when it went on before its time
}

// NewQuiet makes a gate whose waiting hints end with ctx.
func NewQuiet(ctx context.Context, clock contract.Clock) *Quiet {
	return &Quiet{ctx: ctx, clock: clock, spaces: map[string]*quietSpace{}}
}

// Head takes the hint that ns is at seq and calls deliver with the newest one, now or when the gap since the last one is
// over. state: ns is the agent state. leased: a session that reads ns has a lease here, for the agent state any session,
// so nothing waits. deliver is called without a lock, for a hint that waited on a goroutine of its own.
func (q *Quiet) Head(ns string, seq int64, state, leased bool, deliver func(ns string, seq int64)) {
	gap := contract.MachineSpaceIdlePullIntervalMs * time.Millisecond
	if state {
		gap = contract.MachineIdlePullIntervalMs * time.Millisecond
	}
	if leased {
		gap = 0
	}

	q.mu.Lock()
	s := q.spaces[ns]
	if s == nil {
		s = &quietSpace{}
		q.spaces[ns] = s
	}
	if s.wait != nil {
		seq = max(seq, s.head)
	}
	s.head = seq
	left := gap - q.clock.Now().Sub(s.last)
	if s.last.IsZero() || left <= 0 {
		q.passed(s)
		q.mu.Unlock()
		deliver(ns, seq)
		return
	}
	defer q.mu.Unlock()
	if s.wait != nil {
		s.wait.deliver = deliver
		return
	}
	h := &quietHint{deliver: deliver, gone: make(chan struct{})}
	s.wait = h
	timer := q.clock.NewTimer(min(left, gap)) // more than the gap is left when the clock was set back
	go func() {
		defer timer.Stop()
		select {
		case <-timer.C():
			q.release(ns, h)
		case <-h.gone:
		case <-q.ctx.Done():
		}
	}()
}

// Release lets the hint that waits in ns go on now and returns the newest sequence number that a hint named there, 0 for
// none: a session that starts waits until that one is applied.
func (q *Quiet) Release(ns string) int64 { return q.release(ns, nil) }

// Reconnected lets the next hint of each namespace through at once. What waits keeps its time.
func (q *Quiet) Reconnected() {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, s := range q.spaces {
		s.last = time.Time{}
	}
}

// release sends on what waits in ns; with only, when it is still that hint. It returns the newest number of ns.
func (q *Quiet) release(ns string, only *quietHint) int64 {
	q.mu.Lock()
	s := q.spaces[ns]
	if s == nil {
		q.mu.Unlock()
		return 0
	}
	h, head := s.wait, s.head
	if h == nil || only != nil && h != only {
		q.mu.Unlock()
		return head
	}
	q.passed(s)
	q.mu.Unlock()
	h.deliver(ns, head)
	return head
}

// passed notes that a hint of s goes on now, with what waited there. The caller holds the lock.
func (q *Quiet) passed(s *quietSpace) {
	if s.wait != nil {
		close(s.wait.gone)
		s.wait = nil
	}
	s.last = q.clock.Now()
}
