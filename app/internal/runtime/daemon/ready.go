package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/installed"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hardware"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// ReadyOptions switch the whole of environment.md §11 on or off, whatever contract.ComputerReady says: for tests.
type ReadyOptions struct {
	Off bool
	// Machine changes the machine that an install gets; nil: this computer as it is.
	Machine func(*projectenv.Machine)
}

func (d *Daemon) getsReady() bool {
	if o := d.opts.Ready; o != nil {
		return !o.Off
	}
	return contract.ComputerReady
}

// ready brings the owner's tools to a computer that joined, and makes his projects ready (environment.md §11.5). What may be
// installed of a project stands in readyproject.go, and what waits for the owner in readylook.go.
type ready struct {
	d     *Daemon
	clock contract.Clock
	file  string // state/ready.json: only a computer that joined has it
	data  string // ~/.lunafold
	links string // the folder of projectenv.Link
	boxes string // the copies of projects that installs work in
	home  string
	woken chan struct{}
	// One install at a time in each lane: a project's, and Homebrew's or npm's. A small computer has one for all.
	projectLane, toolsLane chan struct{}
	jobs                   sync.WaitGroup

	looking sync.Mutex // one look at a time; it guards what follows
	looked  map[string]lookedAt
	used    map[string]int64 // when a session was active last, by the project
	newest  string           // the project of the newest session
	asked   time.Time        // the router, for used and newest
	brewAt  string           // homebrew.Changed at the last read
	mine    *contract.HomebrewList
	at      time.Time // of the last look
	stamp   string    // then

	mu       sync.Mutex
	began    bool // the file is there
	mem      readyMemory
	saved    string
	proofs   map[string][]contract.InstalledLock // of the other computers, by projectKey(space, lock file); the best first
	listed   bool                                // all their lists are here
	seen     []*readyProject                     // in the order of the installs; nil: not looked yet
	stood    map[string]stood                    // how the packages of a unit stood
	cameWith map[string]folderCame               // of came
	coming   bool                                // something still comes by itself
	open     bool                                // nobody can say yet how all projects stand
	brew     homebrew.Todo
	full     []homebrew.Item // of brew.Install, those without room
	short    int64           // and the room that they lack
	hasBrew,
	hasApple bool // Homebrew, and Apple's command line tools, are here
	rests    map[string]time.Time     // what waits a while before it is begun again: a project, a manager, or "homebrew"
	now      map[string]*restore.Work // what runs, by the lane
	brewSaid string                   // how the last tool of Homebrew failed
	work     context.Context          // of all jobs; nil: none may run
	stop     context.CancelFunc
}

// readyMemory is state/ready.json.
type readyMemory struct {
	Projects map[string]projectMemory `json:"projects"`
	Homebrew homebrew.Memory          `json:"homebrew"`
}

type projectMemory struct {
	Yes   string              `json:"yes,omitempty"` // the token of what the owner looked at and allowed
	Not   string              `json:"not,omitempty"` // the token of what he does not want here
	Units map[string]unitDone `json:"units,omitempty"`
}

// unitDone is what this computer did for a unit.
type unitDone struct {
	Tool   string `json:"tool,omitempty"`   // in words: "Node 22"
	ToolOf string `json:"toolOf,omitempty"` // the digest of what the project asked for then
	ToolAt string `json:"toolAt,omitempty"` // the owner's own program for its language, then
	Was    bool   `json:"was,omitempty"`    // its folder of packages was here once: when it is gone, the owner deleted it
	// Ended is installed.Ended after Lunafold's own install. Another one is the owner's work, and what follows does not hold.
	Ended int64  `json:"ended,omitempty"`
	Alone bool   `json:"alone,omitempty"` // the project's own part of the install was left out
	Seq   *int64 `json:"seq,omitempty"`   // of a whole install: the commit whose files it was made of
	// Broke is how the project's own part failed. It is left out until what an install reads changes, or the owner asks.
	Broke  *broke   `json:"broke,omitempty"`
	Failed *failure `json:"failed,omitempty"`
}

type broke struct {
	Said string `json:"said"`
	Of   string `json:"of"` // the digest of what it read
}

type failure struct {
	Kind  restore.Kind `json:"kind"`
	Name  string       `json:"name,omitempty"`
	Said  string       `json:"said,omitempty"`
	Fix   string       `json:"fix,omitempty"`
	Times int          `json:"times"` // one after the other
	Next  time.Time    `json:"next"`
	Files string       `json:"files,omitempty"` // digest of what an install reads
	Need  int64        `json:"need,omitempty"`  // room
}

