package disk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

const (
	spaceID = "spc_test"
	laptop  = contract.DeviceLaptop
	machine = contract.DeviceMachine
)

var (
	start = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ctx   = context.Background()
	modes = map[string]keeping{"clones": byClone, "links": byLink, "neither": byMove}
	// onPC: every device is a Windows PC: one copy, no holes, and one piece at a time. With LF_DISK_PC=1 all of the suite runs
	// that way on any system.
	onPC = runtime.GOOS == "windows" || os.Getenv("LF_DISK_PC") != ""
)

// notOnPC skips a test about what a PC does not have.
func notOnPC(t testing.TB, what string) {
	t.Helper()
	if onPC {
		t.Skip("a PC has no " + what + " (data.md §5.2)")
	}
}

// needsBits skips a test that keeps a folder's owner out with its bits, or root in.
func needsBits(t testing.TB) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("no bits of a folder keep this user out")
	}
}

// symlink makes a link, which a user of Windows may only do in developer mode.
func symlink(t testing.TB, to, at string) {
	t.Helper()
	err := os.Symlink(to, at)
	if err != nil && runtime.GOOS == "windows" {
		t.Skip("this user may make no link: ", err)
	}
	must(t, err)
}

// second is 1 where the data folder keeps a second name or copy of a file that is in place, and 0 on a PC.
func second() int {
	if onPC {
		return 0
	}
	return 1
}

// byPC, for newDevice, is one device that is a Windows PC.
const byPC keeping = 9

// No test but the ones that say so waits for the drive.
func TestMain(m *testing.M) {
	flush = func(string, []string) error { return nil }
	dbOptions.NoSync = true
	if dir := os.Getenv(childDir); dir != "" {
		if err := beKilled(dir); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

// records is contract.DataRecords in memory. It outlives a store, as a database outlives a crash.
type records struct {
	t      testing.TB
	mu     sync.Mutex
	sets   map[string]contract.DataSet // by path
	files  map[string]owned            // by path
	open   []contract.DataStep
	copies map[string]contract.ConflictOf
	tree   string // the identity of the folder that they are about
}

type owned struct {
	st   contract.DataStat
	set  string
	made bool // by a program here
}

func (r *records) Here(space, path string) (contract.DataSet, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	set, ok := r.sets[path]
	return set, ok && space == spaceID
}

func (r *records) Held() iter.Seq[contract.DataSet] {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Values(slices.Collect(maps.Values(r.sets)))
}

func (r *records) Stat(_, file string) (contract.DataStat, string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.files[file]
	return f.st, f.set, ok
}

func (r *records) Made(_, file string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.files[file].made
}

func (r *records) InTree(_, identity string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tree == "" || len(r.sets) == 0 {
		r.tree = identity
	}
	return r.tree == identity, nil
}

func (r *records) Begin(steps ...contract.DataStep) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.open = append(r.open, steps...)
	return nil
}

func (r *records) End(s contract.DataStep, here *contract.DataSet, files iter.Seq2[string, contract.DataStat], copies map[string]contract.ConflictOf) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.open, func(o contract.DataStep) bool { return o.Set.Path == s.Set.Path })
	if i < 0 {
		r.t.Errorf("End of a step that was not begun: %+v", s)
		return nil
	}
	r.open = slices.Delete(slices.Clone(r.open), i, i+1)
	if s.From != "" {
		delete(r.sets, s.From)
	}
	for p, st := range files {
		if st == none {
			delete(r.files, p)
		} else {
			r.files[p] = owned{st: st, set: s.Set.Path}
		}
	}
	maps.Copy(r.copies, copies)
	if here != nil {
		r.sets[here.Path] = *here
		return nil
	}
	delete(r.sets, s.Set.Path)
	maps.DeleteFunc(r.files, func(_ string, f owned) bool { return f.set == s.Set.Path })
	return nil
}

