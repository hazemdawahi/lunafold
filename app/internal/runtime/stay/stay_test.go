//go:build unix

package stay

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The stand-ins are this test's own program with a word in front. No test runs beside another: Run takes every child of
// the process.
func TestMain(m *testing.M) {
	if len(os.Args) < 3 || strings.HasPrefix(os.Args[1], "-") {
		os.Exit(m.Run())
	}
	dir := os.Args[2]
	switch os.Args[1] {
	case "exits":
		n, _ := strconv.Atoi(dir)
		os.Exit(n)
	case "killed":
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	case "inner": // the runner: starts the job at its first start, and an agent each time, with so many programs in all
		stop := make(chan os.Signal, 9)
		signal.Notify(stop, syscall.SIGTERM)
		if _, err := os.Stat(filepath.Join(dir, "keeper")); err != nil {
			spawn("__keep", dir)
		}
		before := lines(dir, "agents")
		spawn("agent", dir, os.Args[3])
		n, _ := strconv.Atoi(os.Args[3])
		until(func() bool { return lines(dir, "keeper") > 0 && lines(dir, "agents") == before+n })
		add(dir, "inner")
		<-stop
		add(dir, "stopping")
		until(func() bool { return lines(dir, "asked") > 0 })
		os.Exit(5)
	case "__keep": // a keeper: nobody may even ask it to end
		stop := make(chan os.Signal, 9)
		signal.Notify(stop, syscall.SIGTERM)
		hide()
		for {
			select {
			case <-stop:
				add(dir, "keeper-signalled")
			case <-time.After(100 * time.Millisecond):
				add(dir, "keeper")
			}
		}
	case "agent": // does not hear SIGTERM, and what it started and leaves behind does not either
		signal.Ignore(syscall.SIGTERM)
		if n, _ := strconv.Atoi(os.Args[3]); n > 1 {
			spawn("agent", dir, strconv.Itoa(n-1))
		}
		add(dir, "agents")
		rest(dir)
	case "orphans": // leaves programs that end after it
		for range 20 {
			spawn("naps", dir)
		}
		os.Exit(0)
	case "naps":
		time.Sleep(50 * time.Millisecond)
		os.Exit(0)
	}
	os.Exit(99)
}

