//go:build darwin || linux

package daemon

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

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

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

// A computer that keeps no command says so by leaving the capability out, and passes big files on all the same.
func TestWhoTakesCommands(t *testing.T) {
	e := newEnv(t)
	e.opts.commands = func(*Daemon) (starts.Host, startOptions) { return starts.Host{}, startOptions{} }
	e.start(t)
	caps := e.router.Hellos()[0].Capabilities
	if slices.Contains(caps, contract.CapabilityJobStart) || !slices.Contains(caps, contract.CapabilityDataRelay) {
		t.Errorf("nothing keeps commands: %v", caps)
	}
	h := startHere(t, startOptions{})
	if caps := h.router.Hellos()[0].Capabilities; caps[len(caps)-1] != contract.CapabilityJobStart {
		t.Errorf("it takes commands: %v", caps)
	}
	if got := h.d.commands.caps([]contract.Capability{contract.CapabilityACP}); len(got) != 1 {
		t.Errorf("without big files: %v", got)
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
	if err := os.Chmod(filepath.Join(h.work, "shop", ".env.test"), 0); err != nil {
		t.Fatal(err)
	}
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
	h.write(t, "../.local/share/virtualenvs/pc-Ab12/pyvenv.cfg", "x")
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

func TestTheEnvironmentOfAStart(t *testing.T) {
	h := startHere(t, startOptions{Tools: func(folder string) []string { return []string{folder + "/.venv/bin"} }})
	c := h.d.commands
	bin := filepath.Join(h.work, "shop", ".venv", "bin") + ":"
	shell := filepath.Join(h.work, "shell")
	h.write(t, "shell", "#!/bin/sh\nexport MARKED=1\nexec /bin/sh -c \"$4\"\n")
	if err := os.Chmod(shell, 0o755); err != nil {
		t.Fatal(err)
	}
	c.shell.own = func() []string { return []string{"HOME=" + h.opts.Home, "SHELL=" + shell, "PATH=/usr/bin:/bin"} }
	c.shell.limit = time.Minute
	env, first, err := c.env(t.Context(), h.start("shop"))
	if err != nil || first != "" || valueOf(env, "MARKED") != "1" || !strings.HasPrefix(valueOf(env, "PATH"), bin) {
		t.Errorf("%q %v %q", first, err, env)
	}
	h.write(t, "../.zshrc", "exit 1") // a start file that is new
	h.write(t, "shell", "#!/bin/sh\nexit 1\n")
	env, first, err = c.env(t.Context(), h.start("shop"))
	if err != nil || first != plainWord || valueOf(env, "MARKED") != "" || valueOf(env, "PATH") != bin+"/usr/bin:/bin" {
		t.Errorf("%q %v %q", first, err, env)
	}
	c.o.Tools = nil
	if env, _, _ = c.env(t.Context(), h.start("shop")); valueOf(env, "PATH") != "/usr/bin:/bin" {
		t.Errorf("%q", env)
	}
}

// What a command got of the owner's shell stands in no output that leaves this computer, and in no name of a job.
func TestAJobHidesTheValuesOfTheShell(t *testing.T) {
	h := startHere(t, startOptions{})
	c, shell := h.d.commands, filepath.Join(h.work, "shell")
	h.write(t, "shell", "#!/bin/sh\nexport SHOP_API_TOKEN=a-value-of-his-shell-7\nexec /bin/sh -c \"$4\"\n")
	if err := os.Chmod(shell, 0o755); err != nil {
		t.Fatal(err)
	}
	c.shell.own = func() []string { return []string{"HOME=" + h.opts.Home, "SHELL=" + shell, "PATH=/usr/bin:/bin"} }
	c.shell.limit = time.Minute
	masks := h.d.jobs.Store.(interface {
		Mask(j contract.Job, text string) string
	})
	says := func() string { return masks.Mask(contract.Job{}, "it says a-value-of-his-shell-7") }
	if got := says(); got != "it says a-value-of-his-shell-7" {
		t.Fatalf("before any command has it: %q", got)
	}
	if env, _, err := c.env(t.Context(), h.start("shop")); err != nil || valueOf(env, "SHOP_API_TOKEN") == "" {
		t.Fatalf("the command does not get it: %v %q", err, env)
	}
	if got := says(); got != "it says [redacted]" {
		t.Errorf("%q", got)
	}
}
