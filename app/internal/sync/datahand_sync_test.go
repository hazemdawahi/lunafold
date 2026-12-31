//go:build darwin || linux

package sync_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/data"
	"github.com/hazemdawahi/lunafold/app/internal/data/disk"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The hand-over between the file sync and the data layer (data-moves.md §4.5), with the real ones on each device and the fake
// router between them. The loop that joins them in a program is a few plain steps here (settle), so a test can end it anywhere.

const handNS = "spc_test"

var handCtx = context.Background()

func ok(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// town is a router with the devices around it.
type town struct {
	t   testing.TB
	st  *fakes.Storage
	hub *fakes.DataHub
	// books are the keys of the devices (state.md §18); nil: the separate way for big files, which is not in the launch, has none.
	books *lfsync.TestMachines
	on    atomic.Bool // the router keeps big files
	devs  []*hand

	// cutAt is the number of the step at which a program is killed, points how many there were, died what the step was.
	mu            gosync.Mutex
	cutAt, points int
	died          string
	log           []string // what the devices said, for a test that fails

	budget atomic.Int64 // storageBudgetBytes, which the owner changes
	// way says between which devices the bytes of a big file can go; nil: between all.
	way func(from, to *hand) bool
	// pack, when set, stands in for dataPackMinFiles: a folder with more small files than that is a pack.
	pack int
	// reads: a program can be killed at each look at the router too. late: at a start the records of the big files open after the first
	// rounds of the file sync. heads: the welcome says how far the feed is, so a start reads the feed before it scans, and not after.
	reads, late, heads bool
	folderWait         time.Duration // BigFolderWait; 0: short
	pc                 string        // the computer that goes by the rules of a Windows PC's disks
	sleeps             bool          // the separate way for big files sleeps, on every device and at the router
}

// roomBig is what the router has for the contents of big files; the owner made it so by his budget.
func (w *town) roomBig(free int64) {
	if w.sleeps {
		return
	}
	w.st.SetRoomBig(&free)
	w.budget.Add(1)
}

// realWays are as the programs have them: the bytes of a big file go between a computer and a server.
// Only the first computer added the server, so only that one has a key for it.
func (w *town) realWays() {
	w.ways(func(from, to *hand) bool {
		return from.kind == contract.DeviceMachine && to == w.devs[0] || to.kind == contract.DeviceMachine && from == w.devs[0]
	})
}

func (w *town) ways(way func(from, to *hand) bool) {
	w.way = way
	w.hub.SetWays(func(id string) bool {
		at := slices.IndexFunc(w.devs, func(d *hand) bool { return d.id == id })
		return slices.ContainsFunc(w.devs, func(d *hand) bool { return !d.old && w.way(w.devs[at], d) })
	})
}

func (w *town) trace(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log = append(w.log, fmt.Sprintf(format, args...))
}

func newTown(t testing.TB) *town {
	w := &town{t: t, st: fakes.NewStorage("dev_seed", "Seed", nil), hub: fakes.NewDataHub(nil)}
	w.on.Store(true)
	w.st.SetData(w.hub)
	w.roomBig(0) // so every big file is the data layer's
	t.Cleanup(func() {
		if t.Failed() {
			t.Log("\n" + strings.Join(w.log, "\n"))
		}
	})
	return w
}

// newOrdinaryTown is a town in which the separate way for big files sleeps (data-moves.md §2.1): every file goes the ordinary way.
func newOrdinaryTown(t testing.TB) *town {
	w := newTown(t)
	w.st.SetData(nil)
	w.st.SetRoomBig(nil)
	w.sleeps = true
	w.books = lfsync.NewTestMachines(t, w.st)
	return w
}

// hand is a device.
type hand struct {
	w         *town
	t         testing.TB
	id        string
	kind      contract.DeviceKind
	dir, root string
	old       bool // a program that does not know big files
	router    *fakes.Router
	st        *cutStorage
	s         *lfsync.Syncer
	layer     *data.Layer
	store     *disk.Store
	mu        gosync.Mutex
	locked    map[string]bool // paths that a transfer holds
	dead      bool
	back      []string         // what the last look gave back
	waiting   int              // the files that it left for the next one
	heard     map[string]int64 // the versions of the records that the router told of (Told)
	said      map[string]int64 // those that it had when this device said last what it holds (data.hold)
	shut      atomic.Bool      // the records of the big files are not open yet
	saying    string           // the file that this device says a word of, until it has the answer
	late      map[string]bool  // what was deleted or renamed, and the router heard it after another device had made it an ordinary file
	unheard   map[string]bool  // the files of noteUnheard
	looked    bool             // since the program started
	// asks runs once, right before the data layer lets go of a file.
	asks atomic.Pointer[func()]
}

// at is a step at which a program can be killed: then the device knows afterwards what its disk had at that moment.
func (d *hand) at(what string) error {
	d.w.mu.Lock()
	defer d.w.mu.Unlock()
	if d.dead {
		return errGone
	}
	if d.w.points++; d.w.points != d.w.cutAt {
		return nil
	}
	d.dead, d.w.died = true, what+" of "+d.id
	state := filepath.Join(d.dir, "state")
	if err := os.CopyFS(state+"-then", os.DirFS(state)); err != nil {
		d.t.Error(err)
	}
	return errGone
}

// step is at for what the file sync does. Killed there, its engine does nothing more, not even about the failure.
func (d *hand) step(what string) {
	if d.at(what) != nil {
		runtime.Goexit()
	}
}

func (d *hand) isDead() bool {
	d.w.mu.Lock()
	defer d.w.mu.Unlock()
	return d.dead
}

// revive starts a program that was killed again.
func (d *hand) revive() {
	d.t.Helper()
	if !d.isDead() {
		return
	}
	d.stop()
	state := filepath.Join(d.dir, "state")
	ok(d.t, os.RemoveAll(state))
	ok(d.t, os.Rename(state+"-then", state))
	d.noteUnheard(state)
	d.w.mu.Lock()
	d.dead = false
	d.w.mu.Unlock()
	d.start()
}

// noteUnheard notes the files whose last version the router took from this device before the killed program had saved that, and
// that have changed since. The program does not know that version as its own: one of the two gets the name of a conflict copy, and
// a file that was deleted meanwhile comes back.
func (d *hand) noteUnheard(state string) {
	db, err := bolt.Open(filepath.Join(state, "sync.db"), 0o600, nil)
	ok(d.t, err)
	defer db.Close()
	ok(d.t, db.View(func(tx *bolt.Tx) error {
		var records *bolt.Bucket
		if b := tx.Bucket([]byte(handNS)); b != nil {
			records = b.Bucket([]byte("records"))
		}
		for p, en := range d.st.took {
			var saved struct {
				Version int64 `json:"v"`
			}
			if records != nil && records.Get([]byte(p)) != nil {
				if err := json.Unmarshal(records.Get([]byte(p)), &saved); err != nil {
					return err
				}
			}
			now := ""
			if b, err := os.ReadFile(d.abs(p)); err == nil {
				now = contract.ContentID([]contract.Chunk{{SHA256: contract.SHA256Hex(b), Size: int64(len(b))}})
			}
			if saved.Version < en.Version && now != en.ContentID {
				d.unheard[p] = true
			}
		}
		return nil
	}))
}

// cutStorage keeps what was sent.
type cutStorage struct {
	*fakes.Storage
	d    *hand
	mu   gosync.Mutex
	puts []contract.Change
	// took are the versions that the router took from this device, the last one of each path; no content: a delete.
	took map[string]contract.Entry
	// fullSize: contents of that size are refused for want of room. silent: no check is answered.
	fullSize int64
	silent   atomic.Bool
	// refuse: a put of this path is always a conflict that says nothing more. before: the router is an older one, which says of a put with
	// fromData that the path is a big file's, also where a folder or a link took the place of that file.
	refuse string
	before bool
	// first runs once, before the router has the next commit: another device is quicker.
	first func()
	// after runs once, right after the feed said something. asked counts the questions about one path.
	after atomic.Pointer[func()]
	asked atomic.Int64
}

// A program that was killed hears nothing more from the router.

func (s *cutStorage) Changes(ctx context.Context, ns string, since int64, o contract.ChangesOptions) (contract.ChangesPage, error) {
	if s.d.w.reads {
		s.d.step("a look at the feed")
	}
	if s.d.isDead() {
		return contract.ChangesPage{}, errGone
	}
	page, err := s.Storage.Changes(ctx, ns, since, o)
	if len(page.Changes) > 0 {
		if after := s.after.Swap(nil); after != nil {
			(*after)()
		}
	}
	return page, err
}

func (s *cutStorage) Index(ctx context.Context, ns string, o contract.IndexOptions) (contract.IndexPage, error) {
	if s.d.w.reads {
		s.d.step("a look at the index")
	}
	if s.d.isDead() {
		return contract.IndexPage{}, errGone
	}
	if o.Prefix != "" {
		s.asked.Add(1)
	}
	return s.Storage.Index(ctx, ns, o)
}

func (s *cutStorage) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	if s.d.isDead() || s.d.w.reads && s.d.at("a download") != nil {
		return nil, errGone
	}
	return s.Storage.GetBlob(ctx, sha, r)
}

