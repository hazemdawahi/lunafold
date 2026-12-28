//go:build darwin || linux

// Package disk is the disk side of big files (data.md §5): every copy is kept a second time under the hash of its content,
// a version on its way goes on after any cut, a version is placed whole or not at all, no disk is filled, and what was
// replaced or deleted waits in the trash. It knows no network and no router: pieces come and go through
// contract.DataSink and contract.DataSource, and what the device holds is in contract.DataRecords.
package disk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Options are what a Store needs. Its functions may be called from any goroutine.
type Options struct {
	// StateDir is ~/.lunafold/state or /data/state: manifests are in data/manifests/, the store's own rows in data/disk.db.
	StateDir string
	// Folder is the data folder to use where it is on the file system of the space: a laptop's ~/.lunafold/data. "" on a
	// machine, which finds its own (data.md §5.1).
	Folder string
	Role   contract.DeviceKind
	// Self is this device's id, Kind the kind of any device, DeviceName the name in conflict copies.
	Self       func() string
	Kind       func(deviceID string) contract.DeviceKind
	DeviceName func() string
	Spaces     func() []contract.LocalSpace
	// OwnRule is a laptop's own copy of a rule file of a space (lfsync.DataTreeOptions). A laptop has to have it: with the rule
	// files on its disk, a machine that changed one would decide what may come and go. nil on a machine.
	OwnRule func(spaceID, path string) (data []byte, ok bool)
	// Owner owns every file placed in a space; nil: this process's user.
	Owner *contract.FileOwner
	// Retention is how long the trash keeps a version: historyRetentionDays.
	Retention func() time.Duration
	Records   contract.DataRecords
	// Entry is what the file sync has of an ordinary file (contract.SyncerData). A version takes the place of a file that is still
	// the one of its index entry: the router keeps that one, so there is no conflict copy. nil: nobody knows.
	Entry func(spaceID, path string, now contract.DataStat) *contract.DataEntryRef
	// Known reports a path that the file sync leaves to the data layer (contract.SyncerData). nil: none.
	Known func(spaceID, path string) bool
	Use   contract.DataUse
	Clock contract.Clock
	// Logger gets paths at debug only; nil discards.
	Logger *slog.Logger
	// Read hears of the bytes of each piece of a new version that is read, which can take minutes. nil: nobody wants to know.
	Read func(bytes int64)
	// Disk is the free and the whole space of the disk that a folder is on; nil: what the system says.
	Disk func(dir string) (free, total int64, err error)
}

// Store implements contract.DataStore and contract.DataKeeper. One process has one Store for a state directory.
type Store struct {
	o         Options
	log       *slog.Logger
	db        *bolt.DB
	manifests string

	// placing is held for a change of a space: one at a time.
	placing sync.Mutex
	// ledger is held by whoever promises room, names kept bytes or frees them.
	ledger sync.Mutex

	mu      sync.Mutex
	folders map[string]*folder // by path, as this process found them
	sinks   map[string]*sink   // open, by the key of what is on its way
	fresh   map[uint64]int64   // bytes that Keep kept and no version names yet, and since when
	// twice are the bytes, by data folder, of the clones that share theirs with a file in place: what they take at most once
	// programs write over all of those files (affords). A little more than that until the next clean-up counts them.
	twice map[string]int64
	texts map[string]int64 // and the manifests that were saved

	// before, when set, runs before each change of the disk and the records, with what changes. An error stops the store
	// there, as a crash would. Only tests set it.
	before func(op, what string) error
	// only, when set, is what every data folder does, and solid takes the holes from every disk (tests).
	only  keeping
	solid bool
	// inodes, when set, is the number of files that a disk has left and can have (tests).
	inodes func(dir string) (free, total int64, err error)
	// batchBytes and batchPieces are dataBatchBytes and dataBatchPieces.
	batchBytes, batchPieces int64
}

var (
	_ contract.DataStore  = (*Store)(nil)
	_ contract.DataKeeper = (*Store)(nil)
)

// flush and dbOptions are the real ones but in tests, which would wait for the drive thousands of times.
var (
	flush     = flushDisk
	dbOptions = bolt.Options{Timeout: time.Second}
)

// Buckets of disk.db.
const (
	onItsWay = "coming" // coming rows by wayKey
	inTrash  = "trash"  // Trashed rows by their id
	asides   = "copies" // conflict copies of steps that are not ended: aside rows by wayKey of the copy
	general  = "meta"   // "folders": the data folders this device made; "age": trashAge
)

