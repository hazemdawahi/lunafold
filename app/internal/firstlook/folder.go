// Package firstlook finds what this computer knows before there is a hub (architecture.md §4.2): the agents on it, and the
// folders that setup may link (config.md §7, "The linked folder"). It writes nothing.
package firstlook

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The look ends before setupLookMs is over, because the program has to start and to print too: at probeFor the programs that
// were asked for their version are stopped, at lookFor nobody looks any more, and at lookEnd the answer is there.
const (
	probeFor = contract.SetupLookMs * time.Millisecond * 16 / 20
	lookFor  = contract.SetupLookMs * time.Millisecond * 17 / 20
	lookEnd  = contract.SetupLookMs * time.Millisecond * 18 / 20
)

// Options says where to look, and answers what this package does not know.
type Options struct {
	Cwd     string // the folder the person is in
	Folder  string // the folder that he named, or ""
	Home    string
	Environ []string
	Goos    string
	// Profiles are all agents: only those that are on are asked, but no agent's settings folder is ever linked.
	Profiles []contract.AgentProfile
	// SignedIn asks the agent at program whether it is signed in. It may take longer than the look, which does not wait then.
	// nil: no agent is asked.
	SignedIn func(p contract.AgentProfile, program string) (bool, error)
	// NoSessions: no file of an agent's sessions is opened, so nothing says which folders the person uses most.
	NoSessions bool
	// Disk reports whether the folder is on a disk that cannot hold a workspace (D-190).
	Disk func(folder string) bool
}

func (o Options) env(name string) (value string) {
	for _, kv := range o.Environ {
		// Windows tells `Path` and `PATH` not apart.
		if n, v, _ := strings.Cut(kv, "="); n == name || o.Goos == "windows" && strings.EqualFold(n, name) {
			value = v
		}
	}
	return value
}

// Look answers within setupLookMs. What was not seen by then is left out, and Complete is false. An error means that the
// disk of the home folder, or of the folder in question, does not answer at all.
func Look(ctx context.Context, o Options) (contract.FirstLook, error) {
	answer, done := context.WithTimeout(ctx, lookEnd)
	defer done()
	look, stop := context.WithTimeout(ctx, lookFor)
	defer stop()
	silent := errors.New("the disk does not answer")
	f, ok := try(look, func() *finder { return newFinder(o) })
	if !ok {
		return contract.FirstLook{}, cmp.Or(ctx.Err(), silent)
	}
	type asked struct {
		agents []contract.LookAgent
		all    bool
	}
	agents := make(chan asked, 1)
	go func() {
		list, all := askAgents(look, answer, o, f.spaces)
		agents <- asked{list, all}
	}()
	out, ok := try(answer, func() contract.FirstLook { return f.find(look) })
	if !ok {
		return contract.FirstLook{}, cmp.Or(ctx.Err(), silent)
	}
	a := <-agents
	out.Agents, out.Complete = a.agents, out.Complete && a.all
	return out, nil
}

// each calls do for all of in, several at a time, and hands what came back to took, one at a time. It ends with ctx: a call
// that hangs is left behind, and false says that something did not come.
func each[In, Out any](ctx context.Context, in []In, do func(In) Out, took func(Out)) bool {
	todo, done := make(chan In, len(in)), make(chan Out, len(in))
	for _, i := range in {
		todo <- i
	}
	close(todo)
	for range min(contract.SetupLookAtOnce, len(in)) {
		go func() {
			for i := range todo {
				if ctx.Err() != nil {
					return
				}
				done <- do(i)
			}
		}()
	}
	for range in {
		var out Out
		select {
		case out = <-done:
		case <-ctx.Done():
			select {
			case out = <-done:
			default:
				return false
			}
		}
		took(out)
	}
	return true
}

// try is each for one call.
func try[Out any](ctx context.Context, do func() Out) (out Out, ok bool) {
	ok = each(ctx, []func() Out{do}, func(do func() Out) Out { return do() }, func(o Out) { out = o })
	return out, ok
}

// project is a repository, or a folder outside of one where a session was started.
type project struct {
	root string
	repo bool
	// folder is what has to be linked for it: root, or the folder that holds a worktree and its repository.
	folder string
	// place is the folder that led to it: that of a worktree, else root.
	place string
	used  int64 // when the newest session in it was last written to, in nanoseconds
}

