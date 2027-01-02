package values

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// API is the part of the router that a computer needs (routerapi.Client).
type API interface {
	Values(ctx context.Context) (contract.ValuesView, error)
	PutValuesFile(ctx context.Context, req contract.PutValuesFileRequest) (contract.PutValuesFileResponse, error)
	// ForgetValues deletes what the router knows of a project's files, or with a name of that one (values.md §4.6).
	ForgetValues(ctx context.Context, spaceID, root, name string) error
	// ForgetValuesAll deletes also the copies for the recovery code, for the person's own command alone (values.md §12.1).
	ForgetValuesAll(ctx context.Context, spaceID, root string) error
	// MyValues and MyValuesCopy are what the owner's other computers sealed for this one, and HaveValues says which files are on
	// its disk (values.md §10).
	MyValues(ctx context.Context, lists map[string][]string) (contract.MyValuesResponse, error)
	MyValuesCopy(ctx context.Context, f contract.ValuesFileRef) (contract.MyValuesCopy, error)
	HaveValues(ctx context.Context, req contract.ValuesHaveRequest) error
	// RecoveryValues are the copies that only the recovery code opens, those behind the cursor after (values.md §12.3).
	RecoveryValues(ctx context.Context, after string) (contract.RecoveryCopies, error)
}

// Computer seals the environment files of this computer's projects for the machines of the signed list that may have them and
// for the recovery code, and takes what the other computers of the list sealed for it (values.md §12). What the router says
// only orders the asking. One goroutine at a time uses it, but for Learn and Unused; other processes on the same Dir are kept
// out by locks.
type Computer struct {
	API API
	// Dir is ~/.lunafold: state/values.json holds what was sent or seen, state/values-here.json what came.
	Dir string
	// DeploymentID and DeviceID are this computer's hub and its own id there.
	DeploymentID string
	DeviceID     string
	Now          func() time.Time
	// Book is the signed list of machines and this computer's own key (values.md §12).
	Book Book
	// Secrets takes the values that stay out of chats (values.md §6.7), all of them each time there is a new one.
	Secrets func([]string)
	// Typed: every conversation goes to all of the owner's computers (config.md §3), so what stays out of them is looked for
	// further: a link counts as the file that it leads to. What goes to a server stays the same.
	Typed bool

	// ready says for SendAll whether the file at a path of this disk may go out as it was read, or with nil whether it left
	// the project for good; nil: each may.
	ready func(file string, read *envfile.Found) bool
	// unused are the files whose copy for this computer did not check out. NewWatch makes it, for the goroutine of the status.
	unused *unused
	// waits say whether Take can go on with a file: the file sync had not brought its place yet.
	waits []func() bool
	// again: something failed in Take that may work the next time.
	again bool
	// due is when a look has to come by itself, 0 for never: a project that is gone is forgotten a day later.
	due int64
	// met are the environment files of each space as the file sync has them (Watch.Met), nil before its first look.
	met atomic.Pointer[map[string][]string]
	// own are the places that keep their files for themselves, as the last look knew them (look.known). nil before one.
	own atomic.Pointer[map[contract.ValuesProject]bool]
	// secrets are the values that stay out of chats. NewWatch makes it, for the goroutines that call Learn beside a look.
	secrets *readHere
}

// readHere is what this process read of the environment files.
type readHere struct {
	mu       sync.Mutex
	values   map[string]bool                 // and whether Secrets has them
	projects map[contract.ValuesProject]bool // while Typed also those that a rule file leaves out
	files    map[string]stamp                // the files as they were read last
	folders  map[string]listing              // the folders as learnIn listed them last
	work     map[string]contract.LocalSpace  // the folders that LearnHere was given
}

func (c *Computer) readHere() *readHere {
	if c.secrets == nil {
		c.secrets = &readHere{values: map[string]bool{}, projects: map[contract.ValuesProject]bool{}, files: map[string]stamp{},
			folders: map[string]listing{}, work: map[string]contract.LocalSpace{}}
	}
	return c.secrets
}

// Report says what Send did: names of files and machines, and counts, never a value.
type Report struct {
	Project contract.ValuesProject
	// Machines are the servers of the list, and Computers the other computers.
	Machines, Computers []MachineReport
	Files               []FileReport
	Left                []envfile.Left
	// Names are the environment files that were found to be sent, also those that wait or that the router did not take.
	Names []string
	// inner are the repositories inside it, and git: it is one itself.
	inner []string
	git   bool
	// Cut: the project has more files and folders than were looked at.
	Cut bool
	// Err is why the project could not be looked at. Only SendAll sets it, and goes on with the others.
	Err error `json:"-"`
}

// MachineReport is a machine of the list. This computer seals for one that may have the project's values.
type MachineReport struct {
	DeviceID, Name string
	May            bool
}

// FileReport is one environment file: how many values it has, and the outcome for each machine by its device id.
type FileReport struct {
	Name     string
	Values   int
	Outcomes map[string]Outcome
	// Ahead is how far the clock of the computer that sent the last copy is ahead of this one, when that is why one was refused.
	Ahead time.Duration
}

// refused reports whether the router took a copy of it for one of the machines just now.
func (f FileReport) refused() bool {
	return slices.Contains(slices.Collect(maps.Values(f.Outcomes)), Refused)
}

// Outcome is what became of a file for one machine.
type Outcome string

const (
	// Sent: the router has a new copy.
	Sent Outcome = "sent"
	// Same: the router has this computer's copy already.
	Same Outcome = "same"
	// Other: the router has a copy of another computer, and the file here was not edited later than that.
	Other Outcome = "other"
	// Held: the copy for the recovery code has a text that this computer does not have, and it stays until the person has it.
	Held Outcome = "held"
	// Refused: another copy came first twice, or the router's list is another one just now.
	Refused Outcome = "refused"
	// There: that computer has the file already (values.md §10.2).
	There Outcome = "there"
)

const (
	// WhyInner is why a file is left out that belongs to a project inside this one: it was sent under that one before, or
	// the router lists that one (values.md §4.4).
	WhyInner = envfile.WhyInner
	// WhyWriting: the file is empty, or changed just now (values.md §4.5). Only SendAll says it.
	WhyWriting = "writing"
	// WhyEmpty: no name in it has a value.
	WhyEmpty = "empty"
	// WhyPast: the file is of the project that was at this place before (values.md §10.5).
	WhyPast = "past"
)

// ErrOldHub: the router is from before environment values.
var ErrOldHub = errors.New("your hub is older than this Lunafold and cannot take environment values: update it")

// Send finds the environment files of the folder's project, a path in the space, and seals each for every machine that may have
// them (values.md §4, §12.2). The later edit wins, and a copy that this computer has not seen is never replaced.
func (c *Computer) Send(ctx context.Context, space contract.LocalSpace, folder string) (Report, error) {
	l, err := c.look(ctx)
	if err != nil {
		return Report{}, err
	}
	defer l.release()
	c.own.Store(new(l.knownHere()))
	p, err := c.find(ctx, space, folder, true)
	if err != nil {
		return p.Report, err
	}
	if space.Outside(folder) || space.Outside(p.Project.Root) {
		return Report{Project: p.Project}, errKept()
	}
	l.note(p)
	if err := l.ask(ctx); err != nil {
		return p.Report, errors.Join(err, l.save())
	}
	err = l.send(ctx, space, &p, nil)
	return p.Report, errors.Join(err, l.have(ctx, []project{p}), l.save())
}

