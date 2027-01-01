package sync

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Capitals that change on one computer while the other one works, commits, or gives the same name other capitals itself (D-1565 to D-1567).

// twoWork is a folder with a file and the repository proj below it, on a computer and on another one.
type twoWork struct {
	*repo
	a, b       *device
	texts, ids []string // both have these files, and these commits on a branch or a tag of the one repository
}

func newTwoWork(t *testing.T, folder string) *twoWork {
	t.Helper()
	needsGit(t)
	t.Parallel()
	c := newCluster(t)
	c.gitAuth = "dev_mac"
	w := &twoWork{a: c.device("Mac", contract.DeviceLaptop), b: c.device("Other", contract.DeviceLaptop), texts: []string{"notes\n"}}
	w.repo = &repo{t: t, c: c, devs: []*device{w.a, w.b}}
	w.a.write(folder+"/notes.txt", "notes\n")
	w.a.write(folder+"/proj/.gitignore", "build/\n")
	w.a.gitIn(folder+"/proj", "init", "-q", "-b", "main")
	w.ids = []string{w.a.commitIn(folder+"/proj", "base")}
	w.a.gitIn(folder+"/proj", "branch", "fix/a")
	w.settle()
	w.b.write(folder+"/proj/build/out.bin", "made here")
	w.settle()
	return w
}

// repos are the folders of d with a repository.
func (d *device) repos() (out []string) {
	_ = filepath.WalkDir(d.root, func(p string, e fs.DirEntry, _ error) error {
		if e != nil && e.IsDir() && e.Name() == ".git" {
			rel, _ := filepath.Rel(d.root, filepath.Dir(p))
			out = append(out, filepath.ToSlash(rel))
			return fs.SkipDir
		}
		return nil
	})
	return out
}

// whole fails unless, when all is at rest, both have all of texts, one repository with all of ids, and the same names. What never syncs is
// still on Other.
func (w *twoWork) whole() {
	w.t.Helper()
	w.settle()
	has(w.t, "", w.texts, w.devs...)
	has(w.t, "", []string{"made here"}, w.b)
	for p, text := range w.b.files("") {
		if text == "made here" {
			w.b.remove(p)
		}
	}
	same(w.t, "", w.devs...)
	for _, d := range w.devs {
		at := d.repos()
		if len(at) != 1 {
			w.t.Errorf("%s has the repositories %q", d.name, at)
			continue
		}
		refs, all := d.gitIn(at[0], "for-each-ref", "--format=%(refname) %(objectname)"), d.gitIn(at[0], "rev-list", "--all")
		for _, id := range w.ids {
			if !strings.Contains(all, id) {
				w.t.Errorf("%s: no ref leads to %s:\n%s", d.name, id, refs)
			}
		}
		if out, err := d.tryGit(at[0], "-c", "core.commitGraph=false", "fsck", "--strict", "--no-dangling"); err != nil {
			w.t.Errorf("%s: the repository is not whole: %v\n%s", d.name, err, out)
		}
	}
	if w.t.Failed() {
		for _, d := range w.devs {
			w.t.Logf("%s has %v and says %+v", d.name, d.files(""), d.report().Warnings)
		}
	}
}

// Both give one folder other capitals while neither knows of the other. What Other made in another folder has nothing to do with it, and
// goes up too.
func TestBothGiveAFolderOtherCapitals(t *testing.T) {
	onOnePlace(t)
	for _, tc := range []struct{ from, to, too string }{{"work", "Work", "WORK"}, {"work/proj", "work/Proj", "work/PROJ"}} {
		for _, first := range []string{"Mac", "Other"} {
			t.Run(tc.from+", "+first+" is first", func(t *testing.T) {
				w := newTwoWork(t, "work")
				w.b.stop()
				w.a.rename(tc.from, tc.to)
				w.b.rename(tc.from, tc.too)
				w.b.write("else/other.txt", "else\n")
				w.texts = append(w.texts, "else\n")
				if first == "Mac" {
					w.a.flush()
					w.b.start()
				} else {
					w.b.start()
					w.b.flush()
				}
				w.whole()
			})
		}
	}
}

// Other commits, or saves, and that is in the hub before the new capitals come from the computer that knows nothing of it.
func TestACommitBeforeTheFolderGetsOtherCapitals(t *testing.T) {
	onOnePlace(t)
	for _, tc := range []struct{ from, to string }{{"work", "Work"}, {"work/proj", "work/Proj"}} {
		for _, packed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, packed %v", tc.from, packed), func(t *testing.T) {
				w := newTwoWork(t, "work")
				w.a.stop()
				w.ids = append(w.ids, w.b.commitIn("work/proj", "mine"))
				w.texts = append(w.texts, "mine\n")
				if packed {
					w.b.gitIn("work/proj", "gc", "-q", "--prune=now")
				}
				w.b.flush()
				w.a.rename(tc.from, tc.to)
				w.a.start()
				w.whole()
				for _, d := range w.devs { // what git packed is new in the old folder, which is not empty then and keeps its name
					got := slices.DeleteFunc(d.names(parentOf(tc.from)), func(n string) bool { return !strings.HasPrefix(strings.ToLower(n), baseOf(tc.from)) })
					if len(got) != 1 || got[0] != baseOf(tc.to) && !(packed && got[0] == baseOf(tc.from)) {
						t.Errorf("%s has %q", d.name, got)
					}
				}
			})
		}
	}
}