// finder knows the folders of one look.
type finder struct {
	o        Options
	home     string // as the environment names it
	realHome string // where that leads
	cwd      string
	uid      uint32
	open     func(dir string) (*os.File, error)

	// The folders that say which others are never linked.
	above      []step // the home folder and all above it
	temporary  []fs.FileInfo
	settings   [][]step    // of the agents, each with all above it
	library    fs.FileInfo // where the system keeps what belongs to the apps
	whole      []fs.FileInfo
	projectsAt string // the folder that a Linux desktop made for projects, or ""

	mine   *project // the repository you are in, when it may be linked
	spaces []string // the folders whose programs are not the person's

	// Only find and Projects change these.
	used   []project          // where the person used an agent, the newest first
	places map[string]project // all projects that were seen, by their place
	tucked []project          // the repositories in hidden folders right below one that was walked: they go up, and count nowhere else
	loose  map[string]bool    // the folders outside of a repository with a file in them
}

func newFinder(o Options) *finder {
	f := &finder{o: o, home: filepath.Clean(o.Home), uid: uint32(os.Getuid()), open: os.Open, places: map[string]project{}, loose: map[string]bool{}}
	f.realHome = real(f.home)
	f.above = append(up(f.home), up(f.realHome)...)
	temporary := []string{o.env("TMPDIR"), "/tmp", "/var/tmp", "/var/folders"}
	if o.Goos == "windows" {
		temporary = []string{o.env("TEMP"), o.env("TMP"), filepath.Join(o.env("SystemRoot"), "Temp")}
	}
	for _, dir := range temporary {
		if info := stat(dir); at(f.above, info) < 0 { // in one that holds the home folder is all that the person has
			f.temporary = append(f.temporary, info)
		}
	}
	for _, p := range o.Profiles {
		for _, dir := range f.settingsOf(p) {
			f.settings = append(f.settings, up(dir), up(real(dir)))
		}
	}
	switch o.Goos {
	case "darwin":
		f.library = stat(filepath.Join(f.home, "Library"))
	case "windows":
		f.library = stat(filepath.Join(f.home, "AppData"))
	}
	for _, dir := range f.personal() {
		f.whole = append(f.whole, stat(dir))
	}

	f.cwd = f.shown(real(o.Cwd))
	if p, ok := f.repository(f.cwd); ok {
		f.spaces = []string{p.place, p.root}
		if f.refusal(p.folder, false) == "" {
			f.mine = &p
		}
	} else if f.refusal(f.cwd, false) == "" {
		f.spaces = []string{f.cwd}
	}
	if o.Folder != "" {
		f.spaces = append(f.spaces, o.Folder)
	}
	return f
}

// settingsOf are the folders with an agent's settings: the usual one, and the last one is where they are now.
func (f *finder) settingsOf(p contract.AgentProfile) (dirs []string) {
	if rest, ok := strings.CutPrefix(p.Home.Dir, "~/"); ok {
		dirs = append(dirs, filepath.Join(f.home, rest))
	}
	if dir := f.o.env(p.Home.DirEnv); filepath.IsAbs(dir) {
		dirs = append(dirs, filepath.Clean(dir))
	}
	return dirs
}

// personal are the folders with a person's things of all kinds: the ones that the system makes for him, also as a Linux
// desktop calls them in his language, and those that a cloud's program syncs.
func (f *finder) personal() (dirs []string) {
	for _, name := range []string{"Documents", "Desktop", "Downloads", "Pictures", "Music", "Movies", "Videos", "Public"} {
		dirs = append(dirs, filepath.Join(f.home, name))
	}
	named := filepath.Join(cmp.Or(f.o.env("XDG_CONFIG_HOME"), filepath.Join(f.home, ".config")), "user-dirs.dirs")
	for line := range strings.Lines(string(head(real(named), 8192))) {
		name, dir, _ := strings.Cut(strings.TrimSpace(line), "=")
		dir = strings.Trim(dir, `"`)
		if rest, ok := strings.CutPrefix(dir, "$HOME"); ok {
			dir = f.home + rest
		}
		switch {
		case !strings.HasPrefix(name, "XDG_") || !filepath.IsAbs(dir):
		case name == "XDG_PROJECTS_DIR":
			f.projectsAt = filepath.Clean(dir)
		default:
			dirs = append(dirs, dir)
		}
	}
	_, entries := f.list(f.home)
	for _, e := range entries {
		for _, name := range []string{"Dropbox", "OneDrive", "Google Drive", "My Drive", "Nextcloud", "ownCloud", "Sync", "MEGA", "pCloudDrive", "Insync", "Proton Drive", "Box"} {
			if rest, ok := strings.CutPrefix(e.Name(), name); ok && (rest == "" || rest[0] == ' ') { // "OneDrive - Acme"
				dirs = append(dirs, filepath.Join(f.home, e.Name()), filepath.Join(f.home, e.Name(), "My Drive"))
			}
		}
	}
	return dirs
}