// SendAll does the same for the projects that the router lists and for the folders without git that hold an environment file, as far as
// they are on this computer, with one question to the router for all of them, and lets the router forget what this computer sent of a
// project that is gone (values.md §4.5, §4.6). It leaves out a file that is being written. One project that fails does not keep the
// others: the reports are of all that were looked at, also with an error of the router.
func (c *Computer) SendAll(ctx context.Context, projects []contract.Project, spaces []contract.LocalSpace) ([]Report, error) {
	l, err := c.look(ctx)
	if err != nil {
		return nil, err
	}
	defer l.release()
	own := l.knownHere()
	found, inside := c.findEach(ctx, projects, spaces, own)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	l.note(found...)
	reports := func() (out []Report) {
		for _, p := range found {
			out = append(out, p.Report)
		}
		return out
	}
	if len(l.seen.Files) == 0 && len(l.seen.Projects) == 0 && !slices.ContainsFunc(found, func(p project) bool { return len(p.Left) > 0 }) {
		return reports(), l.save() // nobody has to hear of a computer without environment files
	}
	if err := l.ask(ctx); err != nil {
		return reports(), errors.Join(err, l.save())
	}
	// Another computer can have begun a place here, and the owner can have ended one (Forget): then other files go with it.
	now, other := l.known(l.view), false
	for at := range now {
		other = other || !own[at] && !slices.Contains(inside, at) && isHere(spaces, at)
	}
	for at := range own {
		other = other || !now[at] && slices.Contains(inside, at)
	}
	if c.own.Store(&now); other {
		if found, inside = c.findEach(ctx, projects, spaces, now); ctx.Err() != nil {
			return nil, ctx.Err()
		}
		l.note(found...)
	}
	l.seen.Files = slices.DeleteFunc(l.seen.Files, func(s seenFile) bool { // noted for a place that is none any more: the file waits under its own
		return !slices.Contains(inside, s.ValuesProject) && slices.ContainsFunc(found, func(p project) bool {
			return p.Project.SpaceID == s.SpaceID && slices.ContainsFunc(p.Names, func(n string) bool { return path.Join(p.Project.Root, n) == path.Join(s.Root, s.Name) })
		})
	})
	var failed error
	stop := l.forgetGone(ctx, projects, spaces)
	for i := range found {
		if stop != nil {
			break
		}
		// Saved after each project: a stop in between costs at most one more copy of a file.
		stop = errors.Join(l.send(ctx, found[i].space, &found[i], inside), l.save())
		if only(stop) {
			failed, stop = errors.Join(failed, stop), nil
		}
	}
	if stop == nil {
		failed = errors.Join(failed, l.have(ctx, found))
	}
	return reports(), errors.Join(stop, failed, l.save())
}

// only reports whether an answer of the router is about the one file: the others can go on.
func only(err error) bool {
	switch contract.CodeOf(err) {
	case contract.CodeTooLarge, contract.CodeNotFound, contract.CodeInvalidRequest, contract.CodeInvalidPath:
		return true
	}
	return false
}

// project is a project in a space of this computer, with the texts of its files.
type project struct {
	Report
	space contract.LocalSpace
	found []envfile.Found
}

// find looks through the project of a folder; want false: only for which one that is.
func (c *Computer) find(ctx context.Context, space contract.LocalSpace, folder string, want bool) (project, error) {
	dir, err := os.OpenRoot(space.Path)
	if err != nil {
		return project{}, err
	}
	defer dir.Close()
	root, err := envfile.ProjectRoot(dir, folder)
	p := project{Report: Report{Project: contract.ValuesProject{SpaceID: space.SpaceID, Root: root}}, space: space}
	if err != nil || !want {
		return p, err
	}
	return c.findAt(ctx, space, root)
}

// findAt looks through the folder at root, also when it is no project of its own any more.
func (c *Computer) findAt(ctx context.Context, space contract.LocalSpace, root string) (project, error) {
	p := project{Report: Report{Project: contract.ValuesProject{SpaceID: space.SpaceID, Root: root}}, space: space}
	dir, err := os.OpenRoot(space.Path)
	if err != nil {
		return p, err
	}
	defer dir.Close()
	if is, err := envfile.Synced(dir, root); err == nil {
		p.Project.Root = is // as the disk spells it
	}
	_, err = dir.Lstat(path.Join(root, ".git"))
	p.git = err == nil
	know := envfile.Look{}
	if own := c.own.Load(); own != nil {
		know.Inner = func(folder string) bool { return (*own)[contract.ValuesProject{SpaceID: space.SpaceID, Root: folder}] }
	}
	if met := c.met.Load(); met != nil {
		know.Met = (*met)[space.SpaceID]
	}
	p.found, p.Left, p.inner, p.Cut, err = envfile.Find(ctx, dir, root, know)
	for _, f := range p.found {
		c.keep(onDisk(space, contract.ValuesFileRef{ValuesProject: p.Project, Name: f.Name}), f.Stat, f.Text)
	}
	p.leaveOut(space)
	past := c.cameHere()
	p.found = slices.DeleteFunc(p.found, func(f envfile.Found) bool {
		ref := contract.ValuesFileRef{ValuesProject: p.Project, Name: f.Name}
		if past.of(ref).Past == sumOf(f.Text) {
			p.Left = append(p.Left, envfile.Left{Name: f.Name, Why: WhyPast})
			return true
		}
		p.Names = append(p.Names, f.Name)
		if len(f.Names) == 0 { // a stub or a comment: it says nothing, and takes nothing from the copies that have values
			p.Left = append(p.Left, envfile.Left{Name: f.Name, Why: WhyEmpty})
		}
		return len(f.Names) == 0
	})
	for _, l := range p.Left {
		if l.Why == envfile.WhyLink {
			c.read(onDisk(space, contract.ValuesFileRef{ValuesProject: p.Project, Name: l.Name}))
		}
	}
	if own := c.readHere(); err == nil || c.Typed && errors.Is(err, envfile.ErrLeftOut) {
		own.mu.Lock()
		own.projects[p.Project] = true
		own.mu.Unlock()
	}
	return p, err
}

// ProjectOf is the project that a folder of this computer belongs to.
func (c *Computer) ProjectOf(ctx context.Context, space contract.LocalSpace, folder string) (contract.ValuesProject, error) {
	p, err := c.find(ctx, space, folder, false)
	return p.Project, err
}

// Learn takes the values of the project that folder, a path in the space, is in into the list that stays out of chats, once
// for each project. The router lists a new project, and SendAll reads its files, only when all of it is stored: its first
// conversation goes up long before. It asks nobody, and any goroutine may call it.
func (c *Computer) Learn(ctx context.Context, space contract.LocalSpace, folder string) error {
	p, err := c.find(ctx, space, folder, false)
	own := c.readHere()
	own.mu.Lock()
	known := own.projects[p.Project]
	own.mu.Unlock()
	if err != nil || known {
		return err
	}
	_, err = c.find(ctx, space, folder, true)
	c.tell()
	return err
}

