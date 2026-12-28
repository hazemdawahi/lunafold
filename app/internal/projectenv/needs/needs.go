// Package needs finds out from a project's own files what it needs to run (contracts/environment.md §2). It changes
// nothing, starts nothing and asks nobody.
package needs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// Needs is what a project asks for.
type Needs struct {
	Root     string // the project's folder, absolute
	Units    []Unit // the project's own folder first, then by depth and name
	Services []Service
	// Missing are the names in the example files that no environment file of the project has, first those that have no value
	// in the example either.
	Missing []Missing
	// Other is what Lunafold does not do, in words for the agent.
	Other []Found
	// Also are the languages of its parts that Lunafold does not prepare: "Ruby".
	Also []string
	// Setup says that the project has a .lunafold/setup.sh.
	Setup bool
}

// Missing is a name that has no value on this machine. Example says that the example file gives it one.
type Missing struct {
	Name    string
	Example bool
}

// Language is what a unit is written in.
type Language string

const (
	Node   Language = "node"
	Python Language = "python"
	Go     Language = "go"
)

// Manager is the program that installs a unit's packages.
type Manager string

const (
	Npm    Manager = "npm"
	Pnpm   Manager = "pnpm"
	Yarn   Manager = "yarn"
	Bun    Manager = "bun"
	Uv     Manager = "uv"  // a uv.lock, or a pyproject.toml without any lock file
	Pip    Manager = "pip" // requirements files or a setup.py; uv installs them
	Poetry Manager = "poetry"
	Pipenv Manager = "pipenv"
	GoMod  Manager = "go"
)

// Unit is one folder whose packages are installed as one: a package, a workspace or a module.
type Unit struct {
	Folder   string // below Root, with slashes; "" is Root
	Language Language
	// Asked is the version as the file says it ("22", "lts/*", ">=3.14,<4.0"), "" when none does; AskedIn is that file.
	Asked, AskedIn string
	// Hint is the Python that a Dockerfile builds on ("3.12"), "" when none says it. It counts only inside of Asked.
	Hint    string
	Manager Manager
	// ManagerVersion is exact, "" when the project names none; ManagerHash is what packageManager has after its "+", and
	// ManagerAsked a range of versions, when only that is named.
	ManagerVersion, ManagerHash, ManagerAsked string
	// Volta says that package.json names that version in its "volta", which Installs leaves out.
	Volta bool
	// Members are the patterns of the folders that belong to the unit, when it is a workspace of packages.
	Members []string
	// Lock is the lock file, below Root; "" when there is none.
	Lock string
	// Reads are the files that decide what the install makes, below Root, sorted, Lock among them. For Pip they hold the
	// requirements files in the order of the command.
	Reads []string
}

// Kind is a kind of service.
type Kind string

const (
	Postgres Kind = "postgres"
	Redis    Kind = "redis"
	// The two that are found and named in Other, not started: no Service has them.
	MySQL   Kind = "mysql"
	MongoDB Kind = "mongodb"
)

var titles = map[Kind]string{Postgres: "Postgres", Redis: "Redis", MySQL: "MySQL", MongoDB: "MongoDB", "": "database"}

// Title is the kind in words.
func (k Kind) Title() string { return titles[k] }

// Service is a database at an address of this machine, as the project has it.
type Service struct {
	Kind     Kind
	Asked    string // the version of the Compose file's image, "" when unknown
	Port     int
	User     string // "" when the address names none: its client takes the name of the system's user
	Password Secret
	Database string // Redis: the number, "" when the address names none
	// Extensions are those that the Compose file's image is made for: "vector", "postgis", "timescaledb".
	Extensions []string
	From       string // where the address stands, without its value: "DATABASE_URL in .env"
	// Guessed: only an example file names it, or a Compose service without a port on this machine. A server starts it at its
	// usual port, a computer leaves it out.
	Guessed bool
}

// Secret is a value that no log, error or JSON shows.
type Secret string

func (Secret) String() string               { return "(hidden)" }
func (Secret) GoString() string             { return "(hidden)" }
func (Secret) MarshalText() ([]byte, error) { return []byte("(hidden)"), nil }

// Found is something of the project in one sentence, and the file that says it. A name from the file stands in it only when
// it matches [A-Za-z0-9._/-]{1,64}.
type Found struct{ What, In string }

