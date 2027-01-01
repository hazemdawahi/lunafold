package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// syncerIn is a Syncer that knows what has arrived of a folder.
type syncerIn struct{ *fakes.Syncer }

func (s syncerIn) AppliedIn(_, folder string) (int64, string) {
	if folder == "shop" {
		return 60, "shop/open.txt"
	}
	return 90, ""
}

func (s syncerIn) RefusedIn(_, folder string) (string, string) {
	if folder == "model" {
		return "model/b.py", "no_permission"
	}
	return "", ""
}

func (s syncerIn) NotHereIn(_, folder string) (out []contract.NotHere) {
	if folder == "model" {
		for _, p := range []string{"a", "b", "c", "d"} {
			out = append(out, contract.NotHere{Path: "model/" + p + ":1", Rule: "windows_char"})
		}
	}
	return out
}

// listSyncer is a Syncer whose list a flush begins anew, as the real one does: until the flush has ended nobody knows it whole.
type listSyncer struct {
	*fakes.Syncer
	reading func(n int) // before the list is read for the nth time

	mu        sync.Mutex
	files     []contract.UnsentFile
	inUse     []string // open databases for which another device's version waits: PendingPaths names them too
	conflicts []contract.FlushConflict
	folders   []string // of each flush, "*" for one that sends every project
	started   []string // the devices that the flushes name
	flushing  int
	reads     int
	fails     error // what a flush says at its end
}

func (s *listSyncer) Flush(ctx context.Context, _ string, _ ...string) (int64, error) {
	folder, ok := contract.FlushFolder(ctx)
	if !ok {
		folder = "*"
	}
	s.mu.Lock()
	s.folders, s.flushing = append(s.folders, folder), s.flushing+1
	if device := contract.FlushFor(ctx); device != "" {
		s.started = append(s.started, device+" "+folder)
	}
	n := len(s.folders)
	s.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushing--
	return int64(n), s.fails
}

func (s *listSyncer) Unsent(string) ([]contract.UnsentFile, bool) {
	s.mu.Lock()
	s.reads++
	n := s.reads
	s.mu.Unlock()
	if s.reading != nil {
		s.reading(n)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.files), s.flushing == 0
}

func (s *listSyncer) PendingPaths(string) []string { return s.inUse }

func (s *listSyncer) InUseIn(_, folder string) (out []string) {
	for _, db := range s.inUse {
		if folder == "" || strings.HasPrefix(db, folder+"/") {
			out = append(out, db)
		}
	}
	return out
}

func (s *listSyncer) Conflicts(string) []contract.FlushConflict {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.conflicts)
}

func (s *listSyncer) flushed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.folders)
}

// flushing is a backend with that Syncer and the projects model and model2 in its workspace. flush asks for what stays behind of
// a folder, big files too.
func flushing(t *testing.T) (s *listSyncer, d *Daemon, file func(rel string, size int64), flush func(folder string) (contract.FlushResponse, error)) {
	e := newEnv(t)
	cfg, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	s = &listSyncer{Syncer: e.syncer}
	d = &Daemon{opts: e.opts, log: e.opts.Logger, cfg: cfg, Node: &node.Node{Syncer: s}}
	d.makeValues(contract.SystemClock)
	b, began := &backend{d: d}, time.Now()
	file = func(rel string, size int64) { // each one is newer than the one before
		t.Helper()
		at := filepath.Join(cfg.Spaces[0].Path, filepath.FromSlash(rel))
		began = began.Add(time.Second)
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, nil, 0o644), os.Truncate(at, size), os.Chtimes(at, began, began)); err != nil {
			t.Fatal(err)
		}
	}
	file("model/.git/HEAD", 0)
	file("model/src/a.py", 0)
	file("model2/.git/HEAD", 0)
	return s, d, file, func(folder string) (contract.FlushResponse, error) {
		return b.Flush(context.Background(), contract.FlushRequest{Namespace: &e.spaceID, Folder: &folder, Data: true})
	}
}

// soon is a clock whose timers are over at once. waited is what they were asked for.
type soon struct {
	contract.Clock
	mu     sync.Mutex
	waited []time.Duration
}

func (c *soon) NewTimer(d time.Duration) contract.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waited = append(c.waited, d)
	return c.Clock.NewTimer(0)
}

