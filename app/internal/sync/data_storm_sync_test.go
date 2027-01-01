//go:build !windows

package sync

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
)

// The story of databases, results and commands: two or three computers and a server, a REAL SQLite (one python, each program a process of
// its own), results by name, commands that keep their project, a hub that goes back, is full or used up for the day.
//
//	LUNAFOLD_TEST_SEED=7 LUNAFOLD_TEST_SEEDS=1 go test -count=1 -v -run '^TestStoryData$' ./internal/sync/
//	LUNAFOLD_TEST_STORM=20m LUNAFOLD_TEST_SEED=10000 go test -count=1 -timeout 40m -run '^TestStoryData$' ./internal/sync/
//
// seed%4: 0 nothing but people, programs, commands, kills, a cut line, a full hub; 1 the hub goes back too; 2 the server is taken off; 3 all of it
// with wrong clocks and disks that are put back.

const sqlHelperPy = `
import json, os, shutil, signal, sqlite3, sys, tempfile
TMP = ".lunafold-tmp-"
progs = {}

def child(r, w, path, mode):
    con = None
    for line in r:
        m = json.loads(line)
        do = m["do"]
        try:
            said = "ok"
            if do == "open":
                con = sqlite3.connect(path, isolation_level=None, timeout=0.5)
                con.execute("PRAGMA synchronous=OFF")
                con.execute("PRAGMA cache_size=4")
                if mode:
                    said = con.execute("PRAGMA journal_mode=" + mode).fetchone()[0]
                con.execute("PRAGMA wal_autocheckpoint=%d" % m["auto"])
                con.execute("CREATE TABLE IF NOT EXISTS item(txn TEXT, n INT, of INT, fill BLOB)")
                con.execute("CREATE INDEX IF NOT EXISTS item_txn ON item(txn, n)")
            elif do in ("write", "begin"):
                con.execute("BEGIN IMMEDIATE")
                for n in range(m["of"]):
                    con.execute("INSERT INTO item VALUES(?,?,?,?)", (m["txn"], n, m["of"], os.urandom(m["size"]//2+1).hex()[:m["size"]]))
                if do == "write":
                    con.execute("COMMIT")
            elif do == "commit":
                con.execute("COMMIT")
            elif do == "rollback":
                con.execute("ROLLBACK")
            elif do == "checkpoint":
                con.execute("PRAGMA wal_checkpoint(%s)" % m["how"])
            elif do == "vacuum":
                con.execute("VACUUM")
            elif do == "mode":
                said = con.execute("PRAGMA journal_mode=" + m["how"]).fetchone()[0]
            elif do == "close":
                if con is not None:
                    con.close()
                w.write(json.dumps({"said": "ok"}) + "\n"); w.flush()
                os._exit(0)
            a = {"said": said}
        except sqlite3.Error as e:
            if con is not None and con.in_transaction and do in ("write", "begin"):
                try: con.execute("ROLLBACK")
                except sqlite3.Error: pass
            a = {"err": str(e)}
        w.write(json.dumps(a) + "\n"); w.flush()
    os._exit(0)

def start(i, path, mode):
    r1, w1 = os.pipe()
    r2, w2 = os.pipe()
    pid = os.fork()
    if pid == 0:
        try:
            os.close(w1); os.close(r2)
            for p in progs.values():
                os.close(p[1].fileno()); os.close(p[2].fileno())
            child(os.fdopen(r1, "r"), os.fdopen(w2, "w"), path, mode)
        finally:
            os._exit(1)
    os.close(r1); os.close(w2)
    progs[i] = (pid, os.fdopen(w1, "w"), os.fdopen(r2, "r"))

def tell(i, m):
    pid, w, r = progs[i]
    try:
        w.write(json.dumps(m) + "\n"); w.flush()
        line = r.readline()
    except (BrokenPipeError, OSError):
        line = ""
    a = json.loads(line) if line else {"err": "it ended"}
    if m["do"] == "close" or not line:
        forget(i)
    return a

def forget(i):
    pid, w, r = progs.pop(i)
    try: w.close()
    except OSError: pass
    r.close()
    os.waitpid(pid, 0)

def kill(i):
    os.kill(progs[i][0], signal.SIGKILL)
    forget(i)

shm = "/dev/shm" if os.path.isdir("/dev/shm") else None
tmp = tempfile.mkdtemp(dir=shm)
seen = {}

def stat(p):
    try:
        st = os.lstat(p)
        return (st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns)
    except OSError:
        return None

def rows(at):
    con = sqlite3.connect(at)
    try:
        ok = con.execute("PRAGMA integrity_check").fetchone()[0]
        got = {}
        if con.execute("SELECT count(*) FROM sqlite_master WHERE name='item'").fetchone()[0]:
            for txn, n, of in con.execute("SELECT txn, count(DISTINCT n), max(of) FROM item GROUP BY txn"):
                got[txn] = [n, of]
        return ok, got
    except sqlite3.Error as e:
        return "error: %s" % e, {}
    finally:
        con.close()

def opens(at, end):
    parts = [at + end, at + "-wal" + end, at + "-journal" + end]
    key = tuple(stat(p) for p in parts)
    if at + end in seen and seen[at + end][0] == key:
        return seen[at + end][1]
    for p in ("look.db", "look.db-wal", "look.db-journal", "look.db-shm", "alone.db", "alone.db-wal", "alone.db-journal", "alone.db-shm"):
        try: os.remove(os.path.join(tmp, p))
        except OSError: pass
    try:
        for p, to in zip(parts, ("look.db", "look.db-wal", "look.db-journal")):
            if stat(p) is not None:
                shutil.copyfile(p, os.path.join(tmp, to))
        shutil.copyfile(at + end, os.path.join(tmp, "alone.db"))
    except OSError:
        return None
    if tuple(stat(p) for p in parts) != key:
        return None
    ok, got = rows(os.path.join(tmp, "look.db"))
    a = {"at": at + end, "ok": ok, "txns": got, "wal": bool(key[1] and key[1][1]), "journal": bool(key[2] and key[2][1]), "alone": got}
    if a["wal"]:
        ok2, a["alone"] = rows(os.path.join(tmp, "alone.db"))
        if ok2 != "ok":
            a["alone"] = {}
    seen[at + end] = (key, a)
    return a

def look(dirs):
    out, lone, moves = [], [], False
    for d in dirs:
        for base, _, files in os.walk(d):
            for f in files:
                if f.startswith(TMP):
                    continue
                end = ".not-signed" if f.endswith(".not-signed") else ""
                stem = f[:-len(end)] if end else f
                p = os.path.join(base, stem)
                try:
                    with open(p + end, "rb") as h:
                        head = h.read(16)
                except OSError:
                    moves = True
                    continue
                if stem.endswith("-wal"):
                    if head[:3] == b"\x37\x7f\x06" and not os.path.exists(p[:-4] + end):
                        lone.append(p + end)
                    continue
                if head != b"SQLite format 3\x00" and not (head == b"" and os.path.exists(p + "-wal" + end) and os.path.getsize(p + "-wal" + end)):
                    continue
                a = opens(p, end)
                if a is None:
                    moves = True
                else:
                    out.append(a)
    return {"dbs": out, "lone": lone, "moves": moves}

for line in sys.stdin:
    m = json.loads(line)
    try:
        if m["do"] == "start":
            start(m["id"], m["path"], m["mode"])
            a = tell(m["id"], {"do": "open", "auto": m["auto"]})
        elif m["do"] == "kill":
            kill(m["id"]); a = {"said": "ok"}
        elif m["do"] == "look":
            a = look(m["dirs"])
        else:
            a = tell(m["id"], m)
    except Exception as e:
        a = {"err": "helper: %r" % e}
    sys.stdout.write(json.dumps(a) + "\n"); sys.stdout.flush()
for i in list(progs):
    kill(i)
shutil.rmtree(tmp, ignore_errors=True)
`

