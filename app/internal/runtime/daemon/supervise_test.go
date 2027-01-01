package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
)

// programEnv makes the test binary a program that a test starts: its value is a folder of the test.
const programEnv = "LUNAFOLD_DAEMON_TEST_PROGRAM"

func TestMain(m *testing.M) {
	if EnvCall(os.Args[1:], os.Stdout) {
		return
	}
	if startsProgram() {
		return
	}
	if dir := os.Getenv(programEnv); dir != "" {
		switch os.Args[1] {
		case "lock":
			holdLock(dir)
		case "supervise":
			superviseIn(dir)
		}
		supervised(dir, os.Args[1])
	}
	homebrew.Places = nil // no test meets the Homebrew of the computer that it runs on,
	databases.Apart("")   // nor its Docker and its databases
	os.Exit(m.Run())
}

// supervised is `lunafold daemon` and `lunafold tray` under TestSupervise. Each crashes at its first
// run. In their second the tray runs on, and the daemon until the test stops it. With a file broken
// in dir the daemon crashes at every run.
func supervised(dir, command string) {
	runs := filepath.Join(dir, command)
	f, err := os.OpenFile(runs, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		panic(err)
	}
	fmt.Println("the output of", command)
	fmt.Fprintln(f, os.Getpid(), time.Now().UnixNano())
	_ = f.Close()
	if _, err := os.Stat(filepath.Join(dir, "broken")); len(pidsIn(runs)) == 1 || err == nil && command == "daemon" {
		os.Exit(1)
	}
	if command == "tray" && !slices.Equal(os.Args[2:], []string{IconUntilEOF}) {
		os.Exit(1)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil && command == "daemon" {
			os.Exit(0)
		}
		if command == "tray" && os.Remove(filepath.Join(dir, "quit")) == nil {
			os.Exit(0)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// programRun is one run of such a program: its process, and when that wrote itself down.
type programRun struct {
	pid int
	at  time.Time
}

// alive reports whether this run goes on. Windows gives its number to another program soon after its end (D-428).
func (r programRun) alive() bool { return proc.AliveSince(r.pid, r.at) }

func runsIn(file string) (runs []programRun) {
	b, _ := os.ReadFile(file)
	for line := range strings.Lines(string(b)) {
		var pid int
		var at int64
		if _, err := fmt.Sscan(line, &pid, &at); err == nil {
			runs = append(runs, programRun{pid, time.Unix(0, at)})
		}
	}
	return runs
}

func pidsIn(file string) (pids []int) {
	for _, r := range runsIn(file) {
		pids = append(pids, r.pid)
	}
	return pids
}

// D-427: the supervisor starts the daemon and the tray, starts each again after its crash, keeps
// their output, lets no second supervisor in, and ends, with the tray, once the daemon was stopped.
func TestSupervise(t *testing.T) {
	dir := t.TempDir()
	paths := config.PathsIn(filepath.Join(dir, ".lunafold"))
	o := SuperviseOptions{Paths: paths, Program: os.Args[0], Tray: true, Env: append(os.Environ(), programEnv+"="+dir)}
	done := make(chan error, 1)
	go func() { done <- Supervise(context.Background(), o) }()
	daemonRuns, trayRuns := filepath.Join(dir, "daemon"), filepath.Join(dir, "tray")
	waitFor(t, func() bool { return len(pidsIn(daemonRuns)) == 2 && len(pidsIn(trayRuns)) == 2 })
	if err := Supervise(context.Background(), o); !contract.IsCode(err, contract.CodeAlreadyExists) {
		t.Fatalf("a second supervisor: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the supervisor outlives the daemon")
	}
	d, tray := runsIn(daemonRuns), runsIn(trayRuns)
	if len(d) != 2 || len(tray) != 2 || tray[1].alive() {
		t.Fatalf("daemons %v, trays %v (the last one runs: %v)", d, tray, tray[1].alive())
	}
	b, err := os.ReadFile(paths.OutLog)
	if err != nil {
		t.Fatal(err)
	}
	for line, n := range map[string]int{"the output of daemon": 2, "the output of tray": 2,
		"supervisor: lunafold daemon ended with status 1 and starts again in 1s": 1,
		"supervisor: lunafold tray ended with status 1 and starts again in 1s":   1} {
		if strings.Count(string(b), line) != n {
			t.Fatalf("daemon.out.log has not %d times %q:\n%s", n, line, b)
		}
	}
}

// On a PC the icon is the supervisor's. After somebody quit it, `lunafold tray` asks the daemon, and that tells the supervisor.
func TestTheSupervisorBringsTheIconBack(t *testing.T) {
	dir := t.TempDir()
	paths := config.PathsIn(filepath.Join(dir, ".lunafold"))
	done := make(chan error, 1)
	go func() {
		done <- Supervise(context.Background(), SuperviseOptions{Paths: paths, Program: os.Args[0], Tray: true, Env: append(os.Environ(), programEnv+"="+dir)})
	}()
	trays := func() []programRun { return runsIn(filepath.Join(dir, "tray")) }
	d := &Daemon{opts: Options{Paths: paths}}
	waitFor(t, func() bool { return len(trays()) == 2 && len(pidsIn(filepath.Join(dir, "daemon"))) == 2 })
	if err := d.bringIcon(); err != nil { // it is there: this one is forgotten
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quit"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !trays()[1].alive() })
	time.Sleep(2 * time.Second)
	if n := len(trays()); n != 2 {
		t.Fatalf("%d runs: it came back unasked", n)
	}
	if err := d.bringIcon(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(trays()) == 3 && trays()[2].alive() })
	if err := os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil || trays()[2].alive() {
			t.Fatalf("%v, the icon runs: %v", err, trays()[2].alive())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the supervisor outlives the daemon")
	}
}

// D-869: a daemon that crashes at every start is never there to be asked. The supervisor ends all the same when it is told
// to, and its tray with it, and the next one starts again.
func TestStopSupervisorWhoseDaemonCrashes(t *testing.T) {
	dir := t.TempDir()
	paths := config.PathsIn(filepath.Join(dir, ".lunafold"))
	if err := os.WriteFile(filepath.Join(dir, "broken"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if was, err := StopSupervisor(ctx, paths); was || err != nil {
		t.Fatalf("before the first one: %v, %v", was, err)
	}
	daemons := func() int { return len(pidsIn(filepath.Join(dir, "daemon"))) }
	trays := func() []programRun { return runsIn(filepath.Join(dir, "tray")) }
	for round := range 2 {
		before := daemons()
		done := make(chan error, 1)
		go func() {
			done <- Supervise(context.Background(), SuperviseOptions{Paths: paths, Program: os.Args[0], Tray: true, Env: append(os.Environ(), programEnv+"="+dir)})
		}()
		waitFor(t, func() bool { return daemons() >= before+2 && len(trays()) == 2+round })
		n := daemons()
		if was, err := StopSupervisor(ctx, paths); !was || err != nil {
			t.Fatalf("round %d: %v, %v", round, was, err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := daemons(); got > n+1 || trays()[1+round].alive() {
			t.Fatalf("round %d: %d more runs of the daemon, the tray runs: %v", round, got-n, trays()[1+round].alive())
		}
		if err := os.WriteFile(paths.StopMark, nil, 0o600); err != nil { // one that came too late is not for the next supervisor
			t.Fatal(err)
		}
	}
	if was, err := StopSupervisor(ctx, paths); was || err != nil {
		t.Fatalf("after the last one: %v, %v", was, err)
	}
	if _, err := os.Stat(paths.StopMark); err == nil {
		t.Fatal("the order stays")
	}
}

func TestSupervisorWaitsLongerAfterEachCrash(t *testing.T) {
	const s, m = time.Second, time.Minute
	type run struct {
		status int
		lasted time.Duration
	}
	for _, c := range []struct {
		name   string
		final  []int
		runs   []run
		ending int // so many checks find the session ending
		want   []time.Duration
	}{
		{"crash after crash", []int{0, 3}, []run{{1, s}, {1, s}, {2, s}, {-1, 0}, {1, s}, {1, s}, {1, s}, {1, s}, {0, s}}, 0,
			[]time.Duration{s, 2 * s, 4 * s, 8 * s, 16 * s, 32 * s, m, m}},
		{"a long run starts the count again", []int{0, 3}, []run{{1, s}, {1, s}, {1, 2 * m}, {1, s}, {0, s}}, 0,
			[]time.Duration{s, 2 * s, s, 2 * s}},
		{"another daemon runs", []int{0, 3}, []run{{3, s}}, 0, nil},
		{"the tray was quit", []int{0}, []run{{3, s}, {0, m}}, 0, []time.Duration{s}},
		{"nothing starts while the session ends", []int{0, 3}, []run{{1, s}, {0, s}}, 2, []time.Duration{s, s, s}},
	} {
		now := time.Unix(1_800_000_000, 0)
		var waits []time.Duration
		runs, ending := c.runs, c.ending
		v := &supervisor{now: func() time.Time { return now }, say: func(string, ...any) {},
			run: func(context.Context, string) int {
				if len(runs) == 0 {
					t.Fatalf("%s: one run too many", c.name)
				}
				r := runs[0]
				runs, now = runs[1:], now.Add(r.lasted)
				return r.status
			},
			sleep:  func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil },
			ending: func() bool { ending--; return ending >= 0 }}
		v.keep(context.Background(), "daemon", c.final...)
		if len(runs) != 0 || !slices.Equal(waits, c.want) {
			t.Errorf("%s: waited %v, want %v; %d runs left", c.name, waits, c.want, len(runs))
		}
	}
	// Told to end while it waits, it starts nothing more.
	ran := 0
	v := &supervisor{now: time.Now, say: func(string, ...any) {}, ending: func() bool { return false },
		run:   func(context.Context, string) int { ran++; return 1 },
		sleep: func(context.Context, time.Duration) error { return errors.New("ended") }}
	if v.keep(context.Background(), "daemon", 0); ran != 1 {
		t.Fatalf("%d runs", ran)
	}
}