// onDisk is where an environment file lies on this computer, or would: with each name as the disk has it. Linux and Windows do not open
// one in the other form of Unicode, and can have a folder in both: then it is the one in which the rest of the path is.
func onDisk(space contract.LocalSpace, f contract.ValuesFileRef) string {
	p, _ := spelled(space.Path, strings.Split(path.Join(f.Root, f.Name), "/"))
	return p
}

func spelled(at string, names []string) (p string, there bool) {
	p = filepath.Join(at, filepath.Join(names...))
	if _, err := os.Lstat(p); err == nil {
		return p, true
	}
	list, _ := os.ReadDir(at)
	for _, e := range list {
		if norm.NFC.String(e.Name()) != names[0] {
			continue
		}
		in := filepath.Join(at, e.Name())
		if len(names) == 1 {
			return in, true
		}
		q, all := spelled(in, names[1:])
		if all {
			return q, true
		}
		if _, err := os.Lstat(filepath.Join(at, names[0])); err != nil || e.Name() == names[0] { // the form of the router's own name goes first
			p = q
		}
	}
	return p, false
}

// known are the places that keep their environment files for themselves, whatever begins around them: those that something was sent from,
// here or on another computer as the router's view says it (values.md §4.4).
func (l *look) known(view contract.ValuesView) map[contract.ValuesProject]bool {
	all := map[contract.ValuesProject]bool{}
	for _, at := range l.seen.Projects {
		all[at] = true
	}
	for _, f := range view.Files {
		all[f.ValuesProject] = true
	}
	return all
}

// knownHere is that before the router was asked: with the places that it had the last time, or that something came to.
func (l *look) knownHere() map[contract.ValuesProject]bool {
	all := l.known(contract.ValuesView{})
	if last := l.c.own.Load(); last != nil {
		maps.Copy(all, *last)
		return all
	}
	for _, f := range l.c.cameHere().Files {
		all[f.ValuesProject] = true
	}
	return all
}

// isHere reports whether a place is a folder of this disk.
func isHere(spaces []contract.LocalSpace, at contract.ValuesProject) bool {
	i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == at.SpaceID })
	if i < 0 {
		return false
	}
	p, is := spelled(spaces[i].Path, strings.Split(cmp.Or(at.Root, "."), "/"))
	st, err := os.Lstat(p)
	return is && err == nil && st.IsDir()
}

// findEach looks through the projects of the router's list and the places of own (findAll), and then through the folders of the files that
// the file sync met and none of these has: a folder without git, where nobody worked yet, is in no list, and its values go all the same
// (values.md §4.5). inside are the folders that were looked at, and none of them gives its files to the one around it.
func (c *Computer) findEach(ctx context.Context, projects []contract.Project, spaces []contract.LocalSpace, own map[contract.ValuesProject]bool) (found []project, inside []contract.ValuesProject) {
	c.own.Store(&own)
	places := slices.SortedFunc(maps.Keys(own), func(a, b contract.ValuesProject) int {
		return cmp.Or(strings.Compare(a.SpaceID, b.SpaceID), strings.Compare(a.Root, b.Root))
	})
	listed := map[contract.ValuesProject]bool{} // and whether it is there
	for _, p := range projects {
		listed[contract.ValuesProject{SpaceID: p.SpaceID, Root: p.Root}] = p.State == contract.ProjectPresent
	}
	all := slices.Clone(projects)
	for _, at := range places {
		if _, is := listed[at]; !is {
			all = append(all, contract.Project{SpaceID: at.SpaceID, Root: at.Root, Kind: contract.ProjectFolder, State: contract.ProjectPresent})
		}
	}
	found, inside = c.findAll(ctx, all, spaces)
	add := func(space contract.LocalSpace, root string) (p project, ok bool) {
		p, err := c.findAt(ctx, space, root)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, envfile.ErrLeftOut) || slices.Contains(inside, p.Project) || space.Outside(p.Project.Root) {
			return p, false
		}
		p.Err = err
		c.keepBack(&p)
		found, inside = append(found, p), append(inside, p.Project)
		return p, true
	}
	for _, space := range spaces {
		for _, at := range places { // in a repository that began around it
			if there, is := listed[at]; at.SpaceID == space.SpaceID && (there || !is) && !slices.Contains(inside, at) && ctx.Err() == nil {
				add(space, at.Root)
			}
		}
		met := c.met.Load()
		if met == nil || len((*met)[space.SpaceID]) == 0 {
			continue
		}
		has, private, upper := map[string]bool{}, space.Look(), map[string]bool{}
		note := func(p project) {
			for _, name := range p.Names {
				has[path.Join(p.Project.Root, name)] = true
			}
			for _, f := range p.Left {
				has[path.Join(p.Project.Root, f.Name)] = true
			}
		}
		for _, p := range found {
			if p.Project.SpaceID == space.SpaceID {
				note(p)
			}
		}
		for _, file := range (*met)[space.SpaceID] {
			if ctx.Err() != nil {
				return found, inside
			}
			if has[file] || private(file, false) != contract.KeepNone {
				continue
			}
			at := contract.ValuesProject{SpaceID: space.SpaceID, Root: goesWith(space, file, func(root string) bool {
				return own[contract.ValuesProject{SpaceID: space.SpaceID, Root: root}]
			}, func(root string) bool { return listed[contract.ValuesProject{SpaceID: space.SpaceID, Root: root}] }, upper)}
			if slices.Contains(inside, at) {
				continue // that one leaves it out
			}
			if p, ok := add(space, at.Root); ok {
				note(p)
			}
		}
	}
	// A folder without git with more files than one project can have: each further one goes with its own folder.
	for i := 0; i < len(found); i++ {
		for j, f := range found[i].Left {
			root, dir := found[i].Project.Root, path.Dir(f.Name)
			if found[i].git || f.Why != envfile.WhyTooMany || dir == "." || ctx.Err() != nil {
				continue
			}
			at := path.Join(root, dir)
			if !slices.ContainsFunc(inside, func(o contract.ValuesProject) bool {
				return o.SpaceID == found[i].Project.SpaceID && len(o.Root) > len(root) && strings.HasPrefix(at+"/", o.Root+"/")
			}) {
				add(found[i].space, at)
			}
			found[i].Left[j].Why = WhyInner
		}
	}
	return found, inside
}

// goesWith is the folder that an environment file of the space goes with (values.md §4.5): the closest repository or place of own at or
// above it, else the closest folder of the router's list, else the upper folder that holds a file of its own. A command that runs in
// that one then needs one yes, also for values that lie further down. upper keeps what was found out about a folder.
func goesWith(space contract.LocalSpace, file string, own, listed func(root string) bool, upper map[string]bool) string {
	dir := parent(file)
	for at := dir; ; at = parent(at) {
		if own(at) && (at != "" || dir == "") {
			return at
		}
		if _, err := os.Lstat(filepath.Join(onDisk(space, contract.ValuesFileRef{Name: at}), ".git")); err == nil {
			return at
		}
		if at == "" {
			break
		}
	}
	for at := dir; at != ""; at = parent(at) {
		if listed(at) {
			return at
		}
	}
	for i := 0; i < len(dir); i++ {
		if at := dir[:i]; dir[i] == '/' && holdsFile(space, at, upper) {
			return at
		}
	}
	return dir
}

