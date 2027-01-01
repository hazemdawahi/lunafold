package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/callertest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// wall is a clock that a test moves.
type wall struct {
	contract.Clock
	mu  sync.Mutex
	now time.Time
}

func (w *wall) Now() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now }
func (w *wall) jump(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

// startSyncer is the file sync of the tests with what a start asks of it.
type startSyncer struct {
	*fakes.Syncer
	applied atomic.Int64
	asked   atomic.Value // the folder that AppliedIn was asked for last
	report  atomic.Pointer[lfsync.SpaceReport]
}

func (s *startSyncer) AppliedIn(_, folder string) (int64, string) {
	s.asked.Store(folder)
	return s.applied.Load(), ""
}
func (s *startSyncer) Report() []lfsync.SpaceReport {
	if r := s.report.Load(); r != nil {
		return []lfsync.SpaceReport{*r}
	}
	return nil
}

// noJobs is a store without a command.
type noJobs struct{ contract.JobStore }

func (noJobs) List(context.Context) ([]contract.Job, error) { return nil, nil }
func (noJobs) Watch(ctx context.Context, _ func()) error    { <-ctx.Done(); return nil }

func keepsNothing() starts.Host {
	return starts.Host{Dir: "/nowhere", Store: noJobs{}, Changed: func() {}, Running: func(changed func(int)) { changed(0) },
		Shell: func(ctx context.Context, _ io.Reader, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "false")
		}}
}

func readText(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// here is a daemon that takes commands, with a project shop in its folder.
type here struct {
	*env
	d     *Daemon
	sync  *startSyncer
	clock *wall
	work  string
}

func startHere(t *testing.T, o startOptions) *here {
	t.Helper()
	e := newEnv(t)
	h := &here{env: e, sync: &startSyncer{Syncer: e.syncer}, clock: &wall{Clock: contract.SystemClock, now: time.Now()}, work: filepath.Join(filepath.Dir(e.paths.Root), "work")}
	e.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) { return h.sync, nil }
	e.opts.Env = []string{"HOME=" + e.opts.Home, "SHELL=/bin/sh", "PATH=/usr/bin:/bin"}
	e.opts.commands = func(d *Daemon) (starts.Host, startOptions) { h.d = d; return keepsNothing(), o }
	h.write(t, "shop/.git/HEAD", "ref: refs/heads/main\n")
	e.start(t)
	h.d.commands.clock = h.clock
	return h
}

func (h *here) write(t *testing.T, name, text string) {
	t.Helper()
	file := filepath.Join(h.work, filepath.FromSlash(name))
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(text), 0o644)); err != nil {
		t.Fatal(err)
	}
}

func (h *here) start(cwd string) starts.Start {
	project, _, _ := strings.Cut(cwd, "/")
	return starts.Start{JobStartMsg: contract.JobStartMsg{JobID: jobA, SpaceID: h.spaceID, Cwd: cwd, Command: "make", Seq: 5}, Project: project, Dir: filepath.Join(h.work, cwd)}
}

func (h *here) config(t *testing.T, change func(*contract.LaptopConfig) error) {
	t.Helper()
	if err := config.Update(h.paths.ConfigFile, change); err != nil {
		t.Fatal(err)
	}
}

// A computer that keeps no command says so by leaving the capability out, and passes big files on all the same. A Windows PC says
// all of it or nothing.
func TestWhoTakesCommands(t *testing.T) {
	e := newEnv(t)
	e.opts.commands = func(*Daemon) (starts.Host, startOptions) { return starts.Host{}, startOptions{} }
	e.start(t)
	caps := e.router.Hellos()[0].Capabilities
	if slices.Contains(caps, contract.CapabilityJobStart) || slices.Contains(caps, contract.CapabilityDataRelay) == (runtime.GOOS == "windows") {
		t.Errorf("nothing keeps commands: %v", caps)
	}
	h := startHere(t, startOptions{})
	if caps := h.router.Hellos()[0].Capabilities; caps[len(caps)-1] != contract.CapabilityJobStart {
		t.Errorf("it takes commands: %v", caps)
	}
	if got := h.d.commands.caps([]contract.Capability{contract.CapabilityACP}); !slices.Contains(got, contract.CapabilityJobStart) {
		t.Errorf("without big files: %v", got)
	}
}

