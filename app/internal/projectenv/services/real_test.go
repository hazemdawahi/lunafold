//go:build !windows

package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// These tests run the real Postgres and Redis, in a container of their own only: they use fixed ports and kill every other
// program there. The container has Debian's postgresql, postgresql-17-pgvector and redis-server and a user 1000, and sets
// LUNAFOLD_TEST_SERVICES=1. Without that they are skipped.

func realMachine(t *testing.T) machine.Machine {
	if os.Getenv("LUNAFOLD_TEST_SERVICES") != "1" {
		t.Skip("needs the container with Postgres and Redis")
	}
	data := os.Getenv("LUNAFOLD_TEST_SERVICES_AT") // of the process that this test started
	if data == "" {
		var err error
		if data, err = os.MkdirTemp("/tmp", "s"); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(data, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { killAll(t); _ = os.RemoveAll(data) })
	}
	return machineAt(data)
}

func machineAt(data string) machine.Machine {
	uid := os.Getuid()
	if uid == 0 {
		uid = 1000
	}
	return machine.Machine{Data: data, User: uid, Now: time.Now,
		Run:  machine.Exec(uid, uid, []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/tmp", "LANG=xx_XX.UTF-8"}, filepath.Join(data, "logs")),
		Free: func(string) (int64, int64, error) { return 90e9, 100e9, nil }}
}

// killAll ends every program of the container but this one, its parents and the first, with no chance to clean up.
func killAll(t *testing.T) {
	keep := []int{1}
	for pid := os.Getpid(); pid > 1; {
		keep = append(keep, pid)
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			t.Fatal(err)
		}
		pid, _ = strconv.Atoi(strings.Fields(string(b[bytes.LastIndexByte(b, ')'):]))[2])
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		left := 0
		dirs, _ := filepath.Glob("/proc/[0-9]*")
		for _, d := range dirs {
			pid, _ := strconv.Atoi(filepath.Base(d))
			if line, _ := os.ReadFile(d + "/cmdline"); len(line) == 0 || slices.Contains(keep, pid) {
				continue // the first: it has ended, and nobody has waited for it yet
			}
			left++
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if left == 0 {
			return
		}
		if time.Now().After(end) {
			t.Fatal("programs are left")
		}
	}
}

func start(t *testing.T, m machine.Machine, root string, s needs.Service) Up {
	t.Helper()
	got, err := Start(context.Background(), m, root, s)
	if err != nil {
		log, _ := os.ReadFile(filepath.Join(m.Data, "services", fmt.Sprintf("%s-%d", s.Kind, s.Port), "log"))
		t.Fatalf("%v\n%s", err, log)
	}
	return got
}

// stop says whether a server was late. That happens on a busy disk, and then the second signal must have reached it.
func stop(t *testing.T, m machine.Machine) (late bool) {
	t.Helper()
	began := time.Now()
	err := Stop(context.Background(), m)
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("the stop took %v", took)
	}
	if err == nil {
		return false
	}
	for lives := true; lives; time.Sleep(20 * time.Millisecond) {
		lives = false
		dirs, _ := filepath.Glob("/proc/[0-9]*")
		for _, d := range dirs {
			b, _ := os.ReadFile(d + "/cmdline")
			lives = lives || bytes.Contains(b, []byte("-D\x00"+m.Data)) || bytes.HasPrefix(b, []byte("redis-server"))
		}
		if time.Since(began) > 20*time.Second {
			t.Fatal(err)
		}
	}
	t.Logf("%v; it ended after %v", err, time.Since(began))
	return true
}