type sqlHelper struct {
	t   *testing.T
	mu  gosync.Mutex
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

type sqlDB struct {
	At      string
	OK      string
	Txns    map[string][2]int
	Alone   map[string][2]int
	Wal     bool
	Journal bool
}

type sqlSaid struct {
	Said, Err string
	DBs       []sqlDB `json:"dbs"`
	Lone      []string
	Moves     bool
}

func newSQLHelper(t *testing.T, python string) *sqlHelper {
	h := &sqlHelper{t: t, cmd: exec.Command(python, "-I", "-u", "-c", sqlHelperPy)}
	in, err := h.cmd.StdinPipe()
	out, err2 := h.cmd.StdoutPipe()
	h.cmd.Stderr = os.Stderr
	if err := errors.Join(err, err2, h.cmd.Start()); err != nil {
		t.Fatal(err)
	}
	h.in, h.out = in, bufio.NewReaderSize(out, 1<<20)
	return h
}

func (h *sqlHelper) ends() { _ = h.in.Close(); _ = h.cmd.Wait() }

func (h *sqlHelper) ask(m map[string]any) (said sqlSaid) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b, _ := json.Marshal(m)
	_, err := h.in.Write(append(b, '\n'))
	line, err2 := h.out.ReadBytes('\n')
	if err := errors.Join(err, err2); err != nil {
		h.t.Fatalf("the helper: %v", err)
	}
	if err := json.Unmarshal(line, &said); err != nil {
		h.t.Fatalf("the helper: %v: %s", err, line)
	}
	if strings.HasPrefix(said.Err, "helper:") {
		h.t.Fatal(said.Err)
	}
	return said
}

type dataProg struct {
	id   int
	db   string
	pend string // the transaction that is not committed
}

type dataCommand struct {
	n       int
	live    bool
	results []string
}

type dataSend struct {
	n     int
	paths []string
	end   contract.ResultsEnd
}

type dataDevice struct {
	*signedDevice
	open  map[string]*dataProg // by database
	cmds  []*dataCommand
	sends []*dataSend
	runs  atomic.Int32
	free  atomic.Int64
}

type dataStorm struct {
	*signedStorm
	kind    int
	py      *sqlHelper
	all     []*dataDevice
	by      map[*signedDevice]*dataDevice
	sql     map[string]bool // transactions that SQLite took
	gone    map[string]bool // those that a person deleted with their database, or that only a disk had that is no part of it any more
	side    map[string]bool // those that the server alone had in its folder when it left
	day     atomic.Bool     // the hub's free day is used up
	progs   int
	cmdn    int
	mode    map[string]string
	conc    bool
	sqlMu   gosync.Mutex
	stepNow string
}

var (
	dataDBs   = []string{"shop/app.db", "b.db", "shop/outputs/m.db"}
	dataNames = [][]string{{"shop/outputs"}, {"shop/outputs"}, {"shop/outputs/o.txt"}, {"shop/outputs/m.db"}, {"shop/outputs/d", "shop/app.db"}, {"shop/outputs/d/key.txt"}, {"shop/model.pt", "shop/outputs/m.db"}}
	dataFiles = []string{"shop/outputs/o.txt", "shop/outputs/o.txt", "shop/outputs/d/x.bin", "shop/outputs/d/key.txt", "shop/model.pt", "shop/outputs/d/big.bin"}
	dataRoots gosync.Map // root: *dataDevice
)

const dataMost = 600 << 10

func TestStoryData(t *testing.T) {
	python := pythons(t)[0]
	number := func(name string, or int64) int64 {
		if n, err := strconv.ParseInt(os.Getenv(name), 10, 64); err == nil {
			return n
		}
		return or
	}
	from, seeds := number("LUNAFOLD_TEST_SEED", 1), number("LUNAFOLD_TEST_SEEDS", 20)
	only := number("LUNAFOLD_TEST_KIND", -1)
	most := number("LUNAFOLD_TEST_REDS", 6)
	var end time.Time
	if d, err := time.ParseDuration(os.Getenv("LUNAFOLD_TEST_STORM")); err == nil {
		end, seeds = time.Now().Add(d), 1<<40
	}
	wasLarge, wasMost, wasFree := aloneBytes, maxFileBytes, diskFree
	aloneBytes, maxFileBytes = 60<<10, dataMost
	diskFree = func(l *localFS) (int64, error) {
		if d, is := dataRoots.Load(l.root); is {
			if n := d.(*dataDevice).free.Load(); n >= 0 {
				return n, nil
			}
		}
		return 1 << 40, nil
	}
	t.Cleanup(func() { aloneBytes, maxFileBytes, diskFree = wasLarge, wasMost, wasFree })
	sky := newStormSky(t)
	var next, reds atomic.Int64
	var mu gosync.Mutex
	met := map[string]int{}
	t.Cleanup(func() { t.Logf("STORY %d seeds from %d on, %d red: %v", next.Load(), from, reds.Load(), met) })
	for worker := range min(8, 2*runtime.GOMAXPROCS(0)) {
		t.Run(fmt.Sprint("part ", worker), func(t *testing.T) {
			t.Parallel()
			for reds.Load() < most {
				i := next.Add(1) - 1
				if i >= seeds || !end.IsZero() && time.Now().After(end) {
					next.Add(-1)
					return
				}
				seed := from + i
				if only >= 0 && seed%4 != only {
					continue
				}
				w := newDataStorm(t, sky, python, seed)
				w.lives()
				mu.Lock()
				for what, n := range w.met {
					met[what] += n
				}
				mu.Unlock()
				if len(w.problems) > 0 {
					reds.Add(1)
					t.Errorf("RED SEED=%d (kind %d):\n  %s\nwhat happened:\n  %s\nhow it stands:\n  %s", seed, w.kind, strings.Join(w.problems, "\n  "),
						strings.Join(w.trace, "\n  "), strings.Join(w.stands(), "\n  "))
				}
				w.finish()
			}
		})
	}
}

