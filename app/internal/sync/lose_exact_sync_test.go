package sync

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// loseTwo is a folder top with a file and a repository sub below it, on two computers. Other has a file there that never syncs.
func loseTwo(t *testing.T, top, sub string, opts ...deviceOption) (w *loseWorld, a, b *loseDev) {
	t.Helper()
	w, a, b = loseBare(t, top, sub, opts...)
	repo := joinPath(top, sub)
	b.write(repo+"/build/out.bin", "own of Other")
	b.write(repo+"/.env", "KEY=own of Other")
	w.own["Other"]["own of Other"], w.own["Other"]["KEY=own of Other"] = "build", ".env"
	w.r.settle()
	return w, a, b
}

// loseBare is loseTwo without files that stay on Other.
func loseBare(t *testing.T, top, sub string, opts ...deviceOption) (w *loseWorld, a, b *loseDev) {
	t.Helper()
	needsGit(t)
	c := newCluster(t)
	c.gitAuth = "dev_mac"
	w = &loseWorld{t: t, r: &repo{t: t, c: c}, rnd: rand.New(rand.NewPCG(1, 1)), texts: map[string]string{}, made: map[string]string{},
		stash: map[string]string{}, own: map[string]map[string]string{}, counts: map[string]int{}}
	for _, name := range []string{"Mac", "Other"} {
		d := c.device(name, contract.DeviceLaptop, opts...)
		w.ds, w.r.devs, w.own[name] = append(w.ds, &loseDev{device: d}), append(w.r.devs, d), map[string]string{}
	}
	a, b = w.ds[0], w.ds[1]
	repo := joinPath(top, sub)
	a.write(joinPath(top, "notes.txt"), "text notes\n")
	a.write(repo+"/.gitignore", "build/\nnode_modules/\n.env\n")
	a.write(repo+"/src/in/x.txt", "text x\n")
	a.gitIn(repo, "init", "-q", "-b", "main")
	w.made[a.commitIn(repo, "base")] = "base"
	w.texts["text notes\n"], w.texts["text x\n"], w.texts["base\n"] = joinPath(top, "notes.txt"), repo+"/src/in/x.txt", repo+"/base.txt"
	a.gitIn(repo, "branch", "fix/a")
	a.gitIn(repo, "tag", "v1")
	w.r.settle()
	return w, a, b
}

// short says what is missing on l now, without a failure.
func (w *loseWorld) missing(l *loseDev) (out []string) {
	files, _, repos := l.disk()
	all, has := slices.Collect(maps.Values(files)), w.commits(l)
	for text, p := range w.texts {
		if !slices.Contains(all, text) {
			out = append(out, p)
		}
	}
	for id := range w.made {
		if !has[id] {
			out = append(out, "commit "+id[:8])
		}
	}
	if len(repos) == 0 {
		out = append(out, "the repository")
	}
	slices.Sort(out)
	return out
}

// S1. The computer that renamed goes away after each number of commits. What does the other one have then?
func TestLoseWindow(t *testing.T) {
	for _, tc := range []struct{ top, sub, from, to string }{{"work", "proj", "work", "Work"}, {"work", "proj", "work/proj", "work/Proj"}, {"work", "proj", "work", "play"}} {
		for n := range 7 {
			t.Run(fmt.Sprintf("%s to %s, away after %d", tc.from, tc.to, n), func(t *testing.T) {
				t.Parallel()
				w, a, b := loseTwo(t, tc.top, tc.sub)
				a.rename(tc.from, tc.to)
				sent, all := 0, false
				a.onCommit(func(contract.CommitRequest) error {
					if sent++; sent > n {
						return contract.NewError(contract.CodeUnavailable, "it is away")
					}
					return nil
				})
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				if _, err := a.s.Flush(ctx, testNS); err == nil {
					all = true
				}
				cancel()
				a.stop()
				a.onCommit(nil)
				b.apply()
				b.rescan()
				b.flush()
				if gone := w.missing(b); len(gone) > 0 {
					w.bad("WINDOW: after %d commits Other lacks %q", n, gone)
				}
				a.start()
				w.settle()
				w.check()
				t.Logf("all sent: %v", all)
			})
		}
	}
}

