package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	jobkeeper "github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/callertest"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// startsEnv makes the test binary a daemon that takes commands: its value is the home of a computer.
const startsEnv = "LUNAFOLD_DAEMON_TEST_STARTS"

// startsProgram is the daemon and the keeper of the tests below: this test's own program under their names.
func startsProgram() bool {
	if filepath.Base(os.Args[0]) == contract.JobShellName {
		if home := os.Getenv(slowEnv); home != "" {
			beginLate(home)
		}
		os.Exit(jobkeeper.Main(os.Args[1:]))
	}
	home := os.Getenv(startsEnv)
	if home == "" {
		return false
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM) // on Windows the control socket stops it
	defer stop()
	secrets := fakes.NewSecrets()
	_ = secrets.Set(ctx, contract.KeychainDeviceToken, testToken)
	o := testOptions(config.PathsIn(filepath.Join(home, ".lunafold")), home, secrets, toldSyncer{fakes.NewSyncer(), home}, fakes.NewAdapter())
	o.Env = daemonEnv(home)
	o.Clock, o.Logger = ahead{contract.SystemClock, home}, nil
	o.commands = func(d *Daemon) (starts.Host, startOptions) {
		dir := filepath.Join(o.Paths.Root, "jobs")
		return starts.Host{Dir: dir, Store: store.New(dir, store.Options{}), Changed: func() {}, Running: func(changed func(int)) { changed(0) },
			Shell: func(ctx context.Context, stdin io.Reader, args ...string) *exec.Cmd {
				cmd := d.jobCall(ctx, stdin, args...)
				if number(home, "slow") > 0 { // a computer on which a new program needs its time to begin
					cmd.Env = append(cmd.Env, slowEnv+"="+home)
				}
				return cmd
			}}, startOptions{Apart: func(context.Context) bool { return number(home, "apart") > 0 }}
	}
	if err := Run(ctx, o); err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	return true
}

// slowEnv makes lunafold-sh one that begins late, once the file slow says 0: its value is the home of the computer.
const slowEnv = "LUNAFOLD_DAEMON_TEST_SLOW"

// beginLate takes the input, which is gone with the daemon, says that it has it, and waits.
func beginLate(home string) {
	in, err := os.Create(filepath.Join(home, "input"))
	if err == nil {
		_, err = io.Copy(in, os.Stdin)
	}
	if err == nil {
		_, err = in.Seek(0, io.SeekStart)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(home, "called"), []byte("1"), 0o600)
	}
	for end := time.Now().Add(2 * time.Minute); err == nil && number(home, "slow") > 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			err = errors.New("the file slow never said 0")
		}
	}
	if err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	os.Stdin = in
}

// number is what a test told a daemon in a file of its home, 0 without one.
func number(home, name string) int64 {
	b, _ := os.ReadFile(filepath.Join(home, name))
	n, _ := strconv.ParseInt(string(b), 10, 64)
	return n
}

// toldSyncer is a file sync that is as far as the test says.
type toldSyncer struct {
	*fakes.Syncer
	home string
}

func (s toldSyncer) AppliedIn(string, string) (int64, string) { return number(s.home, "applied"), "" }
func (s toldSyncer) Report() []lfsync.SpaceReport {
	cfg, _, err := config.Load(filepath.Join(s.home, ".lunafold", "config.json"))
	if err != nil || number(s.home, "paused") == 0 {
		return nil
	}
	return []lfsync.SpaceReport{{SpaceID: cfg.Spaces[0].SpaceID, State: contract.SyncPaused}}
}

// ahead is a clock that jumps by the hours that the test says.
type ahead struct {
	contract.Clock
	home string
}

func (a ahead) Now() time.Time {
	return a.Clock.Now().Add(time.Duration(number(a.home, "ahead")) * time.Hour)
}

// far is a computer whose daemon is a process of its own.
type far struct {
	t       *testing.T
	router  *fakews.Router
	home    string
	spaceID string
	program string
	env     []string
	daemon  *exec.Cmd
	conns   int
	by      *callertest.Caller
}

const askerID = "dev_01jzx5k8q2w3e4r5t6y7v8b9n1"