// query is a program of the project: it has the address and nothing else.
func query(s needs.Service, sql string) (string, error) {
	c := exec.Command("psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-c", sql)
	c.Env = append(os.Environ(), "PGHOST=localhost", "PGPORT="+strconv.Itoa(s.Port), "PGUSER="+s.User, "PGDATABASE="+s.Database, "PGPASSWORD="+string(s.Password))
	out, err := c.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func mustQuery(t *testing.T, s needs.Service, sql, want string) {
	t.Helper()
	if got, err := query(s, sql); err != nil || got != want {
		t.Fatalf("%s: got %q %v, want %q", sql, got, err, want)
	}
}

func redis(t *testing.T, s needs.Service, want string, command ...string) {
	t.Helper()
	c := exec.Command("redis-cli", append([]string{"-h", "localhost", "-p", strconv.Itoa(s.Port), "-n", strconv.Itoa(index(s))}, command...)...)
	if s.Password != "" {
		c.Env = append(os.Environ(), "REDISCLI_AUTH="+string(s.Password))
	}
	if out, err := c.Output(); err != nil || strings.TrimSpace(string(out)) != want {
		t.Fatalf("%v: got %q %v, want %q", command, out, err, want)
	}
}

func pg(port int, user, password, database string) needs.Service {
	return needs.Service{Kind: needs.Postgres, Port: port, User: user, Password: needs.Secret(password), Database: database, From: "DATABASE_URL in .env"}
}

func TestRealTwoProjectsOnOnePort(t *testing.T) {
	m := realMachine(t)
	shop, blog := pg(5432, "app", "first", "shop"), pg(5432, "app", "second", "blog")
	a, b := t.TempDir(), t.TempDir()
	if got := start(t, m, a, shop); got.State != machine.Made || got.Notes != nil {
		t.Fatalf("%+v", got)
	}
	mustQuery(t, shop, "CREATE TABLE t (n int); INSERT INTO t VALUES (7); ALTER ROLE app SET work_mem = '5MB'", "")
	if got := start(t, m, b, blog); got.State != machine.Made || got.Notes != nil {
		t.Fatalf("%+v", got)
	}
	mustQuery(t, blog, "SELECT count(*) FROM pg_tables WHERE tablename = 't'", "0")
	mustQuery(t, blog, "SELECT rolsuper FROM pg_roles WHERE rolname = 'app'", "t")
	if got := start(t, m, a, shop); got.State != machine.There || got.Notes != nil {
		t.Fatalf("%+v", got)
	}
	mustQuery(t, shop, "SELECT n, current_setting('work_mem') FROM t", "7|5MB")
	mustQuery(t, shop, "SELECT to_tsvector('the running dogs')", "'dog':3 'run':2") // as in Docker's image
	if got := start(t, m, b, shop); len(got.Notes) != 1 || !strings.Contains(got.Notes[0], "has the same database") {
		t.Fatalf("%+v", got)
	}
	// A role that a project has made smaller stays so.
	mustQuery(t, blog, "CREATE ROLE small LOGIN", "")
	mustQuery(t, blog, "CREATE DATABASE small", "")
	small := pg(5432, "small", "", "small")
	if got := start(t, m, b, small); got.State != machine.There {
		t.Fatalf("%+v", got)
	}
	mustQuery(t, small, "SELECT rolsuper FROM pg_roles WHERE rolname = 'small'", "f")
	// No value of an address is in a log of this package.
	logs, _ := filepath.Glob(filepath.Join(m.Data, "logs", "*"))
	for _, l := range logs {
		b, _ := os.ReadFile(l)
		for _, value := range []string{"first", "second", "shop", "blog", "small"} {
			if bytes.Contains(b, []byte(value)) {
				t.Errorf("%s has %q", l, value)
			}
		}
	}
	if len(logs) == 0 {
		t.Error("no logs")
	}
}

func TestRealTwoPortsAndRedisListenOnLoopbackOnly(t *testing.T) {
	m := realMachine(t)
	one, two := pg(5432, "postgres", "x", "postgres"), pg(5450, "u", "y", "d")
	cache := needs.Service{Kind: needs.Redis, Port: 6379, Password: "z", Database: "0"}
	var all sync.WaitGroup
	for _, s := range []needs.Service{one, two, cache} {
		all.Go(func() {
			if got, err := Start(context.Background(), m, m.Data, s); err != nil || got.State != machine.Made {
				t.Errorf("%+v %v", got, err)
			}
		})
	}
	all.Wait()
	mustQuery(t, one, "SELECT 1", "1")
	mustQuery(t, two, "SELECT 1", "1")
	redis(t, cache, "PONG", "PING")
	seen := 0
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, _ := os.ReadFile(file)
		for l := range strings.Lines(string(b)) {
			f := strings.Fields(l)
			if f[3] != "0A" { // LISTEN
				continue
			}
			seen++
			if host, _, _ := strings.Cut(f[1], ":"); host != "0100007F" && host != "00000000000000000000000001000000" {
				t.Errorf("something listens on %s", f[1])
			}
		}
	}
	if seen < 3 {
		t.Errorf("%d listeners", seen)
	}
	if os.Getuid() == 0 {
		return // root of a container may not read the memory of others
	}
	time.Sleep(3 * time.Second)
	t.Logf("idle, all in kB of proportional memory: postgres %d (two servers), redis %d", memory(t, "postgres"), memory(t, "redis-server"))
}

