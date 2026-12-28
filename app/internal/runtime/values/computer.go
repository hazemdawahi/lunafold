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
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// API is the part of the router that a computer needs (routerapi.Client).
type API interface {
	Values(ctx context.Context) (contract.ValuesView, error)
	PutValuesFile(ctx context.Context, req contract.PutValuesFileRequest) (contract.PutValuesFileResponse, error)
	// ForgetValues deletes what the router knows of a project's files, or with a name of that one (values.md §4.6).
	ForgetValues(ctx context.Context, spaceID, root, name string) error
	Devices(ctx context.Context) ([]contract.Device, error)
	// MyValues and MyValuesCopy are what the owner's other computers sealed for this one, HaveValues says which files are on
	// its disk, and RefuseValues that it cannot check the yes for a computer with this key (values.md §10).
	MyValues(ctx context.Context, lists map[string][]string) (contract.MyValuesResponse, error)
	MyValuesCopy(ctx context.Context, f contract.ValuesFileRef) (contract.MyValuesCopy, error)
	HaveValues(ctx context.Context, req contract.ValuesHaveRequest) error
	RefuseValues(ctx context.Context, deviceID, sealKey string) error
}

// Computer seals the environment files of this computer's projects for the machines whose keys it knows (values.md §3.3,
// §4), for the owner's other computers and for his own keys, and takes what those computers sealed for it (§10, §11.3). One
// goroutine at a time uses it, but for Learn; other processes on the same Dir are kept out by locks.
type Computer struct {
	API API
	// Dir is ~/.lunafold: seal-keys.json holds the pinned keys, state/values.json what was sent or seen.
	Dir string
	// DeploymentID and DeviceID are this computer's hub and its own id there.
	DeploymentID string
	DeviceID     string
	Now          func() time.Time
	// Check checks the owner's signature on a yes. Without it no yes vouches for a key.
	Check OwnerCheck
	// Signed checks any statement of the owner. Without it nothing is sealed for a computer or an owner's key.
	Signed SignedCheck
	// Secrets takes the values that stay out of chats (values.md §6.7), all of them each time there is a new one.
	Secrets func([]string)
	// Typed: every conversation goes to all of the owner's computers (config.md §3), so what stays out of them is looked for
	// further: a link counts as the file that it leads to. What goes to a server stays the same.
	Typed bool

	// ready says for SendAll whether the file at a path of this disk may go out as it was read, or with nil whether it left
	// the project for good; nil: each may.
	ready func(file string, read *envfile.Found) bool
	// refused are the machines that the last look sealed nothing for, whatever the owner said.
	refused []MachineReport
	// told are the yeses for computers of which the router heard that this one cannot check them.
	told map[string]bool
	// waits say whether Take can go on with a file: the file sync had not brought its place yet.
	waits []func() bool
	// again: something failed in Take that may work the next time.
	again bool
	// due is when a look has to come by itself, 0 for never: a project that is gone is forgotten a day later.
	due int64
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
	// Machines are all of the deployment's, with what this computer knows of their keys. It seals for the known ones.
	Machines []MachineReport
	// Computers are the owner's other ones that it seals for.
	Computers []MachineReport
	Files     []FileReport
	Left      []envfile.Left
	// Names are the environment files that were found to be sent, also those that wait or that the router did not take.
	Names []string
	// Cut: the project has more files and folders than were looked at.
	Cut bool
	// Err is why the project could not be looked at. Only SendAll sets it, and goes on with the others.
	Err error `json:"-"`
}

// MachineReport is a machine and what this computer knows of its key.
type MachineReport struct {
	DeviceID, Name string
	Key            KeyState
}

// FileReport is one environment file: how many values it has, and the outcome for each machine by its device id.
type FileReport struct {
	Name     string
	Values   int
	Outcomes map[string]Outcome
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
	// Refused: another copy came first twice, or the machine's key changed just now.
	Refused Outcome = "refused"
	// There: that computer has the file already (values.md §10.2).
	There Outcome = "there"
)

const (
	// WhyInner is why a file is left out that belongs to a project inside this one: it was sent under that one before, or
	// the router lists that one (values.md §4.4).
	WhyInner = "inner"
	// WhyWriting: the file is empty, or changed just now (values.md §4.5). Only SendAll says it.
	WhyWriting = "writing"
	// WhyPast: the file is of the project that was at this place before (values.md §10.5).
	WhyPast = "past"
)

