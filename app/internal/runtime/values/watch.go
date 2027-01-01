package values

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Watch makes a computer send by itself (values.md §4.5). It looks at sizes and times on the disk every
// valuesLookIntervalMs, and asks the router only when Changed was called or something on the disk changed.
type Watch struct {
	Computer *Computer
	// Projects is GET /v1/projects.
	Projects func(ctx context.Context) ([]contract.Project, error)
	Spaces   func() []contract.LocalSpace
	Clock    contract.Clock
	// System finds out whether others can read what comes here (Apart); nil: nobody. Reconnect says hello again.
	System    func(ctx context.Context) contract.ValuesApart
	Reconnect func()
	// Logger must take file paths out of the lines at info and above (logsafe.Handler).
	Logger *slog.Logger

	// Welcomed says whether the router has said on this connection which folders are kept on another computer (keep-here.md §2):
	// before that nothing goes out. nil: nobody has to wait.
	Welcomed func() bool

	// looks is held while a look runs, and by those who wait for its end.
	looks chan struct{}
	wake  chan struct{}
	do    chan func(ctx context.Context)
	// wait is how long a file has to stand unchanged before it goes out.
	wait time.Duration
	// files are the environment files of the projects, roots the projects' folders, by path on this disk.
	files, roots map[string]*watched
	// folders are those where a new environment file or a new repository is seen: the ones that hold an environment file,
	// the projects' own and those around them.
	folders map[string]*folder
	// reports are what the last look found, and searched is when the projects were searched last (differs). index are the indexes of git in
	// the projects where git tracks such a file.
	reports  []Report
	searched time.Time
	index    map[contract.ValuesProject]*watched
	// placed is when the folders outside every repository were searched last (places), and cut that there were more of them. named: the file
	// sync met an environment file that it did not know.
	placed     time.Time
	cut, named atomic.Bool
	// take: the router may have something for this computer. apart: the last hello said that nothing may come.
	take  bool
	apart atomic.Pointer[contract.ValuesApart]
	// stays are the lines about the files that the last look left here (Lines), and around where it looked (Waits). Moved runs on Run's
	// goroutine when other files wait than at the tick before, which waited has; set it before Run.
	stays  atomic.Pointer[[]string]
	around atomic.Pointer[looked]
	texts  texts
	Moved  func()
	waited []contract.ValuesFileRef
	// said are the files, by their place, that a log line told of already.
	said map[contract.ValuesFileRef]bool
	// failed looks came one after the other; the next one waits for rest more ticks.
	failed, rest int
}

// NewWatch is a Watch for c, whose fields may still be set until Run.
func NewWatch(c *Computer, spaces func() []contract.LocalSpace, clock contract.Clock, log *slog.Logger) *Watch {
	w := &Watch{Computer: c, Spaces: spaces, Clock: clock, Logger: log, looks: make(chan struct{}, 1), wake: make(chan struct{}, 1), do: make(chan func(context.Context)),
		wait: lookInterval, said: map[contract.ValuesFileRef]bool{}, files: map[string]*watched{}, roots: map[string]*watched{}, folders: map[string]*folder{}}
	c.ready = w.ready
	c.readHere()
	c.notUsed()
	return w
}

const (
	lookInterval   = time.Duration(contract.ValuesLookIntervalMs) * time.Millisecond
	searchInterval = time.Duration(contract.ValuesSearchIntervalMs) * time.Millisecond
)

// Changed asks for a look at everything: after a welcome and after values.changed. Many calls make one look.
func (w *Watch) Changed() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Search has the next tick search the disk: an environment file came that it may know nothing of. Any goroutine may call it.
func (w *Watch) Search() { w.named.Store(true) }

// Flush sends what changed on the disk, as it is now: a session is about to leave this computer, and the agent on the other
// machine starts with it (values.md §4.5). It waits for that until ctx ends, and at most valuesReadyWaitMs.
func (w *Watch) Flush(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(contract.ValuesReadyWaitMs)*time.Millisecond)
	defer cancel()
	_ = w.now(ctx, func(ctx context.Context) {
		defer func() { w.wait = lookInterval }()
		if w.wait = 0; w.changed() || w.rest > 0 {
			w.look(ctx)
		}
	})
}