// find answers for the folders.
func (f *finder) find(ctx context.Context) contract.FirstLook {
	if !f.o.NoSessions {
		f.sessions(ctx)
	}
	if f.mine != nil {
		f.saw(*f.mine)
	}
	out := contract.FirstLook{Folders: []contract.LookFolder{}}
	offer := func(p string, why contract.FolderWhy) {
		if p != "" && !slices.ContainsFunc(out.Folders, func(l contract.LookFolder) bool { return l.Path == p }) {
			out.Folders = append(out.Folders, contract.LookFolder{Path: p, Why: why})
		}
	}
	if f.o.Folder != "" {
		p := f.spelled(filepath.Clean(f.o.Folder))
		if why := f.refusal(p, false); why != "" {
			out.Refused = &contract.RefusedFolder{Path: p, Why: why}
		} else {
			offer(p, contract.FolderNamed)
		}
		f.walk(ctx, f.offered(out))
	} else {
		if f.mine != nil {
			offer(f.around(*f.mine), contract.FolderAround)
			why := contract.FolderRepository
			if f.mine.folder != f.mine.root {
				why = contract.FolderAround
			}
			offer(f.mine.folder, why)
		} else if why := f.refusal(f.cwd, false); why == "" {
			offer(f.cwd, contract.FolderHere)
		} else {
			out.Refused = &contract.RefusedFolder{Path: f.cwd, Why: why}
		}
		usual, fresh := f.usual(), f.fresh()
		used, asked := f.mostUsed(usual)
		offer(used, contract.FolderMostUsed)
		f.walk(ctx, append(append(f.offered(out), usual...), asked, fresh))
		best, most := "", 0
		for _, dir := range usual {
			if n := f.repositories(dir); n > most {
				best, most = dir, n
			}
		}
		offer(best, contract.FolderUsualName)
		offer(asked, contract.FolderMostUsed)
		offer(fresh, contract.FolderNew)
	}
	for i, dir := range f.offered(out) {
		l := &out.Folders[i]
		if l.Projects = len(f.units(dir)); f.places[dir].repo {
			l.Projects++
		}
		if n := slices.IndexFunc(f.used, func(p project) bool { return within(p.root, dir) }); n >= 0 {
			l.LastProject = &f.used[n].root
		}
	}
	out.Complete = ctx.Err() == nil
	return out
}

// offered are the places of the offered folders: one that was named may be a link.
func (f *finder) offered(out contract.FirstLook) (dirs []string) {
	for _, l := range out.Folders {
		dirs = append(dirs, f.shown(real(l.Path)))
	}
	return dirs
}

// around is the folder above the project you are in that holds the most used projects beside it, "" when none holds more
// than its own folder does. Of equal ones it is the deepest.
func (f *finder) around(mine project) (best string) {
	others := func(dir string) (n int) {
		for _, p := range f.used {
			if p.root != mine.root && within(p.folder, dir) {
				n++
			}
		}
		return n
	}
	most := others(mine.folder)
	for dir := filepath.Dir(mine.folder); f.below(dir); dir = filepath.Dir(dir) {
		if n := others(dir); n > most && f.refusal(dir, true) == "" {
			best, most = dir, n
		}
	}
	return best
}

