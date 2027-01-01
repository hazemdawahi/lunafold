package runner

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
)

// commands are the commands that the owner's computers start on this server (jobs.md §13). A nil one takes none.
type commands struct {
	r      *runner
	starts *starts.Starts

	mu      sync.Mutex
	n       *node.Node
	hints   *Quiet
	data    node.BigFiles
	heads   map[string]int64  // by job: the commit that its space has to have here
	without map[string]string // by job: the project without whose values it starts
}

// newCommands reads the starts that wait. The zero Host keeps no commands: then there are none, and hello says so.
func (r *runner) newCommands(h starts.Host) error {
	if r.o.commands != nil {
		h = r.o.commands(r)
	}
	if !h.Keeps() {
		return nil
	}
	c := &commands{r: r, heads: map[string]int64{}, without: map[string]string{}}
	var err error
	c.starts, err = starts.New(starts.Options{Host: h, Notes: filepath.Join(r.stateDir(), "starts"),
		BootID: node.BootID(contract.DeviceMachine), Server: true, Spaces: r.spaces, Place: c.place(), Sync: c, Hub: c, Moved: c.moved, InUse: c.inUse, At: starts.TestKillAt(),
		Book: r.book, Refusals: &r.unsigned, Clock: r.clock, Logger: r.log.With("component", "starts")})
	if err != nil {
		return err
	}
	r.commands = c
	return nil
}

// jobStarts is what the jobs of this server show of them; nil for none.
func (c *commands) jobStarts() contract.JobStarts {
	if c == nil {
		return nil
	}
	return c.starts
}

// caps adds the capability for starts.
func (c *commands) caps(said []contract.Capability) []contract.Capability {
	if c == nil {
		return said
	}
	return append(slices.Clone(said), contract.CapabilityJobStart)
}

// on gives them a new node.
func (c *commands) on(n *node.Node, hints *Quiet, data node.BigFiles) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.n, c.hints, c.data = n, hints, data
	c.mu.Unlock()
	n.WS.Handle(contract.TypeJobStart, c.starts.Take)
}

func (c *commands) run(ctx context.Context) {
	if c == nil {
		return
	}
	if err := c.starts.Run(ctx); err != nil && ctx.Err() == nil {
		c.r.log.Error("no command starts here any more", "err", err)
	}
}

func (c *commands) stopping() {
	if c != nil {
		c.starts.Stopping()
	}
}

// held is node.Config.Held.
func (c *commands) held(ns string) []string {
	if c == nil {
		return nil
	}
	return c.starts.Held(ns)
}

func (c *commands) folders() []contract.DataProject {
	if c == nil {
		return nil
	}
	return c.starts.Folders()
}