// Bring takes at once what waits for this computer, for `lunafold values bring`, and returns the files that it wrote or left
// as they were. A value that comes this way is known before a session can read it (values.md §6.7).
func (w *Watch) Bring(ctx context.Context) ([]Came, error) {
	var came []Came
	failed := errFault // until the look is over
	if err := w.now(ctx, func(ctx context.Context) {
		w.changed() // the owner's word is a file too
		w.take = true
		came, failed = w.look(ctx)
	}); err != nil {
		return nil, err
	}
	return came, unlessBusy(failed)
}

// now has Run do f between two looks, and waits for that until ctx ends.
func (w *Watch) now(ctx context.Context, f func(ctx context.Context)) error {
	done := make(chan struct{})
	select {
	case w.do <- func(ctx context.Context) { defer close(done); f(ctx) }:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Apart is for the hello: why no values come here by themselves, "" when they may (values.md §10.4). The owner's word on this
// computer ends it.
func (w *Watch) Apart(ctx context.Context) (why contract.ValuesApart) {
	if w.System != nil && !w.Computer.Wanted() {
		why = w.System(ctx)
	}
	w.apart.Store(&why)
	return why
}

func (w *Watch) isApart() contract.ValuesApart {
	if why := w.apart.Load(); why != nil {
		return *why
	}
	return ""
}

// OnThis is a view of the router with what this computer knows of itself: whether values may come here (values.md §12.4).
func (w *Watch) OnThis(view contract.ValuesView) contract.ValuesView {
	view.Computers = slices.Clone(view.Computers)
	for i := range view.Computers {
		if view.Computers[i].DeviceID == w.Computer.DeviceID {
			view.Computers[i].Apart = w.isApart()
		}
	}
	return view
}

// Lines are what `lunafold status` says about values that did not come (values.md §12.2, §12.4).
func (w *Watch) Lines() (lines []string) {
	if line := w.Computer.Unused(); line != "" {
		lines = append(lines, line)
	}
	spaces := w.Spaces()
	lines = append(lines, w.Computer.heldLines(spaces)...)
	lines = append(lines, w.Computer.besideLines(spaces)...)
	for _, line := range []string{w.Computer.keptLine(spaces), w.Computer.laterLine(spaces)} {
		if line != "" {
			lines = append(lines, line)
		}
	}
	if wait := w.Waits(); len(wait) > 0 {
		lines = append(lines, "The values of "+shown(wait[0])+more(len(wait))+" wait to go up.")
	}
	if stays := w.stays.Load(); stays != nil {
		lines = append(lines, *stays...)
	}
	if w.cut.Load() {
		lines = append(lines, cutLine("outside your Git projects", cutPlace))
	}
	const bring = " so no .env values come here. To bring them all the same: lunafold values bring"
	switch w.isApart() {
	case contract.ValuesManaged:
		lines = append(lines, "This computer is managed by a company,"+bring)
	case contract.ValuesShared:
		lines = append(lines, "Another person has admin rights on this computer,"+bring)
	default:
		if me, ok := onList(w.Computer.Book, w.Computer.DeviceID); ok && !me.Values.All {
			lines = append(lines, "Your list of machines gives this computer no .env values. To bring them: lunafold values bring")
		}
	}
	return lines
}

// stayWords say why the values of an environment file stay on this computer, and what helps (values.md §4.1).
var stayWords = map[string]string{
	envfile.WhyTracked:    "since Git tracks the file. Take it out of Git with `git rm --cached`, then they go encrypted.",
	envfile.WhyTooLarge:   fmt.Sprintf("since the file is larger than %d KiB. Make it smaller, then they go.", contract.ValueFileMaxBytes>>10),
	envfile.WhyNotText:    "since the file is no plain text. Save it as text in UTF-8, then they go.",
	envfile.WhyLink:       "since the file is a link. Put the file itself there, then they go.",
	envfile.WhyUnreadable: "since Lunafold cannot read the file. Give your user the right to read it, or close the program that has it open, then they go.",
	envfile.WhyTooMany:    fmt.Sprintf("since a project can have %d such files. Put the values into fewer files, then they go.", contract.ValueFilesPerProjectMax),
}

// stayLines name the files whose values go to no other machine: the first flushPendingMax, and how many more there are.
func stayLines(reports []Report) (lines []string) {
	more := 0
	for _, r := range reports {
		for _, l := range r.Left {
			line := "The values of " + shown(contract.ValuesFileRef{ValuesProject: r.Project, Name: l.Name}) + " stay on this computer, " + stayWords[l.Why]
			switch {
			case stayWords[l.Why] == "", slices.Contains(lines, line): // it is another project's, says nothing, is being written, or has its line
			case len(lines) == contract.FlushPendingMax:
				more++
			default:
				lines = append(lines, line)
			}
		}
	}
	if more > 0 {
		lines = append(lines, "The values of "+statustext.Count(int64(more), "more file", "more files")+" stay here too. More: lunafold values send")
	}
	for _, r := range reports {
		helps := cutPlace
		if r.git {
			helps = "Name a folder that can stay on this computer in the project's .lunafoldignore, then it looks further."
		}
		if r.Cut {
			lines = append(lines, cutLine("in "+cmp.Or(statustext.Safe(r.Project.Root), "your folder"), helps))
		}
	}
	return lines
}

// cutLine says that a search came to its limit there, and what helps.
func cutLine(where, helps string) string {
	return fmt.Sprintf("Lunafold looked for .env files at %d files and folders %s and stopped there. The values of a file further down may be missing on your other machines. %s",
		contract.ValueScanEntriesMax, where, helps)
}

const cutPlace = "To send them, run in the folder of that file: lunafold values send"

// Run looks until ctx ends. One look runs at a time, and what changes meanwhile goes out with the next one.
func (w *Watch) Run(ctx context.Context) {
	t := w.Clock.NewTicker(lookInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
			w.failed, w.rest, w.take = 0, 0, true
			w.guard(func() { w.look(ctx) })
		case f := <-w.do:
			w.guard(func() { f(ctx) })
		case <-t.C():
			w.guard(func() { w.tick(ctx) })
		}
	}
}

// errFault is a panic of a look.
var errFault = errors.New("a fault in Lunafold ended the look at the environment files")

// guard runs one step of Run. A fault in it, as over a file of a form that nobody thought of, ends this step and nothing else of the daemon.
// `lunafold status` says so until a look comes to its end, and the next one begins after a pause as after any that failed.
func (w *Watch) guard(step func()) {
	defer func() {
		if recover() == nil {
			return
		}
		w.failed++
		w.rest = 1 << min(w.failed-1, 30)
		w.files, w.roots, w.folders, w.reports = map[string]*watched{}, map[string]*watched{}, map[string]*folder{}, nil // the next look makes them anew
		w.stays.Store(&[]string{faultLine})
		// Without the fault's own words: they can have a text in them.
		w.Logger.Error("a look at the environment files broke off; trying again later", "where", faultAt())
	}()
	step()
}

// faultAt are the functions that the fault came through.
func faultAt() string {
	var at []string
	pc := make([]uintptr, 24)
	for frames := runtime.CallersFrames(pc[:runtime.Callers(3, pc)]); ; {
		f, more := frames.Next()
		if at = append(at, fmt.Sprintf("%s:%d", path.Base(f.Function), f.Line)); !more {
			return strings.Join(at, " < ")
		}
	}
}

const faultLine = "Lunafold could not look at the environment files because of a fault of its own, so new values can be missing on your other machines. It tries again by itself."

// tick is the look at the disk, and one at everything when that found a reason, or an earlier one failed or is due again.
func (w *Watch) tick(ctx context.Context) {
	due := w.rest == 1 || w.rest == 0 && w.Computer.due != 0 && w.Clock.Now().UnixMilli() >= w.Computer.due
	w.rest = max(0, w.rest-1)
	if w.changed() || due || w.differs(ctx) {
		w.look(ctx)
	}
	if now := w.Waits(); !slices.Equal(now, w.waited) {
		if w.waited = now; w.Moved != nil {
			w.Moved()
		}
	}
}

// look sends what the router does not have yet. What failed and may work later is tried again after a pause that doubles
// each time. It returns what bring does.
func (w *Watch) look(ctx context.Context) (came []Came, failed error) {
	w.looks <- struct{}{}
	defer func() { <-w.looks }()
	if w.Welcomed != nil && !w.Welcomed() {
		w.rest = 1 // the next tick asks again
		return nil, contract.NewError(contract.CodeUnavailable, "your hub does not answer")
	}
	again := false // for what did not come
	projects, err := w.Projects(ctx)
	if failed = err; err == nil {
		came, failed = w.bring(ctx, projects)
		again = w.take
		err = errors.Join(failed, w.send(ctx, projects))
	}
	if ctx.Err() != nil {
		return came, ctx.Err()
	}
	w.failed, w.rest = w.failed+1, 0
	switch {
	case err == nil:
		w.failed = 0
	case again:
		w.rest = 1 << min(w.failed-1, 30)
		w.Logger.Info("values of other computers did not all come; trying again later", "err", err)
	case errors.Is(err, ErrOldHub), errors.Is(err, ErrNoList), contract.IsCode(err, contract.CodeNotFound): // a new list calls Changed
		w.Logger.Debug("environment files were not sent", "err", err)
	case passing(err):
		w.rest = 1 << min(w.failed-1, 30)
		w.Logger.Info("environment files were not all sent; trying again later", "err", err)
	default:
		w.Logger.Warn("environment files were not all sent", "err", err)
	}
	return came, failed
}

// bring writes what the owner's other computers sealed for this one, when there may be something new. It comes before send: a
// file of a project that went from its place is not sent as the next one's.
func (w *Watch) bring(ctx context.Context, projects []contract.Project) ([]Came, error) {
	if !w.take {
		return nil, nil
	}
	came, err := w.Computer.take(ctx, projects, w.Spaces(), w.isApart() != "")
	w.take = err != nil && (w.Computer.again || passing(err))
	w.Computer.notUsed().tell(func(ref contract.ValuesFileRef) {
		w.Logger.Warn("the hub gave values for an environment file that no computer of the list signed like that; they are not used", "spaceId", ref.SpaceID, "path", path.Join(ref.Root, ref.Name))
	})
	for _, f := range came {
		w.Logger.Info("an environment file came from another computer", "spaceId", f.SpaceID, "path", path.Join(f.Root, f.Name), "left", f.Why)
	}
	return came, err
}

func (w *Watch) send(ctx context.Context, projects []contract.Project) error {
	spaces := w.Spaces()
	had := map[string]*folder{} // the folders as they are right before the look: follow goes on from there
	// A repository that was just cloned is a project before the router lists it, and its folder is looked at already.
	near := around(projects, spaces)
	for dir, space := range near {
		had[dir] = folderNow(dir)
		for name := range had[dir].repos {
			root, err := filepath.Rel(space.Path, filepath.Join(dir, name))
			if p := (contract.Project{SpaceID: space.SpaceID, Root: norm.NFC.String(filepath.ToSlash(root)), Kind: contract.ProjectRepository, State: contract.ProjectPresent}); err == nil &&
				!slices.ContainsFunc(projects, func(o contract.Project) bool { return o.SpaceID == p.SpaceID && o.Root == p.Root }) {
				projects = append(projects, p)
				in := filepath.Join(space.Path, p.Root)
				had[in] = folderNow(in)
			}
		}
	}
	for dir := range w.folders {
		if had[dir] == nil {
			had[dir] = folderNow(dir)
		}
	}
	reports, err := w.Computer.SendAll(ctx, projects, spaces)
	for _, r := range reports {
		if r.Err != nil {
			w.Logger.Info("a project's environment files were not looked at", "spaceId", r.Project.SpaceID, "path", r.Project.Root, "err", r.Err)
		}
		for _, l := range r.Left {
			if ref := (contract.ValuesFileRef{ValuesProject: r.Project, Name: l.Name}); l.Why == WhyInner && !w.said[ref] {
				w.said[ref] = true
				w.Logger.Info("an environment file was sent for a project inside this one before, so it is not sent for this one: "+
					"if you made one project of the two, run `lunafold values forget` for the inner folder", "spaceId", ref.SpaceID, "path", path.Join(ref.Root, ref.Name))
			}
		}
	}
	if reports != nil || err == nil {
		stays := stayLines(reports)
		w.stays.Store(&stays)
		w.follow(spaces, near, had, reports)
	}
	if err == nil && slices.ContainsFunc(reports, unread) {
		return errUnread
	}
	if err == nil && slices.ContainsFunc(reports, refused) {
		return errRefused
	}
	return err
}

// errRefused has the watch look again later: another computer was quicker, its clock is ahead of this one's, or the router does
// not have the list of machines that this computer has. Each of these passes.
var errRefused = errors.New("the hub did not take a copy just now")

func refused(r Report) bool { return slices.ContainsFunc(r.Files, FileReport.refused) }

// errUnread has the watch look again later: another program can keep a file to itself for a while (DECISIONS.md D-424), and
// nothing on the disk says when it lets go.
var errUnread = errors.New("a file could not be read")

// unread reports whether something of a project could not be read: an environment file, or what says which ones may go.
func unread(r Report) bool {
	return r.Err != nil || slices.ContainsFunc(r.Left, func(l envfile.Left) bool { return l.Why == envfile.WhyUnreadable })
}

// around are the folders where a new repository is seen: those of the spaces, and those of the projects and around them.
func around(projects []contract.Project, spaces []contract.LocalSpace) map[string]contract.LocalSpace {
	dirs := map[string]contract.LocalSpace{}
	for _, s := range spaces {
		dirs[filepath.Clean(s.Path)] = s
		for _, p := range projects {
			if p.SpaceID == s.SpaceID && p.State == contract.ProjectPresent {
				dir := filepath.Join(s.Path, p.Root)
				dirs[dir] = s
				if p.Root != "" {
					dirs[filepath.Dir(dir)] = s
				}
			}
		}
	}
	return dirs
}

// LearnHere takes the values of the environment files that lie right in folder, a path in the space, and of what learnIn finds
// there into the list that stays out of chats, as they are now, also those that go to no server: an agent has just read one,
// which can be younger than the last look at its project, or was at work there. LearnAround looks at folder again from then on:
// a command goes up before its result, and can make a file. A folder that is gone or lies behind a link out of the space has
// none.
func (c *Computer) LearnHere(ctx context.Context, space contract.LocalSpace, folder string) error {
	root, err := os.OpenRoot(space.Path)
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Clean(filepath.FromSlash(folder)) // "." for ""
	if st, err := root.Stat(name); err != nil || !st.IsDir() {
		return nil
	}
	dir := filepath.Join(space.Path, name)
	own := c.readHere()
	own.mu.Lock()
	own.work[dir] = space
	own.mu.Unlock()
	err = c.learnIn(ctx, space, dir, true)
	c.tell()
	return err
}

// LearnAround takes what is new around the projects that this process knows into the list that stays out of chats, without
// the router: an agent can read a file of any project (values.md §6.7). It is called before each text that goes up, so it only
// looks at sizes and times where nothing changed.
func (c *Computer) LearnAround(ctx context.Context, spaces []contract.LocalSpace) error {
	own := c.readHere()
	own.mu.Lock()
	var projects []contract.Project
	for p := range own.projects {
		projects = append(projects, contract.Project{SpaceID: p.SpaceID, Root: p.Root, State: contract.ProjectPresent})
	}
	files, work := slices.Collect(maps.Keys(own.files)), maps.Clone(own.work)
	own.mu.Unlock()
	for _, file := range files {
		c.readAgain(file)
	}
	dirs := around(projects, spaces)
	for dir, space := range work {
		if slices.ContainsFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == space.SpaceID && s.Path == space.Path }) {
			dirs[dir] = space
		}
	}
	var errs []error
	for dir, space := range dirs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A folder at work costs one look at its time from then on.
		errs = append(errs, c.learnIn(ctx, space, dir, dir == filepath.Clean(space.Path)))
	}
	c.tell()
	return errors.Join(errs...)
}

