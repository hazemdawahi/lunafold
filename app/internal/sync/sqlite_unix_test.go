//go:build !windows

package sync

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
)

// takeLock takes a lock as SQLite does.
func takeLock(f *os.File, start, n int64) error {
	l := syscall.Flock_t{Type: syscall.F_RDLCK, Whence: io.SeekStart, Start: start, Len: n}
	return syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &l)
}

func TestLockHeldOn(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	held := func(start, n int64) bool {
		t.Helper()
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		is, err := lockHeldOn(f, start, n)
		if err != nil {
			t.Fatal(err)
		}
		return is
	}
	if held(128, 1) {
		t.Fatal("held by nobody")
	}
	letGo := holdsLock(t, p, 128, 1)
	for range 3 { // a look takes no lock, and gives none back
		if !held(128, 1) || held(129, 1) || held(0x40000000, 512) {
			t.Fatal("the lock of another program is not seen where it is")
		}
	}
	letGo() // killed
	if held(128, 1) {
		t.Fatal("still held after the program was killed")
	}
}

// An app without a -wal holds no lock while it is idle: the system says that it has the database open, and then nothing takes
// its place. When nobody can say, it waits as well. The own change of such an app is whole and goes up.
func TestDBOpenWithoutALock(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.putDB("shop/app.db", "1", "")
	a.flush()
	r := newRig(t, c)
	var mu gosync.Mutex
	var open []contract.DataOpen
	var asked int
	var fail error
	set := func(err error, list ...contract.DataOpen) {
		mu.Lock()
		defer mu.Unlock()
		open, fail, asked = list, err, 0
	}
	root, err := filepath.EvalSymlinks(r.d.root)
	if err != nil {
		t.Fatal(err)
	}
	r.d.s.deps.InUse = func(context.Context, string) ([]contract.DataOpen, error) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		return open, fail
	}
	r.d.flush()
	rows := "1"
	for _, tc := range []struct {
		name  string
		err   error
		list  []contract.DataOpen
		waits bool
	}{
		{"open", nil, []contract.DataOpen{{Path: filepath.Join(root, "shop/app.db")}}, true},
		{"its journal is open", nil, []contract.DataOpen{{Path: filepath.Join(root, "shop/app.db-journal"), Writing: true}}, true},
		{"nobody can say", errors.New("no answer"), nil, true},
		{"another file, and a program that works in the folder", nil, []contract.DataOpen{{Path: filepath.Join(root, "shop/app.db.bak")}, {Path: filepath.Join(root, "shop"), Folder: true}}, false},
		{"a system that never says", contract.NewError(contract.CodeNotSupported, "no"), nil, false},
	} {
		set(tc.err, tc.list...)
		next := rows + ", " + tc.name
		a.putDB("shop/app.db", next, "")
		a.flush()
		r.hears()
		if tc.waits {
			r.advance(5*time.Minute, 5*time.Second)
			r.d.holdsDB("shop/app.db", rows, "")
			if got := r.d.dbWarnings(); !slices.Equal(got, []string{"shop/app.db"}) {
				t.Fatalf("%s: warnings %q", tc.name, got)
			}
			mu.Lock()
			if asked > 15 { // the tries, then once a minute
				t.Errorf("%s: the processes were looked through %d times in five minutes", tc.name, asked)
			}
			mu.Unlock()
			set(nil)
		}
		r.until(tc.name, 5*time.Second, 80*time.Second, func() bool { x, _ := r.d.read("shop/app.db"); return rowsOf(x) == next })
		r.settle()
		if got := r.d.dbWarnings(); len(got) != 0 {
			t.Fatalf("%s: warnings %q", tc.name, got)
		}
		rows = next
	}
	set(nil, contract.DataOpen{Path: filepath.Join(root, "shop/app.db"), Writing: true})
	r.d.putDB("shop/app.db", "own", "")
	r.e.notify([]string{"shop/app.db"}, false)
	r.until("the own change", time.Second, time.Minute, func() bool { return c.remoteContent("shop/app.db") == dbText("own") })
}

