package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/installed"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	envtools "github.com/hazemdawahi/lunafold/app/internal/projectenv/tools"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
)

// computerKeeper is the adapter that makes this computer's tool list.
type computerKeeper interface {
	SetComputer(contract.ToolingManifest)
}

// computerList writes down what the owner's next computer gets ready with: Homebrew's tools, the runtimes, and the lock
// files that this computer installed (environment.md §11.1, §11.2).
type computerList struct {
	d     *Daemon
	clock contract.Clock
	file  string
	home  string
	woken chan struct{}

	next   time.Duration       // of pass
	mem    listMemory          // the loop's own, as the next
	looked map[string]lookedAt // by the project's folder
}

// listMemory is state/installed.json.
type listMemory struct {
	Changed  string                 `json:"changed"` // homebrew.Changed at the last read
	Homebrew *contract.HomebrewList `json:"homebrew,omitempty"`
	Runtimes []contract.Runtime     `json:"runtimes,omitempty"`
	Units    map[string]unitMemory  `json:"units"` // by the space, a blank and the lock file's path
	// Databases are the notes of what ran in Docker, by wishKey.
	Databases map[string]contract.ListedDatabase `json:"databases,omitempty"`
}

// unitMemory is a lock file, the state of its packages when they were last looked at, and the last proof.
type unitMemory struct {
	SpaceID string                  `json:"spaceId"`
	Lock    string                  `json:"lock"` // in the space
	Seen    string                  `json:"seen"`
	Entry   *contract.InstalledLock `json:"entry,omitempty"`
}

// lookedAt are the units of a project, and its state when its files were read.
type lookedAt struct {
	files, used int64
	units       []needs.Unit
	also        []string // what the project needs beside its tools and packages

	// Of the computer that gets ready (readydatabases.go): the databases that the files name here, those of them that a Compose
	// file has, and the environment files that were asked, as they were then.
	services, composed []needs.Service
	values             map[string]string
}

func newComputerList(d *Daemon, clock contract.Clock) *computerList {
	l := &computerList{d: d, clock: clock, file: filepath.Join(d.opts.Paths.StateDir, "installed.json"), home: d.opts.Home,
		woken: make(chan struct{}, 1), looked: map[string]lookedAt{}}
	if data, err := os.ReadFile(l.file); err == nil && json.Unmarshal(data, &l.mem) != nil {
		l.mem = listMemory{}
	}
	if l.mem.Units == nil {
		l.mem.Units = map[string]unitMemory{}
	}
	return l
}

// wake has the list made again now.
func (l *computerList) wake() {
	select {
	case l.woken <- struct{}{}:
	default:
	}
}

// run keeps the list until ctx ends.
func (l *computerList) run(ctx context.Context) {
	if l.mem.Changed != "" {
		l.tell() // what was known before this start, so that no list goes up without it
	}
	for {
		next := time.Duration(contract.ComputerListMs) * time.Millisecond
		if l.d.Node.Engine.Awake() {
			next = l.pass(ctx)
		}
		t := l.clock.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-l.woken:
			t.Stop()
		case <-t.C():
		}
	}
}

// pass reads what changed, and says when to look again: soon while nobody can say which projects there are, and when an
// install of a moment ago is quiet.
func (l *computerList) pass(ctx context.Context) (next time.Duration) {
	l.next = contract.ComputerListMs * time.Millisecond
	before, _ := json.Marshal(l.mem)
	prefix, _ := homebrew.Find()
	if now := homebrew.Changed(prefix, l.home); now != l.mem.Changed {
		brew, runtimes := homebrew.Read(ctx, prefix, true), homebrew.Runtimes(ctx, l.home)
		if ctx.Err() != nil {
			return l.next
		}
		l.mem.Changed, l.mem.Homebrew, l.mem.Runtimes = now, brew, runtimes
	}
	l.projects(ctx)
	l.started()
	if after, err := json.Marshal(l.mem); err != nil || string(after) != string(before) {
		if err == nil {
			err = config.WriteFileAtomic(l.file, after, 0o600)
		}
		if err != nil {
			l.d.log.Warn("the list of this computer was not saved", "error", err.Error())
		}
		l.tell()
	}
	return l.next
}