func newDataStorm(t *testing.T, sky *stormSky, python string, seed int64) *dataStorm {
	s := seed*8 + 4 // exact: every clock is right
	if seed%4 == 3 {
		s = seed*8 + 3
	}
	w := &dataStorm{signedStorm: &signedStorm{storm: &storm{t: t, c: newCluster(t), rnd: rand.New(rand.NewSource(seed)), placed: map[stormText]int{}, counts: map[string]int{},
		unanswered: map[stormText]bool{}}, sky: sky, seed: s, over: map[string]bool{}, written: map[string]bool{}, aside: map[string]bool{}, past: map[string][]shown{}, met: map[string]int{}},
		kind: int(seed % 4), by: map[*signedDevice]*dataDevice{}, sql: map[string]bool{}, gone: map[string]bool{}, side: map[string]bool{}, mode: map[string]string{}, conc: seed%5 == 0}
	w.py = newSQLHelper(t, python)
	w.c.ownList()
	for _, db := range dataDBs {
		w.mode[db] = []string{"WAL", "WAL", "WAL", "DELETE"}[w.rnd.Intn(4)]
	}
	for i, name := range []string{"Alpha", "Beta", "Box"} {
		d := w.comes(name, i)
		if name == "Box" {
			w.box = d.signedDevice
		}
	}
	a := w.all[0]
	a.write("shop/.gitignore", "outputs/\n*.pt\n")
	a.write("shop/main.py", "print()\n")
	for _, d := range w.all {
		w.boots(d)
	}
	for range 2 {
		for _, d := range w.all {
			_ = d.run(10*time.Second, d.flush)
			_ = d.run(10*time.Second, d.pull)
		}
	}
	return w
}

func (w *dataStorm) comes(name string, i int) *dataDevice {
	kind := contract.DeviceLaptop
	if name == "Box" {
		kind = contract.DeviceMachine
	}
	d := &dataDevice{signedDevice: w.device(name, kind, i), open: map[string]*dataProg{}}
	d.free.Store(-1)
	d.st.mu.Lock()
	used := func() error {
		if w.day.Load() {
			err := contract.NewError(contract.CodePlatformQuotaExceeded, "the day is used up")
			err.RetryAfterMs = (6 * time.Hour).Milliseconds()
			return err
		}
		return nil
	}
	d.st.onCommit = func(contract.CommitRequest) error { return used() }
	d.st.onPutBlobs = func(context.Context, []contract.BlobSource) error { return used() }
	d.st.mu.Unlock()
	if kind == contract.DeviceLaptop && w.kind == 3 && w.rnd.Intn(4) == 0 {
		d.odd = w.wrongBy()
	}
	real, err := filepath.EvalSymlinks(d.root)
	if err != nil {
		w.t.Fatal(err)
	}
	dataRoots.Store(d.root, d)
	dataRoots.Store(real, d)
	w.ds = append(w.ds, d.signedDevice)
	w.all = append(w.all, d)
	w.by[d.signedDevice] = d
	return d
}

func (w *dataStorm) finish() {
	for _, d := range w.all {
		dataRoots.Delete(d.root)
		if real, err := filepath.EvalSymlinks(d.root); err == nil {
			dataRoots.Delete(real)
		}
	}
	w.py.ends()
	w.ends()
}

