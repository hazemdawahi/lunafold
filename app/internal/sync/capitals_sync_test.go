package sync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Names that differ in capitals alone. A Mac and a Windows PC take the two for one place, Linux keeps them apart: each test runs on all.

// soSays are what git says about the repository dir on d.
func soSays(d *device, dir string, asked ...string) map[string]string {
	d.t.Helper()
	out := map[string]string{}
	for _, what := range asked {
		out[what] = d.gitIn(dir, strings.Fields(what)...)
	}
	return out
}

// A folder above a repository, or that of the repository, gets other capitals on one computer. The other one took over the files under
// the new name first and then deleted the old one, which was the same place: every branch was gone, and a moment later it was gone on
// each device (D-1565).
func TestARepositoryGetsOtherCapitals(t *testing.T) {
	needsGit(t)
	asked := []string{"rev-parse main", "rev-parse feature/fix", "rev-parse v1", "--no-optional-locks status --porcelain", "stash list", "symbolic-ref HEAD"}
	for _, tc := range []struct{ from, to, repo string }{{"work", "Work", "Work/proj"}, {"work/proj", "work/Proj", "work/Proj"}} {
		for _, how := range []string{"at once", "one commit after the other", "one commit after the other, with a look at the disk"} {
			t.Run(tc.to+", "+how, func(t *testing.T) {
				t.Parallel()
				c := newCluster(t)
				c.gitAuth = "dev_mac"
				a, b := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)
				r := &repo{t: t, c: c, devs: []*device{a, b}}
				a.write("work/notes.txt", "notes\n")
				a.write("work/proj/.gitignore", "build/\n")
				a.gitIn("work/proj", "init", "-q", "-b", "main")
				a.commitIn("work/proj", "base")
				a.gitIn("work/proj", "branch", "feature/fix")
				a.gitIn("work/proj", "tag", "v1")
				a.write("work/proj/base.txt", "put aside\n")
				a.gitIn("work/proj", "stash")
				a.write("work/proj/new.txt", "staged\n")
				a.gitIn("work/proj", "add", "new.txt")
				r.settle()
				b.write("work/proj/build/out.bin", "made here")
				r.settle()
				want := soSays(b, "work/proj", asked...)

				if how != "at once" {
					a.st.mu.Lock()
					a.st.onCommitted = func(contract.CommitRequest, contract.CommitResult) {
						if b.apply(); strings.Contains(how, "look") {
							b.rescan()
						}
					}
					a.st.mu.Unlock()
				}
				if err := renameDir(a.abs(tc.from), a.abs(tc.to)); err != nil {
					t.Fatal(err)
				}
				a.flush()
				a.st.mu.Lock()
				a.st.onCommitted = nil
				a.st.mu.Unlock()
				r.settle()

				// What never syncs goes along on a disk that knows no capitals. Linux has two folders then: the old one is kept beside
				// the new one under another name, as each second spelling in such a space (state.md §5.3).
				kept, goes := tc.repo+"/build/out.bin", tc.repo+"/build"
				if !diskOpens(t, "a", "A") {
					_ = filepath.WalkDir(b.root, func(p string, e os.DirEntry, _ error) error {
						if e != nil && e.Name() == "out.bin" {
							kept = filepath.ToSlash(strings.TrimPrefix(p, b.root+string(filepath.Separator)))
						}
						return nil
					})
					goes = strings.TrimSuffix(kept, strings.TrimPrefix("work/proj", tc.from)+"/build/out.bin")
				}
				b.mustRead(kept, "made here")
				b.remove(goes)
				r.settle()
				same(t, "", a, b)
				for _, d := range r.devs {
					if got := d.names(parentOf(tc.to)); !slices.Contains(got, baseOf(tc.to)) || slices.Contains(got, baseOf(tc.from)) {
						t.Errorf("%s: the folder holds %q", d.name, got)
					}
					for what, says := range soSays(d, tc.repo, asked...) {
						if says != want[what] {
							t.Errorf("%s: git %s says %q, want %q", d.name, what, says, want[what])
						}
					}
					d.gitIn(tc.repo, "fsck", "--strict")
					if w := d.warnings(contract.WarnUnsafePath); len(w) > 0 {
						t.Errorf("%s: warnings %+v", d.name, w)
					}
				}
				for _, d := range r.devs {
					if del := slices.DeleteFunc(d.askedDeletes(), func(p string) bool { return !isUnder(p, tc.to) }); len(del) > 0 {
						t.Errorf("%s deleted %q", d.name, del)
					}
				}
				for _, p := range c.remotePaths("") {
					if isUnder(p, tc.from) {
						t.Errorf("the space still has %s", p)
					}
				}
			})
		}
	}
}

