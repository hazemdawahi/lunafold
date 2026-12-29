package datasync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data"
	"github.com/hazemdawahi/lunafold/app/internal/data/disk"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// DeviceOptions are what a laptop and a machine have each in their own way. Functions may be nil where it says so.
type DeviceOptions struct {
	Role     contract.DeviceKind
	StateDir string
	// Folder is a laptop's folder for bytes, "" on a machine (disk.Options.Folder).
	Folder string
	Owner  *contract.FileOwner
	Use    contract.DataUse
	// Pipe opens a laptop's line to a machine, and Reach are the machines that it has a key for; nil on a machine.
	Pipe  func(self, machineID string, background bool, s contract.DataStore) (Pipe, error)
	Reach func() []contract.DataReach
	// Relay does a computer's side of a transfer with another one (Options.Relay); nil: it has no such line.
	Relay func(ctx context.Context, self string, t contract.DataTransfer, s contract.DataStore) error
	// Serve is a machine's end of the pipe, until ctx ends; nil on a laptop. It begins with the router's welcome, before the records
	// are open: a new key is tried as soon as the machine is online.
	Serve func(ctx context.Context, self string, s contract.DataStore, transfer func(id string) (contract.DataTransfer, bool))
	// Working are the folders in which something works now, as space paths; nil: none.
	Working func() []contract.DataProject
	// Jobs are the projects with a command of the owner's other computers, on a Windows PC: only for them what git ignores is
	// opened (data.md §5.2). nil: everything is, at any time.
	Jobs func() []JobSpan
	// NoReach is DataReport.NoReach.
	NoReach bool
	Costly  func() bool             // Options.Costly
	Awake   func() (release func()) // Options.Awake
	// OnCostly calls f when Costly has another answer, until stop; nil: it never does.
	OnCostly func(f func(costly bool)) (stop func())
	// Linked are the workspaces that this device still has, also one whose folder is away; nil: those of the welcome. What is
	// known of any other is forgotten.
	Linked func() []string
	Clock  contract.Clock
	Logger *slog.Logger
	// Disk is disk.Options.Disk, and Quiet is Options.Quiet and data.Options.Settle (ForTests).
	Disk  func(dir string) (free, total int64, err error)
	Quiet time.Duration
}

// Device is the data layer of a laptop or a machine. It works while the file sync runs and the router keeps big files. The
// records are opened in the background, and when they cannot be, all else goes on without big files.
type Device struct {
	o   DeviceOptions
	log *slog.Logger

	mu   sync.Mutex
	news chan struct{} // closed and replaced when run, loop or failed changed

	host *Host // nil: the file sync does not run
	// Of the router, as its last welcome says: whether it keeps big files, and its spaces, with whether names in them differ by
	// more than their case.
	welcomed, keeps bool
	self            string
	spaces          map[string]bool
	connected       bool
	asleep          bool

	run    *run        // what is open, or tries to be; nil: nothing
	last   *run        // the one before, which may still be ending
	loop   *Loop       // nil while the records are not open
	layer  *data.Layer // the one that was open last
	failed bool        // the records could not be opened

	door *run          // Serve, which ends together with run
	shut *run          // the one before, which may still be ending
	gone chan struct{} // has one while records of a workspace that is not here any more may be left

	orders []order // of the router, in their order
	taking bool    // a goroutine takes them

	left   map[string]map[string]string // by workspace, the files that stay here, each with the rule that says why
	paused map[string]bool              // workspaces, for every run
	bytes  atomic.Int64                 // Moved
}

type run struct {
	ctx  context.Context
	end  context.CancelFunc
	done chan struct{}
}

type order struct {
	msg    contract.Message
	answer *wsclient.Deferred
}

// NewDevice returns a device that opens nothing before Start and Welcome.
func NewDevice(o DeviceOptions) *Device {
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Device{o: o, log: slog.New(logsafe.Handler(o.Logger.Handler())).With("component", "data"),
		news: make(chan struct{}), gone: make(chan struct{}, 1), left: map[string]map[string]string{}, paused: map[string]bool{}}
}