// learnIn reads what is new right in dir, a folder of the space: the environment files, the projects that this process did
// not read yet, and with plain the same in the plain folders there.
func (c *Computer) learnIn(ctx context.Context, space contract.LocalSpace, dir string, plain bool) error {
	l := c.list(dir)
	for _, name := range l.env {
		c.readAgain(filepath.Join(dir, name))
	}
	own := c.readHere()
	var errs []error
	for name := range l.repos {
		root, err := filepath.Rel(space.Path, filepath.Join(dir, name))
		if err != nil {
			continue
		}
		p := contract.ValuesProject{SpaceID: space.SpaceID, Root: norm.NFC.String(filepath.ToSlash(root))}
		own.mu.Lock()
		known := own.projects[p]
		own.mu.Unlock()
		if known {
			continue
		}
		if err := c.Learn(ctx, space, p.Root); err != nil && !errors.Is(err, envfile.ErrLeftOut) {
			errs = append(errs, err)
		}
		errs = append(errs, c.learnIn(ctx, space, filepath.Join(dir, name), false)) // projects in it, and one that is left out
	}
	if plain {
		for _, name := range l.plain {
			errs = append(errs, c.learnIn(ctx, space, filepath.Join(dir, name), false))
		}
	}
	return errors.Join(errs...)
}