func (c *commands) node() *node.Node {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func (c *commands) bigFiles() node.BigFiles {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.data
}

// moved is another number while big files of a project come here.
func (c *commands) moved(spaceID, project string) (n int64) {
	d := c.bigFiles()
	if d == nil {
		return 0
	}
	for _, f := range d.Coming(spaceID, project) {
		n -= f.Left
	}
	return n
}

// inUse is contract.DataInUse.DatabasesInUse for this server.
func (c *commands) inUse(ctx context.Context, spaceID, project string) (dbs []contract.UnsentFile, others bool) {
	if d, ok := c.bigFiles().(contract.DataInUse); ok {
		return d.DatabasesInUse(ctx, spaceID, project)
	}
	return nil, true
}

var _ contract.DataInUse = (*datasync.Device)(nil)

// ---------------------------------------------------------------------------------------------
// The file sync and the router of the node that is there now
// ---------------------------------------------------------------------------------------------

func (c *commands) files() starts.Syncer { return c.node().Syncer.(starts.Syncer) }

func (c *commands) AppliedIn(ns, folder string) (int64, string) {
	return c.files().AppliedIn(ns, folder)
}
func (c *commands) DownloadedBytes(ns string) int64 { return c.files().DownloadedBytes(ns) }
func (c *commands) PendingPaths(ns string) []string { return c.files().PendingPaths(ns) }
func (c *commands) Unsent(ns string) ([]contract.UnsentFile, bool) {
	return c.files().Unsent(ns)
}

func (c *commands) RefusedIn(ns, folder string) (path, rule string) {
	if s, ok := c.files().(contract.SyncerRefused); ok {
		return s.RefusedIn(ns, folder)
	}
	return "", ""
}

func (c *commands) InUseIn(ns, folder string) []string {
	if s, ok := c.files().(contract.SyncerInUse); ok {
		return s.InUseIn(ns, folder)
	}
	return nil
}

func (c *commands) ComesNow(ns string) *contract.LargeComing {
	if s, ok := c.files().(contract.SyncerComing); ok {
		return s.ComesNow(ns)
	}
	return nil
}

// Hold, AppliedPast and WaitsIn are contract.SyncerHold. With a file sync that has none of it every command sees each change.
func (c *commands) Hold(ctx context.Context, ns, folder string, upTo int64, begin func()) (int64, error) {
	if s, ok := c.files().(contract.SyncerHold); ok {
		return s.Hold(ctx, ns, folder, upTo, begin)
	}
	begin()
	return upTo, nil
}

func (c *commands) AppliedPast(ns, folder string) (int64, string) {
	return starts.AppliedPast(c.files(), ns, folder)
}

func (c *commands) WaitsIn(ns, folder string) string {
	if s, ok := c.files().(contract.SyncerHold); ok {
		return s.WaitsIn(ns, folder)
	}
	return ""
}

// NotHereIn and WaitingIn are contract.SyncerNotHere and contract.SyncerWaiting.
func (c *commands) NotHereIn(ns, folder string) []contract.NotHere {
	if s, ok := c.files().(contract.SyncerNotHere); ok {
		return s.NotHereIn(ns, folder)
	}
	return nil
}

// DeletedHere is contract.SyncerDeletes.
func (c *commands) DeletedHere(ns, folder string) []string {
	if s, ok := c.files().(contract.SyncerDeletes); ok {
		return s.DeletedHere(ns, folder)
	}
	return nil
}

func (c *commands) WaitingIn(ns, folder string) []string {
	if s, ok := c.files().(contract.SyncerWaiting); ok {
		return s.WaitingIn(ns, folder)
	}
	return nil
}

func (c *commands) Private(ns, folder string) []string {
	if s, ok := c.files().(contract.SyncerPrivate); ok {
		return s.Private(ns, folder)
	}
	return nil
}

func (c *commands) Flush(ctx context.Context, ns string, first ...string) (int64, error) {
	return c.files().Flush(ctx, ns, first...)
}

func (c *commands) CheckResult(ctx context.Context, ns, project, path string, dir bool) (contract.ResultRefusal, error) {
	if s, ok := c.files().(contract.SyncerResults); ok {
		return s.CheckResult(ctx, ns, project, path, dir)
	}
	return "", errors.ErrUnsupported
}

func (c *commands) SendResults(ctx context.Context, ns string, paths []string, end contract.ResultsEnd) (contract.SentResults, error) {
	if s, ok := c.files().(contract.SyncerResults); ok {
		return s.SendResults(ctx, ns, paths, end)
	}
	return contract.SentResults{}, errors.ErrUnsupported
}

func (c *commands) ResultsIn(ns string, paths []string, again bool) contract.MissingResults {
	if s, ok := c.files().(contract.SyncerResults); ok {
		return s.ResultsIn(ns, paths, again)
	}
	return contract.MissingResults{}
}

// runs is node.Config.Runs.
func (c *commands) runs(spaceID, path string) bool { return c != nil && c.starts.RunsIn(spaceID, path) }

func (c *commands) DataMissing(ctx context.Context, spaceID, cwd, on string) (contract.DataMissing, error) {
	return c.node().API.DataMissing(ctx, spaceID, cwd, on)
}

// ---------------------------------------------------------------------------------------------
// The place
// ---------------------------------------------------------------------------------------------

func (c *commands) place() starts.Place {
	p := starts.Place{Allowed: func(context.Context) bool { return c.node().HasWholeFolder() }, Use: c.use, Files: c.applied, Values: c.values, Packages: c.packages, Env: c.env}
	if c.r.o.BigFiles {
		p.Said = c.said
	}
	return p
}

// takes ends a start whose files cannot come at all.
func (c *commands) takes(n *node.Node, spaceID string) error {
	if !slices.ContainsFunc(c.r.spaces(), func(l contract.LocalSpace) bool { return l.SpaceID == spaceID }) {
		return &starts.Ended{Why: "files", Text: "The workspace is not on " + c.starts.Name() + " any more."}
	}
	if err := spaceTooLarge(n, spaceID); err != nil {
		return &starts.Ended{Why: "files", Text: c.starts.Name() + " has too little free space for the files."}
	}
	return nil
}

// use brings the project of a start, for a server that has only those that ran there (server-projects.md). What the file sync cannot
// do before somebody does something, it says in words for the owner; a message that begins with "sync: " is none.
func (c *commands) use(ctx context.Context, s starts.Start, say func(starts.State)) ([]string, error) {
	n := c.node()
	if err := c.takes(n, s.SpaceID); err != nil {
		return nil, err
	}
	used := usedHere(n.Syncer.Status(), s.SpaceID, s.Cwd)
	comes := func() {
		text := c.starts.Name() + " gets this project now. A server has only the projects that ran there."
		if used {
			text = c.starts.Comes(s.SpaceID, s.Cwd, "waiting for your files")
		}
		say(starts.State{Text: text, Mark: strconv.FormatInt(n.Syncer.DownloadedBytes(s.SpaceID), 10)})
	}
	got := make(chan error, 1)
	go func() { got <- n.Syncer.Use(ctx, s.SpaceID, s.Cwd) }()
	tick := c.r.clock.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-tick.C():
			comes()
		case err := <-got:
			var ce *contract.Error
			switch {
			case err == nil:
				return nil, nil
			case !errors.As(err, &ce) || ce.Retryable:
				comes()
			case !strings.HasPrefix(ce.Message, "sync: "):
				return nil, &starts.Ended{Why: "files", Text: ce.Message}
			case ce.Details["pausedReason"] != nil:
				return nil, &starts.Ended{Why: "files", Text: "The files do not come to " + c.starts.Name() + ": its sync is paused."}
			case ce.Code == contract.CodeInvalidRequest:
				return nil, &starts.Ended{Why: "files", Text: "The folder " + path.Base(s.Cwd) + " cannot come to " + c.starts.Name() + "."}
			}
			return nil, err // such as after a restart, when the file sync has not begun yet
		}
	}
}

