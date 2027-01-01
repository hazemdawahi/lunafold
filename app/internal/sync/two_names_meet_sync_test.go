package sync

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The new spelling of a name comes to Beta while the delete of the old one is not there yet: an honest hub whose list Beta reads in pages while Alpha gives
// the file its new name in between, or a hub that hides the delete for a while. On a disk that folds names the file there was taken for both. The next look
// missed one of them, and its delete went up: then the text was gone everywhere. Nobody deleted anything here, so in the end both have the text
// under the new name (state.md §5.3, D-1766).
func TestANewSpellingBeforeTheOldOneGoes(t *testing.T) {
	onOnePlace(t)
	const pages, feed, index = "honest, renamed between two pages", "the delete is hidden in the feed", "the delete is hidden in the list"
	for _, what := range []string{"a file", "an edited file", "a folder", "a folder that gets a new file", "a folder in a folder", "a repository", "a branch"} {
		for _, hub := range []string{pages, feed, index} {
			t.Run(what+"/"+hub, func(t *testing.T) {
				old, now := "work/Notes", "work/notes" // "N" stands before "a" in a list, and "n" after it
				files := map[string]string{}
				for i := range 40 {
					files[fmt.Sprintf("work/a%02d.txt", i)] = "beside"
				}
				want := map[string]string{}
				switch what {
				case "a file", "an edited file":
					old, now = old+".txt", now+".txt"
					files[old] = "one"
					want[now] = "one"
				default:
					files[old+"/one.txt"], files[old+"/Deep/two.txt"] = "one", "two"
					want[now+"/one.txt"], want[now+"/Deep/two.txt"] = "one", "two"
				}
				c, a, b := two(t, files)
				tip := ""
				if what == "a repository" || what == "a branch" {
					needsGit(t)
					c.gitAuth = a.st.id
					a.gitIn(old, "init", "-q", "-b", "main")
					tip = a.commitIn(old, "base")
					if what == "a branch" {
						now = old // the folder keeps its name
						want = map[string]string{old + "/one.txt": "one"}
						a.gitIn(old, "branch", "Fix")
						for i := range 40 {
							a.gitIn(old, "branch", fmt.Sprintf("a%02d", i))
						}
					}
					(&repo{t: t, c: c, devs: []*device{a, b}}).settle()
				}
				before := c.remotePaths("")
				give := func() {
					switch what {
					case "a branch":
						a.gitIn(old, "branch", "-M", "Fix", "fix")
					case "a folder in a folder":
						a.rename("work/Notes/Deep", "work/Notes/deep")
						a.rename(old, now)
						delete(want, now+"/Deep/two.txt")
						want[now+"/deep/two.txt"] = "two"
					default:
						a.rename(old, now)
					}
					switch what {
					case "an edited file":
						want[now] = "another text"
						a.write(now, want[now])
					case "a folder that gets a new file":
						want[now+"/new.txt"] = "new"
						a.write(now+"/new.txt", "new")
					}
					a.flush()
				}
				goes := func(p string) bool { // it has another name afterwards
					return what == "a branch" && strings.HasSuffix(p, "/Fix") || what != "a branch" && isUnder(p, old)
				}
				if hub == pages {
					last := 0
					for i, p := range before {
						if goes(p) {
							last = i
						}
					}
					start, done := b.st.indexCalls(), false
					b.hook(func(st *testStorage) {
						st.pages = 4
						st.onAsk = func() error {
							if !done && b.st.indexCalls()-start == last/4+2 { // the page after the one with the last old name
								done = true
								give()
							}
							return nil
						}
					})
					b.relists()
					b.hook(func(st *testStorage) { st.pages, st.onAsk = 0, nil })
					if !done {
						t.Fatalf("the list had only %d pages", b.st.indexCalls()-start)
					}
				} else {
					was := map[string]shown{}
					for _, p := range before {
						if goes(p) {
							was[p] = c.nowAt(p)
						}
					}
					give()
					b.lie(func(l *lies) { maps.Copy(l.instead, was) })
					if b.apply(); hub == index {
						b.relists()
					}
					b.flush()
					b.rescan()
					b.flush()
					b.truth()
					b.relists()
				}
				if waits, err := untilCalm(t, b, a); len(waits) > 0 || err != nil {
					t.Errorf("something waits at rest: %q, %v", waits, err)
				}
				for _, d := range []*device{a, b} {
					for p, text := range want {
						if got, _ := d.read(p); got != text {
							t.Errorf("%s has %q at %s, want %q; kept away: %v", d.name, got, p, text, d.keptTexts())
						}
						if got := d.spelled(p); got != p {
							t.Errorf("%s calls it %q, want %q", d.name, got, p)
						}
					}
					if tip != "" {
						branch := "refs/heads/main"
						if what == "a branch" {
							branch = "refs/heads/fix"
							if names := d.names(old + "/.git/refs/heads"); slices.Contains(names, "Fix") {
								t.Errorf("%s has the branches %q", d.name, names)
							}
						}
						if got, err := d.tryGit(now, "rev-parse", branch); err != nil || got != tip {
							t.Errorf("%s: %s is %q (%v), want %s", d.name, branch, got, err, tip)
						}
						d.gitIn(now, "fsck", "--strict")
					}
					if w := d.warnings(contract.WarnUnsafePath); len(w) > 0 {
						t.Errorf("%s still names %+v", d.name, w)
					}
				}
				same(t, "", a, b)
				if del := b.askedDeletes(); len(del) > 0 {
					t.Errorf("Beta deleted %q", del)
				}
			})
		}
	}
}

