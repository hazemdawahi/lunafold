// Package testrouter is a scriptable contract.RouterClient for runtime tests: replies come from a
// function of the request, every message is recorded, and pushes run the registered handlers.
package testrouter

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Router records calls and answers them with Respond.
type Router struct {
	mu        sync.Mutex
	respond   func(msg contract.Message) (any, error)
	sent      []contract.Message
	announced []contract.Message
	handlers  map[string]contract.MessageHandler
	state     contract.ConnState
	welcome   *contract.DeviceWelcomeMsg
	listeners map[int]func(contract.ConnState)
	next      int
	notify    chan struct{}
}

var (
	_ contract.RouterClient = (*Router)(nil)
	_ contract.Announcer    = (*Router)(nil)
)

// New returns a ready router whose calls are acked without result.
func New() *Router {
	return &Router{handlers: map[string]contract.MessageHandler{}, state: contract.ConnReady, listeners: map[int]func(contract.ConnState){}, notify: make(chan struct{}, 1)}
}

// SetRespond sets the reply function (nil result = ack without result).
func (r *Router) SetRespond(fn func(msg contract.Message) (any, error)) {
	r.mu.Lock()
	r.respond = fn
	r.mu.Unlock()
}

func (r *Router) record(msg contract.Message) {
	r.mu.Lock()
	r.sent = append(r.sent, msg)
	r.mu.Unlock()
	select {
	case r.notify <- struct{}{}:
	default:
	}
}

// Call implements contract.RouterClient.
func (r *Router) Call(ctx context.Context, msg contract.Message) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	ready := r.state == contract.ConnReady
	fn := r.respond
	r.mu.Unlock()
	if !ready {
		return nil, contract.NewError(contract.CodeUnavailable, "offline")
	}
	contract.Stamp(msg, "m", time.Now().UnixMilli())
	r.record(msg)
	if fn == nil {
		return nil, nil
	}
	res, err := fn(msg)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	if raw, ok := res.(json.RawMessage); ok {
		return raw, nil
	}
	return contract.Marshal(res)
}

// Announce implements contract.Announcer: msg is recorded before Announce returns, so it comes
// before every message sent after that; Announced lists such messages.
func (r *Router) Announce(ctx context.Context, msg contract.Message) (func() (json.RawMessage, error), error) {
	r.mu.Lock()
	r.announced = append(r.announced, msg)
	r.mu.Unlock()
	raw, err := r.Call(ctx, msg)
	return func() (json.RawMessage, error) { return raw, err }, nil
}

// Announced lists the messages sent through Announce.
func (r *Router) Announced() []contract.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]contract.Message(nil), r.announced...)
}

// Send implements contract.RouterClient.
func (r *Router) Send(msg contract.Message) error {
	r.mu.Lock()
	ready := r.state == contract.ConnReady
	r.mu.Unlock()
	if !ready {
		return contract.NewError(contract.CodeUnavailable, "offline")
	}
	r.record(msg)
	return nil
}

// Handle implements contract.RouterClient.
func (r *Router) Handle(t string, h contract.MessageHandler) {
	r.mu.Lock()
	r.handlers[t] = h
	r.mu.Unlock()
}

// Deliver runs the handler of msg's type like a pushed frame; a *Deferred-like result is
// returned as is.
func (r *Router) Deliver(ctx context.Context, msg contract.Message) (any, error) {
	r.mu.Lock()
	h := r.handlers[msg.MsgType()]
	r.mu.Unlock()
	if h == nil {
		return nil, nil
	}
	return h(ctx, msg)
}

// Welcome implements contract.RouterClient.
func (r *Router) Welcome() (contract.DeviceWelcomeMsg, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.welcome == nil {
		return contract.DeviceWelcomeMsg{}, false
	}
	return *r.welcome, true
}

// SetWelcome stores the welcome returned by Welcome.
func (r *Router) SetWelcome(w contract.DeviceWelcomeMsg) {
	r.mu.Lock()
	r.welcome = &w
	r.mu.Unlock()
}

// State implements contract.RouterClient.
func (r *Router) State() contract.ConnState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

// SetState changes the state and notifies listeners.
func (r *Router) SetState(s contract.ConnState) {
	r.mu.Lock()
	r.state = s
	var fns []func(contract.ConnState)
	for _, fn := range r.listeners {
		fns = append(fns, fn)
	}
	r.mu.Unlock()
	for _, fn := range fns {
		fn(s)
	}
}

// OnState implements contract.RouterClient.
func (r *Router) OnState(fn func(contract.ConnState)) func() {
	r.mu.Lock()
	id := r.next
	r.next++
	r.listeners[id] = fn
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.listeners, id)
		r.mu.Unlock()
	}
}

// Sent returns every recorded message.
func (r *Router) Sent() []contract.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]contract.Message(nil), r.sent...)
}

// OfType returns the recorded messages of one type.
func OfType[T contract.Message](r *Router) []T {
	var out []T
	for _, m := range r.Sent() {
		if v, ok := m.(T); ok {
			out = append(out, v)
		}
	}
	return out
}

// WaitFor polls until cond holds or the timeout passes.
func (r *Router) WaitFor(timeout time.Duration, cond func([]contract.Message) bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond(r.Sent()) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-r.notify:
		case <-time.After(5 * time.Millisecond):
		}
	}
}
