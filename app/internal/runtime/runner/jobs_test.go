//go:build !windows

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/callertest"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/jobhost"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// jobsOf are the jobs of a server whose data folder is data. Its helper and its keepers are this test's own program (TestMain).
type jobsOf struct {
	t         *testing.T
	exe, data string
	as        *contract.FileOwner // nil: this process's own user
}

func withJobs(t *testing.T, g *rig) jobsOf {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	g.opts.Executable = exe
	if err := os.MkdirAll(jobsDir(g.data), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jobs.StopJobs(context.Background(), jobsDir(g.data), nil, contract.JobStopperOwner, 0) })
	return jobsOf{t: t, exe: exe, data: g.data}
}

// start starts a command in dir as an agent does whose run is over: its reader leaves at once, and the job goes on.
func (s jobsOf) start(dir, command string) contract.Job {
	s.t.Helper()
	s.launch(dir, command)
	return s.jobs()[0]
}

func (s jobsOf) launch(dir, command string) {
	s.t.Helper()
	rec, err := contract.Marshal(contract.JobRunRecord{V: 1, RunID: contract.NewID(contract.IDPrefixRun, time.Now()), Agent: "claude",
		Jobs: jobsDir(s.data), Cwd: dir, Space: dir, StartedAt: time.Now().UnixMilli()})
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		s.t.Fatal(err)
	}
	run := filepath.Join(s.data, "run")
	writeTestFile(s.t, run, fmt.Sprintf("%-8s%-8s\n%s\n", contract.JobWordReply, "", rec))
	cmd := &exec.Cmd{Path: s.exe, Args: []string{contract.JobShellName, ": && eval '" + command + "'"}, Dir: dir,
		Env: []string{"HOME=" + s.data, "PATH=" + os.Getenv("PATH"), contract.JobRunEnv + "=" + run, "GORACE=atexit_sleep_ms=0"}}
	asUser(cmd, s.as)
	cmd.Cancel = nil
	if out, err := cmd.CombinedOutput(); !strings.Contains(string(out), "The command goes on as job_") {
		s.t.Fatalf("the job did not start: %v\n%s", err, out)
	}
}

func (s jobsOf) jobs() []contract.Job {
	s.t.Helper()
	all, err := store.New(jobsDir(s.data), store.Options{}).List(s.t.Context())
	if err != nil || len(all) == 0 {
		s.t.Fatalf("%d jobs, %v", len(all), err)
	}
	return all
}

// lastJobs is the last list that the server signed, nil without one. The status itself names no job any more.
func lastJobs(t *testing.T, r *fakews.Router, c *callertest.Caller) (l []contract.JobRef) {
	for _, m := range fakews.OfType[*contract.DeviceStatusMsg](r) {
		if m.Status.Jobs != nil {
			t.Error("a list of jobs that nobody signed")
		}
		if m.Status.Report != nil {
			if jobs := c.Jobs(m.Status.Report); jobs != nil {
				l = jobs
			}
		}
	}
	return l
}