// tell gives the list to the adapter, which sends it with the setup.
func (l *computerList) tell() {
	k, ok := l.d.Node.Adapter.(computerKeeper)
	if !ok {
		return
	}
	m := contract.ToolingManifest{Homebrew: l.mem.Homebrew, Runtimes: l.mem.Runtimes}
	for _, u := range l.mem.Units {
		if u.Entry != nil && !l.d.outside(u.SpaceID, u.Lock) {
			m.Installed = append(m.Installed, *u.Entry)
		}
	}
	slices.SortFunc(m.Installed, func(a, b contract.InstalledLock) int {
		return cmp.Or(cmp.Compare(b.At, a.At), cmp.Compare(a.SpaceID, b.SpaceID), cmp.Compare(a.Lock, b.Lock))
	})
	m.Databases = slices.SortedFunc(maps.Values(l.mem.Databases), func(a, b contract.ListedDatabase) int {
		return cmp.Or(cmp.Compare(b.At, a.At), cmp.Compare(wishKey(a.SpaceID, a), wishKey(b.SpaceID, b)))
	})
	m.Databases = slices.DeleteFunc(m.Databases, l.staysHere)
	m.Clean() // the oldest go first
	k.SetComputer(m)
}

// projects looks at the packages of every project, the one used last first.
func (l *computerList) projects(ctx context.Context) {
	teller, ok := l.d.Node.Syncer.(contract.RestoreTeller)
	if !ok {
		return
	}
	all, whole := l.d.syncs(teller)
	if !whole {
		l.next = contract.ComputerLookMs * time.Millisecond
		return
	}
	roots := map[string]string{}
	for _, s := range l.d.spaces() {
		roots[s.SpaceID] = s.Path
	}
	slices.SortStableFunc(all, func(a, b contract.ProjectRestore) int { return cmp.Compare(b.Used, a.Used) })
	ran := l.d.ready.ran(ctx)
	for _, p := range all {
		if root, here := roots[p.SpaceID]; here && ctx.Err() == nil {
			l.project(ctx, listed{p, root})
			l.databases(listed{p, root}, all, ran)
		}
	}
	l.forget(roots)
	for key, u := range l.mem.Units {
		root, here := roots[u.SpaceID]
		if _, err := os.Stat(root); here && err != nil {
			continue // a disk that is not there now
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(u.Lock))); !here || errors.Is(err, fs.ErrNotExist) || l.d.outside(u.SpaceID, u.Lock) {
			delete(l.mem.Units, key)
		}
	}
}

// listed is a project, and the folder of its space.
type listed struct {
	contract.ProjectRestore
	space string
}

// folderIn is the folder of a project on this disk. "" for the files outside every project, for a folder that is gone, and for
// one that is a link or lies behind one: the index has its files under other names.
func folderIn(space, at string) string {
	dir, err := machine.Folder(space, at)
	if err != nil {
		return ""
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); at == "" && err != nil {
		return ""
	}
	return dir
}