// ErrOldHub: the router is from before environment values.
var ErrOldHub = errors.New("your hub is older than this Lunafold and cannot take environment values: update it")

// Send finds the environment files of the folder's project, a path in the space, and seals each for every machine whose key
// this computer knows (values.md §4). The later edit wins, and a copy that this computer has not seen is never replaced.
func (c *Computer) Send(ctx context.Context, space contract.LocalSpace, folder string) (Report, error) {
	l, err := c.look(ctx)
	if err != nil {
		return Report{}, err
	}
	defer l.release()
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

// SendAll does the same for the projects that the router lists, as far as they are on this computer, with one question to the
// router for all of them, and lets the router forget what this computer sent of a project that is gone (values.md §4.5,
// §4.6). It leaves out a file that is being written. One project that fails does not keep the others: the reports are of all
// that were looked at, also with an error of the router.
func (c *Computer) SendAll(ctx context.Context, projects []contract.Project, spaces []contract.LocalSpace) ([]Report, error) {
	l, err := c.look(ctx)
	if err != nil {
		return nil, err
	}
	defer l.release()
	found, inside := c.findAll(ctx, projects, spaces)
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
	var failed error
	stop := l.forgetGone(ctx, projects, spaces)
	for i := range found {
		if stop != nil {
			break
		}
		// Saved after each project: a stop in between costs at most one more copy of a file.
		space := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == found[i].Project.SpaceID })
		stop = errors.Join(l.send(ctx, spaces[space], &found[i], inside), l.save())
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

// project is a project on this computer's disk, with the texts of its files. inner are the repositories inside it.
type project struct {
	Report
	found []envfile.Found
	inner []string
}

// find looks through the project of a folder; want false: only for which one that is.
func (c *Computer) find(ctx context.Context, space contract.LocalSpace, folder string, want bool) (project, error) {
	dir, err := os.OpenRoot(space.Path)
	if err != nil {
		return project{}, err
	}
	defer dir.Close()
	root, err := envfile.ProjectRoot(dir, folder)
	p := project{Report: Report{Project: contract.ValuesProject{SpaceID: space.SpaceID, Root: root}}}
	if err != nil || !want {
		return p, err
	}
	p.found, p.Left, p.inner, p.Cut, err = envfile.Find(ctx, dir, root)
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
		return false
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

// onDisk is where an environment file lies on this computer.
func onDisk(space contract.LocalSpace, f contract.ValuesFileRef) string {
	return filepath.Join(space.Path, filepath.FromSlash(f.Root), filepath.FromSlash(f.Name))
}

// findAll looks through the projects of the router's list, however long ago one was used: its next session can start on a
// server. A repository inside one of them is a project too, however deep and also when the router does not list it, as a
// submodule. roots are those that are on this disk: none of them gives its files to the one around it.
func (c *Computer) findAll(ctx context.Context, projects []contract.Project, spaces []contract.LocalSpace) (all []project, roots []contract.ValuesProject) {
	done := map[contract.ValuesProject]bool{}
	for projects = slices.Clone(projects); len(projects) > 0; projects = projects[1:] {
		p := projects[0]
		i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == p.SpaceID })
		if i < 0 || p.State != contract.ProjectPresent {
			continue
		}
		if p.Kind == contract.ProjectWorkspace && p.LastActivityAt == nil {
			continue // the linked folder itself, where nobody works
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
		got.found = slices.DeleteFunc(got.found, func(f envfile.Found) bool {
			if c.ready == nil || c.ready(onDisk(spaces[i], contract.ValuesFileRef{ValuesProject: got.Project, Name: f.Name}), &f) {
				return false
			}
			got.Left = append(got.Left, envfile.Left{Name: f.Name, Why: WhyWriting})
			return true
		})
		all = append(all, got)
	}
	return all, roots
}

// look is one look at the disk and then at the router. It holds the lock on state/values.json from before a file is read
// until that is saved: another process would else send an older text as the newest version.
type look struct {
	c       *Computer
	release func()
	seen    seen
	saved   []byte
	view    contract.ValuesView
	heard   int64 // when view came, by this computer's clock
	devices []contract.Device
	pins    pins
	// others are the owner's other computers that it seals for, and keys his own keys, by the ids of their passkeys.
	others, keys []contract.Device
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
			l.seen.file(contract.ValuesFileRef{ValuesProject: p.Project, Name: f.Name}).has(sumOf(f.Text), min(f.Stat.ModTime().UnixMilli(), now), now)
		}
	}
	l.c.tell()
}

