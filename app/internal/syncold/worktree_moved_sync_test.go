package sync

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The repository of a worktree is renamed, deleted or cloned again on another computer, which knows nothing of the worktree
// (worktree.go settleTrees, state.md §12.3, D-1073).

// between has the other device look right after each commit of d, until done, and calls then after that.
func (w *trees) between(d, other *device, then func()) (done func()) {
	hook := func(fn func(contract.CommitRequest, contract.CommitResult)) {
		d.st.mu.Lock()
		d.st.onCommitted = fn
		d.st.mu.Unlock()
	}
	hook(func(contract.CommitRequest, contract.CommitResult) {
		other.apply()
		other.flush()
		then()
	})
	return func() { hook(nil) }
}

// origin is a bare clone of the project as it is now, for d alone.
func (w *trees) origin(d *device) string {
	w.t.Helper()
	at := filepath.Join(w.outs[d], "origin")
	w.must(d, "shop", "clone", "-q", "--bare", ".", at)
	return at
}

// quiet fails when git on d has something to say about the repository dir.
func (w *trees) quiet(d *device, dir string, commands ...string) {
	w.t.Helper()
	for _, c := range commands {
		w.is(d, dir, "", strings.Fields(c)...)
	}
}

// The project folder gets another name on the Mac. Nothing names the commit of a worktree without a branch then but the entry,
// and git can connect the worktree again only when that went along.
func TestTreeRepositoryRenamed(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"-b task1", "--detach", "-b task1, relative paths", "--detach, in many commits"} {
		t.Run(how, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			args, more, _ := strings.Cut(how, ", ")
			if more == "relative paths" {
				w.relative()
				w.settle()
			}
			dir, to := filepath.Join(w.outs[w.b], "one"), "work/store"
			id := w.task(w.b, dir, strings.Fields(args)...)
			w.settle()
			w.must(w.a, "", "clone", "-q", w.a.abs("shop"), w.a.abs("older-copy"))
			w.settle()
			w.a.mkdir("work")
			if err := renameDir(w.a.abs("shop"), w.a.abs(to)); err != nil {
				t.Fatal(err)
			}
			if more == "in many commits" {
				// The name that the commit has in the new folder stays, also before the entry has come there.
				named, name := false, to+"/.git/refs/lunafold/worktrees/dev_linux/one"
				done := w.between(w.a, w.b, func() {
					was := named
					if named = slices.Contains(w.c.remotePaths(name), name); was && !named {
						t.Errorf("the hub has %s no more", name)
					}
				})
				w.a.flush()
				done()
			}
			w.settle()
			for _, d := range w.devs {
				if d.exists("shop") {
					t.Errorf("%s still has shop: %q", d.name, d.names("shop"))
				}
			}
			w.must(w.b, to, "worktree", "repair", dir)
			w.is(w.b, dir, atWork, "status", "--short")
			w.must(w.b, dir, "rm", "-q", "-f", "--cached", "staged.txt") // git gc elsewhere may delete what is staged only
			w.settle()
			for _, d := range w.devs {
				w.quiet(d, to, "gc -q --prune=now", "fsck --no-dangling --no-progress")
				w.settle()
			}
			next := w.next(w.b, dir, "two.txt")
			w.settle()
			for _, d := range w.devs {
				w.is(d, to, "commit", "cat-file", "-t", id)
				w.is(d, to, "commit", "cat-file", "-t", next)
				w.quiet(d, to, "fsck --no-dangling --no-progress")
			}
			if p := w.c.remotePaths(to + "/.git/worktrees"); len(p) > 1 {
				t.Errorf("the hub has %q", p)
			}
		})
	}
}

// The new folder of a project that is renamed has the name of the commit before the entry of its worktree comes along. The name
// stays, also where it is not the worktree's own (treeRefName).
func TestTreeNameBeforeItsEntry(t *testing.T) {
	t.Parallel()
	for _, tree := range []string{"one", "wt."} {
		t.Run(tree, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir, ref := filepath.Join(w.outs[w.a], tree), "refs/lunafold/worktrees/dev_mac/"+treeRefName(tree)
			w.must(w.a, "shop", "worktree", "add", "-q", "--detach", dir)
			id := w.next(w.a, dir, "one.txt")
			w.settle()
			w.must(w.a, "", "clone", "-q", w.a.abs("shop"), w.a.abs("store"))
			w.must(w.a, "store", "fetch", "-q", "origin", ref+":"+ref)
			w.settle()
			for _, d := range w.devs {
				w.is(d, "store", id, "rev-parse", ref)
			}
		})
	}
}

