//go:build !windows

package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
)

// helperEnv names the jobs folder to a program that TestMain turns into the helper.
const helperEnv = "LUNAFOLD_TEST_HELPS_WITH"

func helpMain() {
	if dir := os.Getenv(helperEnv); dir != "" {
		if err := Help(context.Background(), dir, os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// remote is a store over a helper that is this test's own program, and how often one was started.
func remote(t *testing.T, dir string, o Options) (*Remote, *atomic.Pointer[exec.Cmd], *atomic.Int32) {
	t.Helper()
	var last atomic.Pointer[exec.Cmd]
	var starts atomic.Int32
	r := Connect(func() *exec.Cmd {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0", helperEnv+"="+dir)
		cmd.Stderr = os.Stderr
		last.Store(cmd)
		starts.Add(1)
		return cmd
	}, o)
	t.Cleanup(r.Close)
	return r, &last, &starts
}

// The helper answers everything that the store itself does.
func TestHelper(t *testing.T) {
	s, id := put(t, "ok 1\nnot ok 2: own-secret-of-the-runner and hunter2-hunter2\n", map[string]string{".env": "PASSWORD=hunter2-hunter2\n"}, "own-secret-of-the-runner")
	r, helper, starts := remote(t, s.jobs, s.o)
	ctx := t.Context()
	running := storetest.Start(t, s.jobs, command("npm run dev"))

	want := list(t, s)
	got, err := r.List(ctx)
	if err != nil || len(got) != 2 || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, %v\nwant %+v", got, err, want)
	}
	for _, q := range []contract.JobRead{{}, from(5), {Find: "ok"}, {Find: "hunter2"}, {Max: 10}} {
		a, err := s.Read(ctx, id, q)
		b, err2 := r.Read(ctx, id, q)
		if err != nil || err2 != nil || !reflect.DeepEqual(a, b) || strings.Contains(b.Text, "hunter2") || strings.Contains(b.Text, "own-secret") {
			t.Errorf("%+v: %+v, %v; the store itself: %+v, %v", q, b, err2, a, err)
		}
	}
	if _, err := r.Read(ctx, "job_none", contract.JobRead{}); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("no such job: %v", err)
	}
	if err := r.Seen(ctx, id, "s1", contract.JobSeen{UpTo: 7, End: true, Main: true}); err != nil {
		t.Fatal(err)
	}
	if j := job(t, s, id); j.SeenBy("s1") != (contract.JobSeen{V: 1, UpTo: 7, End: true, Main: true}) {
		t.Errorf("seen: %+v", j.Seen)
	}
	// The runner may be root, and never opens an environment file itself.
	if got := r.Mask(job(t, s, id), "mysql -phunter2-hunter2 shop"); got != "mysql -p[redacted] shop" {
		t.Errorf("a command masked by the helper: %q", got)
	}
	if err := r.Clean(ctx); err != nil {
		t.Error(err)
	}

	var calls sync.WaitGroup // many at once: each gets the answer to its own question
	for i := range 40 {
		calls.Go(func() {
			if out, err := r.Read(ctx, id, from(int64(i))); err != nil || out.From > int64(i) || out.To != out.Size {
				t.Errorf("from %d: %+v, %v", i, out, err)
			}
			if got, err := r.List(ctx); err != nil || len(got) != 2 {
				t.Errorf("%+v, %v", got, err)
			}
		})
	}
	calls.Wait()

	// A question that is given up leaves the others alone.
	watching, stop := context.WithCancel(ctx)
	changes, done := make(chan bool, 100), make(chan error, 1)
	go func() { done <- r.Watch(watching, func() { changes <- true }) }()
	change := func(what string) {
		t.Helper()
		select {
		case <-changes:
		case <-time.After(20 * time.Second):
			t.Fatalf("nobody heard of it: %s", what)
		}
	}
	change("jobs that are there at the start")
	_ = helper.Load().Process.Kill()
	change("the same from the next helper")
	if n := starts.Load(); n != 2 {
		t.Errorf("%d helpers were started, want 2", n)
	}
	if err := r.Stop(ctx, []string{running.ID}, contract.JobStopperOwner, time.Second); err != nil {
		t.Fatal(err)
	}
	change("a job that ended")
	if j := job(t, s, running.ID); j.State != contract.JobStopped || j.End.StoppedBy != contract.JobStopperOwner {
		t.Errorf("after the stop: %+v", j)
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("the watch ends with %v", err)
	}
	if _, err := r.List(ctx); err != nil {
		t.Errorf("after a watch that was given up: %v", err)
	}
	r.Close()
	if _, err := r.List(ctx); !errors.Is(err, errClosed) {
		t.Errorf("a closed store: %v", err)
	}
}

func TestHelperThatCannotStart(t *testing.T) {
	var log bytes.Buffer
	none := filepath.Join(t.TempDir(), "none")
	r := Connect(func() *exec.Cmd { return exec.Command(none) }, Options{Log: slog.New(slog.NewTextHandler(&log, nil))})
	defer r.Close()
	for range 3 {
		if _, err := r.List(t.Context()); err == nil {
			t.Error("no program, and no error")
		}
	}
	if n := strings.Count(log.String(), "did not start"); n != 1 {
		t.Errorf("in the log %d times:\n%s", n, &log)
	}
	r = Connect(func() *exec.Cmd { return exec.Command("/bin/echo", "{\"id\":7}\nnot json") }, Options{})
	defer r.Close()
	if _, err := r.List(t.Context()); !errors.Is(err, errEnded) {
		t.Errorf("a program that is no helper: %v", err)
	}
	if os.Geteuid() != 0 {
		r, _, _ = remote(t, t.TempDir(), Options{Owner: &contract.FileOwner{UID: 1, GID: 1}})
		if _, err := r.List(t.Context()); err == nil || !strings.Contains(err.Error(), "cannot become the user of the jobs") {
			t.Errorf("only root can become somebody else: %v", err)
		}
	}
}

// A program of the agents' user can stop the helper with a signal. The runner's calls end with their time all the same, and
// so does the store.
func TestHelperThatHangs(t *testing.T) {
	for name, script := range map[string]string{"from the start": "exec sleep 60", "later": `read hello; echo '{"id":0}'; echo '{"id":0}'; exec sleep 60`} {
		r := Connect(func() *exec.Cmd { return exec.Command("/bin/sh", "-c", script) }, Options{})
		began := time.Now()
		for range 1000 { // more questions than a pipe holds
			ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
			if _, err := r.Read(ctx, strings.Repeat("x", 100), contract.JobRead{}); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("%s: %v", name, err)
			}
			cancel()
		}
		if got := r.Mask(contract.Job{}, "mysql -phunter2-hunter2"); got != "" { // it has a time of its own, and a prompt then names no command
			t.Errorf("%s: a command that nobody has masked: %q", name, got)
		}
		r.Close()
		if took := time.Since(began); took > 30*time.Second {
			t.Errorf("%s: it took %v", name, took)
		}
	}
}