// listing is what stood in a folder at a time.
type listing struct {
	at    stamp
	env   []string
	repos map[string]bool
	plain []string
}

// list lists a folder, again only once its own time changed.
func (c *Computer) list(dir string) listing {
	var at stamp
	if st, err := os.Stat(dir); err == nil {
		at = stampIn(st)
	}
	own := c.readHere()
	own.mu.Lock()
	l := own.folders[dir]
	own.mu.Unlock()
	if at == l.at {
		return l
	}
	l.at = at
	l.env, l.repos, l.plain = entries(dir)
	if !at.young() { // else something newer can have the same time
		own.mu.Lock()
		own.folders[dir] = l
		own.mu.Unlock()
	}
	return l
}

// follow says what the next looks at the disk are about, after one at everything. had are the folders that were known before that one,
// as they were then: what came into one since, or is another file by now, is a reason for the next look, whatever time it has itself
// (D-1765, D-1767). A file that was moved here keeps its old one.
func (w *Watch) follow(spaces []contract.LocalSpace, near map[string]contract.LocalSpace, had map[string]*folder, reports []Report) {
	files, roots, folders, at := map[string]*watched{}, map[string]*watched{}, map[string]*folder{}, looked{map[string]bool{}, map[string]bool{}}
	now := w.Clock.Now()
	add := func(p string) *watched {
		f := &watched{taken: had[filepath.Dir(p)].stampOf(filepath.Base(p))}
		f.look(p, now)
		return f
	}
	index, unread := map[contract.ValuesProject]*watched{}, map[string]bool{} // unread: nobody knows what stays there
	for dir := range near {
		folders[dir] = &folder{around: true}
	}
	for _, r := range reports {
		i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == r.Project.SpaceID })
		root := filepath.Join(spaces[i].Path, r.Project.Root)
		f := &watched{}
		f.look(root, now)
		f.taken, roots[root], unread[root] = f.at, f, r.Err != nil
		if folders[root] == nil {
			folders[root] = &folder{around: true}
		}
		at.dirs[root] = true
		in := func(name string) string { // which can be in a folder further down
			p := onDisk(spaces[i], contract.ValuesFileRef{ValuesProject: r.Project, Name: name})
			dir := filepath.Dir(p)
			if at.dirs[dir] = true; folders[dir] == nil {
				folders[dir] = &folder{}
			}
			return p
		}
		for _, l := range r.Left {
			p := in(l.Name)
			files[p] = add(p)
			if l.Why == envfile.WhyTracked {
				index[r.Project] = &watched{}
			}
			at.left[p] = at.left[p] || l.Why != WhyWriting && l.Why != WhyEmpty && l.Why != WhyInner // the last goes with the other project
		}
		for _, name := range r.Names { // which ready saw
			p := in(name)
			if files[p] = w.files[p]; files[p] == nil { // but for one without a value
				files[p] = add(p)
			}
		}
	}
	for dir, d := range folders {
		was := had[dir]
		if was == nil {
			was = folderNow(dir)
		}
		d.at, d.young, d.repos, d.rules = was.at, was.young, was.repos, was.rules
		for name := range was.env {
			p := filepath.Join(dir, name)
			if files[p] != nil {
				continue
			}
			// It lay there before the look, which did not name it: a rule file leaves it out, or it is in no project. In a folder that only
			// this look found nobody can tell. The next one does, and until then no line says that the file waits.
			files[p], at.left[p] = add(p), !unread[dir]
		}
	}
	w.files, w.roots, w.folders, w.index, w.reports, w.searched = files, roots, folders, index, reports, now
	w.around.Store(&at)
	w.texts.Lock()
	w.texts.of = nil // the look read every file anew, also one that a program gave another text and its old time
	w.texts.Unlock()
}

