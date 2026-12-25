//go:build unix

package copies

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	slashpath "path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Check implements contract.Copies (copies.md §6, §7).
func (e *Engine) Check(ctx context.Context, copyID, reviewed string) (contract.LocalCopy, error) {
	return e.finish(ctx, copyID, reviewed, false)
}

// Merge implements contract.Copies (copies.md §8).
func (e *Engine) Merge(ctx context.Context, copyID, reviewed string) (contract.LocalCopy, error) {
	return e.finish(ctx, copyID, reviewed, true)
}

// finish saves a copy, brings it up to date and checks it, and with merge puts it on its target.
func (e *Engine) finish(ctx context.Context, copyID, reviewed string, merge bool) (contract.LocalCopy, error) {
	r, p, done, err := e.open(ctx, copyID)
	if err != nil {
		return contract.LocalCopy{}, err
	}
	defer done()
	c := &r.Copy
	turn, err := e.lock(ctx, turnLock(p))
	if err != nil {
		return contract.LocalCopy{}, err
	}
	defer letGo(turn)
	if there, err := e.reach(ctx, p, r); err != nil { // again: the turn can take an hour to come
		return contract.LocalCopy{}, err
	} else if !there {
		return contract.LocalCopy{}, folderGone(c)
	}
	if err := e.save(ctx, p, r); err != nil {
		return contract.LocalCopy{}, err
	}
	for round := 1; ; round++ { // once more when the target went on during the check
		target, commit, err := e.makeReady(ctx, p, r, reviewed)
		if err != nil {
			return contract.LocalCopy{}, err
		}
		if !merge || c.State != contract.CopyStateReady {
			return *c, nil
		}
		merged, err := e.commitTree(ctx, p.dir, commit+"^{tree}", fmt.Sprintf("Merge branch '%s'\n\n%s\n", c.Branch, c.Title), target, commit)
		if err != nil {
			return contract.LocalCopy{}, err
		}
		wait, err := e.move(ctx, p, r, stepMerge, c.Target, target, merged)
		if err != nil {
			return contract.LocalCopy{}, err
		}
		if wait != nil {
			if wait.Reason == contract.CopyWaitTarget && round < contract.CopyMergeRoundsMax {
				if only, err := e.hasOnly(ctx, p, r, commit); err != nil {
					return contract.LocalCopy{}, err
				} else if only {
					continue
				}
			}
			r.stands(contract.CopyStateWaiting)
			c.Waiting = wait
		}
		if err := e.store(r); err != nil {
			return contract.LocalCopy{}, err
		}
		return *c, nil
	}
}

// hasOnly reports whether a copy has nothing beside commit. Its session can have gone on during the check: half of its next
// work is not to land with this one, and its folder is not to change under it.
func (e *Engine) hasOnly(ctx context.Context, p project, r *record, commit string) (bool, error) {
	if at, err := e.tip(ctx, p, r.Copy.Branch); err != nil || at != commit {
		return false, err
	}
	changed, added, _, err := e.unsaved(ctx, p, r)
	return len(changed)+len(added) == 0, err
}

// makeReady brings a saved copy up to date and checks it, as far as nothing waits for the owner. When it is ready to
// merge, target and commit are the two that bringUp returned. Else its state says what it stands at.
func (e *Engine) makeReady(ctx context.Context, p project, r *record, reviewed string) (target, commit string, err error) {
	c := &r.Copy
	commit, target, err = e.bringUp(ctx, p, r)
	if err != nil || commit == "" {
		return "", "", err
	}
	files, err := e.changes(ctx, p.dir, target, commit)
	if err != nil {
		return "", "", err
	}
	if len(files) == 0 {
		if commit == c.Base {
			words := "%s has nothing new yet"
			if len(c.LeftOut) > 0 {
				words = "%s has nothing new that a commit may have"
			}
			return "", "", contract.RefuseCopy(contract.CopyRefusalNothingNew, c.LeftOut, words, c.Title)
		}
		r.stands(contract.CopyStateMerged)
		return "", "", e.store(r)
	}
	if err := refuseLinks(c, files); err != nil {
		return "", "", err
	}
	s, err := e.scriptsAt(ctx, p, target)
	if err != nil {
		return "", "", err
	}
	if s.check == "" {
		return "", "", contract.RefuseCopy(contract.CopyRefusalNoCheck, nil, "%s has no %s, so nothing is merged. Add one that ends with 0 when the project is fine",
			filepath.Base(p.dir), contract.CopyCheckScript)
	}

	review, err := e.review(ctx, p, r, target, commit, files, s)
	if err != nil {
		return "", "", err
	}
	if old := c.Review; old != nil && old.ID == review.ID && old.ApprovedAt != nil {
		review = old
	} else if reviewed == review.ID {
		if err := e.approve(ctx, p, s); err != nil {
			return "", "", err
		}
		review.ApprovedAt, review.Texts = new(e.now()), nil
	}
	c.Review = nil
	if len(review.Reasons) > 0 {
		c.Review = review
	}
	then := contract.CopyStateReady
	if c.Review != nil && review.ApprovedAt == nil {
		then = contract.CopyStateReview
		if review.Reasons[0].Reason == contract.CopyReasonCheckNew { // the first of the reasons: no unseen text runs
			r.stands(then)
			return "", "", e.store(r)
		}
	}
	if k := c.Check; k == nil || k.Result != contract.CopyCheckPassed || k.Commit != commit || k.Scripts != s.digest() {
		return target, commit, e.check(ctx, p, r, commit, s, then)
	}
	r.stands(then)
	return target, commit, e.store(r)
}