// suspend stops a helper as any program of its user can, and returns once it stands still: for a moment after the signal it can
// still answer a question.
func suspend(t *testing.T, helper *exec.Cmd) {
	t.Helper()
	if err := helper.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	for {
		var is syscall.WaitStatus
		switch _, err := syscall.Wait4(helper.Process.Pid, &is, syscall.WUNTRACED, nil); {
		case errors.Is(err, syscall.EINTR):
		case err != nil || is&0x7f != 0x7f: // is.Stopped() says no to a SIGSTOP on a Mac
			t.Fatalf("the helper is not suspended: %v, %v", is, err)
		default:
			return
		}
	}
}

// A helper that somebody suspended is ended once it lets a question wait, and the next question gets another one.
func TestHelperThatIsSuspended(t *testing.T) {
	s, _ := put(t, "ok 1\n", nil)
	r, helper, starts := remote(t, s.jobs, s.o)
	if _, err := r.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	suspend(t, helper.Load())
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := r.List(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a suspended helper: %v", err)
	}
	if got, err := r.List(t.Context()); err != nil || len(got) != 1 || starts.Load() != 2 {
		t.Errorf("%d jobs, %v, %d helpers", len(got), err, starts.Load())
	}
}

// The first Stop of the owner finds the helper suspended, and still ends the job.
func TestTheFirstStopBesideASuspendedHelper(t *testing.T) {
	s, id := put(t, "ok 1\n", nil)
	r, helper, starts := remote(t, s.jobs, s.o)
	if _, err := r.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	suspend(t, helper.Load())
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := r.Stop(ctx, []string{id}, contract.JobStopperOwner, time.Second); err != nil || starts.Load() != 2 {
		t.Errorf("%v, %d helpers", err, starts.Load())
	}
}

