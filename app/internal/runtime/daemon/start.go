package daemon

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/keepawake"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// startOptions are what other parts of the daemon know of a project on this computer. Each may be nil.
type startOptions struct {
	// Installed returns when no install of the project of a folder of the space runs or is next; nil: nothing is waited for.
	Installed func(ctx context.Context, spaceID, folder string) error
	// Tools are the folders with programs that Lunafold made ready for the project at folder, an absolute path; nil: none.
	Tools func(folder string) []string
	// Bring places the .env values that wait for this computer in the project of a folder of the space; nil: nothing waits.
	Bring func(ctx context.Context, spaceID, folder string) error
	// Own are the environment files here that did not take all that another computer sent; nil: none.
	Own func() []contract.ValuesFileRef
	// Apart reports whether a company manages this computer or another person administers it; nil: nobody can tell.
	Apart func(ctx context.Context) bool
}

// forStarts is what the rest of the daemon knows for a start. Nothing of it is asked before all of the daemon is made.
func (d *Daemon) forStarts() startOptions {
	o := startOptions{
		Installed: func(ctx context.Context, spaceID, folder string) error {
			return d.ready.installed(ctx, spaceID, folder)
		},
		Tools: func(folder string) []string { return d.ready.programs(folder) },
		Bring: func(ctx context.Context, _, _ string) error {
			_, err := d.values.Bring(ctx) // all that may come here by itself
			return err
		},
		Own: func() (own []contract.ValuesFileRef) {
			for _, f := range d.values.Computer.Kept(d.spaces()) {
				own = append(own, f.ValuesFileRef)
			}
			return own
		},
	}
	if d.opts.Apart != nil {
		o.Apart = func(ctx context.Context) bool { return d.opts.Apart(ctx) != "" }
	}
	return o
}

// commands are the commands that the owner's other computers start on this one (jobs.md §13). A nil one takes none.
type commands struct {
	d     *Daemon
	host  starts.Host
	o     startOptions
	clock contract.Clock
	log   *slog.Logger
	shell *shellEnv
	awake *awake
	setup time.Duration // runSetupWaitMs

	sync   starts.Syncer
	starts *starts.Starts // nil: they cannot be read

	mu      sync.Mutex // Apart is asked once a day
	apart   bool
	askedAt time.Time
	older   map[string]string // by job: what its output says of the .env values here
}

// newCommands comes before the node, which join gets. Nothing keeps commands here: nil.
func (d *Daemon) newCommands(h starts.Host, o startOptions, clock contract.Clock) *commands {
	if d.opts.commands != nil {
		h, o = d.opts.commands(d)
	}
	if !h.Keeps() {
		return nil
	}
	program, _ := os.Executable()
	log := d.log.With("component", "starts")
	return &commands{d: d, host: h, o: o, clock: clock, log: log, setup: contract.RunSetupWaitMs * time.Millisecond,
		shell: newShellEnv(cmp.Or(d.opts.Executable, program), d.opts.Home, d.env, clock, log)}
}

// caps adds the capability for starts to those that hello has.
func (c *commands) caps(said []contract.Capability) []contract.Capability {
	if c == nil {
		return said
	}
	return append(said, contract.CapabilityJobStart)
}

