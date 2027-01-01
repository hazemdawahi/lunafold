package sync

import (
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// "Sync again", and what other computers did to the folder until then (contracts/keep-here.md §4 and §7).

// everywhere lets all that ds have arrive at each of them.
func everywhere(ds ...*device) {
	for range 3 {
		for _, d := range ds {
			d.apply()
			d.rescan()
			d.flush()
		}
	}
}

// opened is what the program writes down when it hears that another computer said "Sync again" for the folder of f.
func (d *device) opened(f keephere.Folder) {
	d.t.Helper()
	if _, err := d.kept.Change(f.ID, "", func(f *keephere.Folder) { f.HubPath, f.Since = "", 0 }); err != nil {
		d.t.Fatal(err)
	}
}

// has compares all files of the folders dirs on the disk of d.
func (d *device) has(want map[string]string, dirs ...string) {
	d.t.Helper()
	got := map[string]string{}
	for _, dir := range dirs {
		maps.Copy(got, d.texts(dir))
	}
	if diff := unlike(d.name, want, got); diff != "" {
		d.t.Fatalf("the folder is not what it should be:%s", diff)
	}
}

// The folder got another name on the computer that keeps it, and another one opens it under the old name. What is not here under
// the old name was not deleted, whether this computer was on meanwhile or not: the other one keeps every file. "Sync again" here
// brings the project of the old name too, beside the renamed folder.
func TestOpenedElsewhereAfterARename(t *testing.T) {
	for _, off := range []bool{false, true} {
		t.Run(fmt.Sprintf("off=%v", off), func(t *testing.T) {
			c := newCluster(t)
			a, b := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "2", "p/dir/c.txt": "3"})
			fa, fb := a.keep("p"), b.closed("p")
			a.mv("p", "mine")
			a.write("mine/a.txt", "private")
			a.rescan()
			if off {
				a.stop()
			}
			b.mustLift(fb)
			b.write("p/b.txt", "b works on")
			b.flush()
			if off {
				a.start()
			}
			a.opened(fa)
			everywhere(a, b)
			theirs := map[string]string{"p/a.txt": "1", "p/b.txt": "b works on", "p/dir/c.txt": "3"}
			b.has(theirs, "")
			c.wants("", "p", "p/a.txt", "p/b.txt", "p/dir", "p/dir/c.txt")
			a.neverNamed("mine", "p/")

			a.mustLift(fa)
			everywhere(a, b)
			theirs["mine/a.txt"], theirs["mine/b.txt"], theirs["mine/dir/c.txt"] = "private", "2", "3"
			a.has(theirs, "")
			b.has(theirs, "")
			if c.remoteContent("p/a.txt") != "1" || c.remoteContent("mine/a.txt") != "private" {
				t.Fatal("the two folders are mixed up at the router")
			}
		})
	}
}

// A name that the folder had only while it was private: "Sync again" does not ask the router for it.
func TestSyncAgainAsksForNoPrivateName(t *testing.T) {
	c := newCluster(t)
	a, _ := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "2"})
	f := a.keep("p")
	for _, name := range []string{"secret", "mine"} {
		a.mv(a.kept.List()[0].Path, name)
		a.rescan()
	}
	if was := a.kept.List()[0].Was; !slices.Contains(was, "secret") {
		t.Fatalf("the list has forgotten the name between: %q", was)
	}
	a.mustLift(f)
	a.flush()
	a.st.mu.Lock()
	asked := slices.Clone(a.st.prefixes)
	a.st.mu.Unlock()
	if !slices.Contains(asked, "mine") || strings.Contains(fmt.Sprint(asked), "secret") {
		t.Fatalf("the router was asked for %q", asked)
	}
	a.neverNamed("secret")
	c.wants("", "mine", "mine/a.txt", "mine/b.txt")
}

