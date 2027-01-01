package sync

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// One file on a disk that folds names never stands in the records under two names (state.md §5.3, D-1766).

// The new spelling of a name comes to Beta while the delete of the old one does not: from a hub that hides it for a while, or from an honest one whose
// list Beta reads in two pages while Alpha gives the file its new name in between. Nobody deleted anything, so the text is in both folders in the end.
func TestANewSpellingComesAndTheDeleteOfTheOldOneDoesNot(t *testing.T) {
	onOnePlace(t)
	const feed, index, pages, again = "the feed hides the delete", "the index hides the delete", "an honest list of two pages", "the index hides it, and Beta starts again"
	for _, folder := range []bool{false, true} {
		old, now := "work/Notes.txt", "work/notes.txt" // "N" stands before "a", and "n" after it
		if folder {
			old, now = "work/Notes", "work/notes"
		}
		file := func(p string) string {
			if folder {
				return p + "/one.txt"
			}
			return p
		}
		for _, hub := range []string{feed, index, pages, again} {
			for _, with := range []string{"the same text", "another text", "a new file beside it"} {
				t.Run(fmt.Sprintf("folder=%v, %s, %s", folder, hub, with), func(t *testing.T) {
					t.Parallel()
					files := map[string]string{file(old): "one"}
					if hub == pages {
						for i := range contract.PageMax + 50 {
							files[fmt.Sprintf("work/a%04d.txt", i)] = "a"
						}
					}
					c, a, b := two(t, files)
					want := map[string]string{file(now): "one"}
					give := func() {
						a.rename(old, now)
						switch with {
						case "another text":
							want[file(now)] = "two"
							a.write(file(now), "two")
						case "a new file beside it":
							beside := parentOf(file(now)) + "/two.txt"
							want[beside] = "two"
							a.write(beside, "two")
						}
						a.flush()
					}
					if hub == pages {
						start, done := b.st.indexCalls(), false
						b.hook(func(st *testStorage) {
							st.onAsk = func() error {
								if !done && b.st.indexCalls()-start == 2 {
									done = true
									give()
								}
								return nil
							}
						})
						b.relists()
						b.hook(func(st *testStorage) { st.onAsk = nil })
						if !done {
							t.Fatal("the list had one page")
						}
					} else {
						was := map[string]shown{old: c.nowAt(old), file(old): c.nowAt(file(old))}
						give()
						b.lie(func(l *lies) { maps.Copy(l.instead, was) })
						if b.apply(); hub != feed {
							b.relists()
						}
						if b.flush(); hub == again {
							b.restart()
							b.flush()
						}
						b.truth()
						b.relists()
					}
					bothHave(t, c, want, a, b)
				})
			}
		}
	}
}

// bothHave has the machines come to rest and fails unless each of them and the hub have want, and nothing of it under another name.
func bothHave(t *testing.T, c *cluster, want map[string]string, a, b *device) {
	t.Helper()
	waits, err := untilCalm(t, b, a)
	for end := time.Now().Add(3 * gitRetry); time.Now().Before(end) && !(a.hasAll(want) && b.hasAll(want)); time.Sleep(100 * time.Millisecond) {
		waits, err = untilCalm(t, b, a) // a delete that a program refused has its next try two seconds later
	}
	if len(waits) > 0 || err != nil {
		t.Errorf("at rest still waiting: %q, %v", waits, err)
	}
	for _, d := range []*device{a, b} {
		if !d.hasAll(want) {
			t.Errorf("%s has %v, want %v among it; kept/files has %v", d.name, d.contents(), want, d.keptTexts())
		}
		if w := d.warnings(contract.WarnUnsafePath); len(w) > 0 {
			t.Errorf("%s still says %v", d.name, w)
		}
	}
	for p := range want {
		if c.nowAt(p).entry == nil {
			t.Errorf("the hub has no %s, but %q", p, c.remotePaths(""))
		}
	}
}

// hasAll reports whether d has each of want with its text, under that very name on its disk.
func (d *device) hasAll(want map[string]string) bool {
	for p, text := range want {
		if d.mustText(p) != text || d.spelled(p) != p {
			return false
		}
	}
	return true
}

// A new computer takes its first copy, whose list has two pages, and Alpha gives a file other capitals between the two. Nobody deleted anything.
func TestAFirstCopyWhileSomebodyGivesOtherCapitals(t *testing.T) {
	onOnePlace(t)
	for _, edited := range []bool{false, true} {
		t.Run(fmt.Sprintf("edited=%v", edited), func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"work/Notes.txt": "one"}
			for i := range contract.PageMax + 50 {
				files[fmt.Sprintf("work/a%04d.txt", i)] = "a"
			}
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
			a.flush()
			want, done := map[string]string{"work/notes.txt": "one"}, false
			b := c.device("Beta", contract.DeviceLaptop, func(cfg *deviceConfig) {
				cfg.storage = func(d *device, s contract.Storage) contract.Storage {
					d.hook(func(st *testStorage) {
						st.onAsk = func() error {
							if !done && d.st.indexCalls() == 2 {
								done = true
								a.rename("work/Notes.txt", "work/notes.txt")
								if edited {
									want["work/notes.txt"] = "two"
									a.write("work/notes.txt", "two")
								}
								a.flush()
							}
							return nil
						}
					})
					return s
				}
			})
			b.apply()
			if !done {
				t.Fatal("the list had one page")
			}
			bothHave(t, c, want, a, b)
		})
	}
}