// answer is what the device says to the one question with this kind of answer. It is asked again when the connection ended
// meanwhile, as when the runner takes a new token.
func answer[T any](t *testing.T, r *fakews.Router, m contract.Message, is func(json.RawMessage, *T) bool) (out T) {
	t.Helper()
	before, got := len(fakews.OfType[*contract.AckMsg](r)), false
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); {
		if r.Push(m) == nil {
			r.WaitFor(5*time.Second, func([]contract.Message) bool {
				for _, a := range fakews.OfType[*contract.AckMsg](r)[before:] {
					got = got || is(a.Result, &out)
				}
				return got || !r.Connected()
			})
		}
		if got {
			return out
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no answer to %s", m.MsgType())
	return out
}

// A server says at its start that it has no job. It lists those that it finds, also of the runner before, and answers for them.
// The end of the runner ends none.
func TestAServersJobs(t *testing.T) {
	g := newRig(t, nil)
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces = []contract.Space{{SpaceID: signtest.SpaceID, Name: "demo", DavName: "demo"}}
	})
	s := withJobs(t, g)
	c := callertest.New(t, contract.KindServer, filepath.Join(g.data, "state"))
	c.Serve(g.router.Handle, machineToken)
	cancel, done := g.run(t)
	eventually(t, "the empty list", func() bool { l := lastJobs(t, g.router, c); return l != nil && len(l) == 0 })
	cancel()
	<-done
	j := s.start(filepath.Join(g.data, "work", "demo"), "while :; do echo "+machineToken+"; sleep 0.2; done")
	cancel, done = g.run(t)
	named := func(what string, ok func(r contract.JobRef) bool) {
		t.Helper()
		if !g.router.WaitFor(40*time.Second, func([]contract.Message) bool {
			l := lastJobs(t, g.router, c)
			return len(l) == 1 && l[0].JobID == j.JobID && ok(l[0])
		}) {
			t.Fatalf("%s: %+v", what, lastJobs(t, g.router, c))
		}
	}
	named("the runner behind it", func(r contract.JobRef) bool { return r.SpaceID == signtest.SpaceID && r.EndedAt == nil })
	tail := int64(1000)
	got := answer[contract.JobReadResult](t, g.router, &contract.JobReadMsg{JobID: j.JobID, For: contract.JobForOwner, Tail: &tail},
		func(ack json.RawMessage, r *contract.JobReadResult) bool { // what a page reads is not signed
			return strings.Contains(string(ack), `"job"`) && json.Unmarshal(ack, r) == nil
		})
	if !strings.Contains(got.Text, "[redacted]") || strings.Contains(got.Text, machineToken) {
		t.Errorf("%q", got.Text)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if now := s.jobs()[0]; now.State != contract.JobRunning || now.StopAsked != nil {
		t.Fatalf("behind the runner: %+v", now)
	}
	g.run(t)
	stop := c.Stop(j.JobID)
	stopped := answer(t, g.router, stop, func(ack json.RawMessage, r *contract.JobStopResult) bool {
		return c.Read(ack, contract.OfStop, j.JobID, stop.Ask, r)
	})
	if stopped.Job.EndedAt == nil || stopped.Job.StoppedBy != contract.JobStopperOwner {
		t.Errorf("%+v", stopped.Job)
	}
	named("its end", func(r contract.JobRef) bool { return r.EndedAt != nil })
	// This runner's list named the job only a moment ago, so its end goes behind the list with the end.
	g.router.WaitFor(40*time.Second, func([]contract.Message) bool { return len(fakews.OfType[*contract.JobEndedMsg](g.router)) > 0 })
	ends := fakews.OfType[*contract.JobEndedMsg](g.router)
	if len(ends) != 1 || ends[0].JobID != j.JobID || ends[0].Text != "" {
		t.Fatalf("%d ends", len(ends))
	}
	if end, ok := c.End(ends[0]); !ok || end.Text == "" || strings.Contains(end.Text, machineToken) {
		t.Errorf("signed: %v, %q", ok, end.Text)
	}
}

// power.md §11.5: a job is a program under its own name, which holds a stop up. Once the owner agreed, the server ends it as his
// Stop, and what it wrote on its way out is saved with the rest.
func TestAStopEndsTheJobs(t *testing.T) {
	p := newPowerRig(t)
	s := withJobs(t, p.rig)
	last := filepath.Join(p.dir, "last.txt")
	j := s.start(p.dir, `npm() { trap "echo saved > `+last+`; exit 0" TERM; while :; do sleep 0.1; done; }; npm run train`)
	p.start()
	p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
	busy := p.want(0, contract.OffSave, contract.OffBusy)
	if len(busy.Programs) != 1 || busy.Programs[0].Since != j.StartedAt || strings.Contains(busy.Programs[0].Name, "keeper") {
		t.Fatalf("held up by %+v", busy.Programs)
	}
	n := len(p.states(0))
	p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny, EndPrograms: true})
	if !p.router.WaitFor(40*time.Second, func([]contract.Message) bool {
		return slices.ContainsFunc(p.states(n), func(st contract.OffState) bool { return st.State == contract.OffSaved })
	}) {
		t.Fatalf("not saved: %+v", p.states(n))
	}
	if j = s.jobs()[0]; j.End == nil || j.End.StoppedBy != contract.JobStopperOwner {
		t.Errorf("the job: %+v", j)
	}
	if _, ok := p.hub.Entry("spc_1", "last.txt"); !ok {
		t.Error("what the job saved at its end is not with the hub")
	}
	if st := p.states(n); len(st[len(st)-1].Programs) != 0 {
		t.Errorf("behind the end: %+v", st[len(st)-1].Programs)
	}
}