func (c *soon) times() (waited []time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	waited, c.waited = c.waited, nil
	return waited
}

// freshFiles are the big files that the router does not know yet.
type freshFiles struct {
	node.BigFiles
	heard  []string // those that the router knows
	files  []contract.FreshFile
	err    error
	folder string
	asked  func()
}

func (f *freshFiles) Said(_ context.Context, _, folder string) ([]contract.FreshFile, error) {
	f.folder = folder
	if f.asked != nil {
		f.asked()
	}
	return f.files, f.err
}

// What a start asks before its command goes out (config.md §3): what of the project the router does not have, and what of other
// computers has arrived here.
func TestFlushOfAProject(t *testing.T) {
	e := newEnv(t)
	cfg, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	work := cfg.Spaces[0].Path
	now := time.Now()
	for i, p := range []string{"model/.git/HEAD", "model/src/a.py", "model/old.py", "model/b.py", "model/c.py", "model2/x.py"} {
		file := filepath.Join(work, filepath.FromSlash(p))
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, nil, 0o644), os.Chtimes(file, now, now.Add(-time.Duration(i)*time.Minute))); err != nil {
			t.Fatal(err)
		}
	}
	fresh := &freshFiles{}
	d := &Daemon{opts: e.opts, log: e.opts.Logger, cfg: cfg, Node: &node.Node{Syncer: syncerIn{e.syncer}}}
	b := &backend{d: d}
	flush := func(folder string, data bool) contract.FlushResponse {
		t.Helper()
		res, err := b.Flush(t.Context(), contract.FlushRequest{Namespace: &e.spaceID, Folder: &folder, Data: data})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	e.syncer.SetApplied(e.spaceID, 7)
	if res := flush("model/src", true); res.Heads[e.spaceID] != 42 || res.Applied[e.spaceID] != 42 || res.Data || res.Pending != nil {
		t.Errorf("without big files: %+v", res)
	}
	d.data = fresh
	e.syncer.SetApplied(e.spaceID, 50)
	// A PC says nothing of its big files.
	looked, behind := "model", int64(6)
	if onPC {
		looked, behind = "", 5
	}
	if res := flush("model/src", true); res.Applied[e.spaceID] != 50 || res.Data == onPC || res.Pending != nil || fresh.folder != looked {
		t.Errorf("all is there: %+v of %q", res, fresh.folder)
	}

	// The youngest first, only of this project, and big files behind them.
	e.syncer.SetPending(e.spaceID, "model/c.py", "model/old.py", "model/src/a.py", "model/b.py", "model2/x.py", "model")
	fresh.files = []contract.FreshFile{{Path: "model/data/x.bin", ChangedAt: 5, Input: true}}
	res := flush("model/src", true)
	var paths []string
	for _, f := range res.Pending.Files {
		paths = append(paths, f.Path)
	}
	if res.Pending.Count != behind || len(paths) != contract.FlushPendingMax || !slices.Contains(paths, "model/src/a.py") || slices.Contains(paths, "model/c.py") {
		t.Errorf("behind: %+v", res.Pending)
	}
	e.syncer.SetPending(e.spaceID)
	if res = flush("model/src", true); onPC && res.Pending != nil || !onPC && (res.Pending == nil || res.Pending.Count != 1 || !res.Pending.Files[0].Data || !res.Pending.Files[0].Input || *res.Pending.Files[0].ChangedAt != 5) {
		t.Errorf("a big file: %+v", res.Pending)
	}
	if res = flush("model/src", false); res.Pending != nil || res.Data {
		t.Errorf("nobody asked for data: %+v", res)
	}

	fresh.err = errors.New("no connection") // in doubt nothing is said to be there; a PC does not look, so nothing fails
	folder := "model"
	if res, err := b.Flush(t.Context(), contract.FlushRequest{Namespace: &e.spaceID, Folder: &folder, Data: true}); onPC && (err != nil || res.Data) || !onPC && !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("a look that failed: %+v %v", res, err)
	}
	fresh.err = contract.NewError(contract.CodeUnavailable, "").WithDetails(map[string]any{"reason": "big_files"})
	var e2 *contract.Error
	if res, err := b.Flush(t.Context(), contract.FlushRequest{Namespace: &e.spaceID, Folder: &folder, Data: true}); onPC && (err != nil || res.Data) || !onPC && (!errors.As(err, &e2) || e2.Details["reason"] != "big_files") {
		t.Errorf("nobody hears why: %+v %v", res, err)
	}
	folder = "none/such"
	if _, err := b.Flush(t.Context(), contract.FlushRequest{Namespace: &e.spaceID, Folder: &folder}); err == nil || strings.Contains(err.Error(), work) {
		t.Errorf("no such folder: %v", err)
	}

	// What arrived from others: an own commit of 100 proves nothing about 60.
	e.syncer.FlushSeqs[e.spaceID] = 100
	if at, err := b.Applied(t.Context(), e.spaceID, "shop"); err != nil || at.Seq != 60 || at.Holds != "shop/open.txt" {
		t.Errorf("applied: %+v %v", at, err)
	}
	if at, err := b.Applied(t.Context(), e.spaceID, "model/src"); err != nil || at.Refused == nil || *at.Refused != (contract.RefusedFile{Path: "model/b.py", Rule: "no_permission"}) {
		t.Errorf("a file of the project beside the folder: %+v %v", at, err)
	} else if n := at.NotHere; n == nil || n.Count != 4 || len(n.Files) != contract.FlushPendingMax || n.Files[0] != (contract.NotHere{Path: "model/a:1", Rule: "windows_char"}) {
		t.Errorf("what this computer cannot have: %+v", n)
	}
	if at, _ := b.Applied(t.Context(), e.spaceID, "model2"); at.Seq != 90 || at.Refused != nil || at.NotHere != nil {
		t.Errorf("another project: %+v", at)
	}
	if _, err := b.Applied(t.Context(), "spc_none", "shop"); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("no such space: %v", err)
	}
	d.Node.Syncer = e.syncer
	if at, _ := b.Applied(t.Context(), e.spaceID, "shop"); at.Seq != 50 {
		t.Errorf("a syncer that knows no folders: %+v", at)
	}
}

