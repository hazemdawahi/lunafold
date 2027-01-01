package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hardware"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
)

// A server makes a session's project ready before its first message goes to the agent (environment.md §10).

// runDir holds what the agents' user may read and only root may change: the note, git's author and the links to the tools.
const runDir = "/run/lunafold"

// ProjectOptions stand in for a server in the tests; with them the projects are made ready whatever contract.ProjectReady and
// the provider say.
type ProjectOptions struct {
	// Make stands in for projectenv.Make, and Machine changes the machine that it gets; nil: the real ones.
	Make    func(context.Context, projectenv.Machine, projectenv.Needs, func(projectenv.Step)) (projectenv.Result, error)
	Machine func(*projectenv.Machine)
	Memory  int64
	// Run stands in for /run/lunafold.
	Run string
}

// projects are those of this server that sessions ran in since the runner's start.
type projects struct {
	on bool
	// own is ~/.local/bin while contract.FeatureReady sleeps, nil else: a command finds that and the .venv of its project all
	// the same (launch.md §1).
	own       func() string
	data, run string
	log       *slog.Logger
	clock     contract.Clock
	make      func(context.Context, projectenv.Machine, projectenv.Needs, func(projectenv.Step)) (projectenv.Result, error)
	machine   func() projectenv.Machine
	path      string // the PATH of the agents without a project's tools
	spaces    func() []contract.LocalSpace
	agentsIn  func(spaceID, folder string) []engine.AgentIn
	proc      string // /proc
	// here says whether all files of a space were here once; arrived waits until the newest are, and fails when they do not
	// come; lacks says why some of a project can be on another machine alone, "" for no reason.
	here    func(spaceID string) bool
	arrived func(ctx context.Context, spaceID string) error
	lacks   func(ctx context.Context, at project) string
	memory  func() int64

	ctx  context.Context // of the jobs: they are the project's, not a session's
	end  context.CancelFunc
	jobs sync.WaitGroup
	stop sync.Once

	noteMu  sync.Mutex // orders the writes of the note
	mu      sync.Mutex
	slots   chan struct{}
	running map[string]*job                 // by the project's folder, as the two below
	found   map[string]*found               // what a job left
	waiting map[string]map[string]time.Time // the sessions that wait, since when
	rests   chan struct{}                   // open while no job may run (rest), else nil
}

// job makes one project ready for all sessions that ask meanwhile.
type job struct {
	project
	began   time.Time
	needs   projectenv.Needs
	trusted func(context.Context) bool // of the session that began it
	ctx     context.Context
	end     context.CancelCauseFunc
	now     string        // the step that runs; guarded by projects.mu
	done    chan struct{} // closed at its end, after the note was written
	err     error         // the server is being stopped, or the runner ends
}

// project is the folder of a session's project.
type project struct {
	spaceID string
	folder  string // below the space's, "" for that one
	root    string // absolute
}

func (p project) name() string { return machine.Line(filepath.Base(p.root)) }

// found is what the last job of a project left, and the state of the files that it depends on.
type found struct {
	project
	needs  projectenv.Needs
	files  map[string]stamp // as they were when the job read them
	marks  map[string]stamp
	result projectenv.Result
	ports  []int // the databases that answered
	new    []int // those that were made since the runner's start
	at     time.Time
	fails  int    // the jobs before it that failed on the same files
	asks   bool   // the owner has not allowed all of it yet, so only the databases were made
	lacks  string // why some of its files can be on another machine alone; guarded by projects.mu
}

type stamp struct {
	size int64
	at   time.Time
}