// holdsFile reports whether a file of its own lies right in a folder: none that a system or an editor leaves there, and no hidden one
// but an environment file.
func holdsFile(space contract.LocalSpace, folder string, upper map[string]bool) bool {
	is, known := upper[folder]
	if !known {
		list, _ := os.ReadDir(onDisk(space, contract.ValuesFileRef{Name: folder}))
		is = slices.ContainsFunc(list, func(e fs.DirEntry) bool {
			return e.Type().IsRegular() && !lfsync.BuiltIn(e.Name()) && (!strings.HasPrefix(e.Name(), ".") || contract.IsValuesFile(e.Name()))
		})
		upper[folder] = is
	}
	return is
}

// findAll looks through the projects of the router's list, however long ago one was used: its next session can start on a
// server. A repository inside one of them is a project too, however deep and also when the router does not list it, as a
// submodule. roots are those that are on this disk: none of them gives its files to the one around it.
func (c *Computer) findAll(ctx context.Context, projects []contract.Project, spaces []contract.LocalSpace) (all []project, roots []contract.ValuesProject) {
	done := map[contract.ValuesProject]bool{}
	for projects = slices.Clone(projects); len(projects) > 0 && ctx.Err() == nil; projects = projects[1:] {
		p := projects[0]
		i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == p.SpaceID })
		if i < 0 || p.State != contract.ProjectPresent {
			continue
		}
		got, err := c.find(ctx, spaces[i], p.Root, false)
		if err == nil {
			roots = append(roots, got.Project)
			if done[got.Project] { // twice: a folder of a repository that is in the list too
				continue
			}
			got, err = c.find(ctx, spaces[i], p.Root, true)
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, envfile.ErrLeftOut) { // not on this computer, or on no machine
			continue
		}
		if got.Err = err; err != nil {
			got.Project = contract.ValuesProject{SpaceID: p.SpaceID, Root: p.Root}
		}
		if spaces[i].Outside(got.Project.Root) {
			done[got.Project] = true
			continue // it was read all the same: its values stay out of chats
		}
		done[got.Project] = true
		for _, root := range got.inner {
			projects = append(projects, contract.Project{SpaceID: p.SpaceID, Root: root, Kind: contract.ProjectRepository, State: contract.ProjectPresent})
		}
		c.keepBack(&got)
		all = append(all, got)
	}
	return all, roots
}

// keepBack leaves out the files that are being written.
func (c *Computer) keepBack(p *project) {
	p.found = slices.DeleteFunc(p.found, func(f envfile.Found) bool {
		if c.ready == nil || c.ready(onDisk(p.space, contract.ValuesFileRef{ValuesProject: p.Project, Name: f.Name}), &f) {
			return false
		}
		p.Left = append(p.Left, envfile.Left{Name: f.Name, Why: WhyWriting})
		return true
	})
}

// look is one look at the disk and then at the router. It holds the lock on state/values.json from before a file is read
// until that is saved: another process would else send an older text as the newest version.
type look struct {
	c       *Computer
	release func()
	seen    seen
	saved   []byte
	view    contract.ValuesView
	list    contract.MachineList
}

func (c *Computer) look(ctx context.Context) (*look, error) {
	release, err := lock(ctx, filepath.Join(c.Dir, "state", "values.lock"))
	if err != nil {
		return nil, err
	}
	l := &look{c: c, release: release, seen: c.readSeen()}
	l.saved, _ = contract.Marshal(l.seen)
	return l, nil
}

// note remembers which files were found and since when each has its text, and says their values before anything goes to the
// router.
func (l *look) note(found ...project) {
	now := l.c.Now().UnixMilli()
	for _, p := range found {
		for _, name := range p.Names {
			l.seen.file(contract.ValuesFileRef{ValuesProject: p.Project, Name: name})
		}
		for _, f := range p.found {
			l.seen.file(contract.ValuesFileRef{ValuesProject: p.Project, Name: f.Name}).has(f.Text, min(f.Stat.ModTime().UnixMilli(), now), now)
		}
	}
	l.c.tell()
}

// has remembers the text that the file has now, by its SHA-256, and the time at that the file has itself.
func (s *seenFile) has(text []byte, at, now int64) {
	sum := sumOf(text)
	if s.Text != sum || s.Names == nil {
		s.named(text)
	}
	if s.Text != sum {
		s.Waits = s.Comes == nil || s.Comes.Text != sum // what another computer wrote is at the hub
	}
	switch {
	case s.Text == sum:
	case s.Comes != nil && s.Comes.Text == sum: // this computer wrote it itself, and that is no edit (values.md §10.5)
		s.Text, s.Edited, s.Came, s.Newest, s.New, s.Found, s.Comes = sum, s.Comes.Edited, s.Comes.Came, s.Comes.Newest, false, false, nil
	case s.Text == "":
		s.Text, s.Edited, s.New, s.Found = sum, at, true, true
	case at <= s.Edited: // moved here with its old time, or put back: it is the text since now
		s.Text, s.Edited, s.Came, s.Newest, s.Found = sum, now, 0, 0, false
	default:
		s.Text, s.Edited, s.Came, s.Newest, s.Found = sum, at, 0, 0, false
	}
}

// named notes the names of the file's text, and those that were in it before and are no more: only these leave the file on
// another computer (values.md §12.2). A text whose quote never ends says nothing of the names behind it.
func (s *seenFile) named(text []byte) {
	f := envfile.Parse(text)
	if f.Open() {
		return
	}
	all := f.Names()
	s.Out = slices.DeleteFunc(envfile.Listed(slices.Concat(s.Names, s.Out)), func(n string) bool { return slices.Contains(all, n) })
	s.Names = envfile.Listed(all)
}

// edited is when the file got its present text, by this computer's own clock, or by that of the computer it came from; 0 when
// that says nothing (values.md §4.4): it was found for the first time and is younger than what the router has of it from
// another computer, as a new laptop's copy of .env.example.
func (l *look) edited(ref contract.ValuesFileRef) int64 {
	s := l.seen.file(ref)
	if s.Came != 0 {
		return s.Came
	}
	s.Edited = min(s.Edited, l.c.Now().UnixMilli()) // the clock was put back since
	if s.New {
		s.New = false
		own := func(by string) bool { return by == l.c.DeviceID && l.seen.sent(ref) }
		for _, f := range l.view.Files {
			if f.ValuesFileRef == ref && (!own(f.By) && f.At <= s.Edited || slices.ContainsFunc(f.Copies, func(h contract.ValuesCopy) bool {
				return !own(h.By) && h.At <= s.Edited
			})) {
				s.Edited = 0
			}
		}
	}
	return s.Edited
}

// newest is when the newest part of the file's text was written: what a merge brings to others is as new as that (values.md
// §10.5), though the merge has an earlier time itself (expect).
func (l *look) newest(ref contract.ValuesFileRef) int64 {
	return max(l.edited(ref), l.seen.file(ref).Newest)
}

// ask gets what the router has. Which machines there are only the signed list says.
func (l *look) ask(ctx context.Context) (err error) {
	c := l.c
	if c.Book == nil || c.DeviceID == "" || c.Book.Me() != c.DeviceID {
		return ErrNoList
	}
	if l.view, err = c.view(ctx); contract.IsCode(err, contract.CodeNotFound) {
		return ErrOldHub
	}
	l.list = c.Book.List()
	return err
}