// Open opens the store and ends the steps that a crash left open. A step whose disk is not there stays open: Tidy and the
// next change of its space try again.
func Open(ctx context.Context, o Options) (*Store, error) { return openWith(ctx, o, func(*Store) {}) }

func openWith(ctx context.Context, o Options, set func(*Store)) (*Store, error) {
	if o.Role == contract.DeviceLaptop && o.OwnRule == nil {
		return nil, contract.NewError(contract.CodeInternal, "a laptop's store of big files needs the laptop's own rule files")
	}
	s := &Store{o: o, log: o.Logger, manifests: filepath.Join(o.StateDir, "data", "manifests"),
		folders: map[string]*folder{}, sinks: map[string]*sink{}, fresh: map[uint64]int64{}, twice: map[string]int64{}, texts: map[string]int64{},
		batchBytes: contract.DataBatchBytes, batchPieces: contract.DataBatchPieces}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	set(s)
	if err := os.MkdirAll(s.manifests, 0o700); err != nil {
		return nil, err
	}
	if old, _ := filepath.Glob(filepath.Join(s.manifests, "new-*")); len(old) > 0 {
		for _, p := range old {
			_ = os.Remove(p)
		}
	}
	db, err := bolt.Open(filepath.Join(o.StateDir, "data", "disk.db"), 0o600, &dbOptions)
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, contract.NewError(contract.CodeInvalidState, "another process uses the records of big files")
	}
	if err != nil {
		return nil, err
	}
	s.db = db
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, b := range []string{onItsWay, inTrash, asides, general} {
			if _, err := tx.CreateBucketIfNotExists([]byte(b)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		db.Close()
		return nil, err
	}
	s.placing.Lock()
	defer s.placing.Unlock()
	s.resume(ctx)
	return s, nil
}

// Close closes the store. Versions on their way keep what was saved of them.
func (s *Store) Close() error {
	s.mu.Lock()
	open := s.sinks
	s.sinks = map[string]*sink{}
	s.mu.Unlock()
	for _, k := range open {
		_ = k.Close()
	}
	return s.db.Close()
}

// do runs one change of the disk or the records.
func (s *Store) do(op, what string, fn func() error) error {
	if s.before != nil {
		if err := s.before(op, what); err != nil {
			return err
		}
	}
	return fn()
}

func (s *Store) now() int64 { return s.o.Clock.Now().UnixMilli() }

// warn logs an error, with the paths in it at debug only (config.md §1).
func (s *Store) warn(what string, err error) {
	s.log.Warn(what, "code", string(contract.CodeOf(err)))
	s.log.Debug(what, "error", err)
}

// wayKey is the row key of a path of a space.
func wayKey(spaceID, path string) string { return spaceID + "\x00" + path }

// load reads a row; ok is false when there is none.
func load[T any](s *Store, bucket, key string) (v T, ok bool, err error) {
	err = s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket)).Get([]byte(key))
		ok = b != nil
		if !ok {
			return nil
		}
		return json.Unmarshal(b, &v)
	})
	return v, ok, err
}

// loadAll reads every row of a bucket.
func loadAll[T any](s *Store, bucket string) (map[string]T, error) {
	out := map[string]T{}
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(bucket)).ForEach(func(k, b []byte) error {
			var v T
			if err := json.Unmarshal(b, &v); err != nil {
				return err
			}
			out[string(k)] = v
			return nil
		})
	})
	return out, err
}