func memory(t *testing.T, name string) (kb int) {
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, d := range dirs {
		if b, _ := os.ReadFile(d + "/comm"); strings.TrimSpace(string(b)) != name {
			continue
		}
		b, err := os.ReadFile(d + "/smaps_rollup")
		if err != nil {
			t.Fatal(err)
		}
		for l := range strings.Lines(string(b)) {
			if f := strings.Fields(l); f[0] == "Pss:" {
				n, _ := strconv.Atoi(f[1])
				kb += n
			}
		}
	}
	return kb
}

func TestRealOddNames(t *testing.T) {
	m := realMachine(t)
	for i, name := range []string{
		`it's "quoted"`, "with space ", "名前 ü 🙂", strings.Repeat("a", 63), strings.Repeat("é", 31) + "a", strings.Repeat("b", 70), `x"; DROP ROLE postgres; --`,
		`'); DROP TABLE t; \! touch /tmp/ran`, `back\slash`, "host=1.2.3.4 port=1", "postgres://other@1.2.3.4/x", "%I :user", "UPPER", "\\q",
	} {
		s := pg(5432, name, name, name)
		if got := start(t, m, m.Data, s); got.State != machine.Made {
			t.Fatalf("%q: %+v", name, got)
		}
		want := name[:min(len(name), 63)]
		mustQuery(t, s, "SELECT current_user || '|' || current_database()", strings.TrimSpace(want+"|"+want))
		if got := start(t, m, m.Data, s); got.State != machine.There {
			t.Fatalf("%q again: %+v", name, got)
		}
		cache := needs.Service{Kind: needs.Redis, Port: 6400 + i, Password: needs.Secret(name), Database: "20"}
		start(t, m, m.Data, cache)
		redis(t, cache, "OK", "SET", "a", "b")
		stop(t, m)
	}
	if _, err := os.Stat("/tmp/ran"); err == nil {
		t.Fatal("a name was run")
	}
	for _, name := range []string{"pg_mine", "a\x00b", "\xff", strings.Repeat("é", 63)} {
		if _, err := Start(context.Background(), m, m.Data, pg(5432, name, "", name)); err == nil || !strings.Contains(err.Error(), "does not take") {
			t.Errorf("%q: %v", name, err)
		}
	}
}