// ---------------------------------------------------------------------------------------------
// When it runs
// ---------------------------------------------------------------------------------------------

// Start says that the file sync runs. It opens nothing itself, and returns at once.
func (d *Device) Start(h Host) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run != nil {
		d.stop() // a host is never changed below what runs
	}
	d.host = &h
	d.begin()
}

// Stop ends all of it, and returns when nothing of it uses the file sync any more or ctx ends. What came of a transfer stays.
func (d *Device) Stop(ctx context.Context) {
	d.mu.Lock()
	d.host = nil
	d.stop()
	last, shut := d.last, d.shut
	d.mu.Unlock()
	for _, r := range []*run{last, shut} {
		if r == nil {
			continue
		}
		select {
		case <-r.done:
		case <-ctx.Done():
			d.log.Warn("the big files did not stop in time")
			return
		}
	}
}

// Welcome takes what the router's welcome says of big files. The connection stands with Connected.
func (d *Device) Welcome(w contract.DeviceWelcomeMsg) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.welcomed, d.keeps, d.self, d.spaces = true, w.Data, w.DeviceID, map[string]bool{}
	for _, s := range w.Spaces {
		d.spaces[s.SpaceID] = s.CaseInsensitive
	}
	if !d.keeps {
		d.stop()
		return
	}
	d.openDoor()
	d.begin()
	d.sweep()
}

// Connected and Disconnected say how the connection to the router is.
func (d *Device) Connected() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.connected = true
	if d.loop != nil {
		d.loop.Connected()
	}
}

func (d *Device) Disconnected() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.connected = false
	if d.loop != nil {
		d.loop.Disconnected()
	}
}

// Sleeping says that the computer goes to sleep: nothing here takes time of its last seconds. Woke ends that.
func (d *Device) Sleeping() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asleep = true
	if d.loop != nil {
		d.loop.Sleeping()
	}
}

func (d *Device) Woke() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asleep = false
	if d.loop != nil {
		d.loop.Woke()
	}
}

// Pause says that the owner paused a workspace: its big files stay as they are here until Resume, also over a new Start. The
// router hears it. Neither waits.
func (d *Device) Pause(spaceID string) { d.pause(spaceID, true) }

// Resume lets a workspace go on: a look comes at once.
func (d *Device) Resume(spaceID string) { d.pause(spaceID, false) }

func (d *Device) pause(spaceID string, on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if on {
		d.paused[spaceID] = true
	} else {
		delete(d.paused, spaceID)
	}
	if d.loop != nil {
		d.loop.Pause(slices.Collect(maps.Keys(d.paused)))
	}
}

// otherNetwork: the network began or ceased to cost money.
func (d *Device) otherNetwork() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loop != nil && !d.asleep {
		d.loop.Woke()
	}
}

// tell wakes whoever waits for news. d.mu is held, as in the two below.
func (d *Device) tell() {
	close(d.news)
	d.news = make(chan struct{})
}

func (d *Device) stop() {
	if d.door != nil {
		d.door.end()
		d.shut, d.door = d.door, nil
	}
	if d.run == nil {
		return
	}
	d.run.end()
	d.last, d.run, d.loop, d.failed = d.run, nil, nil, false
	d.tell()
}

func (d *Device) begin() {
	if d.run != nil || d.host == nil || !d.keeps {
		return
	}
	d.openDoor()
	d.run = newRun()
	d.tell()
	go d.work(d.run, *d.host, d.last)
}

func newRun() *run {
	ctx, end := context.WithCancel(context.Background())
	return &run{ctx: ctx, end: end, done: make(chan struct{})}
}