// boots starts the program of d, with all that the daemon gives the file sync.
func (w *dataStorm) boots(d *dataDevice) {
	if d.odd != 0 {
		by := d.odd
		if d.wrong != 0 {
			by = 0
		}
		w.sets(d.signedDevice, by)
	}
	if err := os.MkdirAll(d.stateDir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	space := contract.LocalSpace{SpaceID: d.ns, Path: d.root, Name: "test"}
	s, err := NewWithOptions(contract.SyncDeps{Storage: d.store, Router: d.router, Clock: d.clk, Role: d.kind, StateDir: d.stateDir, Rules: allowLists{},
		Book:     oneFolder{w.c.book(d.id, d.name, d.kind)},
		Settings: func() contract.Settings { return contract.Settings{MassDeleteMinFiles: 100000, MassDeletePercent: 100} },
		Held:     func(string) []string { return d.commandsIn() },
		Runs:     func(_, p string) bool { return d.runs.Load() > 0 && isUnder(p, "shop") },
		InUse:    inuse.Look(-1, -1),
		HoldsKey: func(_, text string) bool { return strings.Contains(text, "KEY") },
		Spaces:   func() []contract.LocalSpace { return []contract.LocalSpace{space} },
	}, Options{FileSyncDebounce: 20 * time.Millisecond, FullRescanInterval: time.Hour, NoWatcher: true})
	if err != nil {
		w.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.mu.Lock()
	frozen := d.frozen
	d.mu.Unlock()
	go func() {
		select {
		case <-frozen:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := s.Start(ctx, []contract.LocalSpace{space}, contract.PathProfile{}); err != nil && ctx.Err() == nil {
		w.t.Fatal(err)
	}
	d.s, d.stopped = s, false
}

// ---- programs ----

func (w *dataStorm) took(txn string) {
	w.sqlMu.Lock()
	defer w.sqlMu.Unlock()
	w.sql[txn] = true
}

func (w *dataStorm) newTxn() string {
	w.sqlMu.Lock()
	defer w.sqlMu.Unlock()
	return w.token("r")
}

func (w *dataStorm) opens(d *dataDevice, db string) *dataProg {
	if p := d.open[db]; p != nil {
		return p
	}
	if err := os.MkdirAll(filepath.Dir(d.abs(db)), 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.progs++
	p := &dataProg{id: w.progs, db: db}
	said := w.py.ask(map[string]any{"do": "start", "id": p.id, "path": d.abs(db), "mode": w.mode[db], "auto": []int{0, 2, 1000}[w.rnd.Intn(3)]})
	w.say(d.stormDevice, "a program opens %s: %s%s", db, said.Said, said.Err)
	if said.Err != "" {
		if said.Err != "it ended" {
			w.py.ask(map[string]any{"do": "close", "id": p.id})
		}
		if !strings.Contains(said.Err, "locked") {
			w.problem("OPEN", "a program on %s cannot open %s: %s", d.name, db, said.Err)
		}
		return nil
	}
	d.open[db] = p
	return p
}

func (w *dataStorm) closes(d *dataDevice, db string, kill bool) {
	p := d.open[db]
	if p == nil {
		return
	}
	delete(d.open, db)
	if kill {
		w.py.ask(map[string]any{"do": "kill", "id": p.id})
		w.say(d.stormDevice, "the program of %s is killed (open: %s)", db, p.pend)
		return
	}
	if p.pend != "" {
		if said := w.py.ask(map[string]any{"do": "commit", "id": p.id}); said.Err == "" {
			w.took(p.pend)
		}
	}
	said := w.py.ask(map[string]any{"do": "close", "id": p.id})
	w.say(d.stormDevice, "the program of %s closes it %s %s", db, p.pend, said.Err)
}

func (w *dataStorm) writes(d *dataDevice, p *dataProg) {
	if p.pend != "" {
		if w.rnd.Intn(3) == 0 {
			w.py.ask(map[string]any{"do": "rollback", "id": p.id})
			w.say(d.stormDevice, "%s: takes %s back", p.db, p.pend)
		} else if said := w.py.ask(map[string]any{"do": "commit", "id": p.id}); said.Err == "" {
			w.took(p.pend)
			w.say(d.stormDevice, "%s: commits %s", p.db, p.pend)
		}
		p.pend = ""
		return
	}
	txn := w.newTxn()
	do, size := "write", []int{20, 300, 3000, 9000}[w.rnd.Intn(4)]
	if w.rnd.Intn(8) == 0 {
		do = "begin"
	}
	of := 2 + w.rnd.Intn(4)
	said := w.py.ask(map[string]any{"do": do, "id": p.id, "txn": txn, "of": of, "size": size})
	w.say(d.stormDevice, "%s: %s %s (%d rows of %d) %s", p.db, do, txn, of, size, said.Err)
	if said.Err != "" {
		return
	}
	if do == "begin" {
		p.pend = txn
	} else {
		w.took(txn)
	}
}

func (w *dataStorm) sqlite(d *dataDevice) {
	db := dataDBs[w.rnd.Intn(len(dataDBs))]
	seen, x := w.rnd.Intn(3) > 0, w.rnd.Intn(100)
	d.does(func() {
		d.tick()
		switch p := d.open[db]; {
		case p == nil && x < 8 && d.exists(db):
			w.deletes(d, db)
		case p == nil:
			if p = w.opens(d, db); p != nil {
				w.writes(d, p)
				if x < 50 {
					w.closes(d, db, x < 18)
				}
			}
		case x < 50:
			w.writes(d, p)
		case x < 60 && p.pend == "":
			how := []string{"PASSIVE", "TRUNCATE", "RESTART"}[w.rnd.Intn(3)]
			said := w.py.ask(map[string]any{"do": "checkpoint", "id": p.id, "how": how})
			w.say(d.stormDevice, "%s: checkpoint %s %s", db, how, said.Err)
		case x < 64 && p.pend == "":
			said := w.py.ask(map[string]any{"do": "vacuum", "id": p.id})
			w.say(d.stormDevice, "%s: vacuum %s", db, said.Err)
		case x < 68 && p.pend == "":
			how := []string{"DELETE", "WAL"}[w.rnd.Intn(2)]
			said := w.py.ask(map[string]any{"do": "mode", "id": p.id, "how": how})
			w.say(d.stormDevice, "%s: mode %s %s%s", db, how, said.Said, said.Err)
		default:
			w.closes(d, db, x > 88)
		}
	})
	d.tell(db, seen)
	d.tell(walOf(db), seen)
}

// deletes: a person deletes a database, with what lies beside it.
func (w *dataStorm) deletes(d *dataDevice, db string) {
	said := w.py.ask(map[string]any{"do": "look", "dirs": []string{filepath.Dir(d.abs(db))}})
	for _, x := range said.DBs {
		if x.At == d.abs(db) || strings.HasSuffix(x.At, "/"+db) {
			for txn := range x.Txns {
				w.gone[txn] = true
			}
		}
	}
	for _, end := range []string{"", "-wal", "-shm", "-journal"} {
		_ = os.Remove(d.abs(db + end))
	}
	w.say(d.stormDevice, "a person deletes %s", db)
}

// ---- commands and their results ----

func (w *dataStorm) command(d *dataDevice) {
	if len(d.cmds) > 0 && w.rnd.Intn(3) > 0 {
		if c := d.cmds[w.rnd.Intn(len(d.cmds))]; w.rnd.Intn(2) == 0 {
			w.makes(d, c)
		} else {
			w.stops(d, c, w.rnd.Intn(3) == 0)
		}
		return
	}
	if !d.up() || len(d.cmds) > 2 {
		return
	}
	w.cmdn++
	c := &dataCommand{n: w.cmdn, live: w.rnd.Intn(4) == 0, results: dataNames[w.rnd.Intn(len(dataNames))]}
	if a := w.all[w.rnd.Intn(len(w.all))]; a != d && a.up() && w.rnd.Intn(2) == 0 { // whoever starts it sends the files first, and says for whom
		err := a.run(2*time.Second, func(ctx context.Context) error {
			_, err := a.s.Flush(contract.WithFlushFor(contract.WithFlushFolder(ctx, "shop"), d.id), a.ns)
			return err
		})
		w.say(a.stormDevice, "sends the files for a command on %s: %v", d.name, err)
		if err == nil {
			_ = d.run(2*time.Second, d.pull)
		}
	}
	begins := func() {
		d.cmds = append(d.cmds, c)
		d.runs.Add(1)
	}
	err := error(nil)
	if c.live {
		begins()
	} else {
		err = d.run(time.Second, func(ctx context.Context) error {
			_, err := d.s.Hold(ctx, d.ns, "shop", 0, func() {
				if ctx.Err() == nil {
					begins()
					w.holds2(d)
				}
			})
			return err
		})
	}
	w.say(d.stormDevice, "command %d (live %v, results %v) begins: %v", c.n, c.live, c.results, err)
	w.met["commands"]++
	if err == nil {
		w.makes(d, c)
	}
}

// holds2 says anew in which folders commands keep their files.
func (w *dataStorm) holds2(d *dataDevice) {
	var held []string
	for _, c := range d.cmds {
		if !c.live {
			held = append(held, "shop")
		}
	}
	d.setHeld(held)
}

func (w *dataStorm) makes(d *dataDevice, c *dataCommand) {
	d.does(func() {
		d.tick()
		for range 1 + w.rnd.Intn(3) {
			if w.rnd.Intn(3) == 0 {
				db := dataDBs[2*w.rnd.Intn(2)]
				was := d.open[db] != nil
				if p := w.opens(d, db); p != nil {
					w.writes(d, p)
					if !was && w.rnd.Intn(3) > 0 {
						w.closes(d, db, w.rnd.Intn(5) == 0)
					}
				}
				continue
			}
			w.file(d, fmt.Sprint("command ", c.n))
		}
	})
}

// file writes a result, as a command does, or a person who edits one.
func (w *dataStorm) file(d *dataDevice, who string) {
	p := dataFiles[w.rnd.Intn(len(dataFiles))]
	was, _ := d.read(p)
	w.replaces(was)
	text := w.token("t") + " "
	switch baseOf(p) {
	case "key.txt":
		text += "KEY "
	case "big.bin":
		if w.rnd.Intn(4) == 0 {
			text += strings.Repeat("x", dataMost)
		} else {
			text += strings.Repeat("y", 70<<10)
		}
	}
	text += strings.Repeat("z", w.n)
	d.write(p, text)
	w.wrote(text)
	w.say(d.stormDevice, "%s writes %s = %.6s over %.6q", who, p, text, was)
}

func (w *dataStorm) stops(d *dataDevice, c *dataCommand, killed bool) {
	d.cmds = slices.DeleteFunc(d.cmds, func(o *dataCommand) bool { return o == c })
	if killed {
		for db := range maps.Clone(d.open) {
			if strings.HasPrefix(db, "shop/") && w.rnd.Intn(2) == 0 {
				w.closes(d, db, true)
			}
		}
	}
	d.runs.Add(-1)
	w.holds2(d)
	d.sends = append(d.sends, &dataSend{c.n, c.results, contract.ResultsEnd{At: d.clk.Now().UnixMilli(), Bad: killed, On: len(d.cmds) > 0}})
	w.say(d.stormDevice, "command %d ends (killed %v)", c.n, killed)
}

// shut: the whole machine is switched off. Its programs and its commands end as they are.
func (w *dataStorm) shut(d *dataDevice) {
	for db := range maps.Clone(d.open) {
		w.closes(d, db, true)
	}
	d.stop()
	for _, c := range slices.Clone(d.cmds) {
		w.stops(d, c, true)
	}
	w.met["machines shut"]++
	w.say(d.stormDevice, "the machine is shut")
}

// sendsNow does what the end of a command does: the flush, and the results until nothing waits.
func (w *dataStorm) sendsNow(d *dataDevice, limit time.Duration) {
	if !d.up() {
		return
	}
	for _, s := range slices.Clone(d.sends) {
		s.end.On = d.runs.Load() > 0
		var said contract.SentResults
		err := d.run(limit, func(ctx context.Context) (err error) {
			said, err = d.s.SendResults(ctx, d.ns, s.paths, s.end)
			return err
		})
		var stays []string
		for _, f := range said.Stays {
			stays = append(stays, f.Path+":"+string(f.Why))
		}
		w.say(d.stormDevice, "results of %d %v: %d files, waits %v, stay %v, %v", s.n, s.paths, said.Files, said.Waits, stays, err)
		if err != nil || said.Waits {
			continue
		}
		d.sends = slices.DeleteFunc(d.sends, func(o *dataSend) bool { return o == s })
		w.met["results sent"] += int(said.Files)
		if !w.conc {
			w.says(d, s, said)
		}
	}
}

// says holds what SendResults said against the disk and the hub: each file is there, as it is here, or named.
func (w *dataStorm) says(d *dataDevice, s *dataSend, said contract.SentResults) {
	if !strings.Contains(d.stormDevice.tree()["shop/.gitignore"], "outputs/") {
		return // no rule here yet: its files go as ever, and no answer counts them
	}
	named := map[string]bool{}
	for _, f := range said.Stays {
		named[f.Path] = true
	}
	for p, text := range d.stormDevice.tree() {
		if strings.HasSuffix(p, "/") || !underAny(p, s.paths) || named[p] || strings.Contains(p, tmpPrefix) {
			continue
		}
		if db, part := dbOf(p); part != dbMain && d.exists(db) {
			continue
		}
		if !strings.HasPrefix(p, "shop/outputs/") && !strings.HasSuffix(p, ".pt") {
			continue // it goes as ever
		}
		en, there := w.c.entry(p)
		if !there || w.text(en.Chunks) != text {
			w.problem("SAID", "%s says that the results of %d are sent, and the hub has %s otherwise (there %v, here %q)", d.name, s.n, p, there, inShort(text))
		}
	}
}

func inShort(text string) string {
	if strings.HasPrefix(text, "SQLite") {
		return "a database"
	}
	return fmt.Sprintf("%.8s", text)
}

// ---- looks ----

func (d *dataDevice) dirs() []string {
	return []string{d.root, filepath.Join(d.keptDir(), "files")}
}

// rowsOfAll are the transactions in databases that open, by device, in the folder and in kept/files.
func (w *dataStorm) look(d *dataDevice, dirs ...string) (rows map[string]bool, bad []string, moves bool) {
	rows = map[string]bool{}
	said := w.py.ask(map[string]any{"do": "look", "dirs": dirs})
	for _, x := range said.DBs {
		at, _ := filepath.Rel(filepath.Dir(d.root), x.At)
		if x.OK != "ok" {
			bad = append(bad, fmt.Sprintf("BROKEN: %s: %s: %.150s", d.name, at, x.OK))
			continue
		}
		for txn, n := range x.Txns {
			if n[0] != n[1] {
				bad = append(bad, fmt.Sprintf("HALF: %s: %s has %d of the %d rows of %s", d.name, at, n[0], n[1], txn))
				continue
			}
			rows[txn] = true
		}
	}
	for _, p := range said.Lone {
		if d.up() && strings.HasPrefix(p, d.root) { // one that was killed in the delete of both does the rest at its next start
			bad = append(bad, fmt.Sprintf("ALONE: %s has a -wal without its database: %s", d.name, filepath.Base(p)))
		}
	}
	return rows, bad, said.Moves
}

func (w *dataStorm) watches(when string) {
	w.looks(when)
	check := func() (out []string) {
		has := map[string]bool{}
		for _, d := range w.all {
			rows, bad, moves := w.look(d, d.dirs()...)
			if moves {
				return []string{"MOVING: " + d.name}
			}
			maps.Copy(has, rows)
			out = append(out, bad...)
		}
		w.sqlMu.Lock()
		defer w.sqlMu.Unlock()
		for _, txn := range slices.Sorted(maps.Keys(w.sql)) {
			if !has[txn] && !w.gone[txn] {
				out = append(out, fmt.Sprintf("LOST: the rows of %s are in no database that opens", txn))
			}
		}
		return out
	}
	wrong := check()
	for end := time.Now().Add(3 * time.Second); len(wrong) > 0 && time.Now().Before(end); wrong = check() {
		time.Sleep(20 * time.Millisecond)
	}
	for _, text := range wrong {
		kind, rest, _ := strings.Cut(text, ": ")
		w.problem(kind, "%s (%s)", rest, when)
	}
}

// ---- the steps ----

func (w *dataStorm) step(i int) {
	d := w.all[w.rnd.Intn(len(w.all))]
	w.even()
	switch x := w.rnd.Intn(100); {
	case x < 7:
		w.person(d.signedDevice)
	case x < 32:
		w.sqlite(d)
	case x < 44:
		w.command(d)
	case x < 47: // a person edits or deletes a result
		d.does(func() {
			d.tick()
			if p := dataFiles[w.rnd.Intn(len(dataFiles))]; w.rnd.Intn(2) == 0 && d.exists(p) {
				was, _ := d.read(p)
				w.replaces(was)
				_ = os.Remove(d.abs(p))
				w.say(d.stormDevice, "a person deletes %s (%.6s)", p, was)
			} else {
				w.file(d, "a person")
			}
		})
	case x < 50:
		d.store.set(0.05, true)
		w.say(d.stormDevice, "goes offline")
	case x < 55:
		d.store.set(0.05, false)
		w.say(d.stormDevice, "comes back")
	case x < 57:
		w.shut(d)
	case x < 59:
		w.day.Store(!w.day.Load())
		w.say(d.stormDevice, "and all: the day of the hub is used up: %v", w.day.Load())
	case x < 61:
		if w.rnd.Intn(2) == 0 {
			none := int64(0)
			w.c.base.SetRoom(&none, &none)
			w.say(d.stormDevice, "and all: the hub is full")
		} else {
			w.c.base.SetRoom(nil, nil)
			w.say(d.stormDevice, "and all: the hub has room")
		}
	case x < 63:
		n := int64([]int{-1, -1, 3000, 0}[w.rnd.Intn(4)])
		d.free.Store(n)
		w.say(d.stormDevice, "its disk has %d free", n)
	case x < 65:
		if w.kind == 1 || w.kind == 3 {
			w.days = append(w.days, w.c.base.Copy())
			w.say(d.stormDevice, "a copy of the hub is made at %d", w.c.base.Head(testNS))
		}
	case x < 68:
		if w.kind == 1 || w.kind == 3 {
			w.goesBack()
		}
	case x < 72 && i > 10 && (w.kind == 2 || w.kind == 3):
		w.leaves()
	case x < 73 && len(w.all) < 4 && w.box != nil && w.rnd.Intn(3) == 0:
		g := w.comes("Gamma", 5)
		w.boots(g)
		w.say(g.stormDevice, "comes")
	case x < 75 && w.kind == 3 && !d.up():
		w.sets(d.signedDevice, w.wrongBy())
	default:
		w.syncs(d)
	}
	w.watches(fmt.Sprint("after step ", i))
}

// leaves takes the server off the list, with all that it has and did not send.
func (w *dataStorm) leaves() {
	if w.box == nil {
		return
	}
	box := w.by[w.box]
	if w.rnd.Intn(2) == 0 {
		w.shut(box)
	}
	for db := range maps.Clone(box.open) {
		w.closes(box, db, true)
	}
	mine, _, _ := w.look(box, box.dirs()...)
	w.takesOff()
	w.all = slices.DeleteFunc(w.all, func(d *dataDevice) bool { return d == box })
	has, inFolder := map[string]bool{}, map[string]bool{}
	for _, d := range w.all {
		rows, _, _ := w.look(d, d.dirs()...)
		maps.Copy(has, rows)
		rows, _, _ = w.look(d, d.root)
		maps.Copy(inFolder, rows)
	}
	for txn := range mine {
		if !has[txn] {
			w.gone[txn] = true
		}
		w.side[txn] = !inFolder[txn]
	}
}

// beside: programs go on while the file sync works.
func (w *dataStorm) beside(d *dataDevice, stop chan struct{}) (wait func()) {
	done := make(chan struct{})
	rnd := rand.New(rand.NewSource(w.rnd.Int63()))
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Duration(1+rnd.Intn(12)) * time.Millisecond):
			}
			db := dataDBs[rnd.Intn(len(dataDBs))]
			if p := d.open[db]; p == nil {
				if p = w.opens(d, db); p != nil {
					w.writes(d, p)
				}
			} else if rnd.Intn(3) > 0 {
				w.writes(d, p)
			} else {
				w.closes(d, db, rnd.Intn(5) == 0)
			}
			d.tell(db, true)
			d.tell(walOf(db), true)
		}
	}()
	return func() { <-done }
}

// syncs has the file sync of d work for a while. It can be killed in it.
func (w *dataStorm) syncs(d *dataDevice) {
	rnd, kill := w.rnd, 0
	if rnd.Intn(6) == 0 {
		kill = 1 + rnd.Intn(8)
		d.killAt(kill)
	}
	if !d.up() {
		if kill == 0 && rnd.Intn(3) == 0 {
			return
		}
		w.say(d.stormDevice, "starts")
		w.boots(d)
	}
	still := ""
	if len(d.commandsIn()) > 0 {
		still = d.lies2()
	}
	what := rnd.Intn(7)
	turns, by := 1+rnd.Intn(5), []time.Duration{11 * time.Minute, 90 * time.Minute, 7 * time.Hour, 26 * time.Hour}[rnd.Intn(4)]
	seed := rnd.Int63()
	var stop chan struct{}
	wait := func() {}
	if w.conc && rnd.Intn(2) == 0 {
		stop = make(chan struct{})
		wait = w.beside(d, stop)
		still = ""
	}
	var said string
	switch what {
	case 0:
		said = fmt.Sprintf("flush: %v", d.run(2*time.Second, d.flush))
	case 1, 2:
		said = fmt.Sprintf("pull: %v", d.run(2*time.Second, d.pull))
	case 3:
		said = fmt.Sprintf("time passes: %v", d.passes(turns, rand.New(rand.NewSource(seed))))
	case 4:
		if len(d.sends) > 0 {
			w.sendsNow(d, 2*time.Second)
			said = "sends results"
			break
		}
		fallthrough
	default:
		d.clk.Advance(by)
		said = fmt.Sprintf("%v pass: %v", by, d.passes(2, rand.New(rand.NewSource(seed))))
	}
	if stop != nil {
		close(stop)
		wait()
		w.met["programs beside the sync"]++
	}
	w.say(d.stormDevice, "%s", said)
	if still != "" && len(d.commandsIn()) > 0 {
		if now := d.lies2(); now != still {
			w.problem("HELD", "%s changes the project under a command:\n%s\nthen\n%s", d.name, still, now)
		}
	}
	switch {
	case kill > 0 && d.disarm():
		w.dies(d.signedDevice)
		w.say(d.stormDevice, "is killed at save %d", kill)
		w.met["kills"]++
	case kill > 0 || rnd.Intn(8) == 0:
		d.stop()
		w.say(d.stormDevice, "stops")
	}
}

// lies2 is how the files of the project lie on the disk of d.
func (d *dataDevice) lies2() string {
	var out []string
	_ = filepath.WalkDir(d.abs("shop"), func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if st, err := os.Lstat(p); err == nil {
				rel, _ := filepath.Rel(d.root, p)
				out = append(out, fmt.Sprintf("%s %d %d", rel, st.Size(), st.ModTime().UnixNano()))
			}
		}
		return nil
	})
	return strings.Join(out, "\n")
}

