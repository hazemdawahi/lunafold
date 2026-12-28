package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/deps"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/installed"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// What may be installed of a project by itself (environment.md §11.3, §11.4). An install reads a copy of the project that no
// other device writes to, and what may be done is decided by that copy.

// readyProject is a project in use, and how it stood at the last look.
type readyProject struct {
	key, space, path string // the space, and the folder below it
	root, dir        string // the folders of both on this disk, as they were at the look
	used             int64
	version          int64 // of the space, before the look
	units            []needs.Unit
	also             []string                  // of beyond: what it needs too, and is not here
	services         []needs.Service           // the databases that its files name at a port of this computer
	composed         []needs.Service           // those that its Compose file has there
	noted            []contract.ListedDatabase // what the other computers noted of it, each database once
	wishes           []string                  // their keys in ready.json

	left     []needs.Unit // whose packages, or own part of their install, are to come
	here     bool         // nothing is left to do, and nothing waits
	work     bool         // something can be installed now
	waits    bool         // something goes on by itself later
	not      bool         // the owner does not want it here
	managers []string     // whose installs are to come
	trouble  *restore.Trouble
	lines    []restore.Trouble // of its databases
	watch    []string          // the environment files that they may wait for
	terminal *restore.Terminal
}

// index is what the file sync knows of a project's files: those that are on this disk, and whose bytes they have.
type index struct {
	files []contract.ProjectFile
	at    map[string]contract.ProjectFile // by nameKey of the names on this disk, below the project
	seq   int64                           // a commit that it had reached before
	known bool
}

func (r *ready) index(ctx context.Context, p *readyProject) (x index) {
	teller, ok := r.d.Node.Syncer.(contract.ProjectFilesTeller)
	if !ok {
		return x
	}
	x.seq = r.d.Node.Syncer.AppliedSeq(p.space)
	x.files, x.known = teller.ProjectFiles(ctx, p.space, p.path, x.seq)
	x.at = make(map[string]contract.ProjectFile, len(x.files))
	for _, f := range x.files {
		key := nameKey(below(p.path, f.Name))
		if old := x.at[key]; !old.Strange || f.Strange && f.Version > old.Version { // of two alike a server's newest counts
			x.at[key] = f
		}
	}
	return x
}

// nameKey is one for all names that are one file on some disk: most Macs open PNPM-WORKSPACE.YAML as pnpm-workspace.yaml.
func nameKey(name string) string { return contract.DiskKey(name, contract.FoldWide) }

// of is what the index has of a file of the project.
func (x index) of(name string) (f contract.ProjectFile, listed bool) {
	f, listed = x.at[nameKey(name)]
	return f, listed
}

// below is a path of the space as one of the project at at.
func below(at, name string) string {
	if at == "" {
		return name
	}
	return strings.Join(strings.Split(name, "/")[strings.Count(at, "/")+1:], "/")
}

// strange are the files that a server changed after a commit, below the project.
func (x index) strange(p *readyProject, after int64) (names []string) {
	for _, f := range x.files {
		if f.Strange && f.Version > after {
			names = append(names, below(p.path, f.Path))
		}
	}
	return names
}

// folderOf is the folder that an install makes, below the project; "" for a language whose packages lie elsewhere.
func folderOf(u needs.Unit) string {
	switch u.Language {
	case needs.Node:
		return path.Join(u.Folder, "node_modules")
	case needs.Python:
		return path.Join(u.Folder, ".venv")
	}
	return ""
}

// verdict is what may be installed for a unit by itself, and why no more.
type verdict struct {
	alone bool // its packages, without the project's own part of the install
	whole bool // all of it, as its owner would run it
	yes   bool // since the owner looked at it and said so
	early bool // the index, or the lists of the other computers, are still on their way
	entry contract.InstalledLock
	kind  restore.Kind
	name  string
	// changed are the files that a server changed since the entry's install, or at all without an entry.
	changed []string
}

// entries are those of the other computers for exactly the lock file that the unit has at root, the best first.
func (r *ready) entries(p *readyProject, root *os.Root, u needs.Unit) (all []contract.InstalledLock) {
	sha, _, err := installed.Digest(root, u)
	if err != nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.proofs[projectKey(p.space, path.Join(p.path, u.Lock))] {
		if e.SHA256 == sha && string(e.Manager) == string(u.Manager) {
			all = append(all, e)
		}
	}
	return all
}

