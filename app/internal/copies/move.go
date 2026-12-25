//go:build unix

package copies

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	slashpath "path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// moveLock is held while a branch moves, so that what puts a cut move right never meets a move that runs.
func moveLock(p project) string { return "move-" + p.key() }

// move puts branch from one commit onto a later one, with the folder that has it checked out, if one has (copies.md §8
// step 3): Update the copy's own branch, Merge and Undo the target. The step is stored before anything changes. When git is
// done the step is out of r and r says what the move means (moved): the caller stores r, so the two reach the disk together.
// wait is set, and nothing changed, when the folder does not allow it now, or (target_moves) when branch is not at from or
// somebody went to it or away from it meanwhile: then the move can be tried again.
func (e *Engine) move(ctx context.Context, p project, r *record, kind stepKind, branch, from, to string) (wait *contract.CopyWait, err error) {
	lock, err := e.lock(ctx, moveLock(p))
	if err != nil {
		return nil, err
	}
	defer letGo(lock)
	if at, err := e.tip(ctx, p, branch); err != nil {
		return nil, err
	} else if at != from {
		return waitFor(contract.CopyWaitTarget), nil
	}
	dir, err := e.folderOn(ctx, p, branch)
	if err != nil {
		return nil, err
	}
	if dir != "" && !exists(dir) {
		return nil, fmt.Errorf("git has %s checked out in %s, and that folder is gone: `git worktree prune` makes the branch free", branch, dir)
	}
	files, err := e.changes(ctx, p.dir, from, to)
	if err != nil {
		return nil, err
	}
	s := step{Kind: kind, Dir: dir, Branch: branch, From: from, To: to, StartedAt: e.now()}
	h, err := e.heldFor(ctx, p, s)
	if err != nil {
		return nil, err
	}
	if exists(h.lock) && !h.ours() {
		return waitFor(contract.CopyWaitBusy), nil
	}
	index, _ := os.Stat(h.index)
	if wait, s.Was, err = e.blocked(ctx, p, dir, branch, files); wait != nil || err != nil {
		return wait, err
	}
	r.Step = &s
	if err := e.store(r); err != nil {
		return nil, err
	}
	ctx = context.WithoutCancel(ctx) // what began is finished first
	how, wait, err := e.land(ctx, p, r, s, h, index, files)
	switch how {
	case landed:
		return nil, e.moved(ctx, p, r)
	case asBefore: // at once: while a step is stored, a lock file of somebody else can pass for one of this git
		r.Step = nil
		err = errors.Join(err, e.store(r))
	}
	return wait, err
}

// outcome is what became of a move.
type outcome int

const (
	cut      outcome = iota // half way: the step stays, and the next call puts it right
	asBefore                // nothing changed, or everything is back
	landed
)