// A lock that cannot be asked, as on some network drives, and here because the -shm is a link: the system says who has the database
// open, and when it cannot say either, the version waits.
func TestDBLockNotAsked(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.putDB("app.db", "1", "")
	a.flush()
	r := newRetryRigIn(t, c, "Beta", contract.DeviceLaptop)
	root, err := filepath.EvalSymlinks(r.d.root)
	if err != nil {
		t.Fatal(err)
	}
	var says atomic.Pointer[func() ([]contract.DataOpen, error)]
	r.d.s.deps.InUse = func(context.Context, string) ([]contract.DataOpen, error) { return (*says.Load())() }
	set := func(err error, open ...contract.DataOpen) {
		fn := func() ([]contract.DataOpen, error) { return open, err }
		says.Store(&fn)
	}
	set(nil)
	r.d.flush()
	r.d.symlink("app.db-shm", "elsewhere")
	rows := "1"
	for _, tc := range []struct {
		name  string
		err   error
		open  []contract.DataOpen
		waits bool
	}{
		{"nobody has it open", nil, nil, false},
		{"a program has it open", nil, []contract.DataOpen{{Path: filepath.Join(root, "app.db")}}, true},
		{"nobody can say", errors.New("no answer"), nil, true},
		{"a system that never says", contract.NewError(contract.CodeNotSupported, "no"), nil, true},
	} {
		next := rows + ", " + tc.name
		set(tc.err, tc.open...)
		a.putDB("app.db", next, "")
		a.flush()
		r.hears()
		landed := func() bool { x, _ := r.d.read("app.db"); return rowsOf(x) == next }
		if r.advance(5*time.Second, time.Second); landed() == tc.waits {
			t.Fatalf("%s: landed %v", tc.name, landed())
		}
		set(nil)
		r.until(tc.name, time.Second, 2*time.Minute, landed)
		rows = next
	}
}

// With a real SQLite, the one of a Python on this computer: Apple's leaves an empty -wal behind, others delete it.

// dbProgram opens a database, says so, and does what the lines of its input say: "write <rows> <seconds between two>", "look",
// and the end of the input closes it. It says each row once SQLite took it.
const dbProgram = `
import os, sqlite3, sys, time
db, who, mode = sys.argv[1:]
con = sqlite3.connect(db, isolation_level=None, timeout=10)
con.execute("PRAGMA journal_mode=" + mode)
if who != "look":
    con.execute("CREATE TABLE IF NOT EXISTS item(id INTEGER PRIMARY KEY, who TEXT, n INTEGER, text TEXT)")
    con.execute("CREATE INDEX IF NOT EXISTS item_text ON item(text)")
con.execute("SELECT count(*) FROM item").fetchone()
print("open", flush=True)
n = 0
for line in iter(sys.stdin.readline, ""):
    count, pause = line.split()[1:]
    for _ in range(int(count)):
        con.execute("INSERT INTO item(who,n,text) VALUES(?,?,?)", (who, n, os.urandom(300).hex()))
        n += 1
        print("row", n, flush=True)
        time.sleep(float(pause))
    print("done", flush=True)
con.close()
`

// dbCheck says in one line of JSON whether the database is whole, and the rows of each program.
const dbCheck = `
import json, sqlite3, sys
out = {"integrity": "", "rows": {}}
try:
    con = sqlite3.connect(sys.argv[1], timeout=10)
    out["integrity"] = "; ".join(r[0] for r in con.execute("PRAGMA integrity_check").fetchmany(3))
    for who, n in con.execute("SELECT who, n FROM item"):
        out["rows"].setdefault(who, []).append(n)
except sqlite3.Error as e:
    out["integrity"] += " " + str(e)
print(json.dumps(out))
`

// pythons are the Pythons of this computer that have a SQLite, one for each version of it.
func pythons(t *testing.T) (list []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, name := range []string{"/usr/bin/python3", "/opt/homebrew/bin/python3", "/usr/local/bin/python3", "python3"} {
		exe, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		out, err := exec.Command(exe, "-I", "-c", "import sqlite3; print(sqlite3.connect(':memory:').execute('select sqlite_source_id()').fetchone()[0])").Output()
		if id := strings.TrimSpace(string(out)); err == nil && !seen[id] {
			seen[id] = true
			list = append(list, exe)
		}
	}
	if len(list) == 0 {
		t.Skip("no python3 with SQLite on this computer: nothing was tried with a real database")
	}
	return list
}