// The Mac deletes the project and clones it again before Lunafold looks. For the hub that was one folder with other files, and
// Linux took the branch of its worktree for one that the Mac deletes: it gave it a new name, in a repository without its commits.
// The branch stays as it is, or the name of the commit without one, with all commits before it (D-1175), and the worktree goes on.
func TestTreeClonedAgainAtOnce(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"-b task1", "--detach"} {
		for _, looks := range []string{"after each commit", "at the end"} {
			t.Run(how+", Linux looks "+looks, func(t *testing.T) {
				w := newTrees(t, contract.DeviceLaptop)
				origin := w.origin(w.a)
				dir := filepath.Join(w.outs[w.b], "one")
				id := w.task(w.b, dir, strings.Fields(how)...)
				w.must(w.b, "shop", "gc", "-q")
				w.settle()
				was := w.c.mustEntry("shop/.git").Version
				if err := os.RemoveAll(w.a.abs("shop")); err != nil {
					t.Fatal(err)
				}
				w.must(w.a, "", "clone", "-q", origin, w.a.abs("shop"))
				done := func() {}
				if looks == "after each commit" {
					done = w.between(w.a, w.b, func() {})
				}
				w.a.flush()
				done()
				w.settle()
				if w.c.mustEntry("shop/.git").Version == was {
					t.Error("the hub does not know that shop/.git is another folder")
				}
				name := "task1"
				if how == "--detach" {
					name = "lunafold/worktrees/dev_linux/one"
				}
				for _, d := range w.devs {
					w.is(d, "shop", "main\n"+name, "for-each-ref", "--format=%(refname:short)", "refs/heads", "refs/lunafold")
					w.quiet(d, "shop", "status --short", "fsck --no-dangling --no-progress", "gc -q --prune=now")
				}
				w.is(w.b, dir, id, "rev-parse", "HEAD")
				w.is(w.b, dir, atWork, "status", "--short")
				w.quiet(w.a, "shop", "fetch -q", "pull -q")
				w.nothing()
			})
		}
	}
}

// A copy of the whole project in its place is no other repository, as after a restore of the disk: a worktree goes on.
func TestTreeCopiedInItsPlace(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	dir := filepath.Join(w.outs[w.b], "one")
	id := w.task(w.b, dir, "-b", "task1")
	w.settle()
	was := w.c.mustEntry("shop/.git").Version
	if err := os.CopyFS(w.a.abs("copy"), os.DirFS(w.a.abs("shop"))); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(w.a.abs("shop")); err != nil {
		t.Fatal(err)
	}
	if err := renameDir(w.a.abs("copy"), w.a.abs("shop")); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if now := w.c.mustEntry("shop/.git").Version; now != was {
		t.Errorf("the hub takes shop/.git for another folder: version %d, was %d", now, was)
	}
	w.is(w.b, dir, id, "rev-parse", "HEAD")
	w.is(w.b, dir, atWork, "status", "--short")
	w.whole(id)
}

// What git keeps about a worktree of the old project breaks `git fetch` in a new clone that lacks its commit, so it goes aside. When
// the clone takes the place of the old project in one step, the commit stays with all before it (D-1175), and the worktree goes on, as
// when the project came back as it was.
func TestTreeOldEntryInANewClone(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"-b task1", "--detach"} {
		for _, first := range []string{"deleted, then cloned", "cloned at once", "cloned at once, the last commit not in a pack", "deleted, then put back"} {
			t.Run(how+", "+first, func(t *testing.T) {
				w := newTrees(t, contract.DeviceLaptop)
				origin := w.origin(w.b)
				theirs := w.origin(w.a)
				dir := filepath.Join(w.outs[w.b], "one")
				id := w.task(w.b, dir, strings.Fields(how)...)
				if first == "cloned at once, the last commit not in a pack" || first == "cloned at once" {
					w.must(w.b, "shop", "gc", "-q")
				}
				if first == "cloned at once, the last commit not in a pack" {
					w.next(w.b, dir, "two.txt", "staged.txt")
				}
				w.settle()
				last := w.must(w.b, dir, "rev-parse", "HEAD")
				if err := renameDir(w.a.abs("shop"), filepath.Join(w.outs[w.a], "trash")); err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(first, "deleted") {
					w.settle()
				}
				if first == "deleted, then put back" {
					if err := renameDir(filepath.Join(w.outs[w.a], "trash"), w.a.abs("shop")); err != nil {
						t.Fatal(err)
					}
					w.settle()
					w.is(w.b, dir, atWork, "status", "--short")
					w.is(w.b, dir, id, "rev-parse", "HEAD")
					w.whole(id)
					return
				}
				w.must(w.a, "", "clone", "-q", theirs, w.a.abs("shop"))
				w.settle()
				if got, err := os.ReadFile(filepath.Join(dir, "main.go")); string(got) != "package main // edited\n" {
					t.Errorf("main.go in the worktree: %q, %v", got, err)
				}
				at := filepath.Join(w.b.root, "shop/.git/lunafold-conflicts")
				var kept []string
				_ = filepath.WalkDir(at, func(p string, _ os.DirEntry, _ error) error {
					if p = filepath.ToSlash(p); path.Base(p) == "gitdir" {
						kept = append(kept, path.Base(path.Dir(p)))
					}
					return nil
				})
				here := w.b.names("shop/.git/worktrees")
				if first != "deleted, then cloned" {
					kept, here = here, kept
					w.is(w.b, dir, last, "rev-parse", "HEAD")
					w.must(w.b, dir, "log", "--format=%H")
				}
				if !slices.Equal(kept, []string{"one"}) || len(here) > 0 {
					t.Errorf("%s: %q where the entry has to be, %q where it was", first, kept, here)
				}
				// Somebody pushed meanwhile.
				other := filepath.Join(w.outs[w.b], "other")
				w.must(w.b, "", "clone", "-q", origin, other)
				w.next(w.b, other, "pushed.txt")
				w.must(w.b, other, "push", "-q")
				w.must(w.b, "shop", "remote", "set-url", "origin", origin)
				w.quiet(w.b, "shop", "status --short", "fetch -q", "pull -q", "gc -q --prune=now", "fsck --no-dangling --no-progress")
			})
		}
	}
}