func (w *dataStorm) lives() {
	for i := range 20 + w.rnd.Intn(41) {
		if w.step(i); len(w.problems) > 0 {
			return
		}
	}
	w.say(w.all[0].stormDevice, "and all others: every program ends, and all heal")
	w.day.Store(false)
	w.c.base.SetRoom(nil, nil)
	for _, d := range w.all {
		d.free.Store(-1)
		d.does(func() {
			for db := range maps.Clone(d.open) {
				w.closes(d, db, false)
			}
			for _, c := range slices.Clone(d.cmds) {
				w.stops(d, c, false)
			}
		})
		d.store.set(0, false)
		if !d.up() {
			w.boots(d)
		}
	}
	round := func() {
		for _, d := range w.all {
			d.clk.Advance(7 * time.Hour)
			w.even()
			for what, err := range map[string]error{"time": d.passes(3, w.rnd), "scan": d.run(time.Minute, func(ctx context.Context) error { return d.s.Rescan(ctx, d.ns) }),
				"flush": d.run(time.Minute, d.flush), "pull": d.run(time.Minute, d.pull)} {
				if err != nil {
					w.say(d.stormDevice, "healed, %s: %v", what, err)
				}
			}
			w.sendsNow(d, time.Minute)
			w.mends(d)
		}
		w.watches("when all heal")
	}
	sent := func() (n int64) {
		for _, d := range w.all {
			n += d.st.uploaded()
		}
		return n
	}
	calm := 0
	for i := 0; i < 16 && calm < 2; i++ {
		head := w.c.base.Head(testNS)
		if round(); w.c.base.Head(testNS) == head && w.wrongNow() == nil {
			calm++
		} else {
			calm = 0
		}
	}
	if wrong := w.wrongNow(); wrong != nil {
		w.problems = append(w.problems, wrong...)
		return
	}
	at, up := w.c.base.Head(testNS), sent()
	for range 3 {
		round()
	}
	if now := w.c.base.Head(testNS); now != at || sent() != up {
		w.problem("MOVES", "a commit follows when all is done (%d, then %d; %d bytes more)", at, now, sent()-up)
	}
	neu := w.comes("Neu", 9)
	neu.store.set(0, false)
	w.boots(neu)
	for range 3 {
		round()
	}
	w.problems = append(w.problems, w.wrongNow()...)
}

