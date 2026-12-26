package daemon

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// backend serves the control socket (config.md §3).
type backend struct{ d *Daemon }

var _ control.Backend = (*backend)(nil)

func (b *backend) Status(context.Context) contract.DaemonStatus { return b.d.Node.Status() }

func (b *backend) WatchStatus(fn func()) (cancel func()) { return b.d.watch.add(fn) }

// SetMode forwards PUT /v1/mode with the device token.
func (b *backend) SetMode(ctx context.Context, mode contract.Mode) (contract.ModeResponse, error) {
	return b.d.Node.API.SetMode(ctx, mode)
}

// Sessions is the router's list merged with the wrapped terminals attached here.
func (b *backend) Sessions(ctx context.Context) ([]contract.SessionSummary, error) {
	list, err := b.d.Node.API.ListSessions(ctx)
	if err != nil {
		return nil, err
	}
	me := b.d.Node.DeviceID()
	for i := range list {
		if list[i].Attached != nil {
			continue
		}
		if a := b.d.Node.Engine.Wrappers().Attachment(list[i].SessionID); a != nil {
			list[i].Attached = &contract.SessionAttached{DeviceID: me, Kind: a.Kind, Wrapped: a.Wrapped, Since: b.d.clockNow().UnixMilli()}
		}
	}
	if list == nil {
		list = []contract.SessionSummary{}
	}
	return list, nil
}

// Hook passes a hook call to A2's handler; SessionStart also links the terminal claude to its
// wrapper (agents.md §4.1). Without a handler hooks fail open.
func (b *backend) Hook(ctx context.Context, event string, input json.RawMessage, tuiPID int64) (contract.HookReply, error) {
	if event == "SessionStart" && tuiPID > 0 {
		var in struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(input, &in) == nil && in.SessionID != "" {
			b.d.Node.Engine.Wrappers().MatchChild(tuiPID, in.SessionID)
		}
	}
	switch event {
	case "PermissionRequest", "Notification", "Stop", "StopFailure": // a push can follow in seconds (push.md §1, §2)
		b.d.Node.Engine.LookForOwner()
	}
	if b.d.Node.Hooks == nil {
		return contract.HookReply{ExitCode: 0}, nil
	}
	return b.d.Node.Hooks.Handle(ctx, event, input, tuiPID)
}

func (b *backend) Wrappers() control.WrapperRegistry { return b.d.Node.Engine.Wrappers() }

// targets are the spaces a request names (all when nil); an unknown space is not_found.
func (b *backend) targets(id *string) ([]string, error) {
	var all []string
	for _, s := range b.d.spaces() {
		all = append(all, s.SpaceID)
	}
	if id == nil {
		return all, nil
	}
	if !slices.Contains(all, *id) {
		return nil, contract.NewError(contract.CodeNotFound, "no such space on this laptop")
	}
	return []string{*id}, nil
}

// Flush uploads everything pending now and returns the committed seqs (POST /v1/sync/flush).
func (b *backend) Flush(ctx context.Context, ns *string) (map[string]int64, error) {
	ids, err := b.targets(ns)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, id := range ids {
		seq, err := b.d.Node.Syncer.Flush(ctx, id)
		if err != nil {
			return nil, err
		}
		out[id] = seq
	}
	return out, nil
}

func (b *backend) Pause(_ context.Context, id *string, until time.Time) error {
	ids, err := b.targets(id)
	for _, s := range ids {
		b.d.Node.Syncer.Pause(s, string(contract.SyncPauseUser), until)
	}
	b.d.watch.notify()
	return err
}

func (b *backend) Resume(_ context.Context, id *string) error {
	ids, err := b.targets(id)
	for _, s := range ids {
		b.d.Node.Syncer.Resume(s)
	}
	b.d.watch.notify()
	return err
}

