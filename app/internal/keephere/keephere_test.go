package keephere

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const space = "spc_01k8zq3v5r7t9w1x3y5z7a9bce"

type home struct {
	t         *testing.T
	dir, root string
	s         *Store
}

// newHome has a linked folder with the given files, each with its own path as text.
func newHome(t *testing.T, files ...string) *home {
	t.Helper()
	h := &home{t: t, dir: filepath.Join(t.TempDir(), "own"), root: t.TempDir()}
	for _, f := range files {
		h.write(f, f)
	}
	h.open()
	return h
}

func (h *home) open() {
	h.t.Helper()
	s, err := Open(h.dir)
	if err != nil {
		h.t.Fatal(err)
	}
	h.s = s
}

func (h *home) abs(rel string) string { return filepath.Join(h.root, filepath.FromSlash(rel)) }

func (h *home) write(rel, text string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.abs(rel)), 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.abs(rel), []byte(text), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *home) move(from, to string) {
	h.t.Helper()
	if err := os.Rename(h.abs(from), h.abs(to)); err != nil {
		h.t.Fatal(err)
	}
}

func (h *home) keep(f Folder) Folder {
	h.t.Helper()
	f.SpaceID = space
	if f.State == "" {
		f.State = contract.KeepKept
	}
	f, err := h.s.Keep(h.root, f)
	if err != nil {
		h.t.Fatal(err)
	}
	return f
}

// want asks both ways: At for each path, and one Look for all of them.
func (h *home) want(want map[string]contract.KeepState) {
	h.t.Helper()
	look := h.s.Look(space, h.root)
	for rel, st := range want {
		if f, ok := h.s.At(space, h.root, rel); f.State != st || ok != (st != "") {
			h.t.Errorf("At(%q) = %q %v, want %q", rel, f.State, ok, st)
		}
		info, err := os.Stat(h.abs(rel))
		if got := look(rel, err == nil && info.IsDir()); got != st {
			h.t.Errorf("Look(%q) = %q, want %q", rel, got, st)
		}
	}
}

func TestAKeptFolderAndWhatLiesBesideIt(t *testing.T) {
	h := newHome(t, "personal/a/b.txt", "personal-2/x", "work/personal/x", "top.txt")
	h.keep(Folder{Path: "personal"})
	h.want(map[string]contract.KeepState{
		"personal": "kept", "personal/a": "kept", "personal/a/b.txt": "kept", "personal/not/there": "kept",
		"personal-2": "", "personal-2/x": "", "work/personal": "", "top.txt": "", "": "", ".": "",
	})
	if h.s.Outside("spc_other", t.TempDir(), "personal") {
		t.Error("a folder of another space is kept")
	}
}

func TestStoppingAndKept(t *testing.T) {
	h := newHome(t, "shop/a", "shop/site/b")
	h.keep(Folder{Path: "shop", State: contract.KeepStopping})
	h.keep(Folder{Path: "shop/site"})
	h.want(map[string]contract.KeepState{"shop/a": "stopping", "shop/site": "kept", "shop/site/b": "kept"})
}

func TestTheListOutlivesARestart(t *testing.T) {
	h := newHome(t, "personal/a")
	if !h.s.Lost() {
		t.Error("a list that never was is not lost")
	}
	f := h.keep(Folder{Path: "personal", HubPath: "private", Since: 7, By: &Holder{DeviceID: "dev_1", Name: "MacBook Air"}})
	if err := h.s.AddSession(f.ID, "one"); err != nil {
		t.Fatal(err)
	}
	h.open()
	f.Sessions = []string{"one"}
	if got := h.s.List(); h.s.Lost() || !reflect.DeepEqual(got, []Folder{f}) {
		t.Errorf("after a restart: %+v, want %+v", got, f)
	}
	info, err := os.Stat(filepath.Join(h.dir, FileName))
	if err != nil || info.Mode().Perm()&0o077 != 0 && filepath.Separator == '/' {
		t.Errorf("the list: %v %v", info.Mode(), err)
	}
}