// usedHere reports whether a folder is in a project that this server has. Without a list it has all of them.
func usedHere(st []contract.NamespaceSyncStatus, spaceID, folder string) bool {
	i := slices.IndexFunc(st, func(n contract.NamespaceSyncStatus) bool { return n.Namespace == spaceID })
	return i >= 0 && (st[i].Projects == nil || slices.ContainsFunc(st[i].Projects, func(p string) bool {
		return p == "" || p == folder || strings.HasPrefix(folder, p+"/")
	}))
}

// applied: the server needs the start's own commit, and what it let go by while nothing worked here (stream.md §7.6).
func (c *commands) applied(_ context.Context, s starts.Start) (int64, error) {
	n := c.node()
	if err := c.takes(n, s.SpaceID); err != nil {
		return 0, err
	}
	c.mu.Lock()
	hints, seq := c.hints, c.heads[s.JobID]
	c.mu.Unlock()
	if seq == 0 {
		seq = max(s.Seq, hints.Release(s.SpaceID))
		c.mu.Lock()
		c.heads[s.JobID] = seq
		c.mu.Unlock()
		n.Syncer.OnHead(s.SpaceID, seq)
	}
	return seq, nil
}

// values: what the owner's list allows is placed, and what it does not allow waits for a list that does (values.md §12.5), or for a
// "start without them". The signed report says that it waits, and a computer asks him.
func (c *commands) values(ctx context.Context, s starts.Start, say func(starts.State)) ([]string, error) {
	root := ""
	for _, l := range c.r.spaces() {
		if l.SpaceID == s.SpaceID {
			root = l.Path
		}
	}
	project := path.Base(filepath.ToSlash(filepath.Join(root, filepath.FromSlash(s.Project))))
	done := func(without bool) ([]string, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if without {
			c.without[s.JobID] = project
		}
		return nil, nil
	}
	c.r.values.Ready(ctx, s.SpaceID, s.Cwd)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		c.r.values.Look()
		state, next := c.r.values.Asked(s.SpaceID, s.Cwd)
		switch {
		case state == values.AskedYes:
			if s.WithoutEnv {
				return done(true)
			}
			say(starts.State{Text: "waiting for your yes to use the .env values of " + project, Asks: true})
		case state == values.AskedNothing:
			return done(false)
		case s.WithoutEnv:
			return done(true)
		case state == values.AskedNone:
			why := c.r.values.Missing(s.SpaceID, s.Cwd)
			if why == "" {
				why = "No computer that is on can send them."
			}
			return nil, &starts.Ended{Why: "env", Text: c.starts.Name() + " does not have the .env values of " + project + ". " + why}
		default:
			say(starts.State{Text: "waiting for the .env values of " + project})
		}
		t := c.r.clock.NewTimer(contract.RunDataAskMs * time.Millisecond)
		select {
		case <-next:
		case <-t.C():
			c.r.values.Ready(ctx, s.SpaceID, s.Cwd)
		case <-ctx.Done():
		}
		t.Stop()
	}
}