// Two starts at once each send the folder and read what is left of it. The second flush begins that list anew, so it waits until
// the first one has read it. Else one of the two is refused though nothing is missing.
func TestTwoFlushesOfAProjectAtOnce(t *testing.T) {
	s, _, _, flush := flushing(t)
	second := make(chan error, 1)
	s.reading = func(n int) {
		if n == 1 {
			go func() { _, err := flush("model"); second <- err }()
			time.Sleep(50 * time.Millisecond) // it would have begun by now
		}
	}
	if _, err := flush("model/src"); err != nil {
		t.Errorf("the first: %v", err)
	}
	if err := <-second; err != nil {
		t.Errorf("the second: %v", err)
	}
	if got := s.flushed(); !slices.Equal(got, []string{"model", "model"}) {
		t.Errorf("flushes %q: each of the two sends its own project once", got)
	}
}

// The file sync hears on which device a command of the project starts: what that one makes of a database takes no name here (state.md §8.3).
func TestAFlushSaysWhereTheCommandStarts(t *testing.T) {
	s, d, _, _ := flushing(t)
	ns, folder := d.cfg.Spaces[0].SpaceID, "model/src"
	if _, err := (&backend{d: d}).Flush(t.Context(), contract.FlushRequest{Namespace: &ns, Folder: &folder, Data: true, For: askerID}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.started, []string{askerID + " model"}) {
		t.Errorf("it heard %q", s.started)
	}
}

// homeSyncer is one that knows what never leaves this computer.
type homeSyncer struct {
	*listSyncer
	home []contract.HomeFiles
}

func (s homeSyncer) AtHome(_, folder string) []contract.HomeFiles {
	if folder != "model" {
		return nil
	}
	return slices.Clone(s.home)
}