func (r *runner) makeProjects() *projects {
	o := r.o.Project
	p := &projects{on: r.o.Sleeping.Awake(contract.FeatureReady) && (o != nil || contract.ProjectReady && r.chown() && r.env.Provider != "local"), data: r.data, run: filepath.Join(r.pathRoot(), runDir), log: r.log.With("component", "project"),
		clock: r.clock, make: projectenv.Make, path: strings.TrimPrefix(os.Getenv("PATH")+":"+filepath.Join(r.data, "npm-global", "bin"), ":"),
		spaces: r.spaces, agentsIn: func(id, folder string) []engine.AgentIn { return r.node().Engine.AgentsIn(id, folder) }, proc: "/proc",
		here: func(id string) bool { return r.node().Syncer.AppliedSeq(id) > 0 }, arrived: r.arrived, lacks: r.lacks,
		running: map[string]*job{}, found: map[string]*found{}, waiting: map[string]map[string]time.Time{}}
	p.ctx, p.end = context.WithCancel(context.Background())
	if !r.o.Sleeping.Awake(contract.FeatureReady) {
		p.own = func() string { return filepath.Join(r.layoutNow().Profile.Home, ".local", "bin") }
	}
	p.machine = func() projectenv.Machine {
		m := projectenv.Machine{Data: r.data, User: LunaUID, HTTP: &http.Client{}, Free: freeSpace, Now: r.clock.Now,
			Run: machine.Exec(LunaUID, LunaGID, r.programEnv(p.path), filepath.Join(r.data, "logs", "project"))}
		if o != nil && o.Machine != nil {
			o.Machine(&m)
		}
		return m
	}
	p.memory = sync.OnceValue(func() int64 {
		if h := hardware.Read(p.ctx, hardware.Options{}); h.MemoryBytes != nil {
			return *h.MemoryBytes
		}
		return 0
	})
	if o != nil {
		p.memory, p.run = func() int64 { return o.Memory }, cmp.Or(o.Run, p.run)
		if o.Make != nil {
			p.make = o.Make
		}
	}
	if o != nil || r.chown() && r.env.Provider != "local" {
		r.author.dir = p.run
	}
	if p.on {
		go p.memory()                                    // it can take seconds
		_ = os.Remove(filepath.Join(p.run, projectNote)) // of an earlier start
	}
	return p
}

// programEnv is the environment of every program that makes a project ready: that of tool setup, with no credential and no
// value of the project in it (agents.md §5).
func (r *runner) programEnv(path string) []string {
	env := append([]string{"PATH=" + path, "HOME=" + r.layoutNow().Profile.Home}, contract.NpmPassthroughEnv(os.Environ())...)
	if lang := os.Getenv("LANG"); lang != "" {
		env = append(env, "LANG="+lang)
	}
	return env
}

// arrived brings the files of a space to what the hub has now, so that no install begins on a half of them. Without the hub
// they are good when a whole state of them came before.
func (r *runner) arrived(ctx context.Context, ns string) error {
	s := r.node().Syncer
	ctx, end := context.WithCancel(ctx)
	defer end()
	done := make(chan error, 1)
	go func() {
		_, err := s.Apply(ctx, ns)
		done <- err
	}()
	state := func() (st contract.NamespaceSyncStatus) {
		for _, one := range s.Status() {
			if one.Namespace == ns {
				st = one
			}
		}
		return st
	}
	type progress struct{ applied, bytes, left int64 }
	last, since := progress{}, r.clock.Now()
	for {
		t := r.clock.NewTimer(time.Second)
		select {
		case err := <-done:
			t.Stop()
			if err == nil {
				return nil
			}
			if st := state(); st.AppliedSeq > 0 && st.PendingDownloads == 0 {
				return nil
			}
			return errors.Join(context.Cause(ctx), errNotHere)
		case <-t.C():
		}
		now := progress{s.AppliedSeq(ns), s.DownloadedBytes(ns), state().PendingDownloads}
		if now != last {
			last, since = now, r.clock.Now()
		} else if r.clock.Now().Sub(since) >= contract.HandoffSyncStallMs*time.Millisecond {
			end() // and Apply says so
		}
	}
}

var errNotHere = errors.New("its files are still on the way to this server")

// lacks asks the router whether it has no room for what another machine has (state.md §2.5). A full one takes no change to a
// project that is here. Before that only whole projects wait, and one of them is a part of another only in the linked folder's
// own repository: a submodule. Which ones wait nobody says.
func (r *runner) lacks(ctx context.Context, at project) string {
	ctx, cancel := context.WithTimeout(ctx, contract.AckTimeoutMs*time.Millisecond)
	defer cancel()
	n := r.node()
	var hub struct{ Storage *contract.StorageStatus }
	if _, err := n.API.Do(ctx, routerapi.Request{Method: http.MethodGet, Path: "/v1/status"}, &hub); err != nil || hub.Storage == nil {
		return ""
	}
	if hub.Storage.Full {
		return "the hub is full, so the newest changes made on another machine can be missing here"
	}
	w := hub.Storage.Waiting
	if w == nil || at.folder != "" || w.DeviceID == n.DeviceID() {
		return ""
	}
	until := "until the hub has room"
	if w.For == contract.WaitForDay {
		until = "for the hub's next free day"
	}
	return "files wait on another machine " + until + ", and some of them can belong here"
}