func newFar(t *testing.T) *far {
	t.Helper()
	e := newEnv(t)
	f := &far{t: t, router: e.router, home: e.opts.Home, spaceID: e.spaceID, program: filepath.Join(e.opts.Home, "bin", "lunafold"+exeEnd)}
	f.by = callertest.New(t, contract.KindComputer, e.paths.StateDir)
	f.by.Serve(e.router.Handle, testToken)
	e.router.Handle("GET /v1/data/missing", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"files":0,"bytes":0}`) })
	e.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"projects":[]}`) })
	f.write("shell", "#!/bin/sh\necho asked >> \"$HOME/asked\"\nexec /bin/sh -c \"$4\"\n")
	f.write("work/shop/.git/HEAD", "ref: refs/heads/main\n")
	f.install()
	t.Cleanup(func() {
		seen := ""
		if t.Failed() {
			seen = f.seen()
		}
		f.kill()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if jobs, err := f.store().List(ctx); err == nil && len(jobs) > 0 {
			if err := f.store().Stop(ctx, nil, contract.JobStopperOwner, 0); err != nil {
				t.Error(err)
			}
		}
		if t.Failed() {
			for _, name := range []string{"daemon.txt", ".lunafold/logs/daemon.log"} {
				b, _ := os.ReadFile(filepath.Join(f.home, name))
				t.Logf("%s:\n%s", name, b[max(0, len(b)-4000):])
			}
			t.Logf("when it failed:\n%s", cmp.Or(seen, f.seen())) // last, since a long output loses its beginning
		}
	})
	return f
}

// seen are the files of the jobs, and the notes of the starts, which have the reason of an end.
func (f *far) seen() string {
	var out strings.Builder
	for _, dir := range []string{"jobs", "state/starts"} {
		err := filepath.WalkDir(filepath.Join(f.home, ".lunafold", filepath.FromSlash(dir)), func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			name, _ := filepath.Rel(f.home, path)
			fmt.Fprint(&out, name)
			if filepath.Ext(name) == ".json" {
				b, err := os.ReadFile(path)
				fmt.Fprintf(&out, ": %s %v", bytes.TrimSpace(b), err)
			}
			fmt.Fprintln(&out)
			return nil
		})
		if err != nil {
			fmt.Fprintln(&out, err)
		}
	}
	return out.String()
}

func (f *far) store() *store.Store {
	return store.New(filepath.Join(f.home, ".lunafold", "jobs"), store.Options{})
}

func (f *far) write(name, text string) {
	f.t.Helper()
	file := filepath.Join(f.home, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := proc.WriteProgram(func() error { return os.WriteFile(file+".new", []byte(text), 0o755) }); err != nil {
		f.t.Fatal(err)
	}
	if err := ownfile.Replace(file+".new", file); err != nil { // nobody reads half of it, and Windows waits for who reads it
		f.t.Fatal(err)
	}
}

// install puts a new file in the place of the program, as an update does.
func (f *far) install() {
	f.t.Helper()
	self, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		f.t.Fatal(err)
	}
	_ = os.Rename(f.program, f.program+".old-"+strconv.Itoa(f.conns)) // Windows lets nobody write over a program that runs
	f.write("bin/lunafold"+exeEnd, string(b))
}