// What never leaves this computer is in the answer for the whole project, also for a start in a folder of it, and a .env that did not
// reach the hub has its name there. A flush that no start asked for says nothing of values.
func TestAFlushSaysWhatStaysAndWhichValuesWait(t *testing.T) {
	s, d, file, flush := flushing(t)
	private := contract.HomeFiles{Why: contract.HomePrivate, Count: 1, Files: []string{"model/key.pem"}}
	ignored := contract.HomeFiles{Why: contract.HomeIgnored, Count: 2, Files: []string{"model/data/", "model/x.log"}}
	server := contract.HomeFiles{Why: contract.HomeServer, Count: 1, Files: []string{"model/pg/"}} // Databases has it, and nobody says it twice
	d.Node.Syncer = homeSyncer{s, []contract.HomeFiles{private, server, ignored}}
	file("model/.env.big", contract.ValueFileMaxBytes+1)
	if err := os.WriteFile(filepath.Join(d.cfg.Spaces[0].Path, "model", ".env"), []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := flush("model/src")
	if err != nil || !reflect.DeepEqual(res.Stays, []contract.HomeFiles{private, ignored}) || res.Values != nil {
		t.Errorf("without a start: %+v %v", res, err)
	}
	d.values.Welcomed = func() bool { return false } // the hub does not answer
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { d.values.Run(ctx); close(done) }()
	defer func() { stop(); <-done }()
	ns, folder := d.cfg.Spaces[0].SpaceID, "model/src"
	res, err = (&backend{d: d}).Flush(t.Context(), contract.FlushRequest{Namespace: &ns, Folder: &folder, For: askerID})
	want := []contract.HomeFiles{private, {Why: contract.HomeValues, Count: 1, Files: []string{"model/.env.big"}}, ignored}
	if err != nil || !reflect.DeepEqual(res.Stays, want) || !slices.Equal(res.Values, []string{"model/.env"}) {
		t.Errorf("for a start: %+v %v", res, err)
	}
}

// Others flush too, such as the end of a command, and a file can be saved while the list is made. One more look tells that from a
// folder that does not come to rest.
func TestFlushOfAProjectLooksAgain(t *testing.T) {
	s, _, file, flush := flushing(t)
	file("model/a.txt", 0)
	other := func() {
		go func() { _, _ = s.Flush(context.Background(), "") }()
		time.Sleep(50 * time.Millisecond)
	}
	s.reading = func(n int) {
		if n == 1 {
			other()
			time.Sleep(20 * time.Millisecond)
		}
	}
	if res, err := flush("model"); err != nil || res.Pending != nil || !slices.Equal(s.flushed(), []string{"model", "*", "model"}) {
		t.Errorf("another flush came in between: %+v %v %q", res, err, s.flushed())
	}

	s.reading = func(int) { other() }
	var e *contract.Error
	if _, err := flush("model"); !errors.As(err, &e) || e.Code != contract.CodeUnavailable || e.Details["reason"] != "changed" {
		t.Errorf("it never comes to rest: %v", err)
	}

	waitFor(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.flushing == 0 })
	saved := s.reads
	s.files = []contract.UnsentFile{{Path: "model/a.txt", Moving: true}}
	s.reading = func(n int) {
		if n == saved+2 {
			s.mu.Lock()
			s.files = nil
			s.mu.Unlock()
		}
	}
	if res, err := flush("model"); err != nil || res.Pending != nil {
		t.Errorf("a file that was saved a moment ago: %+v %v", res.Pending, err)
	}
	s.reading = nil
	s.files = []contract.UnsentFile{{Path: "model/a.txt", Held: true}}
	before := len(s.flushed())
	if res, err := flush("model"); err != nil || res.Pending == nil || res.Pending.Count != 1 || len(s.flushed()) != before+1 {
		t.Errorf("a file that waits for the owner: %+v %v", res.Pending, err)
	}
	// One that the file sync has a reason for stands first and says it, and what waits in a .git is one.
	waits := func(p string, n int64, why contract.JobResultWhy) contract.UnsentFile {
		return contract.UnsentFile{Path: p, Bytes: n, Held: true, Why: why}
	}
	s.files = []contract.UnsentFile{{Path: "model/a.txt", Held: true}, waits("model/z.bin", 6, contract.JobResultTooLarge),
		waits("model/.git/objects/aa/1", 2, contract.JobResultNoRoom), waits("model/.git/objects/aa/2", 3, contract.JobResultNoRoom), {Path: "model/.git/refs/heads/main", Held: true}}
	want := []contract.FlushFile{{Path: "model/.git/", Why: contract.JobResultNoRoom, Bytes: new(int64(5))}, {Path: "model/z.bin", Why: contract.JobResultTooLarge, Bytes: new(int64(6))}, {Path: "model/a.txt"}}
	if res, err := flush("model"); err != nil || res.Pending == nil || res.Pending.Count != 3 || !reflect.DeepEqual(res.Pending.Files, want) {
		t.Errorf("files with a reason: %+v %v", res.Pending, err)
	}
}

