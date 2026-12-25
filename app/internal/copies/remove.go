//go:build unix

package copies

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Remove implements contract.Copies (copies.md §10).
func (e *Engine) Remove(ctx context.Context, copyID string, keepBranch bool) (contract.LocalCopy, error) {
	r, p, done, err := e.open(ctx, copyID)
	if err != nil {
		return contract.LocalCopy{}, err
	}
	defer done()
	state := contract.CopyStateSaved
	if keepBranch {
		state = contract.CopyStateKept
	}
	if r.Copy.State == state && !exists(p.worktree(r)) {
		return r.Copy, nil
	}
	if gone := r.beside(".gone-"); exists(gone) {
		return contract.LocalCopy{}, fmt.Errorf("own copies: %s is left of an earlier removal and cannot be deleted. Delete it first", gone)
	}
	r.Step = &step{Kind: stepRemove, KeepBranch: keepBranch, StartedAt: e.now()}
	if err = e.store(r); err == nil {
		err = e.finishRemove(ctx, p, r)
	}
	if err != nil {
		return contract.LocalCopy{}, err
	}
	return r.Copy, nil
}

// finishRemove goes on with a removal, also with one that was cut: every step can run again. Before anything is deleted,
// everything has its place; when that fails, the copy stays as it was.
func (e *Engine) finishRemove(ctx context.Context, p project, r *record) error {
	tip, err := e.sendAway(ctx, p, r)
	if err != nil {
		return errors.Join(err, e.comeBack(p, r))
	}
	ctx = context.WithoutCancel(ctx) // from here on it is finished
	if err := e.dropWorktree(ctx, p, r); err != nil {
		return err
	}
	kept := r.Step.KeepBranch
	if kept {
		err = e.bringBranch(ctx, p, r, tip)
	} else if kept, err = e.dropBranch(ctx, p, r, tip); lockedOut(err, r.Copy.Branch) {
		kept, err = true, nil // a lock that is none of ours, such as of a git that died: the branch stays
	}
	if err != nil {
		return err
	}
	if err := e.went(r, kept); err != nil {
		return err
	}
	e.dropGone(r)
	return nil
}

// sendAway commits what is left to commit, runs `copy.sh drop` in the copy and takes its folder away (leave).
func (e *Engine) sendAway(ctx context.Context, p project, r *record) (tip string, err error) {
	if !exists(r.beside(".gone-")) {
		there, err := e.reach(ctx, p, r)
		if err != nil {
			return "", err
		}
		if there {
			if err := opened(r.Copy.Path); err != nil {
				return "", err
			}
			// A session that was stopped can leave its git's lock file, and this index goes in any case. Where save refuses (a
			// rebase, another branch) or git cannot commit, leave makes a commit beside the branch.
			_ = os.Remove(filepath.Join(p.worktree(r), "index.lock"))
			if err := e.save(ctx, p, r); err != nil {
				e.deps.Logger.Info("own copies: a copy goes without a last commit on its branch", "copyId", r.Copy.CopyID, "err", err)
			}
			if err := e.script(ctx, p, r, "drop"); err != nil {
				return "", err
			}
		}
	}
	return e.leave(ctx, p, r)
}

// opened opens the folders below dir that are closed to their owner (such as mode 000). Git says nothing of what is in one
// and ends with 0, and what it does not see is not kept.
func opened(dir string) error {
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			var fi fs.FileInfo
			if fi, err = d.Info(); err == nil && fi.Mode().Perm()&0o500 != 0o500 {
				err = os.Chmod(path, fi.Mode().Perm()|0o700)
			}
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil // a program that still runs took it away
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	return nil
}