func (s *cutStorage) MissingBlobs(ctx context.Context, hashes []string) ([]string, error) {
	if s.silent.Load() {
		return nil, contract.NewError(contract.CodeUnavailable, "the router does not answer")
	}
	return s.Storage.MissingBlobs(ctx, hashes)
}

func (s *cutStorage) PutBlobs(ctx context.Context, list []contract.BlobSource) error {
	for _, b := range list {
		if b.Size == s.fullSize {
			return contract.NewError(contract.CodeInsufficientStorage, "full").WithDetails(map[string]any{"limitName": "storageBudgetBytes"})
		}
	}
	return s.Storage.PutBlobs(ctx, list)
}

func (s *cutStorage) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	s.d.step("a commit")
	s.mu.Lock()
	first := s.first
	s.first = nil
	s.mu.Unlock()
	if first != nil {
		first()
	}
	if slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return s.refuse != "" && c.Path == s.refuse }) {
		return contract.CommitResult{}, contract.NewError(contract.CodeConflict, "refused").WithDetails(map[string]any{
			"conflicts": []map[string]any{{"path": s.refuse, "expected": nil, "current": nil}}})
	}
	for _, c := range req.Changes {
		if en, has := s.Storage.Entry(ns, c.Path); s.before && c.FromData != nil && has && en.Kind != contract.EntryFile {
			return contract.CommitResult{}, contract.NewError(contract.CodeConflict, "refused").WithDetails(map[string]any{
				"conflicts": []map[string]any{{"path": c.Path, "expected": nil, "current": en, "data": true}}})
		}
	}
	r, err := s.Storage.Commit(ctx, ns, req)
	for _, c := range req.Changes {
		if !strings.Contains(c.Path+c.To, "/.git") {
			s.d.w.trace("  %s commits %s %s%s, on data %v: %v", s.d.id, c.Op, c.Path, c.To, c.FromData != nil, err)
		}
	}
	if err != nil {
		return r, err
	}
	s.mu.Lock()
	s.puts = append(s.puts, req.Changes...)
	for _, c := range req.Changes {
		for _, p := range []string{c.Path, c.From, c.To} {
			en, _ := s.Storage.Entry(ns, p)
			s.took[p] = contract.Entry{Version: r.Seq, ContentID: en.ContentID}
		}
	}
	s.mu.Unlock()
	s.d.step("the answer of a commit")
	return r, nil
}

// sent are the changes of a path that the router took from this device since the last call.
func (s *cutStorage) sent() []contract.Change {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.puts
	s.puts = nil
	return out
}

func (w *town) device(id string, kind contract.DeviceKind) *hand { return w.join(id, kind, w.sleeps) }

func (w *town) join(id string, kind contract.DeviceKind, old bool) *hand {
	w.t.Helper()
	dir, err := filepath.EvalSymlinks(w.t.TempDir())
	ok(w.t, err)
	d := &hand{w: w, t: w.t, id: id, kind: kind, dir: dir, root: filepath.Join(dir, "work", "space"), old: old, locked: map[string]bool{}, heard: map[string]int64{}, late: map[string]bool{},
		unheard: map[string]bool{}, st: &cutStorage{Storage: w.st.As(id, id), took: map[string]contract.Entry{}}}
	d.st.d = d
	ok(w.t, os.MkdirAll(d.root, 0o755))
	w.devs = append(w.devs, d)
	d.start()
	w.t.Cleanup(d.stop)
	return d
}

func (d *hand) spaces() []contract.LocalSpace {
	return []contract.LocalSpace{{SpaceID: handNS, Path: d.root, Name: "space"}}
}

// start starts the program; its first round is through when start returns.
func (d *hand) start() {
	d.t.Helper()
	d.looked = false
	d.connects()
	state := filepath.Join(d.dir, "state")
	log := slog.New(slog.DiscardHandler)
	if os.Getenv("LUNAFOLD_SYNC_TEST_LOG") != "" {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})).With("device", d.id)
	}
	router := fakes.NewRouter()
	welcome := contract.DeviceWelcomeMsg{DeviceID: d.id, DeviceName: d.id, Kind: d.kind, ServerTime: time.Now().UnixMilli(),
		Spaces: []contract.Space{{SpaceID: handNS, Name: "space", CaseInsensitive: true}}}
	if d.w.heads {
		welcome.Heads = map[string]int64{handNS: d.w.st.Head(handNS)}
	}
	router.SetWelcome(welcome)
	d.router = router
	deps := contract.SyncDeps{Storage: d.st, Router: router, Clock: contract.SystemClock, Role: d.kind, StateDir: state,
		Settings: func() contract.Settings { return contract.Settings{StorageBudgetBytes: d.w.budget.Load()} }, Spaces: d.spaces}
	if !d.old {
		d.w.st.KnowsData(d.id, d.kind)
		deps.Data = d
	}
	if d.w.books != nil {
		deps.Book = d.w.books.Book(d.id, d.id, d.kind)
	}
	opts := lfsync.Options{FileSyncDebounce: 20 * time.Millisecond, FullRescanInterval: time.Hour, NoWatcher: true,
		BigFolderWait: cmp.Or(d.w.folderWait, 3*time.Second), Logger: log}
	if d.id == d.w.pc {
		lfsync.WindowsDisk(&opts)
	}
	s, err := lfsync.NewWithOptions(deps, opts)
	ok(d.t, err)
	d.s = s
	if !d.old {
		self := func() string { return d.id }
		use := func(context.Context, string) ([]contract.DataOpen, error) { return nil, nil }
		layer, err := data.Open(data.Options{StateDir: state, Self: self, Known: s.Known, Role: d.kind, Use: use, Settle: time.Nanosecond, Logger: log})
		ok(d.t, err)
		if d.w.pack > 0 {
			*(*int)(unsafe.Pointer(reflect.ValueOf(layer).Elem().FieldByName("packMin").UnsafeAddr())) = d.w.pack
		}
		o := disk.Options{StateDir: state, Folder: filepath.Join(d.dir, "work", ".lunafold-data"), Role: d.kind, Self: self,
			Kind: func(id string) contract.DeviceKind {
				if strings.HasPrefix(id, "gpu") {
					return contract.DeviceMachine
				}
				return contract.DeviceLaptop
			},
			DeviceName: self, Spaces: d.spaces, OwnRule: s.OwnRule, Records: layer, Use: use, Logger: log, Clock: contract.SystemClock, Entry: s.Entry, Known: s.Known,
			Retention: func() time.Duration { return contract.HistoryRetentionDays * 24 * time.Hour }}
		if d.kind == contract.DeviceMachine {
			o.OwnRule = nil
		}
		store, err := disk.Open(handCtx, o)
		ok(d.t, err)
		d.mu.Lock()
		d.layer, d.store = layer, store
		d.mu.Unlock()
	}
	if d.w.late {
		d.shut.Store(true)
	}
	ok(d.t, s.Start(handCtx, d.spaces(), contract.PathProfile{}))
	_ = s.Rescan(handCtx, handNS)
}

// connects is a new connection to the router. The device says what it holds (data.hold), and the router says each word again that this
// one has not followed.
func (d *hand) connects() {
	clear(d.heard)
	d.said = map[string]int64{}
	for _, set := range d.w.hub.All(handNS) {
		d.said[set.Path] = set.Version
	}
}

func (d *hand) stop() {
	if d.s == nil {
		return
	}
	ctx, cancel := context.WithTimeout(handCtx, 20*time.Second)
	defer cancel()
	if err := d.s.Stop(ctx); err != nil {
		d.t.Errorf("%s: Stop: %v", d.id, err)
	}
	d.s = nil
	if d.layer != nil {
		d.store.Close()
		_ = d.layer.Close()
		d.mu.Lock()
		d.layer, d.store = nil, nil
		d.mu.Unlock()
	}
}

func (d *hand) restart() { d.stop(); d.start() }

// contract.SyncData, as the device of the program answers it.

func (d *hand) On() (on, known bool) {
	if d.shut.Load() {
		return false, false
	}
	return d.w.on.Load(), true
}

func (d *hand) Has(ns, p string) (contract.DataSet, bool) {
	d.mu.Lock()
	l := d.layer
	d.mu.Unlock()
	if l == nil || d.shut.Load() {
		return contract.DataSet{}, false
	}
	set, has := l.Here(ns, p)
	if !has {
		if _, at, of := l.Stat(ns, p); of {
			set, has = l.Here(ns, at)
		}
	}
	return set, has && set.Version > 0 && set.DeletedAt == nil
}

func (d *hand) Release(ctx context.Context, ns, p string, ended int64) (contract.DataStat, error) {
	if asks := d.asks.Swap(nil); asks != nil {
		(*asks)()
	}
	d.mu.Lock()
	l, locked := d.layer, d.locked[p] || d.saying == p
	d.mu.Unlock()
	if l == nil || locked || d.shut.Load() {
		return contract.DataStat{}, contract.NewError(contract.CodeLocked, "a transfer has it")
	}
	d.step("a release")
	was, err := l.Release(ctx, ns, p, ended)
	if err == nil {
		d.step("the end of a release")
	}
	return was, err
}

