package sync

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Both make the same thing at once under names that differ in capitals, while neither knows of the other.
func TestLoseBothMake(t *testing.T) {
	needsGit(t)
	gitStaysQuiet(t)
	for _, what := range []string{"a file", "a folder with other files", "a folder with the same names", "a folder in a folder", "a repository", "a file and a folder", "a branch", "a folder of branches"} {
		for _, order := range []string{"Mac first", "Other first", "both look, then send", "Mac first, and changes it meanwhile"} {
			t.Run(what+", "+order, func(t *testing.T) {
				t.Parallel()
				w, a, b := loseTwo(t, "work", "proj")
				put := func(l *loseDev, p, text string) {
					l.write(p, text)
					w.texts[text] = p
				}
				b.stop()
				switch what {
				case "a file":
					put(a, "work/New.txt", "text of Mac\n")
					put(b, "work/new.txt", "text of Other\n")
				case "a folder with other files":
					put(a, "Docs/a.txt", "text of Mac\n")
					put(b, "docs/b.txt", "text of Other\n")
				case "a folder with the same names":
					put(a, "Docs/a.txt", "text of Mac\n")
					put(b, "docs/A.txt", "text of Other\n")
				case "a folder in a folder":
					put(a, "Docs/In/a.txt", "text of Mac\n")
					put(a, "Docs/in.txt", "text in of Mac\n")
					put(b, "docs/in/a.txt", "text of Other\n")
					put(b, "docs/IN.txt", "text in of Other\n")
				case "a file and a folder":
					put(a, "Docs", "text of Mac\n")
					put(b, "docs/a.txt", "text of Other\n")
				case "a repository":
					for i, l := range []*loseDev{a, b} {
						p := []string{"Lib", "lib"}[i]
						l.mkdir(p)
						l.gitIn(p, "init", "-q", "-b", "main")
						w.made[l.commitIn(p, "of"+l.name)] = l.name
						w.texts["of"+l.name+"\n"] = p
					}
				case "a branch":
					for i, l := range []*loseDev{a, b} {
						l.gitIn("work/proj", "switch", "-q", "-c", []string{"New", "new"}[i])
						w.made[l.commitIn("work/proj", "of"+l.name)] = l.name
						l.gitIn("work/proj", "switch", "-q", "main")
					}
				case "a folder of branches":
					for i, l := range []*loseDev{a, b} {
						l.gitIn("work/proj", "switch", "-q", "-c", []string{"New/x", "new/x"}[i])
						w.made[l.commitIn("work/proj", "of"+l.name)] = l.name
						l.gitIn("work/proj", "switch", "-q", "-c", []string{"New/y", "new/z"}[i])
						w.made[l.commitIn("work/proj", "more"+l.name)] = l.name
						l.gitIn("work/proj", "switch", "-q", "main")
					}
				}
				switch order {
				case "Mac first":
					a.flush()
					b.start()
					b.apply()
				case "Other first":
					b.start()
					b.flush()
					a.apply()
				case "both look, then send":
					a.rescan()
					b.start()
					b.rescan()
				default:
					a.flush()
					if what != "a branch" && what != "a repository" && what != "a folder of branches" {
						for text, p := range w.texts {
							if text == "text of Mac\n" {
								delete(w.texts, text)
								put(a, p, "text two of Mac\n")
								break
							}
						}
					}
					b.start()
					b.apply()
					a.flush()
				}
				w.settle()
				if what == "a branch" || what == "a folder of branches" { // no text is asked for: it is on its branch
					w.texts = map[string]string{}
				}
				w.check()
				if t.Failed() {
					t.Log(fmt.Sprint(w.r.c.remotePaths("")))
				}
			})
		}
	}
}