// A new computer takes its first copy, whose list has pages, and Alpha gives a file other capitals between two of them.
func TestAFirstCopyWhileANameChanges(t *testing.T) {
	onOnePlace(t)
	for _, edited := range []bool{false, true} {
		t.Run(fmt.Sprintf("edited=%v", edited), func(t *testing.T) {
			files := map[string]string{"work/Notes.txt": "one"}
			for i := range 40 {
				files[fmt.Sprintf("work/a%02d.txt", i)] = "beside"
			}
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
			a.flush()
			want, done := "one", false
			b := c.device("Beta", contract.DeviceLaptop, func(cfg *deviceConfig) {
				cfg.storage = func(d *device, s contract.Storage) contract.Storage {
					d.hook(func(st *testStorage) {
						st.pages = 4
						st.onAsk = func() error {
							if !done && d.st.indexCalls() == 2 {
								done = true
								a.rename("work/Notes.txt", "work/notes.txt")
								if edited {
									want = "another text"
									a.write("work/notes.txt", want)
								}
								a.flush()
							}
							return nil
						}
					})
					return s
				}
			})
			if waits, err := untilCalm(t, b, a); !done || len(waits) > 0 || err != nil {
				t.Errorf("renamed %v, and at rest waits %q, %v", done, waits, err)
			}
			for _, d := range []*device{a, b} {
				if got, _ := d.read("work/notes.txt"); got != want || d.spelled("work/notes.txt") != "work/notes.txt" {
					t.Errorf("%s has %q as %q, want %q", d.name, got, d.spelled("work/notes.txt"), want)
				}
			}
			same(t, "", a, b)
			if del := b.askedDeletes(); len(del) > 0 {
				t.Errorf("Beta deleted %q", del)
			}
		})
	}
}

// However a file came to count under two names here, the one that the disk does not have is never sent as a delete.
func TestTwoNamesOfOneFileAreNoDelete(t *testing.T) {
	onOnePlace(t)
	c, a, b := two(t, map[string]string{"work/Notes.txt": "one", "work/other.txt": "other"})
	was := c.nowAt("work/Notes.txt")
	a.rename("work/Notes.txt", "work/notes.txt")
	a.flush()
	en := c.mustEntry("work/notes.txt")
	b.lie(func(l *lies) { l.instead["work/Notes.txt"] = was })
	b.inEngine(func(e *engine) {
		e.recordEntry("work/notes.txt", &en, e.recs["work/Notes.txt"].Local, "work/Notes.txt")
	})
	b.flush()
	b.rescan()
	b.flush()
	if del := b.askedDeletes(); len(del) > 0 {
		t.Errorf("Beta deleted %q", del)
	}
	b.truth()
	b.relists()
	if waits, err := untilCalm(t, b, a); len(waits) > 0 || err != nil {
		t.Errorf("something waits at rest: %q, %v", waits, err)
	}
	for _, d := range []*device{a, b} {
		if got, _ := d.read("work/notes.txt"); got != "one" || d.spelled("work/notes.txt") != "work/notes.txt" {
			t.Errorf("%s has %q as %q", d.name, got, d.spelled("work/notes.txt"))
		}
	}
	same(t, "", a, b)
}
