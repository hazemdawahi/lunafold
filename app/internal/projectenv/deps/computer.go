package deps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/tools"
)

// A person's own computer (contracts/environment.md §11.4).

// Here installs the packages of a unit on a person's own computer: in the copy of the project that may names, where nobody
// else writes. From there they go into the project at root in one step, so an end in the middle leaves nothing of them.
func Here(ctx context.Context, m machine.Machine, root string, u needs.Unit, with []tools.Tool, may machine.Allowed) (Done, error) {
	to, err := machine.Folder(root, u.Folder)
	if err != nil {
		return Done{}, err
	}
	dir, err := machine.Folder(may.Copy, u.Folder)
	if err != nil {
		return Done{}, err
	}
	j := newJob(m, may.Copy, u, with, dir)
	j.project, j.to, j.may = root, to, may
	if may.Bytes > 0 {
		j.room = may.Bytes / 100 * contract.ComputerInstallRoomPercent
	}
	if err := m.Room(j.room, to); err != nil { // it can be another disk than the copy's
		return Done{}, err
	}
	// So that a script which asks git, or sets something in it, never finds a repository above the copy.
	for _, name := range []string{"objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(may.Copy, ".git", name), 0o700); err != nil {
			return Done{}, err
		}
	}
	if err := os.WriteFile(filepath.Join(may.Copy, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		return Done{}, err
	}
	var before map[string]bool
	if may.Whole {
		if before, err = j.files(); err != nil {
			return Done{}, err
		}
	}
	name := "node_modules"
	if u.Language == needs.Python {
		name = ".venv"
		err = j.pythonHere(ctx)
	} else {
		err = j.nodeHere(ctx)
	}
	if err != nil {
		return Done{}, err
	}
	state, err := j.place(ctx, name)
	if err == nil && state == machine.Made && may.Whole {
		err = j.bring(ctx, before)
	}
	return Done{State: state}, err
}

// Alone leaves in a copy, which has the files that the unit reads and no others, only what names the packages: no script of
// the project is in it. What a package of the project gives as a program is an empty file there, for its link.
func Alone(root string, u needs.Unit) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, name := range u.Reads {
		if path.Base(name) != "package.json" {
			continue
		}
		b, err := needs.ReadFile(r, name)
		if err != nil {
			return err
		}
		bare, bins, ok := needs.Bare(b)
		if !ok {
			return fmt.Errorf("%s names programs that only its folder has", name)
		}
		if err := r.WriteFile(filepath.FromSlash(name), bare, 0o600); err != nil {
			return err
		}
		for _, bin := range bins {
			at := filepath.FromSlash(path.Join(path.Dir(name), bin))
			if _, err := r.Lstat(at); err == nil || !filepath.IsLocal(at) {
				continue
			}
			if err := r.MkdirAll(filepath.Dir(at), 0o700); err != nil {
				return err
			}
			if err := r.WriteFile(at, nil, 0o700); err != nil {
				return err
			}
		}
	}
	return nil
}

// Own is a part of a unit's install that is code of the project, and that an install of the packages alone leaves out.
type Own struct {
	Name, Line string // "postinstall", or "packages/a: prepare", and what it runs
	Needed     bool   // the project may not start without it
}

// OwnPart lists them for a unit of the project at root, whose packages may be there or not.
func OwnPart(root string, u needs.Unit) (all []Own) {
	j := &job{root: root, u: u}
	if u.Manager == needs.Uv && u.Lock != "" {
		if needs.PinsOf(u, []byte(j.read(u.Lock))).Own {
			all = append(all, Own{path.Join(".", u.Folder), "uv sync --frozen", true})
		}
		return all
	}
	for _, name := range u.Reads {
		folder, err := filepath.Rel(filepath.FromSlash("/"+u.Folder), filepath.FromSlash("/"+path.Dir(name)))
		if err != nil || path.Base(name) != "package.json" {
			continue
		}
		before := ""
		if folder != "." {
			before = filepath.ToSlash(folder) + ": "
		}
		for _, s := range needs.Scripts([]byte(j.read(name))) {
			all = append(all, Own{before + s[0], s[1], !husky.MatchString(strings.TrimSpace(s[1]))})
		}
	}
	if u.Language != needs.Node {
		return all
	}
	// The client of Prisma 6 and older is made of the project's schema when its package installs. pnpm links the package.
	client := strings.TrimPrefix(u.Folder+"/node_modules/@prisma/client/", "/")
	for _, schema := range []string{"prisma/schema.prisma", "schema.prisma", j.own(".").Prisma.Schema} {
		if schema != "" && j.read(j.in(schema)) != "" && len(needs.Scripts([]byte(j.read(client+"package.json")))) > 0 && j.read(client+"../../.prisma/client/schema.prisma") == "" {
			return append(all, Own{"@prisma/client", "prisma generate", true})
		}
	}
	return all
}

