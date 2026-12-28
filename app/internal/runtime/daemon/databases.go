package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// The first half is the computer where a database ran: it makes its notes (environment.md §11.1). The second is the one that
// joined, where the database starts once (§11.7).

// docker is this computer's Docker now.
func (r *ready) docker(ctx context.Context, m projectenv.Machine) databases.Docker {
	if contract.HostOS() == contract.OSWindows {
		return databases.Docker{}
	}
	return databases.Find(ctx, m, r.path(), r.home)
}

// ran are the containers that Docker has here, none when it does not run or does not answer in time.
func (r *ready) ran(ctx context.Context) []databases.Container {
	if len(databases.Places) == 0 {
		return nil
	}
	m := r.machine(true)
	d := r.docker(ctx, m)
	if d.State != databases.Runs && d.State != databases.NoCompose {
		return nil
	}
	all, err := d.Containers(ctx, m)
	if err != nil {
		return nil
	}
	return all
}

// startedWith are the Compose files of a container that Lunafold started, whose labels do not name them.
func (r *ready) startedWith(dir, service string) []string {
	spaces := r.d.spaces()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, key := range slices.Sorted(maps.Keys(r.mem.Databases)) {
		w := r.mem.Databases[key]
		for _, s := range spaces {
			if files := filesOf(s.Path, w.ListedDatabase); s.SpaceID == w.SpaceID && w.Service == service && filepath.Dir(files[0]) == dir {
				return files
			}
		}
	}
	return nil
}

// filesOf are the files of a note on this disk, below the folder of its space.
func filesOf(root string, n contract.ListedDatabase) (files []string) {
	for _, f := range n.Files {
		files = append(files, filepath.Join(root, filepath.FromSlash(f)))
	}
	return files
}

// databases notes what of ran belongs to a project.
func (l *computerList) databases(p listed, all []contract.ProjectRestore, ran []databases.Container) {
	for _, c := range ran {
		files := c.Files
		if files == nil && c.Dir != "" {
			files = l.d.ready.startedWith(c.Dir, c.Service)
		}
		if len(files) == 0 {
			continue
		}
		n, ok := databases.Note(c, files)
		if n.Files = inProject(p, all, files); !ok || n.Files == nil {
			continue
		}
		n.SpaceID = p.SpaceID
		key := wishKey(p.SpaceID, n)
		if old, known := l.mem.Databases[key]; n.Valid() && (!known || n.At > old.At) {
			if l.mem.Databases == nil {
				l.mem.Databases = map[string]contract.ListedDatabase{}
			}
			l.mem.Databases[key] = n
		}
	}
}

// inProject are files by their paths in the space, nil when one of them is not in the project itself or lies behind a link.
func inProject(p listed, all []contract.ProjectRestore, files []string) (names []string) {
	if folderIn(p.space, p.Path) == "" {
		return nil
	}
	real, _ := filepath.EvalSymlinks(p.space)
	for _, f := range files {
		name, err := filepath.Rel(p.space, f)
		if err != nil || !filepath.IsLocal(name) {
			if name, err = filepath.Rel(real, f); err != nil || !filepath.IsLocal(name) {
				return nil
			}
		}
		name = norm.NFC.String(filepath.ToSlash(name))
		folder := strings.TrimPrefix(path.Dir("/"+name), "/")
		if in := projectOf(all, p.SpaceID, folder); in == nil || in.Path != p.Path {
			return nil
		}
		if _, err := machine.Folder(p.space, folder); err != nil {
			return nil
		}
		names = append(names, name)
	}
	return names
}

// staysHere reports whether a database is of a project that is kept on one computer: no other machine hears of it.
func (l *computerList) staysHere(n contract.ListedDatabase) bool {
	return slices.ContainsFunc(n.Files, func(f string) bool { return l.d.outside(n.SpaceID, f) })
}

// forget takes away the notes that are too old, those whose file is gone, and those of a project that is kept on one computer.
func (l *computerList) forget(roots map[string]string) {
	since := l.clock.Now().AddDate(0, 0, -contract.ComputerProjectDays).UnixMilli()
	for key, n := range l.mem.Databases {
		root, here := roots[n.SpaceID]
		_, err := os.Stat(root)
		gone := !here || err == nil && slices.ContainsFunc(n.Files, func(f string) bool { return !isFile(filepath.Join(root, filepath.FromSlash(f))) })
		if n.At < since || gone || l.staysHere(n) {
			delete(l.mem.Databases, key)
		}
	}
}

func isFile(name string) bool {
	st, err := os.Lstat(name)
	return err == nil && !st.IsDir()
}

// started asks at each pass which formulae Homebrew starts as services: homebrew.Changed does not see that.
func (l *computerList) started() {
	if l.mem.Homebrew == nil {
		return
	}
	list := *l.mem.Homebrew // the adapter has the last one
	list.Formulae = slices.Clone(list.Formulae)
	for i, f := range list.Formulae {
		list.Formulae[i].Started = f.Tap == "" && homebrew.Database(f.Name) != "" && homebrew.Started(l.home, f.Name)
	}
	l.mem.Homebrew = &list
}

// had are the kinds of database that were here before Lunafold installed anything, also those of a Homebrew that was taken away.
func (r *ready) had() []contract.DatabaseKind { return databases.Had(r.home, homebrew.Places...) }

// owned are the kinds of database that are the owner's own now: those of before, those that another installer brought since, and
// those that Homebrew runs as a service without Lunafold. Homebrew's folders say nothing any more: Lunafold's installs make them.
func (r *ready) owned() []contract.DatabaseKind {
	since := databases.Had(r.home)
	r.mu.Lock()
	defer r.mu.Unlock()
	all := slices.Concat(r.mem.Own, since)
	if r.mine != nil {
		for _, f := range r.mine.Formulae {
			if is := r.mem.Formulae[f.Name].State; is != isUp && is != isBegun && homebrew.Started(r.home, f.Name) {
				all = append(all, homebrew.Database(f.Name))
			}
		}
	}
	return all
}

