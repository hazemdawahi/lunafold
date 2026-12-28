//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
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
		os.Exit(jobkeeper.Main(os.Args[1:]))
	}
	home := os.Getenv(startsEnv)
	if home == "" {
		return false
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	secrets := fakes.NewSecrets()
	_ = secrets.Set(ctx, contract.KeychainDeviceToken, testToken)
	o := testOptions(config.PathsIn(filepath.Join(home, ".lunafold")), home, secrets, toldSyncer{fakes.NewSyncer(), home}, fakes.NewAdapter())
	o.Env = []string{"HOME=" + home, "SHELL=" + filepath.Join(home, "shell"), "PATH=/usr/bin:/bin"}
	o.Clock, o.Logger = ahead{contract.SystemClock, home}, nil
	o.commands = func(d *Daemon) (starts.Host, startOptions) {
		dir := filepath.Join(o.Paths.Root, "jobs")
		return starts.Host{Dir: dir, Store: store.New(dir, store.Options{}), Changed: func() {}, Running: func(changed func(int)) { changed(0) },
			Shell: func(ctx context.Context, stdin io.Reader, args ...string) *exec.Cmd {
				self, _ := os.Executable()
				cmd := exec.CommandContext(ctx, self, args...)
				cmd.Args[0] = contract.JobShellName
				if number(home, "slow") > 0 { // a computer on which a new program needs its time to begin
					cmd = exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", slowly, "sh"}, args...)...)
				}
				cmd.Stdin, cmd.Env = stdin, o.Env
				cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
				return cmd
			}}, startOptions{Apart: func(context.Context) bool { return number(home, "apart") > 0 }}
	}
	if err := Run(ctx, o); err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	return true
}

// slowly is lunafold-sh that begins when the test takes slow away. It says when it is there.
const slowly = `printf 1 > "$HOME/called"; while [ -e "$HOME/slow" ]; do sleep 0.1; done; exec "$HOME/bin/` + contract.JobShellName + `" "$@"`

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
}

const askerID = "dev_01jzx5k8q2w3e4r5t6y7v8b9n1"