// comeBack ends a removal that cannot be done, such as with a folder in the copy that belongs to root: the copy's folder
// goes back to its place, and everything that was moved out of it goes back into it. A copy that was being brought back is
// whole then as well.
func (e *Engine) comeBack(p project, r *record) error {
	gone, own := r.beside(".gone-"), p.worktree(r)
	if !exists(own) {
		if r.hasFolder() || r.Step.Kind == stepRestore {
			return nil // the deleting began: the next call goes on with it
		}
	} else if exists(gone) && filepath.Base(link(r.Copy.Path)) != filepath.Base(own) { // else gone is left of an earlier removal
		// A program that still runs can have made the folder again at its place: what it wrote goes into the copy.
		err := moveInto(r.Copy.Path, gone)
		if err == nil {
			err = os.Rename(gone, r.Copy.Path)
		}
		if err != nil {
			return fmt.Errorf("own copies: %w", err)
		}
		if err := r.putBack(p); err != nil {
			return err
		}
	}
	if !r.hasFolder() && link(r.Copy.Path) != "" {
		r.stands(contract.CopyStateWorking)
		r.Copy.SavedUntil = nil
	}
	r.Step = nil
	return e.store(r)
}

// putBack moves everything from the ".saved-" folder to where it was.
func (r *record) putBack(p project) error {
	saved := r.beside(".saved-")
	if fi, err := os.Lstat(saved); err != nil || !fi.IsDir() {
		return nil // there was nothing to save
	}
	err := moveInto(filepath.Join(saved, ".git", "modules"), filepath.Join(p.worktree(r), "modules"))
	if err == nil {
		_ = unix.Rmdir(filepath.Join(saved, ".git"))
		err = moveInto(saved, r.Copy.Path)
	}
	if err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	return nil
}

// went stores that a copy has no folder any more. From now on Restore can bring it back for copySavedDays.
func (e *Engine) went(r *record, kept bool) error {
	state := contract.CopyStateSaved
	if kept {
		state = contract.CopyStateKept
	}
	r.stands(state)
	r.Copy.SavedUntil, r.Step = new(e.now()+savedMs), nil
	return e.store(r)
}

const savedMs = int64(contract.CopySavedDays * 24 * time.Hour / time.Millisecond)

// leave takes a copy's folder from its place and keeps everything that only the copy had: each commit gets a ref, each file
// that git does not hold goes to the ".saved-" folder (copies.md §10). It returns the last commit of the copy's branch, which
// the first ref names. It can run again: what is kept already is not in the folder any more.
func (e *Engine) leave(ctx context.Context, p project, r *record) (tip string, err error) {
	if err := r.goAside(p); err != nil { // from here on nobody works in it
		return "", err
	}
	var commit string
	if exists(r.beside(".gone-")) && exists(p.worktree(r)) {
		if commit, err = e.saveFiles(ctx, p, r); err != nil {
			return "", err
		}
	}
	return e.nameCommits(ctx, p, r, commit)
}

