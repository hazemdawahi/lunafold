package datasync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/data"
	"github.com/hazemdawahi/lunafold/app/internal/data/disk"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The world of the tests with the real layer, store and pipe: devices with a folder each, a router in memory, and between a
// laptop and a server a line that a test can cut.

const (
	spaceID = "spc_01jx0000000000000000000000"
	macID   = "dev_01jx0000000000000000000001"
	airID   = "dev_01jx0000000000000000000002"
	gpuID   = "dev_01jx0000000000000000000003"

	mib = 1 << 20
	gib = 1 << 30
)

// diskFlush is how the store waits for the drive. No test here cuts the power, and a thousand stories cannot wait for it.
//
//go:linkname diskFlush github.com/hazemdawahi/lunafold/app/internal/data/disk.flush
var diskFlush func(root string, paths []string) error

// inside is an unexported field of the layer or the store.
func inside[T any](of any, name string) *T {
	return (*T)(unsafe.Pointer(reflect.ValueOf(of).Elem().FieldByName(name).UnsafeAddr()))
}

type world struct {
	t     *testing.T
	hub   *fakes.DataMoves
	clock contract.Clock
	// fast leaves out the waits for the drive, and pack is how many small files make a pack.
	fast bool
	pack int

	// trace, when set, gets what the router hears and says, and what changes on the disks.
	trace func(format string, args ...any)

	mu    sync.Mutex
	lines []io.Closer
	made  map[string]time.Time // when the hub took the last version of a data set from a device, by the names of both
}

// newer reports whether a device made a version of the file at a path, or of a pack above it, after a time.
func (w *world) newer(d *device, path string, at time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for {
		if w.made[d.name()+" "+path].After(at) {
			return true
		}
		i := strings.LastIndexByte(path, '/')
		if i < 0 {
			return false
		}
		path = path[:i]
	}
}

type device struct {
	w      *world
	id     string
	kind   contract.DeviceKind
	dir    string
	member *fakes.DataMember
	reach  []string
	start  func(name string, args ...string) (io.ReadWriteCloser, error) // of a laptop's lines; nil: to listen
	listen func() (net.Listener, error)                                  // of a machine
	dial   func(ctx context.Context, peerID string) (net.Conn, error)    // of a laptop's tunnels to other ones; nil: none
	// taken is called after each piece that came.
	taken func()
	use   contract.DataUse // nil: what open says
	// jobs, when set, makes it a Windows PC, as far as another system can be one: DeviceOptions.Jobs. gave is called after each
	// piece that it gave, and pieceRead after each that its store read.
	jobs      func() []JobSpan
	gave      func()
	pieceRead func(bytes int64)

	mu    sync.Mutex
	open  []contract.DataOpen // what programs hold
	held  []string            // the files of which one of them shares nothing, so that nobody else can read them
	busy  []contract.DataProject
	used  []string       // the list of a server's projects; nil: it has all of the folder
	took  string         // a folder of them that a program took away; "": none
	reads map[string]int // how often it read each file, over every restart
	// gone are the files that a program here took away, or wrote over.
	gone  map[string]bool
	free  int64 // of the disk; total is 1 TB
	crash func(op, what string) error

	layer *data.Layer
	store *disk.Store
	loop  *Loop
	end   func()
	left  map[string]string
}

func newWorld(t *testing.T, clock contract.Clock) *world {
	w := &world{t: t, clock: clock, hub: fakes.NewDataMoves(clock), made: map[string]time.Time{}}
	return w
}

// runHub plans until the test ends.
func (w *world) runHub() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.hub.Run(ctx) }()
	return sync.OnceFunc(func() { cancel(); <-done })
}

func (w *world) device(id string, kind contract.DeviceKind, dir string, reach ...string) *device {
	w.t.Helper()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		w.t.Fatal(err)
	}
	d := &device{w: w, id: id, kind: kind, dir: dir, reach: reach, free: 900 * gib, reads: map[string]int{}, gone: map[string]bool{}, member: w.hub.Member(id, kind, spaceID)}
	if err := os.MkdirAll(d.path(""), 0o755); err != nil {
		w.t.Fatal(err)
	}
	d.write(".gitignore", "data/\nruns/\n")
	return d
}

func (d *device) path(rel string) string { return filepath.Join(d.dir, "work", "train", rel) }

func (d *device) name() string {
	return map[string]string{macID: "mac", airID: "air", gpuID: "gpu"}[d.id]
}

