//go:build unix

package copies

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	slashpath "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Update implements contract.Copies (copies.md §5).
func (e *Engine) Update(ctx context.Context, copyID string) (contract.LocalCopy, error) {
	r, p, done, err := e.open(ctx, copyID)
	if err != nil {
		return contract.LocalCopy{}, err
	}
	defer done()
	if err := e.save(ctx, p, r); err != nil {
		return contract.LocalCopy{}, err
	}
	if _, _, err := e.bringUp(ctx, p, r); err != nil {
		return contract.LocalCopy{}, err
	}
	return r.Copy, nil
}

// save commits what is not committed in the copy and sets LeftOut (copies.md §5). Refusals: folder_gone, in_progress,
// other_branch, busy, submodules. Remove uses it too.
func (e *Engine) save(ctx context.Context, p project, r *record) (err error) {
	c := &r.Copy
	// Without its .git a git in the folder would find a repository around it.
	if _, err := os.Lstat(filepath.Join(c.Path, ".git")); errors.Is(err, fs.ErrNotExist) {
		return folderGone(c)
	}
	if at, err := e.gitTop(ctx, c.Path, "rev-parse", "--show-toplevel"); err != nil {
		return err
	} else if !samePlace(strings.TrimSuffix(at, "\n"), c.Path) {
		return contract.RefuseCopy(contract.CopyRefusalNoRepository, nil, "git in %s works in another folder, %s", c.Path, at)
	}
	if busy, err := e.unfinished(ctx, c.Path); err != nil {
		return err
	} else if busy {
		return contract.RefuseCopy(contract.CopyRefusalInProgress, nil, "a merge, rebase, cherry-pick, revert or bisect runs in %s, or it has conflicts. Finish that first", c.Path)
	}
	head, err := e.gitTop(ctx, c.Path, "symbolic-ref", "-q", "HEAD")
	if err != nil && exitCode(err) != 1 {
		return err
	}
	if strings.TrimSpace(head) != "refs/heads/"+c.Branch {
		return contract.RefuseCopy(contract.CopyRefusalOtherBranch, nil, "%s is not on its branch. Switch to %s first", c.Path, c.Branch)
	}
	_ = os.Remove(filepath.Join(c.Path, filepath.FromSlash(approvedFile(contract.CopyCopyScript)))) // left by a dead process
	changed, added, leftOut, err := e.unsaved(ctx, p, r)
	if err != nil {
		return err
	}
	c.LeftOut = leftOut
	if len(changed)+len(added) == 0 {
		return nil
	}

	// What the commands need comes first: once git began, nothing stops the rest.
	run, err := e.changing(ctx, r, c.Path)
	if err != nil {
		return err
	}
	who, err := e.committer(ctx, c.Path)
	if err != nil {
		return err
	}
	run.env = append(run.env, who...)
	tip, err := e.tip(ctx, p, c.Branch)
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	lock, err := e.lock(ctx, moveLock(p))
	if err != nil {
		return err
	}
	defer letGo(lock)
	s := step{Kind: stepSave, Dir: c.Path, Branch: c.Branch, From: tip, StartedAt: e.now()}
	h, err := e.heldFor(ctx, p, s)
	if err != nil {
		return err
	}
	if r.Step == nil { // a removal has one already, which goes on with everything
		r.Step = &s
		if err := e.store(r); err != nil {
			return err
		}
		defer func() { // at once, as in move: a caller can return without a store
			r.Step = nil
			err = errors.Join(err, e.store(r))
		}()
	}
	if ok, err := h.take(); err != nil {
		return fmt.Errorf("own copies: %w", err)
	} else if !ok {
		return contract.RefuseCopy(contract.CopyRefusalBusy, nil, "another git works in %s. Try again when it is done", c.Path)
	}
	run.env = append(run.env, h.env())
	out, err := e.commitAll(ctx, c, run, len(changed) > 0, added)
	if err != nil {
		if killed(err) {
			err = errors.Join(err, e.dropLocks(ctx, p, s))
		} else if lockedOut(err, c.Branch) {
			err = contract.RefuseCopy(contract.CopyRefusalBusy, nil, "another git works in %s. Try again when it is done", c.Path)
		}
		return errors.Join(err, e.endSave(ctx, p, s, h))
	}
	if err := h.keep(); err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	if out {
		_, _, c.LeftOut, err = e.unsaved(ctx, p, r)
	}
	return err
}

