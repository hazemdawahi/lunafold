package wsclient

import (
	"context"
	"sync"
)

// Deferred lets a handler answer a request later without blocking the messages behind it:
// session.prompt is acked only after the ACP session/prompt was written (stream.md §5).
type Deferred struct {
	once   sync.Once
	done   chan struct{}
	result any
	err    error
}

// NewDeferred returns an unresolved Deferred.
func NewDeferred() *Deferred { return &Deferred{done: make(chan struct{})} }

// Resolve sets the answer; later calls are ignored.
func (d *Deferred) Resolve(result any, err error) {
	d.once.Do(func() {
		d.result, d.err = result, err
		close(d.done)
	})
}

// Done is closed once resolved.
func (d *Deferred) Done() <-chan struct{} { return d.done }

// Wait blocks until resolved or ctx ends.
func (d *Deferred) Wait(ctx context.Context) (any, error) {
	select {
	case <-d.done:
		return d.result, d.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
