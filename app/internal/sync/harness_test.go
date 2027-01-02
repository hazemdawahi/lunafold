package sync

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

const testNS = "spc_test"

// cluster is one deployment: a shared fakes.Storage and the devices syncing testNS through it.
type cluster struct {
	t    testing.TB
	base *fakes.Storage

	// landing is held while a test looks at the whole hub: no commit lands then.
	landing gosync.RWMutex

	mu      gosync.Mutex
	kinds   map[string]contract.DeviceKind
	gitAuth string // device id of the git authority ("" = none checked)
	oldHub  bool   // a router from before D-400: a conflict does not name the git authority
	// hostile maps stored paths to the spelling every device reads in index pages and change
	// records: a broken or hostile router sending paths the fake refuses to store.
	hostile map[string]string
	hub     *fullHub  // a router whose room and day end (firstcopy_room_sync_test.go); nil: one without an end
	shut    []string  // the folders that the hub closed (keep_server_sync_test.go)
	signs   *machines // the keys and the list of the devices (signed_world_test.go); nil: a test without a Book
}

func newCluster(t testing.TB) *cluster {
	c := &cluster{t: t, base: fakes.NewStorage("dev_seed", "Seed", nil), kinds: map[string]contract.DeviceKind{}}
	if hasBook(t) {
		c.signs = newMachines(t, sharedWorld(), false)
		c.base.SetSigned(c.signs.hub(c.isServer))
	}
	return c
}

// served is the path a device reads for stored path p.
func (c *cluster) served(p string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if h, ok := c.hostile[p]; ok {
		return h
	}
	return p
}

func (c *cluster) entry(p string) (contract.Entry, bool) { return c.base.Entry(testNS, p) }

func (c *cluster) mustEntry(p string) contract.Entry {
	c.t.Helper()
	e, ok := c.entry(p)
	if !ok {
		c.t.Fatalf("no remote entry %q, but %q", p, c.remotePaths(parentOf(p)))
	}
	return e
}

func (c *cluster) noEntry(p string) {
	c.t.Helper()
	if e, ok := c.entry(p); ok {
		c.t.Fatalf("remote entry %q exists (version %d)", p, e.Version)
	}
}

// remoteContent reads a remote file's bytes from the shared blobs.
func (c *cluster) remoteContent(p string) string {
	c.t.Helper()
	e := c.mustEntry(p)
	var b strings.Builder
	for _, ch := range e.Chunks {
		data, ok := c.base.Blob(ch.SHA256)
		if !ok {
			c.t.Fatalf("%s: blob %s missing", p, ch.SHA256)
		}
		b.Write(data)
	}
	return b.String()
}

// remotePaths lists remote paths under prefix (files and dirs).
func (c *cluster) remotePaths(prefix string) []string {
	var out []string
	opts := contract.IndexOptions{Prefix: prefix}
	for {
		page, err := c.base.Index(context.Background(), testNS, opts)
		if err != nil {
			c.t.Fatal(err)
		}
		for _, e := range page.Entries {
			out = append(out, e.Path)
		}
		if page.NextCursor == nil || *page.NextCursor == "" || len(page.Entries) == 0 {
			return out
		}
		opts.Cursor = *page.NextCursor
	}
}

// fileChange stores content's chunks in the shared blobs and returns its put.
func (c *cluster) fileChange(p, content string, base *contract.Base) contract.Change {
	data := []byte(content)
	d := digestBytes(data)
	var off int64
	for _, ch := range d.Chunks {
		c.base.AddBlob(data[off : off+ch.Size])
		off += ch.Size
	}
	return contract.PutFile(p, base, d.Chunks, d.CRC32, time.Now().UnixMilli(), false)
}

// commitAs commits changes as another principal (a device without a Syncer, the web page, …).
func (c *cluster) commitAs(id, name string, changes ...contract.Change) contract.CommitResult {
	c.t.Helper()
	auto := true
	changes, front := c.signedAs(id, name, changes)
	res, err := c.base.As(id, name).Commit(context.Background(), testNS, contract.CommitRequest{
		IdempotencyKey: contract.NewULID(time.Now()), Changes: changes, Options: &contract.CommitOptions{AutoParents: &auto}})
	if err != nil {
		c.t.Fatalf("commit as %s: %v", name, err)
	}
	res.Results = res.Results[front:]
	return res
}

