package sync

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// stateOf says all that is known at the end.
func stateOfC(c *cluster, ds ...*device) string {
	var b strings.Builder
	fmt.Fprintf(&b, "STATE the hub has %q\n", c.remotePaths(""))
	for _, d := range ds {
		fmt.Fprintf(&b, "STATE %s disk %v; kept %v; waits %q; not here %q\n", d.name, d.contents(), d.keptTexts(), d.s.PendingPaths(testNS), d.notHere(""))
		for _, code := range []contract.WarningCode{contract.WarnUnsafePath, contract.WarnInvalidName} {
			for _, w := range d.warnings(code) {
				fmt.Fprintf(&b, "STATE %s says %v\n", d.name, w)
			}
		}
		for _, p := range d.askedDeletes() {
			fmt.Fprintf(&b, "STATE %s sent delete %s\n", d.name, p)
		}
	}
	return b.String()
}

// syncedC is the folder without what never goes.
func (d *device) syncedC() map[string]string {
	all := d.contents()
	maps.DeleteFunc(all, func(p, _ string) bool {
		return strings.HasSuffix(p, "-shm") || strings.Contains(p, "/build") || strings.Contains(p, "node_modules") || strings.HasSuffix(p, ".env")
	})
	return all
}

// wellC: at rest, all alike, each text of want in every folder.
func wellC(t *testing.T, c *cluster, texts []string, ds ...*device) {
	t.Helper()
	waits, err := untilCalm(t, ds...)
	if len(waits) > 0 || err != nil {
		t.Errorf("STUCK: %q, %v", waits, err)
	}
	for _, d := range ds {
		all := textsIn(t, d.root)
		for _, text := range texts {
			if all[text] == 0 {
				t.Errorf("LOST: %s has %q nowhere (kept/files: %d times)", d.name, text, d.keptTexts()[text])
			}
		}
		if w := d.warnings(contract.WarnUnsafePath); len(w) > 0 {
			t.Errorf("WARN: %s still says %v", d.name, w)
		}
		if diff := differs(d.syncedC(), c.there()); diff != "" {
			t.Errorf("SIDES: %s: %s", d.name, diff)
		}
	}
	if t.Failed() {
		t.Log(stateOfC(c, ds...))
	}
}

// A server gives a file or a folder other capitals. Alpha has it, Beta was off. Then the server is taken off the list: its delete counts for nothing (18.8).
func TestNamesCAServerThatLeft(t *testing.T) {
	onOnePlace(t)
	for _, folder := range []bool{false, true} {
		for _, edited := range []bool{false, true} {
			for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
				for _, signed := range []bool{true, false} {
					t.Run(fmt.Sprintf("folder=%v/edited=%v/%s/signed again first=%v", folder, edited, kind, signed), func(t *testing.T) {
						t.Parallel()
						c := newCluster(t)
						c.ownList()
						old, now := "work/Notes.txt", "work/notes.txt"
						file, moved := old, now
						if folder {
							old, now, file, moved = "work/Notes", "work/notes", "work/Notes/one.txt", "work/notes/one.txt"
						}
						a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
						box := c.device("Box", kind)
						a.puts(file, "one")
						rounds(2, box, b, a)
						b.stop()
						want := "one"
						box.rename(old, now)
						if edited {
							want = "two"
							box.write(moved, want)
						}
						box.flush()
						rounds(2, a)
						box.stop()
						c.signs.takeOff(a.id, box.id)
						if signed {
							a.signsNow(t)
						}
						b.start()
						b.apply()
						b.flush()
						if !signed {
							a.signsNow(t)
						}
						rounds(2, b, a)
						wellC(t, c, []string{want}, b, a)
					})
				}
			}
		}
	}
}

