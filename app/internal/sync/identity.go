package sync

import (
	"context"
	"strings"
	gosync "sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// identity is this device as the router described it in the latest welcome: id and name (writer
// of conflict copies), the router's clock (ULID idempotency keys, guard windows), the spaces'
// caseInsensitive flags and the settings fallback.
type identity struct {
	router contract.RouterClient
	clock  contract.Clock

	mu         gosync.Mutex
	ok         bool
	serverTime int64
	deviceID   string
	deviceName string
	hub        contract.RouterClock
	spaces     map[string]contract.Space
	folds      map[string]bool // caseInsensitive as fixCase keeps it
	settings   contract.Settings
}

// refresh reads the current welcome; the router's clock is taken once per welcome.
func (i *identity) refresh() {
	w, ok := i.router.Welcome()
	if !ok {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.ok && w.ServerTime == i.serverTime && w.DeviceID == i.deviceID {
		return
	}
	i.ok, i.serverTime = true, w.ServerTime
	i.deviceID, i.deviceName = w.DeviceID, w.DeviceName
	if w.ServerTime > 0 {
		i.hub = contract.NewRouterClock(w.ServerTime, i.clock.Now())
	}
	i.spaces = map[string]contract.Space{}
	for _, sp := range w.Spaces {
		i.spaces[sp.SpaceID] = sp
	}
	i.settings = w.Settings
}

// welcomeAt is the hub's time in the latest welcome: another one with each new connection.
func (i *identity) welcomeAt() int64 {
	i.refresh()
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.serverTime
}

func (i *identity) known() bool {
	i.refresh()
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.ok
}

func (i *identity) id() (deviceID, deviceName string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.deviceID, i.deviceName
}

// now is the router's clock as far as this device can tell.
func (i *identity) now() time.Time {
	i.mu.Lock()
	hub := i.hub
	i.mu.Unlock()
	return hub.Now(i.clock.Now())
}

// caseInsensitive reports the space's caseInsensitive flag (true when unknown: the safe side).
func (i *identity) caseInsensitive(ns string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	if folds, kept := i.folds[ns]; kept {
		return folds
	}
	sp, ok := i.spaces[ns]
	return !ok || sp.CaseInsensitive
}

// fixCase has caseInsensitive say first from now on, or with nil what the latest welcome says. It returns that, nil: no welcome named the
// space. other: the latest welcome says something else.
func (i *identity) fixCase(ns string, first *bool) (kept *bool, other bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	sp, ok := i.spaces[ns]
	if first == nil {
		if !ok {
			return nil, false
		}
		first = &sp.CaseInsensitive
	}
	if i.folds == nil {
		i.folds = map[string]bool{}
	}
	i.folds[ns] = *first
	return first, ok && sp.CaseInsensitive != *first
}

// trackedFiles are the files that the router had in the space when it said the welcome (0 when unknown).
func (i *identity) trackedFiles(ns string) int64 {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.spaces[ns].TrackedFiles
}

func (i *identity) welcomeSettings() (contract.Settings, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.settings, i.ok
}

// deviceLister is implemented by HTTPStorage (GET /v1/devices); test doubles may implement it.
type deviceLister interface {
	Devices(ctx context.Context) ([]contract.Device, error)
}

// deviceKinds tells laptops from machines among writers, for the protected-path review
// (state.md §10.4). Unknown devices count as machines: holding a change for review is the safe side.
type deviceKinds struct {
	lister   deviceLister
	clock    contract.Clock
	interval time.Duration

	mu      gosync.Mutex
	kinds   map[string]contract.DeviceKind
	fetched time.Time
	listed  bool // the router answered the last time
}

func newDeviceKinds(st contract.Storage, clock contract.Clock, interval time.Duration) *deviceKinds {
	d := &deviceKinds{clock: clock, interval: interval, kinds: map[string]contract.DeviceKind{}}
	if l, ok := st.(deviceLister); ok {
		d.lister = l
	}
	return d
}

// deviceListMinInterval bounds how often an unknown writer makes the syncer list devices again.
const deviceListMinInterval = time.Minute

// computer reports whether writer is one of the owner's computers; self is this device's id. known is false while the
// router was not heard about it.
func (d *deviceKinds) computer(ctx context.Context, writer, self string) (yes, known bool) {
	if !strings.HasPrefix(writer, contract.IDPrefixDevice) {
		return false, true
	}
	yes = !d.machine(ctx, writer, self)
	d.mu.Lock()
	defer d.mu.Unlock()
	return yes, yes || d.listed
}

// machine reports whether writer is a machine device; self is this device's id.
func (d *deviceKinds) machine(ctx context.Context, writer, self string) bool {
	if writer == "" || writer == self || !strings.HasPrefix(writer, contract.IDPrefixDevice) {
		return false
	}
	d.mu.Lock()
	kind, ok := d.kinds[writer]
	stale := d.clock.Now().Sub(d.fetched) > deviceListMinInterval
	d.mu.Unlock()
	if !ok && stale && d.lister != nil {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		devices, err := d.lister.Devices(cctx)
		cancel()
		d.mu.Lock()
		d.fetched, d.listed = d.clock.Now(), err == nil
		if err == nil {
			for _, dev := range devices {
				d.kinds[dev.DeviceID] = dev.Kind
			}
		}
		kind, ok = d.kinds[writer]
		d.mu.Unlock()
	}
	return !ok || kind == contract.DeviceMachine
}