// land runs the git of a move while Lunafold holds the folder. index is the folder's index as blocked saw it, files are what
// the move changes.
func (e *Engine) land(ctx context.Context, p project, r *record, s step, h held, index fs.FileInfo, files []change) (outcome, *contract.CopyWait, error) {
	dir := s.Dir
	args := []string{"merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", "--no-verify-signatures", "--no-squash", "--no-stat", s.To}
	if dir == "" {
		dir = p.dir
		args = []string{"fetch", "-q", "--no-tags", "--no-prune", "--no-recurse-submodules", "--no-write-fetch-head", ".", s.To + ":refs/heads/" + s.Branch}
	}
	run, err := e.changing(ctx, r, dir, "branch."+s.Branch+".mergeOptions", "", "protocol.file.allow", "always")
	if err != nil {
		return asBefore, nil, err
	}
	run.env = append(run.env, "GIT_REFLOG_ACTION=lunafold")

	if ok, err := h.take(); err != nil {
		return asBefore, nil, fmt.Errorf("own copies: %w", err)
	} else if !ok {
		return asBefore, waitFor(contract.CopyWaitBusy), nil
	}
	on, err := e.headOf(ctx, dir)
	if err != nil {
		return asBefore, nil, errors.Join(err, h.drop())
	}
	// Until the folder was held, somebody can have switched there, or staged something.
	if now, _ := os.Stat(h.index); e.sameBranch(ctx, p, on, s.Branch) != (s.Dir != "") || !sameFile(index, now) {
		return asBefore, waitFor(contract.CopyWaitTarget), h.drop()
	}
	if s.Dir != "" {
		if run, err = e.guarded(run, on); err != nil {
			return asBefore, nil, errors.Join(err, h.drop())
		}
		run.env = append(run.env, h.env())
	}
	_, gitErr := e.gitWith(ctx, run, args...)
	if killed(gitErr) {
		if err := e.dropLocks(ctx, p, s); err != nil {
			return cut, nil, errors.Join(gitErr, err)
		}
	}
	if there, err := e.onBranch(ctx, p, s.Branch, s.To); err != nil {
		return cut, nil, err
	} else if there {
		if err := e.arrived(ctx, p, r, s, h); err != nil {
			return cut, nil, err
		}
		return landed, nil, nil
	}

	if paths := refused(gitErr, files); len(paths) > 0 {
		return asBefore, &contract.CopyWait{Reason: contract.CopyWaitFiles, Paths: paths}, h.drop()
	}
	if err := e.takeBack(ctx, r, s, h); err != nil {
		return cut, nil, errors.Join(gitErr, err, h.drop())
	}
	if on, err := e.headOf(ctx, dir); err == nil && e.sameBranch(ctx, p, on, s.Branch) != (s.Dir != "") {
		return asBefore, waitFor(contract.CopyWaitTarget), nil // `git switch -c` holds no lock of the index
	}
	if lockedOut(gitErr, s.Branch) { // another git was faster
		return asBefore, waitFor(contract.CopyWaitBusy), nil
	}
	if at, err := e.tip(ctx, p, s.Branch); err == nil && at != s.From && gitErr != nil {
		return asBefore, waitFor(contract.CopyWaitTarget), nil
	}
	if gitErr == nil {
		gitErr = fmt.Errorf("git %s did not bring %s to %s", args[0], s.Branch, s.To)
	}
	return asBefore, nil, gitErr
}

// arrived is called when the branch of a step has moved. In the folder that has the branch, git worked on the second index:
// it becomes the folder's. When no folder had the branch, somebody can have come to it in the project's folder, in the moment
// before Lunafold held that: it has the files from before the move then, and gets the new ones.
func (e *Engine) arrived(ctx context.Context, p project, r *record, s step, h held) error {
	if s.Dir != "" {
		return h.keep()
	}
	on, err := e.headOf(ctx, p.dir)
	if err != nil {
		return err
	}
	if !e.sameBranch(ctx, p, on, s.Branch) {
		return h.drop()
	}
	run, err := e.changing(ctx, r, p.dir)
	if err != nil {
		return err
	}
	run.env = append(run.env, h.env())
	if _, err := e.gitWith(ctx, run, "read-tree", "-m", "-u", s.From, s.To); err != nil {
		e.deps.Logger.Warn("own copies: a folder that somebody switched while its branch moved", "copyId", r.Copy.CopyID, "err", err)
		return h.drop()
	}
	return h.keep()
}

// heldFor is the lock of the folder that a step changes. A branch that no folder has moves while the project's folder is
// held: nobody comes to it there meanwhile.
func (e *Engine) heldFor(ctx context.Context, p project, s step) (held, error) {
	dir := s.Dir
	if dir == "" {
		dir = p.dir
	}
	own, err := e.gitDir(ctx, dir)
	return heldIn(own), err
}

// sameFile reports whether an index is the one that it was: git makes a new file each time.
func sameFile(a, b fs.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.ModTime().Equal(b.ModTime())
}

func waitFor(reason contract.CopyWaitReason) *contract.CopyWait {
	return &contract.CopyWait{Reason: reason, Paths: []string{}}
}

// refused are the files for which git refused a move as a whole, before it changed anything. files are what the move
// changes. Git ends with 1 also when it fails half way, and in a sparse checkout it lists other files then, to warn.
func refused(err error, files []change) []string {
	var g *gitError
	if !errors.As(err, &g) || g.code != 1 {
		return nil
	}
	return slices.DeleteFunc(g.paths(), func(path string) bool {
		return !slices.ContainsFunc(files, func(f change) bool { return f.path == path || strings.HasPrefix(f.path, path+"/") })
	})
}

// fileWas is how a file stood before a move, where that is step.Was.
type fileWas string