func (r *records) Steps() ([]contract.DataStep, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.open), nil
}

// device is one computer or machine with a space and a store.
type device struct {
	t     testing.TB
	id    string
	kind  contract.DeviceKind
	root  string // the space
	o     Options
	rec   *records
	clock *fakes.Clock
	open  []contract.DataOpen
	nose  error // what DataUse says when nobody knows
	asked int   // calls of DataUse
	by    keeping
	hook  func(op, what string) error
	// running, on a PC, reports whether a command runs in the project of a file. nil: none ever does.
	running func(path string) bool
	s       *Store
}

func newDevice(t testing.TB, id string, kind contract.DeviceKind, by keeping) *device {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &device{t: t, id: id, kind: kind, root: filepath.Join(dir, "work", "proj"), by: by, clock: fakes.NewClock(start)}
	d.rec = &records{t: t, sets: map[string]contract.DataSet{}, files: map[string]owned{}, copies: map[string]contract.ConflictOf{}}
	d.o = Options{StateDir: filepath.Join(dir, "state"), Folder: filepath.Join(dir, "work", ".lunafold-data"), Role: kind,
		Self: func() string { return id },
		Kind: func(id string) contract.DeviceKind {
			if strings.HasPrefix(id, "mac") {
				return machine
			}
			return laptop
		},
		DeviceName: func() string { return id },
		Spaces:     func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: spaceID, Path: d.root}} },
		OwnRule:    func(string, string) ([]byte, bool) { return nil, false }, // the files on the disk are its own
		Retention:  func() time.Duration { return contract.HistoryRetentionDays * 24 * time.Hour },
		Records:    d.rec,
		Use: func(context.Context, string) ([]contract.DataOpen, error) {
			d.asked++
			return d.open, d.nose
		},
		Clock: d.clock,
		Disk:  func(string) (int64, int64, error) { return 900 << 30, 1 << 40, nil },
	}
	if by == byPC || onPC {
		d.by = byMove
		d.o.Runs = func(_, path string) bool { return d.running != nil && d.running(path) }
	}
	must(t, os.MkdirAll(d.root, 0o755))
	d.write("README", []byte("not data"))
	must(t, os.Chtimes(d.abs("README"), start, start))
	d.start()
	return d
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// start opens the store, as a new process does.
func (d *device) start() {
	d.t.Helper()
	opening := *d
	s, err := openWith(ctx, d.o, func(s *Store) { s.only, s.before, s.solid = opening.by, d.hook, d.o.Runs != nil })
	must(d.t, err)
	d.s = s
	d.t.Cleanup(func() { s.db.Close() })
}

// kill ends the store as a SIGKILL would: nothing changes any more, and what was not saved is lost.
func (d *device) kill() {
	d.s.before = func(string, string) error { return errKilled }
	must(d.t, d.s.db.Close())
	// The system closes the files of a process that ended, and Windows renames none that is still open.
	for _, k := range d.s.sinks {
		k.mu.Lock()
		if !k.closed {
			k.closed = true
			if k.next != nil {
				k.stop()
			}
			for _, a := range k.files {
				if a.f != nil {
					a.f.Close()
				}
			}
			k.sp.Close()
		}
		k.mu.Unlock()
	}
}

var errKilled = errors.New("killed")

// folder is what the store knows of the device's data folder.
func (d *device) folder() *folder { return d.s.folders[filepath.Join(d.o.Folder, d.id)] }

func (d *device) abs(p string) string { return filepath.Join(d.root, p) }

// write puts a file of the space in place by a rename, with a time of its own.
func (d *device) write(p string, data []byte) {
	d.t.Helper()
	must(d.t, os.MkdirAll(filepath.Dir(d.abs(p)), 0o755))
	must(d.t, os.WriteFile(d.root+"-new", data, 0o644))
	must(d.t, os.Rename(d.root+"-new", d.abs(p)))
	d.touch(p)
}