func folderGone(c *contract.LocalCopy) error {
	return contract.RefuseCopy(contract.CopyRefusalFolderGone, nil, "the folder of %s is gone. Its commits are on %s: bring it back first", c.Title, c.Branch)
}

// commitAll commits what is changed and added in a copy. out: something that the session had staged stays out.
func (e *Engine) commitAll(ctx context.Context, c *contract.LocalCopy, run gitRun, changed bool, added []string) (out bool, err error) {
	do := func(stdin string, args ...string) error {
		run.stdin = stdin
		_, err := e.gitWith(ctx, run, args...)
		return err
	}
	if changed {
		if err := do("", "add", "-u", "--sparse"); err != nil {
			return false, err
		}
	}
	if len(added) > 0 {
		run.env = append(run.env, "GIT_LITERAL_PATHSPECS=1")
		if err := do(strings.Join(added, "\x00"), "add", "--sparse", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return false, err
		}
	}
	run.stdin = ""
	staged, err := e.diff(ctx, run, "diff-index", "--cached", "HEAD")
	if err != nil {
		return false, err
	}
	if err := refuseLinks(c, staged); err != nil {
		return false, err
	}
	// A session that says `git add -A` stages also what no commit may have.
	var never, fresh []string
	for _, f := range staged {
		if f.old.mode == noFile {
			fresh = append(fresh, f.path)
		}
	}
	output, err := e.remade(ctx, c.Path, fresh)
	if err != nil {
		return false, err
	}
	for _, path := range fresh {
		if output[path] != "" || staysOut(c.Path, path) {
			never = append(never, path)
		}
	}
	if len(never) > 0 {
		if err := do(strings.Join(never, "\x00"), "update-index", "-z", "--force-remove", "--stdin"); err != nil {
			return false, err
		}
	}
	if len(never) < len(staged) { // git can also find nothing new in what it called changed
		err = do("", "commit", "-q", "--no-verify", "--no-gpg-sign", "--cleanup=whitespace", "-m", c.Title, "-m", "Saved by Lunafold.")
	}
	return len(never) > 0, err
}

// endSave lets the folder of a save go that failed or was cut: with the index that git wrote when its commit is on the
// branch, else as it was.
func (e *Engine) endSave(ctx context.Context, p project, s step, h held) error {
	at, err := e.tip(ctx, p, s.Branch)
	if err != nil {
		return err
	}
	if at != s.From && h.ours() {
		return h.keep()
	}
	return h.drop()
}

// staysOut reports whether a new file never gets into a commit: one that the never-synced list names, that is too large, or
// that Restore put aside.
func staysOut(dir, path string) bool {
	fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(path)))
	return contract.IsNeverSyncedFold(path, contract.FoldWide) || err == nil && fi.Size() > contract.CopyCommitFileMaxBytes ||
		strings.Contains("/"+path, "/"+setAside)
}