// join reads the starts that wait and takes new ones from the router. The daemon does everything else without them, so a
// fault here does not end it.
func (c *commands) join() contract.JobStarts {
	if c == nil {
		return nil
	}
	n := c.d.Node
	n.WS.Handle(contract.TypeJobStart, c.take)
	var ok bool
	if c.sync, ok = n.Syncer.(starts.Syncer); !ok {
		c.log.Error("this file sync does not say how far one folder is: no command starts here")
		return nil
	}
	h := c.host
	h.Changed = func() {
		c.host.Changed()
		c.awake.wake()
	}
	c.awake = &awake{store: h.Store, running: h.Running, spaces: c.d.spaces, clock: c.clock, log: c.log, hold: stayAwake,
		every: contract.RunDataAskMs * time.Millisecond, woken: make(chan struct{}, 1),
		lack: func(ctx context.Context, spaceID, cwd string) (int64, error) {
			if c.d.data == nil {
				return 0, nil // with its endSeq the router has all of it, and nobody needs this computer for the rest
			}
			m, err := n.API.DataMissing(ctx, spaceID, cwd, n.DeviceID())
			return m.Files, err
		}}
	if c.d.opts.TestHooks { // a test never holds the real computer
		c.awake.hold = func() func() { return func() {} }
	}
	s, err := starts.New(starts.Options{Host: h, Notes: filepath.Join(c.d.opts.Paths.StateDir, "starts"),
		BootID: lifeID(), PC: onPC, Spaces: c.d.spaces, Place: c.place(), Sync: c.sync, Hub: n.API, Moved: c.moved, Refused: c.refused, InUse: c.inUse,
		Book: c.d.book, Refusals: &c.d.unsigned, At: starts.TestKillAt(), Clock: c.clock, Logger: c.log})
	if err != nil {
		c.log.Error("the starts of commands cannot be read: no command starts here", "error", logsafe.Err(err))
		return nil
	}
	c.starts, c.awake.starts = s, s
	return s
}

// moved is another number while big files of a project come here.
func (c *commands) moved(spaceID, project string) (n int64) {
	if c.d.data == nil {
		return 0
	}
	for _, f := range c.d.data.Coming(spaceID, project) {
		n -= f.Left
	}
	return n
}

// run goes on with the starts that wait, until ctx ends. That ends none of them, and no command.
func (c *commands) run(ctx context.Context) {
	if c == nil || c.starts == nil {
		return
	}
	c.shell.until(ctx)
	defer c.d.Hub.Subscribe(func(ev contract.PowerEvent) {
		switch ev.Kind {
		case contract.PowerDidWake, contract.PowerDarkWake:
			keepawake.Woke()
		case contract.PowerWillSleep, contract.PowerWillShutdown:
			ev.Allow()
		}
	})()
	var all sync.WaitGroup
	all.Go(func() { c.awake.run(ctx) })
	if len(c.starts.Folders()) > 0 { // a command that began before this program can still show what it has of the shell
		all.Go(func() { _, _, _ = c.shell.get(ctx) })
	}
	if err := c.starts.Run(ctx); err != nil && ctx.Err() == nil {
		c.log.Error("no command starts here any more", "error", logsafe.Err(err))
	}
	all.Wait()
}

// take answers job.start.
func (c *commands) take(ctx context.Context, msg contract.Message) (any, error) {
	if c.starts == nil {
		return nil, contract.NewError(contract.CodeUnavailable, "commands cannot start on this computer now")
	}
	return c.starts.Take(ctx, msg)
}

// held is node.Config.Held.
func (c *commands) held(ns string) []string {
	if c == nil || c.starts == nil {
		return nil
	}
	return c.starts.Held(ns)
}

// keeper is the command that keeps the files of the project around a path (starts.Keeper).
func (c *commands) keeper(id, space, path string) (name, job string) {
	if c == nil || c.starts == nil {
		return "", ""
	}
	return c.starts.Keeper(id, space, path)
}

// keptReviews says of each change that waits for the owner's yes which command keeps the files of its project: a yes would change nothing
// before that one ends.
type keptReviews struct {
	control.ReviewBackend
	keeper func(id, space, path string) (name, job string)
}

func (k keptReviews) Reviews(ctx context.Context) ([]control.ReviewItem, error) {
	items, err := k.ReviewBackend.Reviews(ctx)
	for i, it := range items {
		if name, job := k.keeper("", it.Namespace, it.Path); job != "" && it.Kind == "protected" { // a rule file is here already
			items[i].Waits = cmp.Or(name, "A command") + " runs here and keeps the files that it started with. Say yes when it ended, or stop it: lunafold jobs stop " + job
		}
	}
	return items, err
}