// Look reads the project. get gives a value of one of its environment files on this machine, whose path is below the
// project's folder (".env", "web/.env.local"); nil knows none. It is asked for many names, so it keeps what it read. An
// error is a project folder that cannot be read or the end of ctx; anything else that cannot be read is said in Other.
func Look(ctx context.Context, project *os.Root, get func(file, name string) (string, bool)) (Needs, error) {
	if get == nil {
		get = func(string, string) (string, bool) { return "", false }
	}
	l := &look{project: project, get: get, folders: map[string]*folder{}, files: map[string][]byte{}, marks: map[mark]*above{}}
	var err error
	if l.n.Root, err = filepath.Abs(project.Name()); err != nil {
		return Needs{}, fmt.Errorf("the project's folder: %w", err)
	}
	if err := l.walk(ctx); err != nil {
		return Needs{}, err
	}
	l.units()
	l.services(ctx)
	l.others()
	if err := ctx.Err(); err != nil {
		return Needs{}, err
	}
	return l.n, nil
}

type look struct {
	project *os.Root
	get     func(file, name string) (string, bool)
	n       Needs
	order   []*folder // the project's own first, then by depth and name
	folders map[string]*folder
	files   map[string][]byte // what was read; nil could not be
	marks   map[mark]*above

	places []*place // the project's own folder first
}

// folder is a folder of the project, by its path below it, with the names in it, but for the folders
// that are known to be some.
type folder struct {
	path  string
	names map[string]bool
	cut   bool // it has more than names
}

// leftOut are folders that hold no unit of the project itself, beside those that begin with a dot.
var leftOut = []string{"node_modules", "venv", "__pycache__", "vendor", "third_party", "dist", "build", "out", "target", "docs",
	"example", "examples", "fixtures", "templates", "test", "testdata", "tests"}

func (l *look) walk(ctx context.Context) error {
	var projects []string
	defer func() {
		if len(projects) > 0 {
			l.say("", "The folder has other projects in it, and Lunafold prepares each when a session starts there: "+several(projects)+".")
		}
	}()
	level := []string{""}
	for depth := 0; depth <= machine.ProjectFolderDepth; depth++ {
		var below []string
		slices.Sort(level)
		for _, p := range level {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(l.order) == machine.ProjectFolderEntriesMax {
				l.say("", "The project has more folders than Lunafold looks through.")
				return nil
			}
			names, folders, err := l.list(p, depth < machine.ProjectFolderDepth)
			if err != nil {
				if p == "" {
					return fmt.Errorf("the project's folder: %w", err)
				}
				l.say(p, "The folder could not be read.")
				continue
			}
			if p != "" && (names[".git"] || slices.Contains(folders, ".git")) && l.other(p) {
				projects = append(projects, p)
				continue
			}
			f := &folder{path: p, names: names, cut: len(names)+len(folders) == machine.ProjectFolderEntriesMax}
			for _, name := range folders {
				if name[0] != '.' && !slices.Contains(leftOut, name) {
					below = append(below, path.Join(p, name))
				}
			}
			l.order = append(l.order, f)
			l.folders[p] = f
		}
		level = below
	}
	return nil
}

// other says whether a folder with a .git is a project of its own (state.md §17.1): a submodule belongs to the one around it,
// and a .git folder counts once it holds something of git.
func (l *look) other(p string) bool {
	git := path.Join(p, ".git")
	st, err := l.project.Lstat(git)
	switch {
	case err != nil:
		return false
	case st.Mode().IsRegular():
		b, _ := ReadFile(l.project, git)
		return !strings.Contains(string(b), "/modules/")
	case st.IsDir():
		_, err = l.project.Lstat(path.Join(git, "objects"))
		return err == nil || l.there(path.Join(git, "HEAD"))
	}
	return true
}