// app is a program that uses a database.
type app struct {
	t    *testing.T
	who  string
	cmd  *exec.Cmd
	in   io.WriteCloser
	gone chan struct{}
	said chan string
	mu   gosync.Mutex
	rows int // that SQLite took
	log  bytes.Buffer
}

func (l *live) app(d *device, who string) *app {
	l.t.Helper()
	p := &app{t: l.t, who: who, gone: make(chan struct{}), said: make(chan string, 100)}
	p.cmd = exec.Command(l.python, "-I", "-u", "-c", dbProgram, d.abs("shop/app.db"), who, l.mode)
	p.cmd.Stderr = &p.log
	in, err := p.cmd.StdinPipe()
	out, err2 := p.cmd.StdoutPipe()
	if err := errors.Join(err, err2, p.cmd.Start()); err != nil {
		l.t.Fatal(err)
	}
	p.in = in
	go func() {
		for sc := bufio.NewScanner(out); sc.Scan(); {
			if n := 0; strings.HasPrefix(sc.Text(), "row ") {
				_, _ = fmt.Sscanf(sc.Text(), "row %d", &n)
				p.mu.Lock()
				p.rows = max(p.rows, n) // the last line of one that was killed may be cut
				p.mu.Unlock()
			} else {
				p.said <- sc.Text()
			}
		}
		_ = p.cmd.Wait()
		close(p.gone)
	}()
	l.t.Cleanup(func() { _ = p.cmd.Process.Kill(); <-p.gone })
	p.hears("open")
	return p
}

func (p *app) hears(want string) {
	p.t.Helper()
	select {
	case got := <-p.said:
		if got != want {
			p.t.Fatalf("the program of %s says %q", p.who, got)
		}
	case <-p.gone:
		p.t.Fatalf("the program of %s ended: %s", p.who, p.log.String())
	case <-time.After(5 * time.Minute):
		p.t.Fatalf("the program of %s says nothing", p.who)
	}
}

func (p *app) begin(rows int, pause float64) {
	p.t.Helper()
	if _, err := fmt.Fprintf(p.in, "write %d %g\n", rows, pause); err != nil {
		p.t.Fatal(err)
	}
}

func (p *app) write(rows int, pause float64) { p.t.Helper(); p.begin(rows, pause); p.hears("done") }

func (p *app) wrote() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rows
}

// ends closes the program as a person does, or with a signal in the middle of its work.
func (p *app) ends(sig os.Signal) {
	p.t.Helper()
	if sig == nil {
		_ = p.in.Close()
	} else if err := p.cmd.Process.Signal(sig); err != nil {
		p.t.Fatal(err)
	}
	select {
	case <-p.gone:
	case <-time.After(time.Minute):
		p.t.Fatalf("the program of %s does not end", p.who)
	}
}

// live are two computers with a project whose database a real SQLite writes. Their clock runs twenty times as fast.
type live struct {
	t            *testing.T
	c            *cluster
	a, b         *device
	python, mode string
}

// everySQLite runs fn with each SQLite of this computer, with a -wal and without one.
func everySQLite(t *testing.T, fn func(l *live)) {
	t.Parallel()
	for i, exe := range pythons(t) {
		for _, mode := range []string{"WAL", "DELETE"} {
			t.Run(fmt.Sprintf("SQLite %d %s", i, mode), func(t *testing.T) {
				t.Parallel()
				l := &live{t: t, c: newCluster(t), python: exe, mode: mode}
				clk := fakes.NewClock(time.Now())
				l.a = l.c.device("Alpha", contract.DeviceLaptop, withClock(clk), withFiles(map[string]string{"shop/main.py": "print()"}))
				l.b = l.c.device("Beta", contract.DeviceLaptop, withClock(clk))
				l.a.s.deps.InUse, l.b.s.deps.InUse = inuse.Look(-1, -1), inuse.Look(-1, -1)
				l.a.flush()
				l.b.apply()
				l.runs(clk)
				before := l.app(l.a, "before")
				before.write(30, 0)
				before.ends(nil)
				l.level()
				fn(l)
			})
		}
	}
}