// The folder has another name by the time it syncs again: it is the same project everywhere, under its new name.
func TestSyncAgainAfterARename(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "2", "p/gone.txt": "3", "p/.git/HEAD": "ref: refs/heads/main\n"})
	fa, fb := a.keep("p"), b.closed("p")
	a.mv("p", "better")
	a.write("better/a.txt", "2")
	a.remove("better/gone.txt")
	a.rescan()
	a.mustLift(fa)
	a.flush()
	c.wants("", "better", "better/.git", "better/.git/HEAD", "better/a.txt", "better/b.txt")
	b.mustLift(fb)
	everywhere(a, b)
	for _, d := range []*device{a, b} {
		d.has(map[string]string{"better/a.txt": "2", "better/b.txt": "2", "better/.git/HEAD": "ref: refs/heads/main\n"}, "")
		if d.exists("p") {
			t.Fatalf("%s: the project is there twice", d.name)
		}
	}
}

// A worktree beside the folder is private with it. What its owner deleted there meanwhile is deleted after "Sync again" too.
func TestSyncAgainWithAWorktree(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	a.write("repo/.git/HEAD", "ref: refs/heads/main\n")
	a.write("repo/.git/worktrees/fix/gitdir", filepath.ToSlash(a.abs("fix/.git"))+"\n")
	a.write("fix/.git", "gitdir: "+filepath.ToSlash(a.abs("repo/.git/worktrees/fix"))+"\n")
	a.write("fix/old.txt", "1")
	a.write("fix/b.txt", "1")
	a.flush()
	f := a.keep("repo")
	a.remove("fix/old.txt")
	a.write("fix/b.txt", "private")
	a.flush()
	if was := a.kept.List()[0].Was; !slices.Equal(was, []string{"fix"}) || c.remoteContent("fix/b.txt") != "1" {
		t.Fatalf("the worktree is not kept with its repository: %q", was)
	}
	a.mustLift(f)
	a.flush()
	c.noEntry("fix/old.txt")
	if a.exists("fix/old.txt") || c.remoteContent("fix/b.txt") != "private" {
		t.Fatal("what was deleted in the worktree came again, or its edit did not go up")
	}
}

// The folder has another name, and a new one stands in its place with an entry of its own: that one stays private, and what the
// router has under the name stays there.
func TestSyncAgainAfterARenameWithANewFolderInItsPlace(t *testing.T) {
	c := newCluster(t)
	a, _ := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "2"})
	f := a.keep("p")
	a.mv("p", "mine")
	a.rescan()
	a.write("p/new.txt", "another project")
	a.entry(keephere.Folder{Path: "p", State: contract.KeepKept})
	a.mustLift(f)
	a.flush()
	a.neverNamed("p/")
	c.wants("", "mine", "mine/a.txt", "mine/b.txt", "p", "p/a.txt", "p/b.txt")
	a.has(map[string]string{"p/new.txt": "another project"}, "p")
}

// A computer that is off from the click until after "Sync again": what the owner renamed and deleted meanwhile, or just before
// the click, goes there too, and does not come back to him. What changed there stays.
func TestOffUntilSyncAgain(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"p/a.txt": "1", "p/old.txt": "the same", "p/gone.txt": "g", "p/early.txt": "e", "p/dir/x.txt": "x",
		"p/dir/y.txt": "y", "p/mine.txt": "1"})
	fb := b.closed("p") // the list was faster than the files
	a.remove("p/early.txt")
	a.flush()
	fa := a.keep("p")
	b.apply()
	b.write("p/mine.txt", "written on b")
	b.stop()

	a.write("p/a.txt", "2")
	a.mv("p/old.txt", "p/new.txt")
	a.mv("p/dir", "p/dir2")
	a.remove("p/gone.txt")
	a.remove("p/mine.txt")
	a.rescan()
	a.mustLift(fa)
	a.flush()
	c.wants("", "p", "p/a.txt", "p/dir2", "p/dir2/x.txt", "p/dir2/y.txt", "p/new.txt")

	b.start()
	b.mustRead("p/gone.txt", "g") // its list still says that the folder is closed
	b.mustLift(fb)
	everywhere(b, a)
	for _, d := range []*device{a, b} {
		d.has(map[string]string{"p/a.txt": "2", "p/new.txt": "the same", "p/dir2/x.txt": "x", "p/dir2/y.txt": "y", "p/mine.txt": "written on b"}, "")
		if d.exists("p/dir") {
			t.Fatalf("%s: the folder of the old name is there", d.name)
		}
	}
}