const (
	wasDone    fileWas = "done"    // the index has it as To has it: git leaves it alone
	wasDeleted fileWas = "deleted" // somebody deleted it, and the move does too
	wasOutside fileWas = "outside" // a sparse checkout does not have it on the disk, and the move deletes it
)

// blocked says what keeps branch from moving in dir ("" = no folder has it), and else what step.Was is to hold. files are
// what the move changes. Git looks as well, but it writes a file again that somebody deleted without a commit; where a
// file becomes a folder or the other way round, it can delete what is staged there; and in a sparse checkout it writes
// over what it does not track.
func (e *Engine) blocked(ctx context.Context, p project, dir, branch string, files []change) (*contract.CopyWait, map[string]fileWas, error) {
	locks, err := e.lockFiles(ctx, p, dir, branch)
	if err != nil {
		return nil, nil, err
	}
	busy := slices.ContainsFunc(locks[1:], exists) // packed-refs.lock keeps no branch from moving
	if dir == "" {
		busy = busy || e.inUse(ctx, p, branch)
	} else if !busy {
		if busy, err = e.unfinished(ctx, dir); err != nil {
			return nil, nil, err
		}
	}
	if busy {
		return waitFor(contract.CopyWaitBusy), nil, nil
	}
	if dir == "" {
		return nil, nil, nil
	}

	index, err := e.index(ctx, top(dir))
	if err != nil {
		return nil, nil, err
	}
	was := map[string]fileWas{}
	leaves := map[string]bool{} // for each file of the move
	var goes []fs.FileInfo      // files that make room
	for _, f := range files {
		leaves[f.path] = f.new.mode == noFile
		now := index[f.path]
		fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(f.path)))
		switch {
		case now.is(f.new):
			was[f.path] = wasDone
		case f.new.mode != noFile:
		case err == nil:
			goes = append(goes, fi)
		case now.tag == 'S':
			was[f.path] = wasOutside
		default:
			was[f.path] = wasDeleted
		}
	}
	wait := waitFor(contract.CopyWaitFiles)
	for path := range index { // in a folder that the move or somebody has a file for: it can be in the index alone
		for up := range folders(path) {
			if _, moves := leaves[up]; moves && !leaves[path] {
				wait.Paths = append(wait.Paths, up)
			}
		}
	}
	for _, f := range files {
		now, at := index[f.path], ""
		switch {
		case now.tag == 0 && (f.old.mode == noFile || f.new.mode == noFile):
			at = inTheWay(dir, f.path, goes)
		case !now.is(f.old) && !now.is(f.new), now.is(f.old) && now.tag == 'C' && was[f.path] != wasDeleted:
			at = f.path
		}
		for up := range folders(f.path) {
			if f.new.mode != noFile && index[up].tag != 0 && !leaves[up] {
				at = up
			}
		}
		if at != "" {
			wait.Paths = append(wait.Paths, at)
		}
	}
	if len(wait.Paths) == 0 {
		return nil, was, nil
	}
	slices.Sort(wait.Paths)
	wait.Paths = slices.Compact(wait.Paths) // one file can be above several new ones
	return wait, nil, nil
}

// inTheWay is what is at path in dir, or above it, and is not in the index there: path itself, for a file or a folder that
// holds one, or a file above it. "" when the place is free. goes are the files that make room. They count as files, not by
// their names: for some disks Case.txt and case.txt are one.
func inTheWay(dir, path string, goes []fs.FileInfo) string {
	stays := func(fi fs.FileInfo) bool {
		return !slices.ContainsFunc(goes, func(g fs.FileInfo) bool { return os.SameFile(g, fi) })
	}
	for i := range path + "/" {
		if i < len(path) && path[i] != '/' {
			continue
		}
		fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(path[:i])))
		if err != nil || !fi.IsDir() && !stays(fi) {
			return "" // so nothing is below it either
		}
		if !fi.IsDir() {
			return path[:i]
		}
	}
	err := filepath.WalkDir(filepath.Join(dir, filepath.FromSlash(path)), func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, err := d.Info()
		if err == nil && stays(fi) {
			err = fs.ErrExist
		}
		return err
	})
	if err != nil {
		return path
	}
	return ""
}