// view is what the router has. What a removed computer sent counts as nothing: its names, and its copies, which nobody takes
// any more. One that has the file sends its own (values.md §4.4, §12.6). A copy for the recovery code can be the only one there is:
// Was says that a removed computer made it, and of no other one.
func (c *Computer) view(ctx context.Context) (contract.ValuesView, error) {
	view, err := c.API.Values(ctx)
	computer := func(id string) bool { m, ok := onList(c.Book, id); return ok && m.Kind == contract.KindComputer }
	for i, f := range view.Files {
		if !computer(f.By) {
			view.Files[i].Names = nil
		}
		for j, h := range f.Copies {
			is := &view.Files[i].Copies[j]
			if computer(h.Was) {
				is.Was = ""
			}
			switch {
			case computer(h.By):
			case h.To == contract.ToRecovery: // the code still opens it, on the computer that has to say so
				is.Was = cmp.Or(is.Was, h.By)
			default:
				is.SealKey = nil
			}
		}
	}
	return view, err
}

// send seals what was found of a project in space. inside are the projects that keep their files for themselves.
func (l *look) send(ctx context.Context, space contract.LocalSpace, p *project, inside []contract.ValuesProject) error {
	known := []contract.Device{{DeviceID: contract.ToRecovery, SealKey: l.list.Recovery.Seal}}
	for _, m := range l.list.Machines {
		if m.ID == l.c.DeviceID {
			continue
		}
		is := MachineReport{m.ID, m.Name, may(m, p.Project)}
		if m.Kind == contract.KindComputer {
			p.Computers = append(p.Computers, is)
		} else {
			p.Machines = append(p.Machines, is)
		}
		if is.May {
			known = append(known, contract.Device{DeviceID: m.ID, Name: m.Name, SealKey: m.Seal})
		}
	}
	failed := l.gone(ctx, space, p)
	if failed != nil && !only(failed) {
		return failed
	}
	opened, err := l.c.readRecovered()
	if err != nil {
		return err
	}
	for _, f := range p.found {
		ref := contract.ValuesFileRef{ValuesProject: p.Project, Name: f.Name}
		if l.seen.inner(ref, l.view, inside) {
			p.Left = append(p.Left, envfile.Left{Name: f.Name, Why: WhyInner})
			l.seen.file(ref).Waits = false
			continue
		}
		if !slices.Contains(l.seen.Projects, p.Project) {
			l.seen.Projects = append(l.seen.Projects, p.Project)
		}
		count, to := len(f.Names), known
		if _, ok := Beside(f.Name); ok { // for the code alone. Its names would have servers wait for it
			f.Names, to = nil, known[:1]
		}
		if slices.ContainsFunc(opened, func(r recovered) bool { return r.ValuesFileRef == ref }) {
			to = to[1:] // what the code opened comes into its place first: then both texts are on this disk
		}
		out, ahead, err := l.c.sendFile(ctx, space, &l.seen, l.view, ref, f, l.edited(ref), to)
		if err != nil {
			if failed = errors.Join(failed, err); !only(err) {
				return err
			}
			continue
		}
		if out == nil {
			continue
		}
		is := FileReport{Name: f.Name, Values: count, Outcomes: out, Ahead: ahead}
		l.seen.file(ref).Waits = is.refused()
		p.Files = append(p.Files, is)
	}
	return failed
}

// gone takes back the names of the files that this computer sent, and that are gone from the project or left out by now
// (values.md §4.4): nobody is asked for them any more, and no start waits for them. What a machine has stays there. It also
// says which files are here and are not sent, so that nobody counts them as brought (§10.6).
func (l *look) gone(ctx context.Context, space contract.LocalSpace, p *project) (failed error) {
	if p.Err != nil || p.Cut {
		return nil // not looked through
	}
	say := func(name, left string) error {
		ref, now := contract.ValuesFileRef{ValuesProject: p.Project, Name: name}, l.c.Now().UnixMilli()
		if outside([]contract.LocalSpace{space}, ref) {
			return nil // it is private since the look read it
		}
		_, err := l.c.API.PutValuesFile(ctx, contract.PutValuesFileRequest{ValuesFileRef: ref,
			Names: []string{}, Copies: []contract.SealedCopy{}, Edited: &now, Left: left})
		failed = errors.Join(failed, err)
		return err
	}
	stays := func(name string) string {
		i := slices.IndexFunc(p.Left, func(f envfile.Left) bool { return f.Name == name })
		if i < 0 || !l.counted() || !stands(p.Left[i].Why) {
			return ""
		}
		return p.Left[i].Why
	}
	l.seen.Files = slices.DeleteFunc(l.seen.Files, func(s seenFile) bool {
		if s.ValuesProject != p.Project || slices.Contains(p.Names, s.Name) || outside([]contract.LocalSpace{space}, s.ValuesFileRef) {
			return false
		}
		i := slices.IndexFunc(p.Left, func(l envfile.Left) bool { return l.Name == s.Name })
		if i < 0 && l.c.ready != nil && !l.c.ready(onDisk(space, s.ValuesFileRef), nil) {
			p.Names = append(p.Names, s.Name) // it may only be on its way: the next look sees it
			return false
		}
		if i >= 0 && p.Left[i].Why == envfile.WhyUnreadable {
			return false
		}
		if f := fileOf(l.view, s.ValuesFileRef); f.By == l.c.DeviceID && len(f.Names) > 0 || onOf(f, l.c.DeviceID) != nil {
			return say(s.Name, stays(s.Name)) == nil
		}
		return true
	})
	for _, f := range p.Left {
		ref := contract.ValuesFileRef{ValuesProject: p.Project, Name: f.Name}
		_, ok := placeIn([]contract.LocalSpace{space}, ref) // no other computer can have a file of such a name
		if v, why := fileOf(l.view, ref), stays(f.Name); ok && why != "" && len(v.Names) == 0 && v.Left == "" {
			_ = say(f.Name, why)
		}
	}
	for _, v := range l.view.Files {
		if v.ValuesProject == p.Project && v.By == l.c.DeviceID && v.Left != "" && stays(v.Name) == "" && !slices.Contains(p.Names, v.Name) &&
			!outside([]contract.LocalSpace{space}, v.ValuesFileRef) {
			_ = say(v.Name, "")
		}
	}
	return failed
}

// stands reports whether a file that is left out for this reason is one that stays here for good.
func stands(why string) bool {
	return why != WhyWriting && why != WhyPast && why != WhyEmpty && why != WhyInner
}

// counted reports whether the router says what each of the owner's computers has (values.md §10.6), which an older one does
// not.
func (l *look) counted() bool {
	return slices.ContainsFunc(l.view.Computers, func(v contract.ValuesComputer) bool { return v.DeviceID == l.c.DeviceID })
}

// fileOf is what the router has of a file; nothing: no names.
func fileOf(view contract.ValuesView, ref contract.ValuesFileRef) contract.ValuesFile {
	if i := slices.IndexFunc(view.Files, func(v contract.ValuesFile) bool { return v.ValuesFileRef == ref }); i >= 0 {
		return view.Files[i]
	}
	return contract.ValuesFile{ValuesFileRef: ref}
}

// onOf is what a computer said of a file that it has; nil: nothing.
func onOf(f contract.ValuesFile, id string) *contract.ValuesOn {
	if i := slices.IndexFunc(f.On, func(o contract.ValuesOn) bool { return o.DeviceID == id }); i >= 0 {
		return &f.On[i]
	}
	return nil
}