// A command that began right before the stop, which no look at the jobs has seen yet, is ended and saved like the others.
func TestAStopEndsAJobThatHasJustBegun(t *testing.T) {
	p := newPowerRig(t)
	s := withJobs(t, p.rig)
	c := callertest.New(t, contract.KindServer, filepath.Join(p.data, "state"))
	c.Serve(p.router.Handle, machineToken)
	p.start()
	eventually(t, "the first look, without a job", func() bool { return lastJobs(t, p.router, c) != nil })
	last := filepath.Join(p.dir, "last.txt")
	s.start(p.dir, `npm() { trap "echo saved > `+last+`; exit 0" TERM; while :; do sleep 0.1; done; }; npm run train`)
	p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny, EndPrograms: true})
	if st := p.want(0, contract.OffSave, contract.OffSaved); len(st.Programs) != 0 {
		t.Errorf("behind the end: %+v", st.Programs)
	}
	if j := s.jobs()[0]; j.End == nil || j.End.StoppedBy != contract.JobStopperOwner {
		t.Errorf("the job: %+v", j)
	}
	if _, ok := p.hub.Entry("spc_1", "last.txt"); !ok {
		t.Error("what the job saved at its end is not with the hub")
	}
}

// The router refused this server for good, and the inner process died before its status could say so. The next one finds no
// token and a code that is over. It says the same, so that the outer process ends the jobs of a server that its owner has
// removed (machine.md §1.5).
func TestARemovedServerWithoutATokenIsGone(t *testing.T) {
	g := newRig(t, func(e *Env) { e.MachineToken, e.EnrollCode = "", joinCode })
	withJobs(t, g).start(filepath.Join(g.data, "work"), "sleep 300")
	g.router.Handle("POST /v1/enroll", func(w http.ResponseWriter, _ *http.Request) {
		hubJSON(w, 401, contract.ErrorResponse{Error: contract.NewError(contract.CodeCodeInvalid, "no").Body()})
	})
	_, done := g.run(t)
	select {
	case err := <-done:
		if !errors.Is(err, ErrGone) {
			t.Errorf("it ended with %v, so the outer process starts it again beside the job", err)
		}
	case <-time.After(20 * time.Second):
		t.Error("it waits for another code, and the job of a removed server goes on")
	}
}