// jobFolders are the folders in which commands of the owner's other computers wait or run here: a program works there, for the
// big files.
func (d *Daemon) jobFolders() []contract.DataProject {
	if d.commands == nil || d.commands.starts == nil {
		return nil
	}
	return d.commands.starts.Folders()
}

// jobSpans are the projects in which such a command has something to do: DeviceOptions.Jobs of a Windows PC.
func (d *Daemon) jobSpans() []datasync.JobSpan {
	if d.commands == nil || d.commands.starts == nil {
		return nil
	}
	return d.commands.starts.Spans()
}

// commandRuns is node.Config.Runs.
func (d *Daemon) commandRuns(spaceID, path string) bool {
	return d.commands != nil && d.commands.starts != nil && d.commands.starts.RunsIn(spaceID, path)
}

// onPC: this is a Windows PC, on which a command goes with its keeper and what git ignores is opened only for a job.
const onPC = runtime.GOOS == "windows"

func (c *commands) place() starts.Place {
	p := starts.Place{Allowed: c.allowed, Files: c.files, Values: c.values, Packages: c.packages, Env: c.env, Notes: c.notes}
	if !c.d.opts.BigFiles {
		return p
	}
	if p.Said = c.said; onPC {
		p.Look = func(ctx context.Context, spaceID, folder string) error { // what has not settled there holds no command up
			_, err := c.said(ctx, spaceID, folder)
			return err
		}
		p.Unseen = func(spaceID, folder string) bool {
			of, ok := c.d.data.(unseer)
			return ok && of.Unseen(spaceID, folder)
		}
	}
	return p
}

// What a start asks of this computer's big files besides contract.FreshData. One that does not fit would be silent, so the
// compiler looks.
type (
	refuser interface {
		Refused(spaceID, path string) (name string, link bool)
	}
	unseer interface {
		Unseen(spaceID, folder string) bool
	}
)

var _ interface {
	contract.FreshData
	contract.DataInUse
	refuser
	unseer
} = (*datasync.Device)(nil)

// allowed reads the one switch, which stands in this computer's own file and nowhere else (config.md §1).
func (c *commands) allowed(ctx context.Context) bool {
	cfg, _, err := config.Load(c.d.opts.Paths.ConfigFile)
	if err != nil {
		return false
	}
	if cfg.RunJobs != nil {
		return *cfg.RunJobs
	}
	if c.o.Apart == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	if !c.askedAt.IsZero() && now.Sub(c.askedAt).Abs() < contract.RunApartAskMs*time.Millisecond {
		return !c.apart
	}
	ctx, cancel := context.WithTimeout(ctx, contract.RunAskMs/2*time.Millisecond) // the router waits for the answer to a start
	defer cancel()
	apart := c.o.Apart(ctx)
	if ctx.Err() == nil {
		c.apart, c.askedAt = apart, now
	}
	return !apart
}

func (c *commands) name() string { return c.d.cfg.DeviceName }

// files: the project has to be here up to the commit of the start.
func (c *commands) files(_ context.Context, s starts.Start) (int64, error) {
	ended := func(text string) (int64, error) { return 0, &starts.Ended{Why: "files", Text: text} }
	spaces := c.d.spaces()
	i := slices.IndexFunc(spaces, func(l contract.LocalSpace) bool { return l.SpaceID == s.SpaceID })
	if i < 0 {
		return ended("The folder of this project does not sync on " + c.name() + " any more.")
	}
	if applied, _ := starts.AppliedPast(c.sync, s.SpaceID, s.Project); applied >= s.Seq {
		if _, err := os.Stat(s.Dir); errors.Is(err, fs.ErrNotExist) {
			if s.Cwd == "" || c.starts == nil {
				return ended("The folder " + cmp.Or(path.Base(s.Cwd), spaces[i].Name) + " is not on " + c.name() + ".")
			}
			return ended(c.starts.NoFolder(s, c.name()))
		}
		return s.Seq, nil
	}
	reports, ok := c.sync.(interface{ Report() []lfsync.SpaceReport })
	if !ok {
		return s.Seq, nil
	}
	for _, r := range reports.Report() {
		if r.SpaceID != s.SpaceID {
			continue
		}
		switch {
		case r.State == contract.SyncPaused:
			return ended("The sync is paused on " + c.name() + ". To go on, type there: lunafold sync resume")
		case r.State == contract.SyncPausedRootMissing:
			if statustext.NoRight(r.LastError) != "" {
				return ended(c.name() + " does not let Lunafold read the folder " + spaces[i].Name + ". Type there: lunafold status")
			}
			return ended("The folder " + spaces[i].Name + " is missing on " + c.name() + ".")
		case slices.ContainsFunc(r.Warnings, func(w contract.Warning) bool { return w.Details["rule"] == "disk_full" }):
			return ended("The disk of " + c.name() + " is too full for the files.")
		}
	}
	return s.Seq, nil
}