func newReady(d *Daemon, clock contract.Clock) *ready {
	root := d.opts.Paths.Root
	r := &ready{d: d, clock: clock, file: filepath.Join(d.opts.Paths.StateDir, "ready.json"), data: root, links: filepath.Join(root, "tools"),
		boxes: filepath.Join(root, "ready"), home: d.opts.Home, woken: make(chan struct{}, 1), projectLane: make(chan struct{}, 1), looked: map[string]lookedAt{},
		used: map[string]int64{}, stood: map[string]stood{}, cameWith: map[string]folderCame{}, rests: map[string]time.Time{}, now: map[string]*restore.Work{}}
	r.toolsLane = r.projectLane
	if contract.ComputerInstallsMax > 1 && runtime.NumCPU() >= contract.ComputerInstallsCpus && memory() >= contract.ComputerInstallsMemory {
		r.toolsLane = make(chan struct{}, 1)
	}
	if data, err := os.ReadFile(r.file); err == nil {
		r.began = true
		if json.Unmarshal(data, &r.mem) != nil {
			r.mem = readyMemory{}
		}
	}
	if r.mem.Projects == nil {
		r.mem.Projects = map[string]projectMemory{}
	}
	return r
}

// memory is what this computer has, 0 when nobody knows.
func memory() int64 {
	ended, cancel := context.WithCancel(context.Background())
	cancel() // no program is asked about its graphics cards
	if n := hardware.Read(ended, hardware.Options{}).MemoryBytes; n != nil {
		return *n
	}
	return 0
}

// begin is called when this computer is found to be one that joined.
func (r *ready) begin() {
	if !r.d.getsReady() || contract.HostOS() == contract.OSWindows {
		return
	}
	r.mu.Lock()
	r.began = true
	r.mu.Unlock()
	r.save()
	r.wake()
}

// on reads getReady of config.json each time, so that a change counts at once.
func (r *ready) on() bool {
	r.mu.Lock()
	began := r.began
	r.mu.Unlock()
	if !began || !r.d.getsReady() || contract.HostOS() == contract.OSWindows {
		return false
	}
	var c contract.LaptopConfig
	data, err := os.ReadFile(r.d.opts.Paths.ConfigFile)
	return err == nil && json.Unmarshal(data, &c) == nil && (c.GetReady == nil || *c.GetReady)
}

func (r *ready) online() bool {
	return r.d.Node.WS.State() == contract.ConnReady && r.d.Node.Engine.Awake()
}

func (r *ready) wake() {
	select {
	case r.woken <- struct{}{}:
	default:
	}
}

// run looks and installs until ctx ends.
func (r *ready) run(ctx context.Context) {
	defer r.jobs.Wait()
	_ = os.RemoveAll(r.boxes) // of an install that the last stop ended
	tick := r.clock.NewTicker(contract.ComputerLookMs * time.Millisecond)
	defer tick.Stop()
	for woken := true; ; {
		if !r.on() {
			r.end()
			woken = true // once it is on again
		} else {
			if woken || r.news() {
				r.look(ctx)
				woken = false
			}
			r.start(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-r.woken:
			woken = true
		case <-tick.C():
		}
	}
}

// news reports whether a look may find something: while files or lists are on their way, when what it reads changed, and now
// and then. An install that ends wakes the loop.
func (r *ready) news() bool {
	r.looking.Lock()
	defer r.looking.Unlock()
	r.mu.Lock()
	open := r.open
	r.mu.Unlock()
	since := r.clock.Now().Sub(r.at)
	return open || since < 0 || since >= contract.DeviceStatusIdleIntervalMs*time.Millisecond ||
		since >= contract.ComputerInstallQuietMs*time.Millisecond && r.reads() != r.stamp
}

// glance has the loop look again when somebody asks and its last look is not of now: he may have done himself what a line says.
func (r *ready) glance() {
	if !r.looking.TryLock() {
		return // it looks
	}
	defer r.looking.Unlock()
	if r.clock.Now().Sub(r.at) >= contract.ComputerLookMs*time.Millisecond {
		r.wake()
	}
}

// reads is another text when something changed that a look reads: a file of a space, a list of another computer, Homebrew or
// Apple's tools, and the room when something waits for it.
func (r *ready) reads() string {
	var b strings.Builder
	r.mu.Lock()
	room := r.short > 0 || slices.ContainsFunc(r.seen, func(p *readyProject) bool { return p.trouble != nil && p.trouble.Kind == restore.NoRoom })
	r.mu.Unlock()
	if room {
		free, _, _ := r.machine(true).Free(r.data)
		fmt.Fprintln(&b, free/1e8) // as fine as the numbers that he reads
	}
	for _, s := range r.d.spaces() {
		fmt.Fprintln(&b, s.SpaceID, r.d.Node.Syncer.AppliedSeq(s.SpaceID))
	}
	prefix, _ := homebrew.Find()
	fmt.Fprintln(&b, prefix)
	lists, _ := filepath.Glob(filepath.Join(r.d.tools.lists, "*.json"))
	for _, name := range append(lists, filepath.Join(prefix, "Cellar"), "/Library/Developer/CommandLineTools", "/var/db/xcode_select_link") {
		if st, err := os.Lstat(name); err == nil {
			fmt.Fprintln(&b, name, st.ModTime().UnixNano())
		}
	}
	return b.String()
}

// end ends what runs: getReady is false.
func (r *ready) end() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stop != nil {
		r.stop()
		r.stop, r.work = nil, nil
	}
}