// The same with a real repository. The merge that stood open at the click was ended, a branch and a file of git's settings were
// deleted, and git packed its files: the other computer stands where the owner stands, and nobody is asked for a yes to that.
func TestOffUntilSyncAgainWithARepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	b := c.device("Beta", contract.DeviceLaptop, withKeeping())
	a.mkdir("p")
	a.gitIn("p", "init", "-q", "-b", "main")
	save := func(text string) {
		a.write("p/f.txt", text+"\n")
		a.gitIn("p", "add", "-A")
		a.gitIn("p", "commit", "-qm", text)
	}
	save("one")
	a.gitIn("p", "checkout", "-qb", "feature")
	save("feature")
	a.gitIn("p", "checkout", "-q", "main")
	save("main")
	if out, err := a.tryGit("p", "merge", "feature"); err == nil {
		t.Fatalf("the merge has no conflict: %s", out)
	}
	a.write("p/.git/info/attributes", "*.bin -diff\n") // a protected file: a server's change of it would wait for a yes
	a.flush()
	b.apply()
	for _, p := range []string{"p/.git/MERGE_HEAD", "p/.git/info/attributes"} {
		if !b.exists(p) {
			t.Fatalf("%s never came to the other computer", p)
		}
	}
	fa, fb := a.keep("p"), b.closed("p")
	b.stop()

	save("both")
	a.gitIn("p", "branch", "-D", "feature")
	a.remove("p/.git/info/attributes")
	save("private")
	a.gitIn("p", "gc", "-q")
	save("last")
	a.rescan()
	a.mustLift(fa)
	a.flush()

	b.start()
	b.mustLift(fb)
	everywhere(b, a)
	log := a.gitIn("p", "log", "--format=%H %s", "--all")
	for _, d := range []*device{a, b} {
		if got := d.gitIn("p", "log", "--format=%H %s", "--all"); got != log || !strings.Contains(got, "last") {
			t.Errorf("%s has the commits\n%s\nnot\n%s", d.name, got, log)
		}
		if got := d.gitIn("p", "status", "--porcelain", "--branch"); got != "## main" {
			t.Errorf("%s: git status says %q", d.name, got)
		}
		if got := d.gitIn("p", "branch", "--format=%(refname:short)"); got != "main" {
			t.Errorf("%s has the branches %q", d.name, got)
		}
		d.gitIn("p", "fsck", "--strict")
		for _, p := range []string{"p/.git/MERGE_HEAD", "p/.git/MERGE_MSG", "p/.git/info/attributes"} {
			if d.exists(p) {
				t.Errorf("%s: %s is back", d.name, p)
			}
		}
		if got := d.toReview(); len(got) > 0 {
			t.Errorf("%s asks about %q", d.name, got)
		}
	}
}

// What the router's history does not say any more was not deleted, as far as anybody knows: only the record goes, and the file
// goes up again. A delete that a machine signed is no matter of the history: the router keeps it, and it goes here too (keep-here.md §10).
func TestSyncAgainAfterTheHistoryEnded(t *testing.T) {
	for signed, want := range map[bool]map[string]string{false: {"p/a.txt": "1", "p/b.txt": "2"}, true: {"p/a.txt": "1"}} {
		t.Run(fmt.Sprint("signed ", signed), func(t *testing.T) {
			if !signed {
				withoutBook(t, "a delete that nobody signed is known from the history alone")
			}
			c := newCluster(t)
			a, b := c.keepPair(map[string]string{"p/a.txt": "1", "p/b.txt": "2"})
			f := b.closed("p")
			a.remove("p/b.txt")
			a.flush()
			b.apply()
			b.st.mu.Lock()
			b.st.forgets = true
			b.st.mu.Unlock()
			b.mustLift(f)
			everywhere(b, a)
			for _, d := range []*device{a, b} {
				d.has(want, "")
				if d.exists("p/b.txt") != (len(want) == 2) {
					t.Errorf("%s has p/b.txt: %v", d.name, d.exists("p/b.txt"))
				}
			}
		})
	}
}