// verdict decides it for the files at root: the project's folder, or a copy of it. x is the index that the copy was made of.
func (r *ready) verdict(p *readyProject, root *os.Root, x index, u needs.Unit) (v verdict) {
	if !x.known {
		return verdict{early: true}
	}
	r.mu.Lock()
	listed, yes := r.listed, r.mem.Projects[p.key].Yes
	r.mu.Unlock()
	v = verdict{kind: restore.NoProof, changed: x.strange(p, 0), early: !listed}
	// An entry is of a lock file that a computer of the owner installed; the best allows the most.
	entries := r.entries(p, root, u)
	for i, e := range entries {
		one := verdict{entry: e, changed: x.strange(p, e.Seq)}
		pins := needs.PinsOf(u, readSome(root, u.Lock))
		if x.seq < e.Seq {
			v.early = true
			continue
		} else if name := keepsBack(root, u, x, e); name != "" {
			one.kind, one.name = restore.Changed, name
		} else if pins.Loose {
			one.kind, one.name = restore.Loose, path.Base(u.Lock)
		} else {
			one.whole = len(one.changed) == 0
			one.alone = !pins.Own || u.Language == needs.Python // uv leaves out what lies in the project
			if one.kind = restore.Changed; u.Language == needs.Python {
				one.whole = one.whole && pins.Own // else it is the same
			}
		}
		if better := one.whole && !v.whole || one.alone && !v.alone && !v.whole; i == 0 || better {
			one.early = v.early && !one.whole && !one.alone
			v = one
		}
	}
	if yes != "" && yes == r.token(p, root, x) {
		v.yes, v.early = true, false
	}
	return v
}

// keepsBack names a file among those that decide what the install does that is not as one of the owner's computers had it; ""
// for none. The packages alone are installed from a package.json with nothing but the fields of the entry's digest.
func keepsBack(root *os.Root, u needs.Unit, x index, e contract.InstalledLock) string {
	_, reads, err := installed.Digest(root, u)
	same := err == nil && u.Language == needs.Node && reads == e.Reads
	for _, name := range u.Reads {
		if st, err := root.Lstat(filepath.FromSlash(name)); err == nil && !st.Mode().IsRegular() {
			return path.Base(name)
		}
		f, _ := x.of(name)
		if !f.Strange {
			continue
		}
		volta := u.Volta && path.Base(name) == "package.json" // no digest has it
		if f.Version > e.Seq && (!same || volta || contract.IsNeverSyncedIn(name, true)) {
			return path.Base(name)
		}
		// Of a lock file that a server wrote, another system installs packages that no computer of the owner had.
		if name == u.Lock && e.System != installed.System() {
			return path.Base(name)
		}
	}
	return ""
}

// token is of all that the owner's yes for a project is about: what its installs read, its own part of them, and each file
// that a server wrote. "" while nobody knows the last.
func (r *ready) token(p *readyProject, root *os.Root, x index) string {
	if !x.known {
		return ""
	}
	var all []any
	for _, u := range p.units {
		if folderOf(u) == "" {
			continue
		}
		sum, err := digest(root, u)
		if err != nil {
			return ""
		}
		all = append(all, u.Folder, u.Manager, u.ManagerVersion, sum, ownPart(root.Name(), u))
	}
	for _, f := range x.files {
		if f.Strange {
			all = append(all, f.Path, f.ContentID, f.Target, f.Exec)
		}
	}
	data, _ := json.Marshal(all)
	return contract.SHA256Hex(data)
}

// ownPart is the project's own part of the unit's install as its files name it.
func ownPart(dir string, u needs.Unit) []deps.Own {
	return slices.DeleteFunc(deps.OwnPart(dir, u), func(o deps.Own) bool { return o.Name == "@prisma/client" }) // the packages say it
}

// digest is of all files that decide what an install of the unit makes.
func digest(root *os.Root, u needs.Unit) (string, error) {
	u.Lock = whatOf(u)
	sha, reads, err := installed.Digest(root, u)
	return sha + reads, err
}

// whatOf is the file that says which packages a unit needs.
func whatOf(u needs.Unit) string {
	if u.Lock == "" && len(u.Reads) > 0 {
		return u.Reads[0]
	}
	return u.Lock
}

func readSome(root *os.Root, name string) []byte {
	f, err := machine.Open(root, name)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, _ := io.ReadAll(io.LimitReader(f, contract.ProjectLockReadMaxBytes))
	return data
}

// how is the way to install a unit.
type how int

const (
	noInstall how = iota
	packagesAlone
	wholeInstall
)

