package contract

import (
	"context"
	"errors"
)

// The router's room and its free day end: what goes up first and what waits (state.md §2.5, files-api.md §3.3).

// UploadHeader marks an upload that can wait. Without it the router takes the upload for one that cannot, as from every
// device from before it.
const (
	UploadHeader     = "Lunafold-Upload"
	UploadHeaderWait = "wait"
)

type uploadNowKey struct{}

// WithUpload says for the uploads of ctx whether they cannot wait: for the others Storage sends UploadHeader.
func WithUpload(ctx context.Context, now bool) context.Context {
	return context.WithValue(ctx, uploadNowKey{}, now)
}

// UploadNow reports whether the uploads of ctx cannot wait.
func UploadNow(ctx context.Context) bool {
	now, _ := ctx.Value(uploadNowKey{}).(bool)
	return now
}

type flushFirstKey struct{} // *string: the folder of the one project that goes along, nil for none

// WithFlushFolder marks a Syncer.Flush for a session that goes to another device. The project around rel, the session's
// folder relative to its space, goes up whole, also when it would wait, and no other project that waits.
func WithFlushFolder(ctx context.Context, rel string) context.Context {
	return context.WithValue(ctx, flushFirstKey{}, &rel)
}

// WithFlushChanges marks a Syncer.Flush that sends only what cannot wait, and no project that waits.
func WithFlushChanges(ctx context.Context) context.Context {
	return context.WithValue(ctx, flushFirstKey{}, (*string)(nil))
}

// FlushFolder is the folder that WithFlushFolder named; false when none was.
func FlushFolder(ctx context.Context) (string, bool) {
	rel, _ := ctx.Value(flushFirstKey{}).(*string)
	if rel == nil {
		return "", false
	}
	return *rel, true
}

type flushForKey struct{} // string

// WithFlushFor marks a Syncer.Flush of the project of WithFlushFolder after which a command starts on another device. What that one makes
// of a database of the project does not take the name from a database that changed here (state.md §8.3).
func WithFlushFor(ctx context.Context, device string) context.Context {
	return context.WithValue(ctx, flushForKey{}, device)
}

// FlushFor is the device that WithFlushFor named, "" for none.
func FlushFor(ctx context.Context) string {
	device, _ := ctx.Value(flushForKey{}).(string)
	return device
}

// FlushesAll reports whether a Syncer.Flush of ctx sends every project that waits: it has none of the two marks.
func FlushesAll(ctx context.Context) bool {
	_, marked := ctx.Value(flushFirstKey{}).(*string)
	return !marked
}

// RoomTeller is implemented by a Storage that hears from the router how much uploads that can wait may still store, or
// those that cannot (now): `room` and `roomNow` of its last answer to a check. known is false before the first one, and
// with a router that tells none.
type RoomTeller interface {
	Room(now bool) (free int64, known bool)
}

// BigRoomTeller is implemented by a Storage that hears from the router how much the contents of big files may still take:
// `roomBig` of its last answer to a check (files-api.md §5). known is false as for RoomTeller.
type BigRoomTeller interface {
	RoomBig() (free int64, known bool)
}

// BehindTeller is implemented by a Syncer that knows what of a project the router lacks.
type BehindTeller interface {
	// Behind reports whether something of the project around rel, a folder of space ns, waits here: its first copy is
	// not whole in the router, or the router had no room or no day for a change (SessionRegistration.Behind).
	Behind(ns, rel string) bool
}

// WaitReason is why first copies wait.
type WaitReason string

const (
	WaitForRoom WaitReason = "room"
	WaitForDay  WaitReason = "day"
)

// SyncWaiting are the first copies that wait on a device (stream.md §7.6).
type SyncWaiting struct {
	Bytes int64      `json:"bytes"`
	Files int64      `json:"files"`
	For   WaitReason `json:"for"`
	// Until is when the used-up day ends; only with WaitForDay.
	Until *int64 `json:"until,omitempty"`
	// Names are the projects that wait, and files that wait alone, by their paths ("": the linked folder itself), the
	// largest first, at most syncProblemsMax, and More the others.
	Names []string `json:"names,omitempty"`
	More  *int64   `json:"more,omitempty"`
}

// StorageWaiting is StorageStatus.Waiting: what waits on the device on which most of it waits.
type StorageWaiting struct {
	SyncWaiting
	DeviceID string `json:"deviceId"`
}

// ownRoom: the files are in the hub's own storage, and it has no bucket for what comes.
func (s *DeploymentStatus) ownRoom() bool {
	return s.Storage != nil && s.Storage.Kind == StorageOwn && !s.Storage.Own
}

// Limit is the most that stored files may take: the owner's number, and never more than the hub's own storage has.
func (s *DeploymentStatus) Limit() int64 {
	switch {
	case s.ownRoom():
		return min(s.Settings.StorageBudgetBytes, DoRoomBytes)
	case s.Storage != nil && s.Storage.Kind == StorageOwn: // its bucket is there, and the first upload begins to use it
		return max(s.Settings.StorageBudgetBytes, StorageBudgetBytes)
	}
	return s.Settings.StorageBudgetBytes
}

// FirstRoom is what first copies can still take (files-api.md §3.3): known is false for a hub that does not say.
func (s *DeploymentStatus) FirstRoom() (free int64, known bool) {
	if s.Storage == nil || s.Settings.StorageBudgetBytes <= 0 {
		return 0, false
	}
	if free = s.Limit() - max(s.Storage.UsedBytes, 0); s.ownRoom() {
		free -= DoRoomReserveBytes
	}
	if s.Storage.Full {
		free = 0
	}
	return max(free, 0), true
}

// OlderWork is the owner's answer to where work goes that the router has no room for (config.md §6).
type OlderWork string

// OlderWorkMachines keeps it on his computers.
const OlderWorkMachines OlderWork = "machines"

// SessionKeeper is implemented by an adapter whose agent deletes old conversations from this computer by itself
// (agents.md §4.7). Servers never call it.
type SessionKeeper interface {
	// KeepSessions stops that, once for each choice of the owner, and remembers what was set before.
	KeepSessions(ctx context.Context) error
	// ReleaseSessions puts back what KeepSessions changed, unless somebody changed it since.
	ReleaseSessions(ctx context.Context) error
}

// IsRouterFull reports whether err is about the router's room, and not about the disk of a device: both have the code
// insufficient_storage (files-api.md §3.2, D-811).
func IsRouterFull(err error) bool {
	var e *Error
	return errors.As(err, &e) && routerFull(e.Code, e.Details)
}

// RouterFull is IsRouterFull for an error in a status.
func (b *ErrorBody) RouterFull() bool { return b != nil && routerFull(b.Code, b.Details) }

func routerFull(code ErrorCode, details map[string]any) bool {
	return code == CodeInsufficientStorage &&
		(details["limitName"] == "storageBudgetBytes" || details["limitName"] == "doStorage")
}