// Another computer opened the folder and then deleted all of it: the owner has a folder with a list of its own that nobody sees,
// and his "Sync again" does not empty it. It goes up like a new one.
func TestOpenedAndDeletedElsewhere(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"p/a.txt": "1", "p/dir/c.txt": "3", "q.txt": "q"})
	fa, fb := a.keep("p"), b.closed("p")
	a.write("p/a.txt", "private")
	b.mustLift(fb)
	b.remove("p")
	b.flush()
	c.wants("", "q.txt")
	a.opened(fa)
	a.apply()
	a.mustLift(fa)
	everywhere(a, b)
	for _, d := range []*device{a, b} {
		d.has(map[string]string{"p/a.txt": "private", "p/dir/c.txt": "3", "q.txt": "q"}, "")
	}
}

// Another device renames or deletes the folder, or the one around it, before the router has closed it: it stays here with its
// mark, a new name comes as a project of its own, and what is written here from now on goes nowhere.
func TestTheFolderGoesElsewhereDuringTheClick(t *testing.T) {
	for _, git := range []bool{true, false} {
		for _, how := range []string{"renamed", "deleted", "renamed with the folder around it"} {
			t.Run(fmt.Sprintf("git=%v,%s", git, how), func(t *testing.T) {
				c := newCluster(t)
				files := map[string]string{"w/p/a.txt": "1", "w/p/dir/b.txt": "2"}
				mark := "/" + keephere.Mark
				if git {
					files["w/p/.git/HEAD"], mark = "ref: refs/heads/main\n", "/.git/"+keephere.GitMark
				}
				a, b := c.keepPair(files)
				f, to := a.stopping("w/p"), ""
				switch how {
				case "renamed":
					to = "w/p2"
					b.mv("w/p", to)
				case "deleted":
					b.remove("w/p")
				default:
					to = "w2/p"
					b.mv("w", "w2")
				}
				b.rescan()
				b.flush()
				if _, err := a.s.Settle(testCtx(t), testNS); err != nil {
					t.Fatal(err)
				}
				if a.s.AtRouter(testNS, "w/p") {
					t.Fatal("the router still counts as having the folder")
				}
				f.State, f.HubPath, f.Since = contract.KeepKept, "", 0
				a.entry(f)
				a.take("w/p", contract.KeepKept)
				a.write("w/p/plan.txt", "private")
				a.write("w/p/a.txt", "private too")
				everywhere(a, b)
				want := maps.Clone(files)
				want["w/p/plan.txt"], want["w/p/a.txt"] = "private", "private too"
				a.has(want, "w/p")
				if !a.exists("w/p" + mark) {
					t.Fatal("the folder has lost its mark")
				}
				a.neverNamed("w/p/", "w/p\n", "w/p ")
				if to == "" {
					c.wants("w/p")
					return
				}
				if a.exists(to+mark) || a.kept.Outside(testNS, a.root, to) {
					t.Fatal("the project of the new name does not sync here")
				}
				a.write(to+"/a.txt", "on goes the work")
				everywhere(a, b)
				b.mustRead(to+"/a.txt", "on goes the work")
				b.mustRead(to+"/dir/b.txt", "2")
				if b.exists("w/p/plan.txt") {
					t.Fatal("a private file reached the other computer")
				}
			})
		}
	}
}

// While the router has the folder itself, what comes during a click is what always comes: a week of another computer's work leaves
// no file under its old name, and no merge that was ended.
func TestWorkArrivesDuringTheClick(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"p/old.txt": "the same", "p/gone.txt": "1", "p/dir/x.txt": "1", "p/.git/HEAD": "ref: refs/heads/main\n",
		"p/.git/MERGE_HEAD": "1", "p/mine.txt": "1"})
	f := a.stopping("p")
	a.write("p/mine.txt", "written on a")
	b.mv("p/old.txt", "p/new.txt")
	b.remove("p/gone.txt")
	b.remove("p/dir")
	b.remove("p/.git/MERGE_HEAD")
	b.remove("p/mine.txt")
	b.rescan()
	b.flush()
	if _, err := a.s.Settle(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	f.State = contract.KeepKept
	a.entry(f)
	a.take("p", contract.KeepKept)
	a.flush()
	a.has(map[string]string{"p/new.txt": "the same", "p/.git/HEAD": "ref: refs/heads/main\n", "p/mine.txt": "written on a"}, "p")
	if a.exists("p/dir") {
		t.Fatal("the deleted folder is still there")
	}
	a.neverNamed("p/")
}
