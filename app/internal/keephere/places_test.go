package keephere

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func (h *home) was(want ...string) {
	h.t.Helper()
	if got := h.s.List()[0].Was; !slices.Equal(got, want) {
		h.t.Fatalf("the old places are %q, not %q", got, want)
	}
}

// goes renames a kept folder, and a scan finds it at its new place.
func (h *home) goes(from, to string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.abs(to)), 0o700); err != nil {
		h.t.Fatal(err)
	}
	h.move(from, to)
	h.found(to)
}

// Whatever worked in a folder names the path that it had then. The router may have had the folder or not: its old names stay.
func TestTheOldNamesOfAFolderStayKept(t *testing.T) {
	for _, hub := range []string{"", "one"} {
		h := newHome(t, "one/.git/HEAD", "other/x")
		f := h.keep(Folder{Path: "one", HubPath: hub})
		h.goes("one", "two")
		h.goes("two", "in/three")
		h.was("one", "two")
		h.want(map[string]contract.KeepState{"one/a": "kept", "two": "kept", "in/three/a": "kept", "in": "", "two-b/a": "", "other/x": ""})
		if !h.s.Private("a", []contract.KeptWork{{SpaceID: space, Root: h.root, Rel: "two/src", At: 1}}) {
			t.Error("a session that worked under an old name is not private")
		}
		h.open()
		h.want(map[string]contract.KeepState{"one": "kept", "two/b": "kept"})
		// The router no longer closes it, and what the list knows is written again: no old name is lost.
		if _, err := h.s.Change(f.ID, "", func(f *Folder) { f.HubPath = "" }); err != nil {
			t.Fatal(err)
		}
		h.keep(Folder{ID: f.ID, Path: "in/three", HubPath: "three"})
		h.was("one", "two")
		if got := h.s.List()[0]; !slices.Equal(got.Sessions, []string{"a"}) || got.HubPath != "three" {
			t.Errorf("the entry lost what it knew: %+v", got)
		}
		if _, err := h.s.Change(f.ID, "in/three", func(f *Folder) { f.Was = slices.DeleteFunc(f.Was, func(p string) bool { return p == "one" }) }); err != nil {
			t.Fatal(err)
		}
		h.was("two")
		h.want(map[string]contract.KeepState{"one": "", "two": "kept"})
	}
}

func TestAnOldPlaceIsWrittenOnce(t *testing.T) {
	h := newHome(t, "a/.git/HEAD")
	h.keep(Folder{Path: "a"})
	h.goes("a", "b")
	h.goes("b", "a") // back at its first name
	h.was("b")
	h.goes("a", "a.tmp")
	h.goes("a.tmp", "a/b") // into a folder that has its old name
	h.was("b", "a", "a.tmp")
	h.goes("a/b", "c")
	h.was("b", "a", "a.tmp")
	h.goes("c", "C")
	h.was("b", "a", "a.tmp")
	if err := os.RemoveAll(h.abs("a")); err != nil {
		t.Fatal(err)
	}
	h.goes("C", "a") // what lay below its place now goes with it
	h.was("b", "a.tmp", "C")
}