// Four computers: two rename, one works, one was off all the time and has work of its own. Then a second round the other way.
func TestLoseFour(t *testing.T) {
	needsGit(t)
	gitStaysQuiet(t)
	for i := range 6 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			w, a, b := loseTwo(t, "work", "proj")
			for _, name := range []string{"Third", "Fourth"} {
				d := w.r.c.device(name, contract.DeviceLaptop)
				w.ds, w.r.devs, w.own[name] = append(w.ds, &loseDev{device: d}), append(w.r.devs, d), map[string]string{}
			}
			w.r.settle()
			c, d := w.ds[2], w.ds[3]
			d.stop()
			loseWorks[1].do(w, d, "work/proj")
			loseWorks[0].do(w, c, "work/proj")
			a.rename("work", "Work")
			b.rename("work/proj", "work/PROJ")
			if i%2 == 0 {
				b.rename("work", "WORK")
			}
			for _, l := range [][]*loseDev{{a, b, c}, {b, a, c}, {c, a, b}}[i%3] {
				l.flush()
			}
			loseWorks[2].do(w, a, "work/proj")
			d.start()
			d.apply()
			w.settle()
			w.check()
		})
	}
}

// A branch gets other capitals on Other, with a commit or without, while Mac goes on with it, or not.
func TestLoseBranch(t *testing.T) {
	needsGit(t)
	gitStaysQuiet(t)
	for _, there := range []string{"nothing", "a commit", "pack-refs", "gc", "the same capitals", "others", "the folder gets other capitals"} {
		for _, more := range []bool{false, true} {
			for _, order := range []string{"Mac first", "Other first"} {
				for _, open := range []bool{true, false} {
					t.Run(fmt.Sprintf("Mac does %s, Other commits %v, %s, the open one %v", there, more, order, open), func(t *testing.T) {
						t.Parallel()
						w, a, b := loseTwo(t, "work", "proj")
						if !open {
							for _, l := range w.ds {
								l.gitIn("work/proj", "switch", "-q", map[bool]string{true: "-c", false: "-C"}[l == a], "else")
								w.r.settle()
							}
						}
						b.stop()
						b.gitIn("work/proj", "branch", "-M", "main", "Main")
						if more {
							b.gitIn("work/proj", "switch", "-q", "Main")
							w.made[b.commitIn("work/proj", "ofOther")] = b.name
						}
						switch there {
						case "a commit":
							a.gitIn("work/proj", "switch", "-q", "main")
							w.made[a.commitIn("work/proj", "ofMac")] = a.name
						case "pack-refs":
							a.gitIn("work/proj", "pack-refs", "--all")
						case "gc":
							a.gitIn("work/proj", "gc", "-q", "--prune=now")
						case "the same capitals":
							a.gitIn("work/proj", "branch", "-M", "main", "Main")
						case "others":
							a.gitIn("work/proj", "branch", "-M", "main", "MAIN")
						case "the folder gets other capitals":
							a.rename("work", "Work")
						}
						if order == "Mac first" {
							a.flush()
							b.start()
							b.apply()
						} else {
							b.start()
							b.flush()
							a.flush()
						}
						w.settle()
						w.texts = map[string]string{}
						w.check()
						if t.Failed() {
							for _, l := range w.ds {
								t.Logf("%s: %s warns %q", t.Name(), l.name, loseWarns(l))
							}
							t.Logf("%s: hub %q", t.Name(), slices.DeleteFunc(w.r.c.remotePaths("work/proj/.git/"), func(p string) bool { return strings.Contains(p, "/objects/") }))
						}
					})
				}
			}
		}
	}
}

// A folder with more entries than one commit holds gets other capitals, and the computer goes away in between.
func TestLoseWindowOfMany(t *testing.T) {
	for n := range 5 {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()
			w, a, b := loseTwo(t, "work", "proj")
			for i := range 1300 {
				p := fmt.Sprintf("work/many/d%d/f%d.txt", i%13, i)
				a.write(p, p)
				w.texts[p] = p
			}
			w.r.settle()
			a.rename("work", "Work")
			sent := 0
			a.onCommit(func(contract.CommitRequest) error {
				if sent++; sent > n {
					return contract.NewError(contract.CodeUnavailable, "it is away")
				}
				return nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := a.s.Flush(ctx, testNS)
			cancel()
			a.stop()
			a.onCommit(nil)
			b.apply()
			b.rescan()
			if gone := w.missing(b); len(gone) > 0 {
				w.bad("WINDOW: after %d commits (%v) Other lacks %d, such as %q", n, err, len(gone), gone[:min(4, len(gone))])
			}
			a.start()
			w.settle()
			w.check()
		})
	}
}