// differs searches the projects every valuesSearchIntervalMs, and says whether that finds other environment files than the last look, or
// leaves one out for another reason (values.md §4.5). No time on the disk that changed asks for tells of the first file in a folder further
// down, of a rule that was edited there, or that git let go of a file. Where git tracks one, its index has a time that does.
func (w *Watch) differs(ctx context.Context) bool {
	now, spaces := w.Clock.Now(), w.Spaces()
	if w.named.Swap(false) {
		w.searched, w.placed = time.Time{}, time.Time{}
	}
	if w.places(ctx, now, spaces) {
		return true
	}
	all := now.Sub(w.searched) >= searchInterval
	if all {
		w.searched = now
		for dir, d := range w.folders {
			if rules := rulesNow(dir); rules != d.rules { // somebody edited them there: what they left out whole is in no report
				d.rules = rules
				return true
			}
		}
	}
	for _, r := range w.reports {
		f := w.index[r.Project]
		if !all && f == nil {
			continue
		}
		i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == r.Project.SpaceID })
		if i < 0 {
			continue
		}
		if f != nil {
			f.look(filepath.Join(spaces[i].Path, r.Project.Root, ".git", "index"), now)
		}
		if !all && !f.fresh(now, lookInterval) {
			continue
		}
		if f != nil {
			f.taken = f.at // before the search: where the look then fails, its own pause brings the next one
		}
		p, err := w.Computer.findAt(ctx, spaces[i], r.Project.Root)
		if (err != nil) != (r.Err != nil) || !maps.Equal(p.holds(), r.holds()) {
			return true
		}
	}
	return false
}