// saveFiles keeps the files of a copy whose folder went aside: those that git does not hold move to the ".saved-" folder,
// and commit is a new one with everything else that is not committed, where save could not do it.
func (e *Engine) saveFiles(ctx context.Context, p project, r *record) (commit string, err error) {
	gone, saved, own := r.beside(".gone-"), r.beside(".saved-"), p.worktree(r)
	keep := func(name string) error {
		err := os.MkdirAll(saved, 0o700)
		if err == nil {
			_, err = mkdirs(gone, saved, path.Dir(strings.TrimSuffix(name, "/")))
		}
		if err == nil {
			err = moveInto(filepath.Join(gone, name), filepath.Join(saved, name))
		}
		if err != nil {
			return fmt.Errorf("own copies: %w", err)
		}
		return nil
	}

	// Git works in the folder at its other place, with an index of its own: so neither a lock file nor half a rebase is in
	// the way, and nothing of the copy changes.
	run, err := e.changing(ctx, r, p.dir)
	if err != nil {
		return "", err
	}
	there, moved, index := *e, *r, e.file(r.Copy.CopyID+".index")
	there.env = slices.Concat(e.env, run.env, []string{"GIT_DIR=" + own, "GIT_WORK_TREE=" + gone, "GIT_INDEX_FILE=" + index, "GIT_LITERAL_PATHSPECS=1"})
	moved.Copy.Path = gone
	git := func(stdin string, args ...string) (string, error) {
		return there.gitWith(ctx, gitRun{dir: gone, stdin: stdin, hold: r.lock}, args...)
	}
	defer os.Remove(index)
	if err = copyIndex(filepath.Join(own, "index"), index); errors.Is(err, fs.ErrNotExist) {
		_, err = git("", "read-tree", "HEAD")
	}
	if err != nil {
		return "", err
	}

	// First the repositories inside the copy of which a commit has only the name: git would look into them, and one of a
	// submodule does not find its files at another place.
	listed, err := git("", "ls-files", "-z", "--format=%(objectmode) %(path)")
	if err != nil {
		return "", err
	}
	var links []string
	for _, name := range gitlinks(listed) {
		if exists(filepath.Join(gone, name)) && !inside(gone, name+"/") {
			links = append(links, name) // a link, or behind one: what it leads to is not the copy's
			continue
		}
		in, _ := os.ReadDir(filepath.Join(gone, name))
		for _, f := range in {
			if err := keep(name + "/" + f.Name()); err != nil {
				return "", err
			}
		}
	}
	if len(links) > 0 { // git looks at no folder where the index has a repository and the disk a link
		if _, err := git(strings.Join(links, "\x00"), "update-index", "-z", "--force-remove", "--stdin"); err != nil {
			return "", err
		}
	}
	if modules := filepath.Join(own, "modules"); exists(modules) {
		if err = os.MkdirAll(filepath.Join(saved, ".git"), 0o700); err == nil {
			err = moveInto(modules, filepath.Join(saved, ".git", "modules"))
		}
		if err != nil {
			return "", fmt.Errorf("own copies: %w", err)
		}
	}

	// An edit that the index hides counts as well. A small letter: assumed unchanged; S: not in the folder, says the index.
	if listed, err = git("", "ls-files", "-z", "-v"); err != nil {
		return "", err
	}
	var hidden []string
	for _, f := range fields(listed) {
		if (f[0] == 'S' || f[0] >= 'a') && exists(filepath.Join(gone, f[2:])) {
			hidden = append(hidden, f[2:])
		}
	}
	for _, flag := range []string{"--no-assume-unchanged", "--no-skip-worktree"} {
		if len(hidden) > 0 {
			if _, err := git(strings.Join(hidden, "\x00"), "update-index", "-z", flag, "--stdin"); err != nil {
				return "", err
			}
		}
	}

	changed, added, _, err := there.unsaved(ctx, p, &moved)
	if err != nil {
		return "", err
	}
	if len(changed)+len(added) > 0 {
		if _, err := git("", "add", "-u", "--sparse"); err != nil {
			return "", err
		}
		// A conflict in the place of which git finds neither a file nor nothing, as behind a link that leads to itself, is still
		// one. Its sides are in commits, which are kept.
		if listed, err = git("", "ls-files", "-z", "--format=%(stage) %(path)"); err != nil {
			return "", err
		}
		var conflicts []string
		for _, f := range fields(listed) {
			if stage, name, _ := strings.Cut(f, " "); stage != "0" {
				conflicts = append(conflicts, name)
			}
		}
		if len(conflicts) > 0 {
			if _, err := git(strings.Join(conflicts, "\x00"), "update-index", "-z", "--force-remove", "--stdin"); err != nil {
				return "", err
			}
		}
		if len(added) > 0 {
			if _, err := git(strings.Join(added, "\x00"), "add", "--sparse", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
				return "", err
			}
		}
		// What no commit may have is not in this one either, should the session have staged it. It moves with the files below.
		staged, err := git("", "diff", "--cached", "-z", "--name-only", "--diff-filter=A", "--no-renames", "--no-ext-diff", "--no-relative")
		if err != nil {
			return "", err
		}
		if out := slices.DeleteFunc(fields(staged), func(name string) bool { return !staysOut(gone, name) }); len(out) > 0 {
			if _, err := git(strings.Join(out, "\x00"), "update-index", "-z", "--force-remove", "--stdin"); err != nil {
				return "", err
			}
		}
		tree, err := git("", "write-tree")
		if err != nil {
			return "", err
		}
		head, err := git("", "rev-parse", "--verify", "-q", "HEAD^{commit}")
		if err != nil && exitCode(err) != 1 { // 1: the branch it is on has no commit yet
			return "", err
		}
		if commit, err = e.commitTree(ctx, p.dir, strings.TrimSpace(tree), r.Copy.Title+"\n\nSaved by Lunafold.\n", strings.Fields(head)...); err != nil {
			return "", err
		}
	}

	ignored, untracked, err := there.besideGit(ctx, gone)
	if err != nil {
		return "", err
	}
	output, err := there.remade(ctx, gone, untracked)
	if err != nil {
		return "", err
	}
	untracked = slices.DeleteFunc(untracked, func(name string) bool {
		up := output[name]
		return up != "" && !slices.Contains(contract.CopyUnsureFolders, path.Base(up))
	})
	_, theirs, err := e.besides(ctx, p)
	if err != nil {
		return "", err
	}
	for _, name := range append(worthKeeping(ignored), untracked...) {
		if slices.Contains(theirs, name) && unchanged(filepath.Join(gone, name), filepath.Join(p.dir, name)) {
			continue // Restore gets it from the project's folder
		}
		if err := keep(name); err != nil {
			return "", err
		}
	}
	return commit, nil
}

