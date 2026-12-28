// Package deps installs a unit's packages (contracts/environment.md §5): nothing that syncs changes, and a folder that
// Lunafold did not make stays as it is.
package deps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/tools"
)

// Done is how a unit's packages stand after a good end.
type Done struct {
	State machine.State // Made or There
	Bin   string        // the .venv/bin of a Python unit, "" for the others
	// Old: they are older than the project's files, or half made, since something works in the project (Machine.Busy).
	Old bool
	// Notes are sentences for the agent: the project's own install script that did not run, a folder that somebody else made
	// from another lock file.
	Notes []string
}

// job is one install.
type job struct {
	m    machine.Machine
	root string
	u    needs.Unit
	with []tools.Tool
	dir  string // of the unit
	path []string
	env  []string
	room int64 // that its packages may need
	// An install on a person's computer works in a copy (Here): the project's own folder, the unit's in it, and what is allowed.
	project, to string
	may         machine.Allowed
}

// Install installs the packages of a unit of the project at root with its tools.
func Install(ctx context.Context, m machine.Machine, root string, u needs.Unit, with []tools.Tool) (Done, error) {
	dir, err := machine.Folder(root, u.Folder)
	if err != nil {
		return Done{}, err
	}
	unlock, err := m.Lock(ctx, "packages-"+key(dir))
	if err != nil {
		return Done{}, err
	}
	defer unlock()
	j := newJob(m, root, u, with, dir)
	switch u.Language {
	case needs.Node:
		return j.node(ctx)
	case needs.Python:
		return j.python(ctx)
	case needs.Go:
		return j.golang(ctx)
	}
	return Done{}, fmt.Errorf("projectenv: unknown language %q", u.Language)
}

func newJob(m machine.Machine, root string, u needs.Unit, with []tools.Tool, dir string) *job {
	j := &job{m: m, root: root, u: u, with: with, dir: dir, room: machine.ProjectPackagesRoomBytes}
	for _, t := range with {
		if t.Bin != "" {
			j.path = append(j.path, t.Bin)
		}
		j.env = append(j.env, t.Env...)
	}
	return j
}

// version is the one of a tool of the unit.
func (j *job) version(name string) string {
	for _, t := range j.with {
		if t.Name == name {
			return t.Version
		}
	}
	return ""
}

func (j *job) command(env []string, args ...string) machine.Command {
	return machine.Command{Name: "packages", Dir: j.dir, Args: args, Path: j.path, Env: append(slices.Clone(j.env), env...),
		Limit: machine.ProjectPackagesLimitMs * time.Millisecond, Idle: machine.ProjectIdleMs * time.Millisecond, Room: j.room}
}

// broken is a connection that ended in the middle: npm and yarn 1 give up at the first one of a thousand downloads.
var broken = regexp.MustCompile(`ECONNRESET|TIMEDOUT|network aborted|socket hang up|[Pp]remature close|connection reset`)

// run runs a program of the install, and once more when a connection broke: what came until then is in the manager's cache.
func (j *job) run(ctx context.Context, env []string, args ...string) error {
	err := j.m.Do(ctx, j.command(env, args...))
	var e *machine.ExitError
	var code interface{ ExitCode() int } // it ended by itself
	if errors.As(err, &e) && errors.As(e.Err, &code) && broken.MatchString(e.Tail) {
		return j.m.Do(ctx, j.command(env, args...))
	}
	return err
}

// git asks which of the names below the unit's folder git ignores. repo is false where there is no repository.
func (j *job) git(ctx context.Context, names ...string) (ignored []string, repo bool) {
	c := j.command([]string{"GIT_OPTIONAL_LOCKS=0"}, append([]string{"git", "-c", "core.fsmonitor=false", "check-ignore", "--"}, names...)...)
	out, err := j.m.Ask(ctx, c)
	var code interface{ ExitCode() int }
	if err != nil && (!errors.As(err, &code) || code.ExitCode() != 1) {
		return nil, false
	}
	return strings.Fields(out), true
}

func (j *job) ignores(ctx context.Context, names ...string) bool {
	ignored, _ := j.git(ctx, names...)
	return len(ignored) == len(names)
}

// shownByGit says whether a new file would show up in git status.
func (j *job) shownByGit(ctx context.Context, name string) bool {
	ignored, repo := j.git(ctx, name)
	return repo && len(ignored) == 0
}

var plain = regexp.MustCompile(`^[A-Za-z0-9._/@-]{1,64}$`)

// shown is a name below the unit's folder as a sentence may have it: the agent reads it.
func (j *job) shown(name string) string {
	if full := filepath.ToSlash(filepath.Join(j.u.Folder, name)); plain.MatchString(full) {
		return full
	}
	return "A folder " + filepath.Base(name) + " of the project"
}

// read gives a file of the project, "" when it is not there or cannot be read.
func (j *job) read(name string) string {
	r, err := os.OpenRoot(j.root)
	if err != nil {
		return ""
	}
	defer r.Close()
	f, err := machine.Open(r, name)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, machine.ProjectLockReadMaxBytes))
	return string(b)
}

// in is a name in the unit's folder, as read wants it.
func (j *job) in(name string) string { return filepath.ToSlash(filepath.Join(j.u.Folder, name)) }

const setupFile = ".lunafold/setup.sh"

type setupRecord struct {
	Project, Sum string
	Done         bool
	Tries        int
}

// Setup runs the project's .lunafold/setup.sh, once for each content of it that ended well.
func Setup(ctx context.Context, m machine.Machine, root string, path, env []string) (Done, error) {
	unlock, err := m.Lock(ctx, "project-"+key(root))
	if err != nil {
		return Done{}, err
	}
	defer unlock()
	r, err := os.OpenRoot(root)
	if err != nil {
		return Done{}, err
	}
	defer r.Close()
	f, err := machine.Open(r, setupFile)
	if err != nil {
		return Done{}, err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	_ = f.Close()
	if err != nil {
		return Done{}, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	var rec setupRecord
	at, err := load(m, "setup-"+key(root), &rec)
	if err != nil {
		return Done{}, err
	}
	if rec.Sum != sum {
		rec = setupRecord{Project: root, Sum: sum}
	}
	if rec.Done {
		return Done{State: machine.There}, nil
	}
	if rec.Tries >= machine.ProjectSetupTriesMax {
		return Done{}, fmt.Errorf("%s failed %d times and runs again when it changes", setupFile, rec.Tries)
	}
	err = m.Do(ctx, machine.Command{Name: "setup", Dir: root, Args: []string{"bash", setupFile}, Path: path, Env: env,
		Limit: machine.ProjectSetupLimitMs * time.Millisecond, Idle: machine.ProjectIdleMs * time.Millisecond, Room: machine.ProjectPackagesRoomBytes})
	var full *machine.NoRoom
	if err == nil {
		rec.Done = true
	} else if ctx.Err() == nil && !errors.As(err, &full) { // else it was not the script's fault
		rec.Tries++
	}
	return Done{State: machine.Made}, errors.Join(err, save(at, rec))
}