// mostUsed is the folder that holds the most used projects. Of those that hold the same ones it is the deepest, of others
// the one used last. asked is the same for a folder where none of them is a repository and that lies in no usual one: an
// agent that only answered questions there can have been asked about private things.
func (f *finder) mostUsed(usual []string) (used, asked string) {
	most := map[*string]int{}
	for _, p := range f.used {
		for dir := p.folder; f.below(dir); dir = filepath.Dir(dir) {
			n, best := 0, &asked
			if slices.ContainsFunc(usual, func(u string) bool { return within(dir, u) }) {
				best = &used
			}
			for _, other := range f.used {
				if within(other.folder, dir) {
					n++
					if other.repo {
						best = &used
					}
				}
			}
			if n > most[best] && f.refusal(dir, true) == "" {
				*best, most[best] = dir, n
			}
		}
	}
	return used, asked
}

// usual are the folders of the home folder in which many people keep their projects, in large letters too, and the one that
// a Linux desktop made for them. A link does not count: it can lead into a folder for which the system would ask the person.
func (f *finder) usual() (dirs []string) {
	_, entries := f.list(f.home)
	for _, name := range []string{"dev", "code", "projects", "src", "Developer", "repos", "git", "work"} {
		for _, e := range entries {
			if p := filepath.Join(f.home, e.Name()); e.IsDir() && strings.EqualFold(e.Name(), name) && f.refusal(p, true) == "" {
				dirs = append(dirs, p)
			}
		}
	}
	if f.below(f.projectsAt) && f.refusal(f.projectsAt, true) == "" {
		dirs = append(dirs, f.projectsAt)
	}
	return dirs
}

// fresh is the folder that setup makes when there is no other. One of that name may be there already.
func (f *finder) fresh() string {
	p := filepath.Join(f.home, "my-workspace")
	for i, dir := 2, p; ; i++ {
		if _, err := os.Lstat(dir); err != nil || f.refusal(dir, true) == "" {
			return dir
		}
		dir = p + "-" + strconv.Itoa(i)
	}
}

// repositories counts those that were seen in the folder dir, with dir itself when it is one.
func (f *finder) repositories(dir string) int {
	roots := map[string]bool{}
	for place, p := range f.places {
		if within(place, dir) && p.repo {
			roots[p.root] = true
		}
	}
	return len(roots)
}

// units are what syncs as one in the folder dir, each with the time of the newest session in it, 0 for none: the repositories
// that were seen, a worktree with its own, and the folders directly below dir with a file or a session outside of one.
func (f *finder) units(dir string, more ...project) map[string]int64 {
	found, used := map[string]int64{}, map[string]int64{}
	for _, p := range f.used {
		used[p.root] = p.used
	}
	add := func(p project) {
		at := p.root
		switch {
		case p.place == dir || !within(p.place, dir):
			return
		case !p.repo:
			name, _, _ := strings.Cut(strings.TrimPrefix(p.place[len(dir):], separator), separator)
			at = filepath.Join(dir, name)
		case !within(at, dir): // a worktree whose repository lies elsewhere
			at = p.place
		}
		if at != dir {
			found[at] = max(found[at], used[p.root])
		}
	}
	for _, p := range f.places {
		add(p)
	}
	for _, p := range more {
		add(p)
	}
	for p := range f.loose {
		add(project{root: p, place: p})
	}
	return found
}

func (f *finder) saw(p project) {
	f.places[p.place] = p
	if p.place != p.root {
		p.place = p.root
		f.places[p.root] = p
	}
}

// folder is one that the walk goes to, on the disk that it must be on; 0 is any, which only those have where it begins.
type folder struct {
	path   string
	disk   uint64
	tucked bool // in a hidden folder
}

// walk looks for repositories in dirs, the nearest ones first, and for files outside of them. It goes into no repository or
// node_modules and not to another disk. Of the hidden folders it goes into those right below dirs, after all others.
func (f *finder) walk(ctx context.Context, dirs []string) {
	type seen struct {
		folder
		repo  *project
		loose bool
		in    []folder
	}
	var todo, last []folder
	for _, dir := range dirs {
		todo = append(todo, folder{path: dir})
	}
	been := map[string]bool{}
	for len(todo)+len(last) > 0 {
		if len(todo) == 0 {
			todo, last = last, nil
		}
		todo = slices.DeleteFunc(todo, func(d folder) bool {
			again := been[d.path]
			been[d.path] = true
			return again
		})
		var next []folder
		all := each(ctx, todo, func(d folder) (s seen) {
			s.folder = d
			info, entries := f.list(d.path)
			if info == nil || d.disk != 0 && d.disk != disk(d.path, info) {
				return s
			}
			if slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == ".git" }) {
				if p, ok := f.repository(d.path); ok {
					s.repo = &p
					return s
				}
			}
			here := disk(d.path, info)
			for _, e := range entries {
				hidden := strings.HasPrefix(e.Name(), ".")
				switch {
				case !e.IsDir():
					s.loose = s.loose || !litter(e.Name())
				case e.Name() != "node_modules" && (!hidden || d.disk == 0):
					s.in = append(s.in, folder{filepath.Join(d.path, e.Name()), here, d.tucked || hidden})
				}
			}
			return s
		}, func(s seen) {
			switch {
			case s.repo != nil && s.tucked:
				f.tucked = append(f.tucked, *s.repo)
			case s.repo != nil:
				f.saw(*s.repo)
			case s.loose:
				f.loose[s.path] = true
			}
			for _, d := range s.in {
				if d.tucked && !s.tucked {
					last = append(last, d)
				} else {
					next = append(next, d)
				}
			}
		})
		if !all {
			return
		}
		todo = next
	}
}