// elsewhere is the file sync's answer to a device with a list of projects.
func (d *device) elsewhere(p string, dir bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !contract.NewWithin(d.used, false).Has(p, dir)
}

// waits is its answer for what is in a folder that a program took away.
func (d *device) waits(p string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.took != "" && isUnder(p, d.took)
}

// up starts the device's program.
func (d *device) up() {
	t := d.w.t
	t.Helper()
	use := func(_ context.Context, root string) ([]contract.DataOpen, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		var out []contract.DataOpen
		for _, o := range d.open {
			if o.Path == root || strings.HasPrefix(o.Path, root+string(filepath.Separator)) {
				out = append(out, o)
			}
		}
		return out, nil
	}
	if d.use != nil {
		use = d.use
	}
	self := func() string { return d.id }
	layer, err := data.Open(data.Options{StateDir: d.dir + "/state", Self: self, Role: d.kind, Use: use, Clock: d.w.clock})
	if err != nil {
		t.Fatal(err)
	}
	if d.w.fast {
		(*inside[*bolt.DB](layer, "db")).NoSync = true
	}
	if d.w.pack > 0 {
		*inside[int](layer, "packMin") = d.w.pack
	}
	var runs func(spaceID, path string) bool
	if d.jobs != nil {
		runs = func(spaceID, path string) bool { return runsIn(d.jobs(), spaceID, path) }
	}
	store, err := disk.Open(context.Background(), disk.Options{Runs: runs, Read: d.pieceRead, StateDir: d.dir + "/state", Folder: d.dir + "/work/.lunafold-data", Role: d.kind, Self: self,
		Kind: func(id string) contract.DeviceKind {
			if id == gpuID {
				return contract.DeviceMachine
			}
			return contract.DeviceLaptop
		},
		DeviceName: d.name,
		OwnRule:    func(string, string) ([]byte, bool) { return nil, false },
		Spaces:     func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: spaceID, Path: d.path("")}} },
		Retention:  func() time.Duration { return contract.HistoryRetentionDays * 24 * time.Hour },
		Records:    layer, Use: use, Clock: d.w.clock, Disk: func(string) (int64, int64, error) {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.free, 1024 * gib, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if d.w.fast {
		(*inside[*bolt.DB](store, "db")).NoSync = true
	}
	*inside[func(op, what string) error](store, "before") = d.crash
	if d.jobs != nil {
		*inside[int](store, "only") = 3 // no clone and no link: byMove
	}
	o := Options{Self: d.id, Spaces: func() []string { return []string{spaceID} }, Hub: d.member, Store: RealStore{store},
		Layer: RealLayer{Layer: layer, Keeper: readings{store, d}, Tree: func(string) (lfsync.DataTreeOptions, error) {
			return lfsync.DataTreeOptions{Root: d.path(""), Elsewhere: d.elsewhere, Waits: d.waits,
				Leaves: func(string, int64) bool { return d.jobs != nil }}, nil // no room for a PC's
		}, Jobs: d.jobs, Left: func(_ string, left map[string]string) { d.left = left }},
		Busy: func() []contract.DataProject {
			d.mu.Lock()
			defer d.mu.Unlock()
			return slices.Clone(d.busy)
		},
		Elsewhere: func(_, path string) bool { return d.elsewhere(path, false) },
		Free: func() int64 {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.free
		},
		Reach: func() (out []contract.DataReach) {
			for _, id := range d.reach {
				out = append(out, contract.DataReach{DeviceID: id})
			}
			return out
		},
		Runs:  runs,
		Clock: d.w.clock}
	if d.kind == contract.DeviceLaptop {
		o.Pipe = func(machineID string, background bool, s contract.DataStore) (Pipe, error) {
			if !slices.Contains(d.reach, machineID) {
				return nil, errors.New("no key")
			}
			return datapipe.NewPipe(datapipe.PipeOptions{Host: datapipe.Host{Dir: "/nowhere"}, Self: d.id, Store: counted{s, d}, Start: d.start}), nil
		}
	}
	if d.dial != nil {
		o.Relay = func(ctx context.Context, t contract.DataTransfer, s contract.DataStore) error {
			return datapipe.Between{Self: d.id, Store: counted{s, d}, Dial: d.dial}.Run(ctx, t)
		}
	}
	if d.w.trace != nil {
		o.Hub, o.Store = tracedHub{o.Hub, d}, tracedStore{o.Store, d}
	}
	loop := New(o)
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	wg.Go(func() { _ = loop.Run(ctx) })
	for { // it runs
		loop.mu.Lock()
		runs := loop.ctx != nil
		loop.mu.Unlock()
		if runs {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if d.kind == contract.DeviceMachine {
		l, err := d.listen()
		if err != nil {
			t.Fatal(err)
		}
		s := &datapipe.Server{Self: d.id, Store: counted{loop.Served(), d}, Transfer: loop.Lookup}
		wg.Go(func() {
			if err := s.Serve(ctx, l); err != nil {
				t.Errorf("serve: %v", err)
			}
		})
	}
	d.layer, d.store, d.loop = layer, store, loop
	d.end = sync.OnceFunc(func() {
		d.member.Disconnect()
		cancel()
		wg.Wait()
		_ = store.Close()
		if err := layer.Close(); err != nil {
			t.Error(err)
		}
	})
}

// online is a connection to the router.
func (d *device) online() {
	d.member.Connect(d.loop)
	d.loop.Connected()
}

func (d *device) offline() {
	d.member.Disconnect()
	d.loop.Disconnected()
}

// tracedHub and tracedStore tell a story's log what went on.
type tracedHub struct {
	Hub
	d *device
}

func (h tracedHub) Say(ctx context.Context, cs []contract.DataChange) ([]contract.DataAnswer, error) {
	as, err := h.Hub.Say(ctx, cs)
	for i, c := range cs {
		answer := fmt.Sprint(err)
		if err == nil {
			answer = "none"
			if s := as[i].Set; s != nil {
				answer = fmt.Sprintf("%s v%d %.6s deleted %v", s.Path, s.Version, s.ManifestID, s.DeletedAt != nil)
				if s.ManifestID == c.ManifestID {
					h.d.w.mu.Lock()
					h.d.w.made[h.d.name()+" "+c.Path] = time.Now()
					h.d.w.mu.Unlock()
				}
			}
			if as[i].Error != nil {
				answer += " " + string(as[i].Error.Code)
			}
		}
		h.d.w.trace("  %s says %s %s from %q base %d %.6s: %s", h.d.name(), c.Op, c.Path, c.From, c.Base, c.ManifestID, answer)
	}
	return as, err
}

func (h tracedHub) Hold(ctx context.Context, p contract.DataHold) (contract.DataHoldResult, error) {
	r, err := h.Hub.Hold(ctx, p)
	h.d.w.trace("  %s holds %d, page %v: %+v %v", h.d.name(), p.Count, p.Held, r, err)
	return r, err
}

func (h tracedHub) Moved(ctx context.Context, m contract.DataMoved) error {
	err := h.Hub.Moved(ctx, m)
	h.d.w.trace("  %s: transfer %s is %s %s %v", h.d.name(), m.TransferID[len(m.TransferID)-4:], m.State, m.Code, err)
	return err
}

type tracedStore struct {
	Store
	d *device
}

func (s tracedStore) Place(ctx context.Context, sets ...contract.DataSet) error {
	err := s.Store.Place(ctx, sets...)
	for _, set := range sets {
		s.d.w.trace("  %s places %s v%d %.6s deleted %v: %v", s.d.name(), set.Path, set.Version, set.ManifestID, set.DeletedAt != nil, err)
	}
	return err
}

func (s tracedStore) Move(ctx context.Context, set contract.DataSet, from string) error {
	err := s.Store.Move(ctx, set, from)
	s.d.w.trace("  %s moves %s to %s v%d %.6s: %v", s.d.name(), from, set.Path, set.Version, set.ManifestID, err)
	return err
}

// readings counts what a look reads.
type readings struct {
	contract.DataKeeper
	d *device
}

func (r readings) Keep(ctx context.Context, spaceID, path string) (contract.DataFile, contract.DataStat, error) {
	r.d.mu.Lock()
	r.d.reads[path]++
	held := slices.Contains(r.d.held, path)
	r.d.mu.Unlock()
	if held {
		return contract.DataFile{}, contract.DataStat{}, contract.NewError(contract.CodeLocked, "a program has the file")
	}
	return r.DataKeeper.Keep(ctx, spaceID, path)
}

// counted tells a test of each piece that came.
type counted struct {
	contract.DataStore
	d *device
}

func (c counted) Sink(ctx context.Context, t contract.DataTransfer) (contract.DataSink, error) {
	k, err := c.DataStore.Sink(ctx, t)
	if err != nil {
		return nil, err
	}
	return countedSink{k, c.d}, nil
}

func (c counted) Source(ctx context.Context, t contract.DataTransfer) (contract.DataSource, error) {
	s, err := c.DataStore.Source(ctx, t)
	if err != nil || c.d.gave == nil {
		return s, err
	}
	return countedSource{s, c.d}, nil
}

type countedSource struct {
	contract.DataSource
	d *device
}

func (s countedSource) Pieces(ctx context.Context, from, count int64, fn func([]byte) error) error {
	return s.DataSource.Pieces(ctx, from, count, func(piece []byte) error {
		err := fn(piece)
		s.d.gave()
		return err
	})
}

type countedSink struct {
	contract.DataSink
	d *device
}

func (k countedSink) Take(ctx context.Context, piece []byte) error {
	err := k.DataSink.Take(ctx, piece)
	if err == nil && k.d.taken != nil {
		k.d.taken()
	}
	return err
}

// write writes a file an hour ago, in place of one that is there.
func (d *device) write(rel, text string) {
	d.w.t.Helper()
	d.writeAt(rel, text, d.w.clock.Now().Add(-time.Hour))
}

func (d *device) writeAt(rel, text string, at time.Time) {
	d.w.t.Helper()
	p, tmp := d.path(rel), filepath.Join(d.dir, "new")
	err := errors.Join(os.WriteFile(tmp, []byte(text), 0o644), os.Chtimes(tmp, at, at))
	for n := 0; err == nil && n < 100; n++ {
		if err = errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), patiently(func() error { return os.Rename(tmp, p) })); err == nil {
			return
		} else if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.EINVAL) {
			err = nil // the device just took the folder away, with the last file in it: macOS says either
		}
	}
	d.w.t.Fatal("cannot write ", rel, ": ", err)
}

