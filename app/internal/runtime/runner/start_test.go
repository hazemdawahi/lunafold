//go:build darwin || linux

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/callertest"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
)

// startSyncer says of a folder what the fake says of its space.
type startSyncer struct{ *fakes.Syncer }

func (s startSyncer) AppliedIn(ns, _ string) (int64, string) { return s.AppliedSeq(ns), "" }
func (startSyncer) DownloadedBytes(string) int64             { return 0 }

// startRig is a server that takes commands, with the project shop in its space and the values of valuesRig. What lunafold-sh gets
// on its input is written to begin.
type startRig struct {
	g     *rig
	h     *valuesHub
	shop  string
	begin string
	args  atomic.Value
	r     *runner
	asked atomic.Int64 // how often the router heard GET /v1/data/missing
	by    *callertest.Caller
}

func newStartRig(t *testing.T) *startRig {
	t.Helper()
	g, h, shop, _ := valuesRig(t)
	s := &startRig{g: g, h: h, shop: shop, begin: filepath.Join(t.TempDir(), "begin.json"), by: h.by}
	g.syncer.SetApplied("spc_1", 7)
	g.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) { return startSyncer{g.syncer}, nil }
	g.router.Handle("GET /v1/data/missing", func(w http.ResponseWriter, _ *http.Request) {
		s.asked.Add(1)
		_ = json.NewEncoder(w).Encode(contract.DataMissing{})
	})
	jobs := filepath.Join(g.data, "jobs")
	g.opts.commands = func(r *runner) starts.Host {
		s.r = r
		return starts.Host{Dir: jobs, Changed: r.jobs.Changed, Store: store.New(jobs, store.Options{}), Shell: func(ctx context.Context, in io.Reader, args ...string) *exec.Cmd {
			s.args.Store(args)
			c := exec.CommandContext(ctx, "/bin/sh", "-c", `cat > "$0.new" && mv "$0.new" "$0" && echo `+keeper.Began, s.begin)
			c.Stdin = in
			return c
		}}
	}
	return s
}

func (s *startRig) msg() *contract.JobStartMsg {
	return &contract.JobStartMsg{JobID: contract.NewID(contract.IDPrefixJob, time.Now()), SpaceID: "spc_1", Cwd: "shop", Command: "make train", Seq: 5}
}

func (s *startRig) ask(t *testing.T, m *contract.JobStartMsg) {
	t.Helper()
	if a, err := s.r.commands.starts.Handle(context.Background(), s.by.Start(*m)); err != nil || !s.waits(a, m) {
		t.Fatalf("the answer is %+v, %v", a, err)
	}
}

// waits says that the server signed "waits" as its answer to this start.
func (s *startRig) waits(a contract.SignedAnswer, m *contract.JobStartMsg) bool {
	var said contract.AnswerText
	var r contract.JobStartResult
	if a.Answer == nil || json.Unmarshal([]byte(a.Answer.Text), &said) != nil || said.Job != m.JobID {
		return false
	}
	_, err := s.by.W.M[0].Check(contract.PurposeAnswer, *a.Answer)
	return err == nil && json.Unmarshal(said.Result, &r) == nil && r.State == contract.JobStartWaits
}

func (s *startRig) note(id string) string {
	return filepath.Join(s.g.data, "state", "starts", id+".json")
}

func (s *startRig) says(id string) string {
	text, _ := s.r.commands.starts.Said(context.Background(), id, 0)
	return text
}

// given is what the command got.
func (s *startRig) given(t *testing.T) (b keeper.Begin) {
	t.Helper()
	eventually(t, "the command", func() bool {
		data, err := os.ReadFile(s.begin)
		return err == nil && json.Unmarshal(data, &b) == nil
	})
	return b
}