// turn waits until the npm tools may install one, among the other installs.
func (r *ready) turn(ctx context.Context) (done func(), ok bool) {
	if !r.on() {
		return func() {}, true
	}
	select {
	case r.toolsLane <- struct{}{}:
		return func() { <-r.toolsLane; r.wake() }, true
	case <-ctx.Done():
		return nil, false
	}
}

type readyJob struct {
	lane chan struct{}
	run  func(context.Context)
}

// start begins what comes next in each lane that is free (§11.5): git, the project used last, its tools of Homebrew, the
// other projects, the other tools.
func (r *ready) start(ctx context.Context) {
	if !r.online() || ctx.Err() != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clock.Now()
	var git, first, rest, projects []readyJob
	if r.hasBrew && r.hasApple && !now.Before(r.rests["homebrew"]) {
		for _, i := range r.brew.Install {
			j := readyJob{r.toolsLane, func(ctx context.Context) { r.install(ctx, i) }}
			switch {
			case i.Name == "git" && i.First:
				git = append(git, j)
			case i.First:
				first = append(first, j)
			default:
				rest = append(rest, j)
			}
		}
	}
	last := 0
	for i, p := range r.seen {
		waits := func(name string) bool { return now.Before(r.rests[name]) }
		if p.work && !waits(p.key) && !slices.ContainsFunc(p.managers, waits) {
			if i == 0 {
				last = 1
			}
			projects = append(projects, readyJob{r.projectLane, func(ctx context.Context) { r.make(ctx, p, i > 0) }})
		}
	}
	for _, j := range slices.Concat(git, projects[:last], first, projects[last:], rest) {
		select {
		case j.lane <- struct{}{}:
		default:
			continue
		}
		if r.work == nil || r.work.Err() != nil {
			r.work, r.stop = context.WithCancel(ctx)
		}
		work := r.work
		r.jobs.Go(func() {
			j.run(work)
			<-j.lane
			r.wake()
		})
	}
}

// doing says what runs in a lane, for `lunafold back`; "" is nothing.
func (r *ready) doing(lane, what string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if delete(r.now, lane); what != "" {
		r.now[lane] = &restore.Work{What: what, Since: r.clock.Now().UnixMilli()}
	}
}

// working is what runs now.
func (r *ready) working() (all []restore.Work) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, lane := range slices.Sorted(maps.Keys(r.now)) {
		all = append(all, *r.now[lane])
	}
	return all
}

// machine is this computer for projectenv. Its programs run as the owner, and find a sudo first that only fails: with
// Touch ID the real one asks without a terminal. gently: behind all that the owner does.
func (r *ready) machine(gently bool) projectenv.Machine {
	env := append([]string{"HOME=" + r.home}, contract.NpmPassthroughEnv(r.d.env())...)
	no := filepath.Join(r.data, "tools", "no-sudo")
	env = append(env, "PATH="+strings.Join(append([]string{no}, r.path()...), string(filepath.ListSeparator)))
	for _, kv := range r.d.env() {
		if strings.HasPrefix(kv, "LANG=") {
			env = append(env, kv)
		}
	}
	if _, err := os.Stat(filepath.Join(no, "sudo")); err != nil {
		err := os.MkdirAll(no, 0o755)
		if err == nil {
			err = config.WriteFileAtomic(filepath.Join(no, "sudo"), []byte("#!/bin/sh\necho 'sudo: Lunafold never asks for a password' >&2\nexit 1\n"), 0o755)
		}
		if err != nil {
			r.d.log.Warn("the stand-in of sudo was not written", "error", err.Error())
		}
	}
	r.mu.Lock()
	if !r.hasApple {
		env = append(env, "DEVELOPER_DIR=/var/empty/lunafold") // else each call of git or cc opens a window
	}
	r.mu.Unlock()
	m := projectenv.Machine{Data: r.data, User: os.Getuid(), HTTP: &http.Client{}, Free: freeSpace, Now: r.clock.Now,
		Run:      machine.ExecHere(env, filepath.Join(r.d.opts.Paths.LogDir, "project"), gently),
		Computer: &machine.Computer{Packages: func(context.Context, string, string) (machine.Allowed, error) { return machine.Allowed{}, nil }}}
	if o := r.d.opts.Ready; o != nil && o.Machine != nil {
		o.Machine(&m)
	}
	return m
}