// mends opens and closes a database whose program was killed in the middle of a change, as the next program does.
func (w *dataStorm) mends(d *dataDevice) {
	for _, db := range dataDBs {
		if text, _ := d.read(db + "-journal"); strings.HasPrefix(text, dbJournalMagic) {
			d.does(func() {
				d.tick()
				if w.opens(d, db) != nil {
					w.closes(d, db, false)
				}
			})
			d.tell(db, true)
		}
	}
}

// ---- the end ----

func (w *dataStorm) wrongNow() (out []string) {
	hub := map[string]contract.Entry{}
	for _, p := range w.c.remotePaths("") {
		hub[p] = w.c.mustEntry(p)
	}
	inOutputs := func(p string) bool {
		return p == "shop/outputs" || strings.HasPrefix(p, "shop/outputs/") || strings.HasSuffix(p, ".pt")
	}
	// what the hub has as results, each database whole by itself
	at := w.t.TempDir()
	type res struct {
		p    string
		rows map[string]bool
		ts   []string
	}
	var results []res
	for p, en := range hub {
		if !en.Result || en.Kind != contract.EntryFile {
			continue
		}
		text := w.text(en.Chunks)
		r := res{p: p, rows: map[string]bool{}}
		if strings.HasPrefix(text, "SQLite") {
			_ = os.RemoveAll(filepath.Join(at, "x"))
			_ = os.MkdirAll(filepath.Join(at, "x"), 0o755)
			if err := os.WriteFile(filepath.Join(at, "x", "r.db"), []byte(text), 0o644); err != nil {
				w.t.Fatal(err)
			}
			rows, bad, _ := w.look(w.all[0], filepath.Join(at, "x"))
			for _, b := range bad {
				out = append(out, "AT THE HUB: "+p+": "+b)
			}
			r.rows = rows
		} else {
			r.ts = tokens(text)
		}
		results = append(results, r)
	}
	for _, d := range w.all {
		tree := d.tree()
		rows, _, _ := w.look(d, d.root)
		said := w.py.ask(map[string]any{"do": "look", "dirs": []string{d.root}})
		emptied := map[string]bool{}
		for _, x := range said.DBs {
			if rel, err := filepath.Rel(d.root, x.At); err == nil && maps.Equal(x.Txns, x.Alone) {
				emptied[filepath.ToSlash(rel)] = true
			}
		}
		w.sqlMu.Lock()
		for _, txn := range slices.Sorted(maps.Keys(w.sql)) {
			if rows[txn] || w.gone[txn] || w.side[txn] {
				continue
			}
			kept, other := false, false
			for _, o := range w.all {
				r, _, _ := w.look(o, filepath.Join(o.keptDir(), "files"))
				kept = kept || r[txn]
				r, _, _ = w.look(o, o.root)
				other = other || r[txn]
			}
			switch {
			case other && w.inResultsOnly(txn):
				w.met["rows of a result database on its machine only"]++
			case other || !kept || w.kind == 0:
				out = append(out, fmt.Sprintf("ROWS: %s has the rows of %s in no database of the folder (another one has it: %v, kept: %v)", d.name, txn, other, kept))
			default:
				w.met["rows that only kept/files has"]++
			}
		}
		w.sqlMu.Unlock()
		for _, p := range slices.Sorted(maps.Keys(tree)) {
			q := strings.TrimSuffix(p, "/")
			if inOutputs(q) || strings.HasSuffix(q, "-journal") {
				continue
			}
			if db, is := strings.CutSuffix(p, "-wal"); is && emptied[db] {
				continue
			}
			if en, there := hub[q]; !there {
				out = append(out, fmt.Sprintf("SIDES: %s has %s, which the hub has not", d.name, p))
			} else if en.Kind == contract.EntryFile && w.text(en.Chunks) != tree[p] {
				out = append(out, fmt.Sprintf("SIDES: %s has %s with %s, the hub with %s", d.name, p, inShort(tree[p]), inShort(w.text(en.Chunks))))
			}
		}
		for p, en := range hub {
			if inOutputs(p) {
				continue
			}
			if db, is := strings.CutSuffix(p, "-wal"); is && (!hub[db].Wal || emptied[db]) {
				continue
			}
			q := p
			if en.Kind == contract.EntryDir {
				q += "/"
			}
			if _, here := tree[q]; !here && !d.excused(p, w.signer(p)) {
				out = append(out, fmt.Sprintf("SIDES: %s has no %s, which the hub has of %s", d.name, p, cmp.Or(w.signer(p), "nobody")))
			}
		}
		raw := d.holds(d.root)
		for _, r := range results {
			miss := false
			for _, k := range r.ts {
				miss = miss || !raw[k] && !w.over[k]
			}
			for txn := range r.rows {
				miss = miss || !rows[txn] && !w.gone[txn]
			}
			if !miss {
				continue
			}
			if in := d.s.ResultsIn(d.ns, []string{r.p}, false); in.Count > 0 && in.Rule != "" {
				w.met["results named: "+in.Rule]++
			} else if d.excused(r.p, w.signer(r.p)) {
				w.met["results excused"]++
			} else {
				out = append(out, fmt.Sprintf("RESULT: %s has no %s of %s, and says %+v", d.name, r.p, w.signer(r.p), in))
			}
		}
		for _, s := range d.sends {
			out = append(out, fmt.Sprintf("SENDS: %s still has to send the results of %d %v", d.name, s.n, s.paths))
		}
		for _, warn := range d.warned() {
			out = append(out, fmt.Sprintf("WAITS: %s says %s", d.name, warn))
		}
		wait := d.waits()
		for end := time.Now().Add(3 * time.Second); wait != "" && time.Now().Before(end); wait = d.waits() {
			time.Sleep(20 * time.Millisecond)
			d.clk.Advance(100 * time.Millisecond) // a look at everything asks for some paths once more, and that is due at once
			_ = d.run(time.Minute, func(ctx context.Context) error {
				return d.s.engine(d.ns).call(ctx, func(context.Context) error { return nil })
			})
		}
		if wait != "" {
			out = append(out, fmt.Sprintf("BUSY: %s says %.300s; %s; %s", d.name, wait, d.inside2(), d.begins2()))
		}
	}
	if n := len(hub); n > 90 {
		out = append(out, fmt.Sprintf("MANY: the hub has %d paths", n))
	}
	return out
}