// testStorage is one device's view of the cluster store. It adds the device list (for the
// laptop/machine writer classification) and the git authority rule the fake does not model.
type testStorage struct {
	*fakes.Storage
	c  *cluster
	id string

	mu        gosync.Mutex
	commits   []contract.CommitRequest
	putBytes  int64
	onGetBlob func(sha string) error
	onCommit  func(req contract.CommitRequest) error
	onChanges func() // runs after each change feed page is read
	// onCommitCtx runs before onCommit with the request's context (a request that waits on it).
	onCommitCtx func(ctx context.Context, req contract.CommitRequest) error
	// onCommitted runs after the store took a commit.
	onCommitted func(req contract.CommitRequest, res contract.CommitResult)
	// onPutBlobs runs after the blobs of a PutBlobs call are stored, with the call's context: the
	// time the upload still takes, or its failure.
	onPutBlobs func(ctx context.Context, blobs []contract.BlobSource) error
	onMissing  func() // runs after each missing check, before its answer arrives
	// onAsk runs before every request, which fails with its error: a cut line.
	onAsk func() error
	// whole: a router that does not know within, and sends everything.
	whole bool
	// indexes, missingCalls and olderReads count the index page requests, the missing checks and the reads of an older entry.
	indexes, missingCalls, olderReads int
	// pages is how many entries a page of the index has, 0 for as many as the device asks for.
	pages int
	// prefixes are the folders of which the index or the deleted paths were asked. forgets: the history has no delete any more.
	prefixes []string
	forgets  bool
	lies     *lies // a hub that somebody took over (signed_hostile_test.go); nil: an honest one
}

func (s *testStorage) EntryAt(ctx context.Context, ns, p string, atSeq int64) (contract.Entry, error) {
	s.mu.Lock()
	s.olderReads++
	s.mu.Unlock()
	if s.c.hidden(s.id, p) {
		return contract.Entry{}, contract.NewError(contract.CodeNotFound, "no such path")
	}
	e, err := s.Storage.EntryAt(ctx, ns, p, atSeq)
	s.liar().entry(&e)
	return e, err
}

func (s *testStorage) liar() *lies {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lies
}

func (s *testStorage) ask() error {
	s.mu.Lock()
	hook := s.onAsk
	s.mu.Unlock()
	if hook == nil {
		return nil
	}
	return hook()
}

func (s *testStorage) Locks(ctx context.Context, ns, prefix string) ([]contract.Lock, error) {
	if err := s.ask(); err != nil {
		return nil, err
	}
	return s.Storage.Locks(ctx, ns, prefix)
}

func (s *testStorage) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	if err := s.ask(); err != nil {
		return err
	}
	s.mu.Lock()
	for _, b := range blobs {
		s.putBytes += b.Size
	}
	hook := s.onPutBlobs
	s.mu.Unlock()
	if err := s.c.hub.store(ctx, s.Storage, blobs); err != nil {
		return err
	}
	if hook != nil {
		return hook(ctx, blobs)
	}
	return nil
}

func (s *testStorage) MissingBlobs(ctx context.Context, hashes []string) ([]string, error) {
	if err := s.ask(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.missingCalls++
	hook := s.onMissing
	s.mu.Unlock()
	s.c.hub.asked(ctx, "missing", len(hashes))
	missing, err := s.Storage.MissingBlobs(ctx, hashes)
	if hook != nil {
		hook()
	}
	return missing, err
}

// missingChecks is the number of missing checks made so far.
func (s *testStorage) missingChecks() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.missingCalls
}

// entriesAt is the number of reads of an older entry made so far.
func (s *testStorage) entriesAt() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.olderReads
}

func (s *testStorage) uploaded() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putBytes
}

// indexCalls is the number of index page requests made so far.
func (s *testStorage) indexCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.indexes
}

