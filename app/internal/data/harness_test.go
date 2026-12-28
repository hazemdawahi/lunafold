package data

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

const (
	testSpace = "spc_test"
	mib       = int64(1 << 20)
	settle    = contract.DataSettleMs * time.Millisecond
	// fewMin stands in for dataPackMinFiles, or most tests would make thousands of files.
	fewMin = 10
)

// device is a computer or a server of a test: a folder, the layer that looks at it, and what it says to the hub.
type device struct {
	t     testing.TB
	id    string
	kind  contract.DeviceKind
	root  string
	state string
	clock *fakes.Clock
	hub   *fakes.DataHub
	keep  *keeper
	layer *Layer
	tree  *lfsync.DataTree
	// use answers DataUse.
	use func() ([]contract.DataOpen, error)
	// files is the folder as events saw it last, again Look.Again.
	files map[string]string
	again []string
}

func newDevice(t testing.TB, hub *fakes.DataHub, clock *fakes.Clock, id string, kind contract.DeviceKind) *device {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &device{t: t, id: id, kind: kind, root: root, state: t.TempDir(), clock: clock, hub: hub,
		keep: &keeper{root: root, manifests: map[string][]byte{}, fail: map[string]error{}}}
	d.write(".gitignore", "data/\ndataset/\nruns/\n*.bin\n*.pt\n")
	d.open()
	t.Cleanup(d.close)
	return d
}

func newLaptop(t testing.TB) *device {
	clock := fakes.NewClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	return newDevice(t, fakes.NewDataHub(clock), clock, "dev_laptop", contract.DeviceLaptop)
}

// beside is another device of the same hub.
func (d *device) beside(id string, kind contract.DeviceKind) *device {
	return newDevice(d.t, d.hub, d.clock, id, kind)
}

func (d *device) open() {
	d.t.Helper()
	var err error
	d.layer, err = Open(Options{StateDir: d.state, Self: func() string { return d.id }, Role: d.kind, Clock: d.clock,
		Use: func(_ context.Context, root string) ([]contract.DataOpen, error) {
			if d.use == nil || root != d.root {
				return nil, nil
			}
			return d.use()
		}})
	if err == nil {
		d.layer.packMin = fewMin
		d.layer.db.NoSync = true // no test cuts the power
		d.tree, err = lfsync.OpenDataTree(lfsync.DataTreeOptions{Root: d.root, Strict: d.kind == contract.DeviceMachine,
			Leaves: func(string, int64) bool { return true }}) // the router of these tests has room for no big file
	}
	if err != nil {
		d.t.Fatal(err)
	}
}

func (d *device) close() {
	d.tree.Close()
	d.layer.Close()
}

// restart is a new process on the same disk.
func (d *device) restart() {
	d.t.Helper()
	d.close()
	d.open()
}

func (d *device) path(rel string) string { return filepath.Join(d.root, filepath.FromSlash(rel)) }

// rel is the space path of what is at p on the disk.
func (d *device) rel(p string) string { return filepath.ToSlash(p[len(d.root)+1:]) }

// write writes a file an hour ago, so its time says that it is settled.
func (d *device) write(rel, text string) {
	d.t.Helper()
	d.writeAt(rel, text, d.clock.Now().Add(-time.Hour))
}

func (d *device) writeAt(rel, text string, at time.Time) {
	d.t.Helper()
	p := d.path(rel)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644), os.Chtimes(p, at, at)); err != nil {
		d.t.Fatal(err)
	}
}

// big makes a file of size bytes that takes no room, an hour ago.
func (d *device) big(rel string, size int64) {
	d.t.Helper()
	d.write(rel, "")
	at := d.clock.Now().Add(-time.Hour)
	if err := errors.Join(os.Truncate(d.path(rel), size), os.Chtimes(d.path(rel), at, at)); err != nil {
		d.t.Fatal(err)
	}
}