// fresh reports whether this computer joined at most computerProjectDays ago. The caller has r.mu.
func (r *ready) fresh(now time.Time) bool {
	return now.Before(r.mem.Began.AddDate(0, 0, contract.ComputerProjectDays))
}

// door reports whether a noted database still becomes a wish: while this computer comes back, until one look had everything. A
// session that never comes, or a setup that never gets whole, keeps it open for no longer than computerProjectDays.
func (r *ready) door(coming bool, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return coming && !r.mem.Whole && r.fresh(now)
}

// lookWithValues reads a project with the values that its environment files have on this disk.
func lookWithValues(ctx context.Context, root *os.Root) (at lookedAt, err error) {
	files := map[string]envfile.File{}
	at.values = map[string]string{}
	n, err := needs.Look(ctx, root, func(file, name string) (string, bool) {
		f, ok := files[file]
		if !ok {
			at.values[file] = stampOf(filepath.Join(root.Name(), filepath.FromSlash(file)))
			text, _ := needs.ReadFile(root, file) // one that cannot be read gives nothing
			f = envfile.Parse(text)
			files[file] = f
		}
		return f.Get(name)
	})
	if err != nil {
		return at, err
	}
	at.units, at.also = n.Units, n.Also
	at.services = slices.DeleteFunc(n.Services, func(s needs.Service) bool { return s.Guessed })
	if len(at.services) > 0 { // without the values its Compose file is what names them
		if n, err = needs.Look(ctx, root, nil); err != nil {
			return at, err
		}
		at.composed = slices.DeleteFunc(n.Services, func(s needs.Service) bool { return s.Guessed || !composeRe.MatchString(s.From) })
	}
	return at, nil
}