var loseWorks = []struct {
	name string
	do   func(w *loseWorld, l *loseDev, repo string)
}{
	{"an edit", func(w *loseWorld, l *loseDev, repo string) {
		w.save(l, repo+"/src/in/x.txt")
		w.save(l, repo+"/src/in/new.txt")
	}},
	{"a commit", func(w *loseWorld, l *loseDev, repo string) { w.made[l.commitIn(repo, "mine")] = l.name }},
	{"a commit, gc", func(w *loseWorld, l *loseDev, repo string) {
		w.made[l.commitIn(repo, "mine")] = l.name
		l.gitIn(repo, "gc", "-q", "--prune=now")
	}},
	{"pack-refs", func(w *loseWorld, l *loseDev, repo string) { l.gitIn(repo, "pack-refs", "--all") }},
	{"staged", func(w *loseWorld, l *loseDev, repo string) {
		l.write(repo+"/staged.txt", "text staged\n")
		w.texts["text staged\n"] = "staged.txt"
		l.gitIn(repo, "add", "staged.txt")
	}},
	{"a stash", func(w *loseWorld, l *loseDev, repo string) {
		l.write(repo+"/base.txt", "aside\n")
		l.gitIn(repo, "stash", "push", "-q")
		w.stash[l.gitIn(repo, "rev-parse", "refs/stash")] = l.name
	}},
	{"a branch and a tag", func(w *loseWorld, l *loseDev, repo string) {
		l.gitIn(repo, "switch", "-q", "-c", "fix/b")
		w.made[l.commitIn(repo, "mine")] = l.name
		l.gitIn(repo, "tag", "v2")
		l.gitIn(repo, "switch", "-q", "main")
	}},
	{"the branch has other capitals", func(w *loseWorld, l *loseDev, repo string) {
		l.gitIn(repo, "branch", "-M", "fix/a", "fix/A")
		l.gitIn(repo, "branch", "-M", "main", "Main")
		w.made[l.commitIn(repo, "mine")] = l.name
	}},
	{"files for itself", func(w *loseWorld, l *loseDev, repo string) {
		l.write(repo+"/node_modules/x/i.js", "own i of "+l.name)
		w.own[l.name]["own i of "+l.name] = "node_modules"
		l.write(repo+"/src/in/build/o.o", "own o of "+l.name)
		w.own[l.name]["own o of "+l.name] = "src/in/build"
	}},
}

// S5. Other works, off or not yet sent, while the capitals change on Mac.
func TestLoseWork(t *testing.T) {
	needsGit(t)
	gitStaysQuiet(t)
	for _, tc := range []struct{ from, to string }{{"work", "Work"}, {"work/proj", "work/Proj"}, {"work/proj/src", "work/proj/Src"}, {"branches", ""}} {
		for _, work := range loseWorks {
			for _, order := range []string{"the capitals first", "the work first", "the capitals first, twice", "both rename"} {
				t.Run(tc.from+", "+work.name+", "+order, func(t *testing.T) {
					t.Parallel()
					w, a, b := loseTwo(t, "work", "proj")
					rename := func(l *loseDev, to string) {
						if tc.from == "branches" {
							l.gitIn("work/proj", "branch", "-M", "main", "MAIN")
							l.gitIn("work/proj", "branch", "-M", "fix/a", "Fix/a")
							return
						}
						now := tc.from
						for _, n := range l.names(parentOf(tc.from)) {
							if strings.EqualFold(n, baseOf(tc.from)) {
								now = joinPath(parentOf(tc.from), n)
							}
						}
						l.rename(now, to)
					}
					b.stop()
					work.do(w, b, "work/proj")
					rename(a, tc.to)
					switch order {
					case "the capitals first":
						a.flush()
						b.start()
						b.apply()
					case "the capitals first, twice":
						a.flush()
						if tc.to != "" {
							rename(a, tc.from)
							a.flush()
							rename(a, tc.to)
						}
						a.flush()
						b.start()
						b.apply()
					case "both rename":
						if tc.to != "" {
							rename(b, joinPath(parentOf(tc.to), strings.ToUpper(baseOf(tc.to))))
							b.write("else/other.txt", "text else\n") // another folder, that has nothing to do with it
							w.texts["text else\n"] = "else/other.txt"
						}
						a.flush()
						b.start()
					default:
						b.start()
						b.flush()
						a.tries()
					}
					w.settle()
					w.check()
				})
			}
		}
	}
}