// hold has a transfer hold the file at p, or let go of it.
func (d *hand) hold(p string, yes bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.locked[p] = yes
}

func (d *hand) Scanned(string)                   {}
func (d *hand) Changed(_ string, paths []string) {}

// The steps of a device.

// scan is a whole round of the file sync: it takes what is new and sends what changed.
func (d *hand) scan() {
	d.t.Helper()
	if err := d.s.Rescan(handCtx, handNS); err != nil && !d.isDead() {
		d.t.Fatalf("%s: Rescan: %v", d.id, err)
	}
}

// look says what changed of the big files, and takes the answers. It returns how many changes it said.
func (d *hand) look() (said int) {
	d.t.Helper()
	d.shut.Store(false)
	if d.old || !d.w.on.Load() || !d.s.DataReady(handNS) {
		return 0
	}
	o := lfsync.DataTreeOptions{Root: d.root, Strict: d.kind == contract.DeviceMachine, CaseInsensitive: true,
		Leaves: func(p string, size int64) bool { return d.s.Leaves(handNS, p, size) }}
	if d.kind == contract.DeviceLaptop {
		o.OwnRule = func(p string) ([]byte, bool) { return d.s.OwnRule(handNS, p) }
	}
	tree, err := lfsync.OpenDataTree(o)
	ok(d.t, err)
	defer tree.Close()
	found, err := d.layer.Look(handCtx, handNS, tree, d.store)
	ok(d.t, err)
	d.looked = true
	for _, c := range found.Changes {
		if d.say(c) {
			said++
		}
		if d.isDead() {
			return said
		}
	}
	if d.waiting = found.Waiting; !slices.Equal(d.back, found.Ordinary) {
		d.back = found.Ordinary
		said++
	}
	if len(found.Ordinary) > 0 {
		d.w.trace("  %s gives back %q", d.id, found.Ordinary)
		d.s.TakeBack(handNS, found.Ordinary)
	}
	return said
}

// say tells the router one change, as datasync does.
func (d *hand) say(c contract.DataChange) bool {
	d.t.Helper()
	says := func(p string) { d.mu.Lock(); d.saying = p; d.mu.Unlock() }
	says(c.Path)
	defer says("")
	if c.Op == contract.DataPut && c.Kind == contract.DataFileSet {
		now, _ := lfsync.DataStatAt(d.abs(c.Path))
		c.Entry = d.s.Entry(handNS, c.Path, now)
	}
	if d.at("a word") != nil {
		return true
	}
	now, err := d.w.hub.Say(d.id, d.kind, c)
	d.w.trace("  %s says %s %s%s on %d: %d, deleted %v, entry %v, %v", d.id, c.Op, c.Path, c.From, c.Base, now.Version, now.DeletedAt != nil, now.Entry != nil, err)
	switch from, _ := d.w.hub.Get(handNS, c.From); {
	case c.Op == contract.DataDelete && now.Entry != nil:
		d.late[c.Path] = true
	case c.Op == contract.DataMove && from.Entry != nil:
		d.late[c.From] = true
	}
	if d.at("the answer to a word") != nil {
		return true
	}
	noMove := c.Op == contract.DataMove && (contract.IsCode(err, contract.CodeConflict) || contract.IsCode(err, contract.CodeInvalidState))
	if noMove { // the old one is gone, and what is here is a new one at the new path (data-moves.md §4.5)
		_, goneErr := d.w.hub.Say(d.id, d.kind, contract.DataChange{SpaceID: c.SpaceID, Path: c.From, Kind: c.Kind, Op: contract.DataDelete, Base: c.Base})
		d.w.trace("  %s says that %s is gone: %v", d.id, c.From, goneErr)
	}
	var e *contract.Error
	switch {
	case fakes.NoPath(err):
		return false // it is said again after the next look
	case err == nil, contract.IsCode(err, contract.CodeNotFound), noMove && contract.IsCode(err, contract.CodeInvalidState):
		ok(d.t, d.layer.Answer(c, now))
		return now.ManifestID != c.ManifestID || c.Op != contract.DataPut || now.Home == d.id
	case errors.As(err, &e) && e.Code == contract.CodeConflict:
		switch {
		case now.Entry != nil:
			d.s.Told(handNS, []contract.DataSet{now})
			if !noMove {
				return false
			}
		case e.Details["older"] == true:
			ok(d.t, d.layer.Older(c, now))
			return true
		}
		ok(d.t, d.layer.Answer(c, now))
		return true
	case contract.IsCode(err, contract.CodeInvalidState):
		return false
	}
	d.t.Fatalf("%s: say %+v: %v", d.id, c, err)
	return false
}

// told says the word of a big file that was deleted or has ended to the file sync (data.changed), once in a connection. Of an end the
// router tells only who has a copy of before, and the one that ended it nothing until its next connection.
func (d *hand) told(set contract.DataSet) bool {
	here, has := d.layer.Here(handNS, set.Path)
	if set.DeletedAt == nil || d.heard[set.Path] >= set.Version || has && here.Version >= set.Version ||
		set.Entry != nil && (!has || set.Home == d.id && d.said[set.Path] < set.Version) {
		return false
	}
	d.heard[set.Path] = set.Version
	d.w.trace("  %s hears of %s: %d, ended %v", d.id, set.Path, set.Version, set.Entry != nil)
	d.s.Told(handNS, []contract.DataSet{set})
	return true
}

// hears is data.changed alone: nothing is brought and nothing is taken away.
func (d *hand) hears() {
	if d.shut.Store(false); d.s == nil || d.old || !d.w.on.Load() {
		return
	}
	for _, set := range d.w.hub.All(handNS) {
		d.told(set)
	}
}

// takes brings the versions that this device lacks, and follows the deletes. It returns how many it took. As in datasync, nothing
// is placed before the first look of a program.
func (d *hand) takes() (took int) {
	d.t.Helper()
	d.shut.Store(false)
	if d.old || !d.w.on.Load() || !d.s.DataReady(handNS) {
		return 0
	}
	if !d.looked {
		if took = d.look(); d.isDead() {
			return took
		}
	}
	for _, set := range d.w.hub.All(handNS) {
		here, has := d.layer.Here(handNS, set.Path)
		news := d.told(set)
		if news {
			took++
		}
		switch {
		case set.Entry != nil: // the file sync has it
			continue
		case set.DeletedAt != nil:
			if !has && !news || here.Version >= set.Version {
				continue // one without a copy can wait for the version that is deleted: it follows once too
			}
		case has && here.Version >= set.Version:
			d.w.hub.Holds(d.id, set)
			continue
		default:
			if !d.pull(set) {
				continue
			}
		}
		if d.at("a placing") != nil {
			return took
		}
		err := d.store.Place(handCtx, set)
		d.w.trace("  %s places %s %d, deleted %v: %v", d.id, set.Path, set.Version, set.DeletedAt != nil, err)
		if contract.IsCode(err, contract.CodeConflict) || contract.IsCode(err, contract.CodeLocked) || contract.IsCode(err, contract.CodeForbidden) ||
			contract.IsCode(err, contract.CodeParentNotDir) || contract.IsCode(err, contract.CodeInvalidState) {
			continue // after the next look, or while the rules here keep what is in the way
		}
		ok(d.t, err)
		if took++; d.at("the word that it is placed") != nil {
			return took
		}
		d.w.hub.Holds(d.id, set)
	}
	return took
}

// pull brings a version from any device that has it.
func (d *hand) pull(set contract.DataSet) bool {
	d.t.Helper()
	for _, from := range d.w.devs {
		if from == d || from.layer == nil || d.w.way != nil && !d.w.way(from, d) {
			continue
		}
		if h, has := from.layer.Here(handNS, set.Path); !has || h.Version != set.Version {
			continue
		}
		tr := contract.DataTransfer{Set: set, From: from.id, To: d.id}
		src, err := from.store.Source(handCtx, tr)
		if err != nil {
			continue
		}
		err = d.transfer(src, tr)
		src.Close()
		if err == nil {
			return true
		}
		if !contract.IsCode(err, contract.CodeConflict) && !contract.IsCode(err, contract.CodeForbidden) {
			d.t.Fatalf("%s: %s from %s: %v", d.id, set.Path, from.id, err)
		}
	}
	return false
}

func (d *hand) transfer(src contract.DataSource, tr contract.DataTransfer) error {
	to, err := d.store.Sink(handCtx, tr)
	if err != nil {
		return err
	}
	defer to.Close()
	if to.NeedsManifest() {
		var text bytes.Buffer
		if err := src.Manifest(&text); err != nil {
			return err
		}
		if err := to.TakeManifest(handCtx, &text); err != nil {
			return err
		}
	}
	for {
		at, pieces, err := to.Next(handCtx)
		if err != nil {
			return err
		}
		if len(pieces) == 0 {
			return to.Finish(handCtx)
		}
		if err := src.Pieces(handCtx, at, int64(len(pieces)), func(p []byte) error { return to.Take(handCtx, p) }); err != nil {
			return err
		}
	}
}