func TestALostListLeavesTheMarks(t *testing.T) {
	for _, text := range []string{"", "{", `{"version":1,"folders":[{"id":"x"}]}`, `{"version":2,"folders":[]}`} {
		h := newHome(t, "personal/a", "repo/.git/HEAD", "repo/b", "open/c")
		h.keep(Folder{Path: "personal"})
		f := h.keep(Folder{Path: "repo", By: &Holder{DeviceID: "dev_1", Name: "MacBook Air"}})
		if err := os.WriteFile(filepath.Join(h.dir, FileName), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		h.open()
		if !h.s.Lost() || len(h.s.List()) != 0 {
			t.Errorf("%q is a list", text)
		}
		h.want(map[string]contract.KeepState{"personal/a": "kept", "repo/b": "kept", "open/c": ""})
		if got, _ := h.s.At(space, h.root, "repo/b"); got.ID != f.ID || got.Path != "repo" || got.By == nil || got.By.DeviceID != "dev_1" {
			t.Errorf("the mark says %+v", got)
		}
	}
}

func TestAListThatCannotBeReadIsAnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, FileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Error("a list that cannot be read counts as none")
	}
}

func TestEitherMarkCounts(t *testing.T) {
	h := newHome(t, "plain/a", "repo/.git/HEAD", "empty/a", "sub/deep/a")
	h.keep(Folder{Path: "plain"})
	h.keep(Folder{Path: "repo"})
	if _, err := os.Stat(h.abs("plain/" + Mark)); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(h.abs("repo/.git/" + GitMark)); err != nil {
		t.Error(err)
	}
	h.write("plain/.git/HEAD", "ref") // git init later: the old mark goes on counting
	h.write("empty/"+Mark, "")
	h.write("sub/"+Mark, "kep_x\n")
	h.write(Mark, "kep_y\n") // the linked folder has no switch
	h.write("open/a", "")
	h.dir = t.TempDir()
	h.open()
	h.want(map[string]contract.KeepState{"plain/a": "kept", "repo": "kept", "empty/a": "kept", "sub/deep/a": "kept", "open/a": ""})
}

func TestMovedAndCopied(t *testing.T) {
	h := newHome(t, "personal/a", "old/a")
	f := h.keep(Folder{Path: "personal", HubPath: "personal", Since: 5})
	h.move("personal", "private")
	h.write("personal/new", "")
	h.want(map[string]contract.KeepState{"private/a": "kept", "personal/new": "kept"})
	if _, err := h.s.Change(f.ID, "", func(f *Folder) { f.Path = "private" }); err != nil {
		t.Fatal(err)
	}
	h.want(map[string]contract.KeepState{"private/a": "kept", "personal/new": "kept"}) // the router has the old path closed
	h.write("copy/"+MarkID, f.ID+"\n")
	h.want(map[string]contract.KeepState{"copy/a": "kept", "old/a": ""})
}

func TestAWorktreeGoesWithItsRepository(t *testing.T) {
	h := newHome(t, "repo/.git/HEAD", "repo/.git/worktrees/fix/HEAD", "apart/a", "bare/.git/worktrees/x/HEAD")
	h.write("fix/.git", "gitdir: "+filepath.ToSlash(h.abs("repo/.git/worktrees/fix"))+"\n")
	h.write("near/.git", "gitdir: ../repo/.git/worktrees/fix\n")
	h.write("apart/.git", "gitdir: ../bare/.git/worktrees/x\n")
	h.write("module/.git", "gitdir: ../repo/.git/modules/module\n")
	h.keep(Folder{Path: "repo"})
	want := map[string]contract.KeepState{"fix/a": "kept", "near/a": "kept", "apart/a": "", "module/a": "kept"}
	h.want(want)
	if err := os.Remove(h.abs("repo/.git/" + GitMark)); err != nil { // the list alone says it as well
		t.Fatal(err)
	}
	h.want(want)
}

func TestNamesAsTheDiskHasThem(t *testing.T) {
	h := newHome(t, "Caf\u00e9/a", "x")
	h.keep(Folder{Path: "Cafe\u0301"}) // the same name in NFD
	h.want(map[string]contract.KeepState{"Caf\u00e9/a": "kept"})
	h.keep(Folder{Path: "Notes"}) // not there: nobody can say that notes is another folder
	h.want(map[string]contract.KeepState{"notes/a": "kept", "note/a": ""})
	h.write("Notes/a", "")
	h.write("notes/b", "")
	apart := contract.KeepState("kept")
	if _, err := os.Stat(h.abs("Notes/b")); err != nil {
		apart = "" // this disk keeps the two apart
	}
	h.want(map[string]contract.KeepState{"notes/b": apart, "Notes/a": "kept"})
}