func TestTheListIsWrittenWhenItChanges(t *testing.T) {
	h := newHome(t, "a/.git/HEAD")
	f := h.keep(Folder{Path: "a"})
	h.open()
	if err := os.Remove(filepath.Join(h.dir, FileName)); err != nil {
		t.Fatal(err)
	}
	same := func(f *Folder) { f.Path = "a" }
	if g, err := h.s.Change(f.ID, "a", same); err != nil || !reflect.DeepEqual(g, f) {
		t.Errorf("%+v %v", g, err)
	}
	if _, err := os.Stat(filepath.Join(h.dir, FileName)); !os.IsNotExist(err) {
		t.Errorf("a list that is as it was is written again: %v", err)
	}
	if _, err := h.s.Change("kep_no", "", same); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("an entry that is not there: %v", err)
	}
	if _, err := h.s.Change(f.ID, "b", same); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("an entry that is not at this path: %v", err)
	}
	if _, err := h.s.Change(f.ID, "", func(f *Folder) { f.Path = "" }); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Errorf("an entry without a path: %v", err)
	}
	h.listed("a kept")
	if err := h.s.Mark("kep_no", h.root, ""); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("the mark of an entry that is not there: %v", err)
	}
	for _, path := range []string{"", "a"} { // the mark was lost, and the click that is under way writes it again
		if err := removeMarks(h.abs("a")); err != nil {
			t.Fatal(err)
		}
		if err := h.s.Mark(f.ID, h.root, path); err != nil {
			t.Fatal(err)
		}
		if id, _, ok := readMark(h.abs("a")); id != f.ID || !ok {
			t.Errorf("the mark says %q %v", id, ok)
		}
	}
}

// A scan that knows the entry already writes the same mark in the moment in which the click does.
func TestAClickWhileAScanLooks(t *testing.T) {
	h := newHome(t)
	for i := range 20 {
		p := fmt.Sprintf("p%d", i)
		h.write(p+"/a.txt", "1")
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(h.abs(p), old, old); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		var scans sync.WaitGroup
		for range 2 {
			scans.Go(func() {
				for {
					if _, err := h.s.Found(space, h.root, []string{p}); err != nil {
						t.Errorf("the scan: %v", err)
					}
					select {
					case <-done:
						return
					default:
					}
				}
			})
		}
		f, err := h.s.Keep(h.root, Folder{SpaceID: space, Path: p, HubPath: p, Since: 1, State: contract.KeepKept})
		close(done)
		scans.Wait()
		if err != nil {
			t.Fatalf("the click on %s: %v", p, err)
		}
		if id, _, ok := readMark(h.abs(p)); !ok || id != f.ID {
			t.Fatalf("the mark of %s is %q", p, id)
		}
	}
}

// worktree makes the folder at a worktree of the repository whose store is git, as git does it.
func (h *home) worktree(git, at string) {
	h.t.Helper()
	name := filepath.Base(at)
	h.write(git+"/worktrees/"+name+"/HEAD", "ref: refs/heads/"+name+"\n")
	h.write(at+"/.git", "gitdir: "+filepath.ToSlash(h.abs(git+"/worktrees/"+name))+"\n")
	h.write(at+"/a.txt", at)
}

func (h *home) bare(git string) {
	for _, name := range []string{"HEAD", "objects/x", "refs/x"} {
		h.write(git+"/"+name, "x")
	}
}

// A worktree beside a kept repository is written down by whoever sees it first: when it is removed, nothing on the disk says any
// more whose it was, and its conversations are still there.
func TestAWorktreeIsKeptWhenItIsGone(t *testing.T) {
	for name, see := range map[string]func(h *home, p string) bool{
		"a look":     func(h *home, p string) bool { return h.s.Look(space, h.root)(p, true) == contract.KeepKept },
		"a question": func(h *home, p string) bool { return h.s.Outside(space, h.root, p+"/src/a.go") },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHome(t, "repo/.git/HEAD", "free/.git/HEAD")
			h.keep(Folder{Path: "repo"})
			h.worktree("repo/.git", "fix")
			h.worktree("repo/.git", "repo/in")
			h.worktree("free/.git", "open")
			if !see(h, "fix") || !see(h, "repo/in") || see(h, "open") {
				t.Fatal("the worktrees do not go with their repositories")
			}
			h.was("fix")
			if err := os.RemoveAll(h.abs("fix")); err != nil {
				t.Fatal(err)
			}
			h.open()
			h.want(map[string]contract.KeepState{"fix/src": "kept", "fix2": "", "open/a.txt": ""})
			// The repository moves, and the file of a worktree names its old place until git repairs it.
			h.worktree("repo/.git", "late")
			h.goes("repo", "mine")
			if !see(h, "late") {
				t.Error("a worktree goes up after its repository was renamed")
			}
			h.was("fix", "repo", "late")
		})
	}
}