// The same with a branch: git on no computer loses it, nor a commit on it.
func TestABranchComesUnderAnotherSpellingAndTheDeleteOfTheOldOneDoesNot(t *testing.T) {
	onOnePlace(t)
	const old, now = ".git/refs/heads/Fix", ".git/refs/heads/fix"
	for _, lists := range []bool{false, true} {
		for _, goesOn := range []bool{false, true} {
			t.Run(fmt.Sprintf("in the index too=%v, with a commit=%v", lists, goesOn), func(t *testing.T) {
				r := newRepo(t, "Alpha", "Alpha", "Beta")
				a, b := r.devs[0], r.devs[1]
				a.git("branch", "Fix")
				r.settle()
				was := map[string]shown{old: r.c.nowAt(old)}
				a.rename(old, now)
				id := r.base
				if goesOn {
					id = a.git("commit-tree", "-p", r.base, "-m", "more", r.base+"^{tree}")
					a.git("update-ref", "refs/heads/fix", id)
				}
				a.flush()
				b.lie(func(l *lies) { maps.Copy(l.instead, was) })
				if b.apply(); lists {
					b.relists()
				}
				b.flush()
				b.truth()
				b.relists()
				r.settle()
				for _, d := range r.devs {
					if got := d.git("for-each-ref", "--format=%(objectname) %(refname)", "refs/heads"); !strings.Contains(got, id+" refs/heads/fix") || strings.Contains(got, "Fix") {
						t.Errorf("%s has the branches\n%s\nwant %s at fix", d.name, got, id)
					}
				}
				if r.c.nowAt(now).entry == nil || r.c.nowAt(old).entry != nil {
					t.Errorf("the hub has %q", r.c.remotePaths(".git/refs"))
				}
			})
		}
	}
}

// The same with a database and the rows that are only in its -wal: both halves come, under one name.
func TestADatabaseComesUnderAnotherSpellingAndTheDeleteOfTheOldOneDoesNot(t *testing.T) {
	onOnePlace(t)
	for _, folder := range []bool{false, true} {
		for _, lists := range []bool{false, true} {
			t.Run(fmt.Sprintf("folder=%v, in the index too=%v", folder, lists), func(t *testing.T) {
				t.Parallel()
				c, a, b := two(t, map[string]string{"work/keep.txt": "keep"})
				old, now, renames := "work/Data.db", "work/data.db", [][2]string{{"work/Data.db", "work/data.db"}, {"work/Data.db-wal", "work/data.db-wal"}, {"work/Data.db-shm", "work/data.db-shm"}}
				if folder {
					old, now, renames = "work/Data/app.db", "work/data/app.db", [][2]string{{"work/Data", "work/data"}}
				}
				a.putDB(old, "one", "more")
				a.flush()
				b.apply()
				b.holdsDB(old, "one", "more")
				was := map[string]shown{}
				for _, p := range []string{"work/Data", old, old + "-wal"} {
					if s := c.nowAt(p); s.entry != nil {
						was[p] = s
					}
				}
				for _, r := range renames {
					a.rename(r[0], r[1])
				}
				a.flush()
				b.lie(func(l *lies) { maps.Copy(l.instead, was) })
				if b.apply(); lists {
					b.relists()
				}
				b.flush()
				b.truth()
				b.relists()
				bothHave(t, c, map[string]string{now: dbText("one"), now + "-wal": walText("one", "more")}, a, b)
				for _, d := range []*device{a, b} {
					d.noMixture()
				}
			})
		}
	}
}

