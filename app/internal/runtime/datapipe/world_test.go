//go:build !windows

package datapipe

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The small world of these tests: a laptop and a machine that keep data in memory, a real socket between them, and in place
// of ssh a connection that a test can listen to and cut.

var (
	laptopID  = contract.NewID(contract.IDPrefixDevice, time.Now())
	machineID = contract.NewID(contract.IDPrefixDevice, time.Now())
	spaceID   = contract.NewID(contract.IDPrefixSpace, time.Now())
)

const mib = 1 << 20

// version is a data set with its bytes.
type version struct {
	set    contract.DataSet
	text   []byte
	pieces [][]byte
}

// newVersion makes a pack of files with these sizes, or one big file when there is one size.
func newVersion(t testing.TB, path string, seed uint64, sizes ...int) version {
	t.Helper()
	v := version{set: contract.DataSet{SpaceID: spaceID, Path: path, Kind: contract.DataPack, Version: 1, Origin: laptopID, Home: laptopID, ChangedAt: 1}}
	name := func(i int) string { return fmt.Sprintf("part/%05d", i) }
	if len(sizes) == 1 {
		v.set.Kind, name = contract.DataFileSet, func(int) string { return "." }
	}
	src := rand.New(rand.NewPCG(seed, 1))
	files := func(yield func(contract.DataFile, error) bool) {
		for i, size := range sizes {
			f := contract.DataFile{Path: name(i), Size: int64(size), MtimeMs: 1797431405000}
			for n := int64(0); contract.DataPieceSize(f.Size, n) > 0; n++ {
				b := make([]byte, contract.DataPieceSize(f.Size, n))
				for i := 0; i < len(b); i += 8 {
					var w [8]byte
					binary.LittleEndian.PutUint64(w[:], src.Uint64())
					copy(b[i:], w[:])
				}
				v.pieces = append(v.pieces, b)
				f.Pieces = append(f.Pieces, contract.Chunk{SHA256: contract.SHA256Hex(b), Size: int64(len(b))})
			}
			if !yield(f, nil) {
				return
			}
		}
	}
	v.write(t, files)
	return v
}

func (v *version) write(t testing.TB, files iter.Seq2[contract.DataFile, error]) {
	t.Helper()
	var text bytes.Buffer
	m, err := contract.WriteDataManifest(&text, files)
	if err != nil {
		t.Fatal(err)
	}
	v.text, v.set.ManifestID, v.set.Size, v.set.Files = text.Bytes(), m.ID, m.Size, m.Files
}

// shelf is a device's data in memory, as contract.DataStore wants it: a piece counts once the sink is closed or done.
type shelf struct {
	batch int // pieces in one want

	mu     sync.Mutex
	has    map[string]version
	coming map[string]*coming
	open   int               // sinks and sources that are open
	taken  func(n int) error // called for each piece before it is taken
}

type coming struct {
	version
	want  []contract.Chunk
	times []int // how often each piece was taken
	have  int
	by    *sink // the sink that is open
}

func newShelf(vs ...version) *shelf {
	s := &shelf{batch: 4, has: map[string]version{}, coming: map[string]*coming{}}
	for _, v := range vs {
		s.has[v.set.ManifestID] = v
	}
	return s
}

func (s *shelf) Source(_ context.Context, t contract.DataTransfer) (contract.DataSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.has[t.Set.ManifestID]
	if !ok {
		return nil, contract.NewError(contract.CodeNotFound, "/secret/path is not here")
	}
	s.open++
	return &source{s, v}, nil
}

type source struct {
	s *shelf
	v version
}

func (r *source) Manifest(w io.Writer) error {
	half := len(r.v.text) / 2 // in the middle of a line
	_, err := w.Write(r.v.text[:half])
	if err == nil {
		_, err = w.Write(r.v.text[half:])
	}
	return err
}