// save writes rows of a bucket in one transaction; a nil row goes.
func (s *Store) save(bucket string, rows map[string]any) error {
	if len(rows) == 0 {
		return nil
	}
	return s.do("save", bucket, func() error {
		return s.db.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket([]byte(bucket))
			for k, v := range rows {
				if v == nil {
					if err := b.Delete([]byte(k)); err != nil {
						return err
					}
					continue
				}
				data, err := json.Marshal(v)
				if err == nil {
					err = b.Put([]byte(k), data)
				}
				if err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// space is a space's folder, open, with the data folder on its file system.
type space struct {
	id    string
	dir   *lfsync.SpaceDir
	f     *folder
	rules *lfsync.OwnRules // once takes needed them
}

func (sp *space) Close() {
	if sp.rules != nil {
		_ = sp.rules.Close()
	}
	_ = sp.dir.Close()
}

// away is the answer to a space whose folder is not the one that the records are about.
func away() error {
	return contract.NewError(contract.CodeUnavailable, "the workspace's folder is not there")
}

// space opens a space for a version that comes, goes or changes. unavailable also while its folder is another one than the
// records are about, such as in a container that was made anew or where a drive is not connected: until a look has seen it,
// they say nothing about what is here (state.md §9).
func (s *Store) space(id string) (*space, error) {
	sp, err := s.lookSpace(id)
	if err != nil {
		return nil, err
	}
	tree, err := sp.dir.Identity()
	if err == nil {
		var ok bool
		if ok, err = s.o.Records.InTree(id, tree); err == nil && !ok {
			err = away()
		}
	}
	if err != nil {
		sp.Close()
		return nil, err
	}
	return sp, nil
}

// lookSpace opens a space for a look, which may be the first one that sees this folder. unavailable while it is not there, or
// holds nothing although big files were in it: a drive that is not connected. Nothing is made, changed or forgotten until it
// is back.
func (s *Store) lookSpace(id string) (*space, error) {
	for _, sp := range s.o.Spaces() {
		if sp.SpaceID != id {
			continue
		}
		dir, err := lfsync.OpenSpaceDir(sp.Path, s.o.Role == contract.DeviceMachine, s.o.Owner)
		if err != nil || dir.Empty() && s.held(id) {
			if err == nil {
				dir.Close()
			}
			s.log.Debug("a workspace's folder is not there", "path", sp.Path, "error", err)
			return nil, away()
		}
		f, err := s.folderFor(dir.Root())
		if err != nil {
			dir.Close()
			return nil, err
		}
		return &space{id: id, dir: dir, f: f}, nil
	}
	return nil, contract.NewError(contract.CodeNotFound, "this device does not have the workspace")
}

// takes refuses a path where this device's own rules let no data set have a file of size bytes: one that they leave out, that
// git ignores and no name says is data, or that git tracks as an ordinary file (data.md §3). It holds for what comes, for what is
// given away, and for a file that would get the name of a conflict copy, which no line of a rule file names.
func (s *Store) takes(ctx context.Context, sp *space, p string, size int64) error {
	if sp.rules == nil {
		o := lfsync.DataTreeOptions{Root: sp.dir.Root(), Strict: s.o.Role == contract.DeviceMachine}
		if s.o.OwnRule != nil {
			o.OwnRule = func(p string) ([]byte, bool) { return s.o.OwnRule(sp.id, p) }
		}
		rules, err := lfsync.OpenOwnRules(ctx, o)
		if err != nil {
			return err
		}
		sp.rules = rules
	}
	ok, err := sp.rules.Takes(p, size)
	if err == nil && !ok {
		err = contract.NewError(contract.CodeForbidden, "a path of the version stays on this device by its own rules").
			WithDetails(map[string]any{"path": p, "rule": "kept_local"})
	}
	return err
}

// held reports whether the records have big files in a space.
func (s *Store) held(spaceID string) bool {
	for set := range s.o.Records.Held() {
		if set.SpaceID == spaceID && set.DeletedAt == nil {
			return true
		}
	}
	return false
}

// here is the version this device holds at a path, nil for none. One whose manifest is lost is as good as none: every file on
// the disk may be a program's then.
func (s *Store) here(spaceID, path string) *contract.DataSet {
	if set, ok := s.o.Records.Here(spaceID, path); ok && set.DeletedAt == nil && exists(s.manifest(set.ManifestID)) {
		return &set
	}
	return nil
}

// noRoom is the one answer to a disk without room (data.md §5.5).
func noRoom() error {
	return contract.NewError(contract.CodeInsufficientStorage, "no room on the disk").
		WithDetails(map[string]any{"limitName": "diskReservePercent"})
}

// full gives a write that met a full disk its code.
func full(err *error) {
	if errors.Is(*err, unix.ENOSPC) || errors.Is(*err, unix.EDQUOT) {
		*err = noRoom()
	}
}

// keeping is how a data folder keeps a file a second time (data.md §5.2).
type keeping int

const (
	byClone keeping = 1 + iota
	byLink
	byMove // it cannot: a file that is replaced moves there
)

// folder is this device's data folder on one file system (data.md §5.1): keep/<2 hex>/<contentId>, partial/<data
// set>/<contentId>, and what is being made in partial/new-* and partial/place-<spaceId>/.
type folder struct {
	path  string
	id    unix.Stat_t // dev and inode of the folder: another disk at the same path is another folder
	by    keeping
	folds bool        // the disk takes two spellings of a name for one
	holes bool        // a part of a file that nobody wrote takes no room
	mode  os.FileMode // of a new program under this process's umask; without its x bits, of any other file
	block int64
	// sure has the partial files whose counted pieces this process wrote or read itself, since it found the folder. Of another
	// one it knows only that the drive said they were on disk (Store.mu).
	sure map[string]bool
}

func (f *folder) kept(contentID string) string {
	return filepath.Join(f.path, "keep", contentID[:2], contentID)
}

// shelf is kept for a file that is about to come there.
func (f *folder) shelf(contentID string) string {
	p := f.kept(contentID)
	_ = os.Mkdir(filepath.Dir(p), 0o700) // mostly it is there; the rename says what is wrong when it is not
	return p
}

// coming is the folder with the partial files of one version on its way. Two versions can bring the same bytes at once, and a
// partial file has one writer.
func (f *folder) coming(key string) string {
	return filepath.Join(f.path, "partial", contract.SHA256Hex([]byte(key))[:32])
}

// temp is a new name for a file that is being made.
func (f *folder) temp() string {
	return filepath.Join(f.path, "partial", "new-"+contract.NewULID(time.Now()))
}

// room rounds a size up to whole blocks.
func (f *folder) room(size int64) int64 { return (size + f.block - 1) / f.block * f.block }

func lstat(p string) (st unix.Stat_t, err error) {
	if err = unix.Lstat(p, &st); err != nil {
		err = &os.PathError{Op: "lstat", Path: p, Err: err}
	}
	return st, err
}

// exists reports whether p is there; a disk that cannot say counts as no.
func exists(p string) bool {
	_, err := lstat(p)
	return err == nil
}

// folderFor finds the data folder for the space at root, or makes it: the first of data.md §5.1 that is on the space's file
// system.
func (s *Store) folderFor(root string) (*folder, error) {
	st, err := lstat(root)
	if err != nil {
		return nil, err
	}
	if s.o.Folder != "" {
		_ = os.MkdirAll(filepath.Dir(s.o.Folder), 0o700)
		if f, err := s.openFolder(s.o.Folder, st.Dev, true); f != nil || err != nil {
			return f, err
		}
	}
	// The folders above the space on its disk, the nearest first.
	var try []string
	for p := filepath.Dir(root); p != "/"; p = filepath.Dir(p) {
		if up, err := lstat(p); err != nil || up.Dev != st.Dev {
			break
		}
		try = append(try, filepath.Join(p, ".lunafold-data"))
	}
	if s.o.Role == contract.DeviceMachine {
		// The runner is root here, so nobody else may change a folder on the way.
		try = slices.DeleteFunc(try, func(p string) bool { return !onlyOurs(filepath.Dir(p)) })
	} else {
		slices.Reverse(try)
		try = append(try, filepath.Join(root, ".lunafold-tmp-data"))
	}
	for _, create := range []bool{false, true} {
		for _, p := range try {
			if f, err := s.openFolder(p, st.Dev, create); f != nil || err != nil {
				return f, err
			}
		}
	}
	return nil, contract.NewError(contract.CodeNotSupported, "no folder for big files can be made on the workspace's disk")
}

// onlyOurs reports a folder that nobody but root and this process's user can change, or put another one in its place.
func onlyOurs(p string) bool {
	for ; ; p = filepath.Dir(p) {
		st, err := lstat(p)
		if err != nil || st.Uid != 0 && int(st.Uid) != os.Geteuid() || st.Mode&0o022 != 0 && st.Mode&unix.S_ISVTX == 0 {
			return false
		}
		if p == "/" {
			return true
		}
	}
}

// openFolder opens this device's own part of the data folder at top on the file system dev, nil when it cannot serve there. A
// drive that goes from one computer to another has a part for each: neither takes the bytes of the other for its own.
func (s *Store) openFolder(top string, dev devID, create bool) (*folder, error) {
	p := filepath.Join(top, s.o.Self())
	if ours(top, dev) && ours(p, dev) {
		return s.known(p)
	}
	if !create {
		return nil, nil
	}
	// Another goroutine can make them at the same time.
	if up, err := lstat(filepath.Dir(top)); err == nil && up.Dev == dev && int(up.Uid) == os.Geteuid() && os.Mkdir(top, 0o700) == nil {
		if err := leaveOutOfBackups(top); err != nil {
			s.warn("Time Machine also backs up the folder for big files", err)
		}
	}
	if ours(top, dev) {
		_ = os.Mkdir(p, 0o700)
	}
	if !ours(top, dev) || !ours(p, dev) {
		return nil, nil
	}
	return s.known(p)
}

// ours reports a folder on dev that is this user's own and closed to every other one: what is in it becomes files of a space.
func ours(p string, dev devID) bool {
	st, err := lstat(p)
	return err == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Dev == dev && int(st.Uid) == os.Geteuid() && st.Mode&0o077 == 0
}

// known is what this process found out about the data folder at p.
func (s *Store) known(p string) (*folder, error) {
	st, err := lstat(p)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// One that was removed and made again can have the same number.
	if f := s.folders[p]; f != nil && f.id.Ino == st.Ino && f.id.Dev == st.Dev && exists(filepath.Join(p, "keep")) && exists(filepath.Join(p, "partial")) {
		return f, nil
	}
	f, err := s.lookOver(p, st)
	if err != nil {
		return nil, err
	}
	s.folders[p] = f
	return f, nil
}

// lookOver prepares a data folder that this process sees for the first time, and finds out what its disk can do.
func (s *Store) lookOver(p string, st unix.Stat_t) (_ *folder, err error) {
	defer full(&err)
	f := &folder{path: p, id: st, by: byMove, sure: map[string]bool{}}
	for _, dir := range []string{"keep", "partial"} {
		if err := os.MkdirAll(filepath.Join(p, dir), 0o700); err != nil {
			return nil, err
		}
	}
	// What an earlier process was making. Nothing in it is the only copy of anything.
	old, _ := filepath.Glob(filepath.Join(p, "partial", "new-*"))
	for _, q := range old {
		_ = os.RemoveAll(q)
	}
	var fs unix.Statfs_t
	if err := unix.Statfs(p, &fs); err != nil {
		return nil, &os.PathError{Op: "statfs", Path: p, Err: err}
	}
	f.block = max(int64(fs.Bsize), 1)
	name := f.temp()
	probe, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o777)
	if err != nil {
		return nil, err
	}
	defer os.Remove(name)
	defer probe.Close()
	if _, err := probe.WriteString("x"); err != nil {
		return nil, err
	}
	info, err := probe.Stat()
	if err != nil {
		return nil, err
	}
	f.mode = info.Mode().Perm()
	second := f.temp()
	defer os.Remove(second)
	if cloneFile(probe, second) == nil {
		f.by = byClone
	} else if os.Link(name, second) == nil {
		f.by = byLink
	}
	f.by = cmp.Or(s.only, f.by)
	if err := probe.Truncate(contract.WorkerChunkBytes); err != nil {
		return nil, err
	}
	grown, err := lstat(name)
	if err != nil {
		return nil, err
	}
	f.holes = !s.solid && grown.Blocks*512 < contract.WorkerChunkBytes/2
	f.folds = exists(filepath.Join(p, "PARTIAL"))
	known, _, err := load[[]string](s, general, "folders")
	if err != nil {
		return nil, err
	}
	for _, q := range known {
		if q == p {
			return f, nil
		}
	}
	return f, s.save(general, map[string]any{"folders": append(known, p)})
}

// knownFolders are the data folders of this device whose disk is there. One that cannot be used does not hide the others.
func (s *Store) knownFolders() (out []*folder, err error) {
	paths, _, err := load[[]string](s, general, "folders")
	for _, p := range paths {
		st, serr := lstat(p)
		if serr != nil || !ours(p, st.Dev) {
			continue
		}
		f, ferr := s.known(p)
		if contract.IsCode(ferr, contract.CodeInsufficientStorage) {
			f, ferr = &folder{path: p, id: st, by: byMove}, nil // nothing can be tried on a full disk, but what is in there can go
		}
		if ferr != nil {
			err = errors.Join(err, ferr)
			continue
		}
		out = append(out, f)
	}
	return out, err
}