// A project that never had a session here: its values wait for the owner's yes, however long, and the command gets the
// environment of an agent there.
func TestAStartWaitsForTheYes(t *testing.T) {
	s := newStartRig(t)
	s.h.starts(t)
	s.g.run(t)
	eventually(t, "ready", func() bool { return s.g.health(t).State == StateReady })
	if caps := s.g.router.Hellos()[0].Capabilities; caps[len(caps)-1] != contract.CapabilityJobStart {
		t.Fatalf("hello says %v", caps)
	}
	m := s.msg()
	m.Git = &contract.GitAuthor{Name: "Mona Lisa", Email: "mona@example.com"}
	sent := s.by.Start(*m)
	// The hub's own "he said that it goes without them" is no word of his.
	sent.WithoutEnv = true
	if err := s.g.router.Push(sent); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the question", func() bool { return s.says(m.JobID) == "waiting for your yes to use the .env values of shop" })
	if f := s.r.working(); !slices.Contains(f, contract.DataProject{SpaceID: "spc_1", Root: "shop"}) {
		t.Fatalf("the server works in %v", f)
	}
	eventually(t, "the signed report by which a computer asks", func() bool {
		return slices.ContainsFunc(fakews.OfType[*contract.DeviceStatusMsg](s.g.router), func(d *contract.DeviceStatusMsg) bool {
			var r contract.ReportText // not by signed.Report: a computer drops a job of a workspace called spc_1
			if d.Status.Report == nil || json.Unmarshal([]byte(d.Status.Report.Text), &r) != nil {
				return false
			}
			_, err := s.by.W.M[0].Check(contract.PurposeJobs, *d.Status.Report)
			return err == nil && len(r.Jobs) == 1 && r.Jobs[0].JobID == m.JobID && r.Jobs[0].Waits == "env"
		})
	})
	// Nothing that the hub says gives the yes: only a list does, and the command begins by itself.
	s.h.set("A=s3cret-1\n", nil)
	if err := s.g.router.Push(&contract.ValuesChangedMsg{}); err != nil {
		t.Fatal(err)
	}
	s.r.values.Ready(context.Background(), "spc_1", "shop")
	if _, err := os.Stat(s.begin); !errors.Is(err, os.ErrNotExist) || s.says(m.JobID) != "waiting for your yes to use the .env values of shop" {
		t.Fatalf("the hub's word began it: %q", s.says(m.JobID))
	}
	if err := s.g.router.Push(&contract.TrustChangedMsg{N: s.h.allow("shop").List + 1}); err != nil {
		t.Fatal(err)
	}
	b := s.given(t)
	if !fileIs(filepath.Join(s.shop, ".env"), "A=s3cret-1\n")() {
		t.Error("the command began without the values")
	}
	if b.Record.Command != "make train" || b.Record.Cwd != s.shop || b.Record.RunID != nil || b.First != "" {
		t.Errorf("the job is %+v, %q", b.Record, b.First)
	}
	for _, kv := range []string{"GIT_AUTHOR_NAME=Mona Lisa", "GIT_AUTHOR_EMAIL=mona@example.com", "GIT_COMMITTER_NAME=Mona Lisa", "GIT_COMMITTER_EMAIL=mona@example.com"} {
		if !slices.Contains(b.Env, kv) {
			t.Errorf("no %s in the environment", kv)
		}
	}
	all := strings.Join(b.Env, "\n")
	if !strings.Contains(all, "PATH=") || !strings.Contains(all, "HOME=") || strings.Contains(all, "s3cret") || strings.Contains(all, "FAKE") {
		t.Errorf("the environment: %s", all)
	}
	if args := s.args.Load().([]string); len(args) != 3 || args[0] != "__start" || args[2] != "machine" {
		t.Errorf("lunafold-sh gets %v", args)
	}
}

func TestAStartWithoutTheValues(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *startRig, *contract.JobStartMsg){
		"said now": func(_ *testing.T, _ *startRig, m *contract.JobStartMsg) { m.WithoutEnv = true },
		"in a folder of the project": func(t *testing.T, s *startRig, m *contract.JobStartMsg) {
			if err := errors.Join(os.MkdirAll(filepath.Join(s.shop, "web"), 0o755), os.MkdirAll(filepath.Join(s.shop, ".git"), 0o755),
				os.WriteFile(filepath.Join(s.shop, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)); err != nil {
				t.Fatal(err)
			}
			m.WithoutEnv, m.Cwd = true, "shop/web"
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStartRig(t)
			s.h.starts(t)
			s.g.run(t)
			eventually(t, "ready", func() bool { return s.g.health(t).State == StateReady })
			m := s.msg()
			change(t, s, m)
			s.ask(t, m)
			b := s.given(t)
			if b.First != "[Lunafold: this runs without the .env values of shop.]" || slices.ContainsFunc(b.Env, func(kv string) bool { return strings.HasPrefix(kv, "GIT_") }) {
				t.Errorf("it begins with %q and %v", b.First, b.Env)
			}
		})
	}
}