// A project with a submodule and a linked worktree gets other capitals, and Other commits in the worktree meanwhile.
func TestAProjectWithAWorktreeGetsOtherCapitals(t *testing.T) {
	onOnePlace(t)
	for _, in := range []string{"wt", "proj", "proj/lib/sub"} {
		t.Run("a commit in "+in, func(t *testing.T) {
			t.Parallel()
			r := newSubRepo(t, contract.DeviceLaptop, "Mac", "proj/lib/sub", true)
			a, b := r.devs[0], r.devs[1]
			a.stop()
			id := b.commitIn(in, "mine")
			b.flush()
			a.rename("proj", "Proj")
			a.start()
			r.settle()
			same(t, "", a, b)
			r.keptIn(in, map[string]string{"Other": id})
			for _, d := range r.devs {
				if got := d.names(""); !slices.Equal(got, []string{"Proj", "wt"}) {
					t.Errorf("%s has %q", d.name, got)
				}
				for _, at := range []string{"proj", "wt", "proj/lib/sub", "wt/lib/sub"} {
					d.gitIn(at, "--no-optional-locks", "status")
				}
			}
		})
	}
}

// Letters that a Mac takes for one while the rule of the space keeps them apart. The new folder is the place of the old one, which is still
// there for what never syncs.
func TestCapitalsThatOnlyADiskKnows(t *testing.T) {
	for _, tc := range []struct{ from, to string }{{"stra\u00dfe", "STRASSE"}, {"\u03bf\u03b4\u03bf\u03c2", "\u039f\u0394\u039f\u03a3"},
		{"\ufb01n", "FIN"}, {"ma\u017fs", "mass"}} {
		t.Run(fmt.Sprintf("%+q to %+q", tc.from, tc.to), func(t *testing.T) {
			w := newTwoWork(t, tc.from)
			w.a.rename(tc.from, tc.to)
			w.whole()
		})
	}
}

// A branch has other capitals on each computer. No git on such a disk can have both, and no branch is renamed (D-1621): each commit gets a
// branch on the other computer, and the status names the one that waits.
func TestABranchInOtherCapitalsOnEachComputer(t *testing.T) {
	onOnePlace(t)
	for _, tc := range []struct {
		name string
		do   func(w *twoWork)
	}{
		{"both make it", func(w *twoWork) {
			for i, d := range w.devs {
				d.gitIn("work/proj", "switch", "-q", "-c", []string{"New", "new"}[i])
				w.ids = append(w.ids, d.commitIn("work/proj", "of"+d.name))
				d.gitIn("work/proj", "switch", "-q", "main")
			}
		}},
		{"both make a folder of them", func(w *twoWork) {
			for i, d := range w.devs {
				d.gitIn("work/proj", "switch", "-q", "-c", []string{"New/x", "new/x"}[i])
				w.ids = append(w.ids, d.commitIn("work/proj", "of"+d.name))
				d.gitIn("work/proj", "switch", "-q", "main")
			}
		}},
		{"one renames it and both commit", func(w *twoWork) {
			w.b.gitIn("work/proj", "branch", "-M", "main", "Main")
			for _, d := range w.devs {
				w.ids = append(w.ids, d.commitIn("work/proj", "of"+d.name))
			}
		}},
		{"one renames it and commits, the other one packs", func(w *twoWork) {
			w.b.gitIn("work/proj", "branch", "-M", "main", "Main")
			w.ids = append(w.ids, w.b.commitIn("work/proj", "ofOther"))
			w.a.gitIn("work/proj", "gc", "-q", "--prune=now")
		}},
		{"both rename it, and one commits", func(w *twoWork) {
			w.a.gitIn("work/proj", "branch", "-M", "main", "MAIN")
			w.b.gitIn("work/proj", "branch", "-M", "main", "Main")
			w.ids = append(w.ids, w.b.commitIn("work/proj", "ofOther"))
		}},
	} {
		for first, order := range []string{"Mac", "Other"} {
			t.Run(tc.name+", "+order+" is first", func(t *testing.T) {
				w := newTwoWork(t, "work")
				w.b.stop()
				tc.do(w)
				if first == 0 {
					w.a.flush()
					w.b.start()
				} else {
					w.b.start()
					w.b.flush()
				}
				w.settle()
				if tc.name == "both make it" { // and the work on it goes on
					for i, d := range w.devs {
						d.gitIn("work/proj", "switch", "-q", []string{"New", "new"}[i])
						w.ids = append(w.ids, d.commitIn("work/proj", "more"+d.name))
						d.gitIn("work/proj", "switch", "-q", "main")
					}
				}
				w.whole()
			})
		}
	}
}