// copyIndex copies an index of git with its time. By that git knows which files it has to read, since they can have changed in
// the moment after it wrote the index: with a newer time it would take such a change for none.
func copyIndex(from, to string) error {
	fi, err := os.Stat(from)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return errors.Join(os.WriteFile(to, data, 0o600), os.Chtimes(to, fi.ModTime(), fi.ModTime()))
}

// unchanged reports whether a file of the copy is as the project's folder has it, its mode too.
func unchanged(here, there string) bool {
	a, errA := os.Lstat(here)
	b, errB := os.Lstat(there)
	return errA == nil && errB == nil && a.Mode() == b.Mode() && sameContent(here, there)
}

// worthKeeping leaves out of git's list of ignored files the folders that a command makes again, with what is in them. Git
// lists a folder that holds nothing but such files too, before them: that one is left out, and its files stay in.
func worthKeeping(ignored []string) []string {
	listed, above := map[string]bool{}, map[string]bool{}
	for _, name := range ignored {
		listed[name] = true
		for dir := range folders(strings.TrimSuffix(name, "/")) {
			above[dir+"/"] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(ignored), func(name string) bool {
		for dir := range folders(name) {
			if listed[dir+"/"] && slices.Contains(contract.CopyRemadeFolders, path.Base(dir)) { // listed: git tracks nothing in it
				return true
			}
		}
		return above[name]
	})
}

// nameCommits names every commit that only the copy had below savedRefs: /0 is the last one of its branch, which it
// returns, and /1 and up are what else its worktree knew, what those refs named before, and also. "": the repository knows
// nothing of the copy any more.
func (e *Engine) nameCommits(ctx context.Context, p project, r *record, also string) (string, error) {
	out, err := e.git(ctx, p.dir, "for-each-ref", "--format=%(refname) %(objectname)", savedRefs+r.Copy.CopyID)
	if err != nil {
		return "", err
	}
	old := strings.Fields(out) // a ref, its commit, and so on
	names := []string{"refs/heads/" + r.Copy.Branch}
	run := gitRun{dir: p.dir}
	if own := p.worktree(r); exists(filepath.Join(own, "HEAD")) {
		run.env = []string{"GIT_DIR=" + own}
		log, err := e.gitWith(ctx, run, "rev-list", "-g", "HEAD")
		if err != nil && exitCode(err) < 0 { // else there is no log, or no commit
			return "", err
		}
		names = append(append(names, "HEAD"), strings.Fields(log)...)
		names = append(names, "ORIG_HEAD", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "MERGE_AUTOSTASH")
		for _, f := range []string{"rebase-merge/autostash", "rebase-apply/autostash"} { // what a rebase put aside
			text, _ := os.ReadFile(filepath.Join(own, f))
			names = append(names, strings.TrimSpace(string(text)))
		}
	}
	for i := 1; i < len(old); i += 2 {
		names = append(names, old[i])
	}
	names = slices.DeleteFunc(append(names, also), func(n string) bool { return n == "" })

	run.stdin = strings.Join(names, "\n") + "\n"
	if out, err = e.gitWith(ctx, run, "cat-file", "--batch-check=%(objecttype) %(objectname)"); err != nil {
		return "", err
	}
	var commits []string
	for line := range strings.Lines(out) {
		if id, ok := strings.CutPrefix(strings.TrimSpace(line), "commit "); ok {
			commits = append(commits, id)
		}
	}
	if len(commits) == 0 {
		return "", nil
	}
	tip := commits[0]

	run.stdin = strings.Join(commits, "\n") + "\n"
	if out, err = e.gitWith(ctx, run, "rev-list", "--parents", "--stdin", "--not", tip, "--branches", "--tags", "--remotes"); err != nil {
		return "", err
	}
	var alone []string
	held := map[string]bool{} // by the ref of a later one
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		alone = append(alone, f[0])
		for _, parent := range f[1:] {
			held[parent] = true
		}
	}
	alone = slices.DeleteFunc(alone, func(id string) bool { return held[id] })

	var refs strings.Builder
	for i, id := range append([]string{tip}, alone...) {
		fmt.Fprintf(&refs, "update %s%s/%d %s\n", savedRefs, r.Copy.CopyID, i, id)
	}
	for i := 0; i < len(old); i += 2 {
		if n, err := strconv.Atoi(path.Base(old[i])); err == nil && n > len(alone) {
			fmt.Fprintf(&refs, "delete %s\n", old[i])
		}
	}
	return tip, e.updateRefs(ctx, p, r, refs.String())
}