func (s *testStorage) Devices(ctx context.Context) ([]contract.Device, error) {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	var out []contract.Device
	for id, k := range s.c.kinds {
		out = append(out, contract.Device{DeviceID: id, Kind: k, Name: id})
	}
	return out, nil
}

func (s *testStorage) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	s.mu.Lock()
	hook, hookCtx, taken := s.onCommit, s.onCommitCtx, s.onCommitted
	s.commits = append(s.commits, req)
	s.mu.Unlock()
	if err := s.ask(); err != nil {
		return contract.CommitResult{}, err
	}
	if hookCtx != nil {
		if err := hookCtx(ctx, req); err != nil {
			return contract.CommitResult{}, err
		}
	}
	if hook != nil {
		if err := hook(req); err != nil {
			return contract.CommitResult{}, err
		}
	}
	if err := s.c.closedTo(req); err != nil {
		return contract.CommitResult{}, err
	}
	s.c.mu.Lock()
	auth, oldHub := s.c.gitAuth, s.c.oldHub
	s.c.mu.Unlock()
	if auth != "" && auth != s.id {
		for _, ch := range req.Changes {
			if ch.Base != nil && ch.Base.Any && strings.Contains("/"+ch.Path, "/.git/") {
				return contract.CommitResult{}, contract.NewError(contract.CodeNotGitAuthority, ch.Path).
					WithDetails(map[string]any{"path": ch.Path, "authorityDeviceId": auth})
			}
		}
	}
	if res, err, lied := s.liar().commit(req); lied {
		return res, err
	}
	s.c.hub.asked(ctx, "commit", 0)
	s.c.landing.RLock()
	res, err := s.Storage.Commit(ctx, ns, req)
	s.c.landing.RUnlock()
	if err == nil && taken != nil {
		taken(req, res)
	}
	if contract.IsCode(err, contract.CodeConflict) {
		// The router's own answer: entries without chunks, and inside .git, objects apart, the authority.
		items, _ := errDetails(err)["conflicts"].([]any)
		for _, it := range items {
			m := it.(map[string]any)
			if en, _ := m["current"].(*contract.Entry); en != nil {
				cp := *en
				cp.Chunks = nil
				m["current"] = &cp
			}
			if p := m["path"].(string); auth != "" && !oldHub && gitMeta(p) {
				m["authorityDeviceId"] = auth
			}
		}
	}
	return res, err
}

func (s *testStorage) Changes(ctx context.Context, ns string, since int64, opts contract.ChangesOptions) (contract.ChangesPage, error) {
	if err := s.ask(); err != nil {
		return contract.ChangesPage{}, err
	}
	if s.whole {
		opts.Within = nil
	}
	page, err := s.Storage.Changes(ctx, ns, since, opts)
	s.c.hideIn(s.id, &page)
	s.mu.Lock()
	hook := s.onChanges
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	for i, rec := range page.Changes {
		items := slices.Clone(rec.Items)
		for j, it := range items {
			items[j].Path = s.c.served(it.Path)
			if it.Entry != nil {
				en := *it.Entry
				en.Path = s.c.served(en.Path)
				items[j].Entry = &en
			}
		}
		page.Changes[i].Items = items
	}
	if err == nil {
		err = s.liar().changes(&page, since)
	}
	return page, err
}

func (s *testStorage) Index(ctx context.Context, ns string, opts contract.IndexOptions) (contract.IndexPage, error) {
	s.mu.Lock()
	s.indexes++
	s.prefixes = append(s.prefixes, opts.Prefix)
	if s.pages > 0 {
		opts.Limit = s.pages
	}
	s.mu.Unlock()
	if err := s.ask(); err != nil {
		return contract.IndexPage{}, err
	}
	if s.whole {
		opts.Within = nil
	}
	page, err := s.c.indexFor(s.id, func(o contract.IndexOptions) (contract.IndexPage, error) { return s.Storage.Index(ctx, ns, o) }, opts)
	for i := range page.Entries {
		page.Entries[i].Path = s.c.served(page.Entries[i].Path)
	}
	if err == nil {
		s.liar().index(&page, opts)
	}
	return page, err
}