// overwrite writes into the file that is there.
func (d *device) overwrite(p string, data []byte) {
	d.t.Helper()
	must(d.t, os.WriteFile(d.abs(p), data, 0o644))
	must(d.t, os.Chtimes(d.abs(p), start, start))
}

var ticks atomic.Int64

// touch gives a file a time of its own, a moment ago.
func (d *device) touch(p string) {
	at := d.clock.Now().Add(-time.Hour + time.Duration(ticks.Add(1))*1234567*time.Nanosecond)
	must(d.t, os.Chtimes(d.abs(p), at, at))
}

// gone is what read says of a file that is not there.
const gone = "(no such file or directory)"

func (d *device) read(p string) string {
	b, err := os.ReadFile(d.abs(p))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return gone // in the words of each system
		}
		return "(" + errors.Unwrap(err).Error() + ")"
	}
	return string(b)
}

// settle does what finding a version does: it keeps the changed files and saves the manifest and the records. files are space
// paths; one that equals path makes a data set of one file.
func (d *device) settle(path string, version int64, files ...string) contract.DataSet {
	d.t.Helper()
	set := contract.DataSet{SpaceID: spaceID, Path: path, Kind: contract.DataPack, Version: version, Origin: d.id, Home: d.id,
		ChangedAt: d.clock.Now().UnixMilli()}
	if len(files) == 0 || files[0] == path {
		set.Kind, files = contract.DataFileSet, []string{path}
	}
	if old, ok := d.rec.Here(spaceID, path); ok {
		set.Origin, set.GoneIn = old.Origin, old.GoneIn
	}
	if d.kind == laptop || set.Origin == d.id {
		set.GoneIn = version
	}
	slices.Sort(files)
	stats := map[string]contract.DataStat{}
	m, err := d.s.SaveManifest(func(yield func(contract.DataFile, error) bool) {
		for _, p := range files {
			f, st, err := d.s.Keep(ctx, spaceID, p)
			f.Path = "."
			if set.Kind == contract.DataPack {
				f.Path = strings.TrimPrefix(p, path+"/")
			}
			if stats[p] = st; !yield(f, err) {
				return
			}
		}
	})
	must(d.t, err)
	set.ManifestID, set.Size, set.Files = m.ID, m.Size, m.Files
	d.rec.mu.Lock()
	defer d.rec.mu.Unlock()
	maps.DeleteFunc(d.rec.files, func(_ string, f owned) bool { return f.set == path })
	d.rec.sets[path] = set
	for p, st := range stats {
		d.rec.files[p] = owned{st: st, set: path, made: true}
	}
	return set
}

// pull brings a version from src to d. It cuts the connection when a piece more than cut would come (cut < 0: never), and
// returns the numbers of the pieces that were asked for and came.
func (d *device) pull(src *device, set contract.DataSet, cut int) (came []int64, err error) {
	t := contract.DataTransfer{Set: set, From: src.id, To: d.id}
	from, err := src.s.Source(ctx, t)
	if err != nil {
		return nil, err
	}
	defer from.Close()
	to, err := d.s.Sink(ctx, t)
	if err != nil {
		return nil, err
	}
	defer to.Close()
	if to.NeedsManifest() {
		var text bytes.Buffer
		must(d.t, from.Manifest(&text))
		if err := to.TakeManifest(ctx, &text); err != nil {
			return nil, err
		}
	}
	for {
		at, pieces, err := to.Next(ctx)
		if err != nil {
			return came, err
		}
		if len(pieces) == 0 {
			return came, to.Finish(ctx)
		}
		if err := from.Pieces(ctx, at, int64(len(pieces)), func(p []byte) error {
			if len(came) == cut {
				return errCut
			}
			came = append(came, at)
			at++
			return to.Take(ctx, p)
		}); err != nil {
			return came, err
		}
	}
}

var errCut = errors.New("the connection is lost")