// Linux made its worktree inside the project, at a path that the Mac does not have, so the Mac only knows of its links. They go with
// what the Mac deletes, and no folder comes back for them. A commit that has its name only from the worktree keeps it.
func TestTreeInsideGoesWithItsProject(t *testing.T) {
	t.Parallel()
	const tree = "shop/.claude/worktrees/x"
	for _, how := range []string{"-b task1", "--detach"} {
		for _, does := range []string{"deletes the project", "clones it again at once", "renames it", "copies it, then deletes it", "deletes the worktree's folder"} {
			t.Run(how+", the Mac "+does, func(t *testing.T) {
				w := newTrees(t, contract.DeviceLaptop)
				origin := w.origin(w.a)
				id := w.task(w.b, w.b.abs(tree), strings.Fields(how)...)
				w.settle()
				if w.a.exists("shop/.git/worktrees/x/HEAD") || w.a.exists(tree+"/.git") || !w.a.exists(tree+"/new.txt") {
					t.Fatalf("the Mac has of the worktree %q and %q", w.a.names("shop/.git/worktrees"), w.a.names(tree))
				}
				gone, err := w.a.abs("shop"), error(nil)
				switch does {
				case "renames it":
					err = renameDir(gone, w.a.abs("store"))
				case "copies it, then deletes it":
					if err = os.CopyFS(w.a.abs("store"), os.DirFS(gone)); err != nil {
						t.Fatal(err)
					}
					w.settle()
				case "deletes the worktree's folder":
					gone = w.a.abs(tree)
				}
				if err2 := os.RemoveAll(gone); err != nil || err2 != nil {
					t.Fatal(err, err2)
				}
				if does == "clones it again at once" {
					w.must(w.a, "", "clone", "-q", origin, gone)
				}
				w.settle()

				at, left := "shop", "shop"
				switch does {
				case "clones it again at once":
					left = "shop/.git/worktrees"
				case "renames it", "copies it, then deletes it":
					at = "store"
				case "deletes the worktree's folder":
					left = tree
				}
				if p := w.c.remotePaths(left); len(p) > 0 && !(at == "store" && how == "--detach") && !slices.Equal(p, []string{"shop/.git/worktrees"}) {
					t.Errorf("the hub still has %q", p)
				} else if x := w.a.report().Warnings; len(p) == 0 && len(x) > 0 {
					t.Errorf("the Mac warns: %+v", x)
				}
				if does == "deletes the project" {
					return
				}
				for _, d := range w.devs {
					w.quiet(d, at, "gc -q --prune=now", "fsck --no-dangling --no-progress")
					w.settle()
				}
				if does == "clones it again at once" {
					w.quiet(w.a, at, "fetch -q")
					return
				}
				for _, d := range w.devs {
					w.is(d, at, "commit", "cat-file", "-t", id)
				}
			})
		}
	}
}

// The project gets another name, and a new clone takes its place: the worktree belongs to the one that has its commit.
func TestTreeRenamedAndClonedAgain(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	origin := w.origin(w.a)
	dir := filepath.Join(w.outs[w.b], "one")
	id := w.task(w.b, dir, "--detach")
	w.settle()
	if err := renameDir(w.a.abs("shop"), w.a.abs("old-shop")); err != nil {
		t.Fatal(err)
	}
	w.must(w.a, "", "clone", "-q", origin, w.a.abs("shop"))
	w.settle()
	w.must(w.b, "old-shop", "worktree", "repair", dir)
	w.is(w.b, dir, atWork, "status", "--short")
	w.settle()
	for _, d := range w.devs {
		w.quiet(d, "shop", "gc -q --prune=now", "fsck --no-dangling --no-progress")
		w.quiet(d, "old-shop", "gc -q --prune=now", "fsck --no-dangling --no-progress")
		w.is(d, "old-shop", "commit", "cat-file", "-t", id)
	}
}