// usesSyncer is the file sync of a server that has a list of projects. Use gives its answers in their order, and then waits until
// the test lets the project come.
type usesSyncer struct {
	startSyncer
	answers []error
	asked   *atomic.Int32
	come    chan struct{}
}

func (s usesSyncer) Use(ctx context.Context, ns, folder string) error {
	n := int(s.asked.Add(1))
	if ns != "spc_1" || folder != "shop" {
		return contract.NewError(contract.CodeInvalidRequest, "sync: asked for "+ns+" "+folder)
	}
	if n <= len(s.answers) {
		return s.answers[n-1]
	}
	select {
	case <-s.come:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A server has only the projects that ran there: a start brings its own first, and says what the owner can do when it cannot come.
func TestAStartBringsItsProject(t *testing.T) {
	coming := contract.NewError(contract.CodeUnavailable, "shop is still on its way to gpu-box.")
	unknown := contract.NewError(contract.CodeNotFound, "sync: unknown namespace spc_1")
	const news, files = "gpu-box gets this project now. A server has only the projects that ran there.", "waiting for your files"
	for name, c := range map[string]struct {
		list        []string // what the server has
		answers     []error
		waits, ends string // what it says meanwhile, or when nothing begins
	}{
		"a new one":                   {list: []string{}, answers: []error{coming}, waits: news},
		"one that is there at once":   {list: []string{}, waits: news},
		"one that it had":             {list: []string{"shop"}, answers: []error{coming}, waits: files},
		"one in a group that it had":  {list: []string{""}, answers: []error{coming}, waits: files},
		"the file sync has not begun": {list: []string{}, answers: []error{unknown, unknown}, waits: news},
		"one that is gone": {list: []string{}, answers: []error{contract.NewError(contract.CodeNotFound, "shop is not in your folder any more. Was it renamed?")},
			ends: "shop is not in your folder any more. Was it renamed?"},
		"a paused sync": {list: []string{}, answers: []error{contract.NewError(contract.CodeInvalidState, "sync: spc_1 is paused (user)").WithDetails(map[string]any{"pausedReason": "user"})},
			ends: "The files do not come to gpu-box: its sync is paused."},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStartRig(t)
			s.g.syncer.StatusValue = []contract.NamespaceSyncStatus{{Namespace: "spc_1", Projects: c.list}}
			sync := usesSyncer{startSyncer: startSyncer{s.g.syncer}, answers: c.answers, asked: new(atomic.Int32), come: make(chan struct{})}
			s.g.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) { return sync, nil }
			s.g.run(t)
			eventually(t, "ready", func() bool { return s.g.health(t).State == StateReady })
			m := s.msg()
			m.WithoutEnv = true
			s.ask(t, m)
			if c.ends != "" {
				eventually(t, "its end", func() bool { return s.says(m.JobID) == c.ends })
			} else {
				eventually(t, "its words", func() bool { return int(sync.asked.Load()) > len(c.answers) && s.says(m.JobID) == c.waits })
			}
			if _, err := os.Stat(s.begin); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("the command began without its project")
			}
			if c.ends != "" {
				return
			}
			close(sync.come)
			s.given(t)
			if n := int(sync.asked.Load()); n < len(c.answers)+2 { // the last time right before the command
				t.Errorf("the file sync was asked %d times", n)
			}
		})
	}
}

// comes are big files on their way here, by project.
type comes struct {
	node.BigFiles
	files map[string][]contract.ComingFile
}

func (c comes) Coming(spaceID, project string) []contract.ComingFile {
	return c.files[spaceID+" "+project]
}

// Only the big files of its own project move the clock of a start.
func TestBigFilesOnTheirWay(t *testing.T) {
	c := &commands{}
	if got := c.moved("spc_1", "shop"); got != 0 {
		t.Errorf("a server without big files: %d", got)
	}
	c.data = comes{files: map[string][]contract.ComingFile{"spc_1 shop": {{Left: 5}, {Left: 7}}, "spc_1 other": {{Left: 100}}}}
	if got := c.moved("spc_1", "shop"); got != -12 {
		t.Errorf("two files, and one of another project: %d", got)
	}
}