// The computer that people get (data-moves.md §2.1): it takes commands and says nothing of big files, also to a router that says it
// knows them. It opens no records of them, and a start asks nobody about them.
func TestTakesCommandsWithoutBigFiles(t *testing.T) {
	e := newEnv(t)
	e.opts.BigFiles = false
	e.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) { w.Data = true })
	var d *Daemon
	e.opts.commands = func(of *Daemon) (starts.Host, startOptions) { d = of; return keepsNothing(), startOptions{} }
	e.start(t)
	caps := e.router.Hellos()[0].Capabilities
	if !slices.Contains(caps, contract.CapabilityJobStart) || !slices.Contains(caps, contract.CapabilityJobs) ||
		slices.Contains(caps, contract.CapabilityData) || slices.Contains(caps, contract.CapabilityDataRelay) {
		t.Errorf("it says %v", caps)
	}
	if p := d.commands.place(); p.Said != nil || p.Look != nil || p.Unseen != nil || d.data != nil {
		t.Errorf("a start asks about big files: %+v", p)
	}
	for _, left := range []string{filepath.Join(e.paths.StateDir, "data.db"), filepath.Join(e.paths.Root, "data"), filepath.Join(e.paths.SecretsDir, "data")} {
		if _, err := os.Lstat(left); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is there: %v", left, err)
		}
	}
}

// The switch stands in the computer's own file, and counts at once.
func TestTheSwitchForCommands(t *testing.T) {
	var apart, slow atomic.Bool
	var asked atomic.Int64
	h := startHere(t, startOptions{Apart: func(ctx context.Context) bool {
		if asked.Add(1); slow.Load() {
			<-ctx.Done()
			return false
		}
		return apart.Load()
	}})
	is := func(what string, want bool, questions int64) {
		t.Helper()
		if got := h.d.commands.allowed(t.Context()); got != want || asked.Load() != questions {
			t.Errorf("%s: %v after %d questions, want %v after %d", what, got, asked.Load(), want, questions)
		}
	}
	slow.Store(true)
	is("nobody can say it in time", true, 1)
	slow.Store(false)
	apart.Store(true)
	is("a company manages it", false, 2)
	h.clock.jump(23 * time.Hour)
	is("on the same day", false, 2)
	set := func(v *bool) { h.config(t, func(c *contract.LaptopConfig) error { c.RunJobs = v; return nil }) }
	yes, no := true, false
	set(&yes)
	is("the owner switched it on", true, 2)
	apart.Store(false)
	set(&no)
	is("the owner switched it off", false, 2)
	set(nil)
	h.clock.jump(time.Hour)
	is("the next day", true, 3)
	h.d.commands.o.Apart = nil
	is("nobody asks", true, 3)
	text := readText(t, h.paths.ConfigFile)
	for _, broken := range []string{text[:len(text)/2], strings.Replace(text, `"version": 1`, `"runJobs": "no", "version": 1`, 1)} {
		if err := os.WriteFile(h.paths.ConfigFile, []byte(broken), 0o600); err != nil || broken == text {
			t.Fatal(err)
		}
		is("a file that nobody can read", false, 3)
	}
	if err := os.Remove(h.paths.ConfigFile); err != nil {
		t.Fatal(err)
	}
	is("no file", false, 3)
}