// appleTools reports whether a Mac has Apple's command line tools.
func (r *ready) appleTools(ctx context.Context) bool {
	r.mu.Lock()
	here := r.hasApple
	r.mu.Unlock()
	if here || contract.HostOS() != contract.OSDarwin {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, contract.ToolListTimeoutMs*time.Millisecond)
	defer cancel()
	out, err := proc.Output(ctx, contract.ProjectKillGraceMs*time.Millisecond, []string{"PATH=/usr/bin:/bin"}, "/usr/bin/xcode-select", "-p")
	return err == nil && isFolder(strings.TrimSpace(string(out)))
}

// look finds out what is left to do.
func (r *ready) look(ctx context.Context) {
	r.looking.Lock()
	defer r.looking.Unlock()
	teller, ok := r.d.Node.Syncer.(contract.RestoreTeller)
	if !ok {
		return
	}
	all, whole := teller.RestoreProjects()
	if !whole {
		return
	}
	now := r.clock.Now()
	r.at, r.stamp = now, r.reads()
	r.sessions(ctx, now, all)
	apple := r.appleTools(ctx)
	proofs := map[string][]contract.InstalledLock{}
	var brews []contract.HomebrewList
	lists := r.d.tools.manifests()
	for _, id := range slices.Sorted(maps.Keys(lists)) {
		m := lists[id]
		for _, e := range m.Installed {
			at := projectKey(e.SpaceID, e.Lock)
			proofs[at] = append(proofs[at], e)
		}
		if m.Homebrew != nil {
			brews = append(brews, *m.Homebrew)
		}
	}
	for _, same := range proofs {
		slices.SortStableFunc(same, func(a, b contract.InstalledLock) int {
			if known := a.Runtime != ""; known != (b.Runtime != "") {
				if known {
					return -1
				}
				return 1
			}
			return cmp.Compare(b.At, a.At)
		})
	}
	state, _, _ := r.d.back.now()
	listed := state == backDone
	if agent, ok := r.d.Node.Agent.(backTeller); ok && !listed {
		b := agent.Restore()
		listed = b.Listed && b.Setup.Here >= b.Setup.All
	}
	r.mu.Lock()
	r.hasApple, r.proofs, r.listed = apple, proofs, listed
	r.mu.Unlock()

	seen := []*readyProject{}
	use, late := r.inUse(ctx, now, all)
	for _, p := range use {
		if r.judge(ctx, p); ctx.Err() != nil {
			return
		}
		seen = append(seen, p)
	}
	var first []string
	if !hasGit() {
		first = append(first, "git")
	}
	if len(seen) > 0 {
		first = append(first, brewOf(seen[0].also)...)
	}
	r.lookBrew(ctx, brews, first, now)
	r.mu.Lock()
	r.seen, r.open, r.coming = seen, late, late || r.hasBrew && r.hasApple && len(r.brew.Install) > 0
	for _, p := range seen {
		// Homebrew brings what this one needs beside its packages, or a line of its own says that it is not here.
		if t := p.trouble; t != nil && t.Kind == restore.Also &&
			slices.ContainsFunc(r.brew.Install, func(i homebrew.Item) bool { return slices.Contains(brewOf(p.also), i.Name) }) {
			p.trouble, p.waits = nil, r.hasBrew && r.hasApple
		}
		r.open, r.coming = r.open || p.waits, r.coming || p.work || p.waits
	}
	r.mu.Unlock()
	r.save()
}

// sessions asks the router now and then when which project had a session last.
func (r *ready) sessions(ctx context.Context, now time.Time, all []contract.ProjectRestore) {
	if !r.asked.IsZero() && now.Sub(r.asked) < askEveryRest && !now.Before(r.asked) || !r.online() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, askEvery)
	defer cancel()
	list, err := r.d.Node.API.ListSessions(ctx)
	if err != nil {
		return
	}
	r.asked, r.newest = now, ""
	clear(r.used)
	last := int64(0)
	for _, s := range list {
		p := projectOf(all, s.SpaceID, s.Cwd)
		if p == nil {
			continue
		}
		key := projectKey(p.SpaceID, p.Path)
		r.used[key] = max(r.used[key], s.LastActivityAt)
		if !s.Archived && s.LastActivityAt > last {
			last, r.newest = s.LastActivityAt, key
		}
	}
}

func projectKey(spaceID, at string) string { return spaceID + " " + at }