// A stop of the server ends what waits, and the next runner does not begin it.
func TestAStopEndsWhatWaits(t *testing.T) {
	s := newStartRig(t)
	s.h.starts(t)
	cancel, done := s.g.run(t)
	eventually(t, "ready", func() bool { return s.g.health(t).State == StateReady })
	m := s.msg()
	s.ask(t, m)
	eventually(t, "the question", func() bool { return strings.Contains(s.says(m.JobID), "your yes") })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s.h.starts(t, "shop")
	hellos := len(s.g.router.Hellos())
	s.g.run(t)
	eventually(t, "ready again", func() bool { return len(s.g.router.Hellos()) > hellos && s.g.health(t).State == StateReady })
	if got := s.says(m.JobID); got != "gpu-box was told to stop." {
		t.Fatalf("it says %q", got)
	}
	if _, err := os.Stat(s.begin); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the command began")
	}
}

// A server that the router refused for good stays up and begins nothing. A start that waited there would keep every update away
// (machine.md §6.3): install.sh looks for a note with these words.
func TestARefusedServerHasNothingThatWaits(t *testing.T) {
	const waits = `"state":"waits"`
	refuse := func(s *startRig) { // a list without this server, that a computer of the owner signed
		s.by.Remove()
		s.g.router.Refuse(func(h *contract.DeviceHelloMsg) (contract.Message, websocket.StatusCode) {
			return &contract.ErrorMsg{ReplyTo: h.ID, Code: contract.CodeUnauthorized, Message: "no"}, contract.CloseUnauthorized
		})
	}
	for name, begin := range map[string]func(*testing.T, *startRig) (id string, done chan error){
		"while it runs": func(t *testing.T, s *startRig) (string, chan error) {
			_, done := s.g.run(t)
			eventually(t, "ready", func() bool { return s.g.health(t).State == StateReady })
			m := s.msg()
			s.ask(t, m)
			eventually(t, "the question", func() bool { return strings.Contains(s.says(m.JobID), "your yes") })
			if raw, err := os.ReadFile(s.note(m.JobID)); !strings.Contains(string(raw), waits) {
				t.Fatalf("the note is %q, %v", raw, err)
			}
			refuse(s)
			s.g.router.Drop(contract.CloseUnauthorized)
			return m.JobID, done
		},
		"at its next start": func(t *testing.T, s *startRig) (string, chan error) {
			id := contract.NewID(contract.IDPrefixJob, time.Now())
			writeTestFile(t, s.note(id), `{"v":1,"jobId":"`+id+`","spaceId":"spc_1","cwd":"shop","command":"make","by":"`+s.by.ID()+`","list":1,`+waits+`}`)
			refuse(s)
			_, done := s.g.run(t)
			return id, done
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStartRig(t)
			s.h.starts(t)
			id, done := begin(t, s)
			select {
			case err := <-done:
				if !errors.Is(err, ErrStopped) || errors.Is(err, ErrGone) { // a new list can come (trust.md §3.5)
					t.Fatalf("it ended with %v", err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("it did not end")
			}
			if raw, err := os.ReadFile(s.note(id)); err != nil || strings.Contains(string(raw), waits) || !strings.Contains(string(raw), `"why":"target"`) {
				t.Errorf("the note is %q, %v", raw, err)
			}
			if _, err := os.Stat(s.begin); !errors.Is(err, os.ErrNotExist) {
				t.Error("the command began")
			}
		})
	}
}

// The zero Host is no commands at all.
func TestNoCommandsWithoutAKeeper(t *testing.T) {
	r := &runner{}
	if err := r.newCommands(starts.Host{}); err != nil || r.commands != nil || r.commands.jobStarts() != nil {
		t.Fatal("there are some", err)
	}
	said := []contract.Capability{contract.CapabilityData}
	if got := r.commands.caps(said); len(got) != 1 || len(r.commands.folders()) != 0 {
		t.Fatalf("they say %v", got)
	}
	r.commands.on(nil, nil, nil)
	r.commands.run(context.Background())
	r.commands.stopping()
	if got := (&commands{}).caps(nil); !slices.Equal(got, []contract.Capability{contract.CapabilityJobStart}) {
		t.Fatalf("a device without big files says %v", got)
	}
}

// The server that people get (data-moves.md §2.1): it takes a command and says nothing of big files, also to a router that says it
// knows them. The command begins when its files are here, and nobody is asked about big ones.
func TestAStartWithoutBigFiles(t *testing.T) {
	s := newStartRig(t)
	s.g.opts.BigFiles = false
	s.g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Data = true
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "dev", DavName: "dev"}}
	})
	s.g.run(t)
	eventually(t, "ready", func() bool { return s.g.health(t).State == StateReady })
	if caps := s.g.router.Hellos()[0].Capabilities; !slices.Contains(caps, contract.CapabilityJobStart) || slices.Contains(caps, contract.CapabilityData) {
		t.Fatalf("hello says %v", caps)
	}
	m := s.msg()
	if err := s.g.router.Push(s.by.Start(*m)); err != nil {
		t.Fatal(err)
	}
	if b := s.given(t); b.Record.JobID != m.JobID {
		t.Fatalf("another command began: %q", b.Record.JobID)
	}
	if n := s.asked.Load(); n != 0 {
		t.Errorf("the router was asked %d times about big files", n)
	}
	if _, err := os.Lstat(filepath.Join(s.g.data, "state", "data.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("there are records of big files: %v", err)
	}
}