func (b *backend) Rescan(ctx context.Context, id *string) error {
	ids, err := b.targets(id)
	if err != nil {
		return err
	}
	for _, s := range ids {
		if err := b.d.Node.Syncer.Rescan(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func (b *backend) RejectGuard(ctx context.Context, confirmationID string) (contract.GuardConfirmation, error) {
	return b.d.Node.API.RejectGuard(ctx, confirmationID)
}

func (b *backend) Ports(ctx context.Context) (contract.PortsStatus, error) {
	st, err := b.d.Node.API.Ports(ctx)
	return st, olderRouter(err)
}

func (b *backend) OpenPort(ctx context.Context, port int) (contract.Forward, error) {
	if contract.HostOS() == contract.OSWindows { // D-529
		return contract.Forward{}, contract.NewError(contract.CodeNotSupported, "a Windows PC cannot open a port of a server: use a Mac or Linux computer")
	}
	fw, err := b.d.ports.Open(ctx, port)
	return fw, olderRouter(err)
}

// olderRouter names what a 404 of these routes means: a router from before them (files-api.md §13.1).
func olderRouter(err error) error {
	if contract.IsCode(err, contract.CodeNotFound) {
		return contract.NewError(contract.CodeNotSupported, "Your hub needs an update before it can open ports.")
	}
	return err
}

func (b *backend) ClosePort(ctx context.Context, port int) error {
	return b.d.ports.Close(ctx, port)
}

func (b *backend) Doctor(ctx context.Context) ([]contract.DoctorCheck, error) {
	return b.d.doctor(ctx), nil
}

func (b *backend) Whose(ctx context.Context, id string) (control.Whose, error) {
	return b.d.servers.whose(ctx, id)
}

func (b *backend) SayMine(ctx context.Context, id string, saw control.Whose) error {
	return b.d.servers.confirm(ctx, id, saw)
}

func (b *backend) Back(ctx context.Context) control.Back { return b.d.back.answer(ctx) }

func (b *backend) BackLook(ctx context.Context) (items []control.LookItem) {
	for _, w := range b.d.ready.lookAt(ctx) {
		items = append(items, w.LookItem)
	}
	return items
}

func (b *backend) BackLookYes(ctx context.Context, id string) error { return b.d.ready.yes(ctx, id) }

func (b *backend) BackLookNot(ctx context.Context, id string) error { return b.d.ready.refuse(ctx, id) }

func (b *backend) Shutdown() { b.d.Shutdown() }

// testHooks simulate sleep, wake and network loss on a running daemon (LUNAFOLD_TEST_HOOKS=1).
type testHooks struct{ d *Daemon }

func (t testHooks) Power(kind contract.PowerEventKind) error {
	switch kind {
	case contract.PowerWillSleep, contract.PowerWillShutdown, contract.PowerDidWake, contract.PowerDarkWake, contract.PowerDisplayOff:
	default:
		return contract.NewError(contract.CodeBadRequest, "event must be will_sleep, will_shutdown, did_wake, dark_wake or display_off")
	}
	<-t.d.Hub.Dispatch(kind, t.d.sleepBudget())
	return nil
}

func (t testHooks) Network(online bool) error {
	if t.d.netSwitch != nil {
		t.d.netSwitch.offline.Store(!online) // first, so the socket's reconnect dials through
	}
	t.d.Node.WS.SetOnline(online)
	return nil
}

// broadcaster fans status changes out to the SSE streams.
type broadcaster struct {
	mu   sync.Mutex
	next int
	fns  map[int]func()
}

func newBroadcaster() *broadcaster { return &broadcaster{fns: map[int]func(){}} }

func (b *broadcaster) add(fn func()) (cancel func()) {
	b.mu.Lock()
	id := b.next
	b.next++
	b.fns[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.fns, id)
		b.mu.Unlock()
	}
}

func (b *broadcaster) notify() {
	b.mu.Lock()
	fns := make([]func(), 0, len(b.fns))
	for _, fn := range b.fns {
		fns = append(fns, fn)
	}
	b.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}
