package sync

import (
	"context"
	"strings"
	gosync "sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// identity is this device as the router described it in the latest welcome: id and name (writer
// of conflict copies), the router clock offset (ULID idempotency keys, guard windows), the spaces'
// caseInsensitive flags and the settings fallback.
type identity struct {
	router contract.RouterClient
	clock  contract.Clock

	mu         gosync.Mutex
	ok         bool
	serverTime int64
	deviceID   string
	deviceName string
	offset     time.Duration
	spaces     map[string]contract.Space
	settings   contract.Settings
}

// refresh reads the current welcome; the clock offset is taken once per welcome.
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
		i.offset = time.UnixMilli(w.ServerTime).Sub(i.clock.Now())
	}
	i.spaces = map[string]contract.Space{}
	for _, sp := range w.Spaces {
		i.spaces[sp.SpaceID] = sp
	}
	i.settings = w.Settings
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
	off := i.offset
	i.mu.Unlock()
	return i.clock.Now().Add(off)
}

// caseInsensitive reports the space's caseInsensitive flag (true when unknown: the safe side).
func (i *identity) caseInsensitive(ns string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	sp, ok := i.spaces[ns]
	return !ok || sp.CaseInsensitive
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