// runs moves the clock and does what the watcher and the router do: each device hears of a change on its disk and at the router.
func (l *live) runs(clk *fakes.Clock) {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		last := map[string]os.FileInfo{}
		var head int64
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			for _, d := range []*device{l.a, l.b} {
				var names []string
				for _, n := range []string{"app.db", "app.db-wal"} {
					st, _ := os.Lstat(d.abs("shop/" + n))
					was := last[d.name+n]
					if (st == nil) != (was == nil) || st != nil && (!os.SameFile(st, was) || st.Size() != was.Size() || !st.ModTime().Equal(was.ModTime())) {
						names = append(names, "shop/"+n)
					}
					last[d.name+n] = st
				}
				if len(names) > 0 {
					d.s.engine(testNS).notify(names, false)
				}
			}
			if now := l.c.base.Head(testNS); now != head {
				head = now
				l.a.s.OnHead(testNS, now)
				l.b.s.OnHead(testNS, now)
			}
			clk.Advance(time.Second)
		}
	}()
	l.t.Cleanup(func() { close(stop); <-done })
}

// dbs are the databases of the project on d: app.db and its conflict copies.
func dbsOf(d *device) []string {
	return slices.DeleteFunc(d.names("shop"), func(n string) bool { return !strings.HasSuffix(n, ".db") || strings.HasPrefix(n, tmpPrefix) })
}

// level waits until both have the same files, with nothing on its way.
func (l *live) level() {
	l.t.Helper()
	state := func(d *device) (string, bool) {
		s := ""
		for _, n := range dbsOf(d) {
			x, _ := d.read("shop/" + n)
			wal, _ := d.read("shop/" + n + "-wal")
			s += fmt.Sprintf("%s %x %x\n", n, contract.SHA256Hex([]byte(x)), contract.SHA256Hex([]byte(wal)))
		}
		return s, len(d.s.PendingPaths(testNS)) == 0 && len(d.dbWarnings()) == 0
	}
	was, since := "", time.Now()
	for end := time.Now().Add(90 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		sa, okA := state(l.a)
		sb, okB := state(l.b)
		if !okA || !okB || sa != sb || sa != was {
			was, since = sa, time.Now()
		}
		if time.Since(since) > 2*time.Second { // forty seconds of theirs
			return
		}
		if time.Now().After(end) {
			l.t.Fatalf("not level: %q %q, waiting %q %q, warnings %q %q", l.a.names("shop"), l.b.names("shop"),
				l.a.s.PendingPaths(testNS), l.b.s.PendingPaths(testNS), l.a.dbWarnings(), l.b.dbWarnings())
		}
	}
}

// look opens a copy of the database n of d, whole or the test fails, and returns its rows.
func (l *live) look(d *device, n string) map[string][]int {
	l.t.Helper()
	at := filepath.Join(l.t.TempDir(), "look.db")
	stats := func() (s [2]os.FileInfo) {
		s[0], _ = os.Stat(d.abs("shop/" + n))
		s[1], _ = os.Stat(d.abs("shop/" + n + "-wal"))
		return s
	}
	same := func(a, b os.FileInfo) bool {
		return a == nil && b == nil || a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
	}
	for try := 0; ; try++ { // files of one moment
		was := stats()
		x, ok := d.read("shop/" + n)
		wal, okW := d.read("shop/" + n + "-wal")
		if now := stats(); ok && same(was[0], now[0]) && same(was[1], now[1]) {
			_ = os.Remove(at + "-wal")
			if err := os.WriteFile(at, []byte(x), 0o644); err != nil {
				l.t.Fatal(err)
			}
			if okW {
				if err := os.WriteFile(at+"-wal", []byte(wal), 0o644); err != nil {
					l.t.Fatal(err)
				}
			}
			break
		}
		if try == 100 {
			l.t.Fatalf("%s of %s never stands still", n, d.name)
		}
		time.Sleep(10 * time.Millisecond)
	}
	out, err := exec.Command(l.python, "-I", "-c", dbCheck, at).Output()
	var got struct {
		Integrity string
		Rows      map[string][]int
	}
	if err := errors.Join(err, json.Unmarshal(out, &got)); err != nil {
		l.t.Fatal(err)
	}
	if got.Integrity != "ok" {
		l.t.Fatalf("%s: %s is broken: %s (%q)", d.name, n, got.Integrity, d.names("shop"))
	}
	return got.Rows
}