func (s *testStorage) Deleted(ctx context.Context, ns string, opts contract.DeletedOptions) (contract.DeletedPage, error) {
	s.mu.Lock()
	s.prefixes = append(s.prefixes, opts.Prefix)
	forgets := s.forgets
	s.mu.Unlock()
	if err := s.ask(); err != nil {
		return contract.DeletedPage{}, err
	}
	page, err := s.Storage.Deleted(ctx, ns, opts)
	if forgets {
		page.Items = nil
	}
	page.Items = slices.DeleteFunc(page.Items, func(d contract.DeletedItem) bool { return s.c.hidden(s.id, d.Path) })
	return page, err
}

func (s *testStorage) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	if err := s.ask(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	hook := s.onGetBlob
	s.mu.Unlock()
	if hook != nil {
		if err := hook(sha); err != nil {
			return nil, err
		}
	}
	body, err := s.Storage.GetBlob(ctx, sha, r)
	if err == nil {
		body = s.liar().blob(sha, body)
	}
	return body, err
}

// committedPaths lists the paths of every commit request this device sent (attempts included).
func (s *testStorage) committedPaths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.commits {
		for _, ch := range r.Changes {
			out = append(out, ch.Path)
		}
	}
	return out
}

func (s *testStorage) requests() []contract.CommitRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.commits)
}

type deviceConfig struct {
	watcher   bool
	debounce  time.Duration
	rescan    time.Duration
	goneLook  time.Duration
	overrides []string
	settings  contract.Settings
	files     map[string]string // written into the root before the Syncer starts
	before    func(d *device)   // runs then, too
	// caseSensitive: the welcome lists the space with caseInsensitive false (the cluster's store
	// is set to match with c.base.SetCaseInsensitive).
	caseSensitive bool
	owner         *contract.FileOwner             // SyncDeps.Owner
	leases        contract.LeaseOracle            // SyncDeps.Leases
	clock         contract.Clock                  // SyncDeps.Clock (nil: the system clock)
	batch         bool                            // the storage offers batch-get (fakes.BatchStorage)
	rules         contract.RuleFiles              // SyncDeps.Rules (allowLists; nil: a version that knows none)
	windows       bool                            // Options.windows
	root          string                          // the space's folder ("": one of the test's)
	onStatus      func(ns string)                 // SyncDeps.OnStatus
	data          contract.SyncData               // SyncDeps.Data
	keeping       bool                            // the device has a list of kept folders
	asked         func()                          // called before each look at that list
	onlyUsed      bool                            // SyncDeps.OnlyUsed
	held          func(ns string) []string        // SyncDeps.Held
	runs          func(ns, path string) bool      // SyncDeps.Runs
	envFiles      func(ns string, files []string) // SyncDeps.EnvFiles
	// storage gives the device another hub around the one of the test.
	storage func(d *device, s contract.Storage) contract.Storage
	line    *slowLine // what the device's blobs come over (overLine)
}

// onWindowsDisk gives the device the rules of a Windows PC's disk (D-423, D-425).
func onWindowsDisk() deviceOption { return func(c *deviceConfig) { c.windows = true } }

// WindowsDisk is onWindowsDisk for the tests from outside of this package.
func WindowsDisk(o *Options) { o.windows = true }

// withBatch gives the device a storage with the batch read; without it a device keeps one GetBlob
// per file, as the plain fake does.
func withBatch() deviceOption { return func(c *deviceConfig) { c.batch = true } }

// batchStorage is a device's storage with the router's batch-get; it records single blob reads.
type batchStorage struct {
	*testStorage
	batch *fakes.BatchStorage

	bmu    gosync.Mutex
	single []string
	calls  int          // batch-get calls, the refused ones too
	refuse func() error // runs before every batch-get; an error is the router's answer to it
}

func (b *batchStorage) BatchGet(ctx context.Context, hashes []string, fn func(sha string, data []byte) error) ([]string, error) {
	b.bmu.Lock()
	b.calls++
	refuse := b.refuse
	b.bmu.Unlock()
	if refuse != nil {
		if err := refuse(); err != nil {
			return nil, err
		}
	}
	return b.batch.BatchGet(ctx, hashes, fn)
}