// settle goes round all devices until nothing is left to do.
func (w *town) settle() {
	w.t.Helper()
	head := func() int64 { return w.st.Head(handNS) }
	for quiet, round := 0, 0; quiet < 2; round++ {
		if round == 40 {
			w.t.Fatalf("the devices never come to rest, killed at %q", w.died)
		}
		before, did := head(), 0
		for _, d := range w.devs {
			if d.s == nil {
				continue
			}
			for _, step := range []func() int{func() int { d.scan(); return 0 }, func() int { return d.look() + d.waiting }, d.takes} {
				if did += step(); d.isDead() {
					d.revive()
					did++
				}
			}
		}
		if quiet++; did > 0 || head() != before {
			quiet = 0
		}
	}
}

// Files.

func (d *hand) abs(p string) string { return filepath.Join(d.root, filepath.FromSlash(p)) }

// write puts a file in place by a rename.
func (d *hand) write(p, text string) {
	d.t.Helper()
	ok(d.t, os.MkdirAll(filepath.Dir(d.abs(p)), 0o755))
	tmp := filepath.Join(d.dir, "new")
	ok(d.t, os.WriteFile(tmp, []byte(text), 0o644))
	ok(d.t, os.Rename(tmp, d.abs(p)))
}

func (d *hand) remove(p string) { d.t.Helper(); ok(d.t, os.RemoveAll(d.abs(p))) }

func (d *hand) rename(from, to string) {
	d.t.Helper()
	ok(d.t, os.MkdirAll(filepath.Dir(d.abs(to)), 0o755))
	ok(d.t, os.Rename(d.abs(from), d.abs(to)))
}

func (d *hand) read(p string) string {
	b, err := os.ReadFile(d.abs(p))
	if err != nil {
		return "(none)"
	}
	return short(string(b))
}

func (d *hand) has(p, want string) {
	d.t.Helper()
	if got := d.read(p); got != short(want) {
		d.t.Errorf("%s: %s is %q, want %q", d.id, p, got, short(want))
	}
}

// files are the texts of the space without git's own, by path.
func (d *hand) files() map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.Name() == ".git" {
			return filepath.SkipDir
		}
		if e.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(d.root, p)
			out[filepath.ToSlash(rel)] = short(string(b))
		}
		return nil
	})
	return out
}

func (d *hand) noCopies() {
	d.t.Helper()
	for p := range d.files() {
		if strings.Contains(p, "(conflict from") {
			d.t.Errorf("%s has %s", d.id, p)
		}
	}
}

// git runs git in a folder of the space, away from this computer's own settings.
func (d *hand) git(dir string, args ...string) {
	d.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = d.abs(dir)
	cmd.Env = append(os.Environ(), "HOME="+d.dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CEILING_DIRECTORIES="+d.root)
	if out, err := cmd.CombinedOutput(); err != nil {
		d.t.Fatalf("%s: git %v: %v %s", d.id, args, err, out)
	}
}

// weights is a text that is long enough for a file of weights, which is data when git does not track it.
func weights(name string) string {
	return name + "\n" + strings.Repeat("w", contract.SingleChunkMaxBytes)
}

// short is the text without what makes it long.
func short(text string) string { return strings.TrimRight(strings.TrimRight(text, "w\x00"), "\n") }

func (w *town) marked(p string) bool { return w.hub.Marked(handNS, p) }

// isData fails when the file at p is not a live big one.
func (w *town) isData(p string) contract.DataSet {
	w.t.Helper()
	set, has := w.hub.Get(handNS, p)
	if !has || set.DeletedAt != nil {
		w.t.Fatalf("%s is no big file: %+v", p, set)
	}
	return set
}

// isOrdinary fails when the file at p is a big one, or has no entry.
func (w *town) isOrdinary(p string) contract.Entry {
	w.t.Helper()
	if set, has := w.hub.Get(handNS, p); has && set.DeletedAt == nil {
		w.t.Fatalf("%s is still a big file: %+v", p, set)
	}
	en, has := w.st.Entry(handNS, p)
	if !has || w.marked(p) {
		w.t.Fatalf("%s has no ordinary entry", p)
	}
	return en
}

var errGone = errors.New("the connection is lost")

func pair(t testing.TB) (*town, *hand, *hand) {
	w := newTown(t)
	return w, w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
}

// repo makes a project with a repository and one tracked file, on all devices.
func (w *town) repo(d *hand) {
	d.write("p/main.py", "print()")
	d.git("p", "init", "-q")
	d.git("p", "add", "main.py")
	w.settle()
}

// An ordinary file grows into a big one and comes back with `git add`, and goes again with `git rm --cached`: every device has it
// all the time, once, and nobody deletes or copies it.
func TestHandThereAndBack(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/m.pt", "small")
	w.settle()
	small := w.isOrdinary("p/m.pt")
	gpu.has("p/m.pt", "small")

	lap.write("p/m.pt", weights("one"))
	w.settle()
	w.isData("p/m.pt")
	gpu.has("p/m.pt", "one")
	if en, _ := w.st.Entry(handNS, "p/m.pt"); en.Version != small.Version {
		t.Errorf("the entry changed: %+v", en)
	}

	gpu.write("p/m.pt", weights("two"))
	w.settle()
	lap.has("p/m.pt", "two")

	lap.git("p", "add", "m.pt")
	lap.st.sent()
	w.settle()
	en := w.isOrdinary("p/m.pt")
	if en.Size != int64(len(weights("two"))) {
		t.Errorf("the entry is of %d bytes", en.Size)
	}
	for _, c := range lap.st.sent() {
		if c.Path == "p/m.pt" && c.FromData == nil {
			t.Errorf("it came back without fromData: %+v", c)
		}
	}
	gpu.write("p/m.pt", weights("three"))
	w.settle()
	lap.has("p/m.pt", "three")
	w.isOrdinary("p/m.pt")

	lap.git("p", "rm", "-q", "-f", "--cached", "m.pt")
	w.settle()
	w.isOrdinary("p/m.pt") // the router has it as it is
	gpu.write("p/m.pt", weights("four"))
	w.settle()
	w.isData("p/m.pt")
	for _, d := range w.devs {
		d.has("p/m.pt", "four")
		d.noCopies()
	}
	lap.remove("p/m.pt")
	w.settle()
	w.same()
	if gpu.read("p/m.pt") != "(none)" || w.hubLive("p/m.pt") {
		t.Error("the delete did not go through")
	}
}

func (w *town) hubLive(p string) bool {
	set, has := w.hub.Get(handNS, p)
	return has && set.DeletedAt == nil
}

// trashed fails unless a version of big text is in the trash.
func (d *hand) trashed(text string) {
	d.t.Helper()
	d.look() // it puts there what was let go
	trash, err := d.store.Trash()
	ok(d.t, err)
	for _, old := range trash {
		has := false
		ok(d.t, d.store.ReadManifest(old.Set, func(f contract.DataFile) error {
			has = has || f.Size == int64(len(weights(text))) && f.Pieces[0].SHA256 == contract.SHA256Hex([]byte(weights(text)))
			return nil
		}))
		if has {
			return
		}
	}
	d.t.Errorf("%s has no %q in its trash", d.id, text)
}

// copies are the texts of a file and of its conflict copies on a device.
func (d *hand) texts(p string) (out []string) {
	stem := strings.TrimSuffix(p, filepath.Ext(p))
	for q, text := range d.files() {
		if q == p || strings.HasPrefix(q, stem+" (conflict from") {
			out = append(out, text)
		}
	}
	slices.Sort(out)
	return out
}

// lineOf reports whether a pack has the file at p.
func (d *hand) lineOf(pack contract.DataSet, p string) (has bool) {
	if strings.HasPrefix(p, pack.Path+"/") {
		ok(d.t, d.store.ReadManifest(pack, func(f contract.DataFile) error {
			has = has || pack.FilePath(f.Path) == p
			return nil
		}))
	}
	return has
}

// inPack reports whether a pack that the router has, and d too, has the file at p.
func (d *hand) inPack(p string) bool {
	return slices.ContainsFunc(d.w.hub.All(handNS), func(s contract.DataSet) bool {
		return s.DeletedAt == nil && s.Kind == contract.DataPack && d.lineOf(s, p)
	})
}

// same fails when the devices do not all have the same files, or when a file of them is with both sides or with none.
func (w *town) same() {
	w.t.Helper()
	var first *hand
	for _, d := range w.devs {
		if d.s == nil || d.old && !w.sleeps {
			continue
		}
		if first == nil {
			first = d
			continue
		}
		if a, b := first.files(), d.files(); !maps.Equal(a, b) {
			w.t.Errorf("%s has %v\n%s has %v", first.id, a, d.id, b)
		}
	}
	for p := range first.files() {
		if strings.HasPrefix(filepath.Base(p), ".") {
			continue // rule files, which a laptop keeps for itself in part
		}
		_, has := w.st.Entry(handNS, p)
		if ordinary, big := has && !w.marked(p), w.hubLive(p) || first.inPack(p); ordinary == big {
			w.t.Errorf("%s: with the file sync %v, with the data layer %v", p, ordinary, big)
		}
	}
}

// A program is killed at each step of the hand-over, once at a time, and started again: each time the newest version is on
// every device once.
func TestHandCutAtEveryStep(t *testing.T) {
	for name, play := range map[string]func(w *town, lap *hand) (want string){
		"to big": func(w *town, lap *hand) string {
			lap.write("p/m.pt", weights("one"))
			return "one"
		},
		"to ordinary": func(w *town, lap *hand) string {
			lap.write("p/m.pt", weights("one"))
			w.settle()
			lap.git("p", "add", "m.pt")
			return "one"
		},
		"there and back": func(w *town, lap *hand) string {
			lap.git("p", "add", "m.pt")
			lap.write("p/m.pt", weights("one"))
			w.settle()
			lap.git("p", "rm", "-q", "-f", "--cached", "m.pt")
			lap.write("p/m.pt", weights("two"))
			return "two"
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for n := 1; ; n++ {
				w, lap, _ := pair(t)
				w.repo(lap)
				lap.write("p/m.pt", "small")
				w.settle()
				want := play(w, lap)
				w.mu.Lock()
				w.cutAt = w.points + n
				w.mu.Unlock()
				w.settle()
				for _, d := range w.devs {
					d.has("p/m.pt", want)
					d.noCopies()
				}
				w.same()
				if t.Failed() {
					t.Fatalf("killed at step %d, %s", n, w.died)
				}
				for _, d := range w.devs {
					d.stop()
				}
				if w.died == "" {
					if n < 5 {
						t.Errorf("only %d steps", n-1)
					}
					return
				}
			}
		})
	}
}