// composeRe is needs.Service.From of a service of a Compose file: "db in compose.yaml".
var composeRe = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]{0,62}) in ((?:[^ ]*/)?(?:docker-)?compose\.ya?ml)$`)

// valuesChanged reports whether an environment file came, went or changed since: none is in the index.
func (at lookedAt) valuesChanged(dir string) bool {
	for file, was := range at.values {
		if stampOf(filepath.Join(dir, filepath.FromSlash(file))) != was {
			return true
		}
	}
	return false
}

// stampOf is another text when a file changed, "" for none.
func stampOf(name string) string {
	st, err := os.Lstat(name)
	if err != nil {
		return ""
	}
	return fmt.Sprint(st.Size(), " ", st.ModTime().UnixNano())
}

// wishes gives each project in use the notes that the other computers have of it, and while the door is open, writes down a
// wish for each. A project that comes later has none. inDocker are the kinds that a note has for a project of the last
// computerProjectDays, whether its files are here or not.
func (r *ready) wishes(now time.Time, use []*readyProject, all []contract.ProjectRestore, lists map[string]contract.ToolingManifest, door bool) (inDocker map[contract.DatabaseKind]bool) {
	since := now.AddDate(0, 0, -contract.ComputerProjectDays).UnixMilli()
	noted := map[string]map[string]contract.ListedDatabase{} // by the project
	inDocker = map[contract.DatabaseKind]bool{}
	for _, m := range lists {
		for _, n := range m.Databases {
			key, used := "", int64(0)
			for i, f := range n.Files {
				in := projectOf(all, n.SpaceID, path.Dir(f))
				if in == nil || i > 0 && projectKey(in.SpaceID, in.Path) != key {
					key = ""
					break
				}
				key = projectKey(in.SpaceID, in.Path)
				used = max(in.Used, r.used[key])
			}
			if key == "" || n.At < since {
				continue
			}
			inDocker[n.Kind] = inDocker[n.Kind] || used >= since
			if noted[key] == nil {
				noted[key] = map[string]contract.ListedDatabase{}
			}
			if old, ok := noted[key][wishKey(key, n)]; !ok || n.At > old.At {
				noted[key][wishKey(key, n)] = n
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range use {
		mine := noted[p.key]
		for _, key := range slices.Sorted(maps.Keys(mine)) {
			n := mine[key]
			p.noted = append(p.noted, n)
			old, known := r.mem.Databases[key]
			_, busy := r.starting[key]
			switch {
			case !door || r.mem.Projects[p.key].NoDatabases || busy || slices.ContainsFunc(filesOf(p.root, n), func(f string) bool { return !isFile(f) }):
			case !known:
				if r.mem.Databases == nil {
					r.mem.Databases = map[string]wish{}
				}
				r.mem.Databases[key] = wish{ListedDatabase: n, Project: p.key, start: start{State: isWaiting}}
			case old.State == isWaiting && n.At > old.At:
				old.ListedDatabase = n
				r.mem.Databases[key] = old
			}
		}
		for key, w := range r.mem.Databases {
			if w.Project == p.key {
				p.wishes = append(p.wishes, key)
			}
		}
		slices.SortFunc(p.wishes, func(a, b string) int {
			return cmp.Or(cmp.Compare(r.mem.Databases[a].Kind, r.mem.Databases[b].Kind), cmp.Compare(a, b))
		})
		if r.mem.Projects[p.key].NoDatabases {
			p.services = nil
		}
	}
	return inDocker
}

// endWishes is the owner's no to the databases of a project, for good. The caller has r.mu.
func (r *ready) endWishes(project string) {
	for key, w := range r.mem.Databases {
		if w.Project == project && w.State != isUp {
			w.start = start{State: isOver}
			r.mem.Databases[key] = w
		}
	}
}

// databaseLook is what one look, or one start, learns of this computer. Each thing is asked once, and only when a step wants it.
type databaseLook struct {
	r   *ready
	ctx context.Context
	now time.Time
	use []*readyProject
	own []contract.DatabaseKind
	m   projectenv.Machine

	docker     func() databases.Docker
	containers func() ([]databases.Container, error)
	values     func() (contract.ValuesView, error)
	indexes    map[string]index               // of the projects that were asked for
	noCompose  bool                           // the look before found none too
	next       map[int]bool                   // the ports of those that start before this one
	starts     map[contract.DatabaseKind]bool // the kinds that Homebrew starts now
	inDocker   map[contract.DatabaseKind]bool // see wishes
}

func (r *ready) newDatabaseLook(ctx context.Context, use []*readyProject) *databaseLook {
	// Not gently: its questions are short, and one that waits behind the installs would run out of databaseReadMs.
	l := &databaseLook{r: r, ctx: ctx, now: r.clock.Now(), use: use, own: r.owned(), m: r.machine(false), indexes: map[string]index{}, next: map[int]bool{}, starts: map[contract.DatabaseKind]bool{}}
	l.docker = sync.OnceValue(func() databases.Docker { return r.docker(ctx, l.m) })
	l.containers = sync.OnceValues(func() ([]databases.Container, error) { return l.docker().Containers(ctx, l.m) })
	l.values = sync.OnceValues(func() (contract.ValuesView, error) {
		if !r.online() {
			return contract.ValuesView{}, errNone
		}
		ctx, cancel := context.WithTimeout(ctx, askWait)
		defer cancel()
		return r.d.Node.API.Values(ctx)
	})
	return l
}

// databaseStart is something that can start now.
type databaseStart struct {
	first bool   // of the project used last
	key   string // of its wish, or its formula
	port  int
	run   func(context.Context)
}

// lookDatabases finds out how the databases of the projects stand (§11.7), and what can start. more: one of Homebrew's still
// comes. Only the loop's look calls it.
func (r *ready) lookDatabases(ctx context.Context, seen []*readyProject, brews []contract.HomebrewList, door bool, inDocker map[contract.DatabaseKind]bool) (jobs []databaseStart, more bool) {
	r.mu.Lock()
	asked := r.mem.Own != nil
	r.mu.Unlock()
	if !asked { // ready.json does not have it
		own := r.had()
		r.mu.Lock()
		r.mem.Own = own
		r.mu.Unlock()
	}
	l := r.newDatabaseLook(ctx, seen)
	l.inDocker = inDocker
	for _, p := range seen {
		for file := range r.looked[p.dir].values {
			p.watch = append(p.watch, filepath.Join(p.dir, filepath.FromSlash(file)))
		}
		slices.Sort(p.watch)
	}
	l.noCompose, r.noCompose = r.noCompose, false
	ofHomebrew, more := l.formulae(door)
	for i, p := range seen {
		var lines databaseLines
		for _, key := range p.wishes {
			w, busy := r.wishOf(key)
			if w.State == isUp || w.State == isOver {
				continue
			}
			p.watch = append(p.watch, filepath.Join(filepath.Dir(filesOf(p.root, w.ListedDatabase)[0]), ".env"))
			if busy {
				l.next[w.Port], p.here, p.waits = true, false, true
				continue
			}
			s := l.step(p, w)
			if ctx.Err() != nil {
				return nil, false
			}
			p.watch = append(p.watch, s.envs...)
			if !r.settle(key, w, s) { // a job or the owner was faster: the next look is soon
				p.here, p.waits = false, true
				continue
			}
			if s.gone || s.State == isUp || s.State == isOver {
				continue
			}
			p.here = false
			switch {
			case s.can:
				l.next[s.x.Port], p.waits = true, true
				jobs = append(jobs, databaseStart{i == 0, key, s.x.Port, func(ctx context.Context) { r.startDatabase(ctx, key, p, s, i > 0) }})
			case s.trouble != nil:
				lines.add(p, l.line(p, w, *s.trouble, brews), w.Kind)
			default:
				p.waits = true
			}
		}
		l.unnoted(p, &lines)
		p.lines = lines.troubles()
	}
	return append(jobs, ofHomebrew...), more
}

// wishOf is a wish as it stands. busy: a job works on it, and its port is known.
func (r *ready) wishOf(key string) (w wish, busy bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w = r.mem.Databases[key]
	if port, ok := r.starting[key]; ok {
		w.Port, busy = port, true
	}
	return w, busy
}

// settle remembers what a step found of w, unless something else changed the wish meanwhile.
func (r *ready) settle(key string, w wish, s step) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now, ok := r.mem.Databases[key]
	if _, busy := r.starting[key]; !ok || busy || now.start != w.start {
		return false
	}
	if now.start = s.start; s.gone {
		delete(r.mem.Databases, key)
	} else {
		r.mem.Databases[key] = now
	}
	return true
}

// step is what one look found of a wish: how it stands from now on, and why it does not go on by itself. With neither can nor
// trouble it is over, or the next look goes on.
type step struct {
	start
	trouble *restore.Trouble
	gone    bool // the project does not have this database any more
	can     bool // x can be fetched and started
	x       databases.Description
	envs    []string // the environment files that its Compose files name
	stamp   string   // of them all, when x was made
}

// usualPort is where the owner's own database of a kind answers.
var usualPort = map[contract.DatabaseKind]int{contract.DatabasePostgres: 5432, contract.DatabaseRedis: 6379}

// step goes the way of §11.7 for one wish, as far as it may without making anything.
func (l *databaseLook) step(p *readyProject, w wish) (s step) {
	s.start = w.start
	starts, files := databases.Starts(w.Kind), filesOf(p.root, w.ListedDatabase)
	say := func(t restore.Trouble) step { s.trouble = &t; return s }
	// checked is say for a line whose command starts something from the project's files: when a server wrote one, that is the line.
	checked := func(t restore.Trouble) step {
		switch stamp, strange, known := l.stampFiles(p, files, nil); {
		case !known:
			return s // no line while nobody can say it
		case strange != nil:
			return say(*strange)
		case stamp == "" && w.State == isWaiting:
			s.gone = true
			return s
		case stamp == "": // it began here once
			s.start = start{State: isOver, Since: l.now}
			return s
		}
		return say(t)
	}
	again := func() step {
		if t := (restore.Trouble{Kind: w.Failed, Said: w.Said}); t.Kind == restore.NoAnswer {
			return say(t) // it runs, and the command shows its log
		} else {
			return checked(t)
		}
	}

	unsure := false
	if starts && w.State == isWaiting { // 1
		env, here := path.Join(path.Dir(w.Files[0]), ".env"), isFile(filepath.Join(filepath.Dir(files[0]), ".env"))
		view, err := l.values()
		if err != nil && !here {
			return s
		}
		unsure = err != nil // it can be half of what the other computers have
		if slices.ContainsFunc(view.Files, func(f contract.ValuesFile) bool {
			return f.SpaceID == w.SpaceID && path.Join(f.Root, f.Name) == env && (!here && f.By != l.r.d.Node.DeviceID() || here && l.half(p, f, files))
		}) {
			return say(restore.Trouble{Kind: restore.EnvWaits})
		}
	}

	d := l.docker() // 2
	runs := d.State == databases.Runs || d.State == databases.NoCompose
	switch {
	case runs && (d.State == databases.Runs || !starts || w.State != isWaiting):
	case w.State == isFailed:
		return again()
	case !starts:
		return checked(restore.Trouble{Kind: restore.Yours, Closed: true})
	case d.State == databases.NoRight:
		return say(restore.Trouble{Kind: restore.DockerRight})
	case !runs:
		return say(restore.Trouble{Kind: restore.DockerWaits})
	case !l.noCompose: // Docker's first start may still bring it
		l.r.noCompose = true
		return s
	default:
		l.r.noCompose = true
		return say(restore.Trouble{Kind: restore.ComposeWaits})
	}

	all, err := l.containers() // 3
	if err != nil {
		return s
	}
	dir := filepath.Dir(files[0])
	if w.Kind == contract.DatabaseSupabase {
		dir = filepath.Dir(dir)
	}
	c, here := databases.Own(all, dir, w.Service)
	up := func() step {
		s.start = start{State: isUp, Since: l.now, Port: c.Port, Empty: w.State != isWaiting}
		return s
	}
	switch {
	case !starts && here && c.Running:
		return up()
	case !starts:
		return checked(restore.Trouble{Kind: restore.Yours})
	case here && c.Running && (c.Port == 0 || databases.Ask(l.ctx, w.Kind, c.Port) == databases.Answers):
		return up()
	case w.State == isFailed:
		return again()
	case here && c.Running && l.now.Sub(c.Started) < contract.ProjectServiceStartMs*time.Millisecond:
		return s // it starts
	case here && c.Running && w.State == isBegun:
		s.State, s.Failed = isFailed, restore.NoAnswer
		return say(restore.Trouble{Kind: restore.NoAnswer})
	case here && c.Running:
		return say(restore.Trouble{Kind: restore.NoAnswer})
	case here && w.State == isBegun: // Docker, or this daemon, ended in the start: its log says nothing
		s.State, s.Failed = isFailed, restore.StartRefused
		return checked(restore.Trouble{Kind: restore.StartRefused})
	case here:
		return checked(restore.Trouble{Kind: restore.IsHere})
	case w.State == isBegun: // the last stop came before anything was made
		s.start = start{State: isWaiting}
		return s
	}

	stamp, trouble, known := l.stampFiles(p, files, nil) // 4
	switch {
	case !known:
		return s
	case trouble != nil:
		return say(*trouble)
	case stamp == "":
		s.gone = true
		return s
	}
	if w.Of != stamp {
		s.Slow, s.Of = 0, ""
	}
	name := filepath.Base(files[0])
	if s.Slow >= contract.DatabaseReadTries {
		return say(restore.Trouble{Kind: restore.NotRead, File: name})
	}
	var refused *databases.Error
	conf, err := d.Read(l.ctx, l.m, files)
	s.stamp = stamp
	if err == nil {
		if s.envs = conf.EnvFiles(w.Service); len(s.envs) > 0 {
			if s.stamp, trouble, known = l.stampFiles(p, files, s.envs); !known || s.stamp == "" && trouble == nil {
				return s
			} else if trouble != nil {
				return say(*trouble)
			}
			conf, err = d.ReadEnv(l.ctx, l.m, files, conf)
		}
	}
	if errors.Is(err, databases.ErrSlow) && l.ctx.Err() == nil {
		if s.Slow, s.Of = s.Slow+1, stamp; s.Slow >= contract.DatabaseReadTries {
			return say(restore.Trouble{Kind: restore.NotRead, File: name})
		}
		return s
	}
	if err == nil {
		s.x, err = conf.Take(w.Service) // 5
	}
	if errors.Is(err, databases.ErrNone) {
		s.gone = true
		return s
	} else if errors.As(err, &refused) {
		return say(restore.Trouble{Kind: refused.Kind, What: refused.What, File: refused.File})
	} else if err != nil {
		return s
	}
	if l.next[s.x.Port] {
		return s // the one before it has not begun: when it cannot, this one is next
	}
	switch t, over, known := l.place(p, s.x, all); { // 6 and 7
	case over != nil:
		s.start = start{State: isOver, Since: l.now, Port: s.x.Port, Taken: over}
		return s
	case t != nil:
		return say(*t)
	case !known:
		return s
	}
	switch { // 8
	case w.Failed == restore.NotFetched && l.now.Before(w.Next):
		return say(restore.Trouble{Kind: restore.NotFetched, Said: w.Said, Again: w.Times < 2})
	case w.Failed == restore.NoRoom && l.m.Room(contract.DatabaseRoomBytes, l.m.Data) != nil:
		return say(restore.Trouble{Kind: restore.NoRoom, Said: w.Said})
	}
	s.can = !unsure
	return s
}

// half reports whether the .env on this disk still lacks a name that the other computers have in f and that the database wants:
// one that its files have, or one of the image of Postgres. What this computer told the router goes before the names of f.
func (l *databaseLook) half(p *readyProject, f contract.ValuesFile, files []string) bool {
	me, names := l.r.d.Node.DeviceID(), f.Names
	if i := slices.IndexFunc(f.On, func(on contract.ValuesOn) bool { return on.DeviceID == me }); i >= 0 {
		names = f.On[i].Lacks
	} else if f.By == me {
		names = nil
	}
	if len(names) == 0 {
		return false
	}
	root, err := os.OpenRoot(p.dir)
	if err != nil {
		return false
	}
	defer root.Close()
	read := func(file string) []byte {
		name, err := filepath.Rel(p.dir, file)
		if err != nil {
			return nil
		}
		text, _ := needs.ReadFile(root, filepath.ToSlash(name)) // one that cannot be read gives nothing: a later step says it
		return text
	}
	here, all := envfile.Parse(read(filepath.Join(filepath.Dir(files[0]), ".env"))), ""
	for _, file := range files {
		all += string(read(file)) + "\n"
	}
	return slices.ContainsFunc(names, func(name string) bool {
		_, has := here.Get(name)
		return !has && (strings.HasPrefix(name, "POSTGRES_") || regexp.MustCompile(`\b`+regexp.QuoteMeta(name)+`\b`).MatchString(all))
	})
}

// stampFiles is another text when one of a wish's files, one of envs, which are the environment files that these name, or the .env
// beside the first changed. "": one of files is not here. A file that a server wrote, that lies outside of the project or behind a
// link, or that the index does not have is a trouble. known is false while the index is not read.
func (l *databaseLook) stampFiles(p *readyProject, files, envs []string) (stamp string, t *restore.Trouble, known bool) {
	x, asked := l.indexes[p.key]
	if !asked {
		x = l.r.index(l.ctx, p)
		l.indexes[p.key] = x
	}
	if !x.known {
		return "", nil, false
	}
	refuse := func(what restore.What, file string) (string, *restore.Trouble, bool) {
		if what == restore.AnotherFile && !slices.Contains(files, file) {
			file = files[0] // it names the one that lies elsewhere
		}
		return "", &restore.Trouble{Kind: restore.AsksMore, What: what, File: filepath.Base(file)}, true
	}
	stamp = stampOf(filepath.Join(filepath.Dir(files[0]), ".env"))
	for i, file := range slices.Concat(files, envs) {
		st, err := os.Lstat(file)
		if err != nil && i < len(files) {
			return "", nil, true
		}
		name, outside := filepath.Rel(p.dir, file)
		if outside != nil || !filepath.IsLocal(name) {
			return refuse(restore.AnotherFile, file)
		}
		if err != nil { // Compose may go on without an environment file, and one can still come
			stamp += "\n"
			continue
		}
		name = filepath.ToSlash(name)
		_, linked := machine.Folder(p.dir, strings.TrimPrefix(path.Dir("/"+name), "/"))
		f, listed := x.of(name)
		switch never := i >= len(files) && contract.IsNeverSyncedIn(path.Join(p.path, name), true); {
		case linked != nil || !st.Mode().IsRegular() || !listed && !never:
			return refuse(restore.AnotherFile, file)
		case f.Strange:
			return refuse(restore.FromServer, file)
		}
		stamp += "\n" + stampOf(file)
	}
	return stamp, nil, true
}

// place looks whether x may stand where its file wants it. over: another project in use has its port. known is false when Docker
// did not say it.
func (l *databaseLook) place(p *readyProject, x databases.Description, all []databases.Container) (t *restore.Trouble, over *taken, known bool) {
	if over = l.takenBy(p, x.Port, all); over != nil {
		return nil, over, true
	}
	for _, kind := range l.own { // running or not
		if x.Port == usualPort[kind] && kind == x.Kind {
			return &restore.Trouble{Kind: restore.PortHis, Port: x.Port}, nil, true
		} else if x.Port == usualPort[kind] {
			t = &restore.Trouble{Kind: restore.PortTaken, Port: x.Port}
		}
	}
	if t != nil {
		return t, nil, true
	}
	var refused *databases.Error
	err := l.docker().Free(l.ctx, l.m, x, all)
	if errors.As(err, &refused) {
		t = &restore.Trouble{Kind: refused.Kind}
		if t.Kind == restore.PortTaken {
			t.Port = x.Port
		}
	}
	return t, nil, err == nil || t != nil
}

// takenBy is the database of another project in use that has a port here: by a wish that began, or by a container, running or not.
func (l *databaseLook) takenBy(p *readyProject, port int, all []databases.Container) *taken {
	l.r.mu.Lock()
	keys := slices.Sorted(maps.Keys(l.r.mem.Databases))
	var wishes []wish
	for _, key := range keys {
		wishes = append(wishes, l.r.mem.Databases[key])
	}
	l.r.mu.Unlock()
	for _, w := range wishes {
		if w.Project == p.key || w.Port != port || w.State != isUp && w.State != isBegun {
			continue
		}
		if of := l.inUse(w.Project); of != nil {
			return &taken{w.Project, filesOf(of.root, w.ListedDatabase), w.Service}
		}
	}
	for _, c := range all {
		if c.Dir == "" || !slices.Contains(c.Ports, port) {
			continue
		}
		var of *readyProject
		for _, q := range l.use {
			if isIn(c.Dir, q.dir) && (of == nil || len(q.dir) > len(of.dir)) {
				of = q
			}
		}
		if of != nil && of != p && of.key != p.key {
			files := c.Files
			if files == nil {
				files = l.r.startedWith(c.Dir, c.Service)
			}
			return &taken{of.key, files, c.Service}
		}
	}
	return nil
}

func (l *databaseLook) inUse(key string) *readyProject { return projectIn(l.use, key) }

func projectIn(all []*readyProject, key string) *readyProject {
	if i := slices.IndexFunc(all, func(p *readyProject) bool { return p.key == key }); i >= 0 {
		return all[i]
	}
	return nil
}

// startDatabase fetches the image of a wish and starts it: once, whatever comes of it.
func (r *ready) startDatabase(ctx context.Context, key string, p *readyProject, s step, gently bool) {
	r.mu.Lock()
	w := r.mem.Databases[key]
	r.starting[key] = s.x.Port
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.starting, key)
		r.mu.Unlock()
	}()
	if w.start != s.start {
		return // the look was older
	}
	m := r.machine(gently)
	r.doing("tools", "Docker fetches "+databases.Title(w.Kind)+" for "+filepath.Base(p.dir))
	err := r.docker(ctx, m).Fetch(ctx, m, s.x)
	r.doing("tools", "")
	if ctx.Err() != nil || err != nil && !r.online() {
		return // the next start, or the network, goes on
	}
	if err != nil {
		r.notFetched(key, err)
		return
	}

	// The fetch took minutes: the owner may have started his own meanwhile, changed a file or said no.
	r.mu.Lock()
	seen := r.seen
	r.mu.Unlock()
	l := r.newDatabaseLook(ctx, seen)
	if d := l.docker(); d.State != databases.Runs || l.inUse(p.key) == nil {
		return
	}
	all, err := l.containers()
	if _, here := databases.Own(all, s.x.Dir, s.x.Service); err != nil || here {
		return
	}
	if stamp, trouble, known := l.stampFiles(p, filesOf(p.root, w.ListedDatabase), s.envs); !known || trouble != nil || stamp != s.stamp {
		return
	}
	if trouble, over, known := l.place(p, s.x, all); !known || trouble != nil || over != nil {
		return
	}
	begun := start{State: isBegun, Since: r.clock.Now(), Port: s.x.Port}
	if ctx.Err() != nil || !r.moveWish(key, w.start, begun) {
		return
	}
	if !r.kept() {
		r.moveWish(key, begun, w.start) // nothing may start that a restart would start again
		r.restDatabases()
		return
	}
	err = l.docker().Start(ctx, l.m, s.x)
	end := start{State: isUp, Since: r.clock.Now(), Port: s.x.Port, Empty: true}
	var refused *databases.Error
	if errors.As(err, &refused) {
		end.State, end.Failed, end.Said = isFailed, refused.Kind, refused.Said
	} else if err != nil {
		return // the next look asks its container
	}
	r.moveWish(key, begun, end)
	r.save()
	r.d.log.Info("a database of a project", "up", err == nil)
}

// moveWish brings a wish from one state into the next, unless it is not in the first any more.
func (r *ready) moveWish(key string, from, to start) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.mem.Databases[key]
	if !ok || w.start != from {
		return false
	}
	w.start = to
	r.mem.Databases[key] = w
	return true
}

// kept saves, and reports whether what is remembered is on the disk.
func (r *ready) kept() bool {
	r.save()
	r.mu.Lock()
	defer r.mu.Unlock()
	data, err := json.Marshal(r.mem)
	return err == nil && string(data) == r.saved
}

// notFetched remembers why an image did not come, and when it is tried again. A Docker that closed is no failure.
func (r *ready) notFetched(key string, err error) {
	r.mu.Lock()
	w := r.mem.Databases[key]
	var full *machine.NoRoom
	var refused *databases.Error
	switch {
	case w.State != isWaiting:
	case errors.As(err, &full):
		w.Failed, w.Said = restore.NoRoom, machine.Why(err)
		r.mem.Databases[key] = w
	case errors.As(err, &refused):
		hours := contract.NpmRetryHours[min(w.Times, len(contract.NpmRetryHours)-1)]
		w.Failed, w.Said, w.Times, w.Next = restore.NotFetched, refused.Said, w.Times+1, r.clock.Now().Add(time.Duration(hours)*time.Hour)
		r.mem.Databases[key] = w
	}
	r.mu.Unlock()
	r.save()
}

// restDatabases lets a while pass before the next start: a disk that cannot be written, or a Homebrew that another program
// uses, is still so in the next second, and the end of a job wakes the loop.
func (r *ready) restDatabases() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rests["databases"] = r.clock.Now().Add(contract.ComputerInstallQuietMs * time.Millisecond)
}

// databaseJobs are what can start in the tools' lane: the databases of the project used last, and the others. The caller has
// r.mu.
func (r *ready) databaseJobs() (his, others []readyJob) {
	if r.clock.Now().Before(r.rests["databases"]) {
		return nil, nil
	}
	for _, s := range r.startable {
		if j := (readyJob{r.toolsLane, s.run, func() { r.starting[s.key] = s.port }}); s.first {
			his = append(his, j)
		} else {
			others = append(others, j)
		}
	}
	return his, others
}

// databaseLine is a line of a project's databases, before its words: those with the same reason stand in one.
type databaseLine struct {
	t     restore.Trouble
	kinds []string
	restore.Compose
	do restore.Do // with its databases; "": t.Fix is the command
}

type databaseLines []databaseLine

func (all *databaseLines) add(p *readyProject, one databaseLine, kind contract.DatabaseKind) {
	title := databases.Title(kind)
	one.t.Project, one.kinds = filepath.Base(p.dir), []string{title}
	for i, l := range *all {
		if l.t == one.t && l.do == one.do && slices.Equal(l.Files, one.Files) {
			if !slices.Contains(l.kinds, title) {
				l.kinds = append(l.kinds, title)
			}
			for _, s := range one.Services {
				if !slices.Contains(l.Services, s) {
					l.Services = append(l.Services, s)
				}
			}
			(*all)[i] = l
			return
		}
	}
	*all = append(*all, one)
}

func (all databaseLines) troubles() (out []restore.Trouble) {
	for _, l := range all {
		l.t.Name = strings.Join(l.kinds, " and ")
		if l.do != "" {
			l.t.Fix = l.Command(l.do)
		}
		out = append(out, l.t)
	}
	return out
}

// line is what a step says of a wish, with its command.
func (l *databaseLook) line(p *readyProject, w wish, t restore.Trouble, brews []contract.HomebrewList) databaseLine {
	files := filesOf(p.root, w.ListedDatabase)
	with := func(do restore.Do) databaseLine {
		return databaseLine{t: t, do: do, Compose: restore.Compose{Home: l.r.home, Files: files, Services: []string{w.Service}}}
	}
	switch t.Kind {
	case restore.DockerWaits:
		d := l.docker()
		l.r.mu.Lock()
		t.Fix = restore.Docker(d.App, contract.HostOS() == contract.OSDarwin && l.r.hasBrew && d.Program == "")
		l.r.mu.Unlock()
	case restore.Yours, restore.AsksMore:
		if w.Kind == contract.DatabaseSupabase {
			dir := filepath.Dir(filepath.Dir(files[0]))
			t.Fix = restore.Supabase(l.r.home, dir, hasPackage(dir, "supabase") || hasPackage(p.dir, "supabase"), l.formulaOf("supabase", brews))
			break
		}
		return with(restore.Up)
	case restore.NotFetched:
		if !t.Again {
			return with(restore.Up)
		}
	case restore.IsHere, restore.StartRefused:
		return with(restore.Up)
	case restore.NotRead: // nobody looked at what it would start
		return with(restore.Check)
	case restore.NotStarted, restore.NoAnswer:
		return with(restore.Logs)
	}
	return databaseLine{t: t}
}

// formulaOf is Homebrew's full name of a program that is not here and that a list has, "" else.
func (l *databaseLook) formulaOf(program string, brews []contract.HomebrewList) string {
	if firstProgram(program, l.r.path()...) != "" {
		return ""
	}
	for _, list := range brews {
		for _, f := range list.Formulae {
			if f.Name == program && f.Valid() {
				return homebrew.Item{Name: f.Name, Tap: f.Tap}.ID()
			}
		}
	}
	return ""
}

// hasPackage reports whether the package.json of a folder names a package.
func hasPackage(dir, name string) bool {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	text, _ := needs.ReadFile(root, "package.json")
	var p struct{ Dependencies, DevDependencies map[string]any }
	return json.Unmarshal(text, &p) == nil && (p.Dependencies[name] != nil || p.DevDependencies[name] != nil)
}

// unnoted looks at the databases that a project's files name and that no computer noted: each counts once something of its kind
// answered at its port.
func (l *databaseLook) unnoted(p *readyProject, lines *databaseLines) {
	r := l.r
	for _, s := range p.services {
		kind := contract.DatabaseKind(s.Kind)
		key := fmt.Sprint(kind, " ", s.Port)
		r.mu.Lock()
		covered := slices.Contains(r.mem.Projects[p.key].Answered, key) || slices.ContainsFunc(p.wishes, func(key string) bool {
			w := r.mem.Databases[key]
			return w.Kind == kind || kind == contract.DatabasePostgres && w.Kind == contract.DatabaseSupabase
		})
		brings, comes := r.brings([]string{s.Kind.Title()}), r.hasBrew && r.hasApple
		r.mu.Unlock()
		if covered {
			continue
		}
		if databases.Ask(l.ctx, kind, s.Port) == databases.Answers {
			r.mu.Lock()
			mem := r.mem.Projects[p.key]
			mem.Answered = append(slices.Clone(mem.Answered), key)
			r.mem.Projects[p.key] = mem
			r.mu.Unlock()
			continue
		}
		p.here = false
		if brings || l.starts[kind] { // a line of Homebrew's own says when it does not come
			p.waits = p.waits || comes || l.starts[kind]
			continue
		}
		one := databaseLine{t: restore.Trouble{Kind: restore.NothingThere, Port: s.Port}}
		files, service := composedOf(p, s)
		if i := slices.IndexFunc(p.noted, func(n contract.ListedDatabase) bool { return n.Kind == kind }); i >= 0 {
			files, service = filesOf(p.root, p.noted[i]), p.noted[i].Service
		}
		if service != "" {
			stamp, strange, known := l.stampFiles(p, files, nil)
			if !known {
				p.waits = true // no line while nobody can say who wrote what its command starts
				continue
			}
			if strange != nil {
				one.t = *strange
			}
			if stamp != "" || strange != nil {
				one.do, one.Compose = restore.Up, restore.Compose{Home: r.home, Files: files, Services: []string{service}}
			}
		}
		lines.add(p, one, kind)
	}
}

// composedOf is what the project's Compose file has for a database that its files name: the one at the port, else the only one of
// the kind.
func composedOf(p *readyProject, s needs.Service) (files []string, service string) {
	var same []needs.Service
	for _, c := range p.composed {
		if c.Kind == s.Kind && c.Port == s.Port {
			same = []needs.Service{c}
			break
		} else if c.Kind == s.Kind {
			same = append(same, c)
		}
	}
	if len(same) != 1 {
		return nil, ""
	}
	m := composeRe.FindStringSubmatch(same[0].From)
	return []string{filepath.Join(p.dir, filepath.FromSlash(m[2]))}, m[1]
}

// formulae looks at the databases of Homebrew that ran as a service on another computer and that Lunafold brings here. Each is
// started once, whether a project names it or not, unless something of its kind is the owner's, or a project's in Docker, which
// goes first. more: one still comes.
func (l *databaseLook) formulae(door bool) (jobs []databaseStart, more bool) {
	r := l.r
	prefix, has := homebrew.Find()
	r.mu.Lock()
	for _, i := range slices.Concat(r.brew.Install, r.full) { // before it is installed
		kind := homebrew.Database(i.Name)
		if _, known := r.mem.Formulae[i.Name]; door && i.Started && !i.Cask && kind != "" && !known && !slices.Contains(l.own, kind) {
			if r.mem.Formulae == nil {
				r.mem.Formulae = map[string]start{}
			}
			r.mem.Formulae[i.Name] = start{State: isWaiting}
		}
	}
	all, busy, here := maps.Clone(r.mem.Formulae), maps.Clone(r.starting), map[string]bool{}
	listed, fresh := r.listed, r.fresh(l.now)
	if r.mine != nil {
		for _, f := range r.mine.Formulae {
			here[f.Name] = true
		}
	}
	r.mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(all)) {
		is, kind := all[name], homebrew.Database(name)
		if port, runs := busy[name]; runs { // without a port Homebrew still installs it, and the end of that wakes the loop
			l.starts[kind], more = true, more || port > 0
			continue
		}
		if !has || !here[name] || is.State == isOver {
			continue
		}
		port, now := homebrew.Port(prefix, name), is
		answers := func() bool { return databases.Ask(l.ctx, kind, port) == databases.Answers }
		switch is.State {
		case isWaiting:
			if !is.Brought || !fresh || slices.Contains(l.own, kind) || l.inDocker[kind] || databases.Ask(l.ctx, kind, port) != databases.Nobody {
				now = start{State: isOver}
				break
			}
			if l.starts[kind], more = true, true; listed { // else the note of a project can still come
				jobs = append(jobs, databaseStart{false, name, port, func(ctx context.Context) { r.startFormula(ctx, name, is, port) }})
			}
		case isBegun: // the daemon was stopped in the middle
			switch {
			case answers():
				now = start{State: isUp, Since: l.now, Port: port, Empty: true}
			case !homebrew.Started(r.home, name):
				now, more = start{State: isWaiting, Brought: true}, true
			case l.now.Sub(is.Since) > contract.ProjectServiceStartMs*time.Millisecond:
				now.State = isFailed
			default:
				l.starts[kind], more = true, true
			}
		case isFailed:
			if answers() {
				now = start{State: isUp, Since: l.now, Port: port, Empty: true}
			}
		}
		r.moveFormula(name, is, now)
	}
	return jobs, more
}

// installs says that Lunafold's own install of a tool begins: the folder of a database is here long before its end.
func (r *ready) installs(i homebrew.Item) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !i.Cask && homebrew.Database(i.Name) != "" {
		r.starting[i.Name] = 0
	}
}

// brought says that it ended. Only a database that came this way starts, so that is on the disk before anything else.
func (r *ready) brought(i homebrew.Item, well bool) {
	r.mu.Lock()
	is := r.mem.Formulae[i.Name]
	if _, known := r.starting[i.Name]; known {
		delete(r.starting, i.Name)
		if is.State == isWaiting && well {
			is.Brought = true
			r.mem.Formulae[i.Name] = is
		}
	}
	r.mu.Unlock()
	r.save()
}

func (r *ready) moveFormula(name string, from, to start) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mem.Formulae[name] != from {
		return false
	}
	r.mem.Formulae[name] = to
	return true
}

// startFormula starts a database of Homebrew's as a service, once.
func (r *ready) startFormula(ctx context.Context, name string, was start, port int) {
	kind, begun := homebrew.Database(name), start{State: isBegun, Since: r.clock.Now(), Port: port}
	r.mu.Lock()
	r.starting[name] = port
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.starting, name)
		r.mu.Unlock()
	}()
	if ctx.Err() != nil || slices.Contains(r.owned(), kind) || databases.Ask(ctx, kind, port) != databases.Nobody || !r.moveFormula(name, was, begun) {
		return
	}
	if !r.kept() {
		r.moveFormula(name, begun, was)
		r.restDatabases()
		return
	}
	end := start{State: isUp, Port: port, Empty: true}
	if err := homebrew.Start(ctx, r.machine(true), name); errors.Is(err, homebrew.ErrBusy) { // it did nothing
		r.moveFormula(name, begun, was)
		r.save()
		r.restDatabases()
		return
	} else if err != nil {
		end.State, end.Said = isFailed, machine.Why(err)
	}
	for until := time.Now().Add(contract.ProjectServiceStartMs * time.Millisecond); end.State == isUp && ctx.Err() == nil && databases.Ask(ctx, kind, port) != databases.Answers; {
		if time.Now().After(until) {
			end.State = isFailed
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(contract.ProjectReadyPollMs * time.Millisecond):
		}
	}
	if ctx.Err() != nil {
		return // the next look asks it
	}
	end.Since = r.clock.Now()
	r.moveFormula(name, begun, end)
	r.save()
	r.d.log.Info("a database of Homebrew", "up", end.State == isUp)
}

// dockerSeen is how Docker was when readsDatabases asked last.
type dockerSeen struct {
	at time.Time
	is string
}

// readsDatabases is the part of reads that a database waits for: a .env, and whether Docker runs, which is asked at most once in
// computerInstallQuietMs.
func (r *ready) readsDatabases(ctx context.Context, b io.Writer) {
	docker := false
	r.mu.Lock()
	for _, p := range r.seen {
		for _, t := range p.lines {
			docker = docker || t.Kind != restore.NothingThere && t.Kind != restore.EnvWaits
		}
		if !p.here {
			for _, name := range p.watch {
				fmt.Fprintln(b, name, stampOf(name))
			}
		}
	}
	r.mu.Unlock()
	if !docker {
		return
	}
	if now := r.clock.Now(); r.watched.at.IsZero() || now.Sub(r.watched.at) >= contract.ComputerInstallQuietMs*time.Millisecond || now.Before(r.watched.at) {
		ctx, cancel := context.WithTimeout(ctx, contract.ProjectServiceAskMs*time.Millisecond)
		d := r.docker(ctx, r.machine(true))
		cancel()
		r.watched = dockerSeen{now, fmt.Sprint(d.State, " ", d.Socket)}
	}
	fmt.Fprintln(b, r.watched.is)
}

// fillDatabases puts the lines that wait for nobody into f, and Homebrew's databases that did not start into b. The caller has
// r.mu.
func (r *ready) fillDatabases(f *restore.Facts, b *restore.Homebrew) {
	since := r.clock.Now().AddDate(0, 0, -contract.ComputerProjectDays)
	var same []restore.SamePort
	var empty, formulae []string
	for _, p := range r.seen {
		name := filepath.Base(p.dir)
		for _, key := range p.wishes {
			w := r.mem.Databases[key]
			if w.State == isUp && w.Empty && w.Since.After(since) && !slices.Contains(empty, name) {
				empty = append(empty, name)
			}
			if w.State != isOver || w.Taken == nil {
				continue
			}
			if has := projectIn(r.seen, w.Taken.Project); has != nil {
				one := restore.SamePort{First: filepath.Base(has.dir), Second: name}
				if len(w.Taken.Files) > 0 && w.Taken.Service != "" {
					stop := restore.Compose{Home: r.home, Files: w.Taken.Files, Services: []string{w.Taken.Service}}.Command(restore.Stop)
					up := restore.Compose{Home: r.home, Files: filesOf(p.root, w.ListedDatabase), Services: []string{w.Service}}.Command(restore.Up)
					if stop != "" && up != "" {
						one.Change = stop + " && " + up
					}
				}
				same = append(same, one)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.mem.Formulae)) {
		switch is := r.mem.Formulae[name]; {
		case is.State == isFailed:
			b.Unstarted = append(b.Unstarted, restore.Unstarted{Name: name, Said: is.Said})
		case is.State == isUp && is.Empty && is.Since.After(since):
			formulae = append(formulae, name)
		}
	}
	f.Told = restore.Told(same, empty, formulae)
}