func (d *device) dir(rel string) {
	d.t.Helper()
	if err := os.MkdirAll(d.path(rel), 0o755); err != nil {
		d.t.Fatal(err)
	}
}

func (d *device) rename(from, to string) {
	d.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(d.path(to)), 0o755), os.Rename(d.path(from), d.path(to))); err != nil {
		d.t.Fatal(err)
	}
}

// remove is a delete by a person. A PC's clock goes in steps of about 16 ms, and a file that goes in the very step in which it came
// looks as on a disk that went back to an older state (DataTree.WentBack): no person is as fast as a test.
func (d *device) remove(rel string) {
	d.t.Helper()
	if runtime.GOOS == "windows" {
		time.Sleep(20 * time.Millisecond)
	}
	if err := os.RemoveAll(d.path(rel)); err != nil {
		d.t.Fatal(err)
	}
}

// look is one look; what it read is in d.keep.reads until the next one.
func (d *device) look() Look {
	d.t.Helper()
	return d.lookAt(d.events())
}

// everywhere is a look at all of the space, in both ways of TestMain: whoever asks at the end of a command gets such a one.
func (d *device) everywhere() Look {
	d.t.Helper()
	d.events()
	return d.lookAt(nil)
}

func (d *device) lookAt(paths []string) Look {
	d.t.Helper()
	d.keep.reads = nil
	l, err := d.layer.LookAs(context.Background(), testSpace, d.tree, d.keep, How{Paths: paths})
	if err != nil {
		d.t.Fatalf("%s: %v", d.id, err)
	}
	d.again = l.Again
	return l
}

// byPaths has every look go only to what changed since the last one, as the loop does it with the events of the disk. TestMain runs
// every test in both ways.
var byPaths bool

func TestMain(m *testing.M) {
	code := m.Run()
	if byPaths = true; code == 0 {
		fmt.Println("once more, with looks that go only to what changed")
		code = m.Run()
	}
	os.Exit(code)
}

// events are the paths of what changed in the folder since they were asked last, and those of the last look for this one. A folder
// that came or went has one for all that is in it.
func (d *device) events() []string {
	d.t.Helper()
	if !byPaths {
		return nil
	}
	was := d.files
	d.files = map[string]string{}
	if err := filepath.WalkDir(d.root, func(p string, e os.DirEntry, err error) error {
		if err != nil || p == d.root {
			return nil // a folder that a test closed
		}
		i, err := os.Lstat(p) // e.Info can be late on Windows, for a file with two names above all
		if err != nil {
			return nil
		}
		said := fmt.Sprint(numberOf(p, i), i.Mode())
		if !i.IsDir() {
			said += fmt.Sprint(" ", i.Size(), i.ModTime())
		}
		d.files[d.rel(p)] = said
		return nil
	}); err != nil {
		d.t.Fatal(err)
	}
	paths := append([]string{"nothing"}, d.again...) // without a path a look goes everywhere
	for _, two := range [][2]map[string]string{{was, d.files}, {d.files, was}} {
		for p := range two[0] {
			if _, there := two[1][p]; there && two[0][p] != two[1][p] {
				paths = append(paths, p)
			} else if _, dir := two[1][path.Dir(p)]; !there && (dir || path.Dir(p) == ".") {
				paths = append(paths, p)
			}
		}
	}
	return paths
}

// settled looks, waits and looks again: everything that is quiet is settled then.
func (d *device) settled() Look {
	d.t.Helper()
	d.look()
	reads := d.keep.reads
	d.clock.Advance(settle)
	l := d.look()
	d.keep.reads = append(reads, d.keep.reads...)
	return l
}

// say tells the hub all of a look's changes, and the layer the answers. It returns the codes the hub refused with.
func (d *device) say(l Look) []contract.ErrorCode {
	d.t.Helper()
	var out []contract.ErrorCode
	for _, c := range l.Changes {
		now, err := d.hub.Say(d.id, d.kind, c)
		if err != nil {
			out = append(out, contract.CodeOf(err))
		}
		if err := d.layer.Answer(c, now); err != nil {
			d.t.Fatal(err)
		}
	}
	return out
}