// S4. Letters that a disk folds and the hub does not, and the other way round.
func TestLoseLetters(t *testing.T) {
	needsGit(t)
	gitStaysQuiet(t)
	pairs := []struct{ from, to string }{{"\u00e4rger", "\u00c4rger"}, {"stra\u00dfe", "STRASSE"}, {"stra\u00dfe", "STRA\u1e9eE"}, {"i\u015f", "\u0130\u015f"},
		{"\u0131s\u0131", "ISI"}, {"ma\u017fs", "mass"}, {"ma\u017fs", "MASS"}, {"\u03bf\u03b4\u03bf\u03c2", "\u039f\u0394\u039f\u03a3"}, {"caf\u00e9", "CAFE\u0301"},
		{"caf\u00e9", "cafe\u0301"}, {"\u212aelvin", "kelvin"}, {"\u01c6a", "\u01c5a"}, {"\ufb01n", "FIN"}}
	for _, pr := range []struct{ from, to string }{pairs[1], pairs[7]} {
		for _, what := range []string{"above", "repository", "above, nothing of its own", "repository, nothing of its own", "a folder in it, nothing of its own", "file", "branch"} {
			for _, how := range []string{"at once", "one by one", "one by one, with a look"} {
				t.Run(fmt.Sprintf("%+q to %+q, %s, %s", pr.from, pr.to, what, how), func(t *testing.T) {
					t.Parallel()
					top, sub, from, to := "work", "proj", "", ""
					place, _, bare := strings.Cut(what, ",")
					switch place {
					case "above":
						top, from, to = pr.from, pr.from, pr.to
					case "repository":
						sub, from, to = pr.from, "work/"+pr.from, "work/"+pr.to
					}
					make := loseTwo
					if bare {
						make = loseBare
					}
					w, a, b := make(t, top, sub)
					if place == "a folder in it" {
						from, to = "work/proj/"+pr.from, "work/proj/"+pr.to
						a.write(from+"/here.txt", "text here\n")
						w.texts["text here\n"] = from
						w.r.settle()
					}
					if what == "file" {
						from, to = "work/"+pr.from+".txt", "work/"+pr.to+".txt"
						a.write(from, "text here\n")
						w.texts["text here\n"] = from
						w.r.settle()
					}
					if how != "at once" {
						a.st.mu.Lock()
						a.st.onCommitted = func(contract.CommitRequest, contract.CommitResult) {
							if b.apply(); strings.Contains(how, "look") {
								b.rescan()
							}
						}
						a.st.mu.Unlock()
					}
					if what == "branch" {
						a.gitIn("work/proj", "switch", "-q", "-c", pr.from)
						w.made[a.commitIn("work/proj", "one")] = "one"
						w.r.settle()
						if out, err := a.tryGit("work/proj", "branch", "-M", pr.from, pr.to); err != nil {
							t.Skip("git takes no such name:", out)
						}
						w.made[a.commitIn("work/proj", "two")] = "two"
					} else {
						a.rename(from, to)
					}
					a.flush()
					a.st.mu.Lock()
					a.st.onCommitted = nil
					a.st.mu.Unlock()
					b.apply()
					if gone := w.missing(b); len(gone) > 0 {
						t.Logf("LATE: when all is sent and fetched Other lacks %q", gone)
						b.flush()
						b.apply()
						if gone := w.missing(b); len(gone) > 0 {
							w.bad("LATE: after one more flush Other lacks %q", gone)
						}
					}
					w.settle()
					w.check()
				})
			}
		}
	}
}

// Other is killed at each step while the new capitals come.
func TestLoseKill(t *testing.T) {
	needsGit(t)
	gitStaysQuiet(t)
	for _, tc := range []struct{ from, to string }{{"work", "Work"}, {"work/proj", "work/Proj"}, {"main", "Main"}} {
		for _, work := range []int{0, 1, 4} {
			t.Run(tc.from+", "+loseWorks[work].name, func(t *testing.T) {
				step := 0
				everyKill(t, func(t *testing.T, kill func() (func() bool, func())) bool {
					step++
					w, a, b := loseTwo(t, "work", "proj")
					b.stop()
					loseWorks[work].do(w, b, "work/proj")
					if tc.from == "main" {
						a.gitIn("work/proj", "branch", "-M", "main", "Main")
						a.gitIn("work/proj", "branch", "-M", "fix/a", "fix/A")
					} else {
						a.rename(tc.from, tc.to)
					}
					a.flush()
					a.stop()
					dead, over := kill()
					b.start()
					if !dead() {
						ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
						_, _ = b.s.Apply(ctx, testNS)
						cancel()
					}
					b.stop()
					over()
					b.start()
					a.start()
					w.settle()
					w.check()
					return dead()
				})
				t.Logf("%d steps", step)
			})
		}
	}
}