// review says what of a copy waits for the owner (copies.md §7): no reasons when nothing does. files are those that
// differ between the target's commit and the copy's. The id is the same whether or not the owner saw the texts already:
// they are part of it, so an answer still counts after it approved them.
func (e *Engine) review(ctx context.Context, p project, r *record, target, commit string, files []change, s scripts) (*contract.CopyReview, error) {
	at, review := map[contract.CopyReason][]string{}, &contract.CopyReview{}
	unseen, err := e.unseen(p, s)
	if err != nil {
		return nil, err
	}
	if len(unseen) > 0 {
		at[contract.CopyReasonCheckNew], review.Texts = slices.Collect(maps.Keys(unseen)), unseen
	}
	if s.copy == "" {
		at[contract.CopyReasonNoCopyScript] = []string{}
	}
	if len(r.Copy.LeftOut) > 0 {
		at[contract.CopyReasonLeftOut] = slices.Clone(r.Copy.LeftOut)
	}
	var content []string
	for _, f := range files {
		content = append(content, f.path, f.new.mode, f.new.id)
		reason := contract.CopyReasonOf(f.path, f.old.mode == noFile)
		if reason == "" && calls(s, f) {
			reason = contract.CopyReasonChecks
		}
		if name := strings.ToLower(slashpath.Base(f.path)); reason == "" && (name == "package.json" || name == "pyproject.toml") {
			if same, err := e.samePackageFields(ctx, p, f, name == "pyproject.toml"); err != nil {
				return nil, err
			} else if !same {
				reason = contract.CopyReasonBuild
			}
		}
		if reason != "" {
			at[reason] = append(at[reason], f.path)
		}
	}
	keys, err := e.addedKeys(ctx, p, target, commit, files)
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 {
		at[contract.CopyReasonKey] = append(at[contract.CopyReasonKey], keys...)
	}

	var reasons []string
	for _, reason := range contract.CopyReasons {
		paths, ok := at[reason]
		if !ok {
			continue
		}
		slices.Sort(paths)
		paths = slices.Compact(paths)
		review.Reasons = append(review.Reasons, contract.CopyReviewItem{Reason: reason, Paths: paths})
		if reason != contract.CopyReasonCheckNew {
			reasons = append(reasons, string(reason), digest(paths...))
		}
	}
	review.ID = digest(digest(content...), digest(reasons...), s.check, s.copy)
	return review, nil
}

// programs are the endings of files that a shell runs by an interpreter's name, whatever their mode is.
var programs = []string{".sh", ".bash", ".zsh", ".py", ".rb", ".pl", ".js", ".mjs", ".cjs", ".ts"}

// calls reports whether one of the two texts names f, a program of the project: the copy's own version would run in its place.
func calls(s scripts, f change) bool {
	if f.old.mode != "100755" && f.new.mode != "100755" && !slices.Contains(programs, slashpath.Ext(f.path)) {
		return false
	}
	words := strings.FieldsFunc(s.check+"\n"+s.copy, func(c rune) bool { return strings.ContainsRune(" \t\r\n;&|()<>=\"'`$", c) })
	return slices.ContainsFunc(words, func(w string) bool { return strings.TrimPrefix(w, "./") == f.path })
}

