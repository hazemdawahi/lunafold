package node

import (
	"context"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
)

// BigFiles is the data layer of this device, which works beside the file sync (datasync.Device). None of its methods waits but
// Stop, Needed, Release, LookNow and Only.
type BigFiles interface {
	contract.SyncData
	engine.BigFiles
	// Welcome takes what a welcome says of big files. Connected says that its connection stands, Disconnected that it is gone.
	Welcome(w contract.DeviceWelcomeMsg)
	Connected()
	Disconnected()
	// Take takes a message of the router about big files, as a wsclient.Handler does.
	Take(msg contract.Message) (any, error)
	// Start says that the file sync runs. Stop comes before that stops, and returns when nothing uses it any more or ctx ends.
	Start(h datasync.Host)
	Stop(ctx context.Context)
	// Pause leaves the big files of a space as they are until Resume. Moving is how many go out and come in now. None of it waits.
	Pause(spaceID string)
	Resume(spaceID string)
	Moving(spaceID string) (up, down int)
	// Keep says that a folder of a space is kept on one computer now: what goes out of it stops, and it returns once the router
	// has answered what was said of it.
	Keep(ctx context.Context, spaceID string) error
	// LookNow finds what changed without its time to settle, and returns once the router has answered it. Only are the files that
	// no other device has. Moved are the bytes that moved, or that a look read, since the start.
	LookNow(ctx context.Context, spaceID string) error
	Only(ctx context.Context) (contract.DataOnly, error)
	Moved() int64
	// Warnings name what stays on this device.
	Warnings() []contract.Warning
}

// data is Config.Data for those who take nil for none.
func (n *Node) data() (contract.SyncData, engine.BigFiles) {
	if n.cfg.Data == nil {
		return nil, nil
	}
	return n.cfg.Data, n.cfg.Data
}

// warnings are those of Config, and what the big files say.
func (n *Node) warnings() (out []contract.Warning) {
	if n.cfg.Warnings != nil {
		out = n.cfg.Warnings()
	}
	if n.cfg.Data != nil {
		out = slices.Concat(out, n.cfg.Data.Warnings())
	}
	return out
}

// BigFiles is Config.Data.
func (n *Node) BigFiles() BigFiles { return n.cfg.Data }

func (n *Node) handleData() {
	d := n.cfg.Data
	types := []string{contract.DataMsgTransfer, contract.DataMsgCancel, contract.DataMsgChanged}
	if d == nil { // without a handler each of them would get an ack, as if it was done (data-moves.md §2.1)
		for _, t := range types {
			n.WS.Handle(t, func(context.Context, contract.Message) (any, error) {
				return nil, contract.NewError(contract.CodeNotSupported, "this device has no separate way for big files").
					WithDetails(map[string]any{"capability": contract.CapabilityData})
			})
		}
		return
	}
	for _, t := range types {
		n.WS.Handle(t, func(_ context.Context, msg contract.Message) (any, error) { return d.Take(msg) })
	}
	n.WS.OnState(func(s contract.ConnState) {
		if s == contract.ConnReady {
			d.Connected()
		} else {
			d.Disconnected()
		}
	})
}

func (n *Node) startData() {
	if n.cfg.Data != nil {
		for _, sp := range n.syncedSpaces() {
			n.followPause(sp.SpaceID) // before their first look
		}
		n.cfg.Data.Start(datasync.Host{Router: n.WS, Syncer: n.Syncer, Self: n.DeviceID, Kind: n.kindOf,
			DeviceName: func() string { return n.DeviceName(n.DeviceID()) }, Spaces: n.syncedSpaces})
	}
}

// StopData ends what goes on with big files, before the file sync stops: a stop of this device leaves them no time of its own
// (sleepFlushBudgetMs is the sessions'). It returns once nothing goes on or ctx ends.
func (n *Node) StopData(ctx context.Context) {
	if n.cfg.Data != nil {
		n.cfg.Data.Stop(ctx)
	}
}

// syncedSpaces are the spaces that the file sync works in now, each with that folder. One whose folder moved is not among them
// until RestartSync is through.
func (n *Node) syncedSpaces() (out []contract.LocalSpace) {
	spaces := n.syncSpaces()
	roots := rootsOf(spaces, n.Profile())
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, sp := range spaces {
		if at, ok := n.syncRoots[sp.SpaceID]; ok && at == roots[sp.SpaceID] {
			sp.Path = at
			out = append(out, sp)
		}
	}
	return out
}

// Removed reports whether the owner removed a device, as far as this one heard.
func (n *Node) Removed(id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	d, ok := n.names[id]
	return ok && d.RevokedAt != nil
}

// kindOf is the kind of any device. One that is not on the list yet is taken for a computer.
func (n *Node) kindOf(id string) contract.DeviceKind {
	if id == n.DeviceID() {
		return n.cfg.Role
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if d, ok := n.names[id]; ok {
		return d.Kind
	}
	return contract.DeviceLaptop
}