// batchCalls is the number of batch-get calls made so far, the refused ones too.
func (b *batchStorage) batchCalls() int {
	b.bmu.Lock()
	defer b.bmu.Unlock()
	return b.calls
}

func (b *batchStorage) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	b.bmu.Lock()
	b.single = append(b.single, sha)
	b.bmu.Unlock()
	return b.testStorage.GetBlob(ctx, sha, r)
}

// reads returns the batch-get requests and the single blob reads made so far.
func (b *batchStorage) reads() (batches [][]string, single []string) {
	b.bmu.Lock()
	defer b.bmu.Unlock()
	return b.batch.BatchRequests(), slices.Clone(b.single)
}

func withOwner(o *contract.FileOwner) deviceOption { return func(c *deviceConfig) { c.owner = o } }

func withClock(clk contract.Clock) deviceOption { return func(c *deviceConfig) { c.clock = clk } }

func withLeases(o contract.LeaseOracle) deviceOption { return func(c *deviceConfig) { c.leases = o } }

func withCaseSensitiveSpace() deviceOption { return func(c *deviceConfig) { c.caseSensitive = true } }

type deviceOption func(*deviceConfig)

// onlyOnAServer skips a test of what protects a server's root user: a server is never a Windows PC.
func onlyOnAServer(t testing.TB) {
	if runtime.GOOS == "windows" {
		t.Skip("a server is never a Windows PC")
	}
}

// badName is a name that this system's disk takes and that no space can hold, and the rule it breaks:
// Windows takes a backslash for a folder and what is in it.
func badName() (name, rule string) {
	if runtime.GOOS == "windows" {
		return strings.Repeat("字", 100) + ".txt", "segmentMaxBytes"
	}
	return `back\slash.txt`, "backslash"
}

func withWatcher(debounce time.Duration) deviceOption {
	return func(c *deviceConfig) { c.watcher, c.debounce = true, debounce }
}

func withRescan(d time.Duration) deviceOption { return func(c *deviceConfig) { c.rescan = d } }

// withGoneLook is how long a file that went a moment ago gets to come back: with a millisecond, as the others have it, a flush after a delete waits for
// nothing.
func withGoneLook(d time.Duration) deviceOption { return func(c *deviceConfig) { c.goneLook = d } }

func withOverrides(globs ...string) deviceOption {
	return func(c *deviceConfig) { c.overrides = globs }
}

func withRoot(dir string) deviceOption { return func(c *deviceConfig) { c.root = dir } }

func withBefore(fn func(d *device)) deviceOption { return func(c *deviceConfig) { c.before = fn } }

func withFiles(files map[string]string) deviceOption {
	return func(c *deviceConfig) { c.files = files }
}

// device is one Lunafold device syncing testNS into its own temp folder.
type device struct {
	t        testing.TB
	c        *cluster
	id, name string
	kind     contract.DeviceKind
	root     string
	stateDir string
	cfg      deviceConfig
	st       *testStorage
	bst      *batchStorage // set with withBatch
	router   *fakes.Router
	s        *Syncer
	stopped  bool
	// onLook, when set, runs ahead of every walk of the whole tree.
	onLook func()
	kept   *keephere.Store // the folders that this device keeps (withKeeping); nil: a device that knows of none
}

// lost reports a lost lease of a session in cwd as the runtime does when another device had the session
// since. A second call with the same lastAck is the second report of that lease.
func (d *device) lost(cwd string, lastAck, until time.Time) {
	d.lostOf("a session", cwd, lastAck, until)
}

func (d *device) lostOf(session, cwd string, lastAck, until time.Time) {
	l := contract.LostLease{SessionID: session, Epoch: lastAck.UnixNano(), SpaceID: testNS, Cwd: cwd, LastAck: lastAck, Until: until}
	d.s.OnLeaseLost(l)
	d.s.SettleLoss(l.SessionID, l.Epoch, false)
}

