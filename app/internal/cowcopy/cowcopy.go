// Package cowcopy gives a second folder of a project the packages of the first one, without disk space for them: every file is
// a clone that shares its blocks until one of the two is written (DECISIONS.md D-829). A disk that cannot do that gets nothing.
package cowcopy

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/gitwork"
)

// lockFile says which packages belong into a folder. It stands beside the folder or, in a monorepo, above it. ends are what its
// manager writes last into the folder beside it, so without one an install has not ended. bun, bundler and cargo write none.
type lockFile struct {
	name string
	ends []string
}

// lockFiles are, by their name, the package folders that work at another place. A .venv, target, build or dist holds the full
// path of its project: an install in a clone of one would write into the project.
var lockFiles = map[string][]lockFile{
	"node_modules": {
		{"package-lock.json", []string{".package-lock.json"}},
		{"npm-shrinkwrap.json", []string{".package-lock.json"}},
		{"pnpm-lock.yaml", []string{".modules.yaml"}},
		{"yarn.lock", []string{".yarn-integrity", ".yarn-state.yml"}},
		{"bun.lock", nil},
		{"bun.lockb", nil},
	},
	"vendor": {
		{"go.mod", []string{"modules.txt"}},
		{"go.sum", []string{"modules.txt"}},
		{"composer.lock", []string{"composer/installed.json"}},
		{"Gemfile.lock", nil},
		{"Cargo.lock", nil},
	},
	"Pods": {{"Podfile.lock", []string{"Manifest.lock"}}},
}

// workName is the folder in the copy where a package folder is made before it gets its place. Git ignores it. What a cut call
// left in it goes with the next call.
const workName = ".lunafold-packages"

// Why a folder was left out.
const (
	CannotShare      = "cannot_share"      // the disk cannot share blocks, or not of a file that is in it
	OtherLockfile    = "other_lockfile"    // the copy asks for other packages, or no lock file says which ones
	LinkIntoProject  = "link_into_project" // something in it would lead the copy into the project
	ChangedMeanwhile = "changed_meanwhile" // an install runs, or one was cut off
	TooSlow          = "too_slow"
	NoRoom           = "no_room"
	IsThere          = "is_there" // the copy has something at that place
	NoPlace          = "no_place" // the folder above is not in the copy, or git does not ignore the place there
	Busy             = "busy"     // another call works in this copy
)

type Options struct {
	Git     gitwork.Git   // nil: gitwork.Command
	Reserve int64         // bytes that must stay free on the disk
	Max     time.Duration // for one folder; 0: copyCloneMaxMs

	cloned func(rel string) // for a test: every file is cloned, nothing has its place yet
}

type Result struct {
	Path    string // slash separated, relative to the copy
	Files   int64
	Bytes   int64 // the size of the files, which the disk does not need a second time
	Skipped string
}

// Folders clones the package folders of the project at from into its copy at to. Each one is in its place as a whole or not at
// all, and has a result either way. The project is only read. After an error the results so far count. A caller that stops the
// call gets its error at once; what was half made is git-ignored and goes with the next call.
func Folders(ctx context.Context, from, to string, o Options) ([]Result, error) {
	if o.Git == nil {
		o.Git = gitwork.Command
	}
	if o.Max == 0 {
		o.Max = contract.CopyCloneMaxMs * time.Millisecond
	}
	j := job{o: o}
	var err error
	if j.given, err = filepath.Abs(from); err != nil {
		return nil, err
	}
	if j.from, err = filepath.EvalSymlinks(j.given); err != nil {
		return nil, err
	}
	if to, err = filepath.Abs(to); err != nil {
		return nil, err
	}
	if j.to, err = filepath.EvalSymlinks(to); err != nil {
		return nil, err
	}
	if j.from == j.to {
		return nil, errors.New("the copy is the project's own folder")
	}
	found, err := j.find(ctx)
	if err != nil {
		return nil, err
	}
	return j.give(ctx, found)
}

type job struct {
	o           Options
	from, given string // the project, without links and as the caller names it
	to          string
}

// find lists the folders that git ignores as a whole. It never goes into one, so none is inside another.
func (j *job) find(ctx context.Context) ([]string, error) {
	out, err := j.git(ctx, j.from, nil, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return nil, err
	}
	var found []string
	for p := range strings.SplitSeq(string(out), "\x00") {
		if dir, ok := strings.CutSuffix(p, "/"); ok && lockFiles[path.Base(dir)] != nil {
			found = append(found, dir)
		}
	}
	return found, nil
}

// ignoredThere says whether git ignores the place in the copy as well, whose .gitignore can be another one. Git is asked for a
// file in it, since a rule for folders only does not hit a name that is not there yet. A name such as ":!x" would be a pattern.
func (j *job) ignoredThere(ctx context.Context, place string) (bool, error) {
	_, err := j.git(ctx, j.to, []byte("./"+place+"/x\x00"), "check-ignore", "-q", "-z", "--stdin")
	var code interface{ ExitCode() int }
	if errors.As(err, &code) && code.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// git asks the repository of dir and no other one above it. It runs no program of the repository and takes no lock.
func (j *job) git(ctx context.Context, dir string, in []byte, args ...string) ([]byte, error) {
	return j.o.Git(ctx, gitwork.Run{
		Dir:   dir,
		Env:   []string{"GIT_OPTIONAL_LOCKS=0", "GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir)},
		Stdin: in,
		Args:  append([]string{"-c", "core.fsmonitor=false"}, args...),
	})
}

func skipAll(places []string, why string) []Result {
	all := make([]Result, len(places))
	for i, p := range places {
		all[i] = Result{Path: p, Skipped: why}
	}
	return all
}

// inProject says whether an absolute path leads into the project, or to a folder around it, through which another link can lead
// into it. One that leads nowhere counts too: its place may still come, and a folder too many that is left out costs an install.
func (j *job) inProject(p string) bool {
	real, err := filepath.EvalSymlinks(p)
	return err != nil || below(real, j.from) || below(j.from, real)
}

// below says whether p is the folder dir or something in it. Not by the names: a disk can take two of them for one.
func below(p, dir string) bool {
	want, err := os.Stat(dir)
	for err == nil {
		var is os.FileInfo
		if is, err = os.Stat(p); err == nil && os.SameFile(is, want) {
			return true
		}
		if p == filepath.Dir(p) {
			return false
		}
		p = filepath.Dir(p)
	}
	return true
}

// leadsAway says whether a link in the project's folder dir, relative to the project, would lead the copy into the project, or
// to another place than it leads the project to. A link that stays inside leads the copy into the copy.
func (j *job) leadsAway(dir, target string) bool {
	if filepath.IsAbs(target) {
		return j.inProject(target)
	}
	if filepath.IsLocal(filepath.Join(dir, target)) {
		return false
	}
	leads := filepath.Join(j.from, dir, target)
	return leads != filepath.Join(j.to, dir, target) || j.inProject(leads)
}