// moved takes a step that is done out of r and writes down what it means.
func (e *Engine) moved(ctx context.Context, p project, r *record) error {
	s, c := *r.Step, &r.Copy
	switch s.Kind {
	case stepUpdate:
		if c.Base == s.From { // it had no commit of its own: when it still has none, it is as if it was made now
			if fresh, err := e.onBranch(ctx, p, c.Target, s.To); err != nil {
				return err
			} else if fresh {
				c.Base = s.To
			}
		}
	case stepMerge:
		c.Merge = &contract.CopyMerge{Commit: s.To, Into: s.From, At: s.StartedAt}
		r.stands(contract.CopyStateMerged)
		// The check ran beside the copy, which can have newer commits.
		if tip, err := e.tip(ctx, p, c.Branch); err != nil {
			return err
		} else if tip != "" {
			if whole, err := e.has(ctx, p, s.To, tip); err != nil {
				return err
			} else if !whole {
				r.stands(contract.CopyStateWorking)
			}
		}
	case stepUndo:
		undone := *c.Merge // who was told of that one may still read it
		undone.Undone = &contract.CopyUndo{Commit: s.To, Onto: s.From, At: s.StartedAt}
		c.Merge = &undone
		c.Check, c.Review = nil, nil // the owner's answer went with the merge
		if c.State != contract.CopyStateKept && c.State != contract.CopyStateSaved {
			r.stands(contract.CopyStateWorking)
		}
	}
	r.Step = nil
	return nil
}

// stands sets where the copy stands. What belongs to another state goes.
func (r *record) stands(state contract.CopyState) {
	r.Copy.State = state
	if state != contract.CopyStateConflicts {
		r.Copy.Conflicts = nil
	}
	if state != contract.CopyStateWaiting {
		r.Copy.Waiting = nil
	}
}

// finishMove settles a move, or a save, that was cut (copies.md §11): a branch that has the new commit is done, else the
// folder goes back file by file.
func (e *Engine) finishMove(ctx context.Context, p project, r *record) error {
	lock, err := e.lock(ctx, moveLock(p))
	if err != nil {
		return err
	}
	defer letGo(lock)
	ctx = context.WithoutCancel(ctx)
	s := *r.Step
	if s.Dir != "" && !exists(filepath.Join(s.Dir, ".git")) { // renamed since, or deleted
		if s.Dir, err = e.folderOn(ctx, p, s.Branch); err != nil {
			return err
		}
		if !exists(filepath.Join(s.Dir, ".git")) {
			s.Dir = ""
		}
	}
	if err := e.dropLocks(ctx, p, s); err != nil {
		return err
	}
	h, err := e.heldFor(ctx, p, s)
	if err != nil {
		return err
	}
	if s.Kind == stepSave {
		if err := e.endSave(ctx, p, s, h); err != nil {
			return err
		}
		r.Step = nil
		return e.store(r)
	}
	there := false
	if _, err := e.gitTop(ctx, p.dir, "cat-file", "-e", s.To); exitCode(err) > 0 {
		// Git pruned the commit in the weeks since, so nothing says any more what it brought.
		e.deps.Logger.Warn("own copies: a cut move is left as it is", "copyId", r.Copy.CopyID, "err", err)
		s.Dir = ""
	} else if there, err = e.onBranch(ctx, p, s.Branch, s.To); err != nil {
		return err
	}
	switch {
	case there:
		if h.ours() { // else its git was done, or somebody deleted the lock
			if err := e.arrived(ctx, p, r, s, h); err != nil {
				return err
			}
		}
		if err := e.moved(ctx, p, r); err != nil {
			return err
		}
		if s.Kind == stepUpdate && r.Copy.State != contract.CopyStateMerged { // List sees new work in a merged one
			r.stands(contract.CopyStateWorking)
		}
	case s.Dir == "": // only the branch was to move, and git moves that as a whole
		if err := h.drop(); err != nil {
			return err
		}
		r.Step = nil
	default:
		if ok, err := h.take(); err != nil {
			return fmt.Errorf("own copies: %w", err)
		} else if !ok {
			return contract.RefuseCopy(contract.CopyRefusalBusy, nil, "another git works in %s, where Lunafold was cut. Try again when it is done", s.Dir)
		}
		if err := e.takeBack(ctx, r, s, h); err != nil {
			return errors.Join(err, h.drop())
		}
		r.Step = nil
	}
	return e.store(r)
}