// staged makes a commit of what is staged in the worktree of a copy whose folder somebody deleted: nothing else has it. It goes
// on the copy's branch, or is returned when it cannot: the worktree is on no branch, or a file in it stays out of commits.
func (e *Engine) staged(ctx context.Context, p project, r *record) (beside string, err error) {
	own, index := p.worktree(r), e.file(r.Copy.CopyID+".index")
	defer os.Remove(index)
	if err := copyIndex(filepath.Join(own, "index"), index); err != nil {
		return "", gone(err)
	}
	run, err := e.changing(ctx, r, p.dir)
	if err != nil {
		return "", err
	}
	run.env = append(run.env, "GIT_DIR="+own, "GIT_INDEX_FILE="+index)
	files, err := e.diff(ctx, run, "diff-index", "--cached", "HEAD")
	if len(files) == 0 || err != nil {
		return "", nil // no commit to compare with: there is nothing that Restore could go on from
	}
	tree, err := e.gitWith(ctx, run, "write-tree")
	if err != nil {
		return "", nil // conflicts
	}
	at, err := e.gitWith(ctx, run, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	at = strings.TrimSpace(at)
	commit, err := e.commitTree(ctx, p.dir, strings.TrimSpace(tree), r.Copy.Title+"\n\nSaved by Lunafold.\n", at)
	if err != nil {
		return "", err
	}
	on, err := e.gitWith(ctx, run, "symbolic-ref", "-q", "HEAD")
	if err != nil && exitCode(err) != 1 {
		return "", err
	}
	if strings.TrimSpace(on) != "refs/heads/"+r.Copy.Branch || slices.ContainsFunc(files, func(f change) bool { return f.old.mode == noFile && staysOut(p.dir, f.path) }) {
		return commit, nil
	}
	return "", e.updateRefs(ctx, p, r, fmt.Sprintf("update refs/heads/%s %s %s\n", r.Copy.Branch, commit, at))
}

// updateRefs changes refs, all or none.
func (e *Engine) updateRefs(ctx context.Context, p project, r *record, lines string) error {
	if lines == "" {
		return nil
	}
	run, err := e.changing(ctx, r, p.dir)
	if err != nil {
		return err
	}
	run.stdin = lines
	_, err = e.gitWith(ctx, run, "update-ref", "--stdin")
	return err
}

// goAside moves a copy's folder to its ".gone-" name, from which it is deleted. It touches no folder that the repository
// does not know.
func (r *record) goAside(p project) error {
	gone, own := r.beside(".gone-"), p.worktree(r)
	if exists(gone) || !exists(own) || filepath.Base(link(r.Copy.Path)) != filepath.Base(own) {
		return nil
	}
	if err := os.Rename(r.Copy.Path, gone); err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	return nil
}

// dropWorktree takes a copy's folder from its place and deletes what the repository has of its worktree. What is to be
// kept of the two, leave took out before.
func (e *Engine) dropWorktree(ctx context.Context, p project, r *record) error {
	if err := r.goAside(p); err != nil {
		return err
	}
	// What is there now is no whole worktree: git had made the folder and nothing more, or was killed as it wrote the link.
	if text, err := readFile(filepath.Join(r.Copy.Path, ".git")); err == nil && len(text) == 0 {
		_ = os.Remove(filepath.Join(r.Copy.Path, ".git"))
	}
	_ = unix.Rmdir(r.Copy.Path)
	return e.alone(ctx, p, func() error {
		// It goes in one step: half of it, where a call was cut, would pass for a worktree.
		own := p.worktree(r)
		going := filepath.Join(p.common, "lunafold-gone-"+filepath.Base(own))
		err := removeAll(going)
		if err == nil {
			err = os.Rename(own, going)
		}
		if err == nil {
			err = removeAll(going)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("own copies: %w", err)
		}
		_ = unix.Rmdir(filepath.Dir(own)) // git has this folder only while there are worktrees
		return nil
	})
}

// dropGone deletes a folder that was moved aside. One that cannot be deleted now, such as with files of a container that
// ran as root, stops nothing: everything in it is kept elsewhere, and the next call tries again.
func (e *Engine) dropGone(r *record) {
	if err := removeAll(r.beside(".gone-")); err != nil {
		e.deps.Logger.Warn("own copies: the folder of a copy that went cannot be deleted", "copyId", r.Copy.CopyID, "err", err)
	}
}

// dropBranch deletes the copy's branch when it is at commit and no other folder works on it. Else it stays: true.
func (e *Engine) dropBranch(ctx context.Context, p project, r *record, commit string) (stays bool, err error) {
	at, err := e.tip(ctx, p, r.Copy.Branch)
	if at == "" || err != nil {
		return false, err
	}
	err = e.alone(ctx, p, func() error {
		dir, err := e.folderOn(ctx, p, r.Copy.Branch)
		if stays = at != commit || dir != ""; stays || err != nil {
			return err
		}
		return e.updateRefs(ctx, p, r, fmt.Sprintf("delete refs/heads/%s %s\n", r.Copy.Branch, commit))
	})
	return stays, err
}

// bringBranch makes the copy's branch at commit when it is not there any more.
func (e *Engine) bringBranch(ctx context.Context, p project, r *record, commit string) error {
	if at, err := e.tip(ctx, p, r.Copy.Branch); at != "" || commit == "" || err != nil {
		return err
	}
	return e.updateRefs(ctx, p, r, fmt.Sprintf("create refs/heads/%s %s\n", r.Copy.Branch, commit))
}

// Restore implements contract.Copies (copies.md §10).
func (e *Engine) Restore(ctx context.Context, copyID string) (contract.LocalCopy, error) {
	none := contract.LocalCopy{}
	r, p, done, err := e.open(ctx, copyID)
	if err != nil {
		return none, err
	}
	defer done()
	if r.hasFolder() {
		return r.Copy, nil
	}
	names, files, err := e.besides(ctx, p)
	if err != nil {
		return none, err
	}
	if err := e.room(ctx, p, files); err != nil {
		return none, err
	}
	branch, err := e.tip(ctx, p, r.Copy.Branch)
	if err != nil {
		return none, err
	}
	r.Step = &step{Kind: stepRestore, KeepBranch: branch != "", StartedAt: e.now()}
	err = e.takePorts(ctx, func(port int64) error {
		r.Copy.PortBase = port
		if branch != "" && r.Copy.State == contract.CopyStateSaved {
			if err := e.madeAgain(ctx, p, r, branch); err != nil {
				return err
			}
		}
		return e.store(r)
	})
	if err == nil {
		err = e.bringBack(ctx, p, r, names, files)
	}
	if err != nil {
		if left := e.unrestore(context.WithoutCancel(ctx), p, r); left != nil {
			e.deps.Logger.Warn("own copies: taking back a copy that could not be brought back", "copyId", copyID, "err", left)
		}
		return none, err
	}
	return r.Copy, nil
}

// madeAgain sees to the branch of a copy that was saved. Lunafold had deleted it, and somebody made it again since, such as
// from what the session had pushed: at is where it is now. When it lacks the copy's last commit and is older, it goes on to
// that. Where it went another way, or a folder has it, the copy gets another branch. The caller holds newLock.
func (e *Engine) madeAgain(ctx context.Context, p project, r *record, at string) error {
	last := savedRefs + r.Copy.CopyID + "/0"
	if whole, err := e.has(ctx, p, at, last); err != nil {
		return err
	} else if whole {
		if dir, err := e.folderOn(ctx, p, r.Copy.Branch); dir == "" || err != nil {
			return err
		}
	} else if older, err := e.has(ctx, p, last, at); err != nil {
		return err
	} else if older {
		run, err := e.changing(ctx, r, p.dir)
		if err != nil {
			return err
		}
		err = e.alone(ctx, p, func() error {
			_, err := e.gitWith(ctx, run, "branch", "-f", "--no-track", r.Copy.Branch, last)
			return err
		})
		if err == nil || exitCode(err) < 0 {
			return err
		} // else a folder has it
	}
	name, under, err := e.freeName(ctx, p, r.Copy.Title)
	if err != nil {
		return err
	}
	r.Copy.Branch, r.Step.KeepBranch = under+name, false
	return nil
}

// bringBack makes the folder of a copy that went, with what was saved of it.
func (e *Engine) bringBack(ctx context.Context, p project, r *record, names, files []string) error {
	if _, err := ownFolder(filepath.Dir(r.Copy.Path), p.dir); err != nil { // it can be gone
		return fmt.Errorf("own copies: %w", err)
	}
	if link(r.Copy.Path) != "" { // it came back after the repository had forgotten it
		if err := os.Remove(filepath.Join(r.Copy.Path, ".git")); err != nil {
			return fmt.Errorf("own copies: %w", err)
		}
	}
	if err := e.dropWorktree(ctx, p, r); err != nil { // of a folder that somebody deleted
		return err
	}
	if err := moveInto(r.Copy.Path, r.beside(".saved-")); err != nil { // or something wrote there since
		return fmt.Errorf("own copies: %w", err)
	}
	what := []string{r.Copy.Path, r.Copy.Branch}
	if !r.Step.KeepBranch {
		what = []string{"-b", r.Copy.Branch, r.Copy.Path, savedRefs + r.Copy.CopyID + "/0"}
	}
	if err := e.addWorktree(ctx, p, r, what...); err != nil {
		return err
	}
	// First what the project's folder gives, but for what the copy has a version of. Should this be cut, a half written file
	// goes with the folder.
	files = slices.DeleteFunc(files, func(name string) bool { return exists(filepath.Join(r.beside(".saved-"), name)) })
	if err := copyFiles(ctx, p.dir, r.Copy.Path, files); err != nil {
		return err
	}
	r.Step.Dir = r.Copy.Path // it is whole, so files can go back into it
	if err := e.store(r); err != nil {
		return err
	}
	if err := r.putBack(p); err != nil {
		return err
	}
	_, _, left, err := e.unsaved(ctx, p, r) // also what found something else in its place
	if err != nil {
		return err
	}
	r.Copy.LeftOut = left
	return e.equip(ctx, p, r, names)
}

// unrestore takes back a Restore that failed or was cut: what was saved is still saved.
func (e *Engine) unrestore(ctx context.Context, p project, r *record) error {
	if r.Step.Dir == "" { // the folder was not whole, and nothing of the copy went into it
		if err := e.dropWorktree(ctx, p, r); err != nil {
			return err
		}
	}
	if err := e.dropMade(ctx, p, r); err != nil {
		return err
	}
	tip, err := e.leave(ctx, p, r)
	if err != nil {
		return errors.Join(err, e.comeBack(p, r))
	}
	ctx = context.WithoutCancel(ctx)
	if err := e.dropWorktree(ctx, p, r); err != nil {
		return err
	}
	if !r.Step.KeepBranch {
		if _, err := e.dropBranch(ctx, p, r, tip); err != nil {
			return err
		}
	}
	r.Step = nil
	if err := e.store(r); err != nil {
		return err
	}
	e.dropGone(r)
	return nil
}

// Sweep implements contract.Copies: for every copy whose lock is free it settles what was cut, and it deletes the refs,
// the files and the record of one that is past its SavedUntil (copies.md §10, §11). One copy that fails is logged and
// stops no other.
func (e *Engine) Sweep(ctx context.Context) error {
	recs, err := e.all()
	if err != nil {
		return err
	}
	for _, r := range recs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.sweep(ctx, r); err != nil {
			e.deps.Logger.Warn("own copies: cleaning up", "copyId", r.Copy.CopyID, "err", err)
		}
	}
	return nil
}