// get brings a version whole and places it.
func (d *device) get(src *device, sets ...contract.DataSet) {
	d.t.Helper()
	for _, set := range sets {
		if _, err := d.pull(src, set, -1); err != nil {
			d.t.Fatal(err)
		}
	}
	must(d.t, d.s.Place(ctx, sets...))
}

// tree is every file of the space, with its mode and its time.
func (d *device) tree() map[string]string {
	d.t.Helper()
	out := map[string]string{}
	must(d.t, filepath.WalkDir(d.root, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(d.root, p)
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			if rel != "." {
				out[rel+"/"] = "folder"
			}
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			out[rel] = info.Mode().Type().String()
			return nil
		}
		b, err := os.ReadFile(p)
		out[rel] = fmt.Sprintf("%s %v %d", contract.SHA256Hex(b)[:8], info.Mode().Perm()&0o100 != 0, info.ModTime().UnixMilli())
		return err
	}))
	return out
}

// known is what the records say, without what differs from one disk to the next.
func (d *device) known() map[string]string {
	out := map[string]string{}
	for p, set := range d.rec.sets {
		out["set "+p] = fmt.Sprintf("%d %s", set.Version, set.ManifestID)
	}
	for p, f := range d.rec.files {
		out["file "+p] = fmt.Sprintf("%s %d %d %v", f.set, f.st.Size, f.st.MtimeNs/1e6, f.st.Exec)
	}
	for p, c := range d.rec.copies {
		out["copy "+p] = c.Path + " " + c.DeviceName
	}
	for _, s := range d.rec.open {
		out["step "+s.Set.Path] = string(s.Op)
	}
	return out
}

// bin is the trash: what waits there, and whether it can come back.
func (d *device) bin() map[string]string {
	d.t.Helper()
	rows, err := d.s.Trash()
	must(d.t, err)
	out := map[string]string{}
	for _, r := range rows {
		out[fmt.Sprintf("%s %d", r.Set.Path, r.Set.Version)] = fmt.Sprintf("%s deleted=%v", r.Set.ManifestID, r.Deleted)
	}
	return out
}

func diff(t testing.TB, what string, got, want map[string]string) {
	t.Helper()
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if g, ok := got[k]; !ok {
			t.Errorf("%s: %q is missing (%s)", what, k, want[k])
		} else if g != want[k] {
			t.Errorf("%s: %q is %s, want %s", what, k, g, want[k])
		}
	}
	for _, k := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: %q should not be there (%s)", what, k, got[k])
		}
	}
}

// noise is n bytes that compress to nothing, other ones for each seed.
func noise(seed uint64, n int) []byte {
	b := make([]byte, n)
	_, _ = rand.NewChaCha8([32]byte{byte(seed), byte(seed >> 8), 7}).Read(b)
	return b
}

func wantCode(t testing.TB, err error, code contract.ErrorCode) {
	t.Helper()
	if !contract.IsCode(err, code) {
		t.Fatalf("got %v, want %s", err, code)
	}
}

// eachMode runs fn as on a disk with clones, on one with links only, on one with neither, and on a Windows PC.
func eachMode(t *testing.T, fn func(t *testing.T, by keeping)) {
	for name, by := range modes {
		if onPC {
			break
		}
		t.Run(name, func(t *testing.T) {
			if by == byClone && !clones(t) {
				t.Skip("this disk has no clones")
			}
			fn(t, by)
		})
	}
	t.Run("on a PC", func(t *testing.T) { fn(t, byPC) })
}

// clones reports whether the disk of the tests has them. A PC makes none.
func clones(t testing.TB) bool {
	if onPC {
		return false
	}
	p := filepath.Join(t.TempDir(), "a")
	must(t, os.WriteFile(p, []byte("a"), 0o600))
	f, err := os.Open(p)
	must(t, err)
	defer f.Close()
	return cloneFile(f, p+"b") == nil
}