// S3. The disk does not answer one question while a change comes: the folder dir cannot be listed (0300) or not be entered (0).
func TestLoseNoAnswer(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("rights of a folder")
	}
	needsGit(t)
	gitStaysQuiet(t)
	try := func(t *testing.T, name, dir string, mode os.FileMode, lasts int64, first, step, most int, story func(t *testing.T, arm func(l *loseDev)) *loseWorld) {
		for n := first; n < most; n += step {
			ended := false
			t.Run(fmt.Sprintf("%s, %o at %d for %d", name, mode, n, lasts), func(t *testing.T) {
				var asked atomic.Int64
				w := story(t, func(l *loseDev) {
					var mu gosync.Mutex
					shut := ""
					TraceOpens(func(root, _ string) {
						if root != l.root {
							return
						}
						mu.Lock()
						defer mu.Unlock()
						at := asked.Add(1)
						if shut != "" && at >= int64(n)+lasts {
							_ = os.Chmod(shut, 0o755)
							shut = ""
						}
						if at == int64(n) {
							shut = l.abs(dir)
							_ = os.Chmod(shut, mode)
						}
					})
				})
				TraceOpens(nil)
				for _, l := range w.ds {
					_ = os.Chmod(l.abs(dir), 0o755)
				}
				w.settle()
				w.check()
				ended = asked.Load() < int64(n)
			})
			if ended {
				return
			}
		}
	}
	file := func(t *testing.T, arm func(l *loseDev)) *loseWorld {
		w, a, b := loseTwo(t, "work", "proj")
		a.remove("work/notes.txt")
		a.flush()
		b.rename("work/notes.txt", "work/Notes.txt")
		arm(b)
		_, err := b.s.Apply(testCtx(t), testNS)
		t.Logf("%v; %q", err, b.names("work"))
		return w
	}
	for lasts := range int64(4) {
		try(t, "a deleted file with other capitals here", "work", 0o300, lasts+1, 1, 1, 60, file)
	}
	try(t, "a deleted file with other capitals here", "work", 0, 2, 1, 1, 60, file)
	folder := func(t *testing.T, arm func(l *loseDev)) *loseWorld {
		w, a, b := loseTwo(t, "work", "proj")
		a.rename("work", "Work")
		a.flush()
		arm(b)
		_, _ = b.s.Apply(testCtx(t), testNS)
		return w
	}
	step := loseNumber("EACH", 23)
	try(t, "a folder above a repository", "", 0o300, 3, 1+loseNumber("AT", 0), step, 4000, folder)
	try(t, "a folder above a repository", "work/proj", 0o300, 3, 5+loseNumber("AT", 0), step, 4000, folder)
}

// S2. A big file goes up in the same round as a delete. Meanwhile the person has the deleted file back.
func TestLoseBackWhileABigFileGoesUp(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)
	a.write("docs/report.docx", "old")
	a.flush()
	b.apply()
	was := len(c.items())
	a.remove("docs/report.docx")
	a.write("docs/video.bin", strings.Repeat("0123456789abcdef", 1<<16))
	a.st.mu.Lock()
	a.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
		a.write("docs/report.docx", "back") // git checkout, an undo, a copy from the Trash
		return nil
	}
	a.st.onCommitted = func(contract.CommitRequest, contract.CommitResult) {
		b.apply()
		if !b.exists("docs/report.docx") {
			t.Error("GONE on Other, though it is on Mac")
		}
	}
	a.st.mu.Unlock()
	a.flush()
	if c.deletedSince(was, "docs/report.docx") {
		t.Error("the hub heard that it is gone, while it was back")
	}
	b.apply()
	b.mustRead("docs/report.docx", "back")
}

// The file goes and comes back under other capitals within the wait, as git checkout does between two branches that write its name in two ways.
func TestLoseBackInOtherCapitals(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Mac", contract.DeviceLaptop, withGoneLook(2*time.Second)), c.device("Other", contract.DeviceLaptop)
	a.write("docs/Readme.md", "old")
	a.write("docs/other.md", "stays")
	a.flush()
	b.apply()
	a.st.mu.Lock()
	a.st.onCommitted = func(contract.CommitRequest, contract.CommitResult) {
		if b.apply(); !b.exists("docs/README.md") && !b.exists("docs/Readme.md") {
			t.Error("GONE on Other, though it is on Mac")
		}
	}
	a.st.mu.Unlock()
	a.remove("docs/Readme.md")
	done := make(chan struct{})
	go func() { a.flush(); close(done) }()
	time.Sleep(600 * time.Millisecond)
	a.write("docs/README.md", "new")
	<-done
	b.apply()
	b.mustRead("docs/README.md", "new")
	if got := b.names("docs"); !slices.Equal(got, []string{"README.md", "other.md"}) {
		t.Errorf("Other has %q", got)
	}
}