func (e *Engine) sweep(ctx context.Context, r *record) error {
	cut := r.Step != nil || r.Copy.State == contract.CopyStateChecking || exists(r.beside(".gone-"))
	if !cut && !e.past(r) && r.home() {
		return nil
	}
	now, p, done, err := e.open(ctx, r.Copy.CopyID)
	if contract.CopyRefusalOf(err) == contract.CopyRefusalBusy || contract.IsCode(err, contract.CodeNotFound) {
		return nil
	}
	if err != nil {
		// Of a project that somebody deleted nothing comes back. One on a disk that is not there now can.
		deleted := !exists(r.Copy.Project) && exists(filepath.Dir(r.Copy.Project)) && (!r.hasFolder() || !exists(r.Copy.Path))
		if deleted && (e.past(r) || r.Copy.UpdatedAt+savedMs <= e.now()) {
			return e.wipe(ctx, r)
		}
		return err
	}
	defer done()
	if !e.past(now) {
		return nil
	}
	refs, err := e.git(ctx, p.dir, "for-each-ref", "--format=delete %(refname)", savedRefs+r.Copy.CopyID)
	if err != nil {
		return err
	}
	if err := e.updateRefs(ctx, p, now, refs); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(p.worktree(now), "locked")) // of a folder that somebody deleted: git clears the rest away
	return e.wipe(ctx, now)
}