// has checks, once both are level, that on each computer every row of the programs is in a database that opens.
func (l *live) has(apps ...*app) {
	l.t.Helper()
	l.level()
	for _, d := range []*device{l.a, l.b} {
		rows := map[string]map[int]bool{}
		for _, n := range dbsOf(d) {
			for who, list := range l.look(d, n) {
				if rows[who] == nil {
					rows[who] = map[int]bool{}
				}
				for _, row := range list {
					rows[who][row] = true
				}
			}
		}
		for _, p := range apps {
			for row := range p.wrote() {
				if !rows[p.who][row] {
					l.t.Fatalf("%s: row %d of the %d of %s is nowhere: %q", d.name, row, p.wrote(), p.who, d.names("shop"))
				}
			}
			if p.wrote() == 0 {
				l.t.Fatalf("the program of %s wrote nothing: %s", p.who, p.log.String())
			}
		}
		if got := len(rows["before"]); got != 30 {
			l.t.Fatalf("%s: %d of the first 30 rows", d.name, got)
		}
	}
}

// B only looks while A writes, and each time it finds a whole database.
func TestDBLook(t *testing.T) {
	everySQLite(t, func(l *live) {
		a := l.app(l.a, "A")
		a.begin(200, 0.02)
		for range 6 {
			time.Sleep(500 * time.Millisecond)
			l.look(l.b, "app.db")
			l.app(l.b, "look").ends(nil)
		}
		a.hears("done")
		a.ends(nil)
		l.has(a)
	})
}

// The app was left open on A, B uses it and closes it, and then A goes on in the app that still runs.
func TestDBIdle(t *testing.T) {
	everySQLite(t, func(l *live) {
		a := l.app(l.a, "A")
		b := l.app(l.b, "B")
		b.write(30, 0.01)
		b.ends(nil)
		time.Sleep(3 * time.Second)
		if l.mode == "DELETE" {
			if rows := l.look(l.a, "app.db"); len(rows["B"]) != 0 {
				t.Error("the database was replaced under a program that has it open")
			}
		}
		a.write(20, 0.01)
		a.ends(nil)
		l.has(a, b)
	})
}

// The same app runs on both at the same time.
func TestDBTwoMany(t *testing.T) {
	everySQLite(t, func(l *live) {
		a, b := l.app(l.a, "A"), l.app(l.b, "B")
		a.begin(100, 0.03)
		b.begin(20, 0.17)
		a.hears("done")
		b.hears("done")
		b.ends(nil)
		time.Sleep(time.Second)
		a.ends(nil)
		l.has(a, b)
	})
}

// B heard nothing for a while and wrote into its older copy, and the app of A still runs.
func TestDBStale(t *testing.T) {
	everySQLite(t, func(l *live) {
		l.b.st.mu.Lock()
		l.b.st.onAsk = routerDown
		l.b.st.mu.Unlock()
		a := l.app(l.a, "A")
		a.write(40, 0.02)
		b := l.app(l.b, "B")
		b.write(30, 0.01)
		b.ends(nil)
		l.b.st.mu.Lock()
		l.b.st.onAsk = nil
		l.b.st.mu.Unlock()
		a.write(40, 0.05)
		a.ends(nil)
		l.has(a, b)
	})
}