// inUse are the projects to make ready whose files are here, the one used last first. late: files of others are on their way.
func (r *ready) inUse(ctx context.Context, now time.Time, all []contract.ProjectRestore) (out []*readyProject, late bool) {
	roots, seq := map[string]string{}, map[string]int64{}
	for _, s := range r.d.spaces() {
		roots[s.SpaceID], seq[s.SpaceID] = s.Path, r.d.Node.Syncer.AppliedSeq(s.SpaceID)
	}
	since := now.AddDate(0, 0, -contract.ComputerProjectDays).UnixMilli()
	for _, p := range all {
		key := projectKey(p.SpaceID, p.Path)
		space, used := roots[p.SpaceID], max(p.Used, r.used[key])
		if key == r.newest {
			used = max(used, now.UnixMilli()+1)
		}
		if space == "" || max(p.Used, r.used[key]) < since {
			continue
		}
		if p.Here < p.Files || p.Left > 0 {
			late = true
			continue
		}
		dir := folderIn(space, p.Path)
		if dir == "" {
			continue
		}
		at, ok := r.looked[dir]
		if !ok || at.files != p.Files || at.used != p.Used {
			root, err := os.OpenRoot(dir)
			if err != nil {
				continue
			}
			n, err := needs.Look(ctx, root, nil)
			root.Close()
			if err != nil {
				continue
			}
			at = lookedAt{files: p.Files, used: p.Used, units: n.Units, also: n.Also}
			for _, s := range n.Services {
				if name := s.Kind.Title(); !slices.Contains(at.also, name) {
					at.also = append(at.also, name)
				}
			}
			r.looked[dir] = at
		}
		also := slices.DeleteFunc(slices.Clone(at.also), r.has)
		if len(at.units)+len(also) > 0 {
			out = append(out, &readyProject{key: key, space: p.SpaceID, path: p.Path, dir: dir, used: used, version: seq[p.SpaceID], units: at.units, also: also})
		}
	}
	slices.SortStableFunc(out, func(a, b *readyProject) int { return cmp.Or(cmp.Compare(b.used, a.used), cmp.Compare(a.dir, b.dir)) })
	return out, late
}

// beyond is what a project can need beside its tools and packages: a program that shows that it is here, and what Homebrew calls
// it. Who has Docker starts databases as before.
var beyond = map[string]struct{ programs, brew []string }{
	"Rust":     {[]string{"cargo"}, []string{"rust", "rustup"}},
	"Ruby":     {[]string{"ruby"}, []string{"ruby"}},
	"PHP":      {[]string{"php"}, []string{"php", "composer"}},
	"Java":     {[]string{"java"}, []string{"openjdk", "maven", "gradle"}},
	"Postgres": {[]string{"docker", "postgres", "psql"}, []string{"postgresql"}},
	"Redis":    {[]string{"docker", "redis-server"}, []string{"redis"}},
}

// brewOf are Homebrew's tools for these.
func brewOf(also []string) (names []string) {
	for _, one := range also {
		names = append(names, beyond[one].brew...)
	}
	return names
}

// has reports whether one of beyond is here. Those in a Mac's /usr/bin are old, or only open a window.
func (r *ready) has(one string) bool {
	dirs := append(r.path(), filepath.Join(r.home, ".cargo", "bin"))
	if contract.HostOS() == contract.OSDarwin {
		dirs = slices.DeleteFunc(dirs, func(dir string) bool { return filepath.Clean(dir) == "/usr/bin" })
	}
	return slices.ContainsFunc(beyond[one].programs, func(name string) bool { return firstProgram(name, dirs...) != "" })
}

// path is the owner's own PATH, without the folders that sync and those that no path from the root names.
func (r *ready) path() []string { return pathOf(r.d.tools.env()) }

// pathOf is the PATH of env, with Homebrew's programs at its end: Homebrew may have come after the daemon.
func pathOf(env []string) (dirs []string) {
	for _, kv := range env {
		if list, ok := strings.CutPrefix(kv, "PATH="); ok {
			dirs = filepath.SplitList(list)
		}
	}
	if prefix, ok := homebrew.Find(); ok && !slices.Contains(dirs, filepath.Join(prefix, "bin")) {
		dirs = append(dirs, filepath.Join(prefix, "bin"))
	}
	return dirs
}

// his is the owner's own program for a language, and when it changed: with another one, the project's version is asked again.
func (r *ready) his(l needs.Language) string {
	at := firstProgram(map[needs.Language]string{needs.Node: "node", needs.Python: "python3", needs.Go: "go"}[l], r.path()...)
	if at == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(at); err == nil {
		if st, err := os.Stat(real); err == nil {
			return fmt.Sprint(real, " ", st.ModTime().UnixNano())
		}
	}
	return ""
}