// The server gives a big file to the file sync, the owner deletes or writes it on this computer, which has not heard of that yet,
// and a program is killed at any step then: his version is the one everywhere.
func TestHandCutWhileTheOwnerIsAtIt(t *testing.T) {
	for want, act := range map[string]func(lap *hand){
		"(none)": func(lap *hand) { lap.remove("p/m.pt") },
		"two":    func(lap *hand) { lap.write("p/m.pt", weights("two")) },
	} {
		for _, born := range []string{"big", "small"} {
			t.Run(want+", born "+born, func(t *testing.T) {
				t.Parallel()
				for n := 1; ; n++ {
					w, lap, gpu := pair(t)
					w.repo(lap)
					if born == "small" {
						lap.write("p/m.pt", "small")
						w.settle()
					}
					lap.write("p/m.pt", weights("one"))
					w.settle()
					w.isData("p/m.pt")
					w.roomBig(int64(len(weights("one"))) * 10)
					gpu.scan()
					w.isOrdinary("p/m.pt")
					act(lap)
					w.mu.Lock()
					w.cutAt = w.points + n
					w.mu.Unlock()
					w.settle()
					for _, d := range w.devs {
						d.has("p/m.pt", want)
						d.noCopies()
					}
					w.same()
					if t.Failed() {
						t.Fatalf("killed at step %d, %s", n, w.died)
					}
					for _, d := range w.devs {
						d.stop()
					}
					if w.died == "" {
						if n < 5 {
							t.Errorf("only %d steps", n-1)
						}
						return
					}
				}
			})
		}
	}
}

// The same, and the server does it right after this computer read the feed, so that it hears of it by the word that a big file ended:
// then it looks at the file by itself, and does so again after a start.
func TestHandCutWhenTheWordWasFirst(t *testing.T) {
	for want, act := range map[string]func(lap *hand){
		"(none)": func(lap *hand) { lap.remove("p/m.pt") },
		"one":    func(*hand) {},
		"two":    func(lap *hand) { lap.write("p/m.pt", weights("two")) },
		"three":  func(lap *hand) { lap.write("p/m.pt", "three") },
	} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			for n := 1; ; n++ {
				w, lap, gpu := pair(t)
				w.repo(lap)
				lap.write("p/m.pt", weights("one"))
				w.settle()
				w.isData("p/m.pt")
				gpu.write("p/new.md", "something for the feed")
				gpu.scan()
				w.roomBig(int64(len(weights("one"))) * 10)
				act(lap)
				then := func() {
					gpu.scan()
					lap.hears()
					w.mu.Lock()
					w.cutAt = w.points + n
					w.mu.Unlock()
				}
				lap.st.after.Store(&then)
				lap.scan()
				w.settle()
				for _, d := range w.devs {
					d.has("p/m.pt", want)
					d.noCopies()
				}
				w.same()
				if t.Failed() {
					t.Fatalf("killed at step %d, %s", n, w.died)
				}
				for _, d := range w.devs {
					d.stop()
				}
				if w.died == "" {
					if n < 3 {
						t.Errorf("only %d steps", n-1)
					}
					return
				}
			}
		})
	}
}

// A file changes while it changes hands, on one device or on both: the newest one is in place, and what the other wrote
// beside it.
func TestHandChangedInThatMoment(t *testing.T) {
	begin := func(t *testing.T) (*town, *hand, *hand) {
		w, lap, gpu := pair(t)
		w.repo(lap)
		lap.write("p/m.pt", "small")
		w.settle()
		return w, lap, gpu
	}
	both := func(t *testing.T, w *town, texts ...string) {
		t.Helper()
		w.settle()
		w.same()
		for _, d := range w.devs {
			if got := d.texts("p/m.pt"); !slices.Equal(got, texts) {
				t.Errorf("%s has %q, want %q", d.id, got, texts)
			}
		}
	}
	t.Run("grown there, edited here", func(t *testing.T) {
		w, lap, gpu := begin(t)
		lap.write("p/m.pt", weights("one"))
		lap.scan()
		lap.look()
		gpu.write("p/m.pt", "small edit")
		both(t, w, "one", "small edit") // two edits of one entry
	})
	t.Run("edited here first", func(t *testing.T) {
		w, lap, gpu := begin(t)
		lap.write("p/m.pt", weights("one"))
		gpu.write("p/m.pt", "small edit")
		gpu.scan()
		both(t, w, "one", "small edit")
	})
	t.Run("grown on both", func(t *testing.T) {
		w, lap, gpu := begin(t)
		lap.write("p/m.pt", weights("one"))
		gpu.write("p/m.pt", weights("two"))
		both(t, w, "one", "two") // the same
	})
	t.Run("tracked here, trained there", func(t *testing.T) {
		for _, first := range []string{"lap", "gpu"} {
			w, lap, gpu := begin(t)
			lap.write("p/m.pt", weights("one"))
			w.settle()
			lap.git("p", "add", "m.pt")
			gpu.write("p/m.pt", weights("two"))
			if first == "gpu" {
				gpu.scan()
				gpu.look()
				both(t, w, "two") // it came before the way back began
				continue
			}
			lap.scan()
			lap.look()
			lap.scan()
			w.isOrdinary("p/m.pt")
			both(t, w, "two") // the file only changed sides there, so what the server wrote is on top of it
		}
	})
	t.Run("written while it goes back", func(t *testing.T) {
		w, lap, _ := begin(t)
		lap.write("p/m.pt", weights("one"))
		w.settle()
		lap.git("p", "add", "m.pt")
		lap.scan()
		lap.look()
		lap.write("p/m.pt", weights("two"))
		both(t, w, "two")
		w.isOrdinary("p/m.pt")
	})
}

// A delete or a rename in the moment in which the file changes hands.
func TestHandGoneInThatMoment(t *testing.T) {
	for _, big := range []bool{false, true} { // which side has it when it begins
		for _, looks := range []int{0, 1, 2} { // how far the hand-over is
			for _, renamed := range []bool{false, true} {
				t.Run(fmt.Sprintf("big %v, looks %d, renamed %v", big, looks, renamed), func(t *testing.T) {
					t.Parallel()
					w, lap, _ := pair(t)
					w.repo(lap)
					lap.write("p/m.pt", "small")
					w.settle()
					lap.write("p/m.pt", weights("one"))
					if big {
						w.settle()
						lap.git("p", "add", "m.pt")
					}
					if looks > 0 {
						lap.scan()
						lap.look()
					}
					if looks > 1 {
						lap.scan()
					}
					if renamed {
						lap.rename("p/m.pt", "p/n.pt")
					} else {
						lap.remove("p/m.pt")
					}
					w.settle()
					w.same()
					for _, d := range w.devs {
						d.noCopies()
						// A server that saw git's index first gave the file back before it heard of the delete: then it is there again.
						if d.read("p/m.pt") != "(none)" && !(big && !renamed && looks < 2) {
							t.Errorf("%s has it still", d.id)
						}
						if renamed {
							d.has("p/n.pt", "one")
						}
					}
					lap.restart()
					w.settle()
					w.same()
				})
			}
		}
	}
}