func (c *cluster) device(name string, kind contract.DeviceKind, opts ...deviceOption) *device {
	c.t.Helper()
	cfg := deviceConfig{debounce: 20 * time.Millisecond, rescan: time.Hour, goneLook: time.Millisecond, rules: allowLists{}}
	for _, o := range opts {
		o(&cfg)
	}
	id := "dev_" + strings.ToLower(name)
	c.mu.Lock()
	c.kinds[id] = kind
	c.mu.Unlock()
	d := &device{t: c.t, c: c, id: id, name: name, kind: kind, cfg: cfg, stateDir: filepath.Join(c.t.TempDir(), "state")} // kept/files is beside it
	if d.root = cfg.root; d.root == "" {
		d.root = filepath.Join(c.t.TempDir(), name)
	}
	if err := errors.Join(os.MkdirAll(d.root, 0o755), os.MkdirAll(d.stateDir, 0o700)); err != nil {
		c.t.Fatal(err)
	}
	for p, content := range cfg.files {
		d.write(p, content)
	}
	if cfg.keeping {
		d.openKept()
	}
	if cfg.before != nil {
		cfg.before(d)
	}
	d.st = &testStorage{Storage: c.base.As(id, name), c: c, id: id}
	if cfg.batch {
		d.bst = &batchStorage{testStorage: d.st, batch: fakes.NewBatchStorage(d.st.Storage)}
	}
	d.router = fakes.NewRouter()
	d.router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: id, DeviceName: name, Kind: kind, ServerTime: time.Now().UnixMilli(),
		Spaces: []contract.Space{{SpaceID: testNS, Name: "test", CaseInsensitive: !cfg.caseSensitive}}})
	d.start()
	c.t.Cleanup(d.stop)
	return d
}

func (d *device) localSpace() contract.LocalSpace {
	sp := contract.LocalSpace{SpaceID: testNS, Path: d.root, Name: "test", NeverSyncOverrides: d.cfg.overrides}
	if d.kept != nil {
		sp.Kept = asking{d.kept, d.cfg.asked}
	}
	return sp
}

func (d *device) start() {
	d.t.Helper()
	d.begin()
	// Run the first round now, so it cannot race with the files a test writes next. Its error (a
	// missing root, space_too_large, …) is the test's to check.
	_ = d.s.Rescan(testCtx(d.t), testNS)
}

// begin starts the Syncer the way the runtime does: no Rescan, Flush or Apply follows.
func (d *device) begin() {
	d.t.Helper()
	clock := d.cfg.clock
	if clock == nil {
		clock = contract.SystemClock
	}
	var storage contract.Storage = d.st
	if d.bst != nil {
		storage = d.bst
	}
	if d.cfg.storage != nil {
		storage = d.cfg.storage(d, storage)
	}
	if d.cfg.line != nil {
		storage = d.cfg.line.of(d.st)
	}
	deps := contract.SyncDeps{Storage: storage, Router: d.router, Clock: clock, Role: d.kind, StateDir: d.stateDir,
		Owner:    d.cfg.owner,
		Leases:   d.cfg.leases,
		Rules:    d.cfg.rules,
		Data:     d.cfg.data,
		Book:     d.c.book(d.id, d.name, d.kind),
		OnStatus: d.cfg.onStatus,
		OnlyUsed: d.cfg.onlyUsed,
		Held:     d.cfg.held,
		Runs:     d.cfg.runs,
		EnvFiles: d.cfg.envFiles,
		Settings: func() contract.Settings { return d.cfg.settings },
		Spaces: func() []contract.LocalSpace { // read by refreshRules
			if d.onLook != nil {
				d.onLook()
			}
			return []contract.LocalSpace{d.localSpace()}
		}}
	opts := Options{FileSyncDebounce: d.cfg.debounce, FullRescanInterval: d.cfg.rescan, GoneLook: d.cfg.goneLook, NoWatcher: !d.cfg.watcher,
		windows: d.cfg.windows, gitAsStored: !d.cfg.windows}
	if os.Getenv("LUNAFOLD_SYNC_TEST_LOG") != "" {
		opts.Logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})).With("device", d.name)
	}
	s, err := NewWithOptions(deps, opts)
	if err != nil {
		d.t.Fatal(err)
	}
	if err := s.Start(context.Background(), []contract.LocalSpace{d.localSpace()}, contract.PathProfile{}); err != nil {
		d.t.Fatal(err)
	}
	d.s, d.stopped = s, false
}