// takeBack puts the folder of a cut step back to where it was, and lets it go. Of the files that differ between its two
// commits, one with the new content, one that is gone and one that git had begun to write get the old content back, unless
// step.Was says that it was another way before. Any other content is somebody's and stays, and so does a file that the
// folder's own commit has changed since. The folder's index is as it was: git worked on another one (held).
func (e *Engine) takeBack(ctx context.Context, r *record, s step, h held) error {
	if s.Dir == "" {
		return h.drop()
	}
	files, err := e.changes(ctx, s.Dir, s.From, s.To)
	if err != nil {
		return err
	}
	since, err := e.changes(ctx, s.Dir, s.From, "HEAD")
	if err != nil {
		return err
	}
	theirs := map[string]bool{}
	for _, f := range since {
		theirs[f.path] = true
	}
	index, err := e.index(ctx, top(s.Dir))
	if err != nil {
		return err
	}
	files = slices.DeleteFunc(files, func(f change) bool {
		return theirs[f.path] || s.Was[f.path] != "" || index[f.path].tag == 'S' || f.old.mode == gitlink || f.new.mode == gitlink
	})
	if len(files) == 0 {
		return h.drop()
	}
	run, err := e.changing(ctx, r, s.Dir)
	if err != nil {
		return err
	}
	changed := false

	// What the new side brought goes first, then what is missing of the old one comes back.
	holds := func(side string, of func(change) entry) (map[string]bool, error) {
		is := map[string]bool{}
		err := e.withIndex(ctx, r, run, side, files, of, func(run gitRun) error {
			if _, err := e.gitWith(ctx, run, "update-index", "-q", "--refresh"); err != nil && exitCode(err) != 1 {
				return err
			}
			out, err := e.gitWith(ctx, run, "diff-files", "-z", "--name-only")
			for _, f := range files {
				is[f.path] = of(f).mode != noFile
			}
			for _, path := range fields(out) {
				is[path] = false
			}
			return err
		})
		return is, err
	}
	hasNew, err := holds(s.To, func(f change) entry { return f.new })
	if err != nil {
		return err
	}
	hasOld, err := holds(s.From, func(f change) entry { return f.old })
	if err != nil {
		return err
	}
	for _, f := range files {
		path := filepath.Join(s.Dir, filepath.FromSlash(f.path))
		if hasOld[f.path] || f.new.mode == noFile || !inside(s.Dir, f.path) {
			continue
		}
		goes := hasNew[f.path]
		if !goes {
			if goes, err = e.halfWritten(ctx, s, f, path); err != nil {
				return err
			}
		}
		if goes {
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("own copies: %w", err)
			}
			changed = true
		}
		if f.old.mode == noFile && !exists(path) { // the folders that git made for it
			for up := slashpath.Dir(f.path); up != "." && unix.Rmdir(filepath.Join(s.Dir, filepath.FromSlash(up))) == nil; up = slashpath.Dir(up) {
			}
		}
	}
	missing := slices.DeleteFunc(files, func(f change) bool {
		return f.old.mode == noFile || exists(filepath.Join(s.Dir, filepath.FromSlash(f.path))) || inTheWay(s.Dir, f.path, nil) != ""
	})
	if len(missing) > 0 {
		changed = true
		if err := e.withIndex(ctx, r, run, s.From, missing, func(f change) entry { return f.old }, func(run gitRun) error {
			_, err := e.gitWith(ctx, run, "checkout-index", "-q", "-a")
			return err
		}); err != nil {
			return err
		}
	}
	out, _ := e.gitTop(ctx, s.Dir, "config", "--type=bool", "core.sparseCheckout")
	sparse := strings.TrimSpace(out) == "true"
	if !changed && !sparse {
		return h.drop()
	}
	if err := h.again(); err != nil { // git's half of it, if it wrote one
		return fmt.Errorf("own copies: %w", err)
	}
	run.env = append(run.env, h.env())
	if _, err := e.gitWith(ctx, run, "update-index", "-q", "--refresh"); err != nil && exitCode(err) != 1 {
		return err // 1: other files of the folder are changed
	}
	if sparse { // what is staged outside the patterns git took from the disk, and it would pass for deleted
		if _, err := e.gitWith(ctx, run, "sparse-checkout", "reapply"); err != nil {
			e.deps.Logger.Info("own copies: the patterns of a sparse checkout after a cut move", "copyId", r.Copy.CopyID, "err", err)
		}
	}
	return h.keep()
}