// Only this device knows that the file is a big one now, and another one deletes the small one that it has: the big one stays.
func TestHandDeletedElsewhereInThatMoment(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/m.pt", "small")
	w.settle()
	lap.write("p/m.pt", weights("one"))
	lap.scan()
	lap.look()
	gpu.remove("p/m.pt")
	gpu.scan()
	w.settle()
	w.same()
	lap.has("p/m.pt", "one")
}

// The server gives a big file to the file sync, and deletes, renames or writes it before this computer took that: its lid is closed,
// and it reads all of it in one page, or a transfer holds the file. What happened to the file there happens here too.
func TestHandGivenBackAndGoneBeforeWeHeard(t *testing.T) {
	for _, held := range []bool{false, true} {
		for _, edited := range []bool{false, true} {
			for what, act := range map[string]struct {
				room int64 // for how many files the router has room afterwards
				do   func(gpu *hand)
				want []string // the texts at both paths
			}{
				"deleted": {10, func(gpu *hand) { gpu.remove("p/m.pt") }, nil},
				"renamed": {10, func(gpu *hand) { gpu.rename("p/m.pt", "p/n.pt") }, []string{"one"}},
				"a new one": {10, func(gpu *hand) {
					gpu.remove("p/m.pt")
					gpu.scan()
					gpu.write("p/m.pt", weights("two"))
				}, []string{"two"}},
				"a new big one": {0, func(gpu *hand) {
					gpu.remove("p/m.pt")
					gpu.scan()
					gpu.write("p/m.pt", weights("two"))
				}, []string{"two"}},
			} {
				t.Run(fmt.Sprintf("%s, held %v, edited here %v", what, held, edited), func(t *testing.T) {
					t.Parallel()
					w, lap, gpu := pair(t)
					w.repo(lap)
					lap.write("p/m.pt", weights("one"))
					w.settle()
					w.isData("p/m.pt")
					w.roomBig(int64(len(weights("one"))) * 10)
					gpu.scan()
					w.isOrdinary("p/m.pt")
					if held {
						lap.hold("p/m.pt", true)
						lap.scan()
					}
					act.do(gpu)
					w.roomBig(int64(len(weights("one"))) * act.room)
					gpu.scan()
					want := act.want
					if edited {
						lap.write("p/m.pt", weights("EDIT"))
						want = append([]string{"EDIT"}, want...)
					}
					if held {
						lap.scan()
						lap.hold("p/m.pt", false)
						w.roomBig(int64(len(weights("one"))) * act.room) // so this computer could give it back too
						w.settle()
						time.Sleep(contract.GitLockRetryMs * time.Millisecond) // what waits is tried again then
					}
					w.settle()
					w.same()
					for _, d := range w.devs {
						if got := append(d.texts("p/m.pt"), d.texts("p/n.pt")...); !slices.Equal(got, want) {
							t.Errorf("%s has %q, want %q", d.id, got, want)
						}
					}
				})
			}
		}
	}
}

// The server gives a big file to the file sync and deletes it. This computer hears of both in two ways, from the feed and by the word that
// the big file ended, in any order, and a transfer can hold the file until then. When nobody wrote the file here, it goes. What a
// program wrote here before it heard of all that is a new big file for the router, and nothing that is said late takes it away.
func TestHandHearsOfTheEndInAnyOrder(t *testing.T) {
	feed, word := func(d *hand) { d.scan() }, func(d *hand) { d.takes() }
	ways := map[string][]func(*hand){"nothing": nil, "the feed": {feed}, "the word": {word}, "the feed, the word": {feed, word}, "the word, the feed": {word, feed}}
	for _, held := range []bool{false, true} {
		for _, edited := range []bool{false, true} {
			for first, hearsFirst := range ways {
				for then, hearsThen := range ways {
					for last, hearsLast := range ways {
						if os.Getenv("LUNAFOLD_TEST_ALL_ORDERS") == "" && (len(hearsFirst) > 1 || len(hearsThen) > 1 || len(hearsLast) != 1) {
							continue
						}
						t.Run(fmt.Sprintf("held %v, edited %v: given back, %s; deleted, %s; edited, %s", held, edited, first, then, last), func(t *testing.T) {
							t.Parallel()
							w, lap, gpu := pair(t)
							hear := func(steps []func(*hand)) {
								for _, step := range steps {
									step(lap)
								}
							}
							w.repo(lap)
							lap.write("p/m.pt", weights("one"))
							w.settle()
							if held {
								lap.hold("p/m.pt", true)
							}
							w.roomBig(int64(len(weights("one"))) * 10)
							gpu.scan()
							w.isOrdinary("p/m.pt")
							hear(hearsFirst)
							gpu.remove("p/m.pt")
							gpu.scan()
							hear(hearsThen)
							w.roomBig(0)
							if edited {
								lap.write("p/m.pt", weights("EDIT"))
								lap.look()
							}
							hear(hearsLast)
							if held {
								lap.hold("p/m.pt", false)
								time.Sleep(contract.GitLockRetryMs * time.Millisecond) // what waits is tried again then
								hear(hearsLast)
							}
							w.settle()
							w.same()
							want := "(none)"
							if edited {
								want = "EDIT"
							}
							for _, d := range w.devs {
								d.has("p/m.pt", want)
								d.noCopies()
							}
						})
					}
				}
			}
		}
	}
}

// As above, and the server writes the file again as an ordinary one, and deletes that too once this computer has read the feed: the
// index has nothing at the path any more.
func TestHandEndedTwiceBeforeWeHeard(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/m.pt", weights("one"))
	w.settle()
	w.roomBig(int64(len(weights("one"))) * 10)
	gpu.scan()
	w.isOrdinary("p/m.pt")
	gpu.remove("p/m.pt")
	gpu.scan()
	gpu.write("p/m.pt", weights("two"))
	gpu.scan()
	w.isOrdinary("p/m.pt")
	then := func() {
		gpu.remove("p/m.pt")
		gpu.scan()
	}
	lap.st.after.Store(&then)
	lap.scan()
	w.settle()
	w.same()
	for _, d := range w.devs {
		d.has("p/m.pt", "(none)")
		d.noCopies()
	}
}

// The file sync of this computer has the file as an ordinary one, and does not know that it is a big one by now. It sends an edit of it
// while the server gives it back: that is an edit of the version that the server sent.
func TestHandEditedWhileAnotherGivesItBack(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/m.pt", weights("one"))
	w.settle()
	w.roomBig(int64(len(weights("one"))) * 10)
	lap.scan()
	w.settle()
	w.isOrdinary("p/m.pt")
	gpu.write("p/.gitignore", "*.pt\n") // for a moment, which makes it a big one with the same bytes
	gpu.scan()
	gpu.look()
	w.isData("p/m.pt")
	lap.takes()
	gpu.remove("p/.gitignore")
	gpu.scan()
	lap.write("p/m.pt", "small")
	lap.st.mu.Lock()
	lap.st.first = func() {
		for range 2 { // it finds the file, then it asks for room
			w.roomBig(int64(len(weights("one"))) * 10)
			gpu.scan()
		}
	}
	lap.st.mu.Unlock()
	lap.scan()
	w.isOrdinary("p/m.pt")
	w.settle()
	w.same()
	for _, d := range w.devs {
		d.has("p/m.pt", "small")
		d.noCopies()
	}
}

// The server gives the file back while git ignores it here by now, so the file sync would not take it: it changes hands all the same,
// and is a big one again on both. When the server deletes the ordinary one in that moment, the big one stays (as above).
func TestHandGivenBackWhereItIsIgnored(t *testing.T) {
	for _, c := range []struct{ deleted, late bool }{{false, false}, {true, false}, {true, true}} {
		t.Run(fmt.Sprintf("deleted there %v, heard late %v", c.deleted, c.late), func(t *testing.T) {
			w, lap, gpu := pair(t)
			w.repo(lap)
			lap.write("p/m.pt", weights("one"))
			w.settle()
			w.roomBig(int64(len(weights("one"))) * 10)
			gpu.scan()
			w.isOrdinary("p/m.pt")
			given, _ := w.hub.Get(handNS, "p/m.pt")
			lap.write("p/.gitignore", "*.pt\n")
			lap.scan()
			if !c.late {
				lap.takes()
			}
			if c.deleted {
				gpu.remove("p/m.pt")
			}
			gpu.scan()
			if c.late { // its file sync was in the middle of a round when the word came
				lap.s.Told(handNS, []contract.DataSet{given})
			}
			w.settle()
			w.same()
			w.isData("p/m.pt")
			for _, d := range w.devs {
				d.has("p/m.pt", "one")
			}
		})
	}
}

// The rules change under files that are there: nobody deletes one, copies one or loses one.
func TestHandRulesChange(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/m.pt", weights("one"))
	lap.write("p/data/a.csv", "a,b")
	lap.write("p/data/w.pt", weights("two"))
	w.settle()
	for i, rules := range []string{"data/\n", "", "*.pt\n", "data/*\n!data/a.csv\n", ""} {
		lap.write("p/.gitignore", rules)
		w.settle()
		for _, d := range w.devs {
			d.has("p/m.pt", "one")
			d.has("p/data/a.csv", "a,b")
			d.has("p/data/w.pt", "two")
			d.noCopies()
		}
		if t.Failed() {
			t.Fatalf("after rules %d, %q", i, rules)
		}
	}
	lap.write(".lunafoldignore", "*.pt\n")
	w.settle()
	lap.has("p/m.pt", "one")
	gpu.has("p/m.pt", "one")
	lap.remove(".lunafoldignore")
	w.settle()
	w.same()
}