// places searches the folders outside every repository for environment files, after the first look and then every valuesSearchIntervalMs,
// and says whether there is one in a folder that the last look was not at: from then on that is a place of its own (values.md §4.5).
func (w *Watch) places(ctx context.Context, now time.Time, spaces []contract.LocalSpace) (more bool) {
	last := w.around.Load()
	if last == nil || now.Sub(w.placed) < searchInterval {
		return false
	}
	w.placed = now
	at, cut := looked{maps.Clone(last.dirs), last.left}, false
	for _, s := range spaces {
		private := s.Look()
		found, short, err := w.Computer.search(ctx, s, func(folder string) bool {
			return private(folder, true) != contract.KeepNone || slices.ContainsFunc(w.reports, func(r Report) bool { return r.Project.SpaceID == s.SpaceID && r.Project.Root == folder })
		})
		if err != nil {
			w.Logger.Info("not every folder without a repository was searched for environment files", "spaceId", s.SpaceID, "err", err)
		}
		cut = cut || short
		for _, root := range found {
			more, at.dirs[filepath.Join(s.Path, root)] = true, true // it waits from now on (Waits)
			if p := (contract.ValuesProject{SpaceID: s.SpaceID, Root: root}); !slices.Contains(w.Computer.places, p) {
				w.Computer.places = append(w.Computer.places, p)
			}
		}
	}
	w.cut.Store(cut)
	w.around.Store(&at)
	return more
}