// projectAt is the project of the folder cwd in a space (environment.md §10); ok is false when there is none: the space's own
// folder is one only when it is a repository.
func (p *projects) projectAt(spaceID, root, cwd string) (_ project, ok bool, err error) {
	space, err := os.OpenRoot(root)
	if err != nil {
		return project{}, false, err
	}
	defer space.Close()
	folder, err := envfile.ProjectRoot(space, cwd)
	if err != nil {
		return project{}, false, err
	}
	if folder == "" {
		if _, err := space.Lstat(".git"); err != nil {
			return project{}, false, nil
		}
	}
	return project{spaceID, folder, filepath.Join(root, filepath.FromSlash(folder))}, true, nil
}

// projectOf is the same for an absolute folder.
func (p *projects) projectOf(cwd string) (_ project, ok bool, err error) {
	for _, s := range p.spaces() {
		if rel, err := filepath.Rel(s.Path, cwd); err == nil && filepath.IsLocal(rel) {
			if rel = filepath.ToSlash(rel); rel == "." {
				rel = ""
			}
			return p.projectAt(s.SpaceID, s.Path, rel)
		}
	}
	return project{}, false, nil
}

// look reads what a project needs, with the values that its environment files have here. secrets are among them; no line of
// a program may show one.
func (p *projects) look(ctx context.Context, at project) (n projectenv.Needs, secrets []string, err error) {
	root, err := os.OpenRoot(at.root)
	if err != nil {
		return n, nil, err
	}
	defer root.Close()
	files := map[string]envfile.File{}
	n, err = needs.Look(ctx, root, func(file, name string) (string, bool) {
		f, ok := files[file]
		if !ok {
			text, _ := needs.ReadFile(root, file) // one that cannot be read gives nothing
			f = envfile.Parse(text)
			files[file] = f
			secrets = append(secrets, envfile.SecretValues(file, text)...)
		}
		return f.Get(name)
	})
	return n, secrets, err
}

// runs says whether making a project ready runs code of it, and something whether there is anything to make.
func runs(n projectenv.Needs) bool      { return len(n.Units) > 0 || n.Setup }
func something(n projectenv.Needs) bool { return runs(n) || len(n.Services) > 0 }

// ready is engine.Deps.Ready, nil where nothing is made ready: then nothing waits.
func (p *projects) ready() func(context.Context, engine.ReadyRequest, func(engine.ReadyStep)) error {
	if !p.on {
		return nil
	}
	return p.Ready
}

// Ready makes the project of a session's folder ready, or waits for the job that does, at most projectReadyWaitMs from that
// job's begin: a session that comes later goes on at once.
func (p *projects) Ready(ctx context.Context, r engine.ReadyRequest, say func(engine.ReadyStep)) error {
	began := p.clock.Now()
	at, ok, err := p.projectIn(r)
	if err != nil || !ok {
		return err
	}
	defer p.waits(at.root, r.SessionID, began)()
	here := p.here(at.spaceID) // else its files are on their way for the first time, and what it needs can be among them
	var f *found
	for look := 1; ; look++ {
		n, _, err := p.look(ctx, at)
		if err != nil || look == 1 && here && !something(n) {
			return err
		}
		// A project whose files change all the time is not made ready for ever.
		if known := p.known(at, n); known != nil || look == contract.ProjectLooksMax {
			if f = cmp.Or(known, f); known != nil {
				p.askLacks(ctx, known)
			}
			break
		}
		if look == 1 {
			say(engine.ReadyStep{Title: "Getting " + at.name() + " ready", Description: needed(n, here)})
		}
		if err := p.made(ctx, at, n, r.Trusted); err != nil {
			return err
		}
		p.mu.Lock()
		f = p.found[at.root]
		p.mu.Unlock()
		if f == nil || f.asks && !r.Trusted(ctx) {
			break
		}
	}
	if f == nil {
		return nil
	}
	p.mu.Lock()
	f = f.missing(f.lacks)
	p.mu.Unlock()
	f = f.without(r.Old)
	if took := p.clock.Now().Sub(began); f.failed() || took >= contract.ProjectReadyShowMs*time.Millisecond {
		say(f.words(took))
	}
	return nil
}