// sync says what settled, until there is nothing more to say.
func (d *device) sync() {
	d.t.Helper()
	for l := d.settled(); len(l.Changes) > 0; l = d.look() {
		if refused := d.say(l); slices.Contains(refused, contract.CodeConflict) {
			d.t.Fatalf("%s: refused with %v", d.id, refused)
		}
	}
	d.quiet("after an answer")
}

// quiet fails when a look has anything to say or read.
func (d *device) quiet(when string) {
	d.t.Helper()
	if l := d.look(); len(l.Changes)+l.Waiting+len(l.Left)+len(l.Ordinary)+len(d.keep.reads) > 0 {
		d.t.Fatalf("%s: %+v, read %q", when, l, d.keep.reads)
	}
}

// said fails unless a look has exactly these changes, written as in changes.
func (d *device) said(when string, l Look, want ...string) {
	d.t.Helper()
	if got := changes(l); !slices.Equal(got, want) {
		d.t.Fatalf("%s: said %q, want %q (waiting %d)", when, got, want, l.Waiting)
	}
}

// read fails unless the last look read exactly these files.
func (d *device) read(when string, want ...string) {
	d.t.Helper()
	slices.Sort(d.keep.reads)
	slices.Sort(want)
	if !slices.Equal(d.keep.reads, want) {
		d.t.Fatalf("%s: read %q, want %q", when, d.keep.reads, want)
	}
}

// record fails unless the hub has this version at a path, by this home; 0: none or a deleted one.
func (d *device) record(when, path string, version int64, home string) contract.DataSet {
	d.t.Helper()
	set, ok := d.hub.Get(testSpace, path)
	if version == 0 {
		if ok && set.DeletedAt == nil {
			d.t.Fatalf("%s: the hub has %+v", when, set)
		}
	} else if !ok || set.DeletedAt != nil || set.Version != version || set.Home != home {
		d.t.Fatalf("%s: the hub has %+v (%v), want version %d of %s", when, set, ok, version, home)
	}
	return set
}

// lines are the paths in the manifest of a version.
func (d *device) lines(set contract.DataSet) []string {
	d.t.Helper()
	var out []string
	if err := d.keep.ReadManifest(set, func(f contract.DataFile) error { out = append(out, f.Path); return nil }); err != nil {
		d.t.Fatal(err)
	}
	return out
}

// takeManifest gives this device the manifest of a version from another one.
func (d *device) takeManifest(from *device, set contract.DataSet) {
	d.keep.manifests[set.ManifestID] = from.keep.manifests[set.ManifestID]
}

// place does what the disk side does with a version whose files are texts by manifest path: the step, the files, the end.
func (d *device) place(set contract.DataSet, texts map[string]string, copies map[string]contract.ConflictOf) {
	d.t.Helper()
	step := contract.DataStep{Op: contract.DataStepPlace, Set: set}
	if err := d.layer.Begin(step); err != nil {
		d.t.Fatal(err)
	}
	stats := map[string]contract.DataStat{}
	for rel, text := range texts {
		p := set.FilePath(rel)
		d.write(p+".new", text)
		d.rename(p+".new", p)
		stats[p] = statOf(d.t, d.path(p))
	}
	if err := d.layer.End(step, &set, maps.All(stats), copies); err != nil {
		d.t.Fatal(err)
	}
	d.hub.Holds(d.id, set)
}