// holds are the files of a project, each with why it is left out, and the repositories inside it.
func (r Report) holds() map[string]string {
	all := map[string]string{}
	for _, root := range r.inner {
		all["/"+root] = ""
	}
	for _, name := range r.Names {
		all[name] = ""
	}
	for _, l := range r.Left {
		if l.Why != WhyWriting && l.Why != WhyInner { // which only a whole look says
			all[l.Name] = l.Why
		}
	}
	return all
}

// changed looks at the disk, and says whether there is something to send: a file that changed or went and stands still since,
// a repository that is new here, or a project whose folder went.
func (w *Watch) changed() (reason bool) {
	now := w.Clock.Now()
	for dir, d := range w.folders {
		if at := stampOf(dir); at != d.at || d.young {
			d.at, d.young = at, at.young()
		} else {
			continue
		}
		env, repos, _ := entries(dir)
		for _, name := range env {
			if p := filepath.Join(dir, name); w.files[p] == nil {
				w.files[p] = &watched{}
			}
		}
		for name := range repos {
			reason = reason || d.around && !d.repos[name]
		}
		d.repos = repos
		if rules := rulesNow(dir); rules != d.rules && !d.young { // other files and folders may go by now. Git takes one away for a moment when it writes it
			d.rules, w.placed, reason = rules, time.Time{}, true
		}
	}
	for p, f := range w.files {
		if f.look(p, now) { // from now on, also while it is being written
			if sum := w.Computer.read(p); sum != "" && sum == f.sent {
				f.taken = f.at // written anew with the text that went out
			}
		}
		if f.fresh(now, w.wait) && (f.at.sendable() || f.at == stamp{}) {
			f.taken, reason = f.at, true
		}
	}
	for p, f := range w.roots {
		f.look(p, now)
		if f.at == (stamp{}) && f.fresh(now, w.wait) {
			f.taken, reason = f.at, true
		}
	}
	w.Computer.tell()
	if w.Computer.arrived() {
		w.take, reason = true, true
	}
	if w.isApart() != "" && w.Reconnect != nil && w.Computer.Wanted() { // `lunafold values bring` ran
		w.apart.Store(nil)
		w.Reconnect()
	}
	return reason
}