func (l *computerList) project(ctx context.Context, p listed) {
	dir := folderIn(p.space, p.Path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	at, ok := l.looked[dir]
	if !ok || at.files != p.Files || at.used != p.Used {
		n, err := needs.Look(ctx, root, nil)
		if err != nil {
			return
		}
		at = lookedAt{files: p.Files, used: p.Used, units: n.Units}
		l.looked[dir] = at
	}
	for _, u := range at.units {
		if ctx.Err() != nil {
			return
		}
		l.unit(ctx, p, root, u)
	}
}

// unit looks at the packages of a unit when they changed since, and nothing wrote them or the lock file for a while: then no
// install runs.
func (l *computerList) unit(ctx context.Context, p listed, root *os.Root, u needs.Unit) {
	seen, last, ok := installed.Seen(root, u)
	if !ok {
		return
	}
	uv := ""
	if u.Manager == needs.Uv {
		uv = l.uv()
		seen += uv
	}
	lock := path.Join(p.Path, u.Lock)
	key := p.SpaceID + " " + lock
	was := l.mem.Units[key]
	if was.Seen == seen {
		return
	}
	if wait := last.Add(contract.ComputerInstallQuietMs * time.Millisecond).Sub(l.clock.Now()); wait > 0 {
		l.next = min(l.next, wait)
		return
	}
	entry, ok := installed.Look(ctx, root, u, uv)
	if ctx.Err() != nil {
		return
	}
	now := unitMemory{SpaceID: p.SpaceID, Lock: lock, Seen: seen, Entry: was.Entry}
	if ok {
		entry.SpaceID, entry.Lock = p.SpaceID, lock
		seq, proves, known := l.proves(ctx, p, root, u, entry.At)
		if !known {
			l.next = contract.ComputerLookMs * time.Millisecond
			return // the index is not read
		}
		if entry.Seq = seq; entry.Manager != contract.LockUv {
			entry.Runtime = l.node(ctx)
		}
		if proves && entry.Valid() {
			now.Entry = &entry
		}
	}
	l.mem.Units[key] = now
}

// proves reports whether packages that were installed at a time say something of the files of the project, and seq is a
// commit after which no file that a server wrote was here then (§11.2, §11.3).
func (l *computerList) proves(ctx context.Context, p listed, root *os.Root, u needs.Unit, at int64) (seq int64, proves, known bool) {
	teller, ok := l.d.Node.Syncer.(contract.ProjectFilesTeller)
	if !ok {
		return 0, false, false
	}
	seq = l.d.Node.Syncer.AppliedSeq(p.SpaceID) // before the files: what comes meanwhile has a later one
	files, known := teller.ProjectFiles(ctx, p.SpaceID, p.Path, 0)
	proves = true
	if own, made := l.d.ready.made(projectKey(p.SpaceID, p.Path), root, u); made {
		if own == nil {
			return 0, false, known // the project's own part of the install was left out
		}
		seq = min(seq, *own)
	}
	for _, f := range files {
		name := nameKey(below(p.Path, f.Name))
		if isIn(name, nameKey(folderOf(u))) {
			proves = false // packages that came with the files
		}
		if !f.Strange {
			continue
		}
		// Its place on this disk tells when it came; one that nobody can ask came later.
		if came := machine.Changed(filepath.Join(p.space, filepath.FromSlash(f.Name))); came == 0 || came/int64(time.Millisecond) >= at {
			seq = min(seq, f.Version-1)
			proves = proves && !slices.ContainsFunc(u.Reads, func(read string) bool { return nameKey(read) == name })
		}
	}
	return max(seq, 0), proves, known
}

// uv is the program that is asked about a uv.lock: Lunafold's own, else the owner's, "" without one.
func (l *computerList) uv() string {
	own := filepath.Join(envtools.UvFolder(l.d.opts.Paths.Root), "uv")
	if _, err := exec.LookPath(own); err == nil {
		return own
	}
	return cmp.Or(l.program("uv"), firstProgram("uv", filepath.Join(l.home, ".local", "bin")))
}

// node is the version of this computer's Node, "" when nobody knows it.
func (l *computerList) node(ctx context.Context) string {
	program := l.program("node")
	if program == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, contract.ToolListTimeoutMs*time.Millisecond)
	defer cancel()
	out, err := proc.Output(ctx, contract.ProjectKillGraceMs*time.Millisecond, []string{"HOME=" + l.home, "PATH=/usr/bin:/bin"}, program, "--version")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
}

// program finds a program on the owner's PATH, without the folders that sync.
func (l *computerList) program(name string) string {
	for _, kv := range l.d.tools.env() {
		if list, ok := strings.CutPrefix(kv, "PATH="); ok {
			return firstProgram(name, filepath.SplitList(list)...)
		}
	}
	return ""
}

func firstProgram(name string, dirs ...string) string {
	for _, dir := range dirs {
		if at := filepath.Join(dir, name); filepath.IsAbs(dir) {
			if _, err := exec.LookPath(at); err == nil {
				return at
			}
		}
	}
	return ""
}