// packageFields are the fields of a package.json, and of a pyproject.toml with its [tool], that run something or say how the
// tests run.
var packageFields = []string{"scripts", "packageManager", "husky", "lint-staged", "simple-git-hooks", "jest", "mocha", "ava", "tap", "nyc", "c8",
	"build-system", "pytest", "coverage", "tox"}

// samePackageFields reports whether these fields are the same on both sides of f.
func (e *Engine) samePackageFields(ctx context.Context, p project, f change, python bool) (bool, error) {
	var sides [2][]byte
	for i, side := range []entry{f.old, f.new} {
		if side.mode == noFile {
			continue
		}
		text, err := e.gitTop(ctx, p.dir, "cat-file", "blob", side.id)
		if err != nil {
			return false, err
		}
		// By the exact name: Go would also take "Scripts" for a field of a struct.
		var file map[string]any
		if python {
			if toml.Unmarshal([]byte(text), &file) != nil {
				return false, nil
			}
			tool, _ := file["tool"].(map[string]any)
			for name := range tool {
				file[name] = tool[name]
			}
		} else if json.Unmarshal([]byte(text), &file) != nil {
			return false, nil
		}
		maps.DeleteFunc(file, func(name string, _ any) bool { return !slices.Contains(packageFields, name) })
		if len(file) > 0 {
			sides[i], _ = json.Marshal(file) // with its names in order
		}
	}
	return bytes.Equal(sides[0], sides[1]), nil
}