// openDoor begins a machine's end of the pipe. It knows no transfer before the records are open.
func (d *Device) openDoor() {
	if d.o.Serve == nil || d.door != nil {
		return
	}
	d.door = newRun()
	go func(r, before *run, self string) {
		defer close(r.done)
		if before != nil {
			<-before.done
		}
		d.o.Serve(r.ctx, self, door{d}, func(id string) (contract.DataTransfer, bool) {
			if l, _ := d.works(); l != nil {
				return l.Lookup(id)
			}
			return contract.DataTransfer{}, false
		})
	}(d.door, d.shut, d.self)
}

// door is the store of the loop that works now.
type door struct{ d *Device }

func (o door) Source(ctx context.Context, t contract.DataTransfer) (contract.DataSource, error) {
	if l, _ := o.d.works(); l != nil {
		return l.Served().Source(ctx, t)
	}
	return nil, ended()
}

func (o door) Sink(ctx context.Context, t contract.DataTransfer) (contract.DataSink, error) {
	if l, _ := o.d.works(); l != nil {
		return l.Served().Sink(ctx, t)
	}
	return nil, ended()
}

// work opens the records and works until r ends, and tries again as long as they do not open.
func (d *Device) work(r *run, h Host, before *run) {
	defer close(r.done)
	defer r.end()
	if before != nil {
		<-before.done
	}
	said := ""
	for pause := time.Duration(0); r.ctx.Err() == nil; {
		err := d.open(r, h)
		if r.ctx.Err() != nil {
			return
		}
		if why := fmt.Sprint(err); why != said {
			d.log.Warn("big files do not work on this device; everything else goes on", "code", string(contract.CodeOf(err)), "err", err)
			d.log.Debug("why big files do not work", "error", why)
			said = why
		}
		d.mu.Lock()
		if d.run == r {
			d.loop, d.failed = nil, true
			d.tell()
		}
		d.mu.Unlock()
		pause = longer(pause)
		t := d.o.Clock.NewTimer(pause)
		select {
		case <-t.C():
		case <-r.ctx.Done():
		}
		t.Stop()
	}
}

// files is what a look needs of the Syncer.
type files interface {
	// OwnRule is a laptop's own copy of a rule file that a machine changed (disk.Options.OwnRule), and on a server the text of one that
	// went with its folder.
	OwnRule(spaceID, path string) (data []byte, ok bool)
	// DataReady: before it is true, what git tracks may not be here yet, and would be taken for data.
	DataReady(spaceID string) bool
	Told(spaceID string, sets []contract.DataSet) // Options.Told
}