// halfWritten reports whether the file at path is the beginning of what git was to write there.
func (e *Engine) halfWritten(ctx context.Context, s step, f change, path string) (bool, error) {
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
		return false, nil
	}
	have, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("own copies: %w", err)
	}
	run := top(s.Dir)
	run.env = append(run.env, "GIT_ATTR_SOURCE="+s.To)
	want, err := e.gitWith(ctx, run, "cat-file", "--filters", s.To+":"+f.path)
	return err == nil && strings.HasPrefix(want, string(have)), err
}

// withIndex calls do with run and an index of its own, which holds one side of files and nothing else. Git reads the
// attributes of that side's commit then: those on the disk can be of either side (git before 2.41 reads the disk).
func (e *Engine) withIndex(ctx context.Context, r *record, run gitRun, side string, files []change, of func(change) entry, do func(gitRun) error) error {
	index := e.file(r.Copy.CopyID + ".index")
	_ = os.Remove(index)
	defer os.Remove(index)
	run.env = append(slices.Clone(run.env), "GIT_INDEX_FILE="+index, "GIT_ATTR_SOURCE="+side)
	var entries strings.Builder
	for _, f := range files {
		if of(f).mode != noFile {
			entries.WriteString(of(f).info(f.path))
		}
	}
	run.stdin = entries.String()
	if _, err := e.gitWith(ctx, run, "update-index", "-z", "--index-info"); err != nil {
		return err
	}
	run.stdin = ""
	return do(run)
}

// changing is a git command that changes something in dir: it holds the copy's lock, and gets settings, names and values
// in turn. No hook runs in it, also not one that git's configuration names, which core.hooksPath does not cover (git 2.54).
func (e *Engine) changing(ctx context.Context, r *record, dir string, settings ...string) (gitRun, error) {
	out, err := e.gitTop(ctx, dir, "config", "-z", "--name-only", "--get-regexp", `^hook\..*\.command$`)
	if err != nil && exitCode(err) != 1 { // 1: there is none
		return gitRun{}, err
	}
	for _, name := range fields(out) {
		settings = append(settings, strings.TrimSuffix(name, ".command")+".enabled", "false")
	}
	// Not with -c: the name of a branch or a hook can hold a "=".
	env := []string{"GIT_CONFIG_COUNT=" + strconv.Itoa(len(settings)/2)}
	for i, v := range settings {
		env = append(env, "GIT_CONFIG_"+[]string{"KEY", "VALUE"}[i%2]+"_"+strconv.Itoa(i/2)+"="+v)
	}
	run := top(dir)
	run.env, run.hold = append(run.env, env...), r.lock
	return run, nil
}

// ---------------------------------------------------------------------------------------------
// What git says about branches, commits and folders
// ---------------------------------------------------------------------------------------------

// top is a git command in the top folder of a working tree. Should the .git there be gone, git does not take one from
// above.
func top(dir string) gitRun {
	return gitRun{dir: dir, env: []string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir)}}
}

func (e *Engine) gitTop(ctx context.Context, dir string, args ...string) (string, error) {
	return e.gitWith(ctx, top(dir), args...)
}

// entry is a file as a commit or an index has it: its mode and its object.
type entry struct{ mode, id string }

const (
	noFile  = "000000" // the mode of a file that a commit does not have
	gitlink = "160000" // the mode of a repository inside the project
)

// info is a line for `git update-index -z --index-info`.
func (n entry) info(path string) string { return n.mode + " " + n.id + "\t" + path + "\x00" }

// indexed is a file as the index of a folder has it, zero for none. tag is that of `git ls-files -t`: H, C when the disk
// has another or none, S when a sparse checkout does not have it on the disk.
type indexed struct {
	entry
	tag byte
}

// is reports whether the index has a file as a commit has it.
func (i indexed) is(n entry) bool { return i.entry == n || i.tag == 0 && n.mode == noFile }

