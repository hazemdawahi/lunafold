package deps

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// record is what this machine knows of a folder that Lunafold makes, on the volume (contracts/environment.md §6).
type record struct {
	Folder  string // of the unit, absolute: the same one, whichever folder around it a session was started in
	ID      string // in the folder's mark too
	Digest  string
	Manager needs.Manager
	Made    bool     // false while it is being made
	Below   []string // the node_modules of a workspace's packages, below the unit's folder
	// Old is the digest of the folders from before. While new ones are made these lie beside them, under another name; "" says
	// that there are none.
	Old   string
	path  string
	alive time.Time // when this record was last touched: while a folder is made, that is every second
}

func key(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// load reads a record; one that is not there or cannot be read is a new one.
func load(m machine.Machine, name string, into any) (path string, err error) {
	dir, err := m.State()
	if err != nil {
		return "", err
	}
	path = filepath.Join(dir, name+".json")
	b, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(b, into)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return path, nil
}

// save writes a record in one piece.
func save(path string, what any) error {
	b, err := json.Marshal(what)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path+".new", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// busy says that something of the project runs here: then nothing that is there is made again or taken away.
func (j *job) busy() bool { return j.m.Busy == nil || j.m.Busy() }

// digest is of all that decides what an install makes.
func (j *job) digest() (string, error) {
	r, err := os.OpenRoot(j.root)
	if err != nil {
		return "", err
	}
	defer r.Close()
	h := sha256.New()
	version := ""
	for _, t := range j.with {
		v := t.Version
		parts := 1 // what matters of Node and of a manager
		if t.Name == "python" || t.Name == "go" {
			parts = 2
		}
		v = strings.Join(strings.SplitN(v, ".", parts+1)[:min(parts, strings.Count(v, ".")+1)], ".")
		version += " " + t.Name + " " + v
	}
	fmt.Fprintf(h, "1 %s%s %s %s\n", j.u.Manager, version, runtime.GOOS, runtime.GOARCH)
	for _, name := range j.u.Reads {
		f, err := machine.Open(r, name)
		if rel, err := filepath.Rel(filepath.FromSlash(cmp.Or(j.u.Folder, ".")), filepath.FromSlash(name)); err == nil {
			name = rel // the same one, whichever folder around the unit is the project
		}
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(h, "%q is not there\n", name)
			continue
		}
		if err != nil {
			return "", err
		}
		one := sha256.New()
		if part := filepath.Base(name); part == "package.json" || part == "pyproject.toml" {
			var b []byte
			b, err = io.ReadAll(io.LimitReader(f, machine.ProjectLockReadMaxBytes))
			one.Write(needs.Installs(part, b))
		} else {
			_, err = io.Copy(one, f)
		}
		_ = f.Close()
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%q %x\n", name, one.Sum(nil))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

const mark = ".lunafold"

// ends are the files that a manager writes last into node_modules.
var ends = []string{".package-lock.json", ".modules.yaml", ".yarn-integrity", ".yarn-state.yml"}

type owner int

const (
	nobody owner = iota // it is not there
	ours
	theirs
)

// whose says who made a folder.
func (r *record) whose(dir string) owner {
	st, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nobody
	}
	if err != nil || !st.IsDir() || r.ID == "" {
		return theirs
	}
	if r.marked(dir) {
		return ours
	}
	entries, err := os.ReadDir(dir)
	if err != nil || r.Made {
		return theirs
	}
	// This machine stopped in the middle: before the mark was written, or after npm or yarn took it away with the rest. What
	// a manager finished later than that somebody else started.
	bare, ended := true, false
	for _, e := range entries {
		bare = bare && (e.Name() == mark || e.Name() == ".gitignore")
		if slices.Contains(ends, e.Name()) {
			st, err := e.Info()
			ended = ended || err != nil || st.ModTime().After(r.alive.Add(2*time.Second))
		}
	}
	below := filepath.Base(dir) == "node_modules" && filepath.Dir(dir) != r.Folder
	if bare || !ended && (below || r.Manager == needs.Npm || r.Manager == needs.Yarn) {
		return ours
	}
	return theirs
}

func (r *record) marked(dir string) bool {
	st, err := os.Lstat(filepath.Join(dir, mark))
	if err != nil || !st.Mode().IsRegular() || st.Size() > 100 {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, mark))
	return err == nil && r.ID != "" && strings.TrimSpace(string(b)) == r.ID
}

// renewed says that somebody else brought a folder up to date since Lunafold made it, as an agent does that adds a package:
// its manager ended after the mark was written, and not before the project's files came to this machine.
func (j *job) renewed(at string) bool {
	changed := func(paths ...string) (last int64) {
		for _, p := range paths {
			last = max(last, machine.Changed(p))
		}
		return last
	}
	last, _ := filepath.Glob(globEscape.Replace(at) + "/lib/python*/site-packages/*.dist-info")
	for _, name := range ends {
		last = append(last, filepath.Join(at, name))
	}
	var files []string
	for _, name := range j.u.Reads {
		files = append(files, filepath.Join(j.root, filepath.FromSlash(name)))
	}
	ended := changed(last...)
	return ended > changed(filepath.Join(at, mark)) && ended+int64(2*time.Second) > changed(files...) // npm writes its lock file last
}

// folder brings the unit's folder name ("node_modules", ".venv") to the state that its files ask for: it runs install when the
// folder is not there or is Lunafold's and old, and leaves every other one (§6). whole says whether one that is there is
// usable, below finds those of a workspace's packages.
func (j *job) folder(ctx context.Context, name string, whole func() bool, below func() ([]string, error), install func() ([]string, error)) (Done, error) {
	digest, err := j.digest()
	if err != nil {
		return Done{}, err
	}
	r := &record{}
	path, err := load(j.m, "packages-"+key(j.dir, name), r)
	if err != nil {
		return Done{}, err
	}
	r.path, r.Folder = path, j.dir
	if st, err := os.Lstat(path); err == nil {
		r.alive = st.ModTime()
	}
	at := filepath.Join(j.dir, name)
	there := Done{State: machine.There}
	who := r.whose(at)
	if r.Made || who == theirs { // a stop came before the old ones were gone
		if err := j.dropOld(ctx, r, name); err != nil {
			return Done{}, err
		}
	}
	switch who {
	case theirs:
		return there, r.drop()
	case ours:
		same := r.Made && whole()
		for _, d := range r.Below {
			same = same && r.marked(filepath.Join(j.dir, d))
		}
		if same && r.Digest != digest && j.renewed(at) {
			r.Digest = digest
			if err := save(r.path, r); err != nil {
				return Done{}, err
			}
		}
		if same && r.Digest == digest {
			return there, nil
		}
		if j.busy() {
			why := "is older than the project's files"
			if !r.Made {
				why = "is not complete"
			}
			there.Old = true
			there.Notes = []string{fmt.Sprintf("%s %s. It is made again when nothing runs in the project.", j.shown(name), why)}
			return there, nil
		}
	}
	dirs, err := below()
	if err != nil {
		return Done{}, err
	}
	for _, d := range dirs {
		if r.whose(filepath.Join(j.dir, d)) == theirs {
			there.Notes = []string{fmt.Sprintf("%s is not Lunafold's, so Lunafold installed no packages for this workspace.", j.shown(d))}
			return there, nil
		}
	}
	if r.ID == "" {
		r.ID = rand.Text()
	}
	if r.Made && who == ours {
		r.Old = r.Digest
	}
	// The id stays the same when the folder is made again: a stop before the old one is gone leaves its mark.
	r.Digest, r.Manager, r.Made = digest, j.u.Manager, false
	r.Below = union(r.Below, dirs)
	if err := save(r.path, r); err != nil {
		return Done{}, err
	}
	defer touch(r.path)()
	notes, err := func() ([]string, error) {
		if err := j.move(ctx, r, name, "aside"); err != nil {
			return nil, err
		}
		if err := j.stamp(ctx, r.ID, name); err != nil {
			return nil, err
		}
		notes, err := install()
		if err != nil {
			return nil, err
		}
		dirs, err := below()
		if err != nil {
			return nil, err
		}
		if err := j.stamp(ctx, r.ID, append(dirs, name)...); err != nil {
			return nil, err
		}
		if r.Old == "" {
			r.Below = dirs
		} else {
			r.Below = union(r.Below, dirs) // until the old ones are gone
		}
		return notes, nil
	}()
	if err != nil {
		dirs, berr := below()
		r.Below = union(r.Below, dirs)
		// An agent that waited no longer can have installed them itself meanwhile, and work with them now.
		if berr != nil || j.busy() || j.move(ctx, r, name, "back") != nil {
			return Done{}, err // the record says that it is not finished
		}
		if r.Old == "" {
			_ = r.drop()
			return Done{}, err
		}
		r.Digest, r.Old, r.Made = r.Old, "", true
		return Done{Notes: []string{j.shown(name) + " is still the one from before."}}, errors.Join(err, save(r.path, r))
	}
	r.Made = true
	if err := save(r.path, r); err != nil {
		return Done{}, err
	}
	return Done{State: machine.Made, Notes: notes}, j.dropOld(ctx, r, name)
}

func union(a, b []string) []string {
	all := slices.Concat(a, b)
	slices.Sort(all)
	return slices.Compact(all)
}

// touch keeps a record's time new until it is told to stop.
func touch(path string) (stop func()) {
	end := make(chan struct{})
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-end:
				return
			case now := <-t.C:
				_ = os.Chtimes(path, now, now)
			}
		}
	}()
	return func() { close(end) }
}