// What a server's stop does with the jobs, without the runner around it.
func TestEndOfTheJobs(t *testing.T) {
	now := time.Now()
	fake := fakes.NewJobStore(time.Now)
	fake.Put(contract.Job{JobRecord: contract.JobRecord{JobID: "job_01a", Cwd: "/work/a", StartedAt: now.UnixMilli()}, State: contract.JobRunning, Name: "naïve build", WorkedAt: now.UnixMilli()})
	fake.Put(contract.Job{JobRecord: contract.JobRecord{JobID: "job_01b", Cwd: "/elsewhere", StartedAt: now.UnixMilli() - 5}, State: contract.JobRunning, WorkedAt: now.UnixMilli()})
	fake.SetOutput("job_01a", "its last word\n")
	var ends []string
	r := &runner{log: slog.New(slog.DiscardHandler)}
	r.jobs = jobhost.New(jobhost.Options{Store: fake, Send: func() { r.jobs.List() }, Spaces: func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: "spc_1", Path: "/work/a"}} },
		Book: signtest.New(t, contract.KindComputer, contract.KindServer).M[1],
		Tell: func(_ context.Context, m *contract.JobEndedSignedMsg) error {
			var said contract.ReportText
			if err := json.Unmarshal([]byte(m.Signed.Text), &said); err != nil || said.End == nil {
				t.Errorf("%q, %v", m.Signed.Text, err)
				return nil
			}
			ends = append(ends, m.JobID+" "+said.End.Text)
			return nil
		}})
	if !r.jobsBusy() {
		t.Error("nobody has looked, and the server may end by itself")
	}
	stop := r.startJobs(t.Context())
	defer stop()
	eventually(t, "the first look", func() bool { _, known := r.jobs.Runs(); return known })
	if programs, _ := r.jobPrograms(); !reflect.DeepEqual(programs, []contract.PowerProgram{{Name: "a command", Since: now.UnixMilli() - 5}, {Name: "na?ve build", Since: now.UnixMilli()}}) {
		t.Errorf("%+v", programs)
	}
	runs, _ := r.jobs.Runs()

	gone, back := context.WithCancel(t.Context())
	back()
	r.endJobs(gone, runs) // the stop was taken back meanwhile
	if stops, _ := fake.Recorded(); len(stops) != 0 {
		t.Fatalf("%+v", stops)
	}
	over, done := context.WithTimeout(t.Context(), 0) // the sessions took all their time
	defer done()
	words := make(chan struct{})
	go func() { defer close(words); r.lastWords(t.Context()) }()
	r.endJobs(over, runs)
	stops, _ := fake.Recorded()
	if len(stops) != 1 || stops[0].By != contract.JobStopperOwner || stops[0].Grace != contract.MachineJobsStopS*time.Second || len(stops[0].JobIDs) != 2 {
		t.Errorf("%+v", stops)
	}
	select {
	case <-words:
	case <-time.After(40 * time.Second):
		t.Fatal("the last words do not end")
	}
	if !slices.Equal(ends, []string{"job_01a its last word\n"}) {
		t.Errorf("%q", ends)
	}
	eventually(t, "a server without work", func() bool { return !r.jobsBusy() })
}

// The unit makes the container again when the server is quiet (machine.md §7.9): a start that waits would be gone with it, and
// a list that nobody has read yet may hold a command that runs.
func TestAServerWithAStartThatWaitsIsNotQuiet(t *testing.T) {
	r := &runner{data: t.TempDir(), log: slog.New(slog.DiscardHandler), n: &node.Node{Engine: &engine.Engine{}}}
	r.jobs = jobhost.New(jobhost.Options{Store: fakes.NewJobStore(time.Now), Send: func() {}, Spaces: func() []contract.LocalSpace { return nil }})
	var waits atomic.Bool
	waits.Store(true)
	r.jobs.Starts = someStart{waits: &waits}
	if r.quiet() {
		t.Error("nobody has looked at its commands yet, and the server says that it is quiet")
	}
	defer r.startJobs(t.Context())()
	eventually(t, "the first look", func() bool { _, known := r.jobs.Runs(); return known })
	if r.quiet() {
		t.Error("a start waits, and the server says that it is quiet")
	}
	waits.Store(false)
	r.jobs.Changed()
	eventually(t, "a quiet server", r.quiet)
}

// someStart is one start, for as long as waits says so.
type someStart struct {
	contract.JobStarts
	waits *atomic.Bool
}

func (s someStart) List() []contract.JobRef {
	if !s.waits.Load() {
		return nil
	}
	return []contract.JobRef{{JobID: "job_01w", SpaceID: "spc_1", Waits: "files"}}
}

// The word "saved" of a server comes right behind the end of its jobs. It names none of them, also when nobody but the stop
// itself has looked at them again (power.md §11.5).
func TestAStopNamesNoJobThatItEnded(t *testing.T) {
	fake := fakes.NewJobStore(time.Now)
	fake.Put(contract.Job{JobRecord: contract.JobRecord{JobID: "job_01a", StartedAt: 1}, State: contract.JobRunning})
	r := &runner{log: slog.New(slog.DiscardHandler)}
	r.jobs = jobhost.New(jobhost.Options{Store: fake, Send: func() {}, Spaces: func() []contract.LocalSpace { return nil }})
	r.jobs.Refresh(t.Context())
	before, _ := r.jobPrograms()
	runs, _ := r.jobs.Runs()
	r.endJobs(t.Context(), runs)
	if behind, _ := r.jobPrograms(); len(before) != 1 || len(behind) != 0 {
		t.Errorf("before %+v, behind %+v", before, behind)
	}
}