func statOf(t testing.TB, p string) contract.DataStat {
	t.Helper()
	st, err := lfsync.DataStatAt(p)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// changes writes what a look has to say, one line for each change: op path base files [from].
func changes(l Look) []string {
	var out []string
	for _, c := range l.Changes {
		s := fmt.Sprintf("%s %s %d", c.Op, c.Path, c.Base)
		if c.Files != nil {
			s += fmt.Sprintf(" %d", *c.Files)
		}
		if c.From != "" {
			s += " from " + c.From
		}
		if c.ConflictOf != nil {
			s += " beside " + c.ConflictOf.Path
		}
		out = append(out, s)
	}
	return out
}

// keeper is a contract.DataKeeper that keeps nothing but the manifests, and notes what it was asked.
type keeper struct {
	root      string
	manifests map[string][]byte
	reads     []string
	past      []string // "replaced path version" or "deleted path version"
	fail      map[string]error
	pastErr   error
	// before runs before a file is read.
	before func(path string)
}

var zeroPiece = contract.SHA256Hex(make([]byte, contract.WorkerChunkBytes))

func (k *keeper) Keep(ctx context.Context, _, path string) (f contract.DataFile, st contract.DataStat, err error) {
	if k.before != nil {
		k.before(path)
	}
	if err := ctx.Err(); err != nil {
		return f, st, err
	}
	k.reads = append(k.reads, path)
	if err := k.fail[path]; err != nil {
		return f, st, err
	}
	p := filepath.Join(k.root, filepath.FromSlash(path))
	info, err := os.Lstat(p)
	if err != nil {
		return f, st, err
	}
	if st, err = lfsync.DataStatAt(p); err != nil {
		return f, st, err
	}
	in, err := os.Open(p)
	if err != nil {
		return f, st, err
	}
	defer in.Close()
	f = contract.DataFile{Size: st.Size, Exec: st.Exec, MtimeMs: st.MtimeNs / 1e6}
	for n := int64(0); contract.DataPieceSize(st.Size, n) > 0; n++ {
		size := contract.DataPieceSize(st.Size, n)
		hash := zeroPiece
		if !empty(info) || size != contract.WorkerChunkBytes {
			b := make([]byte, size)
			if _, err := in.ReadAt(b, n*contract.WorkerChunkBytes); err != nil && !errors.Is(err, io.EOF) {
				return f, st, err
			}
			hash = contract.SHA256Hex(b)
		}
		f.Pieces = append(f.Pieces, contract.Chunk{SHA256: hash, Size: size})
	}
	return f, st, nil
}

func (k *keeper) SaveManifest(files iter.Seq2[contract.DataFile, error]) (contract.DataManifest, error) {
	var b bytes.Buffer
	m, err := contract.WriteDataManifest(&b, files)
	if err == nil {
		k.manifests[m.ID] = b.Bytes()
	}
	return m, err
}

func (k *keeper) ReadManifest(set contract.DataSet, fn func(contract.DataFile) error) error {
	b, ok := k.manifests[set.ManifestID]
	if !ok {
		return contract.NewError(contract.CodeNotFound, "no such manifest")
	}
	_, err := contract.ReadDataManifest(bytes.NewReader(b), set, fn)
	return err
}

func (k *keeper) Past(_ context.Context, old contract.DataSet, deleted bool) error {
	if k.pastErr != nil {
		return k.pastErr
	}
	if _, ok := k.manifests[old.ManifestID]; !ok || old.Path == "" || old.Origin == "" {
		return contract.Errorf(contract.CodeNotFound, "a version that is none: %+v", old)
	}
	what := "replaced"
	if deleted {
		what = "deleted"
	}
	k.past = append(k.past, fmt.Sprintf("%s %s %d", what, old.Path, old.Version))
	return nil
}

// trash fails unless exactly these versions went to the trash since the last call.
func (d *device) trash(when string, want ...string) {
	d.t.Helper()
	slices.Sort(d.keep.past)
	slices.Sort(want)
	if !slices.Equal(d.keep.past, want) {
		d.t.Fatalf("%s: trash %q, want %q", when, d.keep.past, want)
	}
	d.keep.past = nil
}

func names(prefix, suffix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%04d%s", prefix, i, suffix)
	}
	return out
}

func join(list []string) string { return strings.Join(list, " ") }