// open opens the records and works with them until r ends. A database that is broken can panic.
func (d *Device) open(r *run, h Host) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = contract.NewError(contract.CodeInternal, fmt.Sprint("the records of the big files are broken: ", p))
		}
	}()
	o := d.o
	synced, ok := h.Syncer.(files)
	syncer, also := h.Syncer.(contract.SyncerData)
	if !ok || !also {
		return contract.NewError(contract.CodeNotSupported, "the file sync does not work with big files")
	}
	var ownRule func(spaceID, path string) ([]byte, bool)
	if o.Role == contract.DeviceLaptop {
		ownRule = synced.OwnRule
	}
	layer, err := data.Open(data.Options{StateDir: o.StateDir, Self: h.Self, Role: o.Role, Known: syncer.Known, Use: o.Use, Settle: o.Quiet,
		Clock: o.Clock, Logger: d.log})
	if err != nil {
		return err
	}
	defer layer.Close()
	var runs func(spaceID, path string) bool
	if o.Jobs != nil {
		runs = d.Runs
	}
	store, err := disk.Open(r.ctx, disk.Options{Runs: runs, StateDir: o.StateDir, Folder: o.Folder, Role: o.Role, Self: h.Self, Kind: h.Kind, DeviceName: h.DeviceName,
		Spaces: h.Spaces, OwnRule: ownRule, Entry: syncer.Entry, Known: syncer.Known, Owner: o.Owner, Retention: func() time.Duration { return contract.HistoryRetentionDays * 24 * time.Hour },
		Records: layer, Use: o.Use, Clock: o.Clock, Logger: d.log, Disk: o.Disk, Read: func(n int64) { d.bytes.Add(n) }})
	if err != nil {
		return err
	}
	defer store.Close()

	real := RealLayer{Layer: layer, Keeper: store, Tree: func(spaceID string) (lfsync.DataTreeOptions, error) {
		root, ok := folder(h, spaceID)
		if !ok {
			return lfsync.DataTreeOptions{}, contract.NewError(contract.CodeUnavailable, "the workspace has no folder here")
		}
		if !synced.DataReady(spaceID) {
			return lfsync.DataTreeOptions{}, contract.NewError(contract.CodeUnavailable, "the file sync has not been through the workspace yet")
		}
		t := lfsync.DataTreeOptions{Root: root, Strict: o.Role == contract.DeviceMachine, CaseInsensitive: d.folds(spaceID),
			Leaves:    func(path string, size int64) bool { return syncer.Leaves(spaceID, path, size) },
			Elsewhere: func(path string, dir bool) bool { return syncer.Elsewhere(spaceID, path, dir) },
			Waits:     func(path string) bool { return syncer.Waits(spaceID, path) },
			OwnRule:   func(path string) ([]byte, bool) { return synced.OwnRule(spaceID, path) }}
		for _, s := range h.Spaces() {
			if s.SpaceID == spaceID && s.Kept != nil {
				t.Kept = s.Look
				if l, ok := s.Kept.(interface{ Folders(spaceID string) []string }); ok {
					t.KeptHere = func() []string { return l.Folders(spaceID) }
				}
				if n, ok := syncer.(contract.SyncerNew); ok {
					t.New = func(path string) bool { return n.New(spaceID, path) }
				}
			}
		}
		return t, nil
	}, Jobs: o.Jobs, Left: func(spaceID string, files map[string]string) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.left[spaceID] = files
	}}
	self := h.Self()
	opts := Options{Self: self, Hub: router{h, syncer, o.Role}, Layer: real, Store: RealStore{store}, Tracked: real.Tracked, Told: synced.Told,
		Reach: o.Reach, NoReach: o.NoReach, Runs: runs, Costly: o.Costly, Awake: o.Awake, Bytes: &d.bytes, Quiet: o.Quiet, Clock: o.Clock, Logger: d.log,
		Spaces: func() (ids []string) {
			for _, s := range h.Spaces() {
				ids = append(ids, s.SpaceID)
			}
			return ids
		},
		Kept:      h.keeps,
		Busy:      func() []contract.DataProject { return d.busy(h) },
		Elsewhere: func(spaceID, path string) bool { return syncer.Elsewhere(spaceID, path, false) },
		Free: func() int64 {
			dirs := []string{o.StateDir}
			for _, s := range h.Spaces() {
				dirs = append(dirs, s.Path)
			}
			return Free(dirs...)
		},
		Ordinary: func(spaceID string, paths []string) {
			if len(paths) > 0 {
				syncer.TakeBack(spaceID, paths)
			}
		}}
	if o.Pipe != nil {
		opts.Pipe = func(machineID string, background bool, s contract.DataStore) (Pipe, error) {
			return o.Pipe(self, machineID, background, s)
		}
	}
	if o.Relay != nil {
		opts.Relay = func(ctx context.Context, t contract.DataTransfer, s contract.DataStore) error {
			return o.Relay(ctx, self, t, s)
		}
	}
	var loop *Loop
	var door *run
	opts.Began = func() { door = d.opened(r, layer, loop) }
	loop = New(opts)
	d.mu.Lock()
	loop.Pause(slices.Collect(maps.Keys(d.paused))) // before its first look
	d.mu.Unlock()
	if o.OnCostly != nil {
		defer o.OnCostly(func(bool) { d.otherNetwork() })()
	}
	var wg sync.WaitGroup
	wg.Go(func() { _ = loop.Run(r.ctx) })
	defer wg.Wait() // before the records close
	<-loop.runs
	wg.Go(func() {
		for {
			select {
			case <-d.gone:
				d.forget(layer)
			case <-r.ctx.Done():
				return
			}
		}
	})
	if door != nil {
		defer func() { <-door.done }() // what came of its transfers is saved before the records close
	}
	<-r.ctx.Done()
	return nil
}