// git itself gives a branch other capitals in its place there, with or without a commit on it since.
func TestABranchGetsOtherCapitals(t *testing.T) {
	needsGit(t)
	for _, how := range []string{"not the open one", "the open one", "with a new commit"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t)
			c.gitAuth = "dev_mac"
			a, b := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)
			r := &repo{t: t, c: c, devs: []*device{a, b}}
			a.gitIn("", "init", "-q", "-b", "main")
			a.commitIn(".", "base")
			a.gitIn("", "switch", "-q", "-c", "fix")
			id := a.commitIn(".", "fix")
			if how == "not the open one" {
				a.gitIn("", "switch", "-q", "main")
			}
			r.settle()
			a.gitIn("", "branch", "-M", "fix", "Fix")
			if how == "with a new commit" {
				id = a.commitIn(".", "more")
			}
			r.settle()
			for _, d := range r.devs {
				if got, err := d.tryGit("", "rev-parse", "refs/heads/Fix"); err != nil || got != id {
					t.Errorf("%s: Fix is %q (%v), want %s", d.name, got, err, id)
				}
				if got := d.gitIn("", "for-each-ref", "--format=%(refname)"); got != "refs/heads/Fix\nrefs/heads/main" {
					t.Errorf("%s has the branches %q", d.name, got)
				}
				if got := d.gitIn("", "--no-optional-locks", "status", "--porcelain"); got != "" {
					t.Errorf("%s: git status says %q", d.name, got)
				}
				d.gitIn("", "fsck", "--strict")
			}
		})
	}
}

// Another computer deletes a file that has other capitals here since then. The one here is no longer that file, as on a disk that keeps
// the two names apart: it stays, and goes up under its new name.
func TestADeleteOfTheOldCapitals(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.write("src/notes.txt", "notes")
	d.flush()
	if err := renameDir(d.abs("src/notes.txt"), d.abs("src/Notes.txt")); err != nil {
		t.Fatal(err)
	}
	c.commitAs("dev_other", "Other", c.del("src/notes.txt"))
	d.apply()
	d.flush()
	d.mustRead("src/Notes.txt", "notes")
	if got := d.names("src"); !slices.Equal(got, []string{"Notes.txt"}) {
		t.Errorf("the folder holds %q", got)
	}
	if got := c.remotePaths("src/"); !slices.Contains(got, "src/Notes.txt") || slices.Contains(got, "src/notes.txt") {
		t.Errorf("the space has %q", got)
	}
}

// otherName is the disk's own word for a name, and says nothing where that is the one that was asked for.
func TestOtherName(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.write("Src/In/Button.tsx", "button")
	d.write("Src/In/other.txt", "other")
	folds := detectFold(d.root)
	d.onEngine(func(_ context.Context, e *engine) error {
		for p, want := range map[string]string{"Src/In/Button.tsx": "", "Src/In/button.tsx": "Src/In/Button.tsx", "src/in/other.txt": "Src/In/other.txt",
			"Src/in": "Src/In", "Src/In": "", "src": "Src", "Src": "", "none.txt": "", "src/none.txt": ""} {
			if !folds {
				want = ""
			}
			if got, err := e.otherName(p); err != nil || got != want {
				t.Errorf("otherName(%q) = %q (%v), want %q", p, got, err, want)
			}
		}
		return nil
	})
}

// The file of a branch gets the capitals that come only as it was when the sync looked, and not while git has its lock: a commit that git makes in
// that moment would count as the one that was synced.
func TestTheNewCapitalsOfABranchWaitForGit(t *testing.T) {
	fs, _ := openTestRoot(t)
	const from, to = "proj/.git/refs/heads/fix", "proj/.git/refs/heads/Fix"
	write := func(rel, text string) localStat {
		p := filepath.Join(fs.root, filepath.FromSlash(rel))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
		st, err := fs.lstat(rel)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	old := write(from, "one")
	now := write(from, "a newer one")
	if _, err := fs.renameOld(from, to, old); !errors.Is(err, errLocalChanged) {
		t.Errorf("a file that changed: %v", err)
	}
	write(from+".lock", "")
	if _, err := fs.renameOld(from, to, now); lockHeld(err) != from+".lock" {
		t.Errorf("git has its lock: %v", err)
	}
	if err := os.Remove(filepath.Join(fs.root, filepath.FromSlash(from+".lock"))); err != nil {
		t.Fatal(err)
	}
	if st, err := fs.renameOld(from, to, now); err != nil || st.Size != now.Size {
		t.Errorf("it is free: %+v, %v", st, err)
	}
	if got, err := os.ReadDir(filepath.Join(fs.root, "proj", ".git", "refs", "heads")); err != nil || len(got) != 1 || got[0].Name() != "Fix" {
		t.Errorf("the folder holds %v, %v", got, err)
	}
}