func TestFilesOfAStart(t *testing.T) {
	h := startHere(t, startOptions{})
	is := func(what, cwd, want string) {
		t.Helper()
		seq, err := h.d.commands.files(t.Context(), h.start(cwd))
		var ended *starts.Ended
		switch {
		case want == "" && (err != nil || seq != 5):
			t.Errorf("%s: %d, %v", what, seq, err)
		case want != "" && (!errors.As(err, &ended) || ended.Why != "files" || ended.Text != want):
			t.Errorf("%s: %v", what, err)
		}
		if h.sync.asked.Load() != "shop" {
			t.Errorf("%s: it looked at %v, and a command uses files beside its folder", what, h.sync.asked.Load())
		}
	}
	state := func(s contract.SyncState, w ...contract.Warning) {
		h.sync.report.Store(&lfsync.SpaceReport{SpaceID: h.spaceID, State: s, Warnings: w})
	}
	is("nothing is known", "shop", "")
	state(contract.SyncSyncing, contract.Warning{Code: contract.WarnUnsafePath, Details: map[string]any{"rule": "case"}})
	is("they come", "shop/new", "")
	state(contract.SyncPaused)
	is("a pause", "shop", "The sync is paused on Test Mac. To go on, type there: lunafold sync resume")
	state(contract.SyncPausedRootMissing)
	is("no folder", "shop", "The folder work is missing on Test Mac.")
	full := contract.Warning{Code: contract.WarnUnsafePath, Details: map[string]any{"rule": "disk_full"}}
	state(contract.SyncError, full)
	is("a full disk", "shop", "The disk of Test Mac is too full for the files.")
	h.sync.applied.Store(5)
	is("a full disk, and the files are there", "shop", "")
	is("the folder went", "shop/new", "The folder new is not on Test Mac.")
	h.config(t, func(c *contract.LaptopConfig) error {
		c.Spaces[0].SpaceID = contract.NewID(contract.IDPrefixSpace, time.Now().Add(time.Hour))
		return nil
	})
	is("another folder is linked", "shop", "The folder of this project does not sync on Test Mac any more.")
}

func TestValuesOfAStart(t *testing.T) {
	var brought []string
	var fails atomic.Bool
	h := startHere(t, startOptions{Bring: func(_ context.Context, spaceID, folder string) error {
		brought = append(brought, spaceID+" "+folder)
		if fails.Load() {
			return errors.New("not now")
		}
		return nil
	}})
	var view atomic.Pointer[contract.ValuesView]
	h.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) {
		if v := view.Load(); v != nil {
			_ = json.NewEncoder(w).Encode(v)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeForbidden, Message: "no"}})
	})
	is := func(what string, want ...string) {
		t.Helper()
		notes, err := h.d.commands.values(t.Context(), h.start("shop/web"), nil)
		if err != nil || !slices.Equal(notes, want) {
			t.Errorf("%s: %v %v, want %v", what, notes, err, want)
		}
	}
	file := func(root, name string, names ...string) contract.ValuesFile {
		return contract.ValuesFile{ValuesFileRef: contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: h.spaceID, Root: root}, Name: name}, Names: names}
	}
	h.write(t, "shop/web/x", "")
	is("the router does not say")
	view.Store(&contract.ValuesView{})
	is("no values")
	view.Store(&contract.ValuesView{Files: []contract.ValuesFile{file("other", ".env", "A")}})
	is("another project")
	view.Store(&contract.ValuesView{Files: []contract.ValuesFile{file("shop", ".env", "A", "B")}})
	is("nothing is here", "env")
	h.write(t, "shop/.env", "A=1\n")
	is("one is not here", "env")
	h.write(t, "shop/web/.env.local", "B=\"2\"\n")
	is("they are in two files")
	h.write(t, "shop/.env.test", "C=")
	unreadable(t, filepath.Join(h.work, "shop", ".env.test"))
	view.Store(&contract.ValuesView{Files: []contract.ValuesFile{file("shop", ".env", "A", "B"), file("shop", ".env.test", "C")}})
	is("one that nobody can read")
	h.d.commands.o.Bring = nil
	is("nobody brings")
	h.d.commands.o.Bring = func(context.Context, string, string) error { return errors.New("not now") }
	is("they do not come")
	if len(brought) != 7 || brought[0] != h.spaceID+" shop/web" {
		t.Errorf("brought %v", brought)
	}
	files := []contract.ValuesFile{file("shop", ".env", "A")}
	if !lacksNames(files, nil, nil, false) || lacksNames(files, nil, nil, true) {
		t.Error("a project with more files than anybody looks at lacks nothing that is known")
	}
}