// litter reports whether a system leaves a file of this name behind by itself.
func litter(name string) bool {
	return name == ".DS_Store" || name == "Thumbs.db" || name == "desktop.ini" || strings.HasPrefix(name, "._")
}

// list opens the folder dir; info is nil when that does not work.
func (f *finder) list(dir string) (info fs.FileInfo, entries []fs.DirEntry) {
	d, err := f.open(dir)
	if err != nil {
		return nil, nil
	}
	defer d.Close()
	if info, err = d.Stat(); err != nil {
		return nil, nil
	}
	entries, _ = d.ReadDir(-1)
	return info, entries
}

// repository is the repository at or above the folder p. The home folder, and what is above it, counts as none. A submodule
// belongs to the repository around it, a worktree to its own.
func (f *finder) repository(p string) (project, bool) {
	inner := ""
	for dir, last := p, ""; dir != last && !within(f.home, dir); dir, last = filepath.Dir(dir), dir {
		info, err := os.Stat(filepath.Join(dir, ".git"))
		switch {
		case err != nil:
		case info.IsDir():
			return project{root: dir, repo: true, folder: dir, place: dir}, true
		case info.Mode().IsRegular():
			root, submodule := f.gitFile(dir)
			if !submodule {
				return f.worktree(dir, root), true
			}
			inner = dir
		}
	}
	return project{root: inner, repo: true, folder: inner, place: inner}, inner != ""
}

// gitFile reads the .git file of the folder dir: root is the repository of a worktree, else dir.
func (f *finder) gitFile(dir string) (root string, submodule bool) {
	from := func(base, file, start string) string {
		line, _, _ := strings.Cut(string(head(filepath.Join(base, file), 4096)), "\n")
		p, ok := strings.CutPrefix(line, start)
		if p = strings.TrimSpace(p); !ok || p == "" || strings.ContainsFunc(p, unicode.IsControl) {
			return ""
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(base, p)
		}
		return filepath.Clean(p)
	}
	git := from(dir, ".git", "gitdir:")
	if git == "" {
		return dir, false
	}
	common := from(git, "commondir", "")
	if common == "" {
		return dir, strings.Contains(filepath.ToSlash(git), "/modules/")
	}
	common = f.shown(real(common))
	// The repository of a worktree is the folder with the .git that they share, also when that is only a file which leads to
	// a bare one beside it.
	if before, _, ok := strings.Cut(common+separator, separator+".git"+separator); ok {
		return cmp.Or(before, separator), false
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(common), ".git")); err == nil {
		return filepath.Dir(common), false
	}
	return common, false
}

// worktree is the project of the worktree at place. Git needs both, so the deepest folder that holds both is the one to link.
// Where that cannot be linked, the worktree stands for itself.
func (f *finder) worktree(place, root string) project {
	dir := place
	for !within(root, dir) {
		dir = filepath.Dir(dir)
	}
	switch {
	case within(place, root) && !within(f.home, root):
		return project{root: root, repo: true, folder: root, place: place}
	case f.below(dir) && f.refusal(dir, true) == "":
		return project{root: root, repo: true, folder: dir, place: place}
	}
	return project{root: place, repo: true, folder: place, place: place}
}

