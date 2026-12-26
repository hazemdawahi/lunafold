// Package installed proves which lock file the packages of a unit on this disk came from, by the manager's own record
// (contracts/environment.md §11.2). It changes nothing.
package installed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// proof is how a manager's record says what it installed.
type proof struct {
	manager contract.LockManager
	folder  string // of the packages, below the unit's
	last    string // what the manager writes last, below folder
	holds   func(unit, context.Context) bool
}

// unit is one that is looked at.
type unit struct {
	needs.Unit
	project *os.Root
	uv      string
	lax     bool // an optional package may be missing
}

var proofs = map[needs.Manager]proof{
	needs.Npm:  {contract.LockNpm, "node_modules", ".package-lock.json", unit.npm},
	needs.Pnpm: {contract.LockPnpm, "node_modules", ".modules.yaml", unit.pnpm},
	needs.Yarn: {contract.LockYarn, "node_modules", ".yarn-integrity", unit.yarn},
	needs.Uv:   {contract.LockUv, ".venv", "", unit.uvSync},
}

// lasts are what the managers of Node write last into node_modules.
var lasts = []string{".package-lock.json", ".modules.yaml", ".yarn-integrity", ".yarn-state.yml"}

func (u unit) in(name string) string { return path.Join(u.Folder, name) }

func (u unit) read(name string) []byte {
	f, err := machine.Open(u.project, u.in(name))
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, machine.ProjectLockReadMaxBytes+1))
	if err != nil || len(b) > machine.ProjectLockReadMaxBytes {
		return nil
	}
	return b
}

// at is when the entry changed last: its own time, or that of its place on this disk when it is later, as for a file that
// another device wrote.
func (u unit) at(name string) (own, here time.Time, ok bool) {
	st, err := u.project.Lstat(filepath.FromSlash(u.in(name)))
	if err != nil {
		return own, here, false
	}
	own, here = st.ModTime(), st.ModTime()
	if ns := machine.Changed(filepath.Join(u.project.Name(), filepath.FromSlash(u.in(name)))); ns > here.UnixNano() {
		here = time.Unix(0, ns)
	}
	return own, here, true
}

// sitePackages is where the .venv has its packages, "" when there is none.
func (u unit) sitePackages() string {
	for _, pattern := range []string{".venv/lib/python3*/site-packages", ".venv/Lib/site-packages"} {
		if all, _ := fs.Glob(u.project.FS(), u.in(pattern)); len(all) > 0 {
			return strings.TrimPrefix(strings.TrimPrefix(all[0], u.Folder), "/")
		}
	}
	return ""
}

// Seen tells the state of the files that a proof of the unit rests on, and when the last of them was written: with the same
// text the same is true of the unit as before. ok is false when no manager of §11.2 has made its packages here.
func Seen(project *os.Root, of needs.Unit) (text string, last time.Time, ok bool) {
	u := unit{Unit: of, project: project}
	p, known := proofs[of.Manager]
	if !known || of.Lock == "" || of.Lock != u.in(path.Base(of.Lock)) {
		return "", last, false
	}
	if st, err := project.Lstat(filepath.FromSlash(u.in(p.folder))); err != nil || !st.IsDir() {
		return "", last, false // none, or a link to the packages of another folder
	}
	names := []string{path.Join(p.folder, p.last)}
	if of.Manager == needs.Uv {
		site := u.sitePackages()
		if site == "" {
			return "", last, false
		}
		names = []string{site}
	}
	for i, name := range append(names, path.Base(of.Lock)) {
		own, here, there := u.at(name)
		if !there {
			return "", last, false
		}
		text += fmt.Sprintln(i, own.UnixNano(), here.UnixNano())
		if own.After(last) {
			last = own
		}
	}
	return text, last, true
}

// Look is the entry of the unit in this computer's list, without the space and the commit: Lock is its path below the
// project, and Runtime the Python of the .venv. uv is the program that is asked about a uv.lock, "" for none. ok is false
// without a proof, and while something changes the packages.
func Look(ctx context.Context, project *os.Root, of needs.Unit, uv string) (l contract.InstalledLock, ok bool) {
	before, _, ok := Seen(project, of)
	if !ok {
		return l, false
	}
	u, p := unit{Unit: of, project: project, uv: uv}, proofs[of.Manager]
	sha, reads, err := Digest(project, of)
	if err != nil || !p.holds(u, ctx) {
		return l, false
	}
	l = contract.InstalledLock{Lock: of.Lock, SHA256: sha, Reads: reads, Manager: p.manager, At: u.ended().UnixMilli(),
		System: System(), NoScripts: u.noScripts()}
	if of.Manager == needs.Uv {
		l.Runtime = u.python()
	}
	l.Bytes, err = u.size(ctx, p.folder)
	after, _, there := Seen(project, of)
	return l, err == nil && there && after == before
}

// System is this computer's, as an entry names it: which packages an install leaves out depends on it.
func System() string { return runtime.GOOS + "/" + runtime.GOARCH }

// State is how the folder of a unit's packages stands on this disk.
type State string

const (
	None State = "none" // not there, or with nothing but what tools keep in it (.cache)
	Link State = "link" // a link to another folder
	Half State = "half" // its manager did not finish it, or its Python does not start
	Old  State = "old"  // it was made from another lock file than the one that is there now
	Good State = "good"
)