// addedKeys are the files to which the copy adds a line that is shaped like a key.
func (e *Engine) addedKeys(ctx context.Context, p project, target, commit string, files []change) ([]string, error) {
	var paths []string
	shown := []string{"-p", "-U0", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--text"}
	has := func(what ...string) (bool, error) {
		run, keys := top(p.dir), &addedLines{has: e.deps.HasKey}
		run.env, run.out = append(run.env, "GIT_LITERAL_PATHSPECS=1"), keys
		_, err := e.gitWith(ctx, run, what...)
		return keys.found, err
	}
	diff := func(from, to string, paths ...string) (bool, error) {
		return has(slices.Concat([]string{"diff-tree", "-r"}, shown, []string{from, to, "--"}, paths)...)
	}
	in := func(from, to string, files []change) error {
		// All at once first: nearly always there is none.
		any, err := diff(from, to)
		for _, f := range files {
			if err != nil || !any {
				break
			}
			if f.new.mode == noFile {
				continue
			}
			var it bool
			if it, err = diff(from, to, f.path); it {
				paths = append(paths, f.path)
			}
		}
		return err
	}
	// What an older commit of the copy has goes along with the merge, and wherever the owner pushes it.
	out, err := e.gitTop(ctx, p.dir, "log", "-z", "--format=%x00%H", "--name-only", "--no-renames", "--diff-filter=AM", commit, "--not", target)
	if err != nil {
		return nil, err
	}
	for _, path := range strings.Split(out, "\x00") {
		if path = strings.TrimPrefix(path, "\n"); contract.IsNeverSyncedFold(path, contract.FoldWide) {
			paths = append(paths, path)
		}
	}
	if any, err := has(slices.Concat([]string{"log", "--format="}, shown, []string{commit, "--not", target})...); err != nil {
		return nil, err
	} else if any {
		older, err := e.gitTop(ctx, p.dir, "rev-list", "--min-parents=1", "--max-parents=1", commit, "--not", target)
		if err != nil {
			return nil, err
		}
		for _, c := range strings.Fields(older) {
			its, err := e.changes(ctx, p.dir, c+"^", c)
			if err == nil {
				err = in(c+"^", c, its)
			}
			if err != nil {
				return nil, err
			}
		}
	}
	err = in(target, commit, files)
	return paths, err
}

// addedLines reads a diff as git writes it, and finds a line that it adds and that is shaped like a key.
type addedLines struct {
	has           func(string) bool
	line          []byte
	inFile, found bool // in a file's head, a line with "+++" names it
}

func (a *addedLines) Write(p []byte) (int, error) {
	for rest := p; len(rest) > 0 && !a.found; {
		part, after, ended := bytes.Cut(rest, []byte("\n"))
		rest = after
		if len(a.line) > contract.CopyIncludeFileMaxBytes { // a very long line is looked at in pieces, and no key is longer than a tenth of one
			a.found = a.inFile && a.line[0] == '+' && a.has(string(a.line[1:]))
			a.line = append(a.line[:1], a.line[len(a.line)-contract.CopyIncludeFileMaxBytes/10:]...)
		}
		a.line = append(a.line, part...)
		if !ended {
			break
		}
		switch line := string(a.line); {
		case strings.HasPrefix(line, "diff --git "):
			a.inFile = false
		case strings.HasPrefix(line, "@@ "):
			a.inFile = true
		case a.inFile && strings.HasPrefix(line, "+"):
			a.found = a.has(strings.TrimRight(line[1:], "\r"))
		}
		a.line = a.line[:0]
	}
	return len(p), nil
}

// Undo implements contract.Copies (copies.md §9).
func (e *Engine) Undo(ctx context.Context, copyID string) (contract.LocalCopy, error) {
	r, p, done, err := e.open(ctx, copyID)
	if err != nil {
		return contract.LocalCopy{}, err
	}
	defer done()
	c := &r.Copy
	for round := 1; ; round++ { // once more when the target went on meanwhile
		wait, err := e.undoOnTarget(ctx, p, r)
		if err != nil {
			return contract.LocalCopy{}, err
		}
		if wait == nil {
			break
		}
		if wait.Reason == contract.CopyWaitTarget && round < contract.CopyMergeRoundsMax {
			continue
		}
		words := "git is busy in the folder of %s. Try again when it is done"
		if len(wait.Paths) > 0 {
			words = "files that the undo changes are changed in the folder of %s. Commit them or put them away, then try again"
		}
		return contract.LocalCopy{}, contract.RefuseCopy(contract.CopyRefusalUndoWaits, wait.Paths, words, c.Target)
	}
	if err := e.store(r); err != nil {
		return contract.LocalCopy{}, err
	}
	// The copy takes it in as well. When it cannot now, its next Update does it.
	ctx = context.WithoutCancel(ctx)
	if c.State == contract.CopyStateWorking && exists(filepath.Join(c.Path, ".git")) {
		clash, err := e.joinUndo(ctx, p, r, c.Merge.Undone.Commit)
		if err != nil || clash != nil {
			e.deps.Logger.Info("own copies: the copy takes the undo in with its next update", "copyId", c.CopyID, "err", err)
		} else {
			r.Took = c.Merge.Undone.Commit
		}
		if err := e.store(r); err != nil {
			return contract.LocalCopy{}, err
		}
	}
	return *c, nil
}

// undoOnTarget puts a commit without what the newest merge of the copy brought on the target. wait is as for move.
func (e *Engine) undoOnTarget(ctx context.Context, p project, r *record) (wait *contract.CopyWait, err error) {
	c, m := &r.Copy, r.Copy.Merge
	notMerged := contract.RefuseCopy(contract.CopyRefusalNotMerged, nil, "%s has no merge on %s that can be undone", c.Title, c.Target)
	if m == nil || m.Undone != nil {
		return nil, notMerged
	}
	if on, err := e.onBranch(ctx, p, c.Target, m.Commit); err != nil {
		return nil, err
	} else if !on {
		return nil, notMerged
	}
	target, err := e.tip(ctx, p, c.Target)
	if err != nil {
		return nil, err
	}
	// To git the merge is what both have in common. One side went on from there, the other went back to what was before.
	before, err := e.commitTree(ctx, p.dir, m.Into+"^{tree}", "Before the merge\n", m.Commit)
	if err != nil {
		return nil, err
	}
	tree, fits, paths, err := e.mergeTrees(ctx, p.dir, target, before)
	if err != nil {
		return nil, err
	}
	if !fits {
		return nil, contract.RefuseCopy(contract.CopyRefusalUndoConflicts, paths, "newer commits on %s changed the same lines as %s. Take it back by hand with git revert", c.Target, c.Title)
	}
	undo, err := e.commitTree(ctx, p.dir, tree, fmt.Sprintf("Revert \"Merge branch '%s'\"\n\nThis reverts commit %s, reversing\nchanges made to %s.\n",
		c.Branch, m.Commit, m.Into), target)
	if err != nil {
		return nil, err
	}
	if gone, err := e.changes(ctx, p.dir, target, undo); err != nil {
		return nil, err
	} else if len(gone) == 0 { // somebody took it back by hand
		return nil, notMerged
	}
	return e.move(ctx, p, r, stepUndo, c.Target, target, undo)
}