// has says which big files the router knows.
func (f *freshFiles) Has(_, path string) (contract.DataSet, bool) {
	return contract.DataSet{Path: path}, slices.Contains(f.heard, path)
}

// The databases that a program has open, and the folders of database servers, are not among what is pending: they are named beside
// it, each once under its own name, with what the others have of it. Nothing looks a second time for them.
func TestFlushOfAProjectWithOpenDatabases(t *testing.T) {
	s, d, file, flush := flushing(t)
	clock := &soon{Clock: contract.SystemClock}
	d.opts.Clock = clock
	for _, p := range []string{"model/dev.db", "model/dev.db-wal", "model/data/app.db", "model/pgdata/PG_VERSION", "model/big/a.db", "model/big/b.db", "model/big/pg/PG_VERSION", "model/a.txt"} {
		file(p, 512)
	}
	s.files = []contract.UnsentFile{{Path: "model/dev.db", Moving: true, Database: true, Router: contract.DatabaseOlder},
		{Path: "model/dev.db-wal", Moving: true, Database: true, Router: contract.DatabaseOlder},
		{Path: "model/data/app.db-wal", Moving: true, Database: true},
		{Path: "model/pgdata/", Held: true, Database: true}, {Path: "model2/dev.db", Moving: true, Database: true}}
	check := func(what string, count int64, pending string, changed bool, want ...contract.FlushFile) {
		t.Helper()
		before := len(s.flushed())
		res, err := flush("model/src")
		if err != nil || res.Databases == nil {
			t.Fatalf("%s: %+v %v", what, res, err)
		}
		if res.Databases.Count != count || !slices.Equal(res.Databases.Files, want) {
			t.Errorf("%s: %+v, want %d %+v", what, res.Databases, count, want)
		}
		var big []string // the hub is told of those whose older version it has: a start does not wait for them
		for _, f := range want {
			if strings.HasPrefix(f.Path, "model/big/") && f.Router != "" {
				big = append(big, f.Path)
			}
		}
		if !slices.Equal(res.BigDatabases, big) {
			t.Errorf("%s: big ones that the hub has are %q, want %q", what, res.BigDatabases, big)
		}
		if got := res.Pending; (got == nil) != (pending == "") || got != nil && (got.Count != 1 || got.Files[0].Path != pending) {
			t.Errorf("%s: pending are %+v", what, got)
		}
		// What changed here can go in the next moment: its program may be ending right now.
		looks, waits := 1, []time.Duration(nil)
		if changed {
			looks, waits = 2, []time.Duration{contract.RunFollowMs * time.Millisecond}
		}
		if got := len(s.flushed()) - before; pending == "" && got != looks {
			t.Errorf("%s: %d looks", what, got)
		}
		if got := clock.times(); !slices.Equal(got, waits) {
			t.Errorf("%s: it waited %v", what, got)
		}
	}
	app, dev, server := contract.FlushFile{Path: "model/data/app.db"}, contract.FlushFile{Path: "model/dev.db", Router: contract.DatabaseOlder}, contract.FlushFile{Path: "model/pgdata/"}
	check("open here", 3, "", true, app, dev, server)

	s.files = append(s.files, contract.UnsentFile{Path: "model/a.txt"})
	check("beside a file that was not sent", 3, "model/a.txt", true, app, dev, server)
	s.files = append(s.files[:4:4], contract.UnsentFile{Path: "model/a.db", Moving: true, Database: true, Unfinished: true})
	check("one that a killed program left, behind the open ones", 4, "", true, app, dev, contract.FlushFile{Path: "model/a.db", Unfinished: true})
	s.files = s.files[4:]
	check("only the one that a killed program left", 1, "", false, contract.FlushFile{Path: "model/a.db", Unfinished: true})
	s.files = []contract.UnsentFile{{Path: "model/pgdata/", Held: true, Database: true}, {Path: "model2/dev.db", Moving: true, Database: true}}
	check("the folder of a server, which never goes", 1, "", false, server)

	// Another device's version waits for the program, and nothing changed here.
	s.files, s.inUse = nil, []string{"model/dev.db"}
	check("another one waits", 1, "", false, contract.FlushFile{Path: "model/dev.db", Router: contract.DatabaseOther})
	b, ns := &backend{d: d}, d.cfg.Spaces[0].SpaceID
	if at, err := b.Applied(t.Context(), ns, "model/src"); err != nil || at.Refused == nil || *at.Refused != (contract.RefusedFile{Path: "model/dev.db", Rule: "in_use", Database: true}) {
		t.Errorf("what has arrived: %+v %v", at, err)
	}
	if at, err := b.Applied(t.Context(), ns, "model2"); err != nil || at.Refused != nil {
		t.Errorf("in another project: %+v %v", at, err)
	}

	if onPC { // it says nothing of its big files
		return
	}
	s.inUse = nil
	d.data = &freshFiles{heard: []string{"model/big/b.db"}, files: []contract.FreshFile{{Path: "model/big/a.db", ChangedAt: 5, Left: true, Database: true},
		{Path: "model/big/b.db", ChangedAt: 5, Left: true, Database: true}, {Path: "model/big/pg", ChangedAt: 5, Left: true, Database: true}}}
	check("big ones", 3, "", true, contract.FlushFile{Path: "model/big/a.db"}, contract.FlushFile{Path: "model/big/b.db", Router: contract.DatabaseOlder},
		contract.FlushFile{Path: "model/big/pg/"})
}