// has remembers the text that the file has now, by its SHA-256, and the time at that the file has itself.
func (s *seenFile) has(sum string, at, now int64) {
	switch {
	case s.Text == sum:
	case s.Comes != nil && s.Comes.Text == sum: // this computer wrote it itself, and that is no edit (values.md §10.5)
		s.Text, s.Edited, s.Came, s.Newest, s.New, s.Comes = sum, s.Comes.Edited, s.Comes.Came, s.Comes.Newest, false, nil
	case s.Text == "":
		s.Text, s.Edited, s.New = sum, at, true
	case at <= s.Edited: // moved here with its old time, or put back: it is the text since now
		s.Text, s.Edited, s.Came, s.Newest = sum, now, 0, 0
	default:
		s.Text, s.Edited, s.Came, s.Newest = sum, at, 0, 0
	}
}

// now is the router's clock at its last answer, or this computer's when an older router did not say it.
func (l *look) now() int64 {
	if l.view.Now != nil {
		return *l.view.Now
	}
	return l.c.Now().UnixMilli()
}

// edited is when the file got its present text here, by the router's clock; 0 when that says nothing (values.md §4.4): it was
// found for the first time and is younger than what the router has of it from another computer, as a new laptop's copy of
// .env.example.
func (l *look) edited(ref contract.ValuesFileRef) int64 {
	s := l.seen.file(ref)
	if s.Came != 0 {
		return s.Came
	}
	s.Edited = min(s.Edited, l.c.Now().UnixMilli()) // the clock was put back since
	at := s.Edited
	if l.view.Now != nil {
		at += *l.view.Now - l.heard
	}
	if s.New {
		s.New = false
		own := func(by string) bool { return by == l.c.DeviceID && l.seen.sent(ref) }
		for _, f := range l.view.Files {
			if f.ValuesFileRef == ref && (!own(f.By) && f.At <= at || slices.ContainsFunc(f.Copies, func(h contract.ValuesCopy) bool {
				return !own(h.By) && h.At <= at
			})) {
				s.Edited = 0
			}
		}
	}
	if s.Edited == 0 {
		return 0
	}
	return max(at, 1)
}

// newest is when the newest part of the file's text was written: what a merge brings to others is as new as that (values.md
// §10.5), though the merge has an earlier time itself (expect).
func (l *look) newest(ref contract.ValuesFileRef) int64 {
	return max(l.edited(ref), l.seen.file(ref).Newest)
}

// ask gets what the router has and which machines there are.
func (l *look) ask(ctx context.Context) (err error) {
	c := l.c
	if l.pins, err = c.readPins(); err != nil {
		return err
	}
	if l.view, err = c.API.Values(ctx); contract.IsCode(err, contract.CodeNotFound) {
		return ErrOldHub
	} else if err != nil {
		return err
	}
	l.heard = c.Now().UnixMilli()
	if l.devices, err = c.API.Devices(ctx); err != nil {
		return err
	}
	// The names that a removed computer sent count as none: one that has the file sends its own (values.md §4.4).
	for i, f := range l.view.Files {
		if slices.ContainsFunc(l.devices, func(d contract.Device) bool { return d.DeviceID == f.By && d.RevokedAt != nil }) {
			l.view.Files[i].Names = nil
		}
	}
	if err := c.forget(ctx, &l.pins, l.devices); err != nil {
		return err
	}
	l.others, l.keys = l.computers(ctx), l.ownerKeys(ctx)
	l.devices = slices.DeleteFunc(l.devices, func(d contract.Device) bool { return d.Kind != contract.DeviceMachine || d.RevokedAt != nil })
	c.refused = l.pins.refused(l.devices)
	return nil
}