// A person gives a database other capitals, or the folder that it is in, while some of its rows are only in its -wal. This disk opens it at its old name as
// well: there it went up once more, beside its new name, and the hub has one place for the two. So it ended as a conflict copy that nobody had made, and a
// folder had its old name back. What lies beside the database gets its capitals too, since nobody thinks of that (D-1769).
func TestADatabaseGetsOtherCapitals(t *testing.T) {
	onOnePlace(t)
	parts := [][2]string{{"work/Data.db", "work/data.db"}, {"work/Data.db-wal", "work/data.db-wal"}, {"work/Data.db-shm", "work/data.db-shm"}}
	for _, tt := range []struct {
		name, old, now string
		renames        [][2]string
		open           bool // a program has it open meanwhile
	}{
		{"with what lies beside it", "work/Data.db", "work/data.db", parts, false},
		{"alone", "work/Data.db", "work/data.db", parts[:1], false},
		{"alone, and a program has it open", "work/Data.db", "work/data.db", parts[:1], true},
		{"with its folder", "work/Data/app.db", "work/data/app.db", [][2]string{{"work/Data", "work/data"}}, false},
		{"with its folder, and a program has it open", "work/Data/app.db", "work/data/app.db", [][2]string{{"work/Data", "work/data"}}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.open && runtime.GOOS == "windows" {
				t.Skip("nobody renames a file there that a program has open")
			}
			t.Parallel()
			c, a, b := two(t, map[string]string{"work/keep.txt": "keep"})
			a.putDB(tt.old, "one", "more")
			a.flush()
			b.apply()
			b.holdsDB(tt.old, "one", "more")
			closes := func() {}
			if tt.open {
				closes = a.opens(tt.old)
			}
			renames := func() {
				for _, r := range tt.renames {
					a.rename(r[0], r[1])
				}
				a.flush()
				b.apply()
			}
			if renames(); tt.open {
				b.holdsDB(tt.old, "one", "more") // it waits as a whole: nobody is left without the database
				closes()
				if a.spelled(parentOf(tt.now)) == parentOf(tt.old) {
					renames() // the hub has no place for the second folder until then, so the person's has its old name again
				}
				a.flush()
				b.apply()
			}
			bothHave(t, c, map[string]string{tt.now: dbText("one"), tt.now + "-wal": walText("one", "more")}, a, b)
			c.sameVersion(tt.now)
			for _, d := range []*device{a, b} {
				d.holdsDB(tt.now, "one", "more")
				for _, p := range []string{tt.now, tt.now + "-wal"} {
					if got := d.spelled(p); got != p {
						t.Errorf("%s has %s, want %s", d.name, got, p)
					}
				}
				noConflictCopies(t, c, d)
			}
			for _, p := range c.remotePaths("work") {
				if strings.Contains(p, "Data") || strings.Contains(p, "-shm") {
					t.Errorf("the hub still has %s", p)
				}
			}
			a.putDB(tt.now, "two", "")
			a.flush()
			b.apply()
			b.holdsDB(tt.now, "two", "")
			c.noEntry(tt.now + "-wal")
		})
	}
}

// A hub that went back shows Alpha the old name once more, so Alpha's delete is to go up again. Before it does, Beta gives the file the old name back. What
// lies at that name on Alpha's disk is still the file of the other one: taken for what comes, it went with the delete of that one, and then everywhere.
func TestADeletedNameComesBackWhereAnotherOneLies(t *testing.T) {
	onOnePlace(t)
	for _, folder := range []bool{false, true} {
		t.Run(fmt.Sprintf("folder=%v", folder), func(t *testing.T) {
			t.Parallel()
			old, now, file := "work/Notes.txt", "work/notes.txt", ""
			if folder {
				old, now, file = "work/Notes", "work/notes", "/one.txt"
			}
			c, a, b := two(t, map[string]string{old + file: "one"})
			was := c.nowAt(old + file)
			a.rename(old, now)
			a.flush()
			b.apply()
			b.flush()
			a.lie(func(l *lies) {
				l.instead[old+file], l.expired = was, true
				l.answer = func(contract.CommitRequest) (contract.CommitResult, error, bool) {
					return contract.CommitResult{}, contract.NewError(contract.CodeUnavailable, "away"), true
				}
			})
			_, err := a.s.Apply(testCtx(t), testNS)
			var again bool
			a.inEngine(func(e *engine) { again = e.recs[old+file].observed() })
			if !again {
				t.Fatalf("the delete does not wait to go up again: %v", err)
			}
			b.rename(now, old)
			b.flush()
			a.lie(func(l *lies) { clear(l.instead) })
			_, err = a.s.Apply(testCtx(t), testNS)
			t.Logf("the truth came: %v", err)
			a.truth()
			bothHave(t, c, map[string]string{old + file: "one"}, a, b)
		})
	}
}

// A program on a PC has the file open, so it cannot get the name that came. It gets it when the program ends, and the other computer's name stays the one.
func TestAProgramHoldsAFileThatGetsOtherCapitals(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("here a program that has a file open keeps nobody from renaming it")
	}
	const here, comes = "work/Notes.txt", "work/notes.txt"
	for _, known := range []bool{false, true} {
		t.Run(fmt.Sprintf("the hub knows it=%v", known), func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"work/keep.txt": "keep"}
			if known {
				files[here] = "one"
			}
			c, a, b := two(t, files)
			if known {
				a.rename(here, comes)
			} else {
				a.write(comes, "one")
				b.write(here, "one")
			}
			f, err := os.Open(b.abs(here))
			if err != nil {
				t.Fatal(err)
			}
			a.flush()
			for range 3 {
				_, err1 := b.s.Apply(testCtx(t), testNS)
				_, err2 := b.s.Flush(testCtx(t), testNS)
				t.Logf("while it is open: %v, and Beta has %q", errors.Join(err1, err2), b.spelled(here))
			}
			_ = f.Close()
			bothHave(t, c, map[string]string{comes: "one"}, a, b)
			for _, req := range b.st.requests() {
				if slices.ContainsFunc(req.Changes, func(ch contract.Change) bool { return ch.Op == contract.OpDelete && ch.Path == comes }) {
					t.Errorf("Beta deleted %s", comes)
				}
			}
		})
	}
}