// patiently does it again for two seconds while Windows says that somebody has the file: it does so in the very moment in which a
// device moves a file to its place.
func patiently(do func() error) error {
	err := do()
	for n := 0; n < 100 && runtime.GOOS == "windows"; n++ {
		if !errors.Is(err, syscall.Errno(32)) && !errors.Is(err, syscall.Errno(5)) { // ERROR_SHARING_VIOLATION, ERROR_ACCESS_DENIED
			break
		}
		time.Sleep(20 * time.Millisecond)
		err = do()
	}
	return err
}

func readFile(p string) (b []byte, err error) {
	err = patiently(func() error { b, err = os.ReadFile(p); return err })
	return b, err
}

// read is the text of a file, "" for none.
func (d *device) read(rel string) string {
	b, err := readFile(d.path(rel))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		d.w.t.Fatal(err)
	}
	return string(b)
}

// texts are the files in the data folders on the disk, by path.
func (d *device) texts() map[string]string {
	d.w.t.Helper()
	out := map[string]string{}
	for _, top := range []string{"data", "runs"} {
		err := filepath.WalkDir(d.path(top), func(p string, e fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err == nil && e.Type().IsRegular() {
				b, err := readFile(p)
				if errors.Is(err, fs.ErrNotExist) {
					return nil // the device took it away meanwhile
				}
				out[filepath.ToSlash(p[len(d.path(""))+1:])] = string(b)
				return err
			}
			return err
		})
		if err != nil {
			d.w.t.Fatal(err)
		}
	}
	return out
}