// values places the .env values that wait for this computer, and notes when some of the project are not here. The start waits as long as
// the hub does not answer. What this computer's own file keeps comes never (values.md §10.5), so the output says that instead.
func (c *commands) values(ctx context.Context, s starts.Start, say func(starts.State)) (notes []string, err error) {
	unsure := false
	hub, cancel := context.WithTimeout(ctx, contract.DataAnswerMs*time.Millisecond)
	defer cancel()
	if c.o.Bring != nil {
		if err := c.o.Bring(hub, s.SpaceID, s.Cwd); err != nil {
			c.log.Info("the values of a project were not brought", "error", logsafe.Err(err))
			if contract.IsCode(err, contract.CodeUnavailable) || contract.IsCode(err, contract.CodeRateLimited) {
				say(starts.State{Text: "waiting for the .env values"})
				return nil, err
			}
			unsure = true
		}
	}
	hub, cancel = context.WithTimeout(ctx, contract.DataAnswerMs*time.Millisecond)
	defer cancel()
	lack, own, err := c.lacksValues(hub, s)
	if err != nil {
		c.log.Info("nobody knows whether the values of a project are here", "error", logsafe.Err(err))
	}
	text := ""
	switch {
	case len(own) > 0:
		text = statustext.OwnValues(own, c.name())
	case unsure || err != nil:
		text = "Nobody knows whether the .env values on " + c.name() + " are the newest."
	}
	c.mu.Lock()
	if delete(c.older, s.JobID); text != "" {
		if c.older == nil {
			c.older = map[string]string{}
		}
		c.older[s.JobID] = text
	}
	c.mu.Unlock()
	if lack {
		notes = []string{"env"}
	}
	return notes, ctx.Err()
}

// lacksValues reports whether the router knows a name of the project that none of its environment files has here, and which of them
// keep values of their own although another computer has newer ones.
func (c *commands) lacksValues(ctx context.Context, s starts.Start) (lack bool, own []string, err error) {
	view, err := c.d.Node.API.Values(ctx)
	if err != nil || len(view.Files) == 0 {
		return false, nil, err
	}
	space, root, err := c.project(s)
	if err != nil {
		return false, nil, err
	}
	defer space.Close()
	files := slices.DeleteFunc(view.Files, func(f contract.ValuesFile) bool { return f.SpaceID != s.SpaceID || f.Root != root })
	found, left, _, cut, err := envfile.Find(ctx, space, root, envfile.Look{})
	var kept []contract.ValuesFileRef
	if c.o.Own != nil {
		kept = c.o.Own()
	}
	me := c.d.Node.DeviceID()
	for _, f := range files {
		if slices.Contains(kept, f.ValuesFileRef) || slices.ContainsFunc(f.On, func(on contract.ValuesOn) bool { return on.DeviceID == me && isLater(f, on) }) {
			own = append(own, f.Name)
		}
	}
	return err == nil && lacksNames(files, found, left, cut), own, err
}