// Typed is the whole install of a unit as its owner would type it in its folder: what Here runs, without the words that are
// only for the place and the peace.
func Typed(u needs.Unit) string {
	with, without := "--frozen-lockfile", ""
	switch u.Manager {
	case needs.Npm:
		if u.Lock != "" {
			return "npm ci"
		}
		return "npm install --no-package-lock"
	case needs.Pnpm:
		without = "--no-lockfile"
	case needs.Bun:
		without = "--no-save"
	case needs.Yarn:
		if v := u.ManagerVersion; v != "" && !strings.HasPrefix(v, "1.") {
			with = "--immutable"
		}
		without = "--no-lockfile"
	case needs.Uv:
		if u.Lock != "" {
			return "uv sync --frozen"
		}
		return "uv pip install -r pyproject.toml"
	case needs.Pip:
		return "uv pip install -r " + strings.Join(u.Reads, " -r ")
	case needs.Pipenv:
		return "pipenv sync --dev"
	default:
		return string(u.Manager) + " install"
	}
	if u.Lock == "" {
		with = without
	}
	return string(u.Manager) + " install " + with
}

// nodeHere runs the manager's own command as its owner would, without a change to the lock file.
func (j *job) nodeHere(ctx context.Context) error {
	pick := func(with, without string) string {
		if j.u.Lock != "" {
			return with
		}
		return without
	}
	env, quiet, args := slices.Clone(calm), "--ignore-scripts", []string(nil)
	switch j.u.Manager {
	case needs.Npm:
		args = []string{"npm", "ci"}
		if j.u.Lock == "" {
			args = []string{"npm", "install", "--no-package-lock"}
		}
		args = append(args, "--prefix", j.dir, "--no-audit", "--no-fund", "--no-update-notifier")
	case needs.Pnpm:
		// Else the copy's folder stands in each program of node_modules/.bin, and pnpm 11 ends badly when a package has an
		// install script that nobody allowed.
		args = []string{"pnpm", "install", pick("--frozen-lockfile", "--no-lockfile"), "--config.extend-node-path=false", "--config.strict-dep-builds=false"}
		if j.read(j.in("pnpm-workspace.yaml")) == "" {
			args = append(args, "--ignore-workspace") // of one that lies above the copy
		}
		if j.before("11.0.0") {
			env = append(env, "npm_config_manage_package_manager_versions=false")
		} else {
			env = append(env, "pnpm_config_pm_on_fail=ignore")
		}
	case needs.Bun:
		args = []string{"bun", "install", pick("--frozen-lockfile", "--no-save")}
	case needs.Yarn:
		args = []string{"yarn", "install", pick("--frozen-lockfile", "--no-lockfile"), "--non-interactive"}
		if !j.before("2.0.0") {
			linker, err := j.m.Ask(ctx, j.command(env, "yarn", "config", "get", "nodeLinker"))
			if err != nil {
				return err
			}
			if linker != "node-modules" {
				return fmt.Errorf("yarn keeps the packages of this project elsewhere (%q), so Lunafold leaves them", machine.Line(linker))
			}
			args, quiet, env = []string{"yarn", "install", "--immutable"}, "--mode=skip-build", append(env, "YARN_ENABLE_TELEMETRY=0")
		}
	default:
		return fmt.Errorf("projectenv: unknown manager %q", j.u.Manager)
	}
	if j.may.NoScripts {
		args = append(args, quiet)
	}
	return j.run(ctx, env, args...)
}