// unitState is what is left to do for a unit, and what may be done now.
type unitState struct {
	verdict
	stands   installed.State
	tool     bool // its tools are to come
	packages bool // its packages are not here, or not those of its files
	own      bool // Lunafold installed them without the project's own part, which is still to run
	how      how  // they are installed now
	broke    bool // the project's own part failed, and nothing changed since
	work     bool
	waits    bool
	trouble  *restore.Trouble
}

// judge finds out how a project stands.
func (r *ready) judge(ctx context.Context, p *readyProject) {
	root, err := os.OpenRoot(p.dir)
	if err != nil {
		return
	}
	defer root.Close()
	var x *index
	files := func() index {
		if x == nil {
			one := r.index(ctx, p)
			x = &one
		}
		return *x
	}
	p.here = len(p.also) == 0
	for _, u := range p.units {
		s := r.state(ctx, p, root, u, files)
		p.here = p.here && !s.tool && !s.packages && !s.own && !s.waits
		p.work, p.waits = p.work || s.work, p.waits || s.waits
		if s.packages || s.own {
			p.left = append(p.left, u)
		}
		if s.how != noInstall {
			p.managers = append(p.managers, string(u.Manager))
		}
		if p.trouble == nil {
			p.trouble = s.trouble
		}
	}
	if p.trouble == nil && len(p.also) > 0 && !p.work && !p.waits {
		p.trouble = &restore.Trouble{Project: filepath.Base(p.dir), Kind: restore.Also, Name: strings.Join(p.also, " and ")}
	}
	r.mu.Lock()
	mem := r.mem.Projects[p.key]
	if p.here && mem.Yes != "" { // it was for this install, and not for one after the owner deletes the packages
		mem.Yes = ""
		r.mem.Projects[p.key] = mem
	}
	r.mu.Unlock()
	if p.trouble != nil && mem.Not != "" {
		p.not = mem.Not == r.token(p, root, files())
	}
	tool := ""
	if dirs, _ := projectenv.Linked(r.links, p.dir); len(dirs) > 0 && !strings.Contains(strings.Join(dirs, ""), "'") {
		for _, u := range p.units {
			if d := r.unit(p, u); tool == "" {
				tool = d.Tool
			}
		}
		if tool != "" {
			p.terminal = &restore.Terminal{Project: filepath.Base(p.dir), Tool: tool, Line: "export PATH='" + strings.Join(dirs, ":") + `':"$PATH"`, Dir: p.dir}
		}
	}
}