// Somebody stops the dev server and starts the tests at once. Its database is still open at the first look, or in the middle of a change,
// and goes along with the second one: no answer calls it an older one (jobs.md §14.3).
func TestFlushWhileADatabaseCloses(t *testing.T) {
	s, d, file, flush := flushing(t)
	clock := &soon{Clock: contract.SystemClock}
	d.opts.Clock = clock
	file("model/dev.db", 512)
	file("model/data/app.db", 512)
	check := func(what string) {
		t.Helper()
		res, err := flush("model")
		if err != nil || res.Databases != nil || res.Pending != nil {
			t.Errorf("%s: %+v %+v %v", what, res.Databases, res.Pending, err)
		}
		if got := clock.times(); len(got) != 1 {
			t.Errorf("%s: it waited %v", what, got)
		}
	}
	s.files = []contract.UnsentFile{{Path: "model/dev.db", Moving: true, Database: true, Router: contract.DatabaseOlder}}
	s.reading = func(n int) {
		if n > 1 {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.files = nil
		}
	}
	check("one of the file sync")
	if onPC { // it says nothing of its big files
		return
	}
	big := &freshFiles{files: []contract.FreshFile{{Path: "model/data/app.db", ChangedAt: 5, Left: true, Database: true}}}
	asks := 0
	big.asked = func() {
		if asks++; asks > 1 {
			big.files = nil
		}
	}
	d.data = big
	check("a big one")
}