// isLater reports whether another computer has a text from after the last one that this computer took or compared its own file with, or
// from after it got the file when there was none: it can be newer than what is here, and it did not come (values.md §10.5).
func isLater(f contract.ValuesFile, here contract.ValuesOn) bool {
	return f.By != here.DeviceID && f.Edited != nil && *f.Edited > *cmp.Or(here.Edited, &here.At)
}

// lacksNames compares what the router knows of a project with what envfile.Find found there.
func lacksNames(files []contract.ValuesFile, found []envfile.Found, left []envfile.Left, cut bool) bool {
	if cut { // the rest can be in what nobody looked at
		return false
	}
	here := map[string]bool{}
	for _, f := range found {
		for _, name := range f.Names {
			here[name] = true
		}
	}
	return slices.ContainsFunc(files, func(f contract.ValuesFile) bool {
		if slices.ContainsFunc(left, func(l envfile.Left) bool { return l.Name == f.Name }) {
			return false // the file is here, and what it has was not read
		}
		return slices.ContainsFunc(f.Names, func(name string) bool { return !here[name] })
	})
}

// project opens the space of a start and finds the folder of its project there. The caller closes it.
func (c *commands) project(s starts.Start) (space *os.Root, root string, err error) {
	for _, l := range c.d.spaces() {
		if l.SpaceID != s.SpaceID {
			continue
		}
		if space, err = os.OpenRoot(l.Path); err != nil {
			return nil, "", err
		}
		if root, err = envfile.ProjectRoot(space, s.Cwd); err != nil {
			space.Close()
			return nil, "", err
		}
		return space, root, nil
	}
	return nil, "", fs.ErrNotExist
}

// packages waits for an install that runs here or is next. It starts none, and a start is never refused because of packages.
func (c *commands) packages(ctx context.Context, s starts.Start, say func(starts.State)) (notes []string, err error) {
	if c.o.Installed != nil {
		wait, cancel := context.WithTimeout(ctx, c.setup)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- c.o.Installed(wait, s.SpaceID, s.Cwd) }()
		select {
		case err = <-done:
		case <-time.After(time.Second): // most of the time there is none
			say(starts.State{Text: "installing packages"})
			err = <-done
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			c.log.Info("an install did not end before a command starts", "error", logsafe.Err(err))
		}
	}
	bare, err := c.lacksPackages(ctx, s)
	if err != nil {
		c.log.Info("nobody knows whether the packages of a project are here", "error", logsafe.Err(err))
	}
	if bare {
		notes = []string{"packages"}
	}
	return notes, ctx.Err()
}

// lacksPackages reports whether there is a lock file for the command's folder and nobody made its packages here.
func (c *commands) lacksPackages(ctx context.Context, s starts.Start) (bool, error) {
	space, root, err := c.project(s)
	if err != nil {
		return false, err
	}
	defer space.Close()
	project, err := space.OpenRoot(cmp.Or(root, "."))
	if err != nil {
		return false, err
	}
	defer project.Close()
	n, err := needs.Look(ctx, project, nil)
	if err != nil {
		return false, err
	}
	// The packages of the closest folder at or above the command's, else all of those below it.
	below := strings.TrimPrefix(strings.TrimPrefix(s.Cwd, root), "/")
	near, found := "", false
	for _, u := range n.Units {
		if inside(below, u.Folder) && (!found || len(u.Folder) > len(near)) {
			near, found = u.Folder, true
		}
	}
	for _, u := range n.Units {
		if u.Lock != "" && (found && u.Folder == near || !found && inside(u.Folder, below)) && !c.madePackages(project, u) {
			return true, nil
		}
	}
	return false, nil
}

// inside reports whether p is folder or below it.
func inside(p, folder string) bool {
	return folder == "" || p == folder || strings.HasPrefix(p, folder+"/")
}