// list returns what is in a folder. The folders in it are told apart only on demand: that costs a call for each name.
func (l *look) list(p string, apart bool) (names map[string]bool, folders []string, err error) {
	d, err := l.project.OpenFile(cmp.Or(p, "."), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	defer d.Close()
	names = map[string]bool{}
	if !apart {
		all, err := d.Readdirnames(machine.ProjectFolderEntriesMax)
		for _, name := range all {
			names[name] = true
		}
		return names, nil, notEOF(err)
	}
	all, err := d.ReadDir(machine.ProjectFolderEntriesMax)
	for _, e := range all {
		if e.IsDir() {
			folders = append(folders, e.Name())
		} else {
			names[e.Name()] = true
		}
	}
	return names, folders, notEOF(err)
}

func notEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// first returns the path of the first of the names that is in the folder, "" when none is.
func (l *look) first(f *folder, names ...string) string {
	for _, name := range names {
		if l.has(f, name) {
			return path.Join(f.path, name)
		}
	}
	return ""
}

func (l *look) has(f *folder, name string) bool {
	return (f.names[name] || f.cut || strings.Contains(name, "/")) && l.there(path.Join(f.path, name))
}

// there says whether p is something other than a folder.
func (l *look) there(p string) bool {
	st, err := l.project.Lstat(p)
	return err == nil && !st.IsDir()
}

// read returns a file of the project once it is known to be there; one that cannot be read is said and is nil.
func (l *look) read(p string) []byte {
	b, ok := l.files[p]
	if !ok {
		var err error
		if b, err = ReadFile(l.project, p); err != nil {
			b = nil
			l.notRead(p)
		} else if b == nil {
			b = []byte{}
		}
		l.files[p] = b
	}
	return b
}

func (l *look) notRead(p string) {
	l.say(p, "Lunafold could not read this file and went on without it.")
}

// say puts a sentence into Other, once. What a project's file gave goes through shown first.
func (l *look) say(in, what string) {
	f := Found{What: what, In: shownPath(in)}
	if !slices.Contains(l.n.Other, f) && len(l.n.Other) < machine.ProjectNamesMax {
		l.n.Other = append(l.n.Other, f)
	}
}

const unnamed = "(a name that is not shown)"

var plainName = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,64}$`)

// shown is a name of the project as it may stand in a sentence for the agent.
func shown(name string) string {
	if plainName.MatchString(name) {
		return name
	}
	return unnamed
}

// shownPath is a file of the project in the same way: without its folders when they have odd names, "" when it has one too.
func shownPath(p string) string {
	if shown(p) == p {
		return p
	}
	if name := path.Base(p); p != "" && shown(name) == name {
		return ".../" + name
	}
	return ""
}

// several joins names for a sentence.
func several(names []string) string {
	const most = machine.ProjectNamesShownMax
	more := ""
	if len(names) > most {
		more = fmt.Sprintf(" and %d more", len(names)-most)
		names = names[:most]
	}
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = shown(n)
	}
	return strings.Join(out, ", ") + more
}

// mark is a folder that has a unit of a language, or a file of one that could not be read.
type mark struct {
	lang Language
	path string
}

// above is what a unit means for the folders below it.
type above struct {
	path    string
	unit    int             // its place in Units, -1 when it could not be read
	members []string        // the patterns of its workspace
	uses    map[string]bool // the modules of a go.work
}

// takes says whether a folder below belongs to the unit. One that could not be read may take it in.
func (a *above) takes(p string) bool {
	return a.unit < 0 || takesIn(a.members, strings.TrimPrefix(strings.TrimPrefix(p, a.path), "/"))
}

// upper is the nearest unit of the language in a folder above p, nil when there is none.
func (l *look) upper(lang Language, p string) *above {
	for p != "" {
		p = parent(p)
		if a := l.marks[mark{lang, p}]; a != nil {
			return a
		}
	}
	return nil
}

func parent(p string) string {
	if p = path.Dir(p); p == "." {
		return ""
	}
	return p
}

func (l *look) units() {
	for _, f := range l.order {
		l.node(f)
		l.python(f)
		l.golang(f)
	}
	for i := range l.n.Units {
		if u := &l.n.Units[i]; u.Manager != Pip {
			slices.Sort(u.Reads)
			u.Reads = slices.Compact(u.Reads)
		}
	}
	if most := machine.ProjectUnitsMax; len(l.n.Units) > most {
		var names []string
		for _, u := range l.n.Units[most:] {
			names = append(names, cmp.Or(u.Folder, "."))
		}
		l.say("", "Lunafold prepares only the first parts of this project. It left out "+several(names)+".")
		l.n.Units = l.n.Units[:most]
	}
}

// add keeps a unit and what it means for the folders below; u is nil for one that could not be read.
func (l *look) add(f *folder, lang Language, u *Unit) *above {
	a := &above{path: f.path, unit: -1}
	if u != nil {
		u.Folder, u.Language = f.path, lang
		a.unit, a.members = len(l.n.Units), u.Members
		l.n.Units = append(l.n.Units, *u)
	}
	l.marks[mark{lang, f.path}] = a
	return a
}

// below handles a folder below a unit of the same language: p is its file, locks its own lock files, and packages says that
// it lists some. The folder is a part of the unit's workspace, or left out without a lock file, or a unit of its own: then
// done is false.
func (l *look) below(f *folder, lang Language, p string, locks []string, packages bool) (done bool) {
	a := l.upper(lang, f.path)
	switch {
	case a == nil:
		return false
	case !a.takes(f.path):
		if len(locks) == 0 && packages {
			l.say(p, "It has no lock file and is in no workspace of the folder above it, so Lunafold does not install its packages.")
		}
		return len(locks) == 0
	case a.unit < 0:
		return len(locks) == 0
	}
	l.n.Units[a.unit].Reads = append(l.n.Units[a.unit].Reads, p)
	for _, lock := range locks {
		l.say(lock, "The folder belongs to the workspace above it, so Lunafold uses the lock file of the workspace and not this one.")
	}
	return true
}

// ask is a version that a file asks for.
type ask struct{ version, in string }

// asked returns the first version that can be read, from the folder and then from those above it.
func (l *look) asked(lang Language, p string, of func(*folder) []ask) ask {
	for ; ; p = parent(p) {
		for _, a := range of(l.folders[p]) {
			if a.version = strings.TrimSpace(a.version); a.version == "" {
				continue
			}
			if _, ok := Fits(lang, a.version, ""); ok || lang == Node && nodeName.MatchString(a.version) {
				return a
			}
			l.say(a.in, "Lunafold could not read the version of "+string(lang)+" that this file asks for.")
		}
		if p == "" {
			return ask{}
		}
	}
}

// toolFiles are the versions that asdf's and mise's files name for a tool.
func (l *look) toolFiles(f *folder, names ...string) (all []ask) {
	if p := l.first(f, ".tool-versions"); p != "" {
		for line := range strings.Lines(string(l.read(p))) {
			line, _, _ = strings.Cut(line, "#")
			if w := strings.Fields(line); len(w) > 1 && slices.Contains(names, w[0]) {
				all = append(all, ask{w[1], p})
			}
		}
	}
	for _, name := range []string{"mise.toml", ".mise.toml"} {
		if p := l.first(f, name); p != "" {
			t := l.toml(p)
			for _, n := range names {
				all = append(all, ask{cmp.Or(t.Get("tools", n), t.Get("tools", n, "version"), t.Get("tools", n, "0"), t.Get("tools", n, "0", "version")), p})
			}
		}
	}
	return all
}

// toml reads a TOML file; nil is one that could not be read, which is said.
func (l *look) toml(p string) Table {
	b := l.read(p)
	if b == nil {
		return nil
	}
	t, ok := ReadTOML(b)
	if !ok {
		l.notRead(p)
	}
	return t
}

// firstLine is the first line that has more than a comment.
func firstLine(b []byte) string {
	for line := range strings.Lines(strings.TrimPrefix(string(b), "\ufeff")) {
		line, _, _ = strings.Cut(line, "#")
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// others finds what Lunafold does not do.
func (l *look) others() {
	for _, o := range []struct {
		what, language string
		names          []string
	}{
		{"a part in Rust", "Rust", []string{"Cargo.toml"}},
		{"a part in Ruby", "Ruby", []string{"Gemfile"}},
		{"a part in PHP", "PHP", []string{"composer.json"}},
		{"a part in Java", "Java", []string{"pom.xml", "build.gradle", "build.gradle.kts"}},
		{"packages locked by PDM", "", []string{"pdm.lock"}},
		{"an environment of conda", "", []string{"environment.yml", "environment.yaml", "conda-lock.yml"}},
	} {
		for _, f := range l.order {
			p := l.first(f, o.names...)
			if p == "" || strings.HasPrefix(path.Base(p), "environment.") && !strings.Contains(string(l.read(p)), "dependencies:") {
				continue
			}
			l.say(p, "The project has "+o.what+". Lunafold does not prepare that.")
			if o.language != "" {
				l.n.Also = append(l.n.Also, o.language)
			}
			break
		}
	}
	if p := "supabase/config.toml"; l.there(p) {
		l.say(p, "The project uses a Supabase of its own, which its command line starts with Docker. Lunafold does not start it.")
	}
	if root := l.order[0]; len(l.n.Units) == 0 {
		for name := range root.names {
			if strings.HasSuffix(name, ".py") {
				l.say("", "The project has Python files and no list of the packages that they need, so Lunafold installs none.")
				break
			}
		}
	}
	for _, p := range []string{".devcontainer/devcontainer.json", ".devcontainer.json"} {
		if l.there(p) {
			l.say(p, "The project describes a dev container. Lunafold does not build it, but the file says what the project needs.")
		}
	}
	st, err := l.project.Lstat(".lunafold/setup.sh")
	l.n.Setup = err == nil && st.Mode().IsRegular()
}

// ErrNotRead is a file of the project that is no regular file or too big.
var ErrNotRead = errors.New("not a regular file, or too big")

// ReadFile reads a file of the project: through the root, so that no link leads out of it, never waiting on a pipe, and at
// most ProjectFileReadMaxBytes.
func ReadFile(project *os.Root, name string) ([]byte, error) {
	f, err := project.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > machine.ProjectFileReadMaxBytes {
		return nil, fmt.Errorf("%s: %w", name, ErrNotRead)
	}
	b, err := io.ReadAll(io.LimitReader(f, machine.ProjectFileReadMaxBytes+1))
	if err == nil && len(b) > machine.ProjectFileReadMaxBytes {
		err = fmt.Errorf("%s: %w", name, ErrNotRead)
	}
	return b, err
}