// A large ordinary file is hours on its way: it has its size, behind those that do not go at all. A big file is on both lists
// until the hub has heard of it, and counts once.
func TestFlushOfAProjectWithLargeFiles(t *testing.T) {
	s, d, file, flush := flushing(t)
	const large = contract.DataMinBytes
	for _, p := range []string{"model/a.txt", "model/old.bin", "model/new.bin", "model/refused.bin", "model/fresh.bin", "model/heard.bin"} {
		size := int64(large)
		if p == "model/a.txt" {
			size--
		}
		file(p, size)
	}
	file("model/last.pt", 20<<20) // weights are a big file from 1 MiB on
	s.files = []contract.UnsentFile{{Path: "model/old.bin", Bytes: large}, {Path: "model/new.bin", Bytes: large}, {Path: "model/a.txt", Bytes: large - 1}, {Path: "model2/other.bin", Bytes: large}}
	res, err := flush("model")
	if err != nil || res.Pending == nil || res.Pending.Count != 3 {
		t.Fatalf("%+v %v", res.Pending, err)
	}
	if f := res.Pending.Files; f[0].Path != "model/a.txt" || f[0].Size != nil || f[1].Path != "model/new.bin" || f[1].Size == nil || *f[1].Size != large || f[2].Path != "model/old.bin" || f[2].Size == nil {
		t.Errorf("the one that stands in the way first, then the newest: %+v", f)
	}

	s.files = []contract.UnsentFile{{Path: "model/refused.bin", Bytes: large, Held: true}}
	if res, err = flush("model"); err != nil || res.Pending == nil || res.Pending.Files[0].Size != nil {
		t.Errorf("one that waits for the owner is not on its way: %+v %v", res.Pending, err)
	}

	d.data = &freshFiles{files: []contract.FreshFile{{Path: "model/fresh.bin", Size: large, ChangedAt: 5, Input: true}, {Path: "model/last.pt", Size: 20 << 20, ChangedAt: 6}, {Path: "model/shut.bin", Size: large, ChangedAt: 7, Left: true}},
		asked: func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.files = slices.DeleteFunc(s.files, func(f contract.UnsentFile) bool { return f.Path == "model/heard.bin" })
		}}
	s.files = []contract.UnsentFile{{Path: "model/fresh.bin", Bytes: large}, {Path: "model/last.pt", Bytes: 20 << 20}, {Path: "model/heard.bin", Bytes: large}, {Path: "model/new.bin", Bytes: large}}
	if res, err = flush("model"); err != nil || res.Pending == nil || res.Pending.Count != 4 {
		t.Fatalf("%+v %v", res.Pending, err)
	}
	if onPC { // it says nothing of its big files: each is one more ordinary file, the newest first
		names := func(f contract.FlushFile, want string) bool {
			return f.Path == want && !f.Data && (f.Size != nil) == (want != "model/last.pt")
		}
		if res.Data || !slices.EqualFunc(res.Pending.Files, []string{"model/last.pt", "model/heard.bin", "model/fresh.bin"}, names) {
			t.Errorf("on a PC: %v, %+v", res.Data, res.Pending.Files)
		}
		return
	}
	if f := res.Pending.Files; f[0].Path != "model/new.bin" || f[0].Data || f[1].Path != "model/fresh.bin" || !f[1].Data || *f[1].ChangedAt != 5 || f[2].Path != "model/last.pt" || !f[2].Data || *f[2].ChangedAt != 6 {
		t.Errorf("with big files: %+v", f)
	}
	d.data.(*freshFiles).files = d.data.(*freshFiles).files[2:]
	s.files = nil
	if res, err = flush("model"); err != nil || res.Pending == nil || res.Pending.Count != 1 || !res.Pending.Files[0].Data || *res.Pending.Files[0].ChangedAt != 0 {
		t.Errorf("one that nobody can read: %+v %v", res.Pending, err)
	}

	d.data.(*freshFiles).asked = func() { // another flush begins the list anew just now
		s.mu.Lock()
		defer s.mu.Unlock()
		s.files, s.flushing = nil, 1
	}
	s.files = []contract.UnsentFile{{Path: "model/new.bin", Bytes: large}, {Path: "model/a.txt", Bytes: large - 1}}
	if res, err = flush("model"); err != nil || res.Pending == nil || res.Pending.Count != 3 || res.Pending.Files[0].Path != "model/a.txt" || res.Pending.Files[1].Path != "model/new.bin" {
		t.Errorf("a list that is not whole says of no file that it has gone up: %+v %v", res.Pending, err)
	}
}

// A settings file with a secret never goes, so no start waits for it: it is named beside the others. A new folder that can be a copy of a
// private one goes in a moment: its files are on their way, whatever their size and kind.
func TestFlushOfAProjectWithSecretsAndACopy(t *testing.T) {
	s, _, file, flush := flushing(t)
	for _, p := range []string{"model/.claude/settings.local.json", "model/.claude/settings.json", "model2/.claude/settings.json", "model/a.txt", "model/b.txt"} {
		file(p, 3)
	}
	secret := func(p string) contract.UnsentFile { return contract.UnsentFile{Path: p, Held: true, Secret: true} }
	s.files = []contract.UnsentFile{secret("model/.claude/settings.local.json"), secret("model2/.claude/settings.json"), secret("model/.claude/settings.json")}
	res, err := flush("model")
	if want := []string{"model/.claude/settings.json", "model/.claude/settings.local.json"}; err != nil || res.Pending != nil || !slices.Equal(res.SecretSettings, want) {
		t.Errorf("only settings that stay: %+v %v", res, err)
	}

	s.files = append(s.files, contract.UnsentFile{Path: "model/a.txt", Moving: true, Waits: true}, contract.UnsentFile{Path: "model/b.txt"})
	if res, err = flush("model"); err != nil || res.Pending == nil || res.Pending.Count != 2 || len(res.SecretSettings) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if f := res.Pending.Files; f[0].Path != "model/b.txt" || f[0].Size != nil || f[1].Path != "model/a.txt" || f[1].Size == nil || *f[1].Size != 3 {
		t.Errorf("one that waits is on its way: %+v", f)
	}
	s.files = nil
	if res, err = flush("model"); err != nil || res.Pending != nil || res.SecretSettings != nil {
		t.Errorf("nothing stays: %+v %v", res, err)
	}
}