func (r *source) Pieces(ctx context.Context, from, count int64, fn func([]byte) error) error {
	var sums []contract.Chunk
	if _, err := contract.ReadDataManifest(bytes.NewReader(r.v.text), r.v.set, func(f contract.DataFile) error {
		sums = append(sums, f.Pieces...)
		return nil
	}); err != nil {
		return err
	}
	for i := from; i < from+count; i++ {
		if contract.SHA256Hex(r.v.pieces[i]) != sums[i].SHA256 {
			return contract.NewError(contract.CodeConflict, "/secret/path has changed")
		}
		if err := fn(slices.Clone(r.v.pieces[i])); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (r *source) Close() error { r.s.closed(); return nil }

func (s *shelf) closed() {
	s.mu.Lock()
	s.open--
	s.mu.Unlock()
}

func (s *shelf) opened() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open
}

func (s *shelf) Sink(_ context.Context, t contract.DataTransfer) (contract.DataSink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.coming[t.Set.ManifestID]
	if c == nil {
		c = &coming{version: version{set: t.Set}}
		s.coming[t.Set.ManifestID] = c
	}
	if c.by != nil {
		c.by.close() // a newer sink takes the version over
	}
	c.by = &sink{s: s, c: c, next: c.have, got: c.have}
	s.open++
	return c.by, nil
}

type sink struct {
	s         *shelf
	c         *coming
	next, got int
}

func (k *sink) NeedsManifest() bool { return k.c.text == nil }

func (k *sink) TakeManifest(_ context.Context, r io.Reader) error {
	var text bytes.Buffer
	var want []contract.Chunk
	_, err := contract.ReadDataManifest(io.TeeReader(r, &text), k.c.set, func(f contract.DataFile) error {
		want = append(want, f.Pieces...)
		return nil
	})
	if err == nil {
		k.c.text, k.c.want, k.c.pieces, k.c.times = text.Bytes(), want, make([][]byte, len(want)), make([]int, len(want))
	}
	return err
}

func (k *sink) Next(context.Context) (int64, []contract.Chunk, error) {
	from := k.next
	k.next = min(from+k.s.batch, len(k.c.want))
	return int64(from), k.c.want[from:k.next], nil
}

func (k *sink) Take(_ context.Context, piece []byte) error {
	if k.s.taken != nil {
		if err := k.s.taken(k.got); err != nil {
			return err
		}
	}
	k.s.mu.Lock()
	defer k.s.mu.Unlock()
	if k.c.by != k {
		return contract.NewError(contract.CodeInvalidState, "another transfer took this version over")
	}
	if k.got >= k.next || contract.SHA256Hex(piece) != k.c.want[k.got].SHA256 {
		return contract.NewError(contract.CodeDigestMismatch, "not the piece")
	}
	k.c.pieces[k.got] = slices.Clone(piece)
	k.c.times[k.got]++
	k.got++
	return nil
}

func (k *sink) Finish(context.Context) error {
	if k.got != len(k.c.want) {
		return contract.NewError(contract.CodeInternal, "finished too early")
	}
	k.s.mu.Lock()
	defer k.s.mu.Unlock()
	k.s.has[k.c.set.ManifestID] = k.c.version
	return nil
}

func (k *sink) Close() error {
	k.s.mu.Lock()
	defer k.s.mu.Unlock()
	k.close()
	return nil
}

func (k *sink) close() {
	if k.c.by == k {
		k.c.have, k.c.by = k.got, nil
		k.s.open--
	}
}

// checkWhole fails unless s holds v, and took each of its pieces once.
func (s *shelf) checkWhole(t testing.TB, v version) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	got, ok := s.has[v.set.ManifestID]
	if !ok || !bytes.Equal(got.text, v.text) || !slices.EqualFunc(got.pieces, v.pieces, bytes.Equal) {
		t.Fatalf("the version did not arrive whole (here: %v)", ok)
	}
	if c := s.coming[v.set.ManifestID]; c != nil {
		for i, n := range c.times {
			if n != 1 {
				t.Fatalf("piece %d was taken %d times", i, n)
			}
		}
	}
}

// world is a laptop, a machine that serves its socket, and the line between them.
type world struct {
	t               testing.TB
	dir             string
	laptop, machine *shelf
	clock           contract.Clock
	line            func(net.Conn) io.ReadWriteCloser // what a test puts between the two; nil: nothing
	log             *slog.Logger                      // the machine's; nil: none

	mu        sync.Mutex
	transfers map[string]contract.DataTransfer
	dials     int
}