// A file that goes and comes all the time, and then goes for good: the delete goes soon, and the rounds in between are not without a pause.
func TestLoseADeleteThatNeverGoes(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop, withWatcher(20*time.Millisecond), withGoneLook(250*time.Millisecond))
	a.write("docs/a.txt", "text")
	a.write("docs/b.txt", "text b")
	eventually(t, time.Minute, "both in the hub", func() bool { return len(c.remotePaths("docs/")) == 2 })
	was := len(c.items())
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); {
		_ = os.Remove(a.abs("docs/a.txt"))
		time.Sleep(60 * time.Millisecond)
		_ = os.WriteFile(a.abs("docs/a.txt"), []byte("text"), 0o644)
		time.Sleep(15 * time.Millisecond)
	}
	if c.deletedSince(was, "docs/a.txt") {
		t.Error("the hub heard that it is gone, while it came back all the time")
	}
	_ = os.Remove(a.abs("docs/a.txt"))
	at := time.Now()
	eventually(t, time.Minute, "the delete", func() bool { return c.deletedSince(was, "docs/a.txt") })
	t.Logf("the delete went after %v; %d requests", time.Since(at), len(a.st.requests()))
	if time.Since(at) > 10*time.Second {
		t.Errorf("the delete went after %v", time.Since(at))
	}
}

// A submodule's folder and a linked worktree's folder get other capitals, while Other commits in it.
func TestLoseSubmoduleAndWorktree(t *testing.T) {
	needsGit(t)
	gitStaysQuiet(t)
	for _, tc := range []struct{ in, from, to string }{{"proj/lib/sub", "proj/lib/sub", "proj/lib/Sub"}, {"proj/lib/sub", "proj/lib", "proj/Lib"}, {"proj/lib/sub", "proj", "Proj"},
		{"wt", "wt", "Wt"}, {"wt/lib/sub", "wt", "Wt"}, {"wt", "proj", "Proj"}, {"proj", "wt", "Wt"}} {
		for _, order := range []string{"the capitals first", "the work first"} {
			for _, work := range []string{"a commit", "a commit, gc", "staged"} {
				t.Run(fmt.Sprintf("%s to %s, %s in %s, %s", tc.from, tc.to, work, tc.in, order), func(t *testing.T) {
					t.Parallel()
					in := tc.in
					if in == "wt" || in == "proj" {
						in += "/lib/sub"
					}
					r := newSubRepo(t, contract.DeviceLaptop, "Mac", in, true)
					a, b := r.devs[0], r.devs[1]
					b.stop()
					id := ""
					if work == "staged" {
						b.write(tc.in+"/staged.txt", "text staged\n")
						b.gitIn(tc.in, "add", "staged.txt")
					} else {
						id = b.commitIn(tc.in, "mine")
						if strings.Contains(work, "gc") {
							b.gitIn(tc.in, "gc", "-q", "--prune=now")
						}
					}
					a.rename(tc.from, tc.to)
					if order == "the capitals first" {
						a.flush()
						b.start()
						b.apply()
					} else {
						b.start()
						b.flush()
						a.flush()
					}
					w := &loseWorld{t: t, r: r, counts: map[string]int{}, ds: []*loseDev{{device: a}, {device: b}}}
					w.settle()
					same(t, "", a, b)
					for _, d := range w.ds {
						_, dirs, _ := d.disk()
						t.Logf("%s: %s has %q, warnings %q", t.Name(), d.name, dirs, loseWarns(d))
					}
					for _, d := range r.devs {
						for _, at := range []string{"proj", "wt", "proj/lib/sub", "wt/lib/sub"} {
							if out, err := d.tryGit(at, "status", "--porcelain"); err != nil {
								w.bad("%s: %s: %v %s", d.name, at, err, out)
							}
							if out, err := d.tryGit(at, "fsck", "--strict", "--no-dangling"); err != nil {
								w.bad("%s: %s is not whole: %v %s", d.name, at, err, out)
							}
						}
						if _, _, repos := (&loseDev{device: d}).disk(); id != "" {
							for _, at := range repos {
								out, _ := d.tryGit(at, "for-each-ref", "--contains", id)
								t.Logf("%s: %s: in %s the commit of Other is in %q", t.Name(), d.name, at, out)
							}
						}
						if id != "" {
							if out, err := d.tryGit(tc.in, "for-each-ref", "--contains", id); err != nil || out == "" {
								w.bad("LOST: %s: nothing leads to the commit of Other: %v %s", d.name, err, out)
							}
						} else {
							has(t, "", []string{"text staged\n"}, d)
						}
					}
				})
			}
		}
	}
}