// A server gives a project with protected files and a rule file other capitals. The person of Beta says yes or no to what waits, in this or that order.
func TestNamesCAServerRenamesWhatWaitsForAYes(t *testing.T) {
	onOnePlace(t)
	for _, what := range []string{"project", "protected folder", "protected file"} {
		for _, answer := range []string{"yes", "yes, the last first", "no", "yes to the new, no to the old", "no to the new, yes to the old"} {
			t.Run(what+"/"+answer, func(t *testing.T) {
				t.Parallel()
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"App/.vscode/Tasks.json": `{"tasks":[]}`, "App/.gitignore": "build/\n", "App/main.py": "main", "App/.mcp.json": "{}"}))
				a.flush()
				b, box := c.device("Beta", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
				rounds(2, b, box, a)
				b.write("App/build/out.bin", "built")
				switch what {
				case "project":
					box.rename("App", "app")
				case "protected folder":
					box.rename("App/.vscode", "App/.VSCode")
				case "protected file":
					box.rename("App/.vscode/Tasks.json", "App/.vscode/tasks.json")
				}
				box.flush()
				rounds(2, b, a)
				t.Logf("STATE waiting: Alpha %q, Beta %q", reviewPaths(a), reviewPaths(b))
				for _, d := range []*device{a, b} {
					for range 4 {
						list := reviewPaths(d)
						if answer == "yes, the last first" {
							slices.Reverse(list)
						}
						for _, p := range list {
							isNew := strings.HasPrefix(p, "app") || strings.Contains(p, ".VSCode") || strings.HasSuffix(p, "tasks.json")
							yes := strings.HasPrefix(answer, "yes")
							if answer == "yes to the new, no to the old" {
								yes = isNew
							} else if answer == "no to the new, yes to the old" {
								yes = !isNew
							}
							decide := d.s.RejectReview
							if yes {
								decide = d.s.AcceptReview
							}
							if err := decide(testCtx(t), testNS, p); err != nil {
								t.Logf("STATE %s, %s yes=%v: %v", d.name, p, yes, err)
							}
						}
						rounds(1, d, box)
					}
				}
				waits, err := untilCalm(t, b, a, box)
				if len(waits) > 0 || err != nil {
					t.Errorf("STUCK: %q, %v", waits, err)
				}
				for _, d := range []*device{a, b} {
					all := textsIn(t, d.root)
					for _, text := range []string{"main", "build/\n"} {
						if all[text] == 0 {
							t.Errorf("LOST: %s has %q nowhere, kept %v", d.name, text, d.keptTexts())
						}
					}
					if strings.HasPrefix(answer, "yes") && answer != "yes to the new, no to the old" && (all[`{"tasks":[]}`] == 0 || all["{}"] == 0) {
						t.Errorf("LOST: %s lacks a protected file, kept %v", d.name, d.keptTexts())
					}
					if left := reviewPaths(d); len(left) > 0 {
						t.Errorf("WAITS: %s has %q", d.name, left)
					}
					if w := d.warnings(contract.WarnUnsafePath); len(w) > 0 {
						t.Errorf("WARN: %s still says %v", d.name, w)
					}
					if diff := differs(d.syncedC(), c.there()); diff != "" {
						t.Errorf("SIDES: %s: %s", d.name, diff)
					}
				}
				t.Log(stateOfC(c, a, b, box))
			})
		}
	}
}