func newFar(t *testing.T) *far {
	t.Helper()
	e := newEnv(t)
	f := &far{t: t, router: e.router, home: e.opts.Home, spaceID: e.spaceID, program: filepath.Join(e.opts.Home, "bin", "lunafold")}
	e.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"devices":[{"deviceId":"`+askerID+`","name":"MacBook Air","kind":"laptop"}]}`)
	})
	e.router.Handle("GET /v1/data/missing", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"files":0,"bytes":0}`) })
	e.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"projects":[]}`) })
	f.write("shell", "#!/bin/sh\necho asked >> \"$HOME/asked\"\nexec /bin/sh -c \"$4\"\n")
	f.write("work/shop/.git/HEAD", "ref: refs/heads/main\n")
	f.install()
	t.Cleanup(func() {
		f.stop(syscall.SIGKILL)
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
		}
	})
	return f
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
	if err := os.Rename(file+".new", file); err != nil { // nobody reads half of it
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
	f.write("bin/lunafold", string(b))
}

func (f *far) run() {
	f.t.Helper()
	out, err := os.OpenFile(filepath.Join(f.home, "daemon.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	defer out.Close()
	f.daemon = exec.Command(f.program)
	f.daemon.Env = append([]string{"HOME=" + f.home, "PATH=/usr/bin:/bin", startsEnv + "=" + f.home, control.TestHooksEnv + "=1"}, f.env...)
	f.daemon.Stdout, f.daemon.Stderr = out, out
	if err := f.daemon.Start(); err != nil {
		f.t.Fatal(err)
	}
	f.conns++
	f.wait("the daemon connects", func() bool { return len(f.router.Welcomed()) >= f.conns })
}

func (f *far) stop(sig syscall.Signal) {
	if f.daemon == nil {
		return
	}
	_ = f.daemon.Process.Signal(sig)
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
	if err := f.router.Push(&contract.JobStartMsg{JobID: id, SpaceID: f.spaceID, Cwd: "shop", Command: command, Seq: 5,
		From: contract.JobFrom{DeviceID: askerID}}); err != nil {
		f.t.Fatal(err)
	}
	var r contract.JobStartResult
	f.wait("an answer to the start", func() bool {
		for _, a := range fakews.OfType[*contract.AckMsg](f.router)[n:] {
			if json.Unmarshal(a.Result, &r) == nil && r.JobID == id {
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
	return string(b)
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

// longRun writes a line when it begins, and one when the test lets it end.
const longRun = "echo began >> starts.log; while [ ! -e go ]; do sleep 0.1; done; echo over >> starts.log"

// A start that waits and a command that runs outlive the end of the daemon and a new program in its place: one line, one id.
func TestAStartOutlivesTheDaemon(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		t.Run(sig.String(), func(t *testing.T) {
			f := newFar(t)
			f.run()
			if r := f.ask(jobA, longRun); r.State != contract.JobStartWaits || r.Waits != "files" {
				t.Fatalf("%+v", r)
			}
			f.stop(sig)
			f.install()
			f.run()
			if r := f.ask(jobA, longRun); r.State != contract.JobStartWaits || f.lines() != "" {
				t.Fatalf("after a new daemon: %+v, %q", r, f.lines())
			}
			f.write("applied", "5")
			f.wait("the command", func() bool { return f.lines() == "began\n" })
			f.is(jobA, "started")

			f.stop(sig)
			f.install()
			asked := func() int64 { st, _ := os.Stat(filepath.Join(f.home, "asked")); return st.Size() }
			before := asked()
			f.run()
			f.wait("the values of the shell that a running command can show", func() bool { return asked() > before })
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
	if err := os.Symlink("lunafold", filepath.Join(f.home, "bin", contract.JobShellName)); err != nil {
		t.Fatal(err)
	}
	f.write("slow", "1")
	f.write("applied", "5")
	f.run()
	f.ask(jobA, longRun)
	f.wait("lunafold-sh", func() bool { return number(f.home, "called") > 0 })
	time.Sleep(200 * time.Millisecond) // it has its input
	f.stop(syscall.SIGKILL)
	f.run()
	if why, _ := f.is(jobA, "ended"); why != "unknown" || f.lines() != "" {
		t.Fatalf("%q, %q", why, f.lines())
	}
	if err := os.Remove(filepath.Join(f.home, "slow")); err != nil {
		t.Fatal(err)
	}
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
	f.ask(jobB, longRun)
	f.is(jobB, "started")
	takes(false)
	time.Sleep(2500 * time.Millisecond) // two looks
	f.write("work/shop/go", "")
	f.wait("the end of the one that ran", func() bool { return strings.HasSuffix(f.lines(), "over\n") })
	if ids := f.ids(); f.lines() != "began\nover\n" || !slices.Equal(ids, []string{jobB}) {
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
			f.stop(syscall.SIGKILL)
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
			f.stop(syscall.SIGTERM)
			f.run()
			if r := f.ask(jobA, longRun); r.State != contract.JobStartRefused || r.Why != contract.JobStartOver || f.lines() != "" || len(f.ids()) != 0 {
				t.Fatalf("%+v, %q, jobs %v", r, f.lines(), f.ids())
			}
		})
	}
}

// The command has what the owner's shell exports, and no file of this computer does.
func TestTheEnvironmentIsInNoFile(t *testing.T) {
	const mark = "Zq7-marked-value-of-the-shell"
	f := newFar(t)
	secret := filepath.Join(t.TempDir(), "value") // outside of the home that is searched
	if err := os.WriteFile(secret, []byte(mark), 0o600); err != nil {
		t.Fatal(err)
	}
	f.write("shell", "#!/bin/sh\nFROM_SHELL=$(cat '"+secret+"')\nexport FROM_SHELL\necho \"$FROM_SHELL\"\nexec /bin/sh -c \"$4\"\n")
	f.write("applied", "5")
	f.run()
	f.ask(jobA, `echo "${#FROM_SHELL}" >> starts.log`)
	f.wait("the command", func() bool { return f.lines() != "" })
	f.is(jobA, "started")
	f.stop(syscall.SIGTERM)
	if want := strconv.Itoa(len(mark)) + "\n"; f.lines() != want {
		t.Fatalf("the command did not have it: %q", f.lines())
	}
	files := 0
	if err := filepath.WalkDir(f.home, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() || path == f.program { // the program is this test, with the mark in it
			return err
		}
		b, err := os.ReadFile(path)
		if files++; bytes.Contains(b, []byte(mark)) {
			t.Errorf("%s has it", path)
		}
		return err
	}); err != nil || files < 5 {
		t.Fatal(files, err)
	}
}