// A command can run for hours beside the daemon. What it finds out it does not write down: its list is as old as its start, and a
// click from since then would be lost.
func TestACommandLeavesTheListToTheDaemon(t *testing.T) {
	h := newHome(t, "repo/.git/HEAD", "later/.git/HEAD", "open/x")
	h.keep(Folder{Path: "repo"})
	command, err := OpenToRead(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	h.keep(Folder{Path: "later"})
	h.worktree("repo/.git", "fix")
	if !command.Outside(space, h.root, "fix/a.txt") || command.Outside(space, h.root, "open/x") {
		t.Error("the command does not leave out what the daemon leaves out")
	}
	h.open()
	h.listed("repo kept", "later kept")
	h.was()
	h.want(map[string]contract.KeepState{"fix/a.txt": "kept"})
	h.was("fix")
	// Nobody could look for the marks yet: a command waits for the daemon with that, too.
	if err := h.s.setUnread(space, true); err != nil {
		t.Fatal(err)
	}
	if command, err = OpenToRead(h.dir); err != nil {
		t.Fatal(err)
	}
	if f, _ := command.At(space, h.root, "open/x"); f.State != contract.KeepStopping || !h.s.isUnread(space) {
		t.Errorf("a command says %q", f.State)
	}
	h.want(map[string]contract.KeepState{"open/x": ""})
	if command, err = OpenToRead(h.dir); err != nil || command.Outside(space, h.root, "open/x") {
		t.Errorf("after the daemon has looked a command holds it back: %v", err)
	}
}

func TestAStoreApartFromItsFolder(t *testing.T) {
	apart := t.TempDir()
	h := newHome(t, "repo/x", "beside/x")
	h.bare("bare.git")
	h.bare("proj/.bare")
	h.write("proj/.git", "gitdir: ./.bare\n")
	h.write("repo/.git", "gitdir: "+filepath.ToSlash(filepath.Join(apart, "store"))+"\n")
	h.write("fix/.git", "gitdir: "+filepath.ToSlash(filepath.Join(apart, "store/worktrees/fix"))+"\n")
	h.write("else/.git", "gitdir: "+filepath.ToSlash(filepath.Join(apart, "other/worktrees/fix"))+"\n")
	h.worktree("bare.git", "ofbare")
	h.worktree("proj/.bare", "proj/main")
	h.worktree("proj/.bare", "ofproj")
	h.write("files/.git", "gitdir: ../bare.git\n")
	want := map[string]contract.KeepState{"ofbare": "", "ofbare/a.txt": "", "files/x": "", "ofproj": "", "proj/main": "", "fix/x": "", "else/x": ""}
	h.want(want)
	for _, p := range []string{"bare.git", "proj", "repo"} {
		h.keep(Folder{Path: p})
	}
	for p := range want {
		want[p] = contract.KeepKept
	}
	want["else/x"], want["beside/x"] = "", ""
	h.want(want)
}

func TestWhatAClickIsAbout(t *testing.T) {
	apart := t.TempDir()
	h := newHome(t, "plain/in/x", "api/.git/HEAD", "api/src/x", "api/nested/.git/HEAD", "many/a/.git/HEAD", "many/b/x")
	h.worktree("api/.git", "fix")
	h.worktree("api/.git", "api/.worktrees/in")
	h.write("api/sub/.git", "gitdir: ../.git/modules/sub\n")
	h.write("api/sub/deep/x", "")
	h.worktree("api/.git/modules/sub", "ofsub")
	h.bare("bare.git")
	h.worktree("bare.git", "ofbare")
	h.bare("proj/.bare")
	h.write("proj/.git", "gitdir: ./.bare\n")
	h.worktree("proj/.bare", "proj/main")
	h.worktree("proj/.bare", "ofproj")
	h.write("away/.git", "gitdir: "+filepath.ToSlash(filepath.Join(apart, "store"))+"\n")
	h.write("away/src/x", "")
	h.write("ofaway/.git", "gitdir: "+filepath.ToSlash(filepath.Join(apart, "store/worktrees/ofaway"))+"\n")
	h.bare("stores/lib.git")
	h.write("lib/.git", "gitdir: "+filepath.ToSlash(h.abs("stores/lib.git"))+"\n")
	h.write("broken/.git", "not of git")
	type about struct {
		whole string
		ok    bool
	}
	check := func(want map[string]about) {
		t.Helper()
		for rel, w := range want {
			if whole, ok := WholeOf(h.root, rel); whole != w.whole || ok != w.ok {
				t.Errorf("WholeOf(%q) = %q %v, want %q %v", rel, whole, ok, w.whole, w.ok)
			}
		}
	}
	check(map[string]about{
		"plain": {"plain", true}, "plain/in": {"plain/in", true}, "not/there": {"not/there", true}, "many": {"many", true}, "broken": {"broken", true},
		"api": {"api", true}, "api/src": {"api", false}, "api/nested": {"api/nested", true}, "api/not/there": {"api", false},
		"fix": {"api", true}, "fix/src": {"api", false}, "api/.worktrees/in": {"api", true},
		"api/sub": {"api", false}, "api/sub/deep": {"api", false}, "ofsub": {"api", false},
		"bare.git": {"bare.git", true}, "bare.git/refs": {"bare.git", false}, "ofbare": {"bare.git", true},
		"proj": {"proj", true}, "proj/main": {"proj", true}, "ofproj": {"proj", true}, "proj/.bare": {"proj", false}, "proj/main/src": {"proj", false},
		"away": {"away", true}, "away/src": {"away", false}, "ofaway": {"ofaway", true}, "lib": {"stores/lib.git", false}, "": {"", false}, ".": {"", false},
	})
	h.write(".git/HEAD", "ref") // the linked folder is a repository itself
	check(map[string]about{"plain": {"", false}, "not/there": {"", false}, "api": {"api", true}, "fix": {"api", true}})
	h.worktree(".git", "ofroot")
	check(map[string]about{"ofroot": {"", false}})
}

// A mark in a commit would come back with a checkout, a reset or another branch, and the folder would stop syncing by itself.
func TestGitNeverSeesTheMark(t *testing.T) {
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip(err)
	}
	h := newHome(t, "notes/a.txt")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"-C", h.abs("notes"), "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...)
		cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	f := h.keep(Folder{Path: "notes"})
	git("init", "-q")
	if out := git("status", "--short", "--untracked-files=all"); out != "?? a.txt" {
		t.Errorf("git sees %q", out)
	}
	git("add", "-A")
	git("commit", "-qm", "one")
	if out := git("ls-files"); out != "a.txt" {
		t.Errorf("in the commit: %q", out)
	}
	if out := git("status", "--short"); out != "" {
		t.Errorf("not clean: %q", out)
	}
	if err := h.s.Drop(f.ID, h.root); err != nil {
		t.Fatal(err)
	}
	git("checkout", "-q", ".")
	git("reset", "-q", "--hard")
	h.want(map[string]contract.KeepState{"notes": ""})
	if _, err := os.Lstat(h.abs("notes/" + Mark)); !os.IsNotExist(err) {
		t.Errorf("something of the mark is left: %v", err)
	}
}