// opened gives the loop to whoever waits for it, and tells it what it missed. door uses it from now on.
func (d *Device) opened(r *run, layer *data.Layer, loop *Loop) (door *run) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run != r {
		return nil
	}
	d.layer, d.loop, d.failed = layer, loop, false
	d.sweep()
	loop.Pause(slices.Collect(maps.Keys(d.paused))) // it may have changed since
	if d.asleep {
		loop.Sleeping()
	}
	if d.connected {
		loop.Connected()
	}
	d.tell()
	d.log.Info("big files work on this device")
	return d.door
}

// sweep has the records looked through for workspaces that are gone. d.mu is held.
func (d *Device) sweep() {
	select {
	case d.gone <- struct{}{}:
	default:
	}
}

// forget forgets the workspaces that this device does not have any more. It waits for a look that runs.
func (d *Device) forget(l *data.Layer) {
	var linked []string
	if d.o.Linked != nil {
		linked = d.o.Linked()
	} else {
		d.mu.Lock()
		for id := range d.spaces {
			linked = append(linked, id)
		}
		d.mu.Unlock()
	}
	gone := map[string]bool{}
	for s := range l.Held() {
		gone[s.SpaceID] = !slices.Contains(linked, s.SpaceID)
	}
	for id, is := range gone {
		if !is {
			continue
		}
		if err := l.Forget(id); err != nil {
			d.log.Warn("the big files of a workspace that is not here any more stay on the list", "spaceId", id, "err", err)
		}
	}
}

func (d *Device) folds(spaceID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	fold, ok := d.spaces[spaceID]
	return fold || !ok // the stricter one while nobody knows
}

// folder is the folder of a space.
func folder(h Host, spaceID string) (string, bool) {
	for _, s := range h.Spaces() {
		if s.SpaceID == spaceID {
			return s.Path, true
		}
	}
	return "", false
}

// busy are the projects in which something works (data-moves.md §3.4).
func (d *Device) busy(h Host) []contract.DataProject {
	if d.o.Working == nil {
		return nil
	}
	kept := func(p contract.DataProject) bool { return h.keeps(p.SpaceID, p.Root) != contract.KeepNone }
	in := slices.DeleteFunc(d.o.Working(), kept)
	for i := range in {
		in[i].Root = project(h, in[i].SpaceID, in[i].Root)
	}
	slices.SortFunc(in, func(a, b contract.DataProject) int {
		return cmp.Or(cmp.Compare(a.SpaceID, b.SpaceID), cmp.Compare(a.Root, b.Root))
	})
	return slices.Compact(in)
}

// project is the project that a folder of a space is in, or the folder itself while it is not here.
func project(h Host, spaceID, cwd string) string {
	at, ok := folder(h, spaceID)
	if !ok {
		return cwd
	}
	space, err := os.OpenRoot(at)
	if err != nil {
		return cwd
	}
	defer space.Close()
	if root, err := envfile.ProjectRoot(space, cwd); err == nil {
		return root
	}
	return cwd
}

// ---------------------------------------------------------------------------------------------
// What the file sync asks (contract.SyncData)
// ---------------------------------------------------------------------------------------------

// Runs is contract.SyncDataRuns. It is false for every file where nobody tells of jobs (DeviceOptions.Jobs).
func (d *Device) Runs(spaceID, path string) bool {
	return d.o.Jobs != nil && runsIn(d.o.Jobs(), spaceID, path)
}