// refusal says why the folder p is never linked, "" for one that may be. It asks p and the place that p leads to, by what
// the folders on the way are and not by how they are written: a disk may fold names. found: the person neither named the
// folder nor is in it.
func (f *finder) refusal(p string, found bool) contract.FolderRefusal {
	info, err := os.Stat(p)
	switch {
	case errors.Is(err, fs.ErrPermission):
		return contract.RefusedNotYours
	case err != nil:
		return contract.RefusedMissing
	case !info.IsDir():
		return contract.RefusedNotAFolder
	}
	ways := [][]step{up(p)}
	if leads := real(p); leads != p {
		ways = append(ways, up(leads))
	}
	either := func(is func(way []step) bool) bool { return slices.ContainsFunc(ways, is) }
	switch {
	case either(func(way []step) bool { return at(f.above, way[0].info) >= 0 }):
		return contract.RefusedHome
	case either(func(way []step) bool {
		return slices.ContainsFunc(f.temporary, func(t fs.FileInfo) bool { return at(way, t) >= 0 })
	}):
		return contract.RefusedTemporary
	case either(func(way []step) bool {
		return slices.ContainsFunc(f.settings, func(s []step) bool {
			return at(way, s[0].info) >= 0 || !f.hidden(s) && at(s, way[0].info) >= 0
		})
	}):
		return contract.RefusedAgentSettings
	case either(f.hidden):
		return contract.RefusedHidden
	case either(func(way []step) bool {
		return at(way, f.library) >= 0 && at(way, stat(filepath.Join(f.home, "Library/Mobile Documents/com~apple~CloudDocs"))) < 1
	}):
		return contract.RefusedLibrary
	case either(func(way []step) bool {
		return slices.ContainsFunc(f.whole, func(w fs.FileInfo) bool { return os.SameFile(w, way[0].info) })
	}):
		return contract.RefusedWhole
	case f.o.Disk(p):
		return contract.RefusedDisk
	case !usable(p), found && !ownedBy(p, info, f.uid):
		return contract.RefusedNotYours
	}
	return ""
}

// hidden reports whether the first folder below the home folder on this way is a hidden one.
func (f *finder) hidden(way []step) bool {
	home := at(way, f.above[0].info)
	return home > 0 && strings.HasPrefix(filepath.Base(way[home-1].path), ".")
}

// stat is what p leads to, nil for nothing.
func stat(p string) fs.FileInfo {
	info, _ := os.Stat(p)
	return info
}

// step is a folder on the way from one up to the root of the disk; info is nil for one that is not there.
type step struct {
	path string
	info fs.FileInfo
}

func up(p string) (way []step) {
	for {
		way = append(way, step{p, stat(p)})
		dir := filepath.Dir(p)
		if dir == p {
			return way
		}
		p = dir
	}
}

// at is where a folder is on the way, -1 for nowhere.
func at(way []step, folder fs.FileInfo) int {
	return slices.IndexFunc(way, func(s step) bool { return os.SameFile(s.info, folder) })
}

// spelled is p as the disk spells it. One that folds names opens ~/Dev for ~/dev, and the agents name what is there.
func (f *finder) spelled(p string) string {
	dir, name := filepath.Dir(p), filepath.Base(p)
	if dir == p || p == f.home {
		drive := filepath.VolumeName(p) // "c:" for a person, "C:" for Windows and the agents
		return strings.ToUpper(drive) + p[len(drive):]
	}
	dir = f.spelled(dir)
	p = filepath.Join(dir, name)
	there, err := os.Lstat(p)
	if err != nil {
		return p
	}
	_, entries := f.list(dir)
	if slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == name }) {
		return p
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && os.SameFile(info, there) {
			return filepath.Join(dir, e.Name())
		}
	}
	return p
}

// real is the place that p leads to, p itself when there is none.
func real(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// shown is a real path as the person writes it: his home folder may be a link.
func (f *finder) shown(p string) string {
	if within(p, f.realHome) {
		return filepath.Join(f.home, p[len(f.realHome):])
	}
	return p
}

// below reports whether p is strictly below the home folder.
func (f *finder) below(p string) bool { return p != f.home && within(p, f.home) }

const separator = string(filepath.Separator)

// within reports whether p is dir or below it. Windows folds names.
func within(p, dir string) bool {
	if runtime.GOOS == "windows" {
		p, dir = strings.ToLower(p), strings.ToLower(dir)
	}
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, separator)+separator)
}