func (e *Engine) index(ctx context.Context, run gitRun) (map[string]indexed, error) {
	out, err := e.gitWith(ctx, run, "ls-files", "-z", "-t", "-s", "-m")
	files := map[string]indexed{}
	for _, line := range fields(out) { // a file with C is listed with H first
		head, path, _ := strings.Cut(line, "\t")
		if h := strings.Fields(head); len(h) == 4 { // tag, mode, id, stage
			files[path] = indexed{entry{h[1], h[2]}, h[0][0]}
		}
	}
	return files, err
}

// change is a file that differs between two commits.
type change struct {
	path     string
	old, new entry
}

// changes lists the files that differ between two commits, by name.
func (e *Engine) changes(ctx context.Context, dir, from, to string) ([]change, error) {
	return e.diff(ctx, top(dir), "diff-tree", "-r", from, to)
}

// diff reads what a diff command of git's plumbing lists.
func (e *Engine) diff(ctx context.Context, run gitRun, args ...string) ([]change, error) {
	out, err := e.gitWith(ctx, run, slices.Insert(args, 1, "-z", "--raw", "--no-abbrev", "--no-renames")...)
	if err != nil {
		return nil, err
	}
	var files []change
	for f := fields(out); len(f) > 1; f = f[2:] {
		h := strings.Fields(strings.TrimPrefix(f[0], ":")) // old mode, new mode, old id, new id, status
		if len(h) != 5 {
			return nil, fmt.Errorf("git %s printed %q", args[0], f[0])
		}
		files = append(files, change{path: f[1], old: entry{h[0], h[2]}, new: entry{h[1], h[3]}})
	}
	return files, nil
}

// tip is the commit of a branch, "" when there is no such branch.
func (e *Engine) tip(ctx context.Context, p project, branch string) (string, error) {
	out, err := e.gitTop(ctx, p.dir, "rev-parse", "--verify", "-q", "refs/heads/"+branch+"^{commit}")
	if exitCode(err) == 1 {
		return "", nil
	}
	return strings.TrimSpace(out), err
}

// has reports whether commit is rev or in its history.
func (e *Engine) has(ctx context.Context, p project, rev, commit string) (bool, error) {
	_, err := e.gitTop(ctx, p.dir, "merge-base", "--is-ancestor", commit, rev)
	if exitCode(err) == 1 {
		return false, nil
	}
	return err == nil, err
}

// onBranch reports whether commit is on a branch, false also when there is no such branch.
func (e *Engine) onBranch(ctx context.Context, p project, branch, commit string) (bool, error) {
	at, err := e.tip(ctx, p, branch)
	if err != nil || at == "" || at == commit {
		return at != "", err
	}
	return e.has(ctx, p, at, commit)
}

// sameBranch reports whether two names are one branch: a disk can take Main and main for one file, and git takes either then.
func (e *Engine) sameBranch(ctx context.Context, p project, a, b string) bool {
	if a == b || !strings.EqualFold(a, b) {
		return a == b
	}
	fold, _ := e.gitTop(ctx, p.dir, "config", "--type=bool", "core.ignorecase")
	return strings.TrimSpace(fold) == "true"
}

// folderOn is the folder that has branch checked out, "" for none.
func (e *Engine) folderOn(ctx context.Context, p project, branch string) (string, error) {
	// The project's folder first: git lists the main one by where its .git is, which can be elsewhere (a submodule's).
	on, err := e.headOf(ctx, p.dir)
	if err != nil {
		return "", err
	}
	if e.sameBranch(ctx, p, on, branch) {
		return p.dir, nil
	}
	out, err := e.gitTop(ctx, p.dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", err
	}
	dir := ""
	for _, line := range fields(out) {
		if d, ok := strings.CutPrefix(line, "worktree "); ok {
			dir = d
		} else if on, ok := strings.CutPrefix(line, "branch refs/heads/"); ok && e.sameBranch(ctx, p, on, branch) {
			return dir, nil
		}
	}
	return "", nil
}

// gitDir is the git directory of a folder: for a worktree its own part of the repository's.
func (e *Engine) gitDir(ctx context.Context, dir string) (string, error) {
	out, err := e.gitTop(ctx, dir, "rev-parse", "--absolute-git-dir")
	return strings.TrimSuffix(out, "\n"), err
}