func (f *far) run() {
	f.t.Helper()
	out, err := os.OpenFile(filepath.Join(f.home, "daemon.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	defer out.Close()
	f.daemon = exec.Command(f.program)
	f.daemon.Env = append(append(daemonEnv(f.home), startsEnv+"="+f.home, control.TestHooksEnv+"=1"), f.env...)
	f.daemon.Stdout, f.daemon.Stderr = out, out
	if err := f.daemon.Start(); err != nil {
		f.t.Fatal(err)
	}
	f.conns++
	f.wait("the daemon connects", func() bool { return len(f.router.Welcomed()) >= f.conns })
}

// stop ends it as its owner does, and kill without a word.
func (f *far) stop() {
	f.t.Helper()
	if err := askToStop(f); err != nil {
		f.t.Fatal(err)
	}
	_ = f.daemon.Wait()
	f.daemon = nil
}

func (f *far) kill() {
	if f.daemon == nil {
		return
	}
	_ = f.daemon.Process.Kill()
	_ = f.daemon.Wait()
	f.daemon = nil
}

func (f *far) wait(what string, is func() bool) {
	f.t.Helper()
	for end := time.Now().Add(time.Minute); !is(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			f.t.Fatalf("it did not come: %s", what)
		}
	}
}

// ask starts a command there and gives the answer.
func (f *far) ask(id, command string) contract.JobStartResult {
	f.t.Helper()
	answers := func() int { return len(fakews.OfType[*contract.AckMsg](f.router)) }
	n := answers()
	m := f.by.Start(contract.JobStartMsg{JobID: id, SpaceID: f.spaceID, Cwd: "shop", Command: command, Seq: 5})
	if err := f.router.Push(m); err != nil {
		f.t.Fatal(err)
	}
	var r contract.JobStartResult
	f.wait("an answer to the start", func() bool {
		for _, a := range fakews.OfType[*contract.AckMsg](f.router)[n:] {
			if f.by.Read(a.Result, contract.OfStart, id, m.Ask, &r) {
				return true
			}
		}
		return false
	})
	return r
}

// startNote is what the tests read of a note.
type startNote struct {
	State, Why, Text string
	EndedAt, EndSeq  int64
}

// is waits until the note of a start says state, and gives the reason of an end.
func (f *far) is(id, state string) (why, text string) {
	f.t.Helper()
	n := f.note(id, state)
	return n.Why, n.Text
}

func (f *far) note(id, state string) (n startNote) {
	f.t.Helper()
	f.wait(id+" "+state, func() bool {
		b, _ := os.ReadFile(filepath.Join(f.home, ".lunafold", "state", "starts", id+".json"))
		n = startNote{}
		return json.Unmarshal(b, &n) == nil && n.State == state
	})
	return n
}

func (f *far) lines() string {
	b, _ := os.ReadFile(filepath.Join(f.home, "work", "shop", "starts.log"))
	return strings.ReplaceAll(string(b), "\r", "")
}

func (f *far) ids() (ids []string) {
	jobs, err := f.store().List(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	for _, j := range jobs {
		ids = append(ids, j.JobID)
	}
	return ids
}

// A start that waits and a command that runs outlive the end of the daemon and a new program in its place: one line, one id.
func TestAStartOutlivesTheDaemon(t *testing.T) {
	for name, end := range map[string]func(*far){"it is stopped": (*far).stop, "it is killed": (*far).kill} {
		t.Run(name, func(t *testing.T) {
			f := newFar(t)
			f.run()
			if r := f.ask(jobA, longRun); r.State != contract.JobStartWaits || r.Waits != "files" {
				t.Fatalf("%+v", r)
			}
			end(f)
			f.install()
			f.run()
			if r := f.ask(jobA, longRun); r.State != contract.JobStartWaits || f.lines() != "" {
				t.Fatalf("after a new daemon: %+v, %q", r, f.lines())
			}
			f.write("applied", "5")
			f.wait("the command", func() bool { return f.lines() == "began\n" })
			f.is(jobA, "started")

			end(f)
			f.install()
			asked := func() int64 {
				if st, err := os.Stat(filepath.Join(f.home, "asked")); err == nil {
					return st.Size()
				}
				return 0
			}
			before := asked()
			f.run()
			if !onPC { // Windows gives the variables itself: there is no shell that could say that it was asked
				f.wait("the values of the shell that a running command can show", func() bool { return asked() > before })
			}
			if r := f.ask(jobA, longRun); r.State != contract.JobStartRuns {
				t.Fatalf("the same start again: %+v", r)
			}
			f.write("work/shop/go", "")
			f.wait("its end", func() bool { return strings.HasSuffix(f.lines(), "over\n") })
			if ids := f.ids(); f.lines() != "began\nover\n" || !slices.Equal(ids, []string{jobA}) {
				t.Fatalf("%q, jobs %v", f.lines(), ids)
			}
		})
	}
}

// The daemon ends while the command is being started on a slow computer, and the next one cannot find out what became of it. Then
// the command begins after all: it runs once, and nobody hears any more that it ended.
func TestACommandBeginsAfterItsDaemon(t *testing.T) {
	f := newFar(t)
	f.write("slow", "1")
	f.write("applied", "5")
	f.run()
	f.ask(jobA, longRun)
	f.wait("lunafold-sh", func() bool { return number(f.home, "called") > 0 })
	f.kill()
	f.run()
	if why, _ := f.is(jobA, "ended"); why != "unknown" || f.lines() != "" {
		t.Fatalf("%q, %q", why, f.lines())
	}
	f.write("slow", "0")
	f.wait("the command", func() bool { return f.lines() == "began\n" })
	if n := f.note(jobA, "started"); n != (startNote{State: "started"}) {
		t.Errorf("the note keeps an end that never was: %+v", n)
	}
	if r := f.ask(jobA, longRun); r.State != contract.JobStartRuns {
		t.Errorf("the same start again: %+v", r)
	}
	f.write("work/shop/go", "")
	f.wait("its end", func() bool { return strings.HasSuffix(f.lines(), "over\n") })
	f.wait("the note of its end", func() bool { return f.note(jobA, "started").EndedAt > 0 })
	if ids := f.ids(); f.lines() != "began\nover\n" || !slices.Equal(ids, []string{jobA}) {
		t.Errorf("%q, jobs %v", f.lines(), ids)
	}
}

// The switch counts at each moment: before a start, while it waits, and not for a command that runs.
func TestTheSwitchAndADaemon(t *testing.T) {
	f := newFar(t)
	takes := func(yes bool) {
		t.Helper()
		if err := config.Update(filepath.Join(f.home, ".lunafold", "config.json"), func(c *contract.LaptopConfig) error { c.RunJobs = &yes; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	f.write("apart", "1")
	f.run()
	if r := f.ask(jobB, longRun); r.State != contract.JobStartRefused || r.Why != contract.JobStartOffHere {
		t.Fatalf("a company's computer: %+v", r)
	}
	takes(false)
	if r := f.ask(jobB, longRun); r.State != contract.JobStartRefused || r.Why != contract.JobStartOffHere {
		t.Fatalf("off: %+v", r)
	}
	takes(true)
	if r := f.ask(jobA, longRun); r.State != contract.JobStartWaits {
		t.Fatalf("on: %+v", r)
	}
	takes(false)
	if why, text := f.is(jobA, "ended"); why != "target" || text == "" {
		t.Fatalf("off while it waits: %q, %q", why, text)
	}
	f.write("applied", "5")
	takes(true)
	const jobC = "job_01jzx5k8q2w3e4r5t6y7v8b9n3"
	if r := f.ask(jobB, longRun); r.State != contract.JobStartRefused || r.Why != contract.JobStartOffHere {
		t.Fatalf("an id that was refused runs later: %+v", r)
	}
	f.ask(jobC, longRun)
	f.is(jobC, "started")
	takes(false)
	time.Sleep(2500 * time.Millisecond) // two looks
	f.write("work/shop/go", "")
	f.wait("the end of the one that ran", func() bool { return strings.HasSuffix(f.lines(), "over\n") })
	if ids := f.ids(); f.lines() != "began\nover\n" || !slices.Equal(ids, []string{jobC}) {
		t.Fatalf("%q, jobs %v", f.lines(), ids)
	}
}

// What ends a start before its command, and leaves nothing behind that runs later.
func TestAStartThatEndsWithoutItsCommand(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(f *far)
		why  string
	}{
		{"a paused sync", func(f *far) { f.write("paused", "1") }, "files"},
		{"a clock that is a day further", func(f *far) { f.write("ahead", "25") }, "files"},
		{"the computer started anew", func(f *far) {
			f.kill()
			f.env = []string{node.TestBootIDEnv + "=another"}
			f.run()
		}, "target"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFar(t)
			f.run()
			f.ask(jobA, longRun)
			f.is(jobA, "waits")
			c.do(f)
			if why, text := f.is(jobA, "ended"); why != c.why || text == "" {
				t.Fatalf("%q, %q", why, text)
			}
			f.write("paused", "0")
			f.write("applied", "5")
			f.stop()
			f.run()
			if r := f.ask(jobA, longRun); r.State != contract.JobStartRefused || r.Why != contract.JobStartOver || f.lines() != "" || len(f.ids()) != 0 {
				t.Fatalf("%+v, %q, jobs %v", r, f.lines(), f.ids())
			}
		})
	}
}