// A Lunafold that was killed can leave a psql behind that makes the same role.
func TestRealSomebodyMakesTheSameRole(t *testing.T) {
	m := realMachine(t)
	first, late := pg(5432, "app", "", "app"), pg(5432, "late", "", "late")
	start(t, m, m.Data, first)
	done := make(chan error)
	go func() {
		_, err := query(first, "BEGIN; CREATE ROLE late SUPERUSER LOGIN; SELECT pg_sleep(1); COMMIT")
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if got := start(t, m, m.Data, late); got.State != machine.Made {
		t.Fatalf("%+v", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mustQuery(t, late, "SELECT current_user", "late")
}

// TestRealChild is the process that another test kills in the middle.
func TestRealChild(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_SERVICES_AT") == "" {
		t.Skip("only for the test below")
	}
	m := realMachine(t)
	start(t, m, m.Data, pg(5432, "app", "", "app"))
	start(t, m, m.Data, needs.Service{Kind: needs.Redis, Port: 6379})
}

func TestRealKilledWhileItStarts(t *testing.T) {
	realMachine(t)
	app, cache := pg(5432, "app", "", "app"), needs.Service{Kind: needs.Redis, Port: 6379}
	made := 0
	for i := range 24 {
		data, err := os.MkdirTemp("/tmp", "k")
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(data, 0o755)
		m := machineAt(data)
		child := exec.Command(os.Args[0], "-test.run=^TestRealChild$")
		child.Env = append(os.Environ(), "LUNAFOLD_TEST_SERVICES_AT="+data)
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(i) * 60 * time.Millisecond)
		if i%2 == 0 { // only Lunafold is killed, and what it started goes on
			_ = child.Process.Kill()
		} else {
			killAll(t)
		}
		_ = child.Wait()
		if _, err := os.Stat(filepath.Join(data, "services/postgres-5432/data")); err == nil {
			made++
		}
		start(t, m, data, app)
		mustQuery(t, app, "CREATE TABLE t (n int); INSERT INTO t VALUES (1); SELECT n FROM t", "1")
		start(t, m, data, cache)
		redis(t, cache, "PONG", "PING")
		killAll(t)
		_ = os.RemoveAll(data)
	}
	t.Logf("in %d of 24 runs the data folder was whole when it was killed", made)
}

func TestRealKilledWhileItWrites(t *testing.T) {
	m := realMachine(t)
	app, cache := pg(5432, "app", "", "app"), needs.Service{Kind: needs.Redis, Port: 6379, Password: "p"}
	start(t, m, m.Data, app)
	mustQuery(t, app, "CREATE TABLE t (n int PRIMARY KEY, text text)", "")
	var last atomic.Int64
	for range 5 {
		start(t, m, m.Data, cache)
		var writers sync.WaitGroup
		writers.Go(func() {
			for {
				n := last.Load() + 1
				if _, err := query(app, fmt.Sprintf("INSERT INTO t VALUES (%d, repeat('x', 100000)) ON CONFLICT DO NOTHING", n)); err != nil {
					return
				}
				c := exec.Command("redis-cli", "-p", "6379", "SET", "n", strconv.FormatInt(n, 10))
				c.Env = append(os.Environ(), "REDISCLI_AUTH=p")
				if out, err := c.Output(); err != nil || string(out) != "OK\n" {
					return
				}
				last.Store(n)
			}
		})
		time.Sleep(700 * time.Millisecond)
		killAll(t)
		writers.Wait()
		// After a new start of the container the old numbers belong to somebody else: to this test.
		stale(t, filepath.Join(m.Data, "services/postgres-5432/data/postmaster.pid"))
		stale(t, filepath.Join(m.Data, "services/postgres-5432/run/.s.PGSQL.5432.lock"))
		stale(t, filepath.Join(m.Data, "services/redis-6379/data/redis.pid"))
		stop(t, m) // must leave this test alone
		if got := start(t, m, m.Data, app); got.State != machine.There {
			t.Fatalf("%+v", got)
		}
		start(t, m, m.Data, cache)
		n := last.Load()
		if got, err := query(app, "SELECT count(*) FROM t WHERE length(text) = 100000"); err != nil || got != fmt.Sprint(n) && got != fmt.Sprint(n+1) {
			t.Fatalf("%d were written, and there are %s %v", n, got, err)
		}
		c := exec.Command("redis-cli", "-p", "6379", "GET", "n")
		c.Env = append(os.Environ(), "REDISCLI_AUTH=p")
		if out, _ := c.Output(); strings.TrimSpace(string(out)) != fmt.Sprint(n) && strings.TrimSpace(string(out)) != fmt.Sprint(n+1) {
			t.Fatalf("%d was written, and Redis has %s", n, out)
		}
	}
	if last.Load() < 5 {
		t.Fatalf("only %d writes", last.Load())
	}
}

func stale(t *testing.T, file string) {
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(b), "\n")
	if err := os.WriteFile(file, []byte(strconv.Itoa(os.Getpid())+"\n"+rest), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRealStartsAndStops(t *testing.T) {
	m := realMachine(t)
	app, cache := pg(5432, "app", "", "app"), needs.Service{Kind: needs.Redis, Port: 6379}
	start(t, m, m.Data, app)
	mustQuery(t, app, "CREATE TABLE t (n int)", "")
	var up, down time.Duration
	late := 0
	for i := range 20 {
		began := time.Now()
		start(t, m, m.Data, app)
		start(t, m, m.Data, cache)
		up += time.Since(began)
		mustQuery(t, app, fmt.Sprintf("INSERT INTO t VALUES (%d); SELECT count(*) FROM t", i), strconv.Itoa(i+1))
		redis(t, cache, strconv.Itoa(i+1), "INCR", "n")
		// A client that stays, one that works, and one that writes much do not hold the stop up.
		busy := exec.Command("psql", "-XAtq", "-c", "CREATE TEMP TABLE b AS SELECT generate_series(1, 100000000)")
		if i%2 == 0 {
			busy = exec.Command("psql", "-XAtq", "-c", "SELECT pg_sleep(100)")
		}
		busy.Env = append(os.Environ(), "PGHOST=localhost", "PGUSER=app", "PGDATABASE=app")
		if err := busy.Start(); err != nil {
			t.Fatal(err)
		}
		runs := Running(m.Data)
		for pid, name := range runs {
			if comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); strings.TrimSpace(string(comm)) != name {
				t.Errorf("%d is %q, not %s", pid, comm, name)
			}
		}
		if len(runs) != 2 {
			t.Errorf("%v run", runs)
		}
		time.Sleep(100 * time.Millisecond)
		began = time.Now()
		if stop(t, m) {
			late++
		}
		down += time.Since(began)
		_ = busy.Wait()
		if held(context.Background(), 5432) || held(context.Background(), 6379) {
			t.Fatal("something still listens")
		}
	}
	if late > 2 {
		t.Errorf("%d of 20 stops were late", late)
	}
	t.Logf("a start of both takes %v, a stop %v", up/20, down/20)
	start(t, m, m.Data, app)
	began := time.Now()
	start(t, m, m.Data, app)
	t.Logf("one that runs is found in %v", time.Since(began))
	// Stop again and again, and a stop that finds nothing.
	stop(t, m)
	stop(t, m)
}

// A server whose data is there starts on a full disk, and answers there. A new one does not.
func TestRealFullDisk(t *testing.T) {
	m := realMachine(t)
	app, cache := pg(5432, "app", "", "app"), needs.Service{Kind: needs.Redis, Port: 6379}
	full := m
	full.Free = func(string) (int64, int64, error) { return 1e9, 100e9, nil }
	for _, s := range []needs.Service{app, cache} {
		var room *machine.NoRoom
		if _, err := Start(context.Background(), full, m.Data, s); !errors.As(err, &room) {
			t.Errorf("%s: %v", s.Kind, err)
		}
		if got := start(t, m, m.Data, s); got.State != machine.Made {
			t.Errorf("%s: %+v", s.Kind, got)
		}
	}
	for range 2 {
		start(t, full, m.Data, app)
		if got := start(t, full, m.Data, cache); got.State != machine.There {
			t.Errorf("%+v", got)
		}
		stop(t, m)
	}
}

func TestRealVersionsAndExtensions(t *testing.T) {
	m := realMachine(t)
	s := pg(5432, "app", "", "app")
	s.Extensions = []string{"vector"}
	for asked, notes := range map[string]int{"17.2": 0, "15": 1, "18": 1, "": 0} {
		s.Asked = asked
		if got := start(t, m, m.Data, s); len(got.Notes) != notes {
			t.Errorf("%s: %+v", asked, got)
		}
	}
	mustQuery(t, s, "CREATE EXTENSION vector; CREATE TABLE v (e vector(3)); INSERT INTO v SELECT ARRAY[random(), 1, 2]::vector FROM generate_series(1, 20000); "+
		"CREATE INDEX ON v USING hnsw (e vector_l2_ops); SELECT count(*) FROM v", "20000")
	s.Asked, s.Extensions = "", []string{"postgis"}
	if got := start(t, m, m.Data, s); len(got.Notes) != 1 || !strings.Contains(got.Notes[0], "extension postgis") {
		t.Errorf("%+v", got)
	}
	// Data of a version that is not here stays.
	stop(t, m)
	file := filepath.Join(m.Data, "services/postgres-5432/data/PG_VERSION")
	if err := os.WriteFile(file, []byte("16\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Start(context.Background(), m, m.Data, s); err == nil || !strings.Contains(err.Error(), "of version 16, and this machine has 17") {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("17\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	start(t, m, m.Data, s)
	mustQuery(t, s, "SELECT count(*) FROM v", "20000")
}

func TestRealPortOfSomebodyElse(t *testing.T) {
	m := realMachine(t)
	// A Postgres that the agent has started, which asks for a password.
	theirs := filepath.Join(m.Data, "theirs")
	script := `export LC_ALL=C; mkdir "$1" && cd "$1" && echo right > pw && B=/usr/lib/postgresql/17/bin &&
		$B/initdb -D d -U app --pwfile=pw -A scram-sha-256 >/dev/null && $B/pg_ctl start -w -s -D d -l log -o "-p 5433 -k $1 -c listen_addresses=127.0.0.1"`
	if os.Getuid() == 0 {
		if err := os.Chmod(m.Data, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Do(context.Background(), machine.Command{Name: "theirs", Dir: "/tmp", Args: []string{"sh", "-c", script, "sh", theirs}, Limit: time.Minute}); err != nil {
		t.Fatal(machine.Words(err))
	}
	s := pg(5433, "app", "right", "postgres")
	if got := start(t, m, m.Data, s); got.State != machine.There {
		t.Fatalf("%+v", got)
	}
	for _, other := range []needs.Service{pg(5433, "app", "hunter2", "postgres"), pg(5433, "app", "right", "hunter2")} {
		if _, err := Start(context.Background(), m, m.Data, other); err == nil || !strings.Contains(err.Error(), "5433 is in use") || strings.Contains(err.Error(), "hunter2") {
			t.Fatal(err)
		}
	}
	mustQuery(t, s, "SELECT count(*) FROM pg_database WHERE datname = 'hunter2'", "0")
	stop(t, m)
	mustQuery(t, s, "SELECT 1", "1")
	// Something that never answers, on one of the two addresses.
	for _, host := range []string{"127.0.0.1", "::1"} {
		l, err := net.Listen("tcp", net.JoinHostPort(host, "5434"))
		if errors.Is(err, syscall.EADDRNOTAVAIL) {
			t.Logf("no %s here", host)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, kind := range []needs.Kind{needs.Postgres, needs.Redis} {
			began := time.Now()
			if _, err := Start(context.Background(), m, m.Data, needs.Service{Kind: kind, Port: 5434, From: "a file"}); err == nil || !strings.Contains(err.Error(), "5434 is in use") {
				t.Errorf("%s: %v", host, err)
			}
			if took := time.Since(began); took > 20*time.Second {
				t.Errorf("it took %v", took)
			}
		}
		_ = l.Close()
	}
	// The same port, free again.
	start(t, m, m.Data, pg(5434, "app", "", "app"))
}

func TestRealRedisPasswords(t *testing.T) {
	m := realMachine(t)
	s := needs.Service{Kind: needs.Redis, Port: 6379, User: "ann", Password: `p"w d`, Database: "3", From: "REDIS_URL in .env"}
	start(t, m, m.Data, s)
	start(t, m, m.Data, s)
	redis(t, s, "OK", "--user", "ann", "SET", "a", "1")
	redis(t, s, "1", "GET", "a") // the same password without the name
	for _, password := range []needs.Secret{"", "other"} {
		o := s
		o.User, o.Password = "", password
		if _, err := Start(context.Background(), m, m.Data, o); err == nil || !strings.Contains(err.Error(), "password") || strings.Contains(err.Error(), "other,") {
			t.Fatal(err)
		}
	}
	redis(t, s, "1", "GET", "a")
	s.Port, s.User = 6380, "two words"
	if _, err := Start(context.Background(), m, m.Data, s); err == nil || !strings.Contains(err.Error(), "does not take") {
		t.Fatal(err)
	}
}

// TestRealDataOutlivesTheContainer runs twice, in two containers with one volume at LUNAFOLD_TEST_SERVICES_VOLUME.
func TestRealDataOutlivesTheContainer(t *testing.T) {
	data := os.Getenv("LUNAFOLD_TEST_SERVICES_VOLUME")
	if data == "" {
		t.Skip("needs a volume and two containers")
	}
	m := machineAt(data)
	app, cache := pg(5432, "app", "", "app"), needs.Service{Kind: needs.Redis, Port: 6379}
	_, err := os.Stat(filepath.Join(data, "services"))
	first := err != nil
	got := start(t, m, data, app)
	start(t, m, data, cache)
	if first {
		mustQuery(t, app, "CREATE TABLE t (n int); INSERT INTO t VALUES (7)", "")
		redis(t, cache, "OK", "SET", "a", "7")
		t.Log("written: the container ends now, and nobody stops the databases")
		return
	}
	if got.State != machine.There {
		t.Fatalf("%+v", got)
	}
	mustQuery(t, app, "SELECT n FROM t", "7")
	redis(t, cache, "7", "GET", "a")
	stop(t, m)
	t.Log("read")
}