// packages makes the project ready, as for a session (environment.md §10). What fails there ends the start with its reason.
func (c *commands) packages(ctx context.Context, s starts.Start, say func(starts.State)) ([]string, error) {
	p, ask := c.r.projects, engine.ReadyRequest{SpaceID: s.SpaceID, Cwd: s.Cwd, SessionID: s.JobID, Trusted: func(context.Context) bool { return true }}
	type answer struct {
		steps []projectenv.Step
		err   error
	}
	got := make(chan answer, 1)
	go func() {
		for {
			steps, err := p.ReadyFor(ctx, ask, s.AskedAt)
			if errors.Is(err, engine.ErrNotYet) && c.r.pause(ctx, time.Second) {
				continue
			}
			got <- answer{steps, err}
			return
		}
	}()
	tick := c.r.clock.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-tick.C():
			now := p.now(ask)
			say(starts.State{Text: doing(now), Mark: now})
		case a := <-got:
			if a.err != nil {
				return nil, a.err
			}
			for _, step := range a.steps {
				if step.State == machine.Failed {
					return nil, &starts.Ended{Why: "setup", Text: fmt.Sprintf("%s%s did not work on %s: %s.", step.What, projectenv.In(step), c.starts.Name(), strings.TrimSuffix(step.Why, "."))}
				}
			}
			if slices.ContainsFunc(a.steps, func(s projectenv.Step) bool { return s.Old }) {
				return nil, &starts.Ended{Why: "setup", Text: "Something still runs in this project on " + c.starts.Name() + ", and the packages changed. Stop it first, or wait."}
			}
			return nil, nil
		}
	}
}

// doing is the step of a project that runs now, behind "It is getting ready: ".
func doing(what string) string {
	switch {
	case what == "":
		return "looking at the packages"
	case strings.HasPrefix(what, "Packages "):
		return "installing packages " + strings.TrimPrefix(what, "Packages ")
	case what == "Setup script":
		return "running .lunafold/setup.sh"
	}
	for _, k := range []needs.Kind{needs.Postgres, needs.Redis, needs.MySQL, needs.MongoDB} {
		if what == k.Title() {
			return "starting " + what
		}
	}
	return "installing " + what
}

// pause waits for d and reports whether ctx goes on.
func (r *runner) pause(ctx context.Context, d time.Duration) bool {
	t := r.clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C():
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

// env is that of an agent in this folder (environment.md §10.5), with the author that git has on the computer that asked.
func (c *commands) env(_ context.Context, s starts.Start) (env []string, first string, err error) {
	c.mu.Lock()
	if project := c.without[s.JobID]; project != "" {
		first = "[Lunafold: this runs without the .env values of " + project + ".]"
	} else if own := c.r.values.OwnIn(s.SpaceID, s.Cwd); len(own) > 0 {
		first = "[Lunafold: " + statustext.OwnValues(own, c.starts.Name()) + "]"
	}
	delete(c.without, s.JobID)
	delete(c.heads, s.JobID)
	c.mu.Unlock()
	env = append(c.r.programEnv(c.r.projects.search()), c.r.projects.agentEnv(s.Dir, true)...)
	if s.Git != nil {
		env = append(env, "GIT_AUTHOR_NAME="+s.Git.Name, "GIT_AUTHOR_EMAIL="+s.Git.Email, "GIT_COMMITTER_NAME="+s.Git.Name, "GIT_COMMITTER_EMAIL="+s.Git.Email)
	}
	return env, first, nil
}

// said is what the router does not know yet of the big files here (contract.FreshData).
func (c *commands) said(ctx context.Context, spaceID, folder string) ([]contract.FreshFile, error) {
	d, ok := c.bigFiles().(contract.FreshData)
	if !ok {
		return nil, contract.NewError(contract.CodeUnavailable, "nobody here knows the big files")
	}
	return d.Said(ctx, spaceID, folder)
}