// Devices that come in the middle: a new one gets the newest version at once and never the older entry, and one whose program
// does not know big files goes on with the entry, until its program is new.
func TestHandDevicesJoin(t *testing.T) {
	w, lap, _ := pair(t)
	w.repo(lap)
	lap.write("p/w/m.pt", "small")
	w.settle()
	old := w.join("old", contract.DeviceLaptop, true)
	lap.write("p/w/m.pt", weights("one"))
	lap.scan()
	lap.look()
	mac := w.device("mac", contract.DeviceLaptop)
	gpu2 := w.device("gpu2", contract.DeviceMachine)
	if mac.read("p/w/m.pt") != "(none)" || mac.read("p/w") != "(none)" {
		t.Error("a new computer has the older entry")
	}
	if _, err := os.Stat(mac.abs("p/w")); err == nil {
		t.Error("a new computer has an empty folder")
	}
	w.settle()
	w.same()
	for _, d := range []*hand{mac, gpu2} {
		d.has("p/w/m.pt", "one")
	}
	old.has("p/w/m.pt", "small")

	old.write("p/w/m.pt", "small too")
	w.settle()
	mac.has("p/w/m.pt", "one")
	old.has("p/w/m.pt", "small too")

	old.stop()
	old.old = false
	old.start()
	w.settle()
	w.same()
	mac.has("p/w/m.pt", "small too") // made on the entry from which the big one came, so it is the next version
	mac.trashed("one")
	if got := old.texts("p/w/m.pt"); !slices.Equal(got, []string{"small too"}) {
		t.Errorf("after its new program the old computer has %q", got)
	}
}