// The app is stopped in the middle of its work, with Ctrl-C or by the system: every row that SQLite took arrives. A change that
// was not finished stays here until the next program opens the database, as SQLite does it.
func TestDBCtrlC(t *testing.T) {
	everySQLite(t, func(l *live) {
		for _, sig := range []os.Signal{os.Interrupt, os.Kill} {
			a := l.app(l.a, "A "+sig.String())
			a.begin(100000, 0)
			for end := time.Now().Add(time.Minute); a.wrote() < 100 && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
			}
			a.ends(sig)
			if j, _ := l.a.read("shop/app.db-journal"); strings.HasPrefix(j, dbJournalMagic) {
				time.Sleep(time.Second) // half a change is in the file: it waits until a program takes that back
				l.look(l.b, "app.db")
				l.app(l.a, "look").ends(nil)
			}
			l.has(a)
			if got := dbsOf(l.b); len(got) != 1 {
				t.Fatalf("copies: %q", got)
			}
		}
	})
}

// A program writes rows, copies them from the -wal into the database, and is killed: the database changed alone, and the -wal stays.
const dbCheckpoint = `
import os, sqlite3, sys
con = sqlite3.connect(sys.argv[1], isolation_level=None, timeout=10)
con.execute("PRAGMA journal_mode=WAL")
con.execute("PRAGMA wal_autocheckpoint=0")
for n in range(20):
    con.execute("INSERT INTO item(who,n,text) VALUES(?,?,?)", ("checkpoint", n, "x" * 500))
    print("row", flush=True)
    sys.stdin.readline()
print("ready", flush=True)
sys.stdin.readline()
con.execute("PRAGMA wal_checkpoint(PASSIVE)")
os._exit(0)
`

// The hub shows Beta one half of what a real SQLite wrote: the new database with the -wal of before, or with none. Beta never opens anything but
// a whole database, and has every row once the hub shows both.
func TestSignedDBHalves(t *testing.T) {
	everySQLite(t, func(l *live) {
		if l.mode != "WAL" {
			l.t.Skip("it has no -wal")
		}
		grows := func(who string, rows int) *app { // it leaves its -wal
			p := l.app(l.a, who)
			p.write(rows, 0.005)
			p.ends(os.Kill)
			return p
		}
		first := grows("first", 20)
		l.has(first)
		rows := l.look(l.b, "app.db")
		apps := []*app{first}
		for i, at := range []shown{l.c.nowAt("shop/app.db-wal"), {}} {
			l.b.lie(func(s *lies) { s.instead["shop/app.db-wal"] = at })
			var open *app
			if i == 1 { // a program has it open there when both come
				open = l.app(l.b, "look")
			}
			was := l.c.mustEntry("shop/app.db").Signed.Stamp
			apps = append(apps, grows(fmt.Sprintf("more %d", i), 30))
			eventually(l.t, time.Minute, "Alpha sends it", func() bool { return l.c.mustEntry("shop/app.db").Signed.Stamp > was })
			time.Sleep(3 * time.Second) // a minute of theirs
			if got := l.look(l.b, "app.db"); len(got["first"]) != 20 || len(got["before"]) != 30 {
				l.t.Fatalf("Beta has %d of the first rows, and had %d", len(got["first"]), len(rows["first"]))
			}
			if n, there := l.c.entry("shop/app.db-wal"); there && n.Signed.Stamp != l.c.mustEntry("shop/app.db").Signed.Stamp {
				l.t.Error("the halves at the hub are not of one version")
			}
			l.b.truth()
			if open != nil {
				time.Sleep(time.Second)
				open.ends(nil)
			}
			eventually(l.t, 90*time.Second, "Beta goes on", func() bool { return len(l.b.halves()) == 0 })
			l.has(apps...)
		}
	})
}