// ready reports whether a file may go out as it was read: the disk still has that one, nobody has changed it since the look
// before, and it is not empty, as a program that writes one leaves it first. With read nil it was not found in its project
// any more, and nothing about it has changed since the look before.
func (w *Watch) ready(p string, read *envfile.Found) bool {
	f := w.files[p]
	if f == nil {
		f = &watched{}
		w.files[p] = f
	}
	now := w.Clock.Now()
	f.look(p, now)
	if read != nil && (!f.at.sendable() || f.at != stampIn(read.Stat)) || !f.still(now, w.wait) {
		f.taken = stamp{size: -1} // as no file is: a reason to look again
		return false
	}
	if f.taken = f.at; read != nil {
		f.sent = sumOf(read.Text)
	}
	return true
}

// stamp is what the disk says of a file or folder without reading it; zero: it is not there.
type stamp struct {
	kind       fs.FileMode
	size, time int64
}

func stampOf(p string) stamp {
	st, err := os.Lstat(p)
	if err != nil {
		return stamp{}
	}
	return stampIn(st)
}

func stampIn(st fs.FileInfo) stamp {
	return stamp{st.Mode()&fs.ModeType | 1, st.Size(), st.ModTime().UnixNano()}
}

// young reports whether the change that the stamp tells of was a moment ago, by the computer's own clock.
func (s stamp) young() bool { return time.Since(time.Unix(0, s.time)).Abs() < 2*time.Second }

// sendable: a regular file that is not empty.
func (s stamp) sendable() bool { return s.kind == 1 && s.size > 0 }

// watched is a file or folder over several looks.
type watched struct {
	at stamp
	// since is how long it has been like that: since the time it has itself, else since it was first seen so.
	since time.Time
	// taken is how it was when it last was a reason to send, or went out, and sent the SHA-256 of the text that did.
	taken stamp
	sent  string
}

func (f *watched) look(p string, now time.Time) (changed bool) {
	at := stampOf(p)
	if at == f.at && !f.since.IsZero() {
		return false
	}
	f.at, f.since = at, now
	if t := time.Unix(0, at.time); at != (stamp{}) && t.Before(now) {
		f.since = t
	}
	return true
}

func (f *watched) still(now time.Time, wait time.Duration) bool {
	if f.since.After(now) { // the clock was put back
		f.since = now
	}
	return now.Sub(f.since) >= wait
}

func (f *watched) fresh(now time.Time, wait time.Duration) bool {
	return f.at != f.taken && f.still(now, wait)
}

// folder is a folder whose own time tells of something new in it.
type folder struct {
	at     stamp
	young  bool // it changed right before the look: something newer can have the same time (16 ms on Windows)
	around bool // a new repository in it is a project
	repos  map[string]bool
	env    map[string]stamp // its environment files at that time
	rules  [2]stamp         // rulesNow
}

// rulesNow is how the rule files of a folder are.
func rulesNow(dir string) [2]stamp {
	return [2]stamp{stampOf(filepath.Join(dir, ".gitignore")), stampOf(filepath.Join(dir, ".lunafoldignore"))}
}

// stampOf is how the environment file of this name was, in whatever form of Unicode the disk has it; zero: there was none, or nobody listed
// the folder.
func (f *folder) stampOf(name string) stamp {
	if f != nil {
		for is, at := range f.env {
			if norm.NFC.String(is) == norm.NFC.String(name) {
				return at
			}
		}
	}
	return stamp{}
}

// folderNow reads the folder's time first: what comes while its names are read makes another one.
func folderNow(dir string) *folder {
	f := &folder{at: stampOf(dir), env: map[string]stamp{}, rules: rulesNow(dir)}
	f.young = f.at.young()
	env, repos, _ := entries(dir)
	f.repos = repos
	for _, name := range env {
		f.env[name] = stampOf(filepath.Join(dir, name))
	}
	return f
}

// builtIn are the folders that never sync, such as node_modules.
var builtIn = lfsync.NewFolderRules()

// entries are the names of the environment files in a folder, of the folders there that are repositories, and of its plain
// ones that can sync.
func entries(dir string) (env []string, repos map[string]bool, plain []string) {
	repos = map[string]bool{}
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		if !e.IsDir() {
			if contract.IsValuesFile(e.Name()) {
				env = append(env, e.Name())
			}
		} else if _, err := os.Lstat(filepath.Join(dir, e.Name(), ".git")); err == nil {
			repos[e.Name()] = true
		} else if e.Name() != ".git" && !builtIn.LeavesOut(e.Name()) {
			plain = append(plain, e.Name())
		}
	}
	return env, repos, plain
}
