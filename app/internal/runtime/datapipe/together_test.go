//go:build !windows

package datapipe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/data"
	"github.com/hazemdawahi/lunafold/app/internal/data/disk"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// All of data.md at once, on two devices of this computer: what is data and what changed (data), its bytes on a disk
// (data/disk), who uses it (data/inuse), and the pipe between them through a stand-in ssh. Only the router's records are a
// fake, and the clock and the size of the disks are the test's.

const gib = 1 << 30

// box is a device: a project whose data git ignores, and the layers that look after it.
type box struct {
	t     *testing.T
	id    string
	kind  contract.DeviceKind
	dir   string
	hub   *fakes.DataHub
	clock *fakes.Clock
	total int64 // the size of its disk
	other int64 // what other programs have on it
	least atomic.Int64

	mu    sync.Mutex
	layer *data.Layer
	store *disk.Store
	tree  *lfsync.DataTree
	taken func() // called after each piece that came
}

func newBox(t *testing.T, hub *fakes.DataHub, clock *fakes.Clock, id string, kind contract.DeviceKind) *box {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &box{t: t, id: id, kind: kind, dir: dir, hub: hub, clock: clock, total: 1024 * gib}
	b.least.Store(b.total)
	if err := os.MkdirAll(b.path(""), 0o755); err != nil {
		t.Fatal(err)
	}
	b.write(".gitignore", []byte("data/\nruns/\n"))
	b.start()
	t.Cleanup(b.stop)
	return b
}

func (b *box) path(rel string) string { return filepath.Join(b.dir, "work", "train", rel) }

func (b *box) start() {
	b.t.Helper()
	use := inuse.Look(-1, -1)
	layer, err := data.Open(data.Options{StateDir: b.dir + "/state", Self: func() string { return b.id }, Role: b.kind, Use: use, Clock: b.clock})
	if err != nil {
		b.t.Fatal(err)
	}
	// Without a Folder a machine's would be the highest one above the space that this user may write: outside of this test.
	store, err := disk.Open(context.Background(), disk.Options{StateDir: b.dir + "/state", Folder: b.dir + "/work/.lunafold-data", Role: b.kind, Self: func() string { return b.id },
		Kind: func(id string) contract.DeviceKind {
			if id == machineID {
				return contract.DeviceMachine
			}
			return contract.DeviceLaptop
		},
		DeviceName: func() string { return string(b.kind) },
		OwnRule:    func(string, string) ([]byte, bool) { return nil, false }, // no machine changed a rule file
		Spaces:     func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: spaceID, Path: b.path("")}} },
		Retention:  func() time.Duration { return contract.HistoryRetentionDays * 24 * time.Hour },
		Records:    layer, Use: use, Clock: b.clock, Disk: b.room})
	if err != nil {
		b.t.Fatal(err)
	}
	tree, err := lfsync.OpenDataTree(lfsync.DataTreeOptions{Root: b.path("")})
	if err != nil {
		b.t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.layer, b.store, b.tree = layer, store, tree
}

func (b *box) stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tree.Close()
	b.store.Close()
	b.layer.Close()
}

// room is a disk of the test's own size with what this device has really written on it. A big file in the project and its clone
// in the store take their room once.
func (b *box) room(string) (free, total int64, err error) {
	free = b.total - b.other
	seen := map[string]bool{}
	filepath.WalkDir(b.dir, func(p string, d fs.DirEntry, err error) error {
		var st syscall.Stat_t
		if err != nil || syscall.Lstat(p, &st) != nil {
			return nil
		}
		if d.Type().IsRegular() && st.Size > mib {
			first := make([]byte, 16) // enough to tell this test's files apart
			if f, err := os.Open(p); err == nil {
				f.Read(first)
				f.Close()
			}
			file := fmt.Sprintf("%d %x", st.Size, first)
			if seen[file] {
				return nil
			}
			seen[file] = true
		}
		free -= st.Blocks * 512
		return nil
	})
	for least := b.least.Load(); free < least && !b.least.CompareAndSwap(least, free); least = b.least.Load() {
	}
	return free, b.total, nil
}

// Source, Sink and the sink's Take make a box the store of its end of the pipe, across a restart.
func (b *box) Source(ctx context.Context, t contract.DataTransfer) (contract.DataSource, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.store.Source(ctx, t)
}