// An older value never runs in silence: the start waits while the hub is away, and the first line names a file that keeps its own value.
func TestOlderValuesOfAStart(t *testing.T) {
	var bring error
	var own []contract.ValuesFileRef
	h := startHere(t, startOptions{Bring: func(context.Context, string, string) error { return bring }, Own: func() []contract.ValuesFileRef { return own }})
	shop := contract.ValuesProject{SpaceID: h.spaceID, Root: "shop"}
	ref := func(name string) contract.ValuesFileRef {
		return contract.ValuesFileRef{ValuesProject: shop, Name: name}
	}
	at := func(ms int64) *int64 { return &ms }
	files := []contract.ValuesFile{{ValuesFileRef: ref(".env"), Names: []string{"A"}}}
	h.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.ValuesView{Files: files})
	})
	h.write(t, "shop/.env", "A=1\n")
	first := func(want string) {
		t.Helper()
		s := h.start("shop")
		if _, err := h.d.commands.values(t.Context(), s, func(starts.State) {}); err != nil {
			t.Fatal(err)
		}
		if _, got, err := h.d.commands.env(t.Context(), s); err != nil || got != want {
			t.Errorf("it begins with %q, %v; want %q", got, err, want)
		}
		if _, got, _ := h.d.commands.env(t.Context(), h.start("shop")); got != "" {
			t.Errorf("the next command begins with %q", got)
		}
	}
	first("")
	own = []contract.ValuesFileRef{{ValuesProject: contract.ValuesProject{SpaceID: h.spaceID, Root: "blog"}, Name: ".env"}}
	first("") // of another project
	own = append(own, ref(".env"))
	first("[Lunafold: .env on Test Mac keeps values of its own, which can be older than yours. Change them there.]")
	own = nil
	files[0].By, files[0].Edited = "dev_air", at(20)
	files[0].On = []contract.ValuesOn{{DeviceID: h.d.Node.DeviceID(), At: 10}}
	first("[Lunafold: .env on Test Mac keeps values of its own, which can be older than yours. Change them there.]")
	files[0].On[0].At = 30
	first("")
	files[0].On[0].Edited = at(17) // it took that text, and the clock over there is behind the one here
	first("[Lunafold: .env on Test Mac keeps values of its own, which can be older than yours. Change them there.]")
	files[0].On[0].Edited = at(20)
	first("")
	bring = errors.New("a disk that does not answer")
	first("[Lunafold: Nobody knows whether the .env values on Test Mac are the newest.]")

	bring = contract.NewError(contract.CodeUnavailable, "the hub is away")
	said := ""
	if _, err := h.d.commands.values(t.Context(), h.start("shop"), func(s starts.State) { said = s.Text }); !contract.IsCode(err, contract.CodeUnavailable) || said != "waiting for the .env values" {
		t.Errorf("without the hub it says %q and ends with %v", said, err)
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
	c := &commands{d: &Daemon{}}
	is := func(what string, want int64) {
		t.Helper()
		if got := c.moved("spc_1", "shop"); got != want {
			t.Errorf("%s: %d, want %d", what, got, want)
		}
	}
	is("a daemon without big files", 0)
	files := map[string][]contract.ComingFile{"spc_1 shop": {{Left: 5}, {Left: 7}}, "spc_1 other": {{Left: 100}}, "spc_2 shop": {{Left: 100}}}
	c.d.data = comes{files: files}
	is("two files", -12)
	files["spc_1 other"][0].Left, files["spc_2 shop"][0].Left = 1, 1
	is("another project's come", -12)
	files["spc_1 shop"][0].Left = 1
	is("its own come", -8)
	delete(files, "spc_1 shop")
	is("they are here", 0)
}