// send seals what was found of a project in space. inside are the projects that keep their files for themselves.
func (l *look) send(ctx context.Context, space contract.LocalSpace, p *project, inside []contract.ValuesProject) error {
	var known []contract.Device
	for _, d := range l.devices {
		state := l.pins.state(d)
		if state == KeyUnknown && l.c.vouched(l.view.Yeses, p.Project, d) {
			state = KeySigned
		}
		p.Machines = append(p.Machines, MachineReport{d.DeviceID, d.Name, state})
		if state == KeyKnown || state == KeySigned {
			known = append(known, d)
		}
	}
	for _, d := range l.others {
		p.Computers = append(p.Computers, MachineReport{d.DeviceID, d.Name, KeySigned})
	}
	known = slices.Concat(known, l.others, l.keys)
	failed := l.gone(ctx, space, p)
	if failed != nil && !only(failed) {
		return failed
	}
	for _, f := range p.found {
		ref := contract.ValuesFileRef{ValuesProject: p.Project, Name: f.Name}
		if l.seen.inner(ref, l.view, inside) {
			p.Left = append(p.Left, envfile.Left{Name: f.Name, Why: WhyInner})
			continue
		}
		if !slices.Contains(l.seen.Projects, p.Project) {
			l.seen.Projects = append(l.seen.Projects, p.Project)
		}
		out, err := l.c.sendFile(ctx, &l.seen, l.view, ref, f, l.edited(ref), known)
		if err != nil {
			if failed = errors.Join(failed, err); !only(err) {
				return err
			}
			continue
		}
		p.Files = append(p.Files, FileReport{Name: f.Name, Values: len(f.Names), Outcomes: out})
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
		now := l.now()
		_, err := l.c.API.PutValuesFile(ctx, contract.PutValuesFileRequest{ValuesFileRef: contract.ValuesFileRef{ValuesProject: p.Project, Name: name},
			Names: []string{}, Copies: []contract.SealedCopy{}, Edited: &now, Left: left})
		failed = errors.Join(failed, err)
		return err
	}
	stays := func(name string) string {
		i := slices.IndexFunc(p.Left, func(f envfile.Left) bool { return f.Name == name })
		if i < 0 || !l.counted() || p.Left[i].Why == WhyWriting || p.Left[i].Why == WhyPast {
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
	if err := c.API.ForgetValues(ctx, p.SpaceID, p.Root, ""); cannotForget(err) {
		return ErrOldHub
	} else if err != nil {
		return err
	}
	l.seen.Projects = slices.DeleteFunc(l.seen.Projects, func(o contract.ValuesProject) bool { return o == p })
	l.seen.Copies = slices.DeleteFunc(l.seen.Copies, func(s seenCopy) bool { return s.ValuesProject == p })
	l.seen.Files = slices.DeleteFunc(l.seen.Files, func(s seenFile) bool { return s.ValuesProject == p })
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
// another copy came first. edited is when the file got this text here.
func (c *Computer) sendFile(ctx context.Context, s *seen, view contract.ValuesView, ref contract.ValuesFileRef, f envfile.Found, edited int64, machines []contract.Device) (map[string]Outcome, error) {
	text, names, out := sumOf(f.Text), envfile.Listed(f.Names), map[string]Outcome{}
	hidden := map[string]int64{} // versions that only a stale answer tells: of a file that was forgotten (values.md §4.6)
	for again := false; ; again = true {
		file := fileOf(view, ref) // what the router has of it
		// The router counts what each of the owner's computers has (values.md §10.6). So it hears of a later edit, and of names in
		// the file here that it does not know, also when nothing is sealed.
		later := file.Edited != nil && edited > *file.Edited+contract.ValuesLookIntervalMs
		fresh := !within(names, file.Names)
		if onOf(file, c.DeviceID) != nil {
			fresh = s.file(ref).Told != told(names)
		}
		news := (later || fresh) && len(names) > 0 && len(view.Computers) > 1
		var copies []contract.SealedCopy
		for _, d := range machines {
			var held contract.ValuesCopy
			if j := slices.IndexFunc(file.Copies, func(h contract.ValuesCopy) bool { return h.To == d.DeviceID }); j >= 0 {
				held = file.Copies[j]
			} else {
				held.Version = hidden[d.DeviceID]
			}
			waits := held.SealKey != nil && *held.SealKey == d.SealKey
			if !(waits && held.By == c.DeviceID) && there(file, d.DeviceID, names, edited, max(edited, s.file(ref).Newest)) { // what still waits is as the file here
				out[d.DeviceID] = There
				continue
			}
			if waits {
				last := s.copy(ref, d)
				own := held.By == c.DeviceID && last.Text != ""
				if own && last.Text == text && held.Version >= last.Version {
					out[d.DeviceID] = Same
					s.note(ref, d, held.Version, text)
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
					out[d.DeviceID] = Other
					s.note(ref, d, held.Version, "")
					continue
				}
			}
			version := s.next(ref, d, held.Version)
			sealed, err := contract.Seal(d.SealKey, contract.EnvSealContext(c.DeploymentID, d.DeviceID, ref, version), f.Text)
			if err != nil {
				return nil, err
			}
			copies = append(copies, contract.SealedCopy{To: d.DeviceID, SealKey: d.SealKey, Version: version, Replaces: held.Version, Sealed: sealed})
			out[d.DeviceID] = Refused // until the router says otherwise
		}
		requests := slices.Collect(slices.Chunk(copies, contract.ValueCopiesPerRequestMax))
		if len(copies) == 0 && (!slices.Equal(file.Names, names) && (file.By == c.DeviceID || len(file.Names) == 0) || news) {
			requests = [][]contract.SealedCopy{{}} // the names alone
		}
		stale := map[string]bool{}
		for _, part := range requests {
			res, err := c.API.PutValuesFile(ctx, contract.PutValuesFileRequest{ValuesFileRef: ref, Names: names, Copies: part, Edited: &edited})
			if err != nil {
				return nil, err
			}
			if len(part) == 0 || slices.ContainsFunc(res.Copies, func(r contract.CopyResult) bool { return r.Status == contract.CopyStored }) {
				s.file(ref).Told = told(names)
			}
			for _, r := range res.Copies {
				i := slices.IndexFunc(machines, func(d contract.Device) bool { return d.DeviceID == r.To })
				if stale[r.To] = r.Status == contract.CopyStale; stale[r.To] {
					hidden[r.To] = r.Version
				}
				if r.Status == contract.CopyStored && out[r.To] == Refused && i >= 0 {
					out[r.To] = Sent
					s.note(ref, machines[i], r.Version, text)
				}
			}
		}
		// Of names out of an older file the router says now who lacks them.
		machines = slices.DeleteFunc(slices.Clone(machines), func(d contract.Device) bool {
			return !stale[d.DeviceID] && !(news && !later && out[d.DeviceID] == There)
		})
		if len(machines) == 0 || again {
			return out, nil
		}
		var err error
		if view, err = c.API.Values(ctx); err != nil {
			return nil, err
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

// within reports whether every name of a is in b.
func within(a, b []string) bool {
	return !slices.ContainsFunc(a, func(n string) bool { return !slices.Contains(b, n) })
}

// told is how seenFile.Told holds the names of a file.
func told(names []string) string { return sumOf([]byte(strings.Join(names, "\n"))) }

// seen is state/values.json: what this computer last sent or saw. It holds places, versions and hashes, and losing it only
// makes the computer look again.
type seen struct {
	Version int `json:"version"` // 1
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
	// Came is when another computer's text that this one wrote here was edited there, by the router's clock; 0: it is this
	// computer's own (values.md §10.5).
	Came int64 `json:"came,omitempty"`
	// Newest is when the newest part of a text that was merged here was written, by the router's clock; 0: it is no merge.
	Newest int64 `json:"newest,omitempty"`
	// Comes is a text that is about to be written here, known before the file has it: a stop in between makes it no edit.
	Comes *comes `json:"comes,omitempty"`
	// Told is the SHA-256 of the names in it that the router heard last (values.md §4.4).
	Told string `json:"told,omitempty"`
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

// seenCopy is a copy at the router, the machine's key it was for, and the SHA-256 of its text when it is this computer's.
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
		return seen{Version: 1}
	}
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

// copy is what is known of the copy for a machine's present key; none has no text and version 0.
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

// next is the version of the next copy for a machine: one above the router's, or above the last one that this computer sent
// or saw for the machine's present key when that is higher. A router whose storage came back from an earlier time would else
// count up again through versions that the machine has taken, which it ignores (values.md §4.4).
func (s *seen) next(f contract.ValuesFileRef, d contract.Device, held int64) int64 {
	return max(held, s.copy(f, d).Version) + 1
}

func (s *seen) note(f contract.ValuesFileRef, d contract.Device, version int64, text string) {
	c := seenCopy{f, d.DeviceID, d.SealKey, s.next(f, d, version) - 1, text}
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