// state finds out how a unit stands, and remembers when the owner installed its packages himself.
func (r *ready) state(ctx context.Context, p *readyProject, root *os.Root, u needs.Unit, files func() index) (s unitState) {
	d := r.unit(p, u)
	folder := folderOf(u)
	if folder != "" {
		s.stands = r.stands(ctx, p, root, u)
		ended := installed.Ended(root, u)
		if s.stands != installed.None && s.stands != installed.Link && ended != d.Ended && (d.Ended != 0 || !d.Was) {
			r.note(p, u, func(d *unitDone) {
				*d = unitDone{Tool: d.Tool, ToolOf: d.ToolOf, ToolAt: d.ToolAt, Was: true, Failed: d.Failed}
				if d.Failed != nil && d.Failed.Kind != restore.NoTool {
					d.Failed = nil
				}
			})
			d = r.unit(p, u)
		}
		switch {
		case s.stands == installed.Good && d.Alone:
			s.own = slices.ContainsFunc(deps.OwnPart(p.dir, u), func(o deps.Own) bool { return o.Needed })
		case s.stands == installed.None:
			s.packages = u.Brings(root)
		case s.stands != installed.Good && s.stands != installed.Link:
			s.packages = true
		}
		if s.stands == installed.Good && !s.own || s.stands == installed.Link {
			came, known := r.came(p, folder, files)
			s.packages, s.waits = came, !known
		}
		// What the owner installs right now is no install that did not end, and nothing that he deleted.
		if since := r.clock.Now().Sub(installed.Written(root, u)); s.packages && (s.stands == installed.Half || s.stands == installed.None && d.Was) {
			s.waits = since >= 0 && since < contract.ComputerInstallQuietMs*time.Millisecond
		}
	}
	_, linked := projectenv.Linked(r.links, p.dir)
	s.tool = d.ToolOf != toolDigest(u) || d.ToolAt != r.his(u.Language) || !linked
	if s.waits || !s.tool && !s.packages && !s.own {
		s.work = s.tool && !s.waits
		return s
	}
	trouble := func(kind restore.Kind, name, said, fix string) {
		s.trouble = &restore.Trouble{Project: filepath.Base(p.dir), Kind: kind, Name: name, Said: said, Fix: fix}
	}
	if s.packages || s.own {
		s.verdict = r.verdict(p, root, files(), u)
	}
	if f := d.Failed; f != nil {
		if due, said := r.due(ctx, p, root, u, *f); !due {
			s.work = s.tool && f.Kind != restore.NoTool && f.Kind != restore.NoRoom
			trouble(f.Kind, f.Name, said, f.Fix)
			return s
		}
	}
	if d.Broke != nil {
		now, err := digest(root, u)
		s.broke = err == nil && now == d.Broke.Of
	}
	// Packages that are there make way only after the owner's yes: they may be his own work.
	first := s.packages && s.stands == installed.None && !d.Was
	switch {
	case (s.yes || (first || s.own) && s.whole) && !s.broke:
		s.how = wholeInstall
	case s.packages && (s.yes || first && s.alone):
		s.how = packagesAlone
	}
	s.work = s.tool || s.how != noInstall
	s.waits = s.early && (s.packages || s.own) && s.how == noInstall
	switch {
	case s.how != noInstall || s.waits || !s.packages && !s.own:
	case s.own && s.broke:
		trouble(restore.OwnFailed, string(u.Manager), d.Broke.Said, "")
	case s.broke && first:
		trouble(restore.NotInstalled, string(u.Manager), d.Broke.Said, "")
	case s.own:
		trouble(restore.OwnWaits, "", "", "")
	case s.stands == installed.None && d.Was:
		trouble(restore.Gone, "", "", "")
	case s.stands == installed.Old:
		trouble(restore.Stale, "", "", "")
	case s.stands == installed.Half:
		trouble(restore.Half, "", "", "")
	case s.stands != installed.None:
		trouble(restore.Changed, path.Base(folder), "", "")
	default:
		trouble(s.kind, s.name, "", "")
	}
	return s
}

// came reports whether a server made something of a folder of packages, or a link in its place: then it is not of an install.
// known is false while nobody can say.
func (r *ready) came(p *readyProject, folder string, files func() index) (came, known bool) {
	key := p.key + " " + folder
	r.mu.Lock()
	old, asked := r.cameWith[key]
	r.mu.Unlock()
	if asked && old.of == p.version {
		return old.came, true
	}
	x := files()
	for name, f := range x.at {
		came = came || f.Strange && isIn(name, nameKey(folder))
	}
	if x.known {
		r.mu.Lock()
		r.cameWith[key] = folderCame{p.version, came}
		r.mu.Unlock()
	}
	return came, x.known
}

// isIn reports whether name is folder or lies in it.
func isIn(name, folder string) bool { return name == folder || strings.HasPrefix(name, folder+"/") }

// folderCame is an answer of came, and the commit of the space that it is for.
type folderCame struct {
	of   int64
	came bool
}

// stood is how the packages of a unit stood, and what that rested on.
type stood struct {
	seen  string
	state installed.State
}

// stands asks how the packages stand, and again only when something of them or the lock file changed: uv is asked for it.
func (r *ready) stands(ctx context.Context, p *readyProject, root *os.Root, u needs.Unit) installed.State {
	uv, key := "", p.key+" "+unitKey(u)
	if u.Manager == needs.Uv {
		uv = r.d.list.uv()
	}
	seen, _, ok := installed.Seen(root, u)
	seen += uv
	r.mu.Lock()
	old := r.stood[key]
	r.mu.Unlock()
	if ok && old.seen == seen {
		return old.state
	}
	state := installed.Stands(ctx, root, u, uv)
	if ok && ctx.Err() == nil {
		r.mu.Lock()
		r.stood[key] = stood{seen, state}
		r.mu.Unlock()
	}
	return state
}

// due reports whether what failed is tried again, and what is said until then: of the room, the numbers of now.
func (r *ready) due(ctx context.Context, p *readyProject, root *os.Root, u needs.Unit, f failure) (due bool, said string) {
	switch f.Kind {
	case restore.NoRoom:
		if err := r.machine(true).Room(f.Need, p.dir); err != nil {
			return false, machine.Why(err)
		}
		return true, ""
	case restore.NoCompiler:
		return r.appleTools(ctx), f.Said
	}
	if !r.clock.Now().Before(f.Next) {
		return true, ""
	}
	now, err := digest(root, u)
	return err == nil && now != f.Files, f.Said
}