// A database so large that it goes up by itself (alone.go). A program is killed and leaves its rows in the -wal, and the next one ends as
// it should: it puts them into the database and takes the -wal away. Each time Beta gets every row, and nothing stays here alone.
func TestDBOf70MBWhoseProgramEnds(t *testing.T) {
	everySQLite(t, func(l *live) {
		fill := `import os, sqlite3, sys
con = sqlite3.connect(sys.argv[1])
con.execute("CREATE TABLE filling(x BLOB)")
con.executemany("INSERT INTO filling VALUES(?)", ((os.urandom(1 << 20),) for _ in range(70)))
con.commit()
con.close()`
		if out, err := exec.Command(l.python, "-I", "-c", fill, l.a.abs("shop/app.db")).CombinedOutput(); err != nil {
			l.t.Fatalf("%v: %s", err, out)
		}
		if st, err := os.Stat(l.a.abs("shop/app.db")); err != nil || st.Size() < contract.DataMinBytes {
			l.t.Fatalf("the database is %d bytes, %v", st.Size(), err)
		}
		killed := l.app(l.a, "killed")
		killed.write(50, 0)
		killed.ends(os.Kill)
		l.has(killed)
		if _, there := l.c.entry("shop/app.db-wal"); there != (l.mode == "WAL") {
			l.t.Fatalf("the router has a -wal: %v", there)
		}
		ends := l.app(l.a, "ends")
		ends.write(50, 0)
		ends.ends(nil)
		l.has(killed, ends)
		if named := l.a.stays(); len(named) != 0 {
			l.t.Fatalf("Alpha names %+v", named)
		}
	})
}

// A checkpoint changes the database alone, and its -wal stays the one that belongs to it.
func TestSignedDBCheckpoint(t *testing.T) {
	everySQLite(t, func(l *live) {
		if l.mode != "WAL" {
			l.t.Skip("it has no -wal")
		}
		cmd := exec.Command(l.python, "-I", "-u", "-c", dbCheckpoint, l.a.abs("shop/app.db"))
		in, err := cmd.StdinPipe()
		out, err2 := cmd.StdoutPipe()
		if err := errors.Join(err, err2, cmd.Start()); err != nil {
			l.t.Fatal(err)
		}
		l.t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		sc := bufio.NewScanner(out)
		for sc.Scan() && sc.Text() != "ready" {
			_, _ = io.WriteString(in, "\n")
		}
		wal, _ := l.a.read("shop/app.db-wal")
		db, _ := l.a.read("shop/app.db")
		_, _ = io.WriteString(in, "\n")
		for sc.Scan() {
		}
		if now, _ := l.a.read("shop/app.db-wal"); now != wal || wal == "" {
			l.t.Fatalf("the -wal changed too: %d bytes, then %d", len(wal), len(now))
		}
		if now, _ := l.a.read("shop/app.db"); now == db {
			l.t.Fatal("the checkpoint changed nothing")
		}
		eventually(l.t, time.Minute, "Beta has the new database", func() bool { x, _ := l.b.read("shop/app.db"); y, _ := l.a.read("shop/app.db"); return x == y })
		l.level()
		for _, d := range []*device{l.a, l.b} {
			if got := l.look(d, "app.db")["checkpoint"]; len(got) != 20 {
				l.t.Errorf("%s has %d of 20 rows", d.name, len(got))
			}
			if n := d.halves(); len(n) != 0 {
				l.t.Errorf("%s says that %q wait", d.name, n)
			}
		}
		x, w := l.c.mustEntry("shop/app.db").Signed, l.c.mustEntry("shop/app.db-wal").Signed
		if x.Stamp != w.Stamp || x.By != w.By {
			l.t.Error("the halves are not signed together")
		}
	})
}

// A database that git tracks: after a commit on A, git on B finds nothing to say.
func TestDBInGit(t *testing.T) {
	everySQLite(t, func(l *live) {
		l.a.write("shop/.gitignore", "*.db-wal\n*.db-shm\n")
		l.a.gitIn("shop", "init", "-q", "-b", "main")
		l.a.gitIn("shop", "add", "-A")
		l.a.gitIn("shop", "commit", "-q", "-m", "first")
		a := l.app(l.a, "A")
		a.write(20, 0)
		a.ends(nil)
		l.a.gitIn("shop", "commit", "-q", "-a", "-m", "more rows")
		l.a.flush()
		l.b.apply()
		l.has(a)
		if got := l.b.gitIn("shop", "status", "--porcelain"); got != "" {
			t.Fatalf("git status on Beta:\n%s", got)
		}
	})
}