// On a PC a program has something open in a folder that never goes away, or in the folder itself, while the folder gets other capitals.
func TestNamesCAProgramInTheOldFolder(t *testing.T) {
	onOnePlace(t)
	for _, open := range []string{"Docs/sub/node_modules/m/index.js", "Docs/.env", "Docs/a.md", "Docs/sub/b.md", ""} {
		for _, edited := range []bool{false, true} {
			for _, again := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/edited=%v/start again=%v", open, edited, again), func(t *testing.T) {
					t.Parallel()
					c, a, b := two(t, map[string]string{"Docs/a.md": "a", "Docs/sub/b.md": "b", "keep.txt": "keep"})
					b.write("Docs/sub/node_modules/m/index.js", "mine")
					b.write("Docs/.env", "X=1")
					b.rescan()
					f := (*os.File)(nil)
					if open != "" {
						var err error
						if f, err = os.Open(b.abs(open)); err != nil {
							t.Fatal(err)
						}
					}
					want := []string{"a", "b", "mine", "X=1"}
					a.rename("Docs", "docs")
					if edited {
						want[0] = "a2"
						a.write("docs/a.md", "a2")
						a.write("docs/sub/new.md", "new")
						want = append(want, "new")
					}
					a.flush()
					for i := range 4 {
						_, err1 := b.s.Apply(testCtx(t), testNS)
						err2 := b.s.Rescan(testCtx(t), testNS)
						_, err3 := b.s.Flush(testCtx(t), testNS)
						t.Logf("STATE while open %d: %v %v %v, names %q, sent deletes %q", i, err1, err2, err3, b.names(""), b.askedDeletes())
						if i == 1 && again {
							b.restart()
						}
						rounds(1, a)
					}
					if f != nil {
						_ = f.Close()
					}
					waits, err := untilCalm(t, b, a)
					for end := time.Now().Add(3 * gitRetry); time.Now().Before(end) && (len(waits) > 0 || b.spelled("docs") != "docs"); {
						time.Sleep(200 * time.Millisecond)
						waits, err = untilCalm(t, b, a)
					}
					if len(waits) > 0 || err != nil {
						t.Errorf("STUCK: %q, %v", waits, err)
					}
					all, ofA := textsIn(t, b.root), textsIn(t, a.root)
					for i, text := range want {
						if all[text] == 0 || i != 2 && i != 3 && ofA[text] == 0 {
							t.Errorf("LOST: %q is %d times with Beta and %d with Alpha", text, all[text], ofA[text])
						}
					}
					if b.spelled("docs") != "docs" || a.spelled("docs") != "docs" || c.nowAt("docs/a.md").entry == nil {
						t.Errorf("SIDES: Beta has %q, Alpha %q", b.names(""), a.names(""))
					}
					if t.Failed() {
						t.Log(stateOfC(c, a, b))
					}
				})
			}
		}
	}
}

// What Alpha has gets other capitals all at once, after each page of the list that Beta reads, with two or five names a page. beta: its person worked on it too.
func TestNamesCEachPageOfTheList(t *testing.T) {
	onOnePlace(t)
	for _, size := range []int{1, 3} {
		for _, edited := range []bool{false, true} {
			for _, beta := range []bool{false, true} {
				for at := 1; at <= 30/size; at += 2 - size/3 {
					t.Run(fmt.Sprintf("pages of %d/edited=%v/beta=%v/after page %d", size, edited, beta, at), func(t *testing.T) {
						t.Parallel()
						files := map[string]string{"work/Notes.txt": "notes", "work/Plan/Deep/two.txt": "two", "work/Plan/one.txt": "one", "work/Zoo/z.txt": "zoo"}
						for i := range 6 {
							files[fmt.Sprintf("work/a%d.txt", i)] = fmt.Sprint("beside ", i)
						}
						c, a, b := two(t, files)
						a.putDB("work/Data.db", "rows", "more")
						a.flush()
						b.apply()
						b.holdsDB("work/Data.db", "rows", "more")
						want := []string{"notes", "two", "one", "zoo", dbText("rows"), walText("rows", "more")}
						if beta {
							b.write("work/Notes.txt", "of beta")
							b.write("work/Plan/Deep/two.txt", "two of beta")
							b.write("work/Plan/new.txt", "new of beta")
							want = append(want, "of beta", "two of beta", "new of beta")
							if !edited {
								want = slices.DeleteFunc(want, func(s string) bool { return s == "notes" || s == "two" })
							}
						}
						give := func() {
							for _, r := range [][2]string{{"work/Data.db", "work/data.db"}, {"work/Data.db-wal", "work/data.db-wal"}, {"work/Data.db-shm", "work/data.db-shm"}, {"work/Notes.txt", "work/notes.txt"},
								{"work/Plan/Deep", "work/Plan/deep"}, {"work/Plan", "work/plan"}, {"work/Zoo", "work/zoo"}} {
								a.rename(r[0], r[1])
							}
							if edited {
								a.write("work/notes.txt", "notes 2")
								a.write("work/plan/deep/two.txt", "two 2")
								want[0], want[1] = "notes 2", "two 2"
							}
							a.flush()
						}
						start, done := b.st.indexCalls(), false
						b.hook(func(st *testStorage) {
							st.pages = size
							st.onAsk = func() error {
								if !done && b.st.indexCalls()-start == at+1 {
									done = true
									give()
								}
								return nil
							}
						})
						b.relists()
						b.hook(func(st *testStorage) { st.pages, st.onAsk = 0, nil })
						if !done {
							t.Skip("the list had fewer pages")
						}
						wellC(t, c, want, b, a)
						for _, d := range []*device{a, b} {
							d.noMixture()
						}
					})
				}
			}
		}
	}
}