// toolDigest is of what the project asks for as its tools.
func toolDigest(u needs.Unit) string {
	data, _ := json.Marshal([]string{string(u.Language), u.Asked, u.Hint, string(u.Manager), u.ManagerVersion, u.ManagerHash, u.ManagerAsked})
	return contract.SHA256Hex(data)
}

var releaseRe = regexp.MustCompile(`^(\d+)(\.\d+)?`)

// release is the version to ask for when the project names none: the newest one of the other computer's release.
func release(l needs.Language, runtime string) string {
	m := releaseRe.FindStringSubmatch(runtime)
	switch {
	case m == nil || l == needs.Go:
		return ""
	case l == needs.Node:
		return m[1]
	}
	return m[0]
}

// attempt is an install that began.
type attempt struct {
	box   string // the folder that the copy lies in; "" for none
	whole bool
	own   bool   // the project has a part of its own in it
	quiet bool   // install scripts are switched off, as on the owner's other computer
	seq   int64  // a commit that no file of the copy is newer than
	of    string // the digest of what it reads
}

// prepare decides what an install of the unit does now, and makes the copy that it works in. The decision is made once more for
// the copy: nothing but the install writes there.
func (r *ready) prepare(ctx context.Context, m projectenv.Machine, p *readyProject, root *os.Root, u needs.Unit) (*attempt, machine.Allowed, error) {
	x := r.index(ctx, p)
	s := r.state(ctx, p, root, u, func() index { return x })
	if s.how == noInstall {
		// The packages are here, so their manager is wanted too: unless a server named it.
		named := func(name string) bool { f, _ := x.of(name); return f.Strange }
		return nil, machine.Allowed{There: s.stands == installed.Good && !s.packages && x.known && !slices.ContainsFunc(u.Reads, named)}, nil
	}
	t := &attempt{whole: s.how == wholeInstall, seq: x.seq, quiet: s.entry.NoScripts}
	at, err := r.copy(ctx, m, p, root, x, u, t, s.yes)
	if errors.Is(err, errLater) {
		return t, machine.Allowed{}, nil
	} else if err != nil {
		return t, machine.Allowed{}, err
	}
	copied, err := os.OpenRoot(at)
	if err != nil {
		return t, machine.Allowed{}, err
	}
	defer copied.Close()
	v := r.verdict(p, copied, x, u)
	if may := v.yes || t.whole && v.whole || !t.whole && v.alone; !may || v.yes != s.yes || !sameInstall(ctx, copied, u) {
		return t, machine.Allowed{}, nil
	}
	if t.of, err = digest(copied, u); err != nil {
		return t, machine.Allowed{}, err
	}
	t.own = len(deps.OwnPart(at, u)) > 0
	if !t.whole {
		for _, one := range p.units { // a yes was for the files of all
			for _, name := range one.Reads {
				if !slices.Contains(u.Reads, name) {
					_ = copied.Remove(filepath.FromSlash(name))
				}
			}
		}
		if err := deps.Alone(at, u); err != nil {
			return t, machine.Allowed{}, err
		}
	}
	may := machine.Allowed{Copy: at, Whole: t.whole, NoScripts: t.quiet, Bytes: v.entry.Bytes}
	if !v.yes {
		may.At = time.UnixMilli(v.entry.At)
	}
	// Without those of the unit itself, the packages below a workspace's folders can still be there.
	if none, ended := s.stands == installed.None, installed.Ended(root, u); !none || v.yes {
		may.Replace = func() bool { // else its owner installed them meanwhile
			return installed.Ended(root, u) == ended && (!none || installed.Stands(ctx, root, u, "") == installed.None)
		}
	}
	return t, may, nil
}

// sameInstall reports whether a copy says the same of the unit's install as the project did.
func sameInstall(ctx context.Context, copied *os.Root, u needs.Unit) bool {
	n, err := needs.Look(ctx, copied, nil)
	if err != nil {
		return false
	}
	of := func(u needs.Unit) needs.Unit {
		u.Asked, u.AskedIn, u.Hint = "", "", "" // of the language alone, and a file that no server gets can have it
		return u
	}
	return slices.ContainsFunc(n.Units, func(one needs.Unit) bool { return reflect.DeepEqual(of(one), of(u)) })
}

// errLater is a project that changes right now: the next look goes on.
var errLater = errors.New("the project changes right now")