// forgetGone lets the router forget the files that this computer sent of a project that is gone for a day (values.md §4.6):
// the router lists none there any more, and the space's folder is on this disk without it. A disk that is not plugged in, or
// a list that comes late, has never both.
func (l *look) forgetGone(ctx context.Context, projects []contract.Project, spaces []contract.LocalSpace) error {
	now, before := l.c.Now().UnixMilli(), l.seen.Gone
	l.seen.Gone, l.c.due = nil, 0
	for _, f := range l.view.Files {
		i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == f.SpaceID })
		if f.By != l.c.DeviceID || i < 0 || slices.ContainsFunc(projects, func(p contract.Project) bool {
			return p.SpaceID == f.SpaceID && p.Root == f.Root && p.State == contract.ProjectPresent
		}) || outside(spaces, f.ValuesFileRef) {
			continue
		}
		dir, err := os.OpenRoot(spaces[i].Path)
		if err != nil {
			continue
		}
		_, err = dir.Lstat(cmp.Or(f.Root, "."))
		dir.Close()
		if !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		g := goneProject{f.ValuesProject, now}
		if i := slices.IndexFunc(before, func(o goneProject) bool { return o.ValuesProject == f.ValuesProject }); i >= 0 {
			g = before[i]
		}
		if due := g.Since + contract.ValuesForgetAfterMs; now < due {
			if !slices.Contains(l.seen.Gone, g) {
				l.seen.Gone = append(l.seen.Gone, g)
			}
			l.c.due = min(cmp.Or(l.c.due, due), due)
			continue
		}
		if err := l.c.API.ForgetValues(ctx, f.SpaceID, f.Root, f.Name); cannotForget(err) {
			return nil // a router that cannot forget yet
		} else if err != nil {
			return err
		}
		l.seen.Files = slices.DeleteFunc(l.seen.Files, func(s seenFile) bool { return s.ValuesFileRef == f.ValuesFileRef })
	}
	return nil
}

// Forget lets the router forget the files of exactly this project, and this computer send them with the project around it
// (values.md §4.6).
func (c *Computer) Forget(ctx context.Context, p contract.ValuesProject) error {
	l, err := c.look(ctx)
	if err != nil {
		return err
	}
	defer l.release()
	if err := c.API.ForgetValuesAll(ctx, p.SpaceID, p.Root); cannotForget(err) {
		return ErrOldHub
	} else if err != nil {
		return err
	}
	l.seen.Projects = slices.DeleteFunc(l.seen.Projects, func(o contract.ValuesProject) bool { return o == p })
	for i, s := range l.seen.Copies {
		if s.ValuesProject == p {
			l.seen.Copies[i].Text = "" // the version stays: a machine takes only what is above it
		}
	}
	l.seen.Files = slices.DeleteFunc(l.seen.Files, func(s seenFile) bool { return s.ValuesProject == p })
	if last := c.own.Load(); last != nil {
		own := maps.Clone(*last)
		delete(own, p)
		c.own.Store(&own)
	}
	return l.save()
}

// cannotForget tells a router from before that route: one that knows its path for PUT alone answers 405.
func cannotForget(err error) bool {
	return contract.IsCode(err, contract.CodeNotFound) || contract.IsCode(err, contract.CodeMethodNotAllowed)
}

// Known reads the values of the files found last, without the router, so that they stay out of chats from the start on.
func (c *Computer) Known(spaces []contract.LocalSpace) {
	for _, f := range c.readSeen().Files {
		for _, s := range spaces {
			if s.SpaceID == f.SpaceID {
				c.read(onDisk(s, f.ValuesFileRef))
			}
		}
	}
	c.tell()
}

// read keeps the values of one file out of chats. sum is that of its text, "" without one.
func (c *Computer) read(file string) (sum string) {
	if text, st := c.text(file, c.Typed); st != nil {
		return sumOf(text)
	}
	return ""
}

// text is what an environment file has now, whose values stay out of chats. st is nil without one, or when it is too large.
// links: also of one behind a link.
func (c *Computer) text(file string, links bool) (text []byte, st fs.FileInfo) {
	if !readable(file, links, nil) { // a pipe is not even opened: its other end would hear of it
		return nil, nil
	}
	f, err := ownfile.Open(file, syscall.O_NONBLOCK) // an editor may save it meanwhile
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, nil
	}
	if text, err = io.ReadAll(io.LimitReader(f, contract.ValueFileMaxBytes+1)); err != nil || len(text) > contract.ValueFileMaxBytes {
		return nil, nil
	}
	c.keep(file, st, text)
	return text, st
}

// readable reports whether file is one that counts, with links also one behind a link, and with last none that is as it was then.
func readable(file string, links bool, last *stamp) bool {
	look := os.Lstat
	if links {
		look = os.Stat
	}
	st, err := look(file)
	return err == nil && st.Mode().IsRegular() && st.Size() <= contract.ValueFileMaxBytes && (last == nil || stampIn(st) != *last)
}

// readAgain reads file unless it is as it was when it was read last.
func (c *Computer) readAgain(file string) {
	own := c.readHere()
	own.mu.Lock()
	last := own.files[file]
	own.mu.Unlock()
	if readable(file, c.Typed, &last) {
		c.read(file)
	}
}

func sumOf(text []byte) string {
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

// keep takes the values of a file's text, and st, which is from right before it was read.
func (c *Computer) keep(file string, st fs.FileInfo, text []byte) {
	own := c.readHere()
	own.mu.Lock()
	if own.files[file] = stampIn(st); own.files[file].young() {
		own.files[file] = stamp{} // something newer can have the same time
	}
	own.mu.Unlock()
	c.keepOut(envfile.SecretValues(file, text)...)
}

// keepOut takes values into the list that stays out of chats, and tell says it when it is another one.
func (c *Computer) keepOut(values ...string) {
	own := c.readHere()
	own.mu.Lock()
	defer own.mu.Unlock()
	for _, v := range values {
		if _, known := own.values[v]; !known {
			own.values[v] = false // not told yet
		}
	}
}

func (c *Computer) tell() {
	own := c.readHere()
	own.mu.Lock()
	defer own.mu.Unlock()
	fresh := false
	for v, told := range own.values {
		own.values[v], fresh = true, fresh || !told
	}
	if fresh && c.Secrets != nil {
		c.Secrets(slices.Sorted(maps.Keys(own.values)))
	}
}

// lock keeps every other process out until release. The file it is about is replaced whole, so the lock is one beside it.
func lock(ctx context.Context, file string) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := flock(f)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
			select {
			case <-time.After(contract.ValuesLockPollMs * time.Millisecond):
				continue
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		f.Close()
		return nil, err
	}
}