func TestDrop(t *testing.T) {
	h := newHome(t, "repo/.git/HEAD", "repo/"+Mark, "repo/a")
	own := h.keep(Folder{Path: "repo"})
	theirs := h.keep(Folder{Path: "repo", By: &Holder{DeviceID: "dev_2", Name: "My PC"}})
	if err := h.s.Drop(theirs.ID, h.root); err != nil {
		t.Fatal(err)
	}
	h.want(map[string]contract.KeepState{"repo/a": "kept"})
	if data, _ := os.ReadFile(h.abs("repo/.git/" + GitMark)); string(data) != own.ID+"\n" {
		t.Errorf("the mark that is left: %q", data)
	}
	if err := h.s.Drop(own.ID, h.root); err != nil {
		t.Fatal(err)
	}
	h.want(map[string]contract.KeepState{"repo/a": "", "repo": ""})
	if data, err := os.ReadFile(h.abs("repo/a")); err != nil || string(data) != "repo/a" {
		t.Errorf("a file of the folder: %q %v", data, err)
	}
	if err := h.s.Drop(own.ID, h.root); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("a second Drop: %v", err)
	}
}

func TestAnEntryWithoutItsFolderMakesNothing(t *testing.T) {
	h := newHome(t)
	f := h.keep(Folder{Path: "far/away", By: &Holder{DeviceID: "dev_2", Name: "My PC"}})
	if _, err := os.Stat(h.abs("far")); !os.IsNotExist(err) {
		t.Errorf("a folder was made: %v", err)
	}
	if err := h.s.Drop(f.ID, h.root); err != nil {
		t.Error(err)
	}
}

func TestPrivate(t *testing.T) {
	h := newHome(t, "had/a", "never/a", "maybe/a", "open/a")
	had := h.keep(Folder{Path: "had", HubPath: "had", Since: 100})
	never := h.keep(Folder{Path: "never"})
	h.keep(Folder{Path: "maybe", HubPath: "maybe", Since: 100, State: contract.KeepStopping})
	work := func(rel string, at int64) []contract.KeptWork {
		return []contract.KeptWork{{SpaceID: space, Root: h.root, Rel: "open", At: 999}, {SpaceID: space, Root: h.root, Rel: rel, At: at}}
	}
	for _, c := range []struct {
		session, rel string
		at           int64
		want         bool
		in           string // the entry that has it after
	}{
		{"before", "had", 99, false, ""},
		{"since", "had", 100, true, had.ID},
		{"always", "never/a", 1, true, never.ID},
		{"unsure", "maybe", 1, true, ""},
		{"free", "open", 500, false, ""},
	} {
		if got := h.s.Private(c.session, work(c.rel, c.at)); got != c.want {
			t.Errorf("%s: %v, want %v", c.session, got, c.want)
		}
		in := ""
		for _, f := range h.s.List() {
			if strings.Contains(strings.Join(f.Sessions, " "), c.session) {
				in = f.ID
			}
		}
		if in != c.in {
			t.Errorf("%s is written down in %q, want %q", c.session, in, c.in)
		}
	}
	h.open()
	if !h.s.Private("since", nil) {
		t.Error("a session that left the folder is no longer private")
	}
}

func TestAStoreInALayoutStaysEqual(t *testing.T) {
	h := newHome(t)
	a := []contract.LocalSpace{{SpaceID: space, Path: h.root, Kept: h.s}}
	h.keep(Folder{Path: "personal"})
	b := []contract.LocalSpace{{SpaceID: space, Path: h.root, Kept: h.s}}
	if !reflect.DeepEqual(a, b) {
		t.Error("one store is not equal to itself: the runner would start its sync again and again")
	}
	if (contract.LocalSpace{}).Outside("x") || (contract.PathProfile{}).Outside(space, "x") || (contract.LocalSpace{}).Look()("x", true) != "" {
		t.Error("without a store something is kept")
	}
}

func (h *home) found(dirs ...string) {
	h.t.Helper()
	if _, err := h.s.Found(space, h.root, dirs); err != nil {
		h.t.Fatal(err)
	}
}