func (d *device) stop() {
	if d.stopped {
		return
	}
	d.stopped = true
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := d.s.Stop(ctx); err != nil {
		all := make([]byte, 1<<20)
		d.t.Errorf("%s: Stop: %v\n%s", d.name, err, all[:runtime.Stack(all, true)])
	}
}

func (d *device) restart() {
	d.stop()
	d.start()
}

// renameDir renames a folder as a person does. Windows refuses it while any program has a file in there open, a virus
// protection too, for a moment after each write: a person tries again.
func renameDir(from, to string) error {
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		err := os.Rename(from, to)
		if runtime.GOOS != "windows" || !errors.Is(err, os.ErrPermission) || time.Now().After(end) {
			return err
		}
	}
}

func testCtx(t testing.TB) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func (d *device) flush() int64 {
	d.t.Helper()
	seq, err := d.s.Flush(testCtx(d.t), testNS)
	if err != nil {
		d.t.Fatalf("%s: Flush: %v", d.name, err)
	}
	return seq
}

func (d *device) apply() int64 {
	d.t.Helper()
	seq, err := d.s.Apply(testCtx(d.t), testNS)
	if err != nil {
		d.t.Fatalf("%s: Apply: %v", d.name, err)
	}
	return seq
}

func (d *device) rescan() {
	d.t.Helper()
	if err := d.s.Rescan(testCtx(d.t), testNS); err != nil {
		d.t.Fatalf("%s: Rescan: %v", d.name, err)
	}
}

func (d *device) abs(rel string) string { return filepath.Join(d.root, filepath.FromSlash(rel)) }

func (d *device) write(rel, content string) {
	d.t.Helper()
	if err := os.MkdirAll(filepath.Dir(d.abs(rel)), 0o755); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(d.abs(rel), []byte(content), 0o644); err != nil {
		d.t.Fatal(err)
	}
}

func (d *device) mkdir(rel string) {
	d.t.Helper()
	if err := os.MkdirAll(d.abs(rel), 0o755); err != nil {
		d.t.Fatal(err)
	}
}

func (d *device) symlink(rel, target string) {
	d.t.Helper()
	makeSymlink(d.t, target, d.abs(rel))
}

// mustLink checks that the link rel leads to target, and reports whether it is one here: a Windows user who may make none
// has git's small file in its place (D-425).
func (d *device) mustLink(rel, target string) bool {
	d.t.Helper()
	if got, err := os.Readlink(d.abs(rel)); err != nil && runtime.GOOS == "windows" {
		d.mustRead(rel, target)
		return false
	} else if err != nil || got != target {
		d.t.Fatalf("%s: the link %s leads to %q: %v", d.name, rel, got, err)
	}
	return true
}

func (d *device) remove(rel string) {
	d.t.Helper()
	if err := os.RemoveAll(d.abs(rel)); err != nil {
		d.t.Fatal(err)
	}
}

func (d *device) setMtime(rel string, at time.Time) {
	d.t.Helper()
	if err := os.Chtimes(d.abs(rel), at, at); err != nil {
		d.t.Fatal(err)
	}
}

func (d *device) read(rel string) (string, bool) {
	b, err := os.ReadFile(d.abs(rel))
	if err != nil {
		return "", false
	}
	return string(b), true
}

func (d *device) mustRead(rel, want string) {
	d.t.Helper()
	got, ok := d.read(rel)
	if !ok || got != want {
		d.t.Fatalf("%s: %s = %q (exists %v), want %q", d.name, rel, got, ok, want)
	}
}

func (d *device) exists(rel string) bool {
	_, err := os.Lstat(d.abs(rel))
	return err == nil
}

