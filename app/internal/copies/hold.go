//go:build unix

package copies

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// held is the index.lock of a working tree, taken by Lunafold itself. From its last look at the folder until the branch has
// moved, no other git can stage, commit or switch there: git lets go of its own lock before it moves the branch, and a
// commit in between would take the half of a merge that is done for its own. So git works on a second name of the index
// here (env). That takes the place of the index in the end (keep), or goes (drop), and the index is as it was. Who takes it
// has the moveLock of the repository.
type held struct{ lock, index, work string }

// heldBy is what stands in the lock: a crash leaves it, and nobody else's lock has it, however old that is.
const heldBy = "Lunafold holds this for the moment in which it moves a branch here.\n" +
	"If it stays, Lunafold was killed just then: run `lunafold copies` in this folder, and it puts that right.\n"

func heldIn(gitDir string) held {
	return held{lock: filepath.Join(gitDir, "index.lock"), index: filepath.Join(gitDir, "index"), work: filepath.Join(gitDir, "index.lunafold")}
}

// ours reports whether Lunafold holds the folder, or did when it was killed.
func (h held) ours() bool {
	text, _ := readFile(h.lock)
	return string(text) == heldBy
}

// take takes the lock, also one that a killed Lunafold left. It reports false when another git has it.
func (h held) take() (bool, error) {
	if err := h.lockIt(); errors.Is(err, fs.ErrExist) {
		if !h.ours() {
			return false, nil
		}
	} else if err != nil {
		return false, err
	}
	if err := h.again(); err != nil {
		return false, errors.Join(err, h.drop())
	}
	return true, nil
}

// lockIt makes the lock with its words in it, in one step where the disk has hard links.
func (h held) lockIt() error {
	mark := h.work + ".mark"
	if err := os.WriteFile(mark, []byte(heldBy), 0o644); err != nil {
		return err
	}
	defer os.Remove(mark)
	err := os.Link(mark, h.lock)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	f, err := os.OpenFile(h.lock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(heldBy)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(h.lock)
	}
	return err
}

// again makes the second index the folder's own once more. It is another name of the file, or a copy with its time: git
// never writes into an index, and a newer time would hide an edit of the same second.
func (h held) again() error {
	for _, f := range []string{h.work, h.work + ".lock"} {
		if err := gone(os.Remove(f)); err != nil {
			return err
		}
	}
	if err := gone(os.Link(h.index, h.work)); err == nil {
		return nil
	}
	return gone(copyIndex(h.index, h.work))
}

// env makes a git work on the second index.
func (h held) env() string { return "GIT_INDEX_FILE=" + h.work }

// keep makes the second index the folder's, and lets go. When it fails it can be called again.
func (h held) keep() error {
	if err := gone(os.Rename(h.work, h.index)); err != nil {
		return err
	}
	return h.drop() // a rename leaves both names of one file
}

// drop leaves the folder's index as it was, and lets go. Another git's lock stays.
func (h held) drop() error {
	err := errors.Join(gone(os.Remove(h.work)), gone(os.Remove(h.work+".lock")))
	if h.ours() {
		err = errors.Join(err, gone(os.Remove(h.lock)))
	}
	return err
}

// gone is err, and nil for a file that is not there.
func gone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// onlyThisBranch is a hook of Lunafold's own for the git that moves a branch with its folder. Git asks it when it has locked
// the refs. A `git switch -c` needs no index.lock, so the folder can be on another branch by then, and git would move that.
const onlyThisBranch = `#!/bin/sh
[ "$1" = prepared ] || exit 0
other=
while read -r old new ref; do
	case $ref in
	"$LUNAFOLD_MOVES") exit 0 ;;
	HEAD | refs/heads/*) other=1 ;;
	esac
done
[ -z "$other" ]
`

// guarded is run for a git that may move no branch but this one, as the folder's HEAD spells it.
func (e *Engine) guarded(run gitRun, branch string) (gitRun, error) {
	run.hooks = e.file("hooks")
	hook := filepath.Join(run.hooks, "reference-transaction")
	if text, _ := readFile(hook); string(text) != onlyThisBranch {
		if err := proc.WriteProgram(func() error { return config.WriteFileAtomic(hook, []byte(onlyThisBranch), 0o700) }); err != nil {
			return run, err
		}
	}
	run.env = append(run.env, "LUNAFOLD_MOVES=refs/heads/"+branch)
	return run, nil
}

// headOf is the branch that dir is on, as its HEAD spells it: "" for none.
func (e *Engine) headOf(ctx context.Context, dir string) (string, error) {
	head, err := e.gitTop(ctx, dir, "symbolic-ref", "-q", "HEAD")
	if exitCode(err) == 1 {
		return "", nil
	}
	return strings.TrimPrefix(strings.TrimSpace(head), "refs/heads/"), err
}