// paths are the entries as "path state by", in their order.
func (h *home) paths() (out []string) {
	for _, f := range h.s.List() {
		by := ""
		if f.By != nil {
			by = " " + f.By.DeviceID
		}
		out = append(out, f.Path+" "+string(f.State)+by)
	}
	return out
}

func (h *home) listed(want ...string) {
	h.t.Helper()
	if got := h.paths(); !reflect.DeepEqual(got, want) {
		h.t.Fatalf("the list is %q, not %q", got, want)
	}
}

func TestFoundMovesAnEntryAndKnowsACopy(t *testing.T) {
	h := newHome(t, "a/.git/HEAD", "b/x")
	f := h.keep(Folder{SpaceID: space, Path: "a", HubPath: "a", Since: 5, State: contract.KeepKept})
	h.move("a", "new")
	h.found("new")
	h.listed("new kept")
	if got := h.s.List()[0]; got.HubPath != "a" || got.Since != 5 || got.ID != f.ID {
		t.Fatalf("the entry lost what it knew: %+v", got)
	}
	mark, err := os.ReadFile(h.abs("new/.git/" + GitMark))
	if err != nil {
		t.Fatal(err)
	}
	h.write("copy/.git/"+GitMark, string(mark))
	h.found("copy", "new")
	h.listed("new kept", "copy kept")
	c := h.s.List()[1]
	now, _ := os.ReadFile(h.abs("copy/.git/" + GitMark))
	if c.ID == f.ID || c.HubPath != "" || c.Since != 0 || strings.TrimSpace(string(now)) != c.ID {
		t.Fatalf("the copy is not an entry of its own: %+v, mark %q", c, now)
	}
	h.found("copy", "new")
	h.listed("new kept", "copy kept")
}

func TestACopyOfAnotherComputersFolderEndsWithIt(t *testing.T) {
	h := newHome(t, "a/x")
	f := h.keep(Folder{SpaceID: space, Path: "a", HubPath: "a", State: contract.KeepKept, By: &Holder{DeviceID: "dev_x", Name: "PC"}})
	h.write("copy/"+MarkID, f.ID+"\ndev_x\n")
	h.found("a", "copy")
	h.listed("a kept dev_x", "copy kept dev_x")
	if h.s.List()[1].ID != f.ID {
		t.Fatal("the copy does not end with the row of the first one")
	}
	if err := h.s.Drop(f.ID, h.root, "copy"); err != nil {
		t.Fatal(err)
	}
	h.listed("a kept dev_x")
	if _, ok := h.s.At(space, h.root, "copy"); ok {
		t.Fatal("the copy is still kept")
	}
	if _, ok := h.s.At(space, h.root, "a"); !ok {
		t.Fatal("the first one is not kept any more")
	}
}

// "Sync again" is said for one folder. A copy of it that is seen only while it goes back stays here.
func TestACopyOfAFolderThatGoesBack(t *testing.T) {
	h := newHome(t, "a/x")
	f := h.keep(Folder{SpaceID: space, Path: "a", HubPath: "a", State: contract.KeepKept})
	h.write("copy/"+MarkID, f.ID+"\n")
	if _, err := h.s.Change(f.ID, "a", func(f *Folder) { f.By = &Holder{DeviceID: "dev_me"} }); err != nil {
		t.Fatal(err)
	}
	h.found("copy")
	h.listed("a kept dev_me", "copy kept")
	if h.s.List()[1].ID == f.ID {
		t.Fatal("the copy ends with the folder that goes back")
	}
	if err := h.s.Drop(f.ID, h.root, "a"); err != nil {
		t.Fatal(err)
	}
	h.listed("copy kept")
	if _, ok := h.s.At(space, h.root, "copy/x"); !ok {
		t.Fatal("the copy is not kept any more")
	}
}