// sendFile decides for each machine whether its copy is sent (the table of values.md §4.4), and once more for those where
// another copy came first. edited is when the file got this text here. No outcomes: its folder became private meanwhile, and nothing of
// it goes any more.
func (c *Computer) sendFile(ctx context.Context, space contract.LocalSpace, s *seen, view contract.ValuesView, ref contract.ValuesFileRef, f envfile.Found, edited int64, machines []contract.Device) (out map[string]Outcome, ahead time.Duration, err error) {
	text, names := sumOf(f.Text), envfile.Listed(f.Names)
	out = map[string]Outcome{}
	came := c.cameHere().of(ref)
	taken := counts(c.Book, came.Taken, came.Far, came.By)
	hidden := map[string]int64{} // versions that only a stale answer tells: of a file that was forgotten (values.md §4.6)
	for again := false; ; again = true {
		file := fileOf(view, ref) // what the router has of it
		// The router counts what each of the owner's computers has (values.md §10.6). So it hears of a later edit, and of names in
		// the file here that it does not know, also when nothing is sealed.
		is := s.file(ref)
		if is.Later = ""; file.Edited != nil && len(file.Names) > 0 && file.By != c.DeviceID && *file.Edited > max(edited, is.Newest)+contract.ValuesLookIntervalMs {
			is.Later = file.By
		}
		later := file.Edited != nil && edited > *file.Edited+contract.ValuesLookIntervalMs
		fresh := !within(names, file.Names)
		if onOf(file, c.DeviceID) != nil {
			fresh = s.file(ref).Told != told(names)
		}
		news := (later || fresh) && len(names) > 0 && len(view.Computers) > 1
		var copies []contract.SealedCopy
		version := max(min(c.Now().UnixMilli(), contract.StampClockMaxMs), s.top(ref)+1, taken+1) // as a stamp (values.md §12.2)
		for _, d := range machines {
			var held contract.ValuesCopy
			if j := slices.IndexFunc(file.Copies, func(h contract.ValuesCopy) bool { return h.To == d.DeviceID }); j >= 0 {
				held = file.Copies[j]
			} else {
				held.Version = hidden[d.DeviceID]
			}
			waits := held.SealKey != nil && *held.SealKey == d.SealKey
			if d.DeviceID == contract.ToRecovery && held.SealKey != nil {
				of := s.file(ref)
				is, mine := of.isEdit(held, came), held.By == c.DeviceID && held.Was == ""
				if is || mine && held.Version <= s.top(ref) {
					of.Code = held.Version
				}
				if of.Held = ""; held.Was != "" || mine && of.Code != held.Version { // or its own of which a backup that was put back knows nothing
					if of.Code != held.Version { // it can be the only one of that text
						of.Held = cmp.Or(held.Was, held.By)
					}
					if out[d.DeviceID] = Other; of.Held != "" {
						out[d.DeviceID] = Held
					}
					if is || of.Held != "" {
						continue
					}
					waits = false // its text is known here, and this one is another
				}
			}
			if !(waits && held.By == c.DeviceID) && there(file, d.DeviceID, names, edited, max(edited, s.file(ref).Newest)) { // what still waits is as the file here
				out[d.DeviceID] = There
				continue
			}
			if waits {
				last := s.copy(ref, d)
				own := held.By == c.DeviceID && last.Text != ""
				if own && last.Text == text && held.Version >= last.Version {
					out[d.DeviceID] = Same
					continue
				}
				at := held.At
				if held.Edited != nil {
					at = *held.Edited
				}
				if held.By == c.DeviceID {
					at += contract.ValuesLookIntervalMs // with no record: the same edit can have a slightly later time now
				}
				if !own && edited <= at {
					if out[d.DeviceID] = Other; last.Text != "" { // what this computer sent is there no more
						s.note(ref, d, last.Version, "")
					}
					continue
				}
			}
			copied, err := c.sealFor(d, ref, version, held.Version, edited, s.file(ref), f.Text)
			if err != nil {
				return nil, 0, err
			}
			copies = append(copies, copied)
			out[d.DeviceID] = Refused // until the router says otherwise
		}
		requests := slices.Collect(slices.Chunk(copies, contract.ValueCopiesPerRequestMax))
		if len(copies) == 0 && (!slices.Equal(file.Names, names) && (file.By == c.DeviceID || len(file.Names) == 0) || news) {
			requests = [][]contract.SealedCopy{{}} // the names alone
		}
		stale := map[string]bool{}
		for _, part := range requests {
			if outside([]contract.LocalSpace{space}, ref) {
				return nil, 0, nil
			}
			res, err := c.API.PutValuesFile(ctx, contract.PutValuesFileRequest{ValuesFileRef: ref, Names: names, Copies: part, Edited: &edited})
			if err != nil {
				return nil, 0, err
			}
			if len(part) == 0 || slices.ContainsFunc(res.Copies, func(r contract.CopyResult) bool { return r.Status == contract.CopyStored }) {
				s.file(ref).Told = told(names)
			}
			for _, r := range res.Copies {
				i := slices.IndexFunc(machines, func(d contract.Device) bool { return d.DeviceID == r.To })
				if stale[r.To] = r.Status == contract.CopyStale; stale[r.To] {
					hidden[r.To] = r.Version
					if by := r.Version - version; isFar(r.Version, version) {
						ahead = max(ahead, time.Duration(by)*time.Millisecond)
					}
				}
				if r.Status == contract.CopyStored && out[r.To] == Refused && i >= 0 {
					out[r.To] = Sent
					s.note(ref, machines[i], version, text)
				}
			}
		}
		// Of names out of an older file the router says now who lacks them.
		machines = slices.DeleteFunc(slices.Clone(machines), func(d contract.Device) bool {
			return !stale[d.DeviceID] && !(news && !later && out[d.DeviceID] == There)
		})
		if len(machines) == 0 || again {
			return out, ahead, nil
		}
		if view, err = c.view(ctx); err != nil {
			return nil, 0, err
		}
	}
}

// there reports whether one of the owner's computers has the file and this text brings it nothing, so that none is sealed for
// it (values.md §10.2): it took one that is no older and lacks none of these names, or this one, or its newest part, is an edit
// from after it had the file. When its own file was never compared with another one, it gets a copy for that.
func there(file contract.ValuesFile, id string, names []string, edited, newest int64) bool {
	on := onOf(file, id)
	if on == nil {
		if file.By != id || len(file.Names) == 0 && file.Left == "" {
			return false // as every machine
		}
		// The router lists only the names of a file that no other computer has.
		on = &contract.ValuesOn{At: file.At, Edited: cmp.Or(file.Edited, &file.At)}
		if file.Left == "" && len(file.Names) < contract.ValueNamesMax {
			on.Lacks = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(file.Names, n) })
		}
	}
	lacks := slices.ContainsFunc(names, func(n string) bool { return slices.Contains(on.Lacks, n) })
	return on.Edited != nil && (newest > on.At || !lacks && edited <= *on.Edited+contract.ValuesLookIntervalMs)
}

// forCode is the copy of a file for the recovery code, as the router says.
func forCode(f contract.ValuesFile) contract.ValuesCopy {
	if i := slices.IndexFunc(f.Copies, func(c contract.ValuesCopy) bool { return c.To == contract.ToRecovery }); i >= 0 {
		return f.Copies[i]
	}
	return contract.ValuesCopy{}
}

// isEdit reports whether the text here is that of the copy held, of which came is the record: written here at that time, or come from
// there whole or with nothing that differs.
func (s *seenFile) isEdit(held contract.ValuesCopy, came Came) bool {
	if held.Edited == nil || len(came.Differ) > 0 {
		return false
	}
	off := max(cmp.Or(s.Came, s.Edited), s.Newest) - *held.Edited
	return max(off, -off) <= contract.ValuesLookIntervalMs
}

// within reports whether every name of a is in b.
func within(a, b []string) bool {
	return !slices.ContainsFunc(a, func(n string) bool { return !slices.Contains(b, n) })
}