// past reports whether the time to bring a copy back is over.
func (e *Engine) past(r *record) bool {
	return r.Copy.SavedUntil != nil && *r.Copy.SavedUntil <= e.now()
}

// wipe deletes the files and the record of a copy that nobody brings back any more.
func (e *Engine) wipe(ctx context.Context, r *record) error {
	if err := removeAll(r.beside(".saved-")); err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	if err := e.forget(r.Copy.CopyID); err != nil {
		return err
	}
	return e.tidy(ctx, filepath.Dir(r.Copy.Path))
}

func isFolder(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.IsDir()
}

// inside reports whether the folders above path in dir, and path itself when it ends with a slash, are folders and no links.
func inside(dir, path string) bool {
	for up := range folders(path) {
		if !isFolder(filepath.Join(dir, up)) {
			return false
		}
	}
	return true
}

// setAside is the folder for what finds something else in its place.
const setAside = "lunafold-saved"

// moveInto moves from to the place to, and into a folder that is there already what is in it. It writes over nothing: what
// finds something else in its place goes into the folder setAside beside it, unless the two are the same. It keeps its name
// there, so a .gitignore and the never-synced list still know it.
func moveInto(from, to string) error {
	fi, err := os.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for exists(to) {
		if there, err := os.Lstat(to); err == nil && there.IsDir() && fi.IsDir() {
			in, err := os.ReadDir(from)
			for _, f := range in {
				if err == nil {
					err = moveInto(filepath.Join(from, f.Name()), filepath.Join(to, f.Name()))
				}
			}
			if err == nil {
				err = os.Remove(from)
			}
			return err
		}
		if sameContent(from, to) {
			return os.Remove(from)
		}
		aside := filepath.Join(filepath.Dir(to), setAside)
		for n := 2; exists(aside) && !isFolder(aside); n++ {
			aside = filepath.Join(filepath.Dir(to), setAside+"-"+strconv.Itoa(n))
		}
		to = filepath.Join(aside, filepath.Base(to))
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	err = os.Rename(from, to)
	// A read-only folder cannot go into another one. The mode of somebody else's cannot be changed.
	if mode := fi.Mode().Perm(); fi.IsDir() && errors.Is(err, fs.ErrPermission) && os.Chmod(from, mode|0o700) == nil {
		at := from
		if err = os.Rename(from, to); err == nil {
			at = to
		}
		err = errors.Join(err, os.Chmod(at, mode))
	}
	return err
}