// The version from here lost its name to another machine's: a start that goes on would run the other one. It is said once, to
// everybody who asked before that, and the next start goes on.
func TestFlushOfAProjectNamesConflictsOnce(t *testing.T) {
	s, d, file, flush := flushing(t)
	conflict := func(p string) contract.FlushConflict {
		c := contract.FlushConflict{Path: p, Copy: strings.TrimSuffix(p, ".py") + " (conflict from Mac 2026-01-02 030405).py"}
		file(c.Copy, 0)
		return c
	}
	mine, other, gone := conflict("model/train.py"), conflict("model2/train.py"), contract.FlushConflict{Path: "model/x.py", Copy: "model/x (conflict from Mac 2026-01-02 030405).py"}
	ask := func(folder string, want ...contract.FlushConflict) {
		t.Helper()
		if res, err := flush(folder); err != nil || !slices.Equal(res.Conflicts, want) {
			t.Errorf("%s: %+v %v, want %+v", folder, res.Conflicts, err, want)
		}
	}
	s.conflicts = []contract.FlushConflict{gone, other, mine}

	data := &freshFiles{err: errors.New("no connection")}
	d.data = data
	if onPC { // it does not look at its big files, so there the files themselves do not go up
		s.fails = data.err
	}
	if res, err := flush("model"); err == nil || len(res.Conflicts) != 0 {
		t.Errorf("a flush that failed: %+v %v", res.Conflicts, err)
	}
	data.err, s.fails = nil, nil

	second := make(chan contract.FlushResponse, 1)
	reads := s.reads
	s.reading = func(n int) {
		if n == reads+1 {
			go func() { res, _ := flush("model/src"); second <- res }()
			time.Sleep(50 * time.Millisecond)
		}
	}
	ask("model", mine)
	if res := <-second; !slices.Equal(res.Conflicts, []contract.FlushConflict{mine}) {
		t.Errorf("the other one that waited at the same time: %+v", res.Conflicts)
	}
	ask("model")
	ask("model2", other)
	ask("model2")

	var many []contract.FlushConflict
	for _, p := range []string{"model/1.py", "model/2.py", "model/3.py", "model/4.py", "model/5.py"} {
		many = append(many, conflict(p))
	}
	s.mu.Lock()
	s.conflicts = append(slices.Clone(many), s.conflicts...)
	s.mu.Unlock()
	res, err := flush("model")
	if err != nil || !slices.Equal(res.Conflicts, many[:contract.FlushPendingMax]) || res.ConflictsMore != 2 {
		t.Errorf("five: %+v and %d more, %v", res.Conflicts, res.ConflictsMore, err)
	}
	ask("model") // all five are told
}

// A linked worktree: its HEAD and its branch are files of the repository beside it. What waits there keeps a start in it from beginning too.
func TestFlushOfAWorktreeNamesWhatItsRepositoryHas(t *testing.T) {
	s, d, file, flush := flushing(t)
	space := d.cfg.Spaces[0].Path
	file("feature/a.py", 1)
	file("model/.git/worktrees/feature/HEAD", 1)
	if err := os.WriteFile(filepath.Join(space, "feature", ".git"), []byte("gitdir: "+filepath.ToSlash(filepath.Join(space, "model/.git/worktrees/feature"))+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const branch = "model/.git/refs/heads/feature"
	file(branch, 1)
	file(branch+"-from-Mac-1a2b3c4d", 1)
	s.files = []contract.UnsentFile{{Path: "model/.git/worktrees/feature/HEAD"}, {Path: branch}, {Path: "model/src/a.py"}}
	s.conflicts = []contract.FlushConflict{{Path: branch, Copy: branch + "-from-Mac-1a2b3c4d"}}
	got, err := flush("feature")
	if err != nil || got.Pending == nil || got.Pending.Count != 2 || !slices.Equal(got.Conflicts, s.conflicts) {
		t.Errorf("pending %+v, conflicts %+v, %v", got.Pending, got.Conflicts, err)
	}
}