// Refused is the file that this device could not keep under its name, of the data set or below the folder at a space path
// (data-moves.md §5.4): the newest one that its disk named, "" when nobody knows. link: the name is that of a link, which stands
// where a folder has to be.
func (d *Device) Refused(spaceID, path string) (name string, link bool) {
	d.mu.Lock()
	loop := d.loop
	d.mu.Unlock()
	if loop == nil {
		return "", false
	}
	return loop.refused(spaceID, path)
}

// DatabasesInUse is contract.DataInUse.
func (d *Device) DatabasesInUse(ctx context.Context, spaceID, folder string) (dbs []contract.UnsentFile, others bool) {
	l, h := d.works()
	if l == nil {
		return nil, true
	}
	return l.databasesInUse(ctx, spaceID, project(*h, spaceID, folder))
}

func (d *Device) On() (on, known bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.welcomed && !d.keeps {
		return false, true
	}
	return d.loop != nil, d.loop != nil // closed, its files wait: nobody sends one, and nobody deletes one
}

func (d *Device) Has(spaceID, path string) (contract.DataSet, bool) {
	d.mu.Lock()
	l := d.layer
	d.mu.Unlock()
	if l == nil {
		return contract.DataSet{}, false
	}
	set, ok := l.Here(spaceID, path)
	if !ok {
		if _, at, of := l.Stat(spaceID, path); of {
			set, ok = l.Here(spaceID, at)
		}
	}
	return set, ok && set.Version > 0 && set.DeletedAt == nil
}

func (d *Device) Release(ctx context.Context, spaceID, path string, ended int64) (contract.DataStat, error) {
	l, _ := d.works()
	if l == nil {
		return contract.DataStat{}, contract.NewError(contract.CodeLocked, "the records of the big files are not open")
	}
	return l.Release(ctx, spaceID, path, ended)
}

func (d *Device) Scanned(spaceID string) {
	if l, _ := d.works(); l != nil {
		l.Scanned(spaceID)
	}
}

func (d *Device) Changed(spaceID string, paths []string) {
	if l, _ := d.works(); l != nil {
		l.Changed(spaceID, paths)
	}
}

// works is the loop that works now with its host, nil for none.
func (d *Device) works() (*Loop, *Host) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.loop, d.host
}

// ---------------------------------------------------------------------------------------------
// What a session asks (engine.BigFiles)
// ---------------------------------------------------------------------------------------------