func (y *yard) forStart(since time.Time) ([]projectenv.Step, error) {
	return y.ReadyFor(context.Background(), engine.ReadyRequest{SpaceID: "spc_1", Cwd: "shop", SessionID: "job_1", Trusted: func(context.Context) bool { return true }}, since)
}

// What failed before the start was asked for is tried once more, and the second failure is the answer. Packages that stay older
// than the project's files are too.
func TestReadyForAStart(t *testing.T) {
	for name, bad := range map[string]projectenv.Step{
		"a failure":    {What: "Packages (npm)", State: machine.Failed, Why: "no such package"},
		"old packages": {What: "Packages (npm)", State: machine.There, Old: true},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			y.set(func() { y.result.Steps[1] = bad })
			if steps, err := y.forStart(y.clock.Now()); err != nil || y.runs() != 1 || len(steps) != 2 || steps[1].State != bad.State || steps[1].Old != bad.Old {
				t.Fatalf("%d runs: %+v, %v", y.runs(), steps, err)
			}
			since := y.clock.Now()
			y.clock.Advance(time.Second)
			if _, err := y.forStart(since); err != nil || y.runs() != 1 { // it is of this start
				t.Fatalf("%d runs, %v", y.runs(), err)
			}
			since = y.clock.Now()
			y.clock.Advance(time.Second)
			if steps, err := y.forStart(since); err != nil || y.runs() != 2 || steps[1].Why != bad.Why { // it is from before this one
				t.Fatalf("%d runs, %v", y.runs(), err)
			}
			good := newYard(t).result
			y.set(func() { y.result = good })
			y.clock.Advance(time.Second)
			since = y.clock.Now()
			y.clock.Advance(time.Second)
			if steps, err := y.forStart(since); err != nil || y.runs() != 3 || slices.ContainsFunc(steps, func(s projectenv.Step) bool { return s.State == machine.Failed || s.Old }) {
				t.Fatalf("%d runs: %+v, %v", y.runs(), steps, err)
			}
			if _, err := y.forStart(y.clock.Now().Add(time.Hour)); err != nil || y.runs() != 3 {
				t.Fatalf("what is good is made again: %d runs, %v", y.runs(), err)
			}
		})
	}
	t.Run("files on their way", func(t *testing.T) {
		y := newYard(t)
		y.projects.arrived = func(context.Context, string) error { return errNotHere }
		if steps, err := y.forStart(y.clock.Now()); !errors.Is(err, engine.ErrNotYet) {
			t.Fatalf("%+v, %v", steps, err)
		}
		y.projects.arrived = func(context.Context, string) error { return nil }
		eventually(t, "the packages", func() bool {
			y.clock.Advance(time.Minute)
			steps, err := y.forStart(y.clock.Now())
			return err == nil && len(steps) == 2
		})
	})
	t.Run("files that the hub says are missing", func(t *testing.T) {
		y := newYard(t)
		y.projects.lacks = func(context.Context, project) string { return "some can be missing here" }
		if steps, err := y.forStart(y.clock.Now()); err != nil || slices.ContainsFunc(steps, func(s projectenv.Step) bool { return s.State == machine.Failed }) {
			t.Fatalf("%+v, %v", steps, err)
		}
	})
}

func TestDoing(t *testing.T) {
	for what, want := range map[string]string{"": "looking at the packages", "Packages (uv)": "installing packages (uv)", "Node 22": "installing Node 22", "Postgres": "starting Postgres",
		"Setup script": "running .lunafold/setup.sh"} {
		if got := doing(what); got != want {
			t.Errorf("%q: %q", what, got)
		}
	}
}