func TestALostMarkIsWrittenAgain(t *testing.T) {
	h := newHome(t, "a/.git/HEAD")
	f := h.keep(Folder{SpaceID: space, Path: "a", State: contract.KeepKept})
	if err := os.RemoveAll(h.abs("a/.git")); err != nil {
		t.Fatal(err)
	}
	h.write("a/.git/HEAD", "new")
	if wait, err := h.s.Found(space, h.root, []string{"a"}); err != nil || len(wait) != 1 {
		t.Fatalf("a folder that a program may be deleting got its mark at once: %q, %v", wait, err)
	}
	for _, p := range []string{"a", "a/.git"} {
		if err := os.Chtimes(h.abs(p), time.Time{}, time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	h.found("a")
	if data, _ := os.ReadFile(h.abs("a/.git/" + GitMark)); strings.TrimSpace(string(data)) != f.ID {
		t.Fatalf("the mark says %q", data)
	}
}

// The mark of a folder without .git is a folder itself: rm -rf takes the id out of it first. A mark that is written into it then
// keeps the folder from going.
func TestAMarkThatIsHalfGone(t *testing.T) {
	h := newHome(t, "a/x")
	f := h.keep(Folder{SpaceID: space, Path: "a", State: contract.KeepKept})
	if err := os.Remove(h.abs("a/" + MarkID)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(h.abs("a"), time.Time{}, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	wait, err := h.s.Found(space, h.root, []string{"a"})
	if _, there := os.Lstat(h.abs("a/" + MarkID)); err != nil || len(wait) != 1 || there == nil {
		t.Fatalf("a folder that a program may be deleting got its mark at once: %q, %v", wait, err)
	}
	if st, ok := h.s.At(space, h.root, "a/x"); !ok || st.ID != f.ID {
		t.Fatalf("it is not kept meanwhile: %+v", st)
	}
	if err := os.Chtimes(h.abs("a/"+Mark), time.Time{}, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	h.found("a")
	if data, _ := os.ReadFile(h.abs("a/" + MarkID)); strings.TrimSpace(string(data)) != f.ID {
		t.Fatalf("the mark says %q", data)
	}
}

func TestALostListIsMadeAgainFromTheMarks(t *testing.T) {
	h := newHome(t, "a/.git/HEAD", "in/b/x", "free/.git/HEAD")
	h.keep(Folder{SpaceID: space, Path: "a", HubPath: "a", State: contract.KeepKept})
	h.keep(Folder{SpaceID: space, Path: "in/b", State: contract.KeepKept, By: &Holder{DeviceID: "dev_x"}})
	if err := os.Remove(filepath.Join(h.dir, FileName)); err != nil {
		t.Fatal(err)
	}
	h.open()
	if err := h.s.Find([]contract.LocalSpace{{SpaceID: space, Path: h.root}}); err != nil {
		t.Fatal(err)
	}
	h.listed("a kept", "in/b kept dev_x")
	h.open()
	if h.s.Lost() {
		t.Fatal("the list was not written")
	}
	h.listed("a kept", "in/b kept dev_x")
}

// A mark that is not what Lunafold writes keeps its folder too, and nothing is written through a link.
func TestAStrangeMarkKeeps(t *testing.T) {
	for name, make := range map[string]func(h *home, mark string) error{
		"link": func(h *home, mark string) error { return os.Symlink(h.abs("free.txt"), mark) },
		"dir":  func(h *home, mark string) error { return os.Mkdir(mark, 0o700) },
		"big":  func(h *home, mark string) error { return os.WriteFile(mark, make1MB(), 0o600) },
		"unread": func(h *home, mark string) error {
			return os.WriteFile(mark, []byte("kep_x\n"), 0)
		},
	} {
		for _, at := range []string{Mark, MarkID} {
			t.Run(name+" "+at, func(t *testing.T) {
				h := newHome(t, "a/x", "free.txt")
				if at == MarkID {
					if err := os.Mkdir(h.abs("a/"+Mark), 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if err := make(h, h.abs("a/"+at)); err != nil {
					t.Skip(err)
				}
				if h.s.Look(space, h.root)("a", true) != contract.KeepKept {
					t.Fatal("the folder is not kept")
				}
				h.found("a")
				h.found("a")
				if len(h.s.List()) != 1 || h.s.List()[0].ID == "" {
					t.Fatalf("no entry was made, or two: %+v", h.s.List())
				}
				if data, _ := os.ReadFile(h.abs("free.txt")); string(data) != "free.txt" {
					t.Fatalf("the mark was written through the link: %q", data)
				}
				if err := h.s.Drop(h.s.List()[0].ID, h.root); err != nil || h.s.Outside(space, h.root, "a") {
					t.Fatalf("the mark did not go: %v", err)
				}
			})
		}
	}
}

func make1MB() []byte { return []byte(strings.Repeat("x", 1<<20)) }