// lookBrew finds out what is missing of the Homebrew tools of the owner's other computers.
func (r *ready) lookBrew(ctx context.Context, others []contract.HomebrewList, first []string, now time.Time) {
	if len(homebrew.Places) == 0 {
		return
	}
	prefix, has := homebrew.Find()
	if at := homebrew.Changed(prefix, r.home); !has {
		r.brewAt, r.mine = "", nil
	} else if at != r.brewAt {
		if r.mine = homebrew.Read(ctx, prefix, false); r.mine == nil {
			return // the end of ctx
		}
		r.brewAt = at
	}
	todo := homebrew.Plan(others, r.mine, first)
	todo.Install = slices.DeleteFunc(todo.Install, func(i homebrew.Item) bool {
		his := !i.Cask && r.elsewhere(i.Name)
		if his {
			todo.Here++
		}
		return his
	})
	m := r.machine(true)
	free, total, err := m.Free(cmp.Or(prefix, r.data))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.full, r.short = nil, 0
	if has {
		r.mem.Homebrew.See(r.mine)
		r.mem.Homebrew.Apply(&todo, now)
		todo.Install = slices.DeleteFunc(todo.Install, func(i homebrew.Item) bool {
			lack := i.Room() + contract.DiskReserve(total) - free
			if err == nil && lack > 0 {
				r.full, r.short = append(r.full, i), max(r.short, lack)
			}
			return err == nil && lack > 0
		})
	}
	r.brew, r.hasBrew = todo, has
}

var systemRe = regexp.MustCompile(`^/(?:usr/)?s?bin/|^/System/|^/Library/Apple/`)

// elsewhere reports whether the owner has the program of a formula, and neither from Homebrew nor from the system: in his
// terminal Homebrew's could come before it.
func (r *ready) elsewhere(formula string) bool {
	at := firstProgram(strings.Replace(formula, "@", "", 1), r.path()...) // python@3.13 is python3.13
	real, err := filepath.EvalSymlinks(at)
	return at != "" && err == nil && !systemRe.MatchString(real) && !strings.Contains(real, "/Cellar/")
}

// install brings one tool of Homebrew.
func (r *ready) install(ctx context.Context, i homebrew.Item) {
	r.doing("tools", "Homebrew installs "+i.Name)
	err := homebrew.Install(ctx, r.machine(true), i.Name, i.Cask)
	r.doing("tools", "")
	if ctx.Err() != nil || err != nil && !r.online() {
		return // the next start, or the network, goes on
	}
	now := r.clock.Now()
	var full *machine.NoRoom
	r.mu.Lock()
	switch said := machine.Why(cmp.Or(err, errNone)); {
	case errors.Is(err, homebrew.ErrBusy), errors.As(err, &full):
		r.rests["homebrew"] = now.Add(contract.ComputerInstallQuietMs * time.Millisecond)
	case !errors.Is(err, homebrew.ErrFailed):
		r.brewSaid = ""
	case said == r.brewSaid: // the others would fail for the same reason
		r.rests["homebrew"], r.brewSaid = now.Add(time.Duration(contract.NpmRetryHours[0])*time.Hour), ""
	default:
		r.brewSaid = said
	}
	r.mem.Homebrew.Note(i, err, now)
	r.mu.Unlock()
	r.save()
	r.d.log.Info("a tool of Homebrew", "installed", err == nil)
}

var errNone = errors.New("")

// unit is what is remembered of a unit.
func (r *ready) unit(p *readyProject, u needs.Unit) unitDone {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mem.Projects[p.key].Units[unitKey(u)]
}

// made reports whether the packages of a unit are as Lunafold's own install left them. seq is the commit whose files that was
// made of, nil without the project's own part.
func (r *ready) made(project string, root *os.Root, u needs.Unit) (seq *int64, yes bool) {
	r.mu.Lock()
	d := r.mem.Projects[project].Units[unitKey(u)]
	r.mu.Unlock()
	return d.Seq, d.Ended != 0 && d.Ended == installed.Ended(root, u)
}

func unitKey(u needs.Unit) string { return u.Folder + " " + string(u.Manager) }

// note changes what is remembered of a unit.
func (r *ready) note(p *readyProject, u needs.Unit, change func(*unitDone)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	mem := r.mem.Projects[p.key]
	if mem.Units == nil {
		mem.Units = map[string]unitDone{}
	}
	one := mem.Units[unitKey(u)]
	change(&one)
	mem.Units[unitKey(u)] = one
	r.mem.Projects[p.key] = mem
}

func (r *ready) save() (changed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, err := json.Marshal(r.mem)
	if err == nil && string(data) == r.saved {
		return false
	}
	if err == nil {
		err = config.WriteFileAtomic(r.file, data, 0o600)
	}
	if err != nil {
		r.d.log.Warn("how far the projects are was not saved", "error", err.Error())
		return true
	}
	r.saved = string(data)
	return true
}