// copy makes the folder that an install works in, with the bytes that the index x names: the files that decide what it does,
// and for a whole install all of the project. Nothing but the install writes there.
func (r *ready) copy(ctx context.Context, m projectenv.Machine, p *readyProject, root *os.Root, x index, u needs.Unit, t *attempt, yes bool) (at string, err error) {
	teller, ok := r.d.Node.Syncer.(contract.ProjectFilesTeller)
	if !ok || !x.known {
		return "", errLater
	}
	reads := map[string]string{} // by nameKey
	for _, one := range p.units {
		if t.whole || yes || unitKey(one) == unitKey(u) {
			for _, name := range one.Reads {
				reads[nameKey(name)] = name
			}
		}
	}
	var files []contract.ProjectFile
	size := int64(0)
	for _, f := range x.files {
		key := nameKey(below(p.path, f.Name))
		packages := strings.Contains("/"+key+"/", "/node_modules/") || strings.Contains("/"+key+"/", "/.venv/")
		if reads[key] != "" || t.whole && !packages && f.Size <= contract.ComputerCopyFileMaxBytes {
			files, size = append(files, f), size+f.Size
		}
	}
	if err := os.MkdirAll(r.boxes, 0o700); err != nil {
		return "", err
	}
	boxes, err := filepath.EvalSymlinks(r.boxes)
	if err != nil {
		return "", err
	}
	if err := m.Room(size, boxes); err != nil {
		return "", err
	}
	if t.box, err = os.MkdirTemp(boxes, ""); err != nil {
		return "", err
	}
	// By the project's own name, which its scripts may use. A ":" would put a part of it on a PATH.
	at = filepath.Join(t.box, strings.ReplaceAll(filepath.Base(p.dir), string(filepath.ListSeparator), "_"))
	if err := os.Mkdir(at, 0o700); err != nil {
		return at, err
	}
	var bad *fs.PathError
	if err := teller.CopyFiles(ctx, p.space, p.path, at, files); errors.As(err, &bad) && !errors.Is(err, fs.ErrNotExist) {
		return at, err
	} else if err != nil {
		return at, errLater
	}
	// Files that never sync are this computer's own.
	own := false
	for key, name := range reads {
		if _, listed := x.at[key]; listed {
			continue
		}
		own = true
		if err := copyOwn(root, at, name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return at, err
		}
	}
	if own { // and none that came from a server only now
		now := r.index(ctx, p)
		for key := range reads {
			_, before := x.at[key]
			if _, since := now.at[key]; !now.known || since && !before {
				return at, errLater
			}
		}
	}
	return at, nil
}

func copyOwn(root *os.Root, at, name string) error {
	from, err := machine.Open(root, name)
	if err != nil {
		return err
	}
	defer from.Close()
	to := filepath.Join(at, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, from)
	return errors.Join(err, out.Close())
}

var (
	signInRe   = regexp.MustCompile(`E40[13]\b|ERR_PNPM_FETCH_40[13]|\b40[13] (?:Unauthorized|Forbidden)|status code 40[13]|: 40[13]\b`)
	compilerRe = regexp.MustCompile(`xcrun: error|/var/empty/lunafold|DEVELOPER_DIR|No Xcode or CLT|active developer path`)
)

// failed says in the words of restore.Notes how a step failed. hosts are where the lock file has packages from.
func failed(step projectenv.Step, u needs.Unit, packages, apple bool, hosts []string) failure {
	f := failure{Kind: restore.NoTool, Name: step.What, Said: machine.Why(step.Err)}
	tail := ""
	var e *machine.ExitError
	if errors.As(step.Err, &e) {
		tail = e.Tail
	}
	var full *machine.NoRoom
	switch {
	case errors.As(step.Err, &full):
		f.Kind, f.Need = restore.NoRoom, full.Need
	case !packages:
	case !apple && compilerRe.MatchString(tail):
		f.Kind = restore.NoCompiler
	case u.Language == needs.Node && signInRe.MatchString(tail):
		f.Kind = restore.SignIn
		// A program's output alone names no place to sign in.
		if i := slices.IndexFunc(hosts, func(host string) bool { return strings.Contains(tail, "://"+host+"/") }); i >= 0 {
			f.Fix = "npm login --registry=https://" + hosts[i] + "/"
		} else if strings.Contains(tail, "://registry.npmjs.org/") {
			f.Fix = "npm login"
		}
	default:
		f.Kind, f.Name = restore.NotInstalled, string(u.Manager)
	}
	return f
}