// While somebody only watches, no question with a time limit would find out that the helper is suspended, and the jobs would stay
// as they were.
func TestHelperThatIsSuspendedWhileSomebodyWatches(t *testing.T) {
	s, _ := put(t, "ok 1\n", nil)
	r, helper, starts := remote(t, s.jobs, s.o)
	r.answer = time.Second
	watching, stop := context.WithCancel(t.Context())
	defer stop()
	changed, over := make(chan bool, 10), make(chan bool)
	go func() { defer close(over); _ = r.Watch(watching, func() { changed <- true }) }()
	<-changed // each new helper says this first
	suspend(t, helper.Load())
	select {
	case <-changed:
	case <-time.After(time.Minute):
		t.Fatalf("a suspended helper still watches, and it is number %d", starts.Load())
	}
	stop()
	<-over
	if r.Rest(); r.h != nil {
		t.Error("a watch that is over still asks its helper")
	}
}

// Without a job there is no helper. The next one gets the secrets of its own time.
func TestHelperRests(t *testing.T) {
	s, id := put(t, "the token is second-token-of-this-device\n", nil)
	var secret atomic.Pointer[string]
	secret.Store(ptr("first-token-of-this-device"))
	r, helper, starts := remote(t, s.jobs, Options{Fresh: func() ([]string, []string) { return []string{*secret.Load()}, nil }})
	r.Rest() // there is none
	watching, stop := context.WithCancel(t.Context())
	defer stop()
	changed, over := make(chan bool, 10), make(chan bool)
	go func() { defer close(over); _ = r.Watch(watching, func() { changed <- true }) }()
	<-changed
	if r.Rest(); helper.Load() == nil || starts.Load() != 1 {
		t.Fatalf("%d helpers", starts.Load())
	}
	if _, err := r.List(t.Context()); err != nil || starts.Load() != 1 {
		t.Fatalf("somebody watches, and the helper went: %v", err)
	}
	stop()
	<-over
	r.Rest()
	secret.Store(ptr("second-token-of-this-device"))
	if out, err := r.Read(t.Context(), id, contract.JobRead{}); err != nil || out.Text != "the token is [redacted]\n" || starts.Load() != 2 {
		t.Errorf("%q, %v, %d helpers", out.Text, err, starts.Load())
	}
}

// Whoever waits until a new helper has begun gets his answer, however often the device wants to let it go meanwhile.
func TestNoRestBesideAQuestion(t *testing.T) {
	s, _ := put(t, "ok 1\n", nil)
	r, _, starts := remote(t, s.jobs, s.o)
	over := make(chan struct{})
	go func() {
		defer close(over)
		if got, err := r.List(t.Context()); err != nil || len(got) != 1 {
			t.Errorf("%d jobs, %v", len(got), err)
		}
	}()
	for {
		select {
		case <-over:
			if r.Rest(); r.h != nil || starts.Load() != 1 {
				t.Errorf("%d helpers, and the last one stays: %v", starts.Load(), r.h != nil)
			}
			return
		default:
			r.Rest()
		}
	}
}

// An update can put another version beside a runner that lives: the helper says so and ends, and hangs nobody.
// A new helper reads no old output again to say what the last one counted. It believes no counts that cannot be, and none of
// another size.
func TestCountsStay(t *testing.T) {
	const failures = "error: one\nerror: two\n"
	long := failures
	for i := range 700 {
		long += fmt.Sprintf("step %d/1000 loss 0.5\n", i+1)
	}
	dir := filepath.Join(t.TempDir(), "jobs")
	id := storetest.Put(t, dir, command("python3 train.py | tail"), long, storetest.Ended(time.Now().Add(-time.Hour), 0))
	r, _, starts := remote(t, dir, Options{})
	list := func() string {
		t.Helper()
		r.Rest() // what a device does while no job runs
		all, err := r.List(t.Context())
		if err != nil || len(all) != 1 {
			t.Fatalf("%d jobs, %v", len(all), err)
		}
		return fmt.Sprint(all[0].Bytes, all[0].Lines, all[0].FailLines, all[0].FailEnd, all[0].Done, all[0].Total, all[0].Failed)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, id, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	counted := fmt.Sprint(len(long), 702, []int64{1, 2}, len(failures), 700, 1000, true)
	if got := list(); got != counted {
		t.Fatalf("%s, want %s", got, counted)
	}
	write("out.log", strings.Repeat("x", len(long))) // whoever reads it says something else
	if got := list(); got != counted || starts.Load() != 2 {
		t.Errorf("helper %d has read the old output: %s", starts.Load(), got)
	}
	record := `{"v":1,"size":%d,"lines":%d,"first":0,"last":0,"end":0,"done":%d,"total":%d,"tests":false}`
	for _, planted := range []string{"{", fmt.Sprintf(record, len(long), -1, 0, 0), fmt.Sprintf(record, len(long), 7, 3, 2), fmt.Sprintf(record, 7, 7, 0, 0)} {
		write("counts.json", planted)
		if got, want := list(), fmt.Sprint(len(long), 1, []int64{}, 0, 0, 0, false); got != want {
			t.Errorf("with %s: %s, want %s", planted, got, want)
		}
	}
}

func TestHelperOfAnotherVersion(t *testing.T) {
	in, runner := io.Pipe()
	answers, out := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- Help(t.Context(), t.TempDir(), in, out) }()
	go func() { _, _ = io.WriteString(runner, `{"v":99,"secrets":["x"],"later":true}`+"\n") }()
	var a answer
	if err := json.NewDecoder(answers).Decode(&a); err != nil || a.Error == nil || !strings.Contains(a.Error.Message, "99") {
		t.Errorf("%+v, %v", a, err)
	}
	if err := <-done; err == nil {
		t.Error("it goes on")
	}

	r := Connect(func() *exec.Cmd {
		return exec.Command("/bin/sh", "-c", `read hello; echo '{"id":0,"error":{"code":"internal","message":"version 1?"}}'`)
	}, Options{})
	defer r.Close()
	if _, err := r.List(t.Context()); err == nil || !strings.Contains(err.Error(), "version 1?") {
		t.Errorf("a helper that refuses the runner: %v", err)
	}
}