// kept are the texts in the device's trash whose bytes are there.
func (d *device) kept() map[string]bool {
	d.w.t.Helper()
	trash, err := d.store.Trash()
	if err != nil {
		d.w.t.Fatal(err)
	}
	out := map[string]bool{}
	for _, v := range trash {
		if err := d.store.ReadManifest(v.Set, func(f contract.DataFile) error {
			id := f.ContentID()
			if b, err := os.ReadFile(filepath.Join(v.Folder, "keep", id[:2], id)); err == nil {
				out[string(b)] = true
			}
			return nil
		}); err != nil && !contract.IsCode(err, contract.CodeNotFound) {
			d.w.t.Fatal(err)
		}
	}
	return out
}

// ---------------------------------------------------------------------------------------------
// A line in memory
// ---------------------------------------------------------------------------------------------

// memory is a machine's socket in memory, over every restart of its program.
type memory struct {
	mu     sync.Mutex
	accept chan net.Conn
	closed chan struct{}
}

type memoryListener struct {
	accept chan net.Conn
	closed chan struct{}
	once   func()
}

func (m *memory) listen() (net.Listener, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.accept, m.closed = make(chan net.Conn), make(chan struct{})
	closed := m.closed
	return &memoryListener{m.accept, closed, sync.OnceFunc(func() { close(closed) })}, nil
}