// pythonHere makes a .venv that works in another folder too.
func (j *job) pythonHere(ctx context.Context) error {
	if err := os.RemoveAll(filepath.Join(j.dir, ".venv")); err != nil { // of a try with another Python
		return err
	}
	if j.u.Manager != needs.Uv || j.u.Lock == "" {
		if _, err := j.venv(ctx); err != nil {
			return err
		}
		return j.moved()
	}
	exe, env := j.exe()
	if err := j.run(ctx, env, "uv", "venv", "--no-project", "--relocatable", "--python", exe, ".venv"); err != nil {
		return err
	}
	args := []string{"uv", "sync", "--frozen"}
	// What must be built takes the tools for it from the registry, and no lock file names them: so never newer ones than the
	// computer that has the packages could get, and none at all without the project.
	if !j.may.Whole {
		args = append(args, "--no-install-local", "--no-build")
	} else if !j.may.At.IsZero() {
		env = append(env, "UV_EXCLUDE_NEWER="+j.may.At.UTC().Format(time.RFC3339))
	}
	if err := j.run(ctx, env, args...); err != nil {
		return err
	}
	return j.moved()
}

// relocatable is how uv begins a program of a .venv that may lie anywhere.
const relocatable = `#!/bin/sh
'''exec' "$(dirname -- "$(realpath -- "$0")")"/'python3' "$0" "$@"
' '''
`