// One computer gives branches other capitals while the other one packs its refs: the packed-refs there names the old ones, and goes up.
func TestPackedRefsBesideOtherCapitals(t *testing.T) {
	onOnePlace(t)
	w := newTwoWork(t, "work")
	w.b.stop()
	w.a.gitIn("work/proj", "branch", "-M", "main", "MAIN")
	w.a.gitIn("work/proj", "branch", "-M", "fix/a", "Fix/a")
	w.b.gitIn("work/proj", "pack-refs", "--all")
	w.a.flush()
	w.b.start()
	w.b.apply()
	w.whole()
}

// The hub goes away, or the disk is full, just when the other computer takes over the new capitals of its open branch. The old file is not
// taken away before the new one is there: git goes on with its history in between.
func TestTheOldCapitalsStayUntilTheNewOnesAreHere(t *testing.T) {
	needsGit(t)
	for _, then := range []string{"nothing more", "a restart", "a commit there"} {
		t.Run(then, func(t *testing.T) {
			if then == "a commit there" {
				onOnePlace(t) // elsewhere that commit is on a second branch, which waits (D-1621)
			}
			t.Parallel()
			c := newCluster(t)
			c.gitAuth = "dev_mac"
			a, b := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)
			r := &repo{t: t, c: c, devs: []*device{a, b}}
			a.gitIn("", "init", "-q", "-b", "main")
			a.commitIn(".", "base")
			a.gitIn("", "switch", "-q", "-c", "fix")
			id := a.commitIn(".", "fix")
			r.settle()
			a.gitIn("", "branch", "-M", "fix", "Fix")
			a.flush()

			b.onGetBlob(func(string) error { return routerDown() })
			away := func(do func(ctx context.Context) error) {
				ctx, end := context.WithTimeout(context.Background(), 5*time.Second)
				defer end()
				if err := do(ctx); err == nil {
					t.Error("the hub answers")
				}
				if got := b.gitIn("", "rev-list", "HEAD"); !strings.Contains(got, id) {
					t.Errorf("the open branch of the other computer has the commits %q", strings.Fields(got))
				}
			}
			away(func(ctx context.Context) error { _, err := b.s.Apply(ctx, testNS); return err })
			switch then {
			case "a restart":
				b.restart()
				away(func(ctx context.Context) error { _, err := b.s.Apply(ctx, testNS); return err })
			case "a commit there":
				id = b.commitIn(".", "mine")
			}
			b.onGetBlob(nil)
			r.settle()
			r.named(id)
			for _, d := range r.devs {
				if n := d.gitIn("", "rev-list", "--count", "HEAD"); then == "a commit there" && n != "3" {
					t.Errorf("%s: the open branch has %s commits", d.name, n)
				}
			}
		})
	}
}

// Two new files for one place on this disk come in one answer, each with the text that the other one had, after the folder was deleted here. They
// are written one after the other: written at the same time, the second one meets a text that is there since a moment ago, takes it for its own
// old one, and writes over it.
func TestTwoNewFilesInOnePlace(t *testing.T) {
	const n = 6
	files := func(upper, lower string) map[string]string {
		out := map[string]string{}
		for i := range n {
			out[fmt.Sprintf("Lib%d/a.md", i)], out[fmt.Sprintf("lib%d/a.md", i)] = fmt.Sprintf("%s %d", upper, i), fmt.Sprintf("%s %d", lower, i)
		}
		return out
	}
	for try := range 20 { // the two meet in some of them
		order := []string{"af", "fa"}[try%2]
		t.Run(fmt.Sprint(order, try), func(t *testing.T) {
			t.Parallel()
			w := newTwins(t, "there.txt")
			w.put(files("one", "two"))
			w.settle("a")
			now := files("two", "one")
			for i := range n {
				w.d.remove(fmt.Sprintf("Lib%d", i))
			}
			w.put(now)
			w.settle(order)
			w.holds(slices.Collect(maps.Values(now))...)
			here, missing := w.d.files(""), w.d.notHere("")
			for i := range n {
				one, other := fmt.Sprintf("Lib%d/a.md", i), fmt.Sprintf("lib%d/a.md", i)
				if here[one] == "" {
					one, other = other, one
				}
				if here[one] != now[one] || here[other] != "" || !slices.ContainsFunc(missing, func(s string) bool { return strings.HasPrefix(s, parentOf(other)) }) {
					t.Errorf("the disk has %q at %s and %q at %s, and names %q as missing", here[one], one, here[other], other, missing)
					break
				}
			}
		})
	}
}

// onOnePlace skips a test of names that only a disk without capitals takes for one.
func onOnePlace(t *testing.T) {
	t.Helper()
	if !diskOpens(t, "a", "A") {
		t.Skipf("the disk of this %s keeps the two names apart", runtime.GOOS)
	}
}