// begins2 tries to begin a command that keeps its project, as a start does, again and again.
func (d *dataDevice) begins2() string {
	var err error
	for range 12 {
		began := false
		err = d.run(time.Second, func(ctx context.Context) error {
			_, err := d.s.Hold(ctx, d.ns, "shop", 0, func() { began = true })
			return err
		})
		if began {
			return "a command in shop begins"
		}
		_ = d.run(2*time.Second, d.pull)
	}
	return fmt.Sprintf("a command in shop never begins: %v", err)
}

// inside2 is what the engine of d has on its lists.
func (d *dataDevice) inside2() (text string) {
	d.does(func() {
		e := d.s.engine(d.ns)
		text = fmt.Sprintf("refetch %v, deferred %v, to land %v, half %v, dirty %v", e.refetch, slices.Collect(maps.Keys(e.deferred)), e.toLand, e.meta.HalfDBs, e.dirty)
		for db, w := range e.dbs.waits {
			text += fmt.Sprintf(", %s waits %+v", db, w)
		}
		e.mu.Lock()
		text += fmt.Sprintf(", head %d, known %d, applied %d, to come %d, wait down %d", e.head, e.known, e.applied, e.st.toCome, e.st.waitDown)
		e.mu.Unlock()
	})
	return text
}

// inResultsOnly reports whether the rows lie in databases below outputs/ alone: a database there goes home only when a command named it.
func (w *dataStorm) inResultsOnly(txn string) bool {
	for _, d := range w.all {
		said := w.py.ask(map[string]any{"do": "look", "dirs": []string{d.root}})
		for _, x := range said.DBs {
			if _, has := x.Txns[txn]; has && !strings.Contains(x.At, "/shop/outputs/") {
				return false
			}
		}
	}
	return true
}