// rest returns when the test's folder is gone.
func rest(dir string) {
	for {
		if _, err := os.Stat(dir); err != nil {
			os.Exit(98)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// add writes this program's pid as one line of a file.
func add(dir, name string) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(98) // the test is over and its folder gone
	}
	_, _ = fmt.Fprintln(f, os.Getpid())
	_ = f.Close()
}

func pids(dir, name string) (all []int) {
	b, _ := os.ReadFile(filepath.Join(dir, name))
	for _, line := range strings.Fields(string(b)) {
		n, _ := strconv.Atoi(line)
		all = append(all, n)
	}
	return all
}

func lines(dir, name string) int { return len(pids(dir, name)) }

func until(ok func() bool) bool {
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

func program(args ...string) *exec.Cmd { return exec.Command(os.Args[0], args...) }

// spawn starts a program in a session of its own.
func spawn(args ...string) {
	c := program(args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		os.Exit(97)
	}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// server is one Run with its stand-ins.
type server struct {
	t      *testing.T
	dir    string
	o      Options
	starts atomic.Int32
	asked  atomic.Int32 // how often StopJobs was called
	job    atomic.Bool  // what Running says
	cancel context.CancelFunc
	end    chan int
}

// newServer has an inner process that starts with these words, a job that runs, and limits that no test reaches.
func newServer(t *testing.T, inner ...string) *server {
	dir, err := os.MkdirTemp("", "stay") // not TempDir: a stand-in that is still starting may write while it goes
	if err != nil {
		t.Fatal(err)
	}
	s := &server{t: t, dir: dir, end: make(chan int, 1)}
	s.job.Store(true)
	s.o = Options{
		Work: func() *exec.Cmd {
			s.starts.Add(1)
			if inner == nil {
				return program("inner", s.dir, "2")
			}
			return program(inner...)
		},
		Running: func(context.Context) (bool, error) { return s.job.Load(), nil },
		StopJobs: func(context.Context) error {
			s.asked.Add(1)
			add(s.dir, "asked")
			return nil
		},
		Keeper:  isKeeper,
		Told:    func() string { return "" },
		Refused: 3, Delays: []time.Duration{time.Millisecond}, Calm: time.Hour,
		Leave: 200 * time.Millisecond, StopLimit: time.Minute, AskLimit: time.Minute, Look: 5 * time.Millisecond,
	}
	t.Cleanup(func() {
		for _, name := range []string{"inner", "keeper", "agents"} {
			for _, pid := range pids(s.dir, name) {
				if alive(pid) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
		}
		until(func() bool { return os.RemoveAll(dir) == nil })
		s.until("the stand-ins have ended", func() bool {
			left := false
			for _, pid := range children() {
				left = !collect(pid) || left
			}
			return !left
		})
	})
	return s
}

func (s *server) run() {
	s.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s.runs(ctx)
	s.cancel = cancel
	s.t.Cleanup(cancel)
}

func (s *server) runs(ctx context.Context) {
	go func() {
		status, err := Run(ctx, s.o)
		if err != nil {
			s.t.Error(err)
		}
		s.end <- status
	}()
}

func (s *server) until(what string, ok func() bool) {
	s.t.Helper()
	if !until(ok) {
		s.t.Fatalf("never: %s", what)
	}
}

func (s *server) ends(status int) {
	s.t.Helper()
	select {
	case got := <-s.end:
		if got != status {
			s.t.Fatalf("status %d, not %d", got, status)
		}
	case <-time.After(time.Minute):
		s.t.Fatal("Run did not end")
	}
}

// kill ends the inner process that started as the nth.
func (s *server) kill(n int) {
	s.t.Helper()
	s.until(fmt.Sprintf("start %d", n), func() bool { return lines(s.dir, "inner") == n })
	_ = syscall.Kill(pids(s.dir, "inner")[n-1], syscall.SIGKILL)
}

func TestAJobSurvivesEveryEndOfTheRunner(t *testing.T) {
	s := newServer(t)
	s.run()
	s.kill(1)
	s.kill(2)
	s.kill(3)
	s.until("start 4", func() bool { return lines(s.dir, "inner") == 4 })
	before := lines(s.dir, "keeper")
	s.until("the job goes on", func() bool { return lines(s.dir, "keeper") > before+2 })
	keeper := pids(s.dir, "keeper")
	if keeper[0] != keeper[len(keeper)-1] || lines(s.dir, "keeper-signalled") > 0 {
		t.Fatalf("the keeper was touched: %v", keeper)
	}
	s.job.Store(false)
	s.kill(4)
	s.ends(128 + 9)
	if n := s.asked.Load(); n != 0 {
		t.Fatalf("the jobs were asked to stop %d times", n)
	}
}

func TestWithoutAJobItsStatusIsTheOnesOfTheRunner(t *testing.T) {
	for status, inner := range map[int][]string{0: {"exits", "0"}, 1: {"exits", "1"}, 7: {"exits", "7"}, 137: {"killed", "-"}} {
		s := newServer(t, inner...)
		s.job.Store(false)
		s.run()
		s.ends(status)
		if n := s.starts.Load(); n != 1 {
			t.Fatalf("%d starts", n)
		}
	}
}

func TestARunnerThatEndsAtOnce(t *testing.T) {
	s := newServer(t, "exits", "4")
	s.o.Running = func(context.Context) (bool, error) { return s.starts.Load() <= 10, nil }
	s.run()
	s.ends(4)
	if n := s.starts.Load(); n != 11 {
		t.Fatalf("%d starts", n)
	}
}

func TestAJobThatEndsInTheWait(t *testing.T) {
	s := newServer(t, "exits", "4")
	asks := 0
	s.o.Running = func(context.Context) (bool, error) { asks++; return asks == 1, nil }
	s.run()
	s.ends(4)
	if n := s.starts.Load(); n != 1 {
		t.Fatalf("%d starts", n)
	}
}

func TestDelays(t *testing.T) {
	r := &run{Options: Options{Delays: []time.Duration{1, 5, 15}, Calm: 100}}
	for i, c := range []struct{ ran, want time.Duration }{{0, 1}, {99, 5}, {0, 15}, {0, 15}, {100, 1}, {0, 5}, {500, 1}, {500, 1}} {
		if got := r.delay(c.ran); got != c.want {
			t.Errorf("%d: ran %d, delay %d, not %d", i, c.ran, got, c.want)
		}
	}
}

func TestNobodyCanTell(t *testing.T) {
	for name, running := range map[string]func(context.Context) (bool, error){
		"fails": func(context.Context) (bool, error) { return false, errors.New("no") },
		"hangs": func(context.Context) (bool, error) { select {} },
	} {
		t.Run(name, func(t *testing.T) {
			s := newServer(t)
			s.o.Running, s.o.AskLimit = running, 100*time.Millisecond
			s.run()
			s.kill(1)
			s.kill(2) // where Running still hangs nobody collects a child: its agents count as there until the server gives up
			s.until("start 3", func() bool { return lines(s.dir, "inner") == 3 })
			s.cancel()
			s.ends(0)
		})
	}
}

func TestAStopAsksTheRunnerAndTheJobsAtOnce(t *testing.T) {
	s := newServer(t) // its inner one ends only after the jobs were asked
	stop := s.o.StopJobs
	var limits []time.Time
	s.o.StopJobs = func(ctx context.Context) error {
		if ctx.Err() != nil {
			t.Error("the jobs got no time")
		}
		if !until(func() bool { return lines(s.dir, "stopping") > 0 }) {
			t.Error("the runner was not asked beside the jobs")
		}
		if s.asked.Load() == 1 && alive(pids(s.dir, "inner")[0]) {
			t.Error("asked for the last time while the runner could still start a job")
		}
		limit, _ := ctx.Deadline()
		limits = append(limits, limit)
		return stop(ctx)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer cancel()
	s.runs(ctx)
	s.until("start 1", func() bool { return lines(s.dir, "inner") == 1 })
	for range 2 { // two stop signals
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		time.Sleep(20 * time.Millisecond)
	}
	s.ends(0)
	if a, n := s.asked.Load(), s.starts.Load(); a != 2 || n != 1 {
		t.Fatalf("asked %d times, %d starts", a, n)
	}
	if !limits[0].Equal(limits[1]) {
		t.Errorf("a stop may last until %v and then until %v", limits[0], limits[1])
	}
}

func TestAStopWhileNoRunnerRuns(t *testing.T) {
	t.Run("in the wait", func(t *testing.T) {
		s := newServer(t, "exits", "1")
		s.o.Delays = []time.Duration{time.Hour}
		var asks atomic.Int32
		s.o.Running = func(context.Context) (bool, error) { asks.Add(1); return true, nil }
		s.run()
		s.until("the wait", func() bool { return asks.Load() == 1 })
		s.cancel()
		s.ends(0)
		if a, n := s.asked.Load(), s.starts.Load(); a != 1 || n != 1 {
			t.Fatalf("asked %d times, %d starts", a, n)
		}
	})
	t.Run("while it asks", func(t *testing.T) {
		s := newServer(t, "exits", "1")
		asks := make(chan bool)
		s.o.Running = func(ctx context.Context) (bool, error) { asks <- true; <-ctx.Done(); return false, ctx.Err() }
		s.run()
		<-asks
		s.cancel()
		s.ends(0)
		if a := s.asked.Load(); a != 1 {
			t.Fatalf("asked %d times", a)
		}
	})
	t.Run("before the first", func(t *testing.T) {
		s := newServer(t, "exits", "1")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s.runs(ctx)
		s.ends(0)
		if a, n := s.asked.Load(), s.starts.Load(); a != 1 || n != 0 {
			t.Fatalf("asked %d times, %d starts", a, n)
		}
	})
	t.Run("the jobs do not stop", func(t *testing.T) {
		s := newServer(t, "exits", "1")
		s.o.Delays, s.o.StopLimit = []time.Duration{time.Hour}, 50*time.Millisecond
		s.o.StopJobs = func(context.Context) error { select {} }
		s.run()
		s.until("start 1", func() bool { return s.starts.Load() == 1 })
		s.cancel()
		s.ends(0)
	})
}

func TestARefusedServerStaysAndStartsNothing(t *testing.T) {
	s := newServer(t, "exits", "3")
	s.o.StopJobs = func(context.Context) error { // the first two times a job is not asked, or did not end
		if s.asked.Add(1) < 3 {
			return errors.New("no")
		}
		return nil
	}
	s.run()
	s.until("the jobs have stopped", func() bool { return s.asked.Load() == 3 })
	select {
	case status := <-s.end:
		t.Fatalf("Run ended with %d", status)
	case <-time.After(300 * time.Millisecond):
	}
	if a, n := s.asked.Load(), s.starts.Load(); a != 3 || n != 1 {
		t.Fatalf("asked %d times, %d starts", a, n)
	}
	s.cancel()
	s.ends(0)

	s = newServer(t, "exits", "3")
	s.o.Delays = []time.Duration{time.Hour}
	s.o.StopJobs = func(context.Context) error { s.asked.Add(1); return errors.New("no") }
	s.run()
	s.until("the jobs were asked", func() bool { return s.asked.Load() == 1 })
	s.cancel() // in the wait
	s.ends(0)
	if a, n := s.asked.Load(), s.starts.Load(); a != 2 || n != 1 {
		t.Fatalf("asked %d times, %d starts", a, n)
	}
}

// A computer lets a refused server in, once while its jobs still stop and once later: each time it starts once more.
func TestARefusedServerThatIsLetInStartsAgain(t *testing.T) {
	s := newServer(t, "exits", "3")
	var told atomic.Int32
	s.o.Told = func() string { return strconv.Itoa(int(told.Load())) }
	s.o.StopJobs = func(context.Context) error {
		if s.asked.Add(1) == 1 {
			told.Add(1)
		}
		return nil
	}
	s.run()
	for n := int32(2); n <= 3; n++ {
		s.until(fmt.Sprintf("start %d is refused too", n), func() bool { return s.asked.Load() == n })
		time.Sleep(100 * time.Millisecond) // many looks
		if starts := s.starts.Load(); starts != n {
			t.Fatalf("%d starts, not %d", starts, n)
		}
		told.Add(1)
	}
	s.until("start 4", func() bool { return s.asked.Load() == 4 })
	s.cancel()
	s.ends(0)
}

func TestAProgramThatIsNotThere(t *testing.T) {
	s := newServer(t)
	s.o.Work = func() *exec.Cmd { return exec.Command(filepath.Join(s.dir, "none")) }
	if status, err := Run(t.Context(), s.o); err == nil || status != 1 {
		t.Fatalf("status %d, error %v", status, err)
	}
	// Later it counts as an end like any other.
	s.o.Work = func() *exec.Cmd {
		if s.starts.Add(1) == 2 {
			return exec.Command(filepath.Join(s.dir, "none"))
		}
		return program("exits", "4")
	}
	s.o.Running = func(context.Context) (bool, error) { return s.starts.Load() < 3, nil }
	s.run()
	s.ends(4)
}