// Said is contract.FreshData. It waits for the records too while they are being opened. Where the router keeps no big files,
// nothing of one ever goes anywhere, and nobody has to wait for it.
func (d *Device) Said(ctx context.Context, spaceID, folder string) ([]contract.FreshFile, error) {
	for {
		d.mu.Lock()
		loop, r, host, failed, news := d.loop, d.run, d.host, d.failed, d.news
		none := d.welcomed && !d.keeps
		d.mu.Unlock()
		switch {
		case none:
			return nil, nil
		case r == nil || failed:
			return nil, unanswered("big_files", "their records are not open")
		case loop != nil:
			one, stop := context.WithCancel(ctx)
			defer context.AfterFunc(r.ctx, stop)()
			defer stop()
			return loop.Said(one, spaceID, project(*host, spaceID, folder))
		}
		select {
		case <-news:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Needed waits for the records too while they are being opened, and for nothing where big files do not work.
func (d *Device) Needed(ctx context.Context, spaceID, cwd string) error {
	err := d.whenOpen(ctx, func(ctx context.Context, l *Loop, h Host) error {
		return l.Needed(ctx, spaceID, project(h, spaceID, cwd))
	})
	if errors.Is(err, errClosed) {
		return nil
	}
	return err
}

// errClosed: the records of the big files are not open.
var errClosed = contract.NewError(contract.CodeUnavailable, "big files do not work on this device now")

// whenOpen calls fn with the loop, and waits for the records while they are being opened. errClosed when they are not, or do not
// open in time.
func (d *Device) whenOpen(ctx context.Context, fn func(ctx context.Context, l *Loop, h Host) error) error {
	for {
		d.mu.Lock()
		loop, r, host, failed, news := d.loop, d.run, d.host, d.failed, d.news
		d.mu.Unlock()
		if loop != nil {
			one, stop := context.WithCancel(ctx)
			ended := context.AfterFunc(r.ctx, stop)
			err := fn(one, loop, *host)
			ended()
			stop()
			if err == nil || ctx.Err() != nil || r.ctx.Err() == nil {
				return err
			}
			continue // it closed meanwhile, as when the folders move
		}
		if r == nil || failed {
			return errClosed
		}
		t := d.o.Clock.NewTimer(contract.HandoffSyncStallMs * time.Millisecond)
		select {
		case <-news:
			t.Stop()
		case <-t.C():
			return errClosed
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		}
	}
}

// LookNow looks for big files that changed in a workspace, at once and also for those that did not rest yet, and returns when the
// router has answered all that it found (Loop.LookNow). Any error means that nobody knows whether it was told all. nil too when
// the router keeps no big files.
func (d *Device) LookNow(ctx context.Context, spaceID string) error {
	if d.none() {
		return nil
	}
	return d.whenOpen(ctx, func(ctx context.Context, l *Loop, _ Host) error { return l.LookNow(ctx, spaceID) })
}

// none reports that the router keeps no big files.
func (d *Device) none() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.welcomed && !d.keeps
}

// Only asks the router which files no other device has (data-moves.md §7).
func (d *Device) Only(ctx context.Context) (contract.DataOnly, error) {
	if d.none() {
		return contract.DataOnly{}, nil
	}
	d.mu.Lock()
	host := d.host
	d.mu.Unlock()
	if host == nil {
		return contract.DataOnly{}, errClosed
	}
	return contract.CallResult[contract.DataOnly](ctx, host.Router, &contract.DataOnlyMsg{})
}

// Warnings name the files and folders that stay on this device since no version can hold them, dataLeftMax of a workspace at most.
func (d *Device) Warnings() (out []contract.Warning) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(d.left)) {
		if _, here := d.spaces[id]; !here || !d.keeps {
			continue
		}
		paths := slices.Sorted(maps.Keys(d.left[id]))
		if h := d.host; h != nil {
			paths = slices.DeleteFunc(paths, func(p string) bool { return h.keeps(id, p) != contract.KeepNone })
		}
		for _, p := range paths[:min(len(paths), contract.DataLeftMax)] {
			out = append(out, contract.Warning{Code: contract.WarnInvalidName, Message: "a big file or a folder stays on this device",
				Details: map[string]any{"path": strings.ToValidUTF8(p, "\uFFFD"), "rule": d.left[id][p], "spaceId": id}})
		}
	}
	return out
}

// Moved is how many bytes of big files went over a line of this device, in both directions, or were read for a new version since the
// program began. It grows while something goes on.
func (d *Device) Moved() int64 { return d.bytes.Load() }

// Moving counts the big files of a workspace that go out and come in now.
func (d *Device) Moving(spaceID string) (up, down int) {
	if l, _ := d.works(); l != nil {
		return l.Moving(spaceID)
	}
	return 0, 0
}

func (d *Device) Coming(spaceID, cwd string) []contract.ComingFile {
	l, h := d.works()
	if l == nil {
		return nil
	}
	return l.Coming(spaceID, project(*h, spaceID, cwd))
}

// ---------------------------------------------------------------------------------------------
// The router
// ---------------------------------------------------------------------------------------------

// Take takes a message of the router about big files. They are answered in their order and beside every other message: a transfer
// waits for the answer to a report, which comes over the same connection.
func (d *Device) Take(msg contract.Message) (any, error) {
	o := order{msg: msg, answer: wsclient.NewDeferred()}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.orders = append(d.orders, o)
	if !d.taking {
		d.taking = true
		go d.takeAll()
	}
	return o.answer, nil
}