// names lists a local directory.
func (d *device) names(rel string) []string {
	d.t.Helper()
	ents, err := os.ReadDir(d.abs(rel))
	if err != nil {
		d.t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// conflictCopies lists local names in dir that are conflict copies of base.
func (d *device) conflictCopies(dir, base string) []string {
	stem, _ := splitExt(base)
	var out []string
	for _, n := range d.names(dir) {
		if strings.HasPrefix(n, stem+" (conflict from ") {
			out = append(out, n)
		}
	}
	return out
}

func (d *device) report() SpaceReport {
	d.t.Helper()
	for _, r := range d.s.Report() {
		if r.SpaceID == testNS {
			return r
		}
	}
	d.t.Fatalf("%s: no report for %s", d.name, testNS)
	return SpaceReport{}
}

func (d *device) warnings(code contract.WarningCode) []contract.Warning {
	var out []contract.Warning
	for _, w := range d.report().Warnings {
		if w.Code == code {
			out = append(out, w)
		}
	}
	return out
}

// eventually polls cond until it holds or the timeout passes.
func eventually(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// editRecords changes what a device that is stopped recorded: its tree and its paths.
func (d *device) editRecords(edit func(id *treeID, recs map[string]*record)) {
	d.t.Helper()
	st, err := openStore(d.stateDir)
	if err != nil {
		d.t.Fatal(err)
	}
	defer st.close()
	recs, former, meta, err := st.load(testNS)
	if err != nil || meta.Tree == nil {
		d.t.Fatalf("no tree is recorded: %v", err)
	}
	edit(meta.Tree, recs)
	if err := st.save(testNS, recs, former, &meta); err != nil {
		d.t.Fatal(err)
	}
}

// changed is when the disk last changed what is at p.
func changed(t testing.TB, p string) int64 {
	t.Helper()
	d, err := openDirPath(filepath.Dir(p))
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir(d)
	st, err := statAt(d, filepath.Base(p))
	if err != nil || st.Kind == kindNone {
		t.Fatalf("%s: %+v, %v", p, st, err)
	}
	return st.CtimeNs
}

// tick returns when the clock of the disk has moved on, so that what is done next in the folder of d has a later time than all that is
// recorded. That clock goes in steps, of up to 10 ms on Linux and 16 ms on Windows: nobody changes a file so soon after Lunafold saw it.
func (d *device) tick() {
	d.t.Helper()
	at := func() int64 {
		d.mkdir("tick")
		d.remove("tick")
		return changed(d.t, d.root)
	}
	for was := at(); at() == was; {
	}
}

// insideDrive stands for a drive that can be mounted at the folder p of the workspace of d: swap puts the other of the two folders in that
// place, the drive or the one that it covers, and the engine hears from list which one is there.
type insideDrive struct {
	d     *device
	p     string
	there bool
	next  func() // runs once, right after the engine heard it
}

func newInsideDrive(d *device, p string, there bool) *insideDrive {
	d.t.Helper()
	d.mkdir(p)
	if err := os.Mkdir(d.root+"."+p, 0o755); err != nil {
		d.t.Fatal(err)
	}
	v := &insideDrive{d: d, p: p, there: there}
	v.now(func(e *engine) { e.volumes = v.list })
	return v
}

// now runs fn between two rounds of the engine.
func (v *insideDrive) now(fn func(e *engine)) {
	v.d.t.Helper()
	e := v.d.s.engine(testNS)
	if err := e.call(testCtx(v.d.t), func(context.Context) error { fn(e); return nil }); err != nil {
		v.d.t.Fatal(err)
	}
}

func (v *insideDrive) list(string) (out []volume) {
	if v.there {
		out = []volume{{dir: v.p}}
	}
	if next := v.next; next != nil {
		v.next = nil
		next()
	}
	return out
}

func (v *insideDrive) swap() {
	here, other := v.d.abs(v.p), v.d.root+"."+v.p
	v.there = !v.there
	if err := errors.Join(renameDir(here, other+".moving"), renameDir(other, here), renameDir(other+".moving", other)); err != nil {
		v.d.t.Error(err)
	}
}