// moved puts the project's folder in the place of the copy's into the files of a .venv that name it: programs that poetry
// and pip made, and what leads to the packages that lie in the project itself.
func (j *job) moved() error {
	at := globEscape.Replace(filepath.Join(j.dir, ".venv"))
	var all []string
	for _, pattern := range []string{"bin/*", "lib/python3*/site-packages/*", "lib/python3*/site-packages/*.dist-info/direct_url.json"} {
		found, err := filepath.Glob(filepath.Join(at, filepath.FromSlash(pattern)))
		if err != nil {
			return err
		}
		all = append(all, found...)
	}
	address := func(dir string) string { return (&url.URL{Path: filepath.ToSlash(dir)}).EscapedPath() }
	shebang := regexp.MustCompile(`^#!` + regexp.QuoteMeta(j.root) + `/\S*/?\.venv/bin/python[0-9.]*\n`)
	for _, name := range all {
		st, err := os.Lstat(name)
		if err != nil || !st.Mode().IsRegular() || st.Size() > machine.ProjectAnswerMaxBytes {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		text := shebang.ReplaceAllLiteral(b, []byte(relocatable))
		text = bytes.ReplaceAll(text, []byte(address(j.root)), []byte(address(j.project)))
		text = bytes.ReplaceAll(text, []byte(j.root), []byte(j.project))
		if !bytes.Equal(text, b) {
			if err := os.WriteFile(name, text, st.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

// ErrInTheWay is a folder of packages that is there already, in a package of the workspace whose own folder is not.
var ErrInTheWay = errors.New("a package of the workspace has a folder node_modules already, so nothing was changed")

// place moves the folders that the install made into the project: those of a workspace's packages first and the unit's own
// last, so that it is there only when all are.
func (j *job) place(ctx context.Context, name string) (machine.State, error) {
	made := []string{name}
	if name == "node_modules" {
		below, err := j.below()
		if err != nil {
			return "", err
		}
		made = append(below, name)
	}
	if st, err := os.Lstat(filepath.Join(j.dir, name)); err != nil || !st.IsDir() {
		return "", fmt.Errorf("the install ended well and made no folder %s", name)
	}
	replace := j.may.Replace != nil && j.may.Replace()
	if !replace && filled(filepath.Join(j.to, name)) {
		return machine.There, nil // its owner was faster
	}
	type move struct{ from, to string }
	var moves []move
	for _, one := range made {
		parent, err := machine.Folder(j.to, folderOf(one))
		if err != nil {
			continue // this package of the workspace is gone from the project
		}
		to := filepath.Join(parent, name)
		if one != name && !replace && filled(to) {
			return "", ErrInTheWay
		}
		from := filepath.Join(j.dir, filepath.FromSlash(one))
		// Its files are for this disk alone, and a git that has no rule for the name must not show them.
		if f, err := os.OpenFile(filepath.Join(from, ".gitignore"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644); err == nil {
			_, err = f.WriteString("*\n")
			if err = errors.Join(err, f.Close()); err != nil {
				return "", err
			}
		}
		if from, err = j.beside(ctx, from, parent); err != nil {
			return "", err
		}
		moves = append(moves, move{from, to})
	}
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	var undo []func()
	for i, one := range moves {
		was := ""
		if _, err := os.Lstat(one.to); err == nil {
			was = filepath.Join(filepath.Dir(j.root), fmt.Sprint("was-", i))
			if filepath.Dir(one.from) == filepath.Dir(one.to) { // another disk than the copy's
				was = one.from + "-was"
			}
			if err := os.Rename(one.to, was); err != nil {
				was = ""
			}
		}
		if err := os.Rename(one.from, one.to); err != nil {
			if was != "" {
				_ = os.Rename(was, one.to)
			}
			for _, back := range slices.Backward(undo) {
				back()
			}
			if !replace && filled(filepath.Join(j.to, name)) {
				return machine.There, nil
			}
			return "", err
		}
		undo = append(undo, func() {
			_ = os.Rename(one.to, one.from)
			if was != "" {
				_ = os.Rename(was, one.to)
			}
		})
	}
	for i, one := range moves {
		for _, was := range []string{filepath.Join(filepath.Dir(j.root), fmt.Sprint("was-", i)), one.from + "-was"} {
			if !filled(was) { // what a tool kept there, such as .cache
				kept, _ := os.ReadDir(was)
				for _, e := range kept {
					if to := filepath.Join(one.to, e.Name()); !there(to) {
						_ = os.Rename(filepath.Join(was, e.Name()), to)
					}
				}
			}
			_ = os.RemoveAll(was)
		}
	}
	return machine.Made, nil
}

func there(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}

// filled reports whether a folder of packages has more than names that begin with a dot. A link is the owner's own work.
func filled(dir string) bool {
	st, err := os.Lstat(dir)
	if err != nil {
		return false
	}
	entries, err := os.ReadDir(dir)
	return !st.IsDir() || err != nil || slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return !strings.HasPrefix(e.Name(), ".") })
}

// beside gives the folder from on the disk of parent: itself, or a copy that lies there under a name that never syncs.
func (j *job) beside(ctx context.Context, from, parent string) (string, error) {
	old, _ := filepath.Glob(filepath.Join(globEscape.Replace(parent), ".lunafold-tmp-"+filepath.Base(from)+"-*"))
	for _, one := range old { // of an install that ended in the middle
		if err := os.RemoveAll(one); err != nil {
			return "", err
		}
	}
	near := filepath.Join(parent, ".lunafold-tmp-"+filepath.Base(from)+"-"+filepath.Base(filepath.Dir(j.root)))
	try := filepath.Join(filepath.Dir(j.root), "try")
	if err := os.Mkdir(try, 0o700); err != nil {
		return "", err
	}
	defer os.Remove(try)
	if err := os.Rename(try, near); err == nil {
		return from, os.Remove(near)
	} else if !errors.Is(err, syscall.EXDEV) {
		return "", err
	}
	if err := j.run(ctx, nil, "cp", "-RpP", from, near); err != nil {
		_ = os.RemoveAll(near)
		return "", err
	}
	return near, nil
}

// files are the names in the copy, below it: folders too.
func (j *job) files() (map[string]bool, error) {
	all := map[string]bool{}
	err := filepath.WalkDir(j.root, func(at string, _ fs.DirEntry, err error) error {
		all[at] = true
		return err
	})
	return all, err
}

// bring moves what the project's own scripts made beside the packages, such as a client from a schema, to where the project
// has none. What they changed of the project's files stays behind with the copy.
func (j *job) bring(ctx context.Context, before map[string]bool) error {
	return filepath.WalkDir(j.root, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(j.root, at)
		if err != nil || name == "." {
			return err
		}
		switch d.Name() {
		case ".git", "node_modules", ".venv":
			if d.IsDir() {
				return filepath.SkipDir
			}
		}
		if before[at] {
			return nil
		}
		parent, err := machine.Folder(j.project, folderOf(filepath.ToSlash(name)))
		if err != nil {
			return nil // the project has no such folder any more
		}
		to := filepath.Join(parent, d.Name())
		if there(to) {
			return nil // of a folder, what is missing in it
		}
		if err := os.Rename(at, to); errors.Is(err, syscall.EXDEV) {
			err = j.run(ctx, nil, "cp", "-RpP", at, to)
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
}

// folderOf is the folder that name is in, as machine.Folder takes it: "" is the project itself.
func folderOf(name string) string {
	if dir := path.Dir(name); dir != "." {
		return dir
	}
	return ""
}