func TestPackagesOfAStart(t *testing.T) {
	h := startHere(t, startOptions{})
	home := h.opts.Home
	const project, lock = "[project]\nname = \"p\"\nversion = \"1\"\nrequires-python = \">=3.12\"\n", "version = 1\nrequires-python = \">=3.12\"\n"
	uv := map[string]string{"pyproject.toml": project, "uv.lock": lock}
	npm := map[string]string{"package.json": `{"name":"p","version":"1.0.0"}`, "package-lock.json": `{"name":"p","lockfileVersion":3,"packages":{}}`}
	for i, c := range []struct {
		what  string
		files map[string]string
		more  map[string]string
		cwd   string
		note  bool
	}{
		{"no project of any kind", map[string]string{"train.sh": "x"}, nil, "", false},
		{"uv", uv, nil, "", true},
		{"uv, below", uv, nil, "src/deep", true},
		{"uv with its folder", uv, map[string]string{".venv/pyvenv.cfg": "x"}, "", false},
		{"uv with its folder of Windows", uv, map[string]string{".venv/Scripts/python.exe": "x"}, "", false},
		{"uv, a folder of his", uv, map[string]string{"my-env/pyvenv.cfg": "x"}, "", false},
		{"uv, conda in the project", uv, map[string]string{"envs/conda-meta/history": "x"}, "", false},
		{"uv, a file for conda", uv, map[string]string{"environment.yml": "name: x\n"}, "", false},
		{"requirements that nobody installs", map[string]string{"requirements.txt": "torch\n"}, nil, "", false},
		{"npm", npm, nil, "", true},
		{"npm with its folder", npm, map[string]string{"node_modules/x/package.json": "{}"}, "", false},
		{"npm without a lock file", map[string]string{"package.json": npm["package.json"]}, nil, "", false},
		{"go", map[string]string{"go.mod": "module x\n\ngo 1.27\n", "go.sum": ""}, nil, "", false},
	} {
		name := "p" + string(rune('a'+i))
		h.write(t, name+"/.git/HEAD", "ref: refs/heads/main\n")
		h.write(t, filepath.Join(name, c.cwd, "x"), "")
		for _, files := range []map[string]string{c.files, c.more} {
			for file, text := range files {
				h.write(t, name+"/"+file, text)
			}
		}
		h.packages(t, c.what, filepath.ToSlash(filepath.Join(name, c.cwd)), c.note)
	}

	// Two parts in one project: the command's own folder counts, and from above them all of them do.
	for file, text := range npm {
		h.write(t, "two/web/"+file, text)
	}
	for file, text := range uv {
		h.write(t, "two/api/"+file, text)
	}
	h.write(t, "two/.git/HEAD", "ref: refs/heads/main\n")
	h.write(t, "two/api/.venv/pyvenv.cfg", "x")
	h.packages(t, "the part that has them", "two/api", false)
	h.packages(t, "the part that lacks them", "two/web", true)
	h.packages(t, "above both", "two", true)

	// Environments that conda, Poetry and Pipenv keep in places of their own.
	h.write(t, "../.conda/environments.txt", "/opt/conda\n/opt/conda/envs/pb\n")
	h.packages(t, "conda has one of that name", "pb", false)
	h.packages(t, "and none of this one", "pc/src/deep", true)
	pipenv := "../.local/share/virtualenvs"
	if runtime.GOOS == "windows" {
		pipenv = "../.virtualenvs"
	}
	h.write(t, pipenv+"/pc-Ab12/pyvenv.cfg", "x")
	h.packages(t, "Pipenv has one", "pc/src/deep", false)
	if home != filepath.Dir(h.work) {
		t.Error("the home of the test is another one")
	}
}