// remade gives for each of these new files the folder of contract.CopyRemadeFolders that it is in, when the commit in dir has
// nothing there: what a command wrote is no work, also where the project forgot to ignore it.
func (e *Engine) remade(ctx context.Context, dir string, files []string) (map[string]string, error) {
	in, dirs := map[string]string{}, []string{}
	for _, file := range files {
		for up := range folders(file) {
			if slices.Contains(contract.CopyRemadeFolders, slashpath.Base(up)) {
				if in[file] = up; !slices.Contains(dirs, up) {
					dirs = append(dirs, up)
				}
				break
			}
		}
	}
	if len(dirs) == 0 {
		return nil, nil
	}
	run := top(dir)
	run.env = append(run.env, "GIT_LITERAL_PATHSPECS=1")
	out, err := e.gitWith(ctx, run, append([]string{"ls-tree", "-z", "--name-only", "HEAD", "--"}, dirs...)...)
	if err != nil && exitCode(err) < 0 { // else there is no commit yet
		return nil, err
	}
	maps.DeleteFunc(in, func(_, up string) bool { return slices.Contains(fields(out), up) })
	return in, nil
}

// refuseLinks refuses a copy that adds or changes a repository inside the project: a commit has only its name.
func refuseLinks(c *contract.LocalCopy, files []change) error {
	var links []string
	for _, f := range files {
		if f.new.mode == gitlink {
			links = append(links, f.path)
		}
	}
	if len(links) == 0 {
		return nil
	}
	return contract.RefuseCopy(contract.CopyRefusalSubmodules, links, "%s adds or changes a repository inside the project, and a commit holds only its name. Take it out first", c.Title)
}

// unsaved lists the files of the copy that no commit has: the changed ones that git tracks, the new ones that save
// commits, and of those that it leaves alone the ones that LocalCopy.LeftOut names (copies.md §5).
func (e *Engine) unsaved(ctx context.Context, p project, r *record) (changed, added, leftOut []string, err error) {
	c := &r.Copy
	// Of a repository inside it git looks only at the commit: over one whose link leads nowhere it would die.
	out, err := e.gitTop(ctx, c.Path, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--ignore-submodules=dirty")
	if err != nil {
		return nil, nil, nil, err
	}
	leftOut = []string{}
	var fresh []string
	for _, f := range fields(out) {
		if state, path := f[:2], f[3:]; state != "??" {
			changed = append(changed, path)
		} else {
			fresh = append(fresh, path)
		}
	}
	fresh = apart(c.Path, fresh)
	output, err := e.remade(ctx, c.Path, fresh)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, path := range fresh {
		if up := output[path]; up != "" {
			unsure := slices.Contains(contract.CopyUnsureFolders, slashpath.Base(up)) && !exists(filepath.Join(p.dir, filepath.FromSlash(up)))
			if unsure && !slices.Contains(leftOut, up+"/") {
				leftOut = append(leftOut, up+"/")
			}
			continue
		}
		here, there := filepath.Join(c.Path, filepath.FromSlash(path)), filepath.Join(p.dir, filepath.FromSlash(path))
		fi, err := os.Lstat(here)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, nil, fmt.Errorf("own copies: %w", err)
		}
		if to := link(here); to != "" && samePlace(filepath.Dir(to), filepath.Join(p.common, "worktrees")) {
			continue // another worktree of this repository, as agents make for their helpers: its work has a branch of its own
		}
		alone := fi.IsDir() || staysOut(c.Path, path) // a folder here is a repository of its own
		// Where the project has a link to a folder, a folder of the copy's own is its work, with every file in it.
		same := inside(p.dir, path) && sameContent(here, there)
		if !alone && (same || exists(there) && slices.Contains(contract.CopyLocalFiles, path)) {
			// The copy got it from the project's folder. While git does not have it there, a merge could not put it there.
			_, err := e.gitTop(ctx, p.dir, "cat-file", "-e", "refs/heads/"+c.Target+":"+path)
			if err != nil && exitCode(err) < 0 {
				return nil, nil, nil, err
			}
			alone = err != nil
		}
		if !alone {
			added = append(added, path)
		} else if !same {
			leftOut = append(leftOut, path)
		}
	}
	return changed, added, leftOut, nil
}