// projectIn is the project of a request; ok is false when there is none.
func (p *projects) projectIn(r engine.ReadyRequest) (_ project, ok bool, err error) {
	spaces := p.spaces()
	i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == r.SpaceID })
	if i < 0 {
		return project{}, false, contract.NewError(contract.CodeNotFound, "the space is not here")
	}
	return p.projectAt(r.SpaceID, spaces[i].Path, r.Cwd)
}

// ReadyFor is Ready for the start of a command (jobs.md §13.4): r.SessionID is the job's id, and what it gives is the last
// state of each step. engine.ErrNotYet: the work goes on, or files of the project are still on their way, and it is to be asked
// again. What failed before since, when the start was asked for, or was left older than the project's files then, is tried once
// more first. That files can be missing here is no step: a start waits for its own commit.
func (p *projects) ReadyFor(ctx context.Context, r engine.ReadyRequest, since time.Time) ([]projectenv.Step, error) {
	if !p.on {
		return nil, nil
	}
	at, ok, err := p.projectIn(r)
	if err != nil || !ok {
		return nil, err
	}
	defer p.waits(at.root, r.SessionID, p.clock.Now())()
	for look := 1; ; look++ {
		n, _, err := p.look(ctx, at)
		if err != nil || !something(n) {
			return nil, err
		}
		f := p.known(at, n)
		if f != nil && !f.half() && !(f.at.Before(since) && (f.failed() || f.old())) {
			return f.result.Steps, nil
		}
		if look > contract.ProjectLooksMax { // its files change all the time
			return nil, engine.ErrNotYet
		}
		if err := p.made(ctx, at, n, r.Trusted); err != nil {
			return nil, err
		}
		p.mu.Lock()
		f = p.found[at.root]
		p.mu.Unlock()
		if f != nil && f.half() {
			return nil, engine.ErrNotYet
		}
	}
}

// half says that the job began before the project's files were here, and old that packages are older than those files, since
// something works in the project.
func (f *found) half() bool {
	return slices.ContainsFunc(f.result.Steps, func(s projectenv.Step) bool { return s.What == filesStep && s.State == machine.Failed })
}

func (f *found) old() bool {
	return slices.ContainsFunc(f.result.Steps, func(s projectenv.Step) bool { return s.Old })
}

// filesStep is the step of a project whose files did not come.
const filesStep = "Files"