func (h *here) packages(t *testing.T, what, cwd string, note bool) {
	t.Helper()
	notes, err := h.d.commands.packages(t.Context(), h.start(cwd), func(starts.State) { t.Error(what, "waits") })
	if err != nil || slices.Contains(notes, "packages") != note || len(notes) > 1 {
		t.Errorf("%s: %v %v, want a note: %v", what, notes, err, note)
	}
}

// A start waits for an install, says so, and goes on after runSetupWaitMs or a fault.
func TestAStartWaitsForAnInstall(t *testing.T) {
	var folder string
	end := make(chan error, 1)
	h := startHere(t, startOptions{Installed: func(ctx context.Context, _, f string) error {
		folder = f
		select {
		case err := <-end:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}})
	for what, c := range map[string]struct {
		wait time.Duration
		err  error
		says bool
	}{"it ends": {time.Minute, nil, true}, "it fails": {time.Minute, errors.New("no network"), true}, "it goes on": {1500 * time.Millisecond, nil, false}} {
		h.d.commands.setup = c.wait
		var said []string
		notes, err := h.d.commands.packages(t.Context(), h.start("shop"), func(s starts.State) {
			if said = append(said, s.Text); c.says {
				end <- c.err
			}
		})
		if err != nil || len(notes) > 0 || len(said) != 1 || said[0] != "installing packages" || folder != "shop" {
			t.Errorf("%s: %v %v, said %q of %s", what, notes, err, said, folder)
		}
	}
	h.d.commands.setup = time.Minute
	ctx, cancel := context.WithCancel(t.Context())
	if _, err := h.d.commands.packages(ctx, h.start("shop"), func(starts.State) { cancel() }); err == nil {
		t.Error("a start that ends goes on")
	}
}

// refusesHere is why a Windows PC takes no commands, with one thing to do.
func TestWhyAPCTakesNoCommands(t *testing.T) {
	normal, full := func() (bool, error) { return false, nil }, func() (bool, error) { return true, nil }
	dir := t.TempDir()
	if why := refusesHere(normal, filepath.Join(dir, "data")); why != nil {
		t.Fatalf("%+v", why)
	}
	if st, err := os.Stat(filepath.Join(dir, "data")); err != nil || !st.IsDir() {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		full      func() (bool, error)
		folder    string
		says, fix string
	}{
		{full, "data", "Lunafold runs as administrator here, so it takes no commands from other computers", "restart this PC"},
		{func() (bool, error) { return false, errors.New("x") }, "data", "Windows does not say which rights Lunafold has here, so it takes", "restart this PC"},
		{normal, "a file", "Lunafold cannot make its folder " + filepath.Join(dir, "a file") + ", so it takes", "make that folder yourself, then restart this PC"},
	} {
		why := refusesHere(c.full, filepath.Join(dir, c.folder))
		if why == nil || why.OK || why.ID != "commands" || !strings.HasPrefix(why.Message, c.says) || *why.Fix != c.fix {
			t.Errorf("%s: %+v", c.says, why)
			continue
		}
		if checks := (&PCFacts{NoCommands: why}).checks(); len(checks) != 1 || checks[0].Message != why.Message {
			t.Errorf("doctor says %+v", checks)
		}
	}
}

// .venv\Scripts comes first, there or not, and the condabin of the base of a conda that Path does not have comes last.
func TestThePathOfAPC(t *testing.T) {
	home, sep := t.TempDir(), string(os.PathListSeparator)
	at := func(elem ...string) string { return filepath.Join(append([]string{home}, elem...)...) }
	touch := func(file string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	venv := func(folder string) string { return at("dev", folder, ".venv", "Scripts") }
	is := func(what, folder string, env []string, want ...string) {
		t.Helper()
		got := forPC(slices.Clone(env), home, at("dev", folder), at("dev", "shop"))
		if valueOf(got, "PATH") != strings.Join(want, sep) || len(got) != max(len(env), 2) || !slices.Contains(got, "A=1") {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	env := []string{"PATH=" + at("bin") + sep + at("tools"), "A=1"}
	is("the project's folder", "shop", env, venv("shop"), at("bin"), at("tools"))
	is("below it", "shop/api", env, venv("shop/api"), venv("shop"), at("bin"), at("tools"))
	is("no Path", "shop", []string{"A=1"}, venv("shop"))
	is("a sign in its name", "a"+sep+"b", env, `"`+venv("a"+sep+"b")+`"`, venv("shop"), at("bin"), at("tools"))

	touch(at("conda", "condabin", "conda.bat"))
	touch(at(".conda", "environments.txt"))
	is("conda's list is empty", "shop", env, venv("shop"), at("bin"), at("tools"))
	list := strings.Join([]string{at("conda", "envs", "x"), "", "nowhere", at("conda"), at("other")}, "\r\n")
	if err := os.WriteFile(at(".conda", "environments.txt"), []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	is("a base", "shop", env, venv("shop"), at("bin"), at("tools"), at("conda", "condabin"))
	touch(at("tools", "conda.exe"))
	is("a conda on Path", "shop", env, venv("shop"), at("bin"), at("tools"))
}

// neverSends is a file sync without a connection.
type neverSends struct{ *startSyncer }

func (neverSends) Flush(context.Context, string, ...string) (int64, error) {
	return 0, errors.New("no connection")
}

// A daemon knows at once in which projects the commands of its last life have something to do.
func TestTheProjectsAfterARestart(t *testing.T) {
	e := newEnv(t)
	e.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) {
		return neverSends{&startSyncer{Syncer: e.syncer}}, nil
	}
	var d *Daemon
	e.opts.commands = func(of *Daemon) (starts.Host, startOptions) { d = of; return keepsNothing(), startOptions{} }
	by := callertest.New(t, contract.KindComputer, e.paths.StateDir)
	by.Serve(e.router.Handle, testToken)
	now := time.Now().UnixMilli()
	for id, more := range map[string]string{
		"job_01jzx5k8q2w3e4r5t6y7v8b9n1": `"cwd":"shop","state":"waits","command":"make"`,
		"job_01jzx5k8q2w3e4r5t6y7v8b9n2": `"cwd":"model","state":"waits","command":"make"`,
		"job_01jzx5k8q2w3e4r5t6y7v8b9n3": `"cwd":"model/api","state":"started","startedAt":7000,"endedAt":` + strconv.FormatInt(now, 10),
		"job_01jzx5k8q2w3e4r5t6y7v8b9n4": `"cwd":"old","state":"started","startedAt":7000,"endedAt":8000,"endSeq":3`,
	} {
		file := filepath.Join(e.paths.StateDir, "starts", id+".json")
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(fmt.Sprintf(
			`{"v":1,"jobId":%q,"spaceId":%q,"seq":99,"by":%q,"list":1,"askedAt":%d,"movedAt":%d,"bootId":%q,%s}`,
			id, e.spaceID, by.ID(), now, now, lifeID(), more)), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	for _, head := range []string{"shop/.git/HEAD", "model/.git/HEAD", "model/api/x"} {
		file := filepath.Join(filepath.Dir(e.paths.Root), "work", filepath.FromSlash(head))
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte("ref: refs/heads/main\n"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	e.start(t)
	want := []datasync.JobSpan{
		{SpaceID: e.spaceID, Root: "model", State: datasync.JobEnded, Began: time.UnixMilli(7000), Ended: time.UnixMilli(now), Waits: true},
		{SpaceID: e.spaceID, Root: "shop", State: datasync.JobWaits}}
	if got := d.jobSpans(); !slices.Equal(got, want) {
		t.Fatalf("they are %+v, want %+v", got, want)
	}
}