// sameContent reports whether both are files with the same content, or links to the same place. A file that is too large for
// a commit is never the same.
func sameContent(a, b string) bool {
	x, errA := os.Lstat(a)
	y, errB := os.Lstat(b)
	if errA != nil || errB != nil || x.Mode().Type() != y.Mode().Type() || x.Size() != y.Size() || x.Size() > contract.CopyCommitFileMaxBytes {
		return false
	}
	switch x.Mode().Type() {
	case 0:
		one, errA := os.ReadFile(a)
		two, errB := os.ReadFile(b)
		return errA == nil && errB == nil && bytes.Equal(one, two)
	case fs.ModeSymlink:
		one, errA := os.Readlink(a)
		two, errB := os.Readlink(b)
		return errA == nil && errB == nil && one == two
	}
	return false
}

// bringUp merges the target into the copy, after an undo that the copy has not taken in yet (copies.md §5, §9). It returns
// the copy's commit and the target's that it holds. With conflicts it sets and stores them, and tip is "".
func (e *Engine) bringUp(ctx context.Context, p project, r *record) (tip, target string, err error) {
	c := &r.Copy
	if target, err = e.tip(ctx, p, c.Target); err != nil {
		return "", "", err
	}
	if target == "" {
		return "", "", contract.RefuseCopy(contract.CopyRefusalNoBranch, nil, "the branch %s, into which %s merges, is gone. Make it again, or keep the copy as a branch", c.Target, c.Title)
	}
	clash, err := e.joinUndo(ctx, p, r, target)
	if err != nil {
		return "", "", err
	}
	if clash == nil {
		before, err := e.tip(ctx, p, c.Branch)
		if err != nil {
			return "", "", err
		}
		from, err := e.workFrom(ctx, p, r, before, target)
		if err != nil {
			return "", "", err
		}
		if tip, clash, err = e.fit(ctx, p, r, before, target, from); err != nil {
			return "", "", err
		}
		if clash == nil {
			if clash, err = e.advance(ctx, p, r, before, tip, target); err != nil {
				return "", "", err
			}
		}
	}
	if clash != nil {
		r.stands(contract.CopyStateConflicts)
		c.Conflicts = clash
		return "", "", e.store(r)
	}
	r.Took = target
	// What was found out about this commit still holds, and a merged copy without new work is still merged.
	known := c.Check != nil && c.Check.Commit == tip && c.State != contract.CopyStateConflicts
	if c.State == contract.CopyStateMerged {
		left, err := e.changes(ctx, p.dir, target, tip)
		if err != nil {
			return "", "", err
		}
		known = len(left) == 0
	}
	if !known {
		r.stands(contract.CopyStateWorking)
	}
	return tip, target, e.store(r)
}

// joinUndo gives the copy the two commits of copies.md §9 step 3 when its merge was taken back on the target, by Undo or by
// hand, and it lacks that: one with the target as it was before the undo, and one with the undo and without its changes.
// Then the undone work is the copy's again.
func (e *Engine) joinUndo(ctx context.Context, p project, r *record, target string) (clash *contract.CopyConflicts, err error) {
	c := &r.Copy
	if c.Merge == nil {
		return nil, nil
	}
	before, err := e.tip(ctx, p, c.Branch)
	if err != nil {
		return nil, err
	}
	undos, err := e.reverts(ctx, p, before, target)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(undos, func(u revert) bool { return slices.Contains(u.of, c.Merge.Commit) })
	if i < 0 {
		return nil, nil
	}
	whole, clash, err := e.fit(ctx, p, r, before, undos[i].onto, "")
	if clash != nil || err != nil {
		return clash, err
	}
	kept, err := e.commitTree(ctx, c.Path, whole+"^{tree}", joinMessage(c)+"\nThe work that was undone there stays here.\n", whole, undos[i].commit)
	if err != nil {
		return nil, err
	}
	return e.advance(ctx, p, r, before, kept, undos[i].onto)
}

// revert is a commit that says which ones it takes back, as `git revert` and Undo write it. onto is the one before it.
type revert struct {
	commit, onto string
	of           []string
}