// Stands looks at the folder of a unit's packages. What nobody can say is good: the folder may be the owner's own work.
func Stands(ctx context.Context, project *os.Root, of needs.Unit, uv string) State {
	u := unit{Unit: of, project: project, uv: uv, lax: true}
	st, err := project.Lstat(filepath.FromSlash(u.in(u.folder())))
	switch {
	case err != nil:
		return None
	case !st.IsDir():
		return Link
	case !u.filled():
		return None
	case of.Language == needs.Python:
		if _, err := os.Stat(filepath.Join(project.Name(), filepath.FromSlash(u.in(".venv/bin/python")))); err != nil && runtime.GOOS != "windows" {
			return Half
		}
	}
	p, known := proofs[of.Manager]
	if !known || of.Lock == "" {
		return Good
	}
	made := u.newest()
	if of.Language == needs.Node {
		for _, name := range lasts {
			if _, here, ok := u.at("node_modules/" + name); ok && here.After(made) {
				made = here
			}
		}
		if made.IsZero() {
			return Half
		}
	}
	if _, lock, ok := u.at(path.Base(of.Lock)); !ok || !lock.After(made) {
		return Good
	}
	if of.Manager == needs.Uv {
		if uv == "" || u.uvCheck(ctx) || ctx.Err() != nil {
			return Good
		}
		return Old
	}
	if _, _, his := u.at(path.Join(p.folder, p.last)); his && !p.holds(u, ctx) {
		return Old
	}
	return Good
}

// Ended is when the last install into the folder of a unit's packages ended, 0 when there is none.
func Ended(project *os.Root, of needs.Unit) int64 {
	if t := (unit{Unit: of, project: project}).ended(); !t.IsZero() {
		return t.UnixNano()
	}
	return 0
}

// Written is when something was put into the folder of a unit's packages last, or taken out of it; zero when it is not there.
func Written(project *os.Root, of needs.Unit) time.Time {
	u := unit{Unit: of, project: project}
	own, _, _ := u.at(u.folder())
	return own
}

func (u unit) folder() string {
	if u.Language == needs.Python {
		return ".venv"
	}
	return "node_modules"
}

// filled reports whether the folder has more than names that begin with a dot.
func (u unit) filled() bool {
	f, err := u.project.Open(filepath.FromSlash(u.in(u.folder())))
	if err != nil {
		return true // nobody can say
	}
	defer f.Close()
	for {
		names, err := f.Readdirnames(100)
		if slices.ContainsFunc(names, func(name string) bool { return !strings.HasPrefix(name, ".") }) {
			return true
		} else if err != nil {
			return false
		}
	}
}

// ended is the time of what the manager wrote last.
func (u unit) ended() (last time.Time) {
	if u.Language == needs.Python {
		return u.newest()
	}
	for _, name := range lasts {
		if at, _, ok := u.at("node_modules/" + name); ok && at.After(last) {
			last = at
		}
	}
	if last.IsZero() {
		last, _, _ = u.at("node_modules")
	}
	return last
}

// Digest is what an entry has of the unit's files: sha256 of its lock file, reads of the other ones that decide what an
// install makes. Those that never sync are left out, since another computer has its own.
func Digest(project *os.Root, u needs.Unit) (sha, reads string, err error) {
	if u.Lock == "" {
		return "", "", errors.New("the unit has no lock file")
	}
	if sha, err = sumOf(project, u.Lock); err != nil {
		return "", "", err
	}
	type line struct{ name, sum string }
	var lines []line
	for _, name := range u.Reads {
		if name == u.Lock || contract.IsNeverSyncedIn(name, true) {
			continue
		}
		sum, err := sumOf(project, name)
		if errors.Is(err, fs.ErrNotExist) {
			sum = "-"
		} else if err != nil {
			return "", "", err
		}
		below, err := filepath.Rel("/"+u.Folder, "/"+name)
		if err != nil {
			return "", "", err
		}
		lines = append(lines, line{filepath.ToSlash(below), sum})
	}
	slices.SortFunc(lines, func(a, b line) int { return strings.Compare(a.name, b.name) })
	h := sha256.New()
	for _, l := range lines {
		fmt.Fprintf(h, "%s %s\n", l.name, l.sum)
	}
	return sha, hex.EncodeToString(h.Sum(nil)), nil
}

func sumOf(project *os.Root, name string) (string, error) {
	f, err := machine.Open(project, name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if part := path.Base(name); part == "package.json" || part == "pyproject.toml" {
		b, err := io.ReadAll(io.LimitReader(f, machine.ProjectLockReadMaxBytes))
		if err != nil {
			return "", err
		}
		h.Write(needs.Installs(part, b))
	} else if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// size is what the packages take: folder of the unit, and of each package of its workspace.
func (u unit) size(ctx context.Context, folder string) (all int64, err error) {
	root := filepath.Join(u.project.Name(), filepath.FromSlash(u.Folder))
	count := func(dir string) error {
		return filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if st, err := d.Info(); err == nil {
					all += st.Size()
				}
			}
			return ctx.Err() // what cannot be read is not counted
		})
	}
	err = count(filepath.Join(root, folder))
	if err == nil && folder == "node_modules" && len(u.Members) > 0 {
		err = filepath.WalkDir(root, func(at string, d fs.DirEntry, err error) error {
			name, _ := filepath.Rel(root, at)
			switch {
			case err != nil || !d.IsDir() || at == root:
				return ctx.Err()
			case d.Name() == folder:
				if in := path.Dir(filepath.ToSlash(name)); in != "." && u.Takes(in) {
					if err := count(at); err != nil {
						return err
					}
				}
				return filepath.SkipDir
			case strings.HasPrefix(d.Name(), "."):
				return filepath.SkipDir
			}
			return ctx.Err()
		})
	}
	const megabyte = 1_000_000
	return (all + megabyte - 1) / megabyte * megabyte, err
}

var pythonRe = regexp.MustCompile(`(?m)^version(?:_info)?\s*=\s*([0-9]+\.[0-9]+\.[0-9]+)`)

func (u unit) python() string {
	if m := pythonRe.FindSubmatch(u.read(".venv/pyvenv.cfg")); m != nil {
		return string(m[1])
	}
	return ""
}