// stands is how all is, for a failure.
func (w *dataStorm) stands() (out []string) {
	for _, p := range w.c.remotePaths("") {
		if en := w.c.mustEntry(p); en.Kind == contract.EntryFile && en.Signed != nil && !strings.HasPrefix(p, "keep-") {
			out = append(out, fmt.Sprintf("the hub: %s %s, version %d of %s, stamp %d on %d, wal %v result %v", p, inShort(w.text(en.Chunks)), en.Version, en.Signed.By, en.Signed.Stamp, en.Signed.Before, en.Wal, en.Result))
		}
	}
	for _, d := range w.all {
		said := w.py.ask(map[string]any{"do": "look", "dirs": d.dirs()})
		for _, x := range said.DBs {
			at, _ := filepath.Rel(filepath.Dir(d.root), x.At)
			out = append(out, fmt.Sprintf("%s: %s %s wal %v journal %v: %v", d.name, at, x.OK, x.Wal, x.Journal, slices.Sorted(maps.Keys(x.Txns))))
		}
		for _, dir := range d.dirs() {
			_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
				if err == nil && e.Type().IsRegular() && !strings.HasPrefix(e.Name(), "keep-") {
					b, _ := os.ReadFile(p)
					at, _ := filepath.Rel(filepath.Dir(dir), p)
					if !strings.HasPrefix(string(b), "SQLite") {
						out = append(out, fmt.Sprintf("%s: %s %d bytes %.8q", d.name, at, len(b), b))
					}
				}
				return nil
			})
		}
		if d.up() {
			d.does(func() {
				for _, p := range []string{"shop/app.db", "shop/app.db-wal", "b.db", "b.db-wal", "shop/outputs/m.db", "shop/outputs/o.txt"} {
					k, _ := d.s.engine(d.ns).stamps.at(p)
					out = append(out, fmt.Sprintf("%s knows of %s: %d of %s, gone %v, saw %d", d.name, p, k.Stamp, k.By, k.Gone, k.Saw))
				}
			})
			out = append(out, fmt.Sprintf("%s says %s", d.name, d.waits()))
		}
	}
	return out
}