var revertsRe = regexp.MustCompile(`This reverts commit ([0-9a-f]{40,64})`)

// reverts are those that target has and tip lacks, oldest first.
func (e *Engine) reverts(ctx context.Context, p project, tip, target string) ([]revert, error) {
	out, err := e.gitTop(ctx, p.dir, "log", "-z", "--topo-order", "--reverse", "--format=%H %P%n%B", "--grep=This reverts commit ", target, "--not", tip)
	var found []revert
	for _, f := range fields(out) {
		head, text, _ := strings.Cut(f, "\n")
		if ids := strings.Fields(head); len(ids) > 1 {
			u := revert{commit: ids[0], onto: ids[1]}
			for _, m := range revertsRe.FindAllStringSubmatch(text, -1) {
				u.of = append(u.of, m[1])
			}
			found = append(found, u)
		}
	}
	return found, err
}

// workFrom is the commit from which the work of the copy counts, "" where git finds it. Git goes wrong in two cases, and
// takes away what is the copy's or brings back what the owner took away. The owner took commits off the target that the copy
// has (git commit --amend, git reset). Or a merge that brought commits of this copy was undone and is not its own: another
// copy had this one's branch in it. What counts then is the last commit of the target that the copy took in.
func (e *Engine) workFrom(ctx context.Context, p project, r *record, tip, target string) (string, error) {
	c := &r.Copy
	if k := c.Conflicts; k != nil {
		if has, err := e.has(ctx, p, tip, k.Commit); err != nil {
			return "", err
		} else if has { // somebody merged it, as copies.md §5 says
			r.Took = k.Commit
		}
	}
	if r.Took == "" {
		return "", nil
	}
	if has, err := e.has(ctx, p, tip, r.Took); !has || err != nil {
		return "", err
	}
	if has, err := e.has(ctx, p, target, r.Took); err != nil {
		return "", err
	} else if !has {
		if m := c.Merge; m != nil {
			if on, err := e.has(ctx, p, target, m.Commit); err != nil {
				return "", err
			} else if had, err := e.has(ctx, p, r.Took, m.Commit); err != nil {
				return "", err
			} else if had && !on { // the copy's own merge went from there: the copy keeps its work
				before, err := e.has(ctx, p, target, m.Into)
				if before || err != nil {
					return "", err
				}
				return m.Into, nil
			}
		}
		return r.Took, nil
	}
	undos, err := e.reverts(ctx, p, tip, target)
	if err != nil || len(undos) == 0 {
		return "", err
	}
	out, err := e.gitTop(ctx, p.dir, "rev-list", "--first-parent", tip, "--not", r.Took)
	if err != nil {
		return "", err
	}
	own := strings.Fields(out)
	for _, u := range undos {
		for _, merge := range u.of {
			brought, err := e.gitTop(ctx, p.dir, "rev-list", merge+"^@", "--not", merge+"^1")
			if exitCode(err) > 0 {
				continue // no such commit here
			}
			if err != nil {
				return "", err
			}
			if slices.ContainsFunc(strings.Fields(brought), func(id string) bool { return slices.Contains(own, id) }) {
				return r.Took, nil
			}
		}
	}
	return "", nil
}

func joinMessage(c *contract.LocalCopy) string {
	return fmt.Sprintf("Merge branch '%s' into %s\n", c.Target, c.Branch)
}