func TestTheMarkAsAFolder(t *testing.T) {
	h := newHome(t, "notes/a.txt", "repo/.git/HEAD")
	f := h.keep(Folder{Path: "notes", By: &Holder{DeviceID: "dev_1", Name: "MacBook Air"}})
	h.keep(Folder{Path: "repo"})
	for name, text := range map[string]string{MarkID: f.ID + "\ndev_1\n", Mark + "/.gitignore": "*\n"} {
		data, err := os.ReadFile(h.abs("notes/" + name))
		if err != nil || string(data) != text {
			t.Errorf("%s: %q %v", name, data, err)
		}
		for _, p := range []string{name, "notes/" + name, "x/y/notes/" + name} {
			if !contract.IsNeverSynced(p) {
				t.Errorf("%s may go up", p)
			}
		}
	}
	if filepath.Separator == '/' {
		// Whoever builds the project or copies it reads the mark as he reads the files beside it.
		free := h.abs("notes/free")
		if err := os.Mkdir(free, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(free+"/x", nil, 0o644); err != nil {
			t.Fatal(err)
		}
		mode := func(name string) fs.FileMode {
			info, err := os.Lstat(name)
			if err != nil {
				t.Fatal(err)
			}
			return info.Mode()
		}
		if mode(h.abs("notes/"+Mark)) != mode(free) || mode(h.abs("notes/"+MarkID)) != mode(free+"/x") || mode(h.abs("repo/.git/"+GitMark)) != mode(free+"/x") {
			t.Error("the mark has other rights than what its owner makes")
		}
	}
	// Half a mark, from a program that was cut, keeps too, and is made whole.
	if err := os.Remove(h.abs("notes/" + MarkID)); err != nil {
		t.Fatal(err)
	}
	h.want(map[string]contract.KeepState{"notes/a.txt": "kept"})
	for _, p := range []string{"notes", "notes/" + Mark} { // nobody is at work there any more
		if err := os.Chtimes(h.abs(p), time.Time{}, time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	h.found("notes")
	if data, _ := os.ReadFile(h.abs("notes/" + MarkID)); string(data) != f.ID+"\ndev_1\n" {
		t.Errorf("the mark says %q", data)
	}
	h.listed("notes kept dev_1", "repo kept")
}

// The list is lost, and the drive with the linked folder and the marks is away: until somebody could look there, nothing of it
// goes anywhere. Opening the list alone, as every command does, says nothing about that.
func TestTheListIsLostWhileTheDriveIsAway(t *testing.T) {
	h := newHome(t, "one/.git/HEAD", "two/x")
	h.keep(Folder{Path: "one"})
	if err := os.Remove(filepath.Join(h.dir, FileName)); err != nil {
		t.Fatal(err)
	}
	root := h.root
	if err := os.Rename(root, root+".away"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root + ".away") })
	other := contract.LocalSpace{SpaceID: "spc_other", Path: t.TempDir()}
	h.open()
	h.want(map[string]contract.KeepState{"one/a": "", "two/x": ""})
	if err := h.s.Find([]contract.LocalSpace{{SpaceID: space, Path: root}, other}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		h.want(map[string]contract.KeepState{"one": "stopping", "one/a": "stopping", "two/x": "stopping", "new/y": "stopping"})
		if !h.s.Any(space) || h.s.Any(other.SpaceID) || h.s.Outside(other.SpaceID, other.Path, "two") {
			t.Error("the space that could be read counts too, or the other one does not")
		}
		if !h.s.Private("a", []contract.KeptWork{{SpaceID: space, Root: root, Rel: "two", At: 1}}) || len(h.s.List()) != 0 {
			t.Errorf("a session is not held back, or something is written down: %+v", h.s.List())
		}
		h.open() // it is still so after a restart
	}
	if err := os.Rename(root+".away", root); err != nil {
		t.Fatal(err)
	}
	h.want(map[string]contract.KeepState{"one/a": "kept", "two/x": "", "new/y": ""})
	h.listed("one kept")
	h.open()
	h.want(map[string]contract.KeepState{"one/a": "kept", "two/x": ""})
	if h.s.Lost() || h.s.isUnread(space) {
		t.Error("the list is not whole again")
	}
}