// A line leaves a pack: git does not ignore the file any more, and it goes on as an ordinary one.
func TestHandALineLeavesAPack(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/.gitignore", "data/*\n")
	for i := range contract.DataPackMinFiles + 2 {
		name := fmt.Sprintf("p/data/%04d.txt", i)
		ok(t, os.MkdirAll(filepath.Dir(lap.abs(name)), 0o755))
		ok(t, os.WriteFile(lap.abs(name), []byte(name), 0o644))
	}
	w.settle()
	pack, has := w.hub.Get(handNS, "p/data")
	if !has || pack.Kind != contract.DataPack {
		t.Fatalf("no pack: %+v", pack)
	}
	lap.write("p/.gitignore", "data/*\n!data/0001.txt\n")
	w.settle()
	w.same() // it was in the pack, and stays there
	lap.git("p", "add", "data/0001.txt")
	w.settle()
	w.same()
	w.isOrdinary("p/data/0001.txt")
	if now := w.isData("p/data"); now.Files != pack.Files-1 {
		t.Errorf("the pack has %d files, it had %d", now.Files, pack.Files)
	}
	gpu.write("p/data/0001.txt", "edited")
	w.settle()
	lap.has("p/data/0001.txt", "edited")
	lap.has("p/data/0002.txt", "p/data/0002.txt")
}

// A folder whose files the router has is ignored for a while, so they go into a pack and out of it again. After each step every device
// has the newest of each file, also a computer that comes on the way. One whose owner has not accepted the changed rules takes
// nothing from the others, and has the same as they once they are accepted.
func TestHandAFolderIsIgnoredForAWhile(t *testing.T) {
	for _, c := range []struct {
		tracked bool   // the files are in git
		mac     string // when another computer comes
		late    bool   // its owner accepts the rules at the end
	}{
		{}, {tracked: true},
		{mac: "at the start"}, {tracked: true, mac: "at the start"}, {tracked: true, mac: "at the start", late: true},
		{mac: "while it is ignored"}, {tracked: true, mac: "while it is ignored"}, {mac: "while it is ignored", late: true}, {tracked: true, mac: "while it is ignored", late: true},
		{mac: "after that"}, {tracked: true, mac: "after that"},
	} {
		t.Run(fmt.Sprintf("in git %v, another computer %q, late %v", c.tracked, c.mac, c.late), func(t *testing.T) {
			w := newTown(t)
			w.pack = 2
			lap, gpu := w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
			want := map[string]string{"p/main.py": "print()"}
			accept := func() {
				for _, d := range w.devs {
					for _, r := range d.s.Reviews(handNS) {
						ok(t, d.s.AcceptReview(handCtx, handNS, r.Path))
					}
				}
				w.settle()
			}
			// all does it and lets the devices come to rest. Then each has what is wanted.
			all := func(what string, do func()) {
				t.Helper()
				if do(); c.mac == what {
					w.device("mac", contract.DeviceLaptop)
				}
				if w.settle(); !c.late {
					accept()
				}
				for _, d := range w.devs {
					if got := d.files(); !maps.Equal(got, want) && !(c.late && d.id == "mac") {
						t.Errorf("%s: %s has %v, want %v", what, d.id, got, want)
					}
				}
			}
			puts := func(d *hand, p, text string) { d.write(p, text); want[p] = short(text) }
			w.repo(lap)
			all("at the start", func() {
				for _, n := range []string{"a", "b", "c", "d"} {
					puts(lap, "p/data/"+n+".txt", n)
				}
				if c.tracked {
					lap.git("p", "add", "data")
				}
			})
			all("while it is ignored", func() { puts(lap, "p/.gitignore", "data/\n") })
			if set := w.isData("p/data"); set.Kind != contract.DataPack || set.Files != 4 {
				t.Fatalf("no pack of four files: %+v", set)
			}
			all("a file changes and a new one is made", func() { puts(lap, "p/data/a.txt", "a, newer"); puts(lap, "p/data/new.txt", "made later") })
			all("the server changes one", func() { puts(gpu, "p/data/b.txt", "b, newer") })
			all("after that", func() { puts(lap, "p/.gitignore", "") })
			all("one is deleted", func() { lap.remove("p/data/c.txt"); delete(want, "p/data/c.txt") })
			all("the server changes it again", func() { puts(gpu, "p/data/b.txt", "b, newest") })
			all("all of it is in git", func() { lap.git("p", "add", "data") })
			accept()
			w.same()
			w.isOrdinary("p/data/a.txt")
			w.isOrdinary("p/data/new.txt")
		})
	}
}

// A rule goes, and with it, in one batch, comes the entry that it kept out. The server never had that version, so its own file is no
// change of it: an older one makes room, and one that somebody made there stays beside it.
func TestHandAnEntryComesWithTheRule(t *testing.T) {
	room := 4 * (int64(len(weights(""))) + contract.BlobOverheadBytes*2)
	t.Run("the server has an older big file", func(t *testing.T) {
		w, lap, gpu := pair(t)
		w.repo(lap)
		lap.write("p/.gitignore", "data/\n")
		lap.write("p/data/y.pt", weights("one"))
		w.settle()
		w.isData("p/data/y.pt")
		w.roomBig(room)
		lap.write("p/data/y.pt", weights("two"))
		lap.write("p/.gitignore", "")
		for n := 0; n < 3 || n < 10 && w.hubLive("p/data/y.pt"); n++ { // the server hears nothing of it before all is there
			lap.scan()
			lap.look()
		}
		w.isOrdinary("p/data/y.pt")
		gpu.scan()
		w.settle()
		w.same()
		gpu.has("p/data/y.pt", weights("two"))
	})
	t.Run("the server has a file of its own", func(t *testing.T) {
		w, lap, gpu := pair(t)
		w.repo(lap)
		gpu.write("p/m.pt", "small")
		lap.write("p/m.pt", weights("big"))
		lap.write("p/.gitignore", "*.pt\n")
		lap.scan()
		lap.look()
		w.isData("p/m.pt")
		gpu.restart() // it sends its small file before it hears of the rule, and the router takes none there
		w.roomBig(room)
		lap.write("p/.gitignore", "")
		for n := 0; n < 3 || n < 10 && w.hubLive("p/m.pt"); n++ {
			lap.scan()
			lap.look()
		}
		w.isOrdinary("p/m.pt")
		gpu.scan()
		w.settle()
		w.same()
		gpu.has("p/m.pt", weights("big"))
		if got := lap.texts("p/m.pt"); !slices.Contains(got, "small") {
			t.Errorf("the server's own file is gone: %q", got)
		}
	})
}

// The first day on which the router keeps big files, with a computer that was off for a month: all were ordinary files until
// now, and nothing is copied, deleted or sent back.
func TestHandTheFirstDay(t *testing.T) {
	w := newTown(t)
	w.on.Store(false)
	lap, gpu, mac := w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine), w.device("mac", contract.DeviceLaptop)
	w.repo(lap)
	for _, n := range []string{"same", "changed", "deleted"} {
		lap.write("p/w/"+n+".pt", weights(n))
	}
	w.settle()
	w.isOrdinary("p/w/same.pt")
	mac.stop()
	lap.write("p/w/changed.pt", weights("newer"))
	lap.remove("p/w/deleted.pt")
	w.settle()

	w.on.Store(true)
	w.settle()
	w.isOrdinary("p/w/same.pt") // the router has it, so it goes on
	lap.write("p/w/same.pt", weights("next"))
	w.settle()
	w.isData("p/w/same.pt")
	mac.start()
	w.settle()
	w.same()
	for _, d := range []*hand{lap, gpu, mac} {
		d.noCopies()
		d.has("p/w/same.pt", "next")
		d.has("p/w/changed.pt", "newer")
		if d.read("p/w/deleted.pt") != "(none)" {
			t.Errorf("%s has the deleted file", d.id)
		}
	}
}

// A folder with a big file goes: no marked entry brings it back, here or on a device that joins.
func TestHandAFolderGoes(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/w/m.pt", "small")
	lap.write("p/w/deep/notes.txt", "notes")
	w.settle()
	lap.write("p/w/m.pt", weights("one"))
	w.settle()
	lap.remove("p/w")
	w.settle()
	mac := w.device("mac", contract.DeviceLaptop)
	lap.restart()
	gpu.restart()
	w.settle()
	for _, d := range []*hand{lap, gpu, mac} {
		if _, err := os.Stat(d.abs("p/w")); err == nil {
			t.Errorf("%s has the folder: %v", d.id, d.files())
		}
	}
	lap.write("p/w/m.pt", "small again")
	w.settle()
	w.same()
	gpu.has("p/w/m.pt", "small again")
}

// An older program is started again on the same state: it finds nothing changed, and sends and copies nothing.
func TestHandTheOlderProgramAgain(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/m.pt", "small")
	w.settle()
	lap.write("p/m.pt", weights("one"))
	w.settle()
	for _, d := range w.devs {
		d.stop()
		d.st.sent()
		d.old = true
		d.start()
		d.scan()
		if got := d.st.sent(); len(got) > 0 {
			t.Errorf("%s sends %+v", d.id, got)
		}
		d.has("p/m.pt", "one")
		d.noCopies()
		d.stop()
		d.old = false
		d.start()
	}
	w.settle()
	w.same()
	gpu.write("p/m.pt", weights("two"))
	w.settle()
	lap.has("p/m.pt", "two")
	lap.noCopies()
}

// A file that grows while it is written is not sent again and again: once it is a big one by the rules, it waits for the data
// layer, and until that has it the device says that it is only here.
func TestHandAGrowingFile(t *testing.T) {
	w, lap, _ := pair(t)
	w.repo(lap)
	lap.write("p/m.pt", "small")
	w.settle()
	lap.st.sent()
	for i := range 4 {
		lap.write("p/m.pt", weights(strings.Repeat("grown", i+1)))
		lap.scan()
	}
	if got := lap.st.sent(); len(got) > 0 {
		t.Errorf("sent %+v", got)
	}
	unsent := func() bool {
		files, _ := lap.s.Unsent(handNS)
		return slices.ContainsFunc(files, func(f contract.UnsentFile) bool { return f.Path == "p/m.pt" })
	}
	if !unsent() {
		t.Error("nobody says that the file is only here")
	}
	if paths := lap.s.UnsentPaths(handNS); len(paths) > 0 {
		t.Errorf("a move would wait for %q", paths)
	}
	lap.look()
	if unsent() {
		t.Error("the router has heard of the file, and it counts as unsent")
	}
}

// Files of any size are in the folder, and a move takes as long as without them: nothing of them is read or waited for.
func TestHandAMoveWaitsForNoBigFile(t *testing.T) {
	w, lap, _ := pair(t)
	w.repo(lap)
	flush := func(edit string) time.Duration {
		lap.write("p/main.py", edit)
		began := time.Now()
		_, err := lap.s.Flush(contract.WithFlushFolder(handCtx, "p"), handNS)
		ok(t, err)
		return time.Since(began)
	}
	without := flush("print(1)")
	lap.write("p/data/train.bin", "")
	ok(t, os.Truncate(lap.abs("p/data/train.bin"), 400e9)) // it takes no room
	lap.write("p/data/six.bin", "")
	ok(t, os.Truncate(lap.abs("p/data/six.bin"), 6<<30))
	with := flush("print(2)")
	t.Logf("a flush took %v, and %v with 406 GB in the folder", without, with)
	if with > without+2*time.Second {
		t.Errorf("a flush took %v, and %v with 406 GB in the folder", without, with)
	}
	if got := append(lap.s.UnsentPaths(handNS), lap.s.PendingPaths(handNS)...); len(got) > 0 {
		t.Errorf("a move would name %q", got)
	}
	for _, warning := range lap.s.Warnings() {
		t.Errorf("a warning: %+v", warning)
	}
}

// A computer was removed and joins again as another device, on the same folder, which its owner has cleared meanwhile: no
// missing file counts as a delete. The same when a workspace is unlinked and linked again.
func TestHandJoinsAgain(t *testing.T) {
	for _, removed := range []bool{true, false} {
		t.Run(fmt.Sprint("removed ", removed), func(t *testing.T) {
			w, lap, gpu := pair(t)
			mac := w.device("mac", contract.DeviceLaptop)
			w.repo(lap)
			lap.write("p/runs/a.pt", weights("a"))
			lap.write("p/runs/b.pt", weights("b"))
			w.settle()
			mac.has("p/runs/a.pt", "a")
			if removed {
				mac.stop()
				mac.id = "mac2"
				mac.st = &cutStorage{Storage: w.st.As(mac.id, mac.id), d: mac}
			} else {
				ok(t, mac.layer.Forget(handNS))
				mac.stop()
				ok(t, os.RemoveAll(filepath.Join(mac.dir, "state", "sync.db"))) // unlinked, it keeps no record of the workspace
			}
			mac.remove("p/runs")
			w.settle()
			mac.start()
			w.settle()
			for _, d := range []*hand{lap, gpu, mac} {
				d.has("p/runs/a.pt", "a")
				d.has("p/runs/b.pt", "b")
			}
			w.same()
		})
	}
}

// where names the devices and the files or trashes that still have a big text.
func (w *town) where(text string) (out []string) {
	w.t.Helper()
	piece := contract.SHA256Hex([]byte(weights(text)))
	for _, d := range w.devs {
		if d.s == nil {
			continue
		}
		for p, has := range d.files() {
			if has == text {
				out = append(out, d.id+":"+p)
			}
		}
		trash, err := d.store.Trash()
		ok(d.t, err)
		for _, old := range trash {
			_ = d.store.ReadManifest(old.Set, func(f contract.DataFile) error {
				if len(f.Pieces) > 0 && f.Pieces[0].SHA256 == piece {
					out = append(out, d.id+":trash "+old.Set.Path)
				}
				return nil
			})
		}
	}
	return out
}

// A server writes a big file again, and before anybody looks at it the computer has given the file to git and deleted it: what
// the server wrote is a change, not the version that was deleted.
func TestHandWrittenThereAndDeletedHere(t *testing.T) {
	for _, born := range []string{"big", "ordinary"} {
		for _, tracked := range []bool{true, false} {
			for order, play := range map[string]func(gpu *hand){
				"look first":         func(gpu *hand) { gpu.look() },
				"news first":         func(gpu *hand) { gpu.takes() },
				"scan first":         func(gpu *hand) { gpu.scan() },
				"scan, look, scan":   func(gpu *hand) { gpu.scan(); gpu.look(); gpu.scan() },
				"restart, then look": func(gpu *hand) { gpu.restart(); gpu.look() },
				"restart, then news": func(gpu *hand) { gpu.restart(); gpu.takes() },
			} {
				t.Run(fmt.Sprintf("%s, tracked %v, %s", born, tracked, order), func(t *testing.T) {
					t.Parallel()
					w, lap, gpu := pair(t)
					w.repo(lap)
					if born == "ordinary" {
						lap.write("p/m.pt", "small")
						w.settle()
					}
					lap.write("p/m.pt", weights("one"))
					w.settle()
					gpu.has("p/m.pt", "one")
					lap.git("p", "add", "m.pt")
					for range 3 {
						lap.scan()
						lap.look()
					}
					lap.scan()
					w.isOrdinary("p/m.pt")
					lap.remove("p/m.pt")
					if !tracked {
						lap.git("p", "rm", "-q", "-f", "--cached", "m.pt")
					}
					lap.scan()
					if _, has := w.st.Entry(handNS, "p/m.pt"); has {
						t.Fatal("the entry is still there")
					}
					gpu.write("p/m.pt", weights("EDIT"))
					play(gpu)
					w.settle()
					w.same()
					if at := w.where("EDIT"); !slices.Contains(at, "gpu:p/m.pt") || !slices.Contains(at, "lap:p/m.pt") {
						t.Errorf("what the server wrote is at %q", at)
					}
				})
			}
		}
	}
}