// unfinished reports whether a merge, rebase, cherry-pick, revert or bisect runs in a folder, or conflicts are left in it.
func (e *Engine) unfinished(ctx context.Context, dir string) (bool, error) {
	own, err := e.gitDir(ctx, dir)
	if err != nil {
		return false, err
	}
	for _, f := range []string{"rebase-merge", "rebase-apply", "BISECT_LOG", "sequencer/todo"} {
		if exists(filepath.Join(own, f)) {
			return true, nil
		}
	}
	// These are no files in a repository of the format reftable.
	run := top(dir)
	run.stdin = "MERGE_HEAD\nCHERRY_PICK_HEAD\nREVERT_HEAD\n"
	out, err := e.gitWith(ctx, run, "cat-file", "--batch-check=%(objecttype)")
	if err != nil || slices.Contains(strings.Split(out, "\n"), "commit") {
		return err == nil, err
	}
	out, err = e.gitTop(ctx, dir, "ls-files", "-z", "--unmerged") // all that `git stash pop` leaves of its conflicts
	return out != "", err
}

// inUse reports whether a rebase or a bisect in some folder of the repository began on branch, or moves it in the end.
// Such a folder has a commit checked out meanwhile, not the branch.
func (e *Engine) inUse(ctx context.Context, p project, branch string) bool {
	owns := []string{p.common}
	worktrees, _ := os.ReadDir(filepath.Join(p.common, "worktrees"))
	for _, w := range worktrees {
		owns = append(owns, filepath.Join(p.common, "worktrees", w.Name()))
	}
	for _, own := range owns {
		for _, f := range []string{"rebase-merge/head-name", "rebase-merge/update-refs", "rebase-apply/head-name", "BISECT_START"} {
			text, _ := os.ReadFile(filepath.Join(own, f))
			for line := range strings.Lines(string(text)) {
				if e.sameBranch(ctx, p, strings.TrimPrefix(strings.TrimSpace(line), "refs/heads/"), branch) {
					return true
				}
			}
		}
	}
	return false
}

// lockFiles are the files with which git keeps others away while branch moves in dir ("" = in no folder), for a moment each.
// The first is of all refs that are packed. The one of the index is not among them: Lunafold takes that itself (held).
func (e *Engine) lockFiles(ctx context.Context, p project, dir, branch string) ([]string, error) {
	var files []string
	for _, f := range []string{"packed-refs.lock", "refs/heads/" + branch + ".lock", "reftable/tables.list.lock"} {
		files = append(files, filepath.Join(p.common, filepath.FromSlash(f)))
	}
	if dir == "" {
		return files, nil
	}
	own, err := e.gitDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	for _, f := range []string{"HEAD.lock", "ORIG_HEAD.lock", "reftable/tables.list.lock"} {
		files = append(files, filepath.Join(own, filepath.FromSlash(f)))
	}
	return files, nil
}

// dropLocks deletes the lock files that the killed git of a step left: those made within gitLockMaxWaitMs after it began.
func (e *Engine) dropLocks(ctx context.Context, p project, s step) error {
	files, err := e.lockFiles(ctx, p, s.Dir, s.Branch)
	if err != nil {
		return err
	}
	for _, f := range files {
		fi, err := os.Lstat(f)
		if err != nil {
			continue
		}
		// A disk can round a time down, by up to 2 s.
		if age := fi.ModTime().UnixMilli() - s.StartedAt; age < -2000 || age > contract.GitLockMaxWaitMs {
			continue
		}
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("own copies: %w", err)
		}
	}
	return nil
}

// killed reports whether somebody killed a git: it did not take its lock files away then.
func killed(err error) bool {
	var g *gitError
	return errors.As(err, &g) && g.code < 0
}

// lockedOut reports whether a git that was to change branch in a folder found the lock of another. On a full disk it names the
// lock as well, and says something else about it.
func lockedOut(err error, branch string) bool {
	var g *gitError
	return errors.As(err, &g) && strings.Contains(g.stderr, "File exists") && slices.ContainsFunc([]string{"index.lock", "HEAD.lock", "packed-refs.lock", "refs/heads/" + branch + ".lock"},
		func(name string) bool { return strings.Contains(g.stderr, name) })
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