func newWorld(t testing.TB, laptop, machine *shelf) *world {
	t.Helper()
	dir, err := os.MkdirTemp("", "lfp") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return &world{t: t, dir: dir, laptop: laptop, machine: machine, clock: contract.SystemClock, transfers: map[string]contract.DataTransfer{}}
}

// serve runs the machine's end until the test is over.
func (w *world) serve() (stop func()) {
	w.t.Helper()
	end := w.serveStore(w.machine)
	stop = sync.OnceFunc(func() {
		end()
		if n := w.machine.opened(); n != 0 {
			w.t.Errorf("the machine left %d ends of its store open", n)
		}
	})
	w.t.Cleanup(stop)
	return stop
}

func (w *world) serveStore(store contract.DataStore) (stop func()) {
	w.t.Helper()
	l, err := Listen(w.dir)
	if err != nil {
		w.t.Fatal(err)
	}
	s := &Server{Self: machineID, Store: store, Clock: w.clock, Logger: w.log, Transfer: func(id string) (contract.DataTransfer, bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		t, ok := w.transfers[id]
		return t, ok
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, l) }()
	stop = sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			w.t.Errorf("serve: %v", err)
		}
	})
	w.t.Cleanup(stop)
	return stop
}

// pipe is the laptop's end. Its ssh is a connection straight to the machine's socket.
func (w *world) pipe() *Pipe {
	p := NewPipe(PipeOptions{Host: Host{Dir: "/nowhere"}, Self: laptopID, Store: w.laptop, Clock: w.clock,
		Start: func(string, ...string) (io.ReadWriteCloser, error) {
			w.mu.Lock()
			w.dials++
			w.mu.Unlock()
			nc, err := net.Dial("unix", w.dir+"/"+socketName)
			if err != nil || w.line == nil {
				return nc, err
			}
			return w.line(nc), nil
		}})
	w.t.Cleanup(func() {
		p.Close()
		if w.laptop != nil && w.laptop.opened() != 0 {
			w.t.Errorf("the laptop left %d ends of its store open", w.laptop.opened())
		}
	})
	return p
}

func (w *world) dialled() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dials
}

// transfer is one that both sides know of.
func (w *world) transfer(set contract.DataSet, from, to string) contract.DataTransfer {
	t := contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()), Set: set, From: from, To: to, Secret: newChallenge()}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.transfers[t.TransferID] = t
	return t
}

// push and pull are v on its way from the laptop and to it, in a world where only the giving side has it.
func push(t testing.TB, v version) (*world, contract.DataTransfer) {
	w := newWorld(t, newShelf(v), newShelf())
	return w, w.transfer(v.set, laptopID, machineID)
}

func pull(t testing.TB, v version) (*world, contract.DataTransfer) {
	w := newWorld(t, newShelf(), newShelf(v))
	return w, w.transfer(v.set, machineID, laptopID)
}

// quick is the real clock with short waits made 50 times shorter: the pauses before a new connection, and the last word.
type quick struct{ contract.Clock }

func (q quick) NewTimer(d time.Duration) contract.Timer {
	if d < pingAfter/2 {
		d /= 50
	}
	return q.Clock.NewTimer(d)
}

var quickClock = quick{contract.SystemClock}

func ctxFor(t testing.TB, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

// frameOf is a frame as it stands on the line.
func frameOf(kind byte, payload []byte) []byte {
	b := append([]byte{kind, 0, 0, 0, 0}, payload...)
	binary.BigEndian.PutUint32(b[1:], uint32(len(payload)))
	return b
}

func messageOf(t testing.TB, m contract.DataPipeMessage) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return frameOf(frameMessage, b)
}

// readFrameOf reads one frame that is not a ping from the line.
func readFrameOf(r io.Reader) (kind byte, payload []byte, err error) {
	for {
		var head [5]byte
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return 0, nil, err
		}
		payload = make([]byte, binary.BigEndian.Uint32(head[1:]))
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
		if head[0] != framePing {
			return head[0], payload, nil
		}
	}
}

func readMessageOf(t testing.TB, r io.Reader) contract.DataPipeMessage {
	t.Helper()
	kind, b, err := readFrameOf(r)
	var m contract.DataPipeMessage
	if err != nil || kind != frameMessage || json.Unmarshal(b, &m) != nil {
		t.Fatalf("no message: kind %d, %v, %q", kind, err, b)
	}
	return m
}