// make makes a project ready, as far as it may now.
func (r *ready) make(ctx context.Context, p *readyProject, gently bool) {
	root, err := os.OpenRoot(p.dir)
	if err != nil {
		return
	}
	defer root.Close()
	m := r.machine(gently)
	n := projectenv.Needs{Root: p.dir, Units: slices.Clone(p.units)}
	for i, u := range p.units {
		if all := r.entries(p, root, u); u.Asked == "" && len(all) > 0 {
			n.Units[i].Asked = release(u.Language, all[0].Runtime)
		}
	}
	tries := map[string]*attempt{}
	m.Computer.Packages = func(ctx context.Context, folder, manager string) (machine.Allowed, error) {
		i := slices.IndexFunc(p.units, func(u needs.Unit) bool { return u.Folder == folder && string(u.Manager) == manager })
		if i < 0 {
			return machine.Allowed{}, nil
		}
		t, may, err := r.prepare(ctx, m, p, root, p.units[i])
		tries[unitKey(p.units[i])] = t
		return may, err
	}
	name := filepath.Base(p.dir)
	res, err := projectenv.Make(ctx, m, n, func(s projectenv.Step) {
		what := s.What + " comes for " + name
		if manager, ok := strings.CutPrefix(s.What, "Packages ("); ok {
			manager, _, _ = strings.Cut(strings.TrimSuffix(manager, ")"), ",")
			what = manager + " installs " + name
		}
		if s.State != machine.Running {
			what = ""
		}
		r.doing("projects", what)
	})
	r.doing("projects", "")
	if err != nil && ctx.Err() == nil {
		r.d.log.Warn("a project was not made ready", "error", err.Error())
	}
	if ctx.Err() == nil {
		if err := projectenv.Link(r.links, n, res); err != nil {
			r.d.log.Warn("the tools of a project were not linked", "error", err.Error())
		}
	}
	for _, step := range res.Steps {
		if i, packages := unitOf(p.units, step); i >= 0 && (step.State != machine.Failed || ctx.Err() == nil && r.online()) {
			r.record(p, root, p.units[i], step, tries[unitKey(p.units[i])], packages) // else it goes on with the next start, or the network
		}
	}
	if !r.save() && ctx.Err() == nil { // nothing changed: it would begin again at once
		r.mu.Lock()
		r.rests[p.key] = r.clock.Now().Add(contract.DeviceStatusIdleIntervalMs * time.Millisecond)
		r.mu.Unlock()
	}
	for _, t := range tries {
		if t != nil && t.box != "" && ctx.Err() == nil { // a stop waits for no clean-up: the next start does it
			_ = os.RemoveAll(t.box)
		}
	}
	r.d.list.wake()
	r.d.log.Info("a project was made ready", "steps", len(res.Steps), "stopped", ctx.Err() != nil)
}

// unitOf is the unit that a step of Make was for, -1 for none, and whether it was for its packages.
func unitOf(units []needs.Unit, s projectenv.Step) (i int, packages bool) {
	manager, packages := strings.CutPrefix(s.What, "Packages (")
	manager, _, _ = strings.Cut(strings.TrimSuffix(manager, ")"), ",")
	return slices.IndexFunc(units, func(u needs.Unit) bool {
		return u.Folder == s.Folder && (packages && string(u.Manager) == manager || !packages && strings.HasPrefix(strings.ToLower(s.What), string(u.Language)))
	}), packages
}

// record remembers how a step ended.
func (r *ready) record(p *readyProject, root *os.Root, u needs.Unit, step projectenv.Step, t *attempt, packages bool) {
	switch {
	case step.State == machine.Failed:
		r.fail(p, root, u, step, t, packages)
	case !packages:
		r.note(p, u, func(d *unitDone) {
			d.Tool, d.ToolOf, d.ToolAt = step.What, toolDigest(u), r.his(u.Language)
			if d.Failed != nil && d.Failed.Kind == restore.NoTool {
				d.Failed = nil
			}
		})
	case step.State == machine.Made && t != nil:
		r.mu.Lock()
		delete(r.cameWith, p.key+" "+folderOf(u))
		r.mu.Unlock()
		r.note(p, u, func(d *unitDone) {
			d.Was, d.Ended, d.Alone, d.Seq, d.Failed = true, installed.Ended(root, u), !t.whole && !t.quiet, nil, nil
			if t.whole {
				d.Seq, d.Broke = &t.seq, nil
			}
		})
	}
}