// The hub hides some of the deletes for a while: each alone, and each but one. And for ever, with a count of what Beta asks then.
func TestNamesCSomeDeletesAreHidden(t *testing.T) {
	onOnePlace(t)
	olds := []string{"work/Data.db", "work/Data.db-wal", "work/Notes.txt", "work/Plan", "work/Plan/one.txt", "work/Plan/Deep", "work/Plan/Deep/two.txt"}
	for _, but := range []bool{false, true} {
		for i, one := range olds {
			for _, edited := range []bool{false, true} {
				for _, again := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/the others=%v/edited=%v/start again=%v", one, but, edited, again), func(t *testing.T) {
						t.Parallel()
						c, a, b := two(t, map[string]string{"work/Notes.txt": "notes", "work/Plan/Deep/two.txt": "two", "work/Plan/one.txt": "one"})
						a.putDB("work/Data.db", "rows", "more")
						a.flush()
						b.apply()
						b.holdsDB("work/Data.db", "rows", "more")
						want := []string{"notes", "two", "one", dbText("rows"), walText("rows", "more")}
						was := map[string]shown{}
						for j, p := range olds {
							if (i == j) != but {
								was[p] = c.nowAt(p)
							}
						}
						for _, r := range [][2]string{{"work/Data.db", "work/data.db"}, {"work/Data.db-wal", "work/data.db-wal"}, {"work/Data.db-shm", "work/data.db-shm"}, {"work/Notes.txt", "work/notes.txt"},
							{"work/Plan/Deep", "work/Plan/deep"}, {"work/Plan", "work/plan"}} {
							a.rename(r[0], r[1])
						}
						if edited {
							a.write("work/notes.txt", "notes 2")
							a.write("work/plan/deep/two.txt", "two 2")
							want[0], want[1] = "notes 2", "two 2"
						}
						a.flush()
						b.lie(func(l *lies) { maps.Copy(l.instead, was) })
						b.apply()
						b.flush()
						b.relists()
						b.rescan()
						b.flush()
						if again {
							b.restart()
							b.flush()
						}
						n, asked := 0, b.st.indexCalls()
						for range 10 { // at rest with the lie
							_, _ = b.s.Apply(testCtx(t), testNS)
							_, _ = b.s.Flush(testCtx(t), testNS)
							n++
						}
						if got := b.st.indexCalls() - asked; got > 3*n {
							t.Errorf("ASKS: %d questions in %d rounds", got, n)
						}
						b.write("work/other.txt", "goes on") // one name that waits holds up nothing else
						b.flush()
						if c.nowAt("work/other.txt").entry == nil {
							t.Errorf("HOLDS UP: a new file of Beta does not go")
						}
						b.truth()
						b.relists()
						wellC(t, c, append(want, "goes on"), b, a)
					})
				}
			}
		}
	}
}