// now is the step that runs in the project of a request, "" for none.
func (p *projects) now(r engine.ReadyRequest) string {
	at, ok, err := p.projectIn(r)
	if err != nil || !ok {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if j := p.running[at.root]; j != nil {
		return j.now
	}
	return ""
}

// without is f for a session whose cut reply came without the newest changes to old, paths of the space: those of the project
// are a step that failed. Its agent hears of them with the reply (handoff.md §11 rule 8).
func (f *found) without(old []string) *found {
	inside := func(p string) bool { return f.folder == "" || strings.HasPrefix(p, f.folder+"/") }
	at := slices.IndexFunc(old, inside)
	if at < 0 {
		return f
	}
	what := machine.Line(strings.TrimPrefix(old[at], f.folder+"/"))
	more := -1
	for _, p := range old {
		if inside(p) {
			more++
		}
	}
	if more > 0 {
		what += fmt.Sprintf(" and %d more", more)
	}
	return f.missing("the machine before this one could not send the latest changes to " + what)
}

// missing is f with one more step that failed: files of the project that are not here, and why; f itself without a reason. No
// job can bring them, so what a job left does not name them.
func (f *found) missing(why string) *found {
	if why == "" {
		return f
	}
	out := *f
	out.result.Steps = append(slices.Clone(f.result.Steps), projectenv.Step{What: filesStep, State: machine.Failed, Why: why})
	return &out
}

// askLacks asks the hub what a job asks it while it works: it can get full long after the last one. It takes no longer than
// a wait may take that the chat does not show.
func (p *projects) askLacks(ctx context.Context, f *found) {
	ctx, end := context.WithTimeout(ctx, contract.ProjectReadyShowMs*time.Millisecond)
	defer end()
	why := p.lacks(ctx, f.project)
	p.mu.Lock()
	news := why != f.lacks
	f.lacks = why
	p.mu.Unlock()
	if news {
		p.note()
	}
}

// needed is what a project needs in words, its files too when they were never here.
func needed(n projectenv.Needs, here bool) string {
	words := projectenv.Words(n)
	switch {
	case here:
		return words
	case words == "":
		return "Its files"
	}
	return "Its files, " + words
}

// made waits for the job that makes the project ready. While none may run (rest) it waits on, so that no agent gets a message
// here that its session takes along: until jobs may run again, or ctx ends with the wait of the session.
func (p *projects) made(ctx context.Context, at project, n projectenv.Needs, trusted func(context.Context) bool) error {
	for {
		err := p.wait(ctx, p.begin(at, n, trusted))
		if !errors.Is(err, errRests) {
			return err
		}
		p.mu.Lock()
		rests := p.rests
		p.mu.Unlock()
		if rests == nil {
			continue // they may again
		}
		select {
		case <-rests:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// wait waits for the end of a job, until projectReadyWaitMs after its begin.
func (p *projects) wait(ctx context.Context, j *job) error {
	if left := contract.ProjectReadyWaitMs*time.Millisecond - p.clock.Now().Sub(j.began); left > 0 {
		t := p.clock.NewTimer(left)
		defer t.Stop()
		select {
		case <-j.done:
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C():
		}
	}
	select {
	case <-j.done:
		return j.err
	default:
		return engine.ErrNotYet
	}
}

// waits notes that a session waits for a project: its own agent does not work there meanwhile.
func (p *projects) waits(root, sessionID string, since time.Time) (over func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.waiting[root] == nil {
		p.waiting[root] = map[string]time.Time{}
	}
	p.waiting[root][sessionID] = since
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.waiting[root][sessionID].Equal(since) {
			delete(p.waiting[root], sessionID)
		}
	}
}

// works says whether the agent of a session that does not wait lives in a project, or a program that an agent left there. An
// agent that has no message yet does nothing: after a start of the server its session is about to wait too.
func (p *projects) works(at project) bool {
	agents := p.agentsIn(at.spaceID, at.folder)
	p.mu.Lock()
	works := slices.ContainsFunc(agents, func(a engine.AgentIn) bool {
		since, waits := p.waiting[at.root][a.SessionID]
		return a.Told != 0 && (!waits || p.clock.Now().Sub(since) >= contract.ProjectReadyWaitMs*time.Millisecond) // the engine waits no longer
	})
	p.mu.Unlock()
	return works || p.inUse(at.root, agents)
}

// known is what the last job found when nothing changed since and its databases answer. After a failure it holds only for a
// while, twice as long after each further one (environment.md §10.2). It starts no program.
func (p *projects) known(at project, n projectenv.Needs) *found {
	p.mu.Lock()
	f := p.found[at.root]
	running := p.running[at.root] != nil
	p.mu.Unlock()
	if f == nil || running || f.asks || !reflect.DeepEqual(f.needs, n) || !maps.Equal(f.files, stamps(n)) || !maps.Equal(f.marks, marks(n)) ||
		f.failed() && p.clock.Now().Sub(f.at) >= time.Duration(min(contract.ProjectReadyWaitMs<<min(f.fails, 20), contract.ProjectRetryMaxMs))*time.Millisecond {
		return nil
	}
	for _, port := range f.ports {
		if !answers(port) {
			return nil
		}
	}
	return f
}

func answers(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), contract.ProjectServiceAskMs*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// stamps are size and time of the files that decide what a job makes.
func stamps(n projectenv.Needs) map[string]stamp {
	names := []string{".lunafold/setup.sh"}
	for _, u := range n.Units {
		names = append(names, u.Reads...)
	}
	return stampsOf(n.Root, names)
}

// marks are the same of what it made (environment.md §6).
func marks(n projectenv.Needs) map[string]stamp {
	var names []string
	for _, u := range n.Units {
		names = append(names, path.Join(u.Folder, "node_modules", ".lunafold"), path.Join(u.Folder, ".venv", ".lunafold"))
	}
	return stampsOf(n.Root, names)
}

func stampsOf(root string, names []string) map[string]stamp {
	out := map[string]stamp{}
	for _, name := range names {
		if st, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); err == nil {
			out[name] = stamp{st.Size(), st.ModTime()}
		}
	}
	return out
}

// begin starts the job of a project, or gives the one that runs.
func (p *projects) begin(at project, n projectenv.Needs, trusted func(context.Context) bool) *job {
	p.mu.Lock()
	defer p.mu.Unlock()
	if j := p.running[at.root]; j != nil {
		return j
	}
	j := &job{project: at, began: p.clock.Now(), needs: n, trusted: trusted, done: make(chan struct{})}
	if j.err = p.ctx.Err(); j.err == nil && p.rests != nil {
		j.err = errRests
	}
	if j.err != nil {
		close(j.done)
		return j
	}
	j.ctx, j.end = context.WithCancelCause(p.ctx)
	p.running[at.root] = j
	p.jobs.Go(func() { p.work(j) })
	return j
}

func (p *projects) work(j *job) {
	p.note()
	f, err := p.makeReady(j)
	p.mu.Lock()
	if j.err = err; err == nil {
		if last := p.found[j.root]; last != nil && last.failed() && reflect.DeepEqual(last.needs, f.needs) && maps.Equal(last.files, f.files) {
			f.fails = last.fails + 1
		}
		p.found[j.root] = f
	}
	delete(p.running, j.root)
	p.mu.Unlock()
	j.end(nil)
	p.note()
	close(j.done)
}

// makeReady runs a job. An error is the end of the job by rest or by the runner's end, or a folder that is gone.
func (p *projects) makeReady(j *job) (*found, error) {
	slots := p.places()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-j.ctx.Done():
		return nil, context.Cause(j.ctx)
	}
	fail := func(what string, err error) *found {
		return &found{project: j.project, needs: j.needs, files: stamps(j.needs), marks: marks(j.needs), at: p.clock.Now(),
			result: projectenv.Result{Steps: []projectenv.Step{{What: what, State: machine.Failed, Why: machine.Words(err)}}}}
	}
	if err := p.arrived(j.ctx, j.spaceID); j.ctx.Err() != nil {
		return nil, context.Cause(j.ctx)
	} else if err != nil {
		return fail(filesStep, errNotHere), nil
	}
	n, secrets, err := p.look(j.ctx, j.project) // the files that came meanwhile
	if err != nil {
		return nil, err
	}
	// They can run what nobody was asked about: no code of the project runs then, and the next message asks (§10.4).
	may, asks := n, runs(n) && !j.trusted(j.ctx)
	if asks {
		may.Units, may.Setup = nil, false
	}
	lacks := make(chan string, 1)
	go func() { lacks <- p.lacks(j.ctx, j.project) }()
	m := p.machine()
	m.Busy = func() bool { return p.works(j.project) }
	files := stamps(n)
	res, err := p.make(j.ctx, m, may, func(s projectenv.Step) {
		p.mu.Lock()
		j.now = s.What
		p.mu.Unlock()
		p.note()
	})
	if err := projectenv.Link(p.run, may, res); err != nil {
		p.log.Warn("the project's tools are not on the PATH", "error", logsafe.Err(err))
	}
	if j.ctx.Err() != nil {
		return nil, context.Cause(j.ctx)
	}
	if err != nil {
		p.log.Warn("the project could not be made ready", "error", logsafe.Err(err))
		return fail("This server", err), nil
	}
	hide(&res, secrets)
	if asks {
		res.Steps = append(res.Steps, notAllowed(n)...)
	}
	f := &found{project: j.project, needs: n, files: files, marks: marks(n), result: res, at: p.clock.Now(), asks: asks, lacks: <-lacks}
	p.mu.Lock()
	if last := p.found[j.root]; last != nil {
		f.new = slices.Clone(last.new)
	}
	p.mu.Unlock()
	left := n.Services
	for _, s := range res.Steps {
		if len(left) > 0 && s.Folder == "" && s.What == left[0].Kind.Title() {
			if s.State == machine.Made && !slices.Contains(f.new, left[0].Port) {
				f.new = append(f.new, left[0].Port)
			}
			if s.State != machine.Failed {
				f.ports = append(f.ports, left[0].Port)
			}
			left = left[1:]
		}
	}
	return f, nil
}

// notAllowed are the steps of a project that wait for its owner's yes.
func notAllowed(n projectenv.Needs) (out []projectenv.Step) {
	add := func(what, folder string) {
		out = append(out, projectenv.Step{What: what, Folder: folder, State: machine.Failed, Why: "not allowed on this server yet, the next message asks"})
	}
	for _, u := range n.Units {
		add("Packages ("+string(u.Manager)+")", u.Folder)
	}
	if n.Setup {
		add("Setup script", "")
	}
	return out
}

// hide takes the values of the project's environment files out of what programs said.
func hide(r *projectenv.Result, secrets []string) {
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, s := range secrets {
		pairs = append(pairs, s, "(hidden)")
	}
	rep := strings.NewReplacer(pairs...)
	for i := range r.Steps {
		r.Steps[i].Why = rep.Replace(r.Steps[i].Why)
	}
	for i := range r.NotDone {
		r.NotDone[i] = rep.Replace(r.NotDone[i])
	}
}

// places lets as many jobs run together as the memory has room for.
func (p *projects) places() chan struct{} {
	n := min(max(1, p.memory()/contract.ProjectJobMemoryBytes), contract.ProjectJobsMax)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.slots == nil {
		p.slots = make(chan struct{}, n)
	}
	return p.slots
}

func (f *found) failed() bool { return len(f.failures()) > 0 }

func (f *found) failures() (out []projectenv.Step) {
	for _, s := range f.result.Steps {
		if s.State == machine.Failed {
			out = append(out, s)
		}
	}
	return out
}

// words are the last line of a wait. Those of a failure have no time in them, so a session says it once.
func (f *found) words(took time.Duration) engine.ReadyStep {
	failed := f.failures()
	if len(failed) == 0 {
		return engine.ReadyStep{Shown: true, Title: f.name() + " is ready", Description: fmt.Sprintf("It took %d s.", int(took.Round(time.Second).Seconds()))}
	}
	but := "one thing"
	if len(failed) > 1 {
		but = fmt.Sprintf("%d things", len(failed))
	}
	const knows = " The agent knows."
	text := ""
	for _, s := range failed {
		text += fmt.Sprintf("%s%s: %s. ", s.What, projectenv.In(s), strings.TrimSuffix(s.Why, "."))
	}
	r := []rune(strings.TrimSpace(text))
	if most := contract.ProjectWordsMax - len(knows); len(r) > most {
		text = string(r[:most-4]) + "..."
		if strings.Count(text, `"`)%2 == 1 {
			text += `"` // what a program said ends here
		}
		r = []rune(text)
	}
	return engine.ReadyStep{Shown: true, Title: f.name() + " is ready, but for " + but, Description: string(r) + knows}
}

// search is the PATH without the places of a project.
func (p *projects) search() string {
	if p.own == nil {
		return p.path
	}
	return p.own() + ":" + p.path
}

// agentEnv is what an agent that starts in cwd gets for its project: PATH with the places of the project's tools in front, and
// their variables; nothing for a folder without a project that needs some, or that is not trusted: the .venv in front of the
// PATH can be the project's own.
func (p *projects) agentEnv(cwd string, trusted bool) []string {
	if p == nil || !p.on && p.own == nil || !trusted { // nil: a test without them
		return nil
	}
	at, ok, err := p.projectOf(cwd)
	if err != nil || !ok {
		return nil
	}
	n, _, err := p.look(p.ctx, at)
	if err != nil {
		return nil
	}
	dirs, env := projectenv.Places(p.data, p.run, n)
	if !p.on { // Lunafold installs nothing here: only what the project's own commands made
		dirs, env = slices.DeleteFunc(dirs, func(dir string) bool { return filepath.Base(filepath.Dir(dir)) != ".venv" }), nil
	}
	if len(dirs) == 0 {
		return env
	}
	return append([]string{"PATH=" + strings.Join(append(dirs, p.search()), ":")}, env...)
}

// moreTrust is the item of group setup of the folder cwd, when making its project ready runs code of it
// (environment.md §10.4).
func (p *projects) moreTrust(ctx context.Context, cwd string) []contract.TrustItem {
	if !p.on {
		return nil
	}
	at, ok, err := p.projectOf(cwd)
	if err != nil || !ok {
		return nil
	}
	n, _, err := p.look(ctx, at)
	if err != nil || !runs(n) {
		return nil // Ready cannot read it either, or it runs nothing of the project
	}
	var with []string
	for _, u := range n.Units {
		if !slices.Contains(with, string(u.Manager)) {
			with = append(with, string(u.Manager))
		}
	}
	if n.Setup {
		with = append(with, setupName)
	}
	return []contract.TrustItem{{Group: contract.TrustSetup, Name: strings.Join(with, ", "), Root: &at.folder,
		Digest: contract.TrustDigest(contract.TrustSetup, at.folder, "setup", at.spaceID+" "+origin(at.root))}}
}

// setupName stands for .lunafold/setup.sh in the item's name, after the managers.
const setupName = "setup.sh"

// origin is the address that the repository of a project came from, without a user and a password, "" without one: a yes is
// for that repository, not for another one that lies in a folder of this name later.
func origin(folder string) string {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return ""
	}
	defer root.Close()
	text, _ := needs.ReadFile(root, ".git/config")
	section := ""
	for line := range strings.Lines(string(text)) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "[") {
			section = line
		} else if key, url, ok := strings.Cut(line, "="); ok && section == `[remote "origin"]` && strings.EqualFold(strings.TrimSpace(key), "url") {
			return machine.Line(url)
		}
	}
	return ""
}