// fit is a commit with all of tip and of other: one of the two when it has the other in it, else a merge with tip first.
// from is from where the work in tip counts, "" for what git finds. clash is set when the two do not fit together.
func (e *Engine) fit(ctx context.Context, p project, r *record, tip, other, from string) (commit string, clash *contract.CopyConflicts, err error) {
	dir, ours, theirs := r.Copy.Path, tip, other
	if from != "" { // both as if they had nothing in common but that
		if ours, err = e.commitTree(ctx, dir, tip+"^{tree}", "The copy\n", from); err != nil {
			return "", nil, err
		}
		if theirs, err = e.commitTree(ctx, dir, other+"^{tree}", "The target\n", from); err != nil {
			return "", nil, err
		}
	} else if has, err := e.has(ctx, p, tip, other); has || err != nil {
		return tip, nil, err
	} else if has, err := e.has(ctx, p, other, tip); has || err != nil {
		return other, nil, err
	}
	// The target's side first: "merge=ours" in a .gitattributes means that one, as for an owner who merges the branch.
	tree, fits, paths, err := e.mergeTrees(ctx, dir, theirs, ours)
	if err != nil {
		return "", nil, err
	}
	if !fits {
		if from != "" { // who merges it by hand starts there as well
			if other, err = e.commitTree(ctx, dir, other+"^{tree}", joinMessage(&r.Copy), from, other); err != nil {
				return "", nil, err
			}
		}
		return "", &contract.CopyConflicts{Commit: other, Paths: paths}, nil
	}
	commit, err = e.commitTree(ctx, dir, tree, joinMessage(&r.Copy), tip, other)
	return commit, nil, err
}

// advance moves the copy from tip to commit, which brings other. clash is set when files that git does not have, or that
// changed since the save, are in the way in the copy.
func (e *Engine) advance(ctx context.Context, p project, r *record, tip, commit, other string) (clash *contract.CopyConflicts, err error) {
	if commit == tip {
		return nil, nil
	}
	wait, err := e.move(ctx, p, r, stepUpdate, r.Copy.Branch, tip, commit)
	if err != nil || wait == nil {
		return nil, err
	}
	if wait.Reason == contract.CopyWaitFiles {
		return &contract.CopyConflicts{Commit: other, Paths: wait.Paths}, nil
	}
	return nil, contract.RefuseCopy(contract.CopyRefusalBusy, nil, "another git works in %s. Try again when it is done", r.Copy.Path)
}

// mergeTrees merges two commits without touching a file (copies.md §5): the merged tree, or the files that do not fit
// with fits false. The list can be empty then. dir is a folder of the repository; its .gitattributes count.
func (e *Engine) mergeTrees(ctx context.Context, dir, ours, theirs string) (tree string, fits bool, paths []string, err error) {
	out, err := e.gitTop(ctx, dir, "merge-tree", "--write-tree", "--name-only", "-z", "--no-messages", ours, theirs)
	if err != nil && exitCode(err) != 1 {
		return "", false, nil, err
	}
	f := fields(out)
	if len(f) == 0 {
		return "", false, nil, errors.New("git merge-tree printed no tree")
	}
	return f[0], err == nil, append([]string{}, f[1:]...), nil
}

// commitTree writes a commit of a tree, with the owner's name or Lunafold's (copies.md §12), and moves nothing.
func (e *Engine) commitTree(ctx context.Context, dir, tree, message string, parents ...string) (string, error) {
	who, err := e.committer(ctx, dir)
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree}
	for _, parent := range parents {
		args = append(args, "-p", parent)
	}
	run := top(dir)
	run.stdin, run.env = message, append(run.env, who...)
	out, err := e.gitWith(ctx, run, args...)
	return strings.TrimSpace(out), err
}

// committer is the environment of a command that writes a commit: nothing for the name that git has, else Lunafold's.
func (e *Engine) committer(ctx context.Context, dir string) ([]string, error) {
	_, err := e.gitTop(ctx, dir, "var", "GIT_COMMITTER_IDENT")
	if err == nil || exitCode(err) < 0 {
		return nil, err
	}
	return []string{"GIT_AUTHOR_NAME=Lunafold", "GIT_AUTHOR_EMAIL=lunafold@localhost", "GIT_COMMITTER_NAME=Lunafold", "GIT_COMMITTER_EMAIL=lunafold@localhost"}, nil
}