func (b *box) Sink(ctx context.Context, t contract.DataTransfer) (contract.DataSink, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k, err := b.store.Sink(ctx, t)
	return counted{k, b}, err
}

type counted struct {
	contract.DataSink
	b *box
}

func (c counted) Take(ctx context.Context, piece []byte) error {
	err := c.DataSink.Take(ctx, piece)
	if err == nil && c.b.taken != nil {
		c.b.taken()
	}
	return err
}

// write writes a file an hour ago, in place of one that is there.
func (b *box) write(rel string, text []byte) {
	b.t.Helper()
	p, at := b.path(rel), b.clock.Now().Add(-time.Hour)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p+"~", text, 0o644), os.Chtimes(p+"~", at, at), os.Rename(p+"~", p)); err != nil {
		b.t.Fatal(err)
	}
}

func (b *box) read(rel string) []byte {
	b.t.Helper()
	text, err := os.ReadFile(b.path(rel))
	if err != nil {
		b.t.Fatal(err)
	}
	return text
}

// say looks, waits until what changed is settled, and tells the hub. It returns the codes the hub refused with.
func (b *box) say() (refused []contract.ErrorCode) {
	b.t.Helper()
	look := func() data.Look {
		l, err := b.layer.Look(context.Background(), spaceID, b.tree, b.store)
		if err != nil {
			b.t.Fatalf("%s looks: %v", b.kind, err)
		}
		return l
	}
	look()
	b.clock.Advance(contract.DataSettleMs * time.Millisecond)
	for range 5 {
		l := look()
		if len(l.Changes) == 0 {
			break
		}
		for _, c := range l.Changes {
			now, err := b.hub.Say(b.id, b.kind, c)
			if err != nil {
				refused = append(refused, contract.CodeOf(err))
			}
			if err := b.layer.Answer(c, now); err != nil {
				b.t.Fatal(err)
			}
		}
		if refused != nil {
			break
		}
	}
	return refused
}

func (b *box) place(set contract.DataSet) {
	b.t.Helper()
	if err := b.store.Place(context.Background(), set); err != nil {
		b.t.Fatalf("%s places %s: %v", b.kind, set.Path, err)
	}
	b.hub.Holds(b.id, set)
}

func (b *box) record(path string, version int64, home string) contract.DataSet {
	b.t.Helper()
	set, ok := b.hub.Get(spaceID, path)
	if !ok || set.DeletedAt != nil || set.Version != version || set.Home != home {
		b.t.Fatalf("the record of %s is %+v (%v), want version %d by %s", path, set, ok, version, home)
	}
	return set
}

// pair is a laptop and a machine with the pipe between them.
type pair struct {
	t               *testing.T
	laptop, machine *box
	hub             *fakes.DataHub
	sock            string
	pipe            *Pipe
	stopServe       func()

	mu    sync.Mutex
	known map[string]contract.DataTransfer
}

func newPair(t *testing.T) *pair {
	t.Helper()
	clock := fakes.NewClock(time.Now().Truncate(time.Second))
	hub := fakes.NewDataHub(clock)
	p := &pair{t: t, hub: hub, laptop: newBox(t, hub, clock, laptopID, contract.DeviceLaptop), machine: newBox(t, hub, clock, machineID, contract.DeviceMachine),
		sock: newWorld(t, nil, nil).dir, known: map[string]contract.DataTransfer{}}
	withStandIn(t, "ssh", "relay", p.sock)
	p.pipe = NewPipe(PipeOptions{Host: Host{Dir: "/nowhere"}, Self: laptopID, Store: p.laptop, Clock: quickClock})
	t.Cleanup(func() { p.pipe.Close() })
	p.serve()
	t.Cleanup(func() { p.stopServe() })
	return p
}

func (p *pair) serve() {
	p.t.Helper()
	l, err := Listen(p.sock)
	if err != nil {
		p.t.Fatal(err)
	}
	s := &Server{Self: machineID, Store: p.machine, Transfer: func(id string) (contract.DataTransfer, bool) {
		p.mu.Lock()
		defer p.mu.Unlock()
		t, ok := p.known[id]
		return t, ok
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, l) }()
	p.stopServe = sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			p.t.Error(err)
		}
	})
}