// moreTrust is node.Config.MoreTrust: what this machine asks its owner besides the agent. Of values it asks nothing there: a signed
// list gives them (values.md §12.5), and no page of the hub can.
func (r *runner) moreTrust(ctx context.Context, _, cwd string) []contract.TrustItem {
	r.values.Look()
	return r.projects.moreTrust(ctx, cwd)
}

// leave is what the end of the databases leaves of a stop's time.
func (p *projects) leave(budget time.Duration) time.Duration {
	if !p.on {
		return budget
	}
	return budget - min(budget/2, contract.ProjectServicesStopMs*time.Millisecond)
}

// errRests is the end of a job by rest.
var errRests = errors.New("this server is being stopped")

// rest ends the jobs, and none begins until resume: this server is being stopped, and its sessions leave (power.md §10.3). The
// next start of a session finds what a job left (environment.md §6), and the databases run until Stop. over waits until the
// programs of the jobs are gone. Like Engine.EndSessions it begins nothing once ctx has ended: whoever takes a stop back ends
// ctx, then calls resume.
func (p *projects) rest(ctx context.Context) (over func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil {
		return func() {}
	}
	if p.rests == nil {
		p.rests = make(chan struct{})
	}
	jobs := slices.Collect(maps.Values(p.running))
	for _, j := range jobs {
		j.end(errRests)
	}
	return func() {
		for _, j := range jobs {
			select {
			case <-j.done:
			case <-ctx.Done():
			}
		}
	}
}

// resume lets jobs run again, once a stop is taken back.
func (p *projects) resume() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rests != nil {
		close(p.rests)
		p.rests = nil
	}
}

// busy reports whether a job runs: the machine does not go to sleep then.
func (p *projects) busy() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.running) > 0
}

// Stop ends the jobs and then the databases, once the agents are gone. A job ends with its program's grace; one that still
// takes something away goes on beside the databases, and the next start finds what it left (environment.md §6).
func (p *projects) Stop() {
	p.stop.Do(func() {
		p.mu.Lock() // a job that begins now is counted, or sees the end
		p.end()
		p.mu.Unlock()
		if !p.on {
			return
		}
		ended := make(chan struct{})
		go func() {
			p.jobs.Wait()
			close(ended)
		}()
		select {
		case <-ended:
		case <-time.After(contract.ProjectKillGraceMs * time.Millisecond):
		}
		if err := projectenv.Stop(context.Background(), p.machine()); err != nil {
			p.log.Warn("the databases did not stop cleanly", "error", logsafe.Err(err))
		}
	})
}