// fail remembers a step that failed, and when it is tried again.
func (r *ready) fail(p *readyProject, root *os.Root, u needs.Unit, step projectenv.Step, t *attempt, packages bool) {
	now := r.clock.Now()
	r.mu.Lock()
	apple := r.hasApple
	if packages && errors.Is(step.Err, machine.ErrIdle) { // the next project of this manager would wait for the same server
		r.rests[string(u.Manager)] = now.Add(time.Duration(contract.NpmRetryHours[0]) * time.Hour)
	}
	r.mu.Unlock()
	f := failed(step, u, packages, apple, needs.PinsOf(u, readSome(root, u.Lock)).Hosts)
	if t != nil && t.whole && t.own && f.Kind == restore.NotInstalled {
		// It can be the project's own part that failed. The packages come without it now, and stay as they are when they are here.
		r.note(p, u, func(d *unitDone) { d.Broke = &broke{f.Said, t.of} })
		return
	}
	f.Files, _ = digest(root, u)
	r.note(p, u, func(d *unitDone) {
		if d.Failed != nil {
			f.Times = d.Failed.Times
		}
		if packages {
			d.Broke = nil // it was not the project's own part
		}
		wait := contract.NpmRetryHours
		f.Next = now.Add(time.Duration(wait[min(f.Times, len(wait)-1)]) * time.Hour)
		f.Times++
		if f.Kind == restore.NoRoom && f.Need == 0 { // the room ended in the middle: something else took it
			f.Need = contract.ProjectPackagesRoomBytes
			if d.Failed != nil && d.Failed.Need > 0 { // or it needs more than was thought
				f.Need = 2 * d.Failed.Need
			}
		}
		d.Failed = &f
	})
}

// fill puts what this computer gets ready into the counts of comeback.
func (r *ready) fill(f *restore.Facts) {
	if !r.on() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		f.Coming = true
		return
	}
	f.Coming = r.coming || f.Tools.Here < f.Tools.All
	var troubles []restore.Trouble
	for _, p := range r.seen {
		if p.not {
			continue
		}
		f.Ready.All++
		if p.here {
			f.Ready.Here++
		}
		if p.trouble != nil {
			troubles = append(troubles, *p.trouble)
		}
	}
	b := restore.Homebrew{Said: r.brew.Said, RoomNeed: r.short}
	for _, i := range r.brew.Failed {
		b.Failed = append(b.Failed, i.Name)
	}
	for _, i := range r.full {
		b.Room = append(b.Room, i.Name)
	}
	for _, i := range r.brew.Left {
		to := map[string]*[]string{homebrew.Password: &b.Password, homebrew.Unbuilt: &b.Unbuilt, homebrew.Foreign: &b.Foreign}[i.Is]
		*to = append(*to, i.ID())
	}
	switch {
	case !r.hasBrew:
		b.Missing = len(r.brew.Install) // its installer brings Apple's tools too
	case !r.hasApple:
		b.NoApple = len(r.brew.Install)
	default:
		f.Tools.Here += r.brew.Here
		f.Tools.All += r.brew.Here + len(r.brew.Install)
	}
	f.Notes = restore.Notes(troubles, b)
	if len(r.seen) > 0 {
		f.Terminal = r.seen[0].terminal
	}
}

// terminals are the lines for the owner's own terminal, one for each project that has tools of Lunafold's.
func (r *ready) terminals() (all []restore.Terminal) {
	if !r.on() {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.seen {
		if p.terminal != nil {
			all = append(all, *p.terminal)
		}
	}
	return all
}

// spawn puts the tools of a project that was made ready here on the PATH of an agent, and Homebrew's (§11.4). The agent's own
// program starts by its absolute path.
func (r *ready) spawn(o contract.SpawnOptions) (contract.SpawnOptions, error) {
	if o.Untrusted || !r.on() {
		return o, nil
	}
	var dirs []string
	for dir := filepath.Clean(o.Cwd); len(dirs) == 0; dir = filepath.Dir(dir) {
		if dirs, _ = projectenv.Linked(r.links, dir); len(dirs) > 0 {
			if venv := r.venv(dir); venv != "" {
				dirs = append([]string{venv}, dirs...)
			}
		} else if dir == filepath.Dir(dir) {
			break
		}
	}
	path := "PATH=" + strings.Join(append(dirs, pathOf(r.d.env())...), string(filepath.ListSeparator))
	if path != "PATH=" && !slices.Contains(r.d.env(), path) {
		o.ExtraEnv = append(slices.Clone(o.ExtraEnv), path)
	}
	return o, nil
}

// venv is the folder with the programs of the project's own .venv, "" when it has none that was made on this computer: no part
// of its path below the space is a link, and nothing of it came with the files.
func (r *ready) venv(dir string) string {
	for _, s := range r.d.spaces() {
		below, err := filepath.Rel(s.Path, dir)
		if err != nil || !filepath.IsLocal(below) {
			continue
		}
		at := path.Join(filepath.ToSlash(below), ".venv")
		bin, err := machine.Folder(s.Path, at+"/bin")
		teller, ok := r.d.Node.Syncer.(contract.ProjectFilesTeller)
		if err != nil || !ok || strings.Contains(bin, string(filepath.ListSeparator)) {
			return ""
		}
		if came, known := teller.ProjectFiles(context.Background(), s.SpaceID, at, 0); known && len(came) == 0 {
			return bin
		}
	}
	return ""
}