func (d *Device) takeAll() {
	for {
		d.mu.Lock()
		if len(d.orders) == 0 {
			d.taking, d.orders = false, nil
			d.mu.Unlock()
			return
		}
		o, loop := d.orders[0], d.loop
		d.orders = d.orders[1:]
		d.mu.Unlock()
		o.answer.Resolve(takeOne(loop, o.msg))
	}
}

func takeOne(l *Loop, msg contract.Message) (any, error) {
	if l == nil {
		return nil, contract.NewError(contract.CodeUnavailable, "big files do not work on this device now")
	}
	switch m := msg.(type) {
	case *contract.DataTransferMsg:
		r, err := l.OnTransfer(context.Background(), m.DataTransferOrder)
		if err != nil {
			return nil, err
		}
		return r, nil
	case *contract.DataCancelMsg:
		l.OnCancel(m.TransferID)
	case *contract.DataChangedMsg:
		l.OnChanged(m.DataChanged)
	default:
		return nil, contract.NewError(contract.CodeInvalidMessage, "unexpected message shape")
	}
	return nil, nil
}

// router is the Hub over the device's connection.
type router struct {
	h      Host
	syncer contract.SyncerData
	role   contract.DeviceKind
}

func (r router) Say(ctx context.Context, changes []contract.DataChange) ([]contract.DataAnswer, error) {
	said, err := contract.CallResult[contract.DataSaid](ctx, r.h.Router, &contract.DataSayMsg{DataSay: contract.DataSay{Changes: r.entries(changes)}})
	return said.Answers, err
}

// entries names, beside each file, the version of its index entry that this device knows (data-moves.md §4.5).
func (r router) entries(changes []contract.DataChange) []contract.DataChange {
	changes = slices.Clone(changes)
	dirs := map[string]*lfsync.SpaceDir{}
	defer func() {
		for _, dir := range dirs {
			if dir != nil {
				dir.Close()
			}
		}
	}()
	for i, c := range changes {
		if c.Op != contract.DataPut || c.Kind != contract.DataFileSet {
			continue
		}
		dir, opened := dirs[c.SpaceID]
		if !opened {
			if at, ok := folder(r.h, c.SpaceID); ok {
				dir, _ = lfsync.OpenSpaceDir(at, r.role == contract.DeviceMachine, nil)
			}
			dirs[c.SpaceID] = dir
		}
		var now contract.DataStat // nobody can say that it is the same file
		if dir != nil {
			now, _ = dir.Stat(c.Path)
		}
		changes[i].Entry = r.syncer.Entry(c.SpaceID, c.Path, now)
	}
	return changes
}

func (r router) Hold(ctx context.Context, h contract.DataHold) (contract.DataHoldResult, error) {
	return contract.CallResult[contract.DataHoldResult](ctx, r.h.Router, &contract.DataHoldMsg{DataHold: h})
}

func (r router) Report(ctx context.Context, f contract.DataReport) error {
	_, err := r.h.Router.Call(ctx, &contract.DataReportMsg{DataReport: f})
	return err
}

func (r router) Moved(ctx context.Context, m contract.DataMoved) error {
	_, err := r.h.Router.Call(ctx, &contract.DataMovedMsg{DataMoved: m})
	return err
}

var (
	_ Hub                   = router{}
	_ contract.SyncData     = (*Device)(nil)
	_ contract.SyncDataRuns = (*Device)(nil)
	_ contract.FreshData    = (*Device)(nil)
)

// Keep is Loop.Keep; nothing is under way while the records are not open.
func (d *Device) Keep(ctx context.Context, spaceID string) error {
	if l, _ := d.works(); l != nil {
		return l.Keep(ctx, spaceID)
	}
	return nil
}