// Root asks, and the helper has only the rights of the agents' user: what that user plants leads nowhere it could not go
// itself. And that user finds nothing of the runner's in it.
func TestHelperAsAnotherUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can start a helper that becomes somebody else")
	}
	const user = 1000
	base, err := os.MkdirTemp("", "jobs")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	secret := filepath.Join(base, "of-root")
	if err := errors.Join(os.Chmod(base, 0o755), os.WriteFile(secret, []byte("only root reads this\n"), 0o640)); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "jobs")
	id := storetest.Put(t, dir, command("npm test"), "ok 1\n", storetest.Ended(time.Now(), 0))
	planted := storetest.Put(t, dir, command("cat"), "", storetest.Ended(time.Now(), 0))
	piped := storetest.Put(t, dir, command("cat"), "", storetest.Ended(time.Now(), 0))
	give := func(path string) error { return os.Lchown(path, user, user) }
	if err := errors.Join(
		os.Remove(filepath.Join(dir, planted, "out.log")), os.Symlink(secret, filepath.Join(dir, planted, "out.log")),
		os.Remove(filepath.Join(dir, piped, "job.json")), syscall.Mkfifo(filepath.Join(dir, piped, "job.json"), 0o600),
		filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error { return errors.Join(err, give(path)) })); err != nil {
		t.Fatal(err)
	}

	r, helper, _ := remote(t, dir, Options{Owner: &contract.FileOwner{UID: user, GID: user}, Secrets: []string{"the-runners-own-token"}})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	got, err := r.List(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	pid := helper.Load().Process.Pid
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	for _, line := range []string{"Uid:\t1000\t1000\t1000\t1000", "Gid:\t1000\t1000\t1000\t1000", "Groups:\t", "CapPrm:\t0000000000000000"} {
		if !slices.ContainsFunc(strings.Split(string(b), "\n"), func(l string) bool { return strings.TrimRight(l, " ") == line }) {
			t.Errorf("no %q: the helper runs as\n%s%v", line, b, err)
		}
	}
	as := &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: user, Gid: user}}
	sleeper := exec.Command("/bin/sleep", "60")
	sleeper.SysProcAttr = as
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sleeper.Process.Kill(); _ = sleeper.Wait() }()
	for _, file := range []string{"environ", "maps"} { // the system guards the memory and the open files by the same rule
		look := func(pid int) error {
			cat := exec.Command("/bin/cat", fmt.Sprintf("/proc/%d/%s", pid, file))
			cat.SysProcAttr = as
			return cat.Run()
		}
		if err := look(sleeper.Process.Pid); err != nil {
			t.Errorf("a program that was started as this user is closed too, so this shows nothing: %v", err)
		}
		if look(pid) == nil {
			t.Errorf("another program of the user reads the helper's %s", file)
		}
	}
	if out, err := r.Read(ctx, id, contract.JobRead{}); err != nil || out.Text != "ok 1\n" {
		t.Errorf("%+v, %v", out, err)
	}
	for _, id := range []string{planted, piped} {
		if out, err := r.Read(ctx, id, contract.JobRead{}); err == nil {
			t.Errorf("a link or a pipe was read: %+v", out)
		}
	}
	if err := r.Seen(ctx, id, "s1", contract.JobSeen{UpTo: 5, End: true}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, id, "seen-s1.json"))
	if err != nil || st.Sys().(*syscall.Stat_t).Uid != user {
		t.Errorf("what the helper writes: %+v, %v", st, err)
	}
}