// told is how seenFile.Told holds the names of a file.
func told(names []string) string { return sumOf([]byte(strings.Join(names, "\n"))) }

// seen is state/values.json: what this computer last sent or saw. It holds places, names, versions and hashes, and losing it
// only makes the computer look again.
type seen struct {
	Version int `json:"version"` // 1
	// DeviceID is this computer when it wrote this; "" from before it was noted.
	DeviceID string `json:"deviceId,omitempty"`
	// Projects are all that were ever sent. Ids of spaces and devices are never used twice, so another hub's do no harm.
	Projects []contract.ValuesProject `json:"projects"`
	Copies   []seenCopy               `json:"copies"`
	// Files are the environment files that were found and are not known to be gone.
	Files []seenFile `json:"files,omitempty"`
	// Gone are the projects whose files the router may forget a day later.
	Gone []goneProject `json:"gone,omitempty"`
}

// seenFile is an environment file with the SHA-256 of its text and when it got that here (values.md §4.4).
type seenFile struct {
	contract.ValuesFileRef
	Text   string `json:"sha256"`
	Edited int64  `json:"edited"`
	// New: the router was not asked about it yet.
	New bool `json:"new,omitempty"`
	// Found: this computer found the text and saw no edit of it (values.md §12.2).
	Found bool `json:"found,omitempty"`
	// Came is when another computer's text that this one wrote here was edited there, by its clock; 0: it is this
	// computer's own (values.md §10.5).
	Came int64 `json:"came,omitempty"`
	// Newest is when the newest part of a text that was merged here was written, by the clock of its computer; 0: it is no merge.
	Newest int64 `json:"newest,omitempty"`
	// Comes is a text that is about to be written here, known before the file has it: a stop in between makes it no edit.
	Comes *comes `json:"comes,omitempty"`
	// Told is the SHA-256 of the names in it that the router heard last (values.md §4.4).
	Told string `json:"told,omitempty"`
	// Names are those in the text, and Out those that were in it before and were taken out since (values.md §12.2).
	Names []string `json:"names"`
	Out   []string `json:"out,omitempty"`
	// Code is the version of the copy for the recovery code whose text this computer has, or of which it said that it is of no use.
	// Held is the computer that made another one, a removed one or this one before a backup was put back. It stays until the person
	// has it (values.md §12.6).
	Code int64  `json:"code,omitempty"`
	Held string `json:"held,omitempty"`
	// Later is the other computer that changed its file after this one, "" for none: each keeps its own.
	Later string `json:"later,omitempty"`
	// Waits: the text is this computer's, and the router does not have it yet (Watch.Waits).
	Waits bool `json:"waits,omitempty"`
}

// comes is what a seenFile becomes once the file has that text, and the mode that the file had.
type comes struct {
	Text   string      `json:"sha256"`
	Edited int64       `json:"edited"`
	Came   int64       `json:"came,omitempty"`
	Newest int64       `json:"newest,omitempty"`
	Mode   fs.FileMode `json:"mode,omitempty"`
}

// goneProject is a project whose folder is gone, and since when.
type goneProject struct {
	contract.ValuesProject
	Since int64 `json:"since"`
}

// seenCopy is the last copy that this computer sent to a machine: the key it was for, its version and the SHA-256 of its text.
type seenCopy struct {
	contract.ValuesFileRef
	To      string `json:"to"`
	SealKey string `json:"sealKey"`
	Version int64  `json:"version"`
	Text    string `json:"sha256"`
}

func (c *Computer) seenFile() string { return filepath.Join(c.Dir, "state", "values.json") }

func (c *Computer) readSeen() seen {
	var s seen
	data, err := ownfile.Read(c.seenFile())
	if err != nil || json.Unmarshal(data, &s) != nil || s.Version != 1 {
		return seen{Version: 1, DeviceID: c.DeviceID}
	}
	if s.DeviceID != "" && s.DeviceID != c.DeviceID {
		for i := range s.Files { // it joined anew: nothing counts as taken out here, and the router heard nothing of it (values.md §10.5)
			s.Files[i].Names, s.Files[i].Out, s.Files[i].Told = nil, nil, ""
		}
	}
	s.DeviceID = c.DeviceID
	return s
}

// save writes what changed since the last time.
func (l *look) save() error {
	data, err := contract.Marshal(l.seen)
	if err != nil || bytes.Equal(data, l.saved) {
		return err
	}
	if err := config.WriteFileAtomic(l.c.seenFile(), data, 0o600); err != nil {
		return err
	}
	l.saved = data
	return nil
}

func (s *seen) find(f contract.ValuesFileRef, to string) int {
	return slices.IndexFunc(s.Copies, func(c seenCopy) bool { return c.ValuesFileRef == f && c.To == to })
}

// file is what is known of an environment file; one that was never seen has no text.
func (s *seen) file(f contract.ValuesFileRef) *seenFile {
	i := slices.IndexFunc(s.Files, func(o seenFile) bool { return o.ValuesFileRef == f })
	if i < 0 {
		i, s.Files = len(s.Files), append(s.Files, seenFile{ValuesFileRef: f})
	}
	return &s.Files[i]
}

// copy is what was sent for a machine's present key; none has no text and version 0.
func (s *seen) copy(f contract.ValuesFileRef, d contract.Device) seenCopy {
	if i := s.find(f, d.DeviceID); i >= 0 && s.Copies[i].SealKey == d.SealKey {
		return s.Copies[i]
	}
	return seenCopy{}
}

// sent reports whether this computer remembers a text that it sent of the file. A copy with its id that it does not know of
// counts as another computer's: after a recovery it has the id of the first one (values.md §4.4).
func (s *seen) sent(f contract.ValuesFileRef) bool {
	return slices.ContainsFunc(s.Copies, func(c seenCopy) bool { return c.ValuesFileRef == f && c.Text != "" })
}

// top is the highest version of the file that this computer sent. What the router says of versions never counts: it could make
// a computer use up the numbers (values.md §12.2).
func (s *seen) top(f contract.ValuesFileRef) (version int64) {
	for _, c := range s.Copies {
		if c.ValuesFileRef == f {
			version = max(version, c.Version)
		}
	}
	return version
}

// note remembers the text that was sent to a machine, and its version.
func (s *seen) note(f contract.ValuesFileRef, d contract.Device, version int64, text string) {
	c := seenCopy{f, d.DeviceID, d.SealKey, version, text}
	if i := s.find(f, d.DeviceID); i >= 0 {
		s.Copies[i] = c
	} else {
		s.Copies = append(s.Copies, c)
	}
}

// inner reports whether the file belongs to a project inside its own, one of inside or one that was sent before, from here
// or from another computer: a machine that writes in the space can delete the inner project's .git (values.md §4.4).
func (s *seen) inner(f contract.ValuesFileRef, view contract.ValuesView, inside []contract.ValuesProject) bool {
	projects := slices.Concat(s.Projects, inside)
	for _, v := range view.Files {
		projects = append(projects, v.ValuesProject)
	}
	r := record{ValuesFileRef: f}
	return slices.ContainsFunc(projects, func(p contract.ValuesProject) bool {
		return p.SpaceID == f.SpaceID && len(p.Root) > len(f.Root) && strings.HasPrefix(r.path(), p.Root+"/")
	})
}
