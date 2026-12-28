package daemon

import (
	"context"
	"net"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datalink"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/keepawake"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/netcost"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/tunnel"
)

// bigFiles is this computer's data layer; nil without the capability for it.
func (d *Daemon) bigFiles(caps []contract.Capability, clock contract.Clock) node.BigFiles {
	if !slices.Contains(caps, contract.CapabilityData) {
		return nil
	}
	links := filepath.Join(d.opts.Paths.SecretsDir, "data") // a folder for each machine that this computer has a key for
	log := d.log.With("component", "data")
	first := &datalink.OwnNetworkTry{Dir: links, LaptopID: d.cfg.DeviceID}
	o := datasync.DeviceOptions{Role: contract.DeviceLaptop, StateDir: d.opts.Paths.StateDir, Folder: filepath.Join(d.opts.Paths.Root, "data"),
		Use: inuse.Look(-1, -1), Clock: clock, Logger: d.log,
		Reach: func() []contract.DataReach {
			reach, err := datalink.Links(links)
			if err != nil {
				log.Debug("the keys of the machines cannot be read", "err", err)
			}
			reach = slices.DeleteFunc(reach, func(r contract.DataReach) bool {
				if !d.Node.Removed(r.DeviceID) {
					return false
				}
				if err := datalink.Disconnect(context.Background(), datalink.Options{Dir: links, MachineID: r.DeviceID}); err != nil { // with no host: only the folder goes
					log.Debug("the key of a machine that was removed stays", "err", err)
				}
				return true
			})
			if runtime.GOOS == "darwin" {
				first.See(reach)
			}
			return reach
		},
		Pipe: func(self, machineID string, background bool, s contract.DataStore) (datasync.Pipe, error) {
			return datapipe.NewPipe(datapipe.PipeOptions{Host: datapipe.Host{Dir: filepath.Join(links, machineID)}, Self: self, Store: s,
				Background: background, Clock: clock, Logger: log}), nil
		},
		Relay: func(ctx context.Context, self string, t contract.DataTransfer, s contract.DataStore) error {
			api := d.Node.API
			at := tunnel.Config{RouterURL: api.BaseURL, Token: api.Token, HTTPClient: api.HTTP, UserAgent: api.UserAgent, Clock: clock}
			return datapipe.Between{Self: self, Store: s, Clock: clock, Logger: log, Dial: func(ctx context.Context, peerID string) (net.Conn, error) {
				return tunnel.DialData(ctx, at, peerID)
			}}.Run(ctx, t)
		},
		Working: func() []contract.DataProject { return append(d.Node.Engine.Working(), d.jobFolders()...) },
		Linked:  d.linked,
	}
	if !d.opts.TestHooks { // a test never holds the real computer, and its network is not the test's
		o.Costly, o.OnCostly, o.Awake = netcost.Costly, netcost.OnChange, stayAwake
	} else {
		o = o.ForTests()
	}
	if onPC { // what git ignores is opened only for a job, no server can fetch from here, and a job keeps the PC awake by itself
		o.Jobs, o.NoReach, o.Reach, o.Awake = d.jobSpans, true, nil, nil
	}
	dev := datasync.NewDevice(o)
	d.Hub.Subscribe(func(ev contract.PowerEvent) {
		switch ev.Kind {
		case contract.PowerWillSleep, contract.PowerWillShutdown:
			defer ev.Allow()
			dev.Sleeping()
		case contract.PowerDidWake:
			dev.Woke()
		}
	})
	return dev
}

// linked are the workspaces of config.json, also one whose folder is refused.
func (d *Daemon) linked() (ids []string) {
	d.reloadSpaces()
	d.cmu.Lock()
	defer d.cmu.Unlock()
	for _, s := range d.cfg.Spaces {
		ids = append(ids, s.SpaceID)
	}
	return ids
}

// stayAwake keeps this computer from going to sleep by itself until release.
func stayAwake() (release func()) {
	ctx, release := context.WithCancel(context.Background())
	go keepawake.Hold(ctx)
	return release
}