func (m *memoryListener) Accept() (net.Conn, error) {
	select {
	case c := <-m.accept:
		return c, nil
	case <-m.closed:
		return nil, net.ErrClosed
	}
}
func (m *memoryListener) Close() error   { m.once(); return nil }
func (m *memoryListener) Addr() net.Addr { return &net.UnixAddr{} }

func (m *memory) dial() (net.Conn, error) {
	m.mu.Lock()
	accept, closed := m.accept, m.closed
	m.mu.Unlock()
	if accept == nil {
		return nil, net.ErrClosed
	}
	mine, its := net.Pipe()
	select {
	case accept <- its:
		return mine, nil
	case <-closed:
		return nil, net.ErrClosed
	}
}

// joined gives a laptop its line to a machine in memory.
func (w *world) joined(m *memory) func(string, ...string) (io.ReadWriteCloser, error) {
	return func(string, ...string) (io.ReadWriteCloser, error) {
		c, err := m.dial()
		if err != nil {
			return nil, err
		}
		w.mu.Lock()
		w.lines = append(w.lines, c)
		w.mu.Unlock()
		return c, nil
	}
}

// cut ends every line.
func (w *world) cut() {
	w.mu.Lock()
	lines := w.lines
	w.lines = nil
	w.mu.Unlock()
	for _, c := range lines {
		c.Close()
	}
}

// ---------------------------------------------------------------------------------------------
// What a test asks at the end
// ---------------------------------------------------------------------------------------------

// settled says what is not yet as the router has it, "" for nothing: every live data set is on every device in its current
// version, but a conflict copy and what that machine deleted, and nothing else is. A pack's file whose name another one had, a
// data set of its own that is deleted, can be missing until its line changes (data.md §2.3).
func (w *world) settled(devices ...*device) string {
	var bad []string
	want, alone := map[*device]map[string]string{}, map[string]bool{}
	for _, d := range devices {
		want[d] = map[string]string{}
	}
	for _, set := range w.hub.Hub.All(spaceID) {
		if set.Kind == contract.DataFileSet && set.DeletedAt != nil {
			alone[set.Path] = true
		}
		holders := w.hub.Hub.Holders(spaceID, set.Path)
		for _, d := range devices {
			has := holders[d.id]
			switch {
			case set.DeletedAt != nil && has != 0:
				bad = append(bad, fmt.Sprintf("%s holds the deleted %s", d.name(), set.Path))
			case set.DeletedAt != nil:
			case has == 0 && (set.ConflictOf != nil || w.hub.Cleared(d.id, set)):
			case has != set.Version:
				bad = append(bad, fmt.Sprintf("%s has version %d of %s, which is at %d", d.name(), has, set.Path, set.Version))
			default:
				if here, ok := d.layer.Here(spaceID, set.Path); !ok || here.Version != set.Version || here.ManifestID != set.ManifestID {
					bad = append(bad, fmt.Sprintf("%s: %s is %+v here, and %+v at the router", d.name(), set.Path, here, set))
				}
				if err := d.store.ReadManifest(set, func(f contract.DataFile) error {
					want[d][set.FilePath(f.Path)] = f.ContentID()
					return nil
				}); err != nil {
					bad = append(bad, fmt.Sprintf("%s: %s: %v", d.name(), set.Path, err))
				}
			}
		}
	}
	for _, d := range devices {
		texts := d.texts()
		for p, text := range texts {
			var f contract.DataFile
			for n, at := int64(0), int64(0); at < int64(len(text)); n++ {
				size := contract.DataPieceSize(int64(len(text)), n)
				f.Pieces = append(f.Pieces, contract.Chunk{SHA256: contract.SHA256Hex([]byte(text[at : at+size])), Size: size})
				at += size
			}
			if want[d][p] != f.ContentID() {
				bad = append(bad, fmt.Sprintf("%s: the router does not have %s as it is", d.name(), p))
			}
		}
		for p := range want[d] {
			if _, ok := texts[p]; !ok && !alone[p] && !(d.kind == contract.DeviceMachine && d.gone[p]) { // of a pack: a delete there is its own (data.md §4.3)
				bad = append(bad, fmt.Sprintf("%s lacks %s", d.name(), p))
			}
		}
	}
	slices.Sort(bad)
	return strings.Join(bad, "\n")
}

func text(s string, size int) string { return string(bytes.Repeat([]byte(s), size/len(s))) }

func noise(seed uint64, size int) string {
	r, b := rand.New(rand.NewPCG(seed, 3)), make([]byte, size)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return string(b)
}