// Only the keeper of a job is none of the programs. No other process hides behind its arguments.
func TestKeepersOf(t *testing.T) {
	proc := t.TempDir()
	put := func(pid, comm string, args ...string) {
		writeTestFile(t, filepath.Join(proc, pid, "comm"), comm+"\n")
		writeTestFile(t, filepath.Join(proc, pid, "cmdline"), strings.Join(args, "\x00")+"\x00")
	}
	put("10", "job-keeper", "job-keeper", "__keep", "\x00\x00\x00\x00", "job_01a", "machine")
	put("11", "job-keeper", "job-keeper", "__keep", "", "job_01gone")
	put("12", "node", "node", "server.js")
	put("13", "job-keeper", "job-keeper", "__keep")
	put("self", "x", "__keep", "", "job_01a")
	runs := []contract.Job{{JobRecord: contract.JobRecord{JobID: "job_01a"}}}
	if got := keepersOf(proc, nil); len(got) != 0 {
		t.Errorf("without a job: %v", got)
	}
	if got := keepersOf(proc, runs); !maps.Equal(got, map[int]string{10: "job-keeper"}) {
		t.Errorf("%v", got)
	}
}

// The folder of the jobs is made at every start, for their user alone, and a link in its place is refused.
func TestTheFolderOfTheJobs(t *testing.T) {
	yes := true
	owners := map[string]int{}
	r := &runner{data: filepath.Join(t.TempDir(), "data"), o: Options{Chown: &yes, Lchown: func(path string, uid, _ int) error { owners[path] = uid; return nil }}}
	for range 2 {
		if err := r.makeDataDirs(); err != nil {
			t.Fatal(err)
		}
		st, err := os.Lstat(jobsDir(r.data))
		if err != nil || st.Mode().Perm() != 0o700 || owners[jobsDir(r.data)] != LunaUID || owners[filepath.Dir(jobsDir(r.data))] != 0 {
			t.Fatalf("%v, %v, %v", st, err, owners)
		}
		if err := os.Chmod(jobsDir(r.data), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.Remove(jobsDir(r.data)), os.Symlink(t.TempDir(), jobsDir(r.data))); err != nil {
		t.Fatal(err)
	}
	if err := r.makeDataDirs(); err == nil {
		t.Error("a link in the place of the folder is taken")
	}
}

// lunafold-sh gets what an agent has, as the agents' user, and none of the runner's own variables.
func TestTheCallOfAJob(t *testing.T) {
	t.Setenv("LUNAFOLD_MACHINE_TOKEN", machineToken)
	t.Setenv("SOMETHING", "of the runner")
	yes := true
	r := &runner{o: Options{Executable: "/usr/local/bin/lunafold", Chown: &yes}, projects: &projects{path: "/usr/bin:/data/npm-global/bin"}}
	r.layout.Profile.Home = "/home/luna"
	cmd := r.jobCall(t.Context(), strings.NewReader("{}"), "__stop", "x")
	if cmd.Path != "/usr/local/bin/lunafold" || !slices.Equal(cmd.Args, []string{contract.JobShellName, "__stop", "x"}) || cmd.Stdin == nil {
		t.Errorf("%q %q", cmd.Path, cmd.Args)
	}
	if !slices.Contains(cmd.Env, "HOME=/home/luna") || !slices.Contains(cmd.Env, "PATH=/usr/bin:/data/npm-global/bin") || slices.ContainsFunc(cmd.Env, func(kv string) bool {
		return strings.HasPrefix(kv, "LUNAFOLD_") || strings.HasPrefix(kv, "SOMETHING")
	}) {
		t.Errorf("%q", cmd.Env)
	}
	if c := cmd.SysProcAttr.Credential; c == nil || c.Uid != LunaUID || c.Gid != LunaGID || len(c.Groups) != 0 {
		t.Errorf("%+v", c)
	}
}