func (r *record) drop() error {
	if err := os.Remove(r.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Where no old folders are kept, a folder is taken away. Else it goes aside, or comes back: the unit's own, which stands
// last, goes last and comes first. So where it lies aside, every other old one does too, and what has none there is half made.
// A mark goes last, so that a stop in the middle leaves a folder that is still known as Lunafold's. The names that begin with
// .lunafold-tmp- never sync (state.md §10.2), and the .gitignore keeps them out of git's sight.
const moveScript = `what=$1; shift
aside() { echo "$(dirname "$1")/.lunafold-tmp-$(basename "$1")"; }
remove() {
  [ -L "$1" ] && exit 1
  [ -d "$1" ] || return 0
  find "$1" -mindepth 1 -maxdepth 1 ! -name .lunafold -exec rm -rf {} + || exit 1
  rm -rf "$1" || exit 1
}
for own; do :; done
moved=; [ -d "$(aside "$own")" ] && moved=yes
case $what in
aside)
  for d; do
    old=$(aside "$d")
    if [ -n "$moved" ] || [ -e "$old" ]; then
      remove "$d"
    elif [ -d "$d" ] && [ ! -L "$d" ]; then
      echo '*' > "$d/.gitignore" && mv "$d" "$old" || exit 1
    fi
  done ;;
back)
  for d in "$own" "$@"; do
    old=$(aside "$d")
    if [ -d "$old" ]; then
      remove "$d"
      mv "$old" "$d" || exit 1
    elif [ -n "$moved" ] && [ "$d" != "$own" ]; then
      remove "$d"
    fi
  done ;;
drop) for d; do rm -rf "$(aside "$d")" || exit 1; done ;;
remove) for d; do remove "$d"; done ;;
esac`

// move brings the unit's folders, which are Lunafold's, aside, back or away, as the agents' user.
func (j *job) move(ctx context.Context, r *record, name, what string) error {
	if r.Old == "" {
		what = "remove"
	}
	args := append([]string{"sh", "-c", moveScript, "sh", what}, r.Below...)
	return j.m.Clean(ctx, machine.Command{Name: "packages", Dir: j.dir, Args: append(args, name)})
}

// dropOld takes the folders from before away, once the new ones are good or somebody else's.
func (j *job) dropOld(ctx context.Context, r *record, name string) error {
	if r.Old == "" {
		return nil
	}
	if err := j.move(ctx, r, name, "drop"); err != nil {
		return err
	}
	r.Old = ""
	r.Below = slices.DeleteFunc(r.Below, func(d string) bool { return !r.marked(filepath.Join(j.dir, d)) })
	return save(r.path, r)
}

const stampScript = `id=$1 ignore=$2; shift 2
for d; do
  mkdir -p "$d" || exit 1
  if [ "$ignore" = yes ]; then echo '*' > "$d/.gitignore" || exit 1; fi
  echo "$id" > "$d/.lunafold" || exit 1
done`

// stamp makes the folders where they are not there and puts the mark into them. git hears of them only when the project
// itself has them ignored, so else they say it themselves.
func (j *job) stamp(ctx context.Context, id string, names ...string) error {
	ignore := "no"
	if j.shownByGit(ctx, names[len(names)-1]+"/x") {
		ignore = "yes"
	}
	return j.m.Do(ctx, machine.Command{Name: "packages", Dir: j.dir, Limit: machine.ProjectAskLimitMs * time.Millisecond,
		Args: append([]string{"sh", "-c", stampScript, "sh", id, ignore}, names...)})
}