// move brings a version from one device to the other, but does not place it. A path that is lost is tried again, as the
// caller of Run does.
func (p *pair) move(set contract.DataSet, from, to *box) error {
	p.t.Helper()
	tr := p.hub.Transfer(set, from.id, to.id)
	p.mu.Lock()
	p.known[tr.TransferID] = tr
	p.mu.Unlock()
	ctx := ctxFor(p.t, 2*time.Minute)
	for {
		err := p.pipe.Run(ctx, tr)
		if !isLost(err) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// bring moves a version and places it.
func (p *pair) bring(set contract.DataSet, from, to *box) {
	p.t.Helper()
	if err := p.move(set, from, to); err != nil {
		p.t.Fatalf("%s to the %s: %v", set.Path, to.kind, err)
	}
	to.place(set)
}

// A dataset of 40 GB (mostly a hole, so it takes no room here) goes to the server by itself. The line is cut after each piece,
// and the server's program is started anew once. Nothing of it is seen in the project before it is whole, and then it is the
// same file.
func TestABigDatasetReachesTheServer(t *testing.T) {
	p := newPair(t)
	const size = 40 * gib
	at := []int64{0, 20 * gib, size - 5} // far apart, or the disk fills the holes
	b := newVersion(t, "x", 1, 9*mib).pieces
	pieces := [][]byte{b[0], b[1], []byte("end!\n")}
	file := p.laptop.path("data/train.bin")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	for i, b := range pieces {
		if _, err := f.WriteAt(b, at[i]); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	then := p.laptop.clock.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(file, then, then); err != nil {
		t.Fatal(err)
	}
	blocks := func(name string) int64 {
		var st syscall.Stat_t
		if err := syscall.Stat(name, &st); err != nil {
			t.Fatal(err)
		}
		return st.Blocks * 512
	}
	if n := blocks(file); n > 64*mib {
		t.Skipf("this disk does not keep holes: %d MB", n/1e6)
	}

	if refused := p.laptop.say(); refused != nil {
		t.Fatal(refused)
	}
	set := p.laptop.record("data/train.bin", 1, laptopID)

	var came atomic.Int64
	p.machine.taken = func() {
		if _, err := os.Lstat(p.machine.path("data")); err == nil {
			t.Error("a part of it is in the project")
		}
		if came.Add(1) == 2 {
			go func() { // the server's program ends in the middle, and starts again
				p.stopServe()
				p.machine.stop()
				p.machine.start()
				p.serve()
			}()
			return
		}
		go p.pipe.Close() // a cut, or the lid
	}
	began := time.Now()
	if err := p.move(set, p.laptop, p.machine); err != nil {
		t.Fatal(err)
	}
	if came.Load() != int64(len(pieces)) {
		t.Errorf("%d pieces came, want each of the %d once", came.Load(), len(pieces))
	}
	p.machine.place(set)
	t.Logf("40 GiB with %d real pieces: %s", came.Load(), time.Since(began).Round(time.Millisecond))

	got := p.machine.path("data/train.bin")
	st, err := os.Stat(got)
	if err != nil || st.Size() != size || !st.ModTime().Equal(then) || st.Mode() != 0o755 {
		t.Fatalf("it arrived as %v, %v", st, err)
	}
	if n := blocks(got); n > 64*mib {
		t.Errorf("the holes are filled: %d MB", n/1e6)
	}
	in, err := os.Open(got)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	for i, want := range pieces {
		b := make([]byte, len(want))
		if _, err := in.ReadAt(b, at[i]); err != nil || !bytes.Equal(b, want) {
			t.Errorf("piece %d is another one (%v)", i, err)
		}
	}
	if refused := p.machine.say(); refused != nil {
		t.Error(refused)
	}
	p.laptop.record("data/train.bin", 1, laptopID) // its arrival is no news
}

// A laptop that slept comes back while the machine still waits on the old line, which nobody has closed. The old one does not
// hold the version: the transfer goes on over the new one, and no piece comes twice.
func TestADeadLineDoesNotHoldAVersion(t *testing.T) {
	p := newPair(t)
	want := bytes.Join(newVersion(t, "x", 1, 20*mib).pieces, nil)
	p.laptop.write("data/a.bin", want)
	p.laptop.say()
	set := p.laptop.record("data/a.bin", 1, laptopID)
	var came atomic.Int64
	p.machine.taken = func() { came.Add(1) }

	tr := p.hub.Transfer(set, laptopID, machineID)
	p.mu.Lock()
	p.known[tr.TransferID] = tr
	p.mu.Unlock()
	src, err := p.laptop.Source(context.Background(), tr)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	old, err := net.Dial("unix", p.sock+"/"+socketName)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	proveTo(t, old, tr)
	readMessageOf(t, old)
	var manifest bytes.Buffer
	if err := src.Manifest(&manifest); err != nil {
		t.Fatal(err)
	}
	old.Write(frameOf(frameBytes, manifest.Bytes()))
	old.Write(frameOf(frameBytes, nil))
	if m := readMessageOf(t, old); m.Count == nil || *m.Count != 5 {
		t.Fatalf("the machine asks for %+v", m)
	}
	if err := src.Pieces(context.Background(), 0, 1, func(b []byte) error { _, err := old.Write(frameOf(frameBytes, b)); return err }); err != nil {
		t.Fatal(err)
	}

	if err := p.pipe.Run(ctxFor(t, time.Minute), tr); err != nil {
		t.Fatal(err)
	}
	p.machine.place(set)
	if !bytes.Equal(p.machine.read("data/a.bin"), want) {
		t.Error("it is another file")
	}
	if came.Load() != 5 {
		t.Errorf("%d pieces came, want 5", came.Load())
	}
}

// A training writes its checkpoint anew. Each comes home, the one before waits in the laptop's trash, and what a session or a
// training clears on the server stays on the laptop.
func TestResultsComeHome(t *testing.T) {
	p := newPair(t)
	first, second := bytes.Repeat([]byte("first "), mib/2), bytes.Repeat([]byte("second"), mib/2)
	p.machine.write("runs/last.pt", first)
	p.machine.write("runs/log.txt", []byte("epoch 1\n"))
	p.machine.say()
	p.bring(p.laptop.record("runs/last.pt", 1, machineID), p.machine, p.laptop)
	p.bring(p.laptop.record("runs/log.txt", 1, machineID), p.machine, p.laptop)
	if !bytes.Equal(p.laptop.read("runs/last.pt"), first) || string(p.laptop.read("runs/log.txt")) != "epoch 1\n" {
		t.Fatal("the first checkpoint did not come home")
	}

	p.machine.clock.Advance(48 * time.Hour)
	p.machine.write("runs/last.pt", second)
	p.machine.say()
	set := p.laptop.record("runs/last.pt", 2, machineID)
	p.bring(set, p.machine, p.laptop)
	if !bytes.Equal(p.laptop.read("runs/last.pt"), second) {
		t.Fatal("the second checkpoint did not come home")
	}
	trash, err := p.laptop.store.Trash()
	if err != nil || len(trash) != 1 || trash[0].Set.Version != 1 {
		t.Fatalf("the laptop's trash: %+v, %v", trash, err)
	}

	if err := os.RemoveAll(p.machine.path("runs")); err != nil {
		t.Fatal(err)
	}
	p.machine.say()
	p.laptop.record("runs/last.pt", 2, machineID)
	if refused := p.laptop.say(); refused != nil || !bytes.Equal(p.laptop.read("runs/last.pt"), second) {
		t.Errorf("the server's delete reached the laptop (%v)", refused)
	}
	if trash, err := p.machine.store.Trash(); err != nil || !slices.ContainsFunc(trash, func(w disk.Trashed) bool { return w.Set.Version == 2 && w.Deleted }) {
		t.Errorf("the server's trash: %+v, %v", trash, err)
	}
	if held := p.hub.Holders(spaceID, "runs/last.pt"); held[laptopID] != 2 || held[machineID] != 0 {
		t.Errorf("held by %v", held)
	}
}

// Both devices change the same file. Nothing is lost: the laptop has both versions afterwards.
func TestBothChangeTheSameFile(t *testing.T) {
	p := newPair(t)
	text := func(s string) []byte { return bytes.Repeat([]byte(s), 3*mib/len(s)) }
	p.laptop.write("data/labels.bin", text("both"))
	p.laptop.say()
	p.bring(p.laptop.record("data/labels.bin", 1, laptopID), p.laptop, p.machine)

	p.laptop.clock.Advance(24 * time.Hour)
	p.machine.write("data/labels.bin", text("server"))
	p.laptop.write("data/labels.bin", text("laptop"))
	p.machine.say()
	if refused := p.laptop.say(); !slices.Contains(refused, contract.CodeConflict) {
		t.Fatalf("the laptop's change was taken: %v", refused)
	}
	p.bring(p.laptop.record("data/labels.bin", 2, machineID), p.machine, p.laptop)
	if !bytes.Equal(p.laptop.read("data/labels.bin"), text("server")) {
		t.Error("the laptop does not have the server's version")
	}
	names, err := filepath.Glob(p.laptop.path("data/labels*"))
	if err != nil || len(names) != 2 {
		t.Fatalf("the laptop has %q, %v", names, err)
	}
	for _, name := range names {
		if filepath.Base(name) == "labels.bin" {
			continue
		}
		if b, err := os.ReadFile(name); err != nil || !bytes.Equal(b, text("laptop")) || !strings.Contains(name, "conflict") {
			t.Errorf("%s is not the laptop's own version (%v)", name, err)
		}
	}
}

// Three versions that fit one by one and not together, on a disk with little room: what does not fit is refused before its
// first piece, and the disk never goes below its reserve.
func TestADiskWithLittleRoom(t *testing.T) {
	p := newPair(t)
	m := p.machine
	m.total = gib
	m.other = 0
	free, _, _ := m.room("")
	m.other = free - gib*contract.DiskReservePercent/100 - 20*mib // room for 20 MB
	m.least.Store(m.total)
	var refused, placed int
	for i := range 3 {
		name := fmt.Sprintf("data/%d.bin", i)
		p.laptop.write(name, bytes.Repeat([]byte{byte(i + 1)}, 9*mib))
	}
	p.laptop.say()
	var pieces atomic.Int64
	m.taken = func() { pieces.Add(1) }
	for i := range 3 {
		set := p.laptop.record(fmt.Sprintf("data/%d.bin", i), 1, laptopID)
		before := pieces.Load()
		switch err := p.move(set, p.laptop, m); {
		case err == nil:
			m.place(set)
			placed++
		case contract.IsCode(err, contract.CodeInsufficientStorage):
			refused++
			if n := pieces.Load() - before; n != 0 {
				t.Errorf("%d pieces came of a version that does not fit", n)
			}
		default:
			t.Fatal(err)
		}
	}
	if placed != 2 || refused != 1 {
		t.Errorf("%d came and %d were refused", placed, refused)
	}
	if least := m.least.Load(); least < gib*contract.DiskReservePercent/100 {
		t.Errorf("only %d MB of %d were free once", least/mib, m.total/mib)
	}
}

// What a program put beside the data to get something out, or in: a link to a key on either side is no part of a version.
func TestALinkGoesNowhere(t *testing.T) {
	p := newPair(t)
	secret := filepath.Join(p.machine.dir, "secret")
	if err := os.WriteFile(secret, bytes.Repeat([]byte("key"), mib), 0o600); err != nil {
		t.Fatal(err)
	}
	p.machine.write("runs/a.pt", bytes.Repeat([]byte("a"), 2*mib))
	for link, to := range map[string]string{"runs/k.pt": secret, "runs/all": p.machine.dir} {
		if err := os.Symlink(to, p.machine.path(link)); err != nil {
			t.Fatal(err)
		}
	}
	p.machine.say()
	for _, name := range []string{"runs/k.pt", "runs/all/secret", "runs/all"} {
		if set, ok := p.hub.Get(spaceID, name); ok {
			t.Errorf("%s became %+v", name, set)
		}
	}
	set := p.laptop.record("runs/a.pt", 1, machineID)

	// On the side that takes, the folder is a link by now: nothing is written behind it.
	outside := t.TempDir()
	if err := os.Symlink(outside, p.laptop.path("runs")); err != nil {
		t.Fatal(err)
	}
	if err := p.move(set, p.machine, p.laptop); err != nil {
		t.Logf("refused on its way: %v", err)
	} else if err := p.laptop.store.Place(context.Background(), set); err == nil {
		t.Error("it was placed")
	}
	if names, _ := os.ReadDir(outside); len(names) != 0 {
		t.Errorf("written outside: %v", names)
	}
}