// madePackages reports whether somebody made packages for the unit, also halfway or in a place of his own: that is his work.
func (c *commands) madePackages(project *os.Root, u needs.Unit) bool {
	if u.Language == needs.Go { // go itself brings them
		return true
	}
	folder, err := fs.ReadDir(project.FS(), cmp.Or(u.Folder, "."))
	if err != nil {
		return true
	}
	for _, f := range folder {
		name := f.Name()
		if u.Language == needs.Node {
			if name == "node_modules" || name == ".pnp.cjs" {
				return true
			}
			continue
		}
		if slices.Contains([]string{".venv", "venv", "environment.yml", "environment.yaml"}, name) {
			return true
		}
		for _, mark := range []string{"pyvenv.cfg", "conda-meta"} {
			if _, err := project.Lstat(path.Join(u.Folder, name, mark)); err == nil {
				return true
			}
		}
	}
	return u.Language == needs.Python && c.madeElsewhere(filepath.Join(project.Name(), filepath.FromSlash(u.Folder)))
}

// madeElsewhere looks for a Python environment with the name of the folder where conda, Poetry and Pipenv keep theirs.
func (c *commands) madeElsewhere(folder string) bool {
	home, name := c.d.opts.Home, filepath.Base(folder)
	if list, err := os.Open(filepath.Join(home, ".conda", "environments.txt")); err == nil {
		defer list.Close()
		for lines := bufio.NewScanner(list); lines.Scan(); {
			if filepath.Base(strings.TrimSpace(lines.Text())) == name {
				return true
			}
		}
	}
	poetry, pipenv := filepath.Join(home, ".cache", "pypoetry"), filepath.Join(home, ".local", "share", "virtualenvs")
	switch runtime.GOOS {
	case "darwin":
		poetry = filepath.Join(home, "Library", "Caches", "pypoetry")
	case "windows":
		poetry, pipenv = filepath.Join(home, "AppData", "Local", "pypoetry", "Cache"), filepath.Join(home, ".virtualenvs")
	}
	for _, dir := range []string{filepath.Join(poetry, "virtualenvs"), pipenv} {
		all, _ := os.ReadDir(dir)
		if slices.ContainsFunc(all, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), name+"-") }) {
			return true
		}
	}
	return false
}

func (c *commands) env(ctx context.Context, s starts.Start) (env []string, first string, err error) {
	env, asked, err := c.shell.get(ctx)
	if err != nil {
		return nil, "", err
	}
	if !asked {
		first = plainWord
	}
	c.mu.Lock()
	if older := c.older[s.JobID]; older != "" {
		first = strings.TrimPrefix(first+"\n[Lunafold: "+older+"]", "\n")
	}
	delete(c.older, s.JobID)
	c.mu.Unlock()
	if c.o.Tools != nil {
		env = inFront(env, c.o.Tools(s.Dir))
	}
	if onPC {
		project := s.Dir
		if space, root, err := c.project(s); err == nil {
			project = filepath.Join(space.Name(), filepath.FromSlash(root))
			space.Close()
		}
		env = forPC(env, c.d.opts.Home, s.Dir, project)
	}
	return env, first, nil
}

func (c *commands) said(ctx context.Context, spaceID, folder string) ([]contract.FreshFile, error) {
	fresh, ok := c.d.data.(contract.FreshData)
	if !ok {
		return nil, contract.NewError(contract.CodeUnavailable, "this computer cannot say what its big files are now")
	}
	return fresh.Said(ctx, spaceID, folder)
}

// refused is the file that this computer could not keep under its name, or the link that stands in its way.
func (c *commands) refused(spaceID, path string) (name string, link bool) {
	if of, ok := c.d.data.(refuser); ok {
		return of.Refused(spaceID, path)
	}
	return "", false
}

// inUse is contract.DataInUse.DatabasesInUse for this computer.
func (c *commands) inUse(ctx context.Context, spaceID, project string) (dbs []contract.UnsentFile, others bool) {
	if of, ok := c.d.data.(contract.DataInUse); ok {
		return of.DatabasesInUse(ctx, spaceID, project)
	}
	return nil, true
}

func (c *commands) notes() []string {
	if c.d.opts.TestHooks || keepawake.Holds(context.Background()) {
		return nil
	}
	return []string{"sleeps"}
}
