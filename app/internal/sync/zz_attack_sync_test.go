//go:build linux

package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// zzDisk is the disk of one device: how many files may still be written on it. Below 0: as many as you like.
type zzDisk struct{ left, wrote atomic.Int64 }

var zzDisks gosync.Map // by the root of a device

var zzHard = os.Getenv("ZZ_HARD") != ""

func init() {
	plain := downloadWriter
	downloadWriter = func(w io.Writer) io.Writer {
		if f, ok := w.(*os.File); ok {
			at, _ := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
			full := false
			zzDisks.Range(func(k, v any) bool {
				if d := v.(*zzDisk); strings.HasPrefix(at, k.(string)+"/") {
					if d.wrote.Add(1); d.left.Load() >= 0 && d.left.Add(-1) < 0 {
						d.left.Store(0)
						full = true
					}
					return false
				}
				return true
			})
			if zzHard {
				stormDisks.Range(func(k, v any) bool {
					full = full || strings.HasPrefix(at, k.(string)+"/") && v.(*atomic.Int64).Load() == 0
					return !full
				})
			}
			if full {
				return fullDisk{}
			}
		}
		return plain(w)
	}
}

func zzFree(t *testing.T) {
	real := diskFree
	diskFree = func(l *localFS) (int64, error) {
		if d, ok := zzDisks.Load(l.root); ok {
			if d.(*zzDisk).left.Load() == 0 {
				return 0, nil
			}
			return 1 << 40, nil
		}
		return real(l)
	}
	t.Cleanup(func() { diskFree = real })
}

type zzRig struct {
	t    testing.TB
	c    *cluster
	clk  *fakes.Clock
	devs []*device
	disk map[*device]*zzDisk
	n    int
}

func newZZ(t testing.TB) *zzRig {
	return &zzRig{t: t, c: newCluster(t), clk: fakes.NewClock(time.Now()), disk: map[*device]*zzDisk{}}
}

func (z *zzRig) dev(name string, kind contract.DeviceKind, opts ...deviceOption) *device {
	z.t.Helper()
	root, err := filepath.EvalSymlinks(z.t.TempDir())
	if err != nil {
		z.t.Fatal(err)
	}
	root = filepath.Join(root, name)
	d := z.c.device(name, kind, append([]deviceOption{withClock(z.clk), withRoot(root)}, opts...)...)
	disk := &zzDisk{}
	disk.left.Store(-1)
	zzDisks.Store(root, disk)
	z.t.Cleanup(func() { d.stop(); zzDisks.Delete(root) })
	z.devs, z.disk[d] = append(z.devs, d), disk
	return d
}

func (z *zzRig) mark() string { z.n++; return fmt.Sprintf("tok-%d-\n", z.n) }

// round lets d send and take once.
func (z *zzRig) round(d *device) (errs []string) {
	ctx := testCtx(z.t)
	for _, r := range d.s.Reviews(testNS) {
		if err := d.s.AcceptReview(ctx, testNS, r.Path); err != nil {
			errs = append(errs, d.name+" review: "+err.Error())
		}
	}
	if _, err := d.s.Flush(ctx, testNS); err != nil {
		errs = append(errs, d.name+" flush: "+err.Error())
	}
	if _, err := d.s.Apply(ctx, testNS); err != nil {
		errs = append(errs, d.name+" apply: "+err.Error())
	}
	return errs
}

// settle gives every device room, time and rounds until nothing moves. look: with a full look at the end.
func (z *zzRig) settle() (errs []string) {
	for _, d := range z.devs {
		z.disk[d].left.Store(-1)
	}
	calm := 0
	for i := 0; i < 60 && calm < 4; i++ {
		head := z.c.base.Head(testNS)
		errs = nil
		for _, d := range z.devs {
			if !d.stopped {
				errs = append(errs, z.round(d)...)
			}
		}
		if calm++; len(errs) > 0 || z.c.base.Head(testNS) != head {
			calm = 0
		}
		step := 2 * gitRetry
		if i > 3 {
			step = contract.GitLockMaxWaitMs/3*time.Millisecond + time.Second
		}
		z.clk.Advance(step)
		time.Sleep(3 * time.Millisecond)
	}
	for _, d := range z.devs {
		if err := d.s.Rescan(testCtx(z.t), testNS); err != nil {
			errs = append(errs, d.name+" rescan: "+err.Error())
		}
		errs = append(errs, z.round(d)...)
	}
	return errs
}

func (z *zzRig) world() *world {
	return &world{how: stormHow{whole: true}, t: &stormTB{TB: z.t, dir: z.t.TempDir()}, c: z.c}
}

// wrong compares each device with the hub.
func (z *zzRig) wrong(rest func(p string) bool) []string {
	w := z.world()
	hub := w.hub()
	for _, d := range z.devs {
		for p, e := range hub {
			if rest == nil || !rest(p) {
				w.same(d, p, e)
			}
		}
		for p := range d.stormLook().files {
			if _, there := hub[p]; !there && !ignoredName(p) {
				w.bad("%s has %s, and the hub does not", d.name, p)
			}
		}
	}
	return w.wrong
}

// texts are the marks in the files of all devices, with where they are.
func (z *zzRig) texts() map[string][]string {
	out := map[string][]string{}
	for _, d := range z.devs {
		for p, text := range d.stormLook().files {
			for _, m := range stormMark.FindAllString(text, -1) {
				out[m] = append(out[m], d.name+":"+p)
			}
		}
	}
	return out
}

// ---- 1. Fixed steps: a new .gitignore waits for room on the server ----

func (w *wholeRig) hubHas(p string) bool { _, ok := w.c.entry(p); return ok }

func (w *wholeRig) end() {
	w.room()
	for range 4 {
		w.d.s.Flush(w.ctx, testNS)
		w.d.s.Apply(w.ctx, testNS)
		w.advance(2*contract.GitLockMaxWaitMs*time.Millisecond, 10*time.Second)
	}
	w.d.rescan()
	w.d.s.Flush(w.ctx, testNS)
	if !w.d.exists(".gitignore") {
		w.t.Fatal("the .gitignore never came")
	}
}

func (w *wholeRig) report(paths ...string) {
	w.t.Helper()
	for _, p := range paths {
		text, there := w.d.read(p)
		at := ""
		if w.hubHas(p) {
			at = w.c.remoteContent(p)
		}
		w.t.Logf("%-40s server: %-5v %-14q hub: %-5v %q", p, there, text, w.hubHas(p), at)
	}
}

func (w *wholeRig) copies() (out []string) {
	for _, p := range w.c.remotePaths("") {
		if strings.Contains(p, "conflict") {
			out = append(out, p)
		}
	}
	return out
}

func zzRuleWaits(t *testing.T, waits bool, files ...[2]string) *wholeRig {
	w := newWholeRig(t)
	w.put(files...)
	w.d.apply()
	w.d.flush()
	if waits {
		w.full(wholeRules)
		w.d.s.Flush(w.ctx, testNS) // the look that finds the rule file missing
		diskFull.Store(false)      // there is room for small things, the .gitignore has not heard of it
	} else {
		w.put(wholeRules)
		w.d.apply()
	}
	return w
}

// Each story is played with a .gitignore that is here (control) and with one that waits.
func TestZZRuleWaits(t *testing.T) {
	files := [][2]string{{"a.txt", "one\n"}, {"work/b.txt", "two\n"}, {"work/deep/c.txt", "three\n"}, {"keep.txt", "keep\n"},
		{"app/main.txt", "text\n"}, {"app/.git/config", "[core]\n\tbare = false\n"}, {"app/.git/HEAD", "ref: refs/heads/main\n"},
		{"app/.git/MERGE_HEAD", wholeOrig[1]}, {"app/.git/rebase-merge/head-name", "refs/heads/main\n"}, {"app/.git/rebase-merge/onto", wholeOrig[1]}}
	stories := map[string]func(w *wholeRig) (check func()){
		"the computer deletes": func(w *wholeRig) func() {
			w.c.commitAs("dev_ada", "Ada", w.c.del("a.txt"), w.c.del("work/b.txt"), w.c.del("app/.git/MERGE_HEAD"))
			w.d.s.Apply(w.ctx, testNS)
			return func() {
				w.report("a.txt", "work/b.txt", "app/.git/MERGE_HEAD")
				for _, p := range []string{"a.txt", "work/b.txt", "app/.git/MERGE_HEAD"} {
					if w.d.exists(p) || w.hubHas(p) {
						w.t.Errorf("BACK: %s was deleted on the computer, and is back (server %v, hub %v)", p, w.d.exists(p), w.hubHas(p))
					}
				}
			}
		},
		"the server deletes": func(w *wholeRig) func() {
			w.d.remove("a.txt")
			w.d.remove("work")
			w.d.s.Flush(w.ctx, testNS)
			return func() {
				w.report("a.txt", "work/b.txt", "work/deep/c.txt")
				for _, p := range []string{"a.txt", "work/b.txt", "work/deep/c.txt"} {
					if w.d.exists(p) || w.hubHas(p) {
						w.t.Errorf("BACK: %s was deleted on the server, and is back (server %v, hub %v)", p, w.d.exists(p), w.hubHas(p))
					}
				}
			}
		},
		"git on the server ends a merge and a rebase": func(w *wholeRig) func() {
			w.d.remove("app/.git/MERGE_HEAD")
			w.d.remove("app/.git/rebase-merge")
			w.d.s.Flush(w.ctx, testNS)
			return func() {
				w.report("app/.git/MERGE_HEAD", "app/.git/rebase-merge/head-name")
				for _, p := range []string{"app/.git/MERGE_HEAD", "app/.git/rebase-merge/head-name", "app/.git/rebase-merge"} {
					if w.d.exists(p) || w.hubHas(p) {
						w.t.Errorf("BACK: git on the server took %s away, and it is back (server %v, hub %v)", p, w.d.exists(p), w.hubHas(p))
					}
				}
			}
		},
		"the server moves a folder": func(w *wholeRig) func() {
			w.d.mv("work", "job")
			w.d.s.Flush(w.ctx, testNS)
			return func() {
				w.report("work/b.txt", "job/b.txt", "job/deep/c.txt")
				if !w.hubHas("job/b.txt") || !w.hubHas("job/deep/c.txt") {
					w.t.Errorf("LOST: the moved folder is not at the hub")
				}
				if w.d.exists("work/b.txt") || w.hubHas("work/b.txt") {
					w.t.Errorf("BACK: the old place of the moved folder is back (server %v, hub %v)", w.d.exists("work/b.txt"), w.hubHas("work/b.txt"))
				}
			}
		},
		"the server writes": func(w *wholeRig) func() {
			w.d.write("a.txt", "one by the server\n")
			w.d.s.Flush(w.ctx, testNS)
			return func() {
				w.report("a.txt")
				if got, _ := w.d.read("a.txt"); got != "one by the server\n" || len(w.copies()) > 0 {
					w.t.Errorf("EDIT: the server's text is not at its name (%q), copies %q", got, w.copies())
				}
			}
		},
		"the computer writes": func(w *wholeRig) func() {
			w.put([2]string{"a.txt", "one by Ada\n"}, [2]string{"app/.git/HEAD", "ref: refs/heads/next\n"})
			w.d.s.Apply(w.ctx, testNS)
			return func() {
				w.report("a.txt", "app/.git/HEAD")
				if got, _ := w.d.read("a.txt"); got != "one by Ada\n" || len(w.copies()) > 0 {
					w.t.Errorf("EDIT: Ada's text is not at its name (%q), copies %q", got, w.copies())
				}
			}
		},
		"both write": func(w *wholeRig) func() {
			w.d.write("a.txt", "one by the server\n")
			w.d.s.Flush(w.ctx, testNS)
			w.put([2]string{"a.txt", "one by Ada\n"})
			w.d.s.Apply(w.ctx, testNS)
			return func() {
				w.report("a.txt")
				all := ""
				for _, p := range w.c.remotePaths("") {
					if e, _ := w.c.entry(p); e.Kind == contract.EntryFile {
						all += w.c.remoteContent(p)
					}
				}
				if !strings.Contains(all, "one by Ada") || !strings.Contains(all, "one by the server") {
					w.t.Errorf("LOST: one of two versions is not at the hub")
				}
			}
		},
		"the computer deletes what the server wrote": func(w *wholeRig) func() {
			w.d.write("a.txt", "one by the server\n")
			w.d.s.Flush(w.ctx, testNS)
			w.c.commitAs("dev_ada", "Ada", w.c.del("a.txt"))
			w.d.s.Apply(w.ctx, testNS)
			return func() {
				w.report("a.txt")
				if got, _ := w.d.read("a.txt"); got != "one by the server\n" {
					w.t.Errorf("LOST: the server's text went: %q", got)
				}
			}
		},
	}
	for name, story := range stories {
		for _, waits := range []bool{false, true} {
			for _, restart := range []bool{false, true} {
				if !waits && restart {
					continue
				}
				t.Run(fmt.Sprintf("%s/waits=%v,restart=%v", name, waits, restart), func(t *testing.T) {
					w := zzRuleWaits(t, waits, files...)
					check := story(w)
					if waits && w.d.exists(".gitignore") {
						t.Fatal("the .gitignore does not wait: this proves nothing")
					}
					if restart {
						w.d.restart()
						w.retryRig.e = w.d.s.engine(testNS)
					}
					w.end()
					check()
				})
			}
		}
	}
}

// What git ignores on the server by a .gitignore that has not come yet: does it go up after a restart?
func TestZZIgnoredWhileTheRuleWaits(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprint("restart=", restart), func(t *testing.T) {
			w := zzRuleWaits(t, true, [2]string{"a.txt", "one\n"})
			w.d.write("out/secret.txt", "password\n")
			w.d.s.Flush(w.ctx, testNS)
			if restart {
				w.d.restart()
				w.retryRig.e = w.d.s.engine(testNS)
				w.d.s.Flush(w.ctx, testNS)
			}
			if w.hubHas("out/secret.txt") {
				t.Errorf("UP: what the waiting .gitignore leaves out went up (.gitignore here: %v)", w.d.exists(".gitignore"))
			}
			w.end()
			if w.hubHas("out/secret.txt") {
				t.Errorf("UP: it is at the hub at the end")
			}
		})
	}
}

// ---- 2. Real git, and a disk that is full after k files ----

type zzStory struct {
	name   string
	before func(z *zzRig, a *device)
	act    func(z *zzRig, a *device)
	repo   string // the repository on the server in which it works beside, "" none
}

func (z *zzRig) repoAt(d *device, p string) {
	d.mkdir(p)
	d.gitIn(p, "init", "-q", "-b", "main")
	d.write(p+"/first.txt", z.mark())
	d.write(p+"/gone.txt", z.mark())
	d.write(p+"/src/main.txt", z.mark())
	d.gitIn(p, "add", "-A")
	d.gitIn(p, "commit", "-q", "-m", "first")
}

func (z *zzRig) commitAt(d *device, p, file string) string {
	d.write(p+"/"+file, z.mark())
	d.gitIn(p, "add", "-A")
	d.gitIn(p, "commit", "-q", "-m", "more "+file)
	return d.gitIn(p, "rev-parse", "HEAD")
}

func zzStories() []zzStory {
	plain := func(z *zzRig, a *device) {
		z.repoAt(a, "app")
		a.write("readme.txt", z.mark())
	}
	return []zzStory{
		{"commit", plain, func(z *zzRig, a *device) {
			z.commitAt(a, "app", "one.txt")
			a.gitIn("app", "checkout", "-q", "-b", "next")
			z.commitAt(a, "app", "src/two.txt")
		}, "app"},
		{"commit with rules", plain, func(z *zzRig, a *device) {
			a.write("app/.gitignore", "out/\n*.log\n")
			a.write("app/out/built.txt", "built\n")
			z.commitAt(a, "app", "one.txt")
		}, "app"},
		{"rules and a worktree", plain, func(z *zzRig, a *device) {
			a.write(".gitignore", "out/\n*.log\n")
			a.gitIn("app", "worktree", "add", "-q", "-b", "fix", a.abs("app-fix"))
			z.commitAt(a, "app-fix", "fixed.txt")
		}, "app"},
		{"relative worktree inside", plain, func(z *zzRig, a *device) {
			if _, err := a.tryGit("app", "-c", "worktree.useRelativePaths=true", "worktree", "add", "-q", "-b", "in", a.abs("app/trees/in")); err != nil {
				a.gitIn("app", "worktree", "add", "-q", "-b", "in2", a.abs("app/trees/in"))
			}
			z.commitAt(a, "app/trees/in", "inner.txt")
			z.commitAt(a, "app", "outer.txt")
		}, "app"},
		{"a worktree goes", func(z *zzRig, a *device) {
			plain(z, a)
			a.gitIn("app", "worktree", "add", "-q", "-b", "fix", a.abs("app-fix"))
			z.commitAt(a, "app-fix", "fixed.txt")
		}, func(z *zzRig, a *device) {
			a.gitIn("app", "merge", "-q", "fix")
			a.gitIn("app", "worktree", "remove", "--force", a.abs("app-fix"))
			a.gitIn("app", "branch", "-D", "fix")
			z.commitAt(a, "app", "after.txt")
		}, "app"},
		{"submodule", func(z *zzRig, a *device) {
			plain(z, a)
			z.repoAt(a, "lib")
		}, func(z *zzRig, a *device) {
			a.gitIn("app", "-c", "protocol.file.allow=always", "submodule", "add", "-q", a.abs("lib"), "vendor/lib")
			a.gitIn("app", "commit", "-q", "-m", "a submodule")
			z.commitAt(a, "app/vendor/lib", "sub.txt")
			a.gitIn("app", "add", "-A")
			a.gitIn("app", "commit", "-q", "-m", "submodule moves")
		}, "app"},
		{"clone", func(z *zzRig, a *device) {
			plain(z, a)
			a.write("app/.gitignore", "out/\n")
			z.commitAt(a, "app", "one.txt")
		}, func(z *zzRig, a *device) {
			a.gitIn("", "clone", "-q", "--no-hardlinks", a.abs("app"), a.abs("copy/of/app"))
			a.write("copy/of/app/out/built.txt", "built\n")
			z.commitAt(a, "copy/of/app", "clone.txt")
		}, "app"},
		{"gc", func(z *zzRig, a *device) {
			plain(z, a)
			for i := range 4 {
				z.commitAt(a, "app", fmt.Sprintf("n%d.txt", i))
				a.gitIn("app", "branch", fmt.Sprintf("b%d", i))
			}
		}, func(z *zzRig, a *device) {
			a.gitIn("app", "gc", "-q")
			z.commitAt(a, "app", "after.txt")
			a.gitIn("app", "branch", "-D", "b1")
			a.gitIn("app", "tag", "v1")
			a.gitIn("app", "gc", "-q")
		}, "app"},
		{"rename the project", plain, func(z *zzRig, a *device) {
			a.mv("app", "service")
			z.commitAt(a, "service", "renamed.txt")
		}, ""},
		{"merge in the middle and stash", func(z *zzRig, a *device) {
			plain(z, a)
			a.gitIn("app", "checkout", "-q", "-b", "side")
			z.commitAt(a, "app", "first.txt")
			a.gitIn("app", "checkout", "-q", "main")
			z.commitAt(a, "app", "first.txt")
		}, func(z *zzRig, a *device) {
			a.write("app/src/main.txt", z.mark())
			a.gitIn("app", "stash", "-q")
			_, _ = a.tryGit("app", "merge", "-q", "side")
		}, "app"},
		{"files and folders", func(z *zzRig, a *device) {
			for i := range 6 {
				a.write(fmt.Sprintf("docs/d%d/f.txt", i), z.mark())
			}
			plain(z, a)
		}, func(z *zzRig, a *device) {
			a.remove("docs/d0")
			a.mv("docs/d1", "docs/e1")
			a.write("docs/d2/f.txt", z.mark())
			a.write("docs/d3/new/g.txt", z.mark())
			a.mkdir("docs/empty/in")
			a.remove("docs/d4/f.txt")
			_ = os.Symlink("d2/f.txt", a.abs("docs/link"))
			a.remove("readme.txt")
			a.write("readme.txt/now/a/folder.txt", z.mark())
		}, ""},
	}
}

// copyState is the state of a device as it lies on the disk now.
func zzCopyState(d *device, to string) error {
	_ = os.RemoveAll(to)
	return os.CopyFS(to, os.DirFS(d.stateDir))
}

func (z *zzRig) kill(d *device, saved string) {
	d.stop()
	if err := errors.Join(os.RemoveAll(d.stateDir), os.CopyFS(d.stateDir, os.DirFS(saved))); err != nil {
		z.t.Fatal(err)
	}
	d.start()
}

func zzGitSame(z *zzRig, a, s *device) (wrong []string) {
	for _, r := range a.stormLook().repos {
		if link, _ := a.read(r + "/.git"); strings.Contains(link, a.root) {
			continue // it leads to a place of the computer: no device writes it
		}
		if !s.exists(r + "/.git") {
			wrong = append(wrong, "GIT: the server has no "+r+"/.git")
			continue
		}
		for _, q := range [][]string{{"rev-parse", "HEAD"}, {"for-each-ref", "--format=%(refname) %(objectname)"}, {"status", "--porcelain"},
			{"stash", "list", "--format=%H"}} {
			x, e1 := a.tryGit(r, q...)
			y, e2 := s.tryGit(r, q...)
			if x != y || (e1 == nil) != (e2 == nil) {
				wrong = append(wrong, fmt.Sprintf("GIT: %s in %s: computer %q, server %q", q[0], r, x, y))
			}
		}
		if out, err := s.tryGit(r, "fsck", "--connectivity-only"); err != nil {
			wrong = append(wrong, fmt.Sprintf("GIT: fsck in %s on the server: %v %s", r, err, out))
		}
	}
	return wrong
}

var zzModes = []string{"room", "restart while full", "kill after room", "more comes", "server works", "kill in the middle", "more and restart"}

func (z *zzRig) play(st zzStory, k int64, mode string) (wrong []string) {
	a, s := z.dev("Ada", contract.DeviceLaptop), z.dev("Srv", contract.DeviceMachine)
	st.before(z, a)
	if errs := z.settle(); len(errs) > 0 {
		return []string{"SETUP: " + strings.Join(errs, "; ")}
	}
	if w := z.wrong(nil); len(w) > 0 {
		return append([]string{"SETUP"}, w...)
	}
	had := z.texts()
	st.act(z, a)
	ctx := testCtx(z.t)
	for range 3 {
		if _, err := a.s.Flush(ctx, testNS); err == nil {
			break
		}
	}
	z.disk[s].wrote.Store(0)
	z.disk[s].left.Store(k)
	saved := filepath.Join(z.t.TempDir(), "saved")
	mine, del := "", ""
	switch mode {
	case "room":
		_, _ = s.s.Apply(ctx, testNS)
		_, _ = s.s.Flush(ctx, testNS)
	case "restart while full":
		_, _ = s.s.Apply(ctx, testNS)
		s.restart()
		_, _ = s.s.Apply(ctx, testNS)
		_, _ = s.s.Flush(ctx, testNS)
	case "kill after room":
		_, _ = s.s.Apply(ctx, testNS)
		if err := zzCopyState(s, saved); err != nil {
			z.t.Fatal(err)
		}
		z.disk[s].left.Store(-1)
		z.clk.Advance(3 * gitRetry)
		_, _ = s.s.Apply(ctx, testNS) // what this wrote is on the disk, and no record says so
		z.kill(s, saved)
	case "more comes", "more and restart":
		_, _ = s.s.Apply(ctx, testNS)
		_, _ = s.s.Flush(ctx, testNS)
		if st.repo != "" && a.exists(st.repo+"/.git/MERGE_HEAD") == false {
			z.commitAt(a, st.repo, "later.txt")
		} else {
			a.write("later.txt", z.mark())
		}
		_, _ = a.s.Flush(ctx, testNS)
		_, _ = s.s.Apply(ctx, testNS)
		if mode == "more and restart" {
			s.restart()
			_, _ = s.s.Apply(ctx, testNS)
		}
	case "server works":
		_, _ = s.s.Apply(ctx, testNS)
		_, _ = s.s.Flush(ctx, testNS)
		s.write("server.txt", z.mark())
		if st.repo != "" {
			s.write(st.repo+"/by-server.txt", z.mark())
			if s.exists(st.repo + "/gone.txt") {
				del, _ = s.read(st.repo + "/gone.txt")
				s.remove(st.repo + "/gone.txt")
			}
			_, e1 := s.tryGit(st.repo, "add", "-A")
			_, e2 := s.tryGit(st.repo, "commit", "-q", "-m", "by the server")
			if e1 == nil && e2 == nil {
				mine = s.gitIn(st.repo, "rev-parse", "HEAD")
			}
		}
		_, _ = s.s.Flush(ctx, testNS)
		_, _ = s.s.Apply(ctx, testNS)
	case "kill in the middle":
		z.disk[s].left.Store(-1)
		var n atomic.Int64
		at := make(chan struct{})
		s.onGetBlob(func(string) error {
			if n.Add(1) == k+1 {
				_ = zzCopyState(s, saved)
				close(at)
				time.Sleep(50 * time.Millisecond)
			}
			return nil
		})
		done := make(chan struct{})
		go func() { defer close(done); _, _ = s.s.Apply(ctx, testNS) }()
		select {
		case <-at:
			s.stop()
			<-done
			s.onGetBlob(nil)
			z.kill(s, saved)
		case <-done:
			s.onGetBlob(nil)
		}
	}
	errs := z.settle()
	if len(errs) > 0 {
		wrong = append(wrong, "NOT AT REST: "+strings.Join(errs, "; "))
	}
	wrong = append(wrong, z.wrong(nil)...)
	if mode != "server works" {
		wrong = append(wrong, zzGitSame(z, a, s)...)
	}
	now := z.texts()
	if mine != "" {
		for _, d := range z.devs {
			if out, err := d.tryGit(st.repo, "for-each-ref", "--contains", mine); err != nil || out == "" {
				wrong = append(wrong, fmt.Sprintf("LOST: the server's commit is in no branch on %s: %v %s", d.name, err, out))
			}
			if out, err := d.tryGit(st.repo, "fsck", "--connectivity-only"); err != nil {
				wrong = append(wrong, fmt.Sprintf("GIT: fsck on %s: %v %s", d.name, err, out))
			}
		}
		if at := now[strings.TrimSpace(del)]; del != "" && len(at) > 0 {
			wrong = append(wrong, fmt.Sprintf("BACK: deleted on the server and committed, and it is at %q", at))
		}
	}
	_ = had
	return wrong
}

func TestZZGit(t *testing.T) {
	zzFree(t)
	part, of := 0, 1
	if s := os.Getenv("ZZ_PART"); s != "" {
		fmt.Sscanf(s, "%d/%d", &part, &of)
	}
	only := os.Getenv("ZZ_ONLY")
	sem := make(chan struct{}, max(4, runtime.GOMAXPROCS(0))*2)
	var ran, red atomic.Int64
	t.Cleanup(func() { fmt.Printf("RESULT git stories: %d played, %d red\n", ran.Load(), red.Load()) })
	i := 0
	for _, st := range zzStories() {
		for _, mode := range zzModes {
			for _, k := range []int64{0, 1, 2, 3, 5, 8, 12, 17, 24, 33, 45} {
				i++
				name := fmt.Sprintf("%s/%s/%d", st.name, mode, k)
				if i%of != part || only != "" && !strings.HasPrefix(name, only) {
					continue
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					sem <- struct{}{}
					defer func() { <-sem }()
					z := newZZ(t)
					wrong := z.play(st, k, mode)
					ran.Add(1)
					if len(wrong) > 0 {
						red.Add(1)
						t.Errorf("%s\n- %s", name, strings.Join(wrong, "\n- "))
					}
				})
			}
		}
	}
}

// ---- 3. The kept stories, each a few times ----

func TestZZKept(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(cmpOr(os.Getenv("KEPT_DIR"), "testdata/zzkept"), "*.txt"))
	if os.Getenv("ZZ_KEPT") == "" || len(files) == 0 {
		t.Skip()
	}
	times, _ := strconv.Atoi(os.Getenv("ZZ_KEPT"))
	real := diskFree
	diskFree = func(l *localFS) (int64, error) {
		if free, ok := stormDisks.Load(l.root); ok && free.(*atomic.Int64).Load() >= 0 {
			return free.(*atomic.Int64).Load(), nil
		}
		return real(l)
	}
	t.Cleanup(func() { diskFree = real })
	sem := make(chan struct{}, 6)
	var wg gosync.WaitGroup
	var reds atomic.Int64
	for _, f := range files {
		seed, steps := zzRead(t, f)
		for range times {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if w := serverStorm(t, seed, stormHow{whole: true}, steps); len(w.wrong) > 0 {
					reds.Add(1)
					fmt.Printf("KEPT RED %d: %s\n", seed, strings.Join(w.wrong, " | "))
				}
			}()
		}
	}
	wg.Wait()
	fmt.Printf("RESULT kept, mut=%q hard=%v: %d stories x %d, %d runs red\n", zzMuts, zzHard, len(files), times, reds.Load())
}

// TestZZSeeds plays the stories of single seeds, each a few times.
func TestZZSeeds(t *testing.T) {
	list := strings.Fields(os.Getenv("ZZ_SEEDS"))
	if len(list) == 0 {
		t.Skip()
	}
	real := diskFree
	diskFree = func(l *localFS) (int64, error) {
		if free, ok := stormDisks.Load(l.root); ok && free.(*atomic.Int64).Load() >= 0 {
			return free.(*atomic.Int64).Load(), nil
		}
		return real(l)
	}
	t.Cleanup(func() { diskFree = real })
	for _, x := range list {
		seed, _ := strconv.ParseUint(x, 10, 64)
		for range 3 {
			w := serverStorm(t, seed, stormHow{whole: true}, nil)
			fmt.Printf("SEED %d: %d wrong %s\n", seed, len(w.wrong), strings.Join(w.wrong, " | "))
		}
	}
}

// zzLook is called when a storm is red, before its devices stop.
var zzLook func(w *world)

var zzLookOnce gosync.Map

func init() {
	if os.Getenv("ZZ_LOOK") == "" {
		return
	}
	zzLook = func(w *world) {
		var b strings.Builder
		hub := w.hub()
		for _, d := range w.devs {
			files, _ := d.s.Unsent(testNS)
			for _, f := range files {
				if !f.Held {
					continue
				}
				fmt.Fprintf(&b, "%s HOLDS %s\n", d.name, f.Path)
				g, inner, _ := gitDirOf(f.Path)
				if i := strings.Index(inner, "/refs/"); i > 0 {
					g = joinPath(g, inner[:i])
				}
				for _, o := range w.devs {
					text, there := o.read(f.Path)
					out, err := o.tryGit("", "--git-dir="+o.abs(g), "cat-file", "-t", strings.TrimSpace(text))
					n := 0
					_ = filepath.WalkDir(o.abs(g), func(at string, de os.DirEntry, err error) error {
						if err == nil && !de.IsDir() {
							n++
						}
						return nil
					})
					head, _ := o.read(g + "/HEAD")
					fmt.Fprintf(&b, "  %s: ref %v %q, commit: %q %v, %d files in %s, HEAD %q\n", o.name, there, text, out, err, n, g, head)
				}
				n := 0
				for p := range hub {
					if inOrAt(p, g) {
						n++
					}
				}
				if ref, _ := d.read(f.Path); ref != "" {
					for _, o := range w.devs {
						object, named := zzWhere(o, strings.TrimSpace(ref))
						fmt.Fprintf(&b, "  WHERE %s on %s: object in %q, in a branch in %q\n", strings.TrimSpace(ref), o.name, object, named)
					}
				}
				e, there := hub[f.Path]
				fmt.Fprintf(&b, "  hub: ref %v %q, %d entries in %s\n", there, w.text(e), n, g)
				for p := range hub {
					if inOrAt(p, g) && !strings.Contains(p, "/objects/") {
						fmt.Fprintf(&b, "    hub has %s v%d by %s\n", p, hub[p].Version, hub[p].DeviceID)
					}
				}
			}
			for _, x := range d.report().Warnings {
				fmt.Fprintf(&b, "%s WARNS %s %v\n", d.name, x.Code, x.Details)
			}
		}
		fmt.Printf("LOOK %s\n%s", strings.Join(w.wrong, " | "), b.String())
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func zzRead(t *testing.T, f string) (seed uint64, steps []act) {
	data, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(data), "\n") {
		if _, s, ok := strings.Cut(l, "LUNAFOLD_TEST_SEED="); ok {
			seed, _ = strconv.ParseUint(strings.Fields(s)[0], 10, 64)
		}
		var n int
		f := strings.Fields(l)
		if len(f) < 4 || !slices.Contains([]string{"Ada", "Bob", "srv"}, f[1]) {
			continue
		}
		q := strings.IndexByte(l, '"')
		what := strings.TrimSpace(l[strings.Index(l, f[1])+3 : q])
		a1, err := strconv.QuotedPrefix(l[q:])
		if err != nil {
			t.Fatal(l, err)
		}
		rest := strings.TrimSpace(l[q+len(a1):])
		b1, err := strconv.QuotedPrefix(rest)
		if err != nil {
			t.Fatal(l, err)
		}
		fmt.Sscanf(strings.TrimSpace(rest[len(b1):]), "#%d", &n)
		x, _ := strconv.Unquote(a1)
		y, _ := strconv.Unquote(b1)
		steps = append(steps, act{slices.Index([]string{"Ada", "Bob", "srv"}, f[1]), what, x, y, n})
	}
	return seed, steps
}

// ---- 4. A server with a list that gets the whole folder ----

func TestZZFromAListToAll(t *testing.T) {
	for _, how := range []string{"own repository", "own files", "own repository, other branch name"} {
		t.Run(how, func(t *testing.T) {
			if os.Getenv("ZZ_LISTBOOK") == "" {
				withoutBook(t, "a server with a list of projects")
			}
			zzFree(t)
			z := newZZ(t)
			a := z.dev("Ada", contract.DeviceLaptop)
			z.repoAt(a, "app")
			z.repoAt(a, "play")
			hers := z.commitAt(a, "play", "ada.txt")
			a.write("docs/d.txt", z.mark())
			for range 3 {
				z.round(a)
			}
			s := z.dev("Srv", contract.DeviceMachine, withUsed())
			if err := s.s.Use(testCtx(t), testNS, "app"); err != nil {
				t.Fatal(err)
			}
			his := ""
			switch how {
			case "own files":
				s.write("play/first.txt", z.mark())
				s.write("play/own.txt", z.mark())
				s.write("docs/d.txt", z.mark())
			default:
				z.repoAt(s, "play")
				if strings.Contains(how, "branch") {
					s.gitIn("play", "branch", "-m", "main", "server")
				}
				his = z.commitAt(s, "play", "server.txt")
				s.write("play/dirty.txt", z.mark())
			}
			for range 3 {
				z.round(s)
				z.clk.Advance(gitRetry)
			}
			before := z.texts()
			t.Logf("projects before: %q, texts %d", s.projects(), len(before))
			s.stop()
			s.cfg.onlyUsed = false
			s.start()
			errs := z.settle()
			after := z.texts()
			for m, at := range before {
				if len(after[m]) == 0 {
					t.Errorf("LOST: %s was at %q and is nowhere now", m, at)
				}
			}
			for _, x := range z.wrong(nil) {
				t.Errorf("DIFFERENT: %s", x)
			}
			if len(errs) > 0 {
				t.Errorf("NOT AT REST: %q", errs)
			}
			for who, id := range map[string]string{"Ada": hers, "the server": his} {
				if id == "" {
					continue
				}
				found := []string{}
				for _, d := range z.devs {
					for _, r := range d.stormLook().repos {
						if out, err := d.tryGit(r, "for-each-ref", "--contains", id, "--format=%(refname)"); err == nil && out != "" {
							found = append(found, d.name+":"+r+" "+strings.ReplaceAll(out, "\n", ","))
						}
					}
				}
				t.Logf("the commit of %s is in %q", who, found)
				if len(found) == 0 {
					t.Errorf("LOST: the commit of %s is in no branch anywhere", who)
				}
			}
			for _, d := range z.devs {
				if out, err := d.tryGit("play", "fsck", "--connectivity-only"); err != nil {
					t.Errorf("GIT: fsck on %s: %v %s", d.name, err, out)
				}
			}
		})
	}
}

// A repository of its own stands on the device at a name that the hub has, when it gets the whole folder for the first time.
func TestZZOwnRepositoryBefore(t *testing.T) {
	zzFree(t)
	for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		for _, book := range []bool{true, false} {
			for _, late := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s,book=%v,server commits after ada=%v", kind, book, late), func(t *testing.T) {
					if !book {
						withoutBook(t, "as a server with a list")
					}
					z := newZZ(t)
					a := z.dev("Ada", contract.DeviceLaptop)
					z.repoAt(a, "play")
					hers := z.commitAt(a, "play", "ada.txt")
					for range 3 {
						z.round(a)
					}
					his := ""
					s := z.dev("Srv", kind, withBefore(func(d *device) {
						z.repoAt(d, "play")
						his = z.commitAt(d, "play", "server.txt")
						d.write("play/dirty.txt", z.mark())
					}))
					before := z.texts()
					if late {
						hers = z.commitAt(a, "play", "later.txt")
					}
					errs := z.settle()
					after := z.texts()
					for m, at := range before {
						if len(after[m]) == 0 {
							t.Errorf("LOST: %s was at %q and is nowhere now", m, at)
						}
					}
					if len(errs) > 0 {
						t.Errorf("NOT AT REST: %q", errs)
					}
					for _, x := range z.wrong(nil) {
						t.Errorf("DIFFERENT: %s", x)
					}
					for _, d := range []*device{a, s} {
						refs, _ := d.tryGit("play", "for-each-ref", "--format=%(refname) %(objectname:short)")
						t.Logf("%s: hers %s his %s: %s", d.name, hers[:7], his[:7], strings.ReplaceAll(refs, "\n", " | "))
						for who, id := range map[string]string{"Ada": hers, "the server": his} {
							out, err := d.tryGit("play", "for-each-ref", "--contains", id, "--format=%(refname)")
							if err != nil || out == "" {
								in, _ := d.tryGit("play", "cat-file", "-t", id)
								log, _ := d.tryGit("play", "reflog", "--all")
								t.Errorf("LOST: the commit of %s is in no branch on %s (object: %q, reflog has it: %v): %v %s", who, d.name, in, strings.Contains(log, id[:7]), err, out)
							}
						}
						for _, w := range d.report().Warnings {
							t.Logf("%s warns %s: %s", d.name, w.Code, w.Message)
						}
					}
				})
			}
		}
	}
}

// ---- 5. A server that was off, and whose files changed meanwhile ----

func TestZZOffForDays(t *testing.T) {
	zzFree(t)
	for _, expired := range []bool{false, true} {
		for _, k := range []int64{-1, 0, 3, 9} {
			t.Run(fmt.Sprintf("expired=%v,room=%d", expired, k), func(t *testing.T) {
				z := newZZ(t)
				a, s := z.dev("Ada", contract.DeviceLaptop), z.dev("Srv", contract.DeviceMachine)
				z.repoAt(a, "app")
				z.repoAt(a, "lib")
				for i := range 5 {
					a.write(fmt.Sprintf("docs/d%d.txt", i), z.mark())
				}
				a.gitIn("app", "worktree", "add", "-q", "-b", "fix", a.abs("app-fix"))
				z.commitAt(a, "app-fix", "fixed.txt")
				if errs := z.settle(); len(errs) > 0 {
					t.Fatal(errs)
				}
				s.stop()
				// The computer goes on for days.
				a.write(".gitignore", "out/\n")
				hers := z.commitAt(a, "app", "ada.txt")
				a.gitIn("app", "worktree", "remove", "--force", a.abs("app-fix"))
				a.remove("docs/d0.txt")
				a.write("docs/d1.txt", z.mark())
				a.mv("lib", "library")
				a.write("docs/d3.txt", z.mark())
				// Commands on the server go on, too, without Lunafold.
				his := z.commitAt(s, "app", "server.txt")
				edit, own := z.mark(), z.mark()
				s.write("docs/d1.txt", edit)
				s.write("docs/own.txt", own)
				s.remove("docs/d2.txt")
				edit4 := z.mark()
				s.write("lib/src/main.txt", edit4)
				tree := z.mark()
				s.write("app-fix/dirty.txt", tree)
				for range 4 {
					z.round(a)
					z.clk.Advance(time.Hour)
				}
				z.disk[s].left.Store(k)
				if expired {
					s.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed is older than the retained log"))
				}
				s.start()
				for range 3 {
					z.round(s)
					z.clk.Advance(gitRetry)
				}
				errs := z.settle()
				if len(errs) > 0 {
					t.Errorf("NOT AT REST: %q", errs)
				}
				now := z.texts()
				for what, m := range map[string]string{"the edit of d1": edit, "own.txt": own, "the edit in lib": edit4, "the dirty file in the worktree": tree} {
					at := now[strings.TrimSpace(m)]
					t.Logf("%s is at %q", what, at)
					if len(at) < 2 {
						t.Errorf("LOST: %s is only at %q", what, at)
					}
				}
				for _, p := range []string{"docs/d0.txt", "docs/d2.txt"} {
					for _, d := range z.devs {
						if d.exists(p) {
							t.Errorf("BACK: %s on %s", p, d.name)
						}
					}
				}
				for who, id := range map[string]string{"Ada": hers, "the server": his} {
					for _, d := range z.devs {
						if out, err := d.tryGit("app", "for-each-ref", "--contains", id); err != nil || out == "" {
							t.Errorf("LOST: the commit of %s is in no branch on %s: %v %s", who, d.name, err, out)
						}
					}
				}
				for _, x := range z.wrong(nil) {
					t.Errorf("DIFFERENT: %s", x)
				}
			})
		}
	}
}

// ---- 6. A command writes while everything comes ----

func TestZZWritesWhileAllComes(t *testing.T) {
	zzFree(t)
	for round := range 12 {
		t.Run(fmt.Sprint(round), func(t *testing.T) {
			t.Parallel()
			z := newZZ(t)
			a := z.dev("Ada", contract.DeviceLaptop)
			for i := range 4 {
				z.repoAt(a, fmt.Sprintf("p%d", i))
			}
			for i := range 60 {
				a.write(fmt.Sprintf("data/%d/f%d.txt", i%6, i), z.mark())
			}
			for range 3 {
				z.round(a)
			}
			s := z.c.device("Srv", contract.DeviceMachine, withClock(z.clk), withBefore(func(d *device) {}), withFiles(map[string]string{"data/1/f1.txt": "tok-9001-\n", "p1/first.txt": "tok-9002-\n"}))
			disk := &zzDisk{}
			disk.left.Store(-1)
			z.devs, z.disk[s] = append(z.devs, s), disk
			stop := make(chan struct{})
			var wg gosync.WaitGroup
			wg.Add(1)
			wrote := map[string]string{}
			go func() {
				defer wg.Done()
				for n := 0; ; n++ {
					select {
					case <-stop:
						return
					default:
					}
					p, m := fmt.Sprintf("data/%d/f%d.txt", n%6, n%60), fmt.Sprintf("tok-%d-\n", 10000+n)
					if n%3 == 0 {
						p = fmt.Sprintf("p%d/run-%d.txt", n%4, n)
					}
					if os.MkdirAll(filepath.Dir(s.abs(p)), 0o755) == nil && os.WriteFile(s.abs(p), []byte(m), 0o644) == nil {
						wrote[p] = m
					}
					time.Sleep(time.Duration(round) * time.Millisecond / 2)
				}
			}()
			for range 3 + round%3 {
				z.round(s)
				z.round(a)
			}
			close(stop)
			wg.Wait()
			last := map[string]string{}
			for p := range wrote {
				last[p], _ = s.read(p)
			}
			if errs := z.settle(); len(errs) > 0 {
				t.Errorf("NOT AT REST: %q", errs)
			}
			now := z.texts()
			for p, m := range wrote {
				if at := now[strings.TrimSpace(m)]; len(at) < 2 {
					t.Errorf("LOST: %q, written last into %s, is at %q (the file said %q)", m, p, at, last[p])
				}
			}
			for i := 1; i <= z.n; i++ {
				if m := fmt.Sprintf("tok-%d-", i); len(now[m]) < 2 {
					if hist := z.c.base; hist != nil {
						t.Logf("%s of the computer is at %q (perhaps written over by the command)", m, now[m])
					}
				}
			}
			for _, x := range z.wrong(nil) {
				t.Errorf("DIFFERENT: %s", x)
			}
		})
	}
}

// ---- 7. A disk that is really full ----

func TestZZRealDisk(t *testing.T) {
	small := os.Getenv("ZZ_SMALL")
	if small == "" {
		t.Skip()
	}
	var sfs unix.Statfs_t
	if err := unix.Statfs(small, &sfs); err != nil || int64(sfs.Blocks)*int64(sfs.Bsize) > 1<<30 {
		t.Fatalf("%s is on a disk of %d blocks, %v: only a small one is filled", small, sfs.Blocks, err)
	}
	only := os.Getenv("ZZ_ONLY")
	ran, reds := 0, 0
	defer func() { fmt.Printf("RESULT real disk: %d played, %d red\n", ran, reds) }()
	end := time.Now().Add(9 * time.Minute)
	for _, left := range []int64{0, 8, 24, 48, 96, 160, 256, 400} { // KB
		for _, st := range zzStories() {
			for _, mode := range []string{"room", "restart", "server works", "server frees room"} {
				name := fmt.Sprintf("%s/%s/%dKB", st.name, mode, left)
				if only != "" && !strings.HasPrefix(name, only) || time.Now().After(end) {
					continue
				}
				t.Run(name, func(t *testing.T) {
					ran++
					if wrong := zzReal(t, small, st, mode, left<<10); len(wrong) > 0 {
						reds++
						t.Errorf("%s\n- %s", name, strings.Join(wrong, "\n- "))
					}
				})
			}
		}
	}
}

func zzReal(t *testing.T, small string, st zzStory, mode string, left int64) (wrong []string) {
	dir, err := os.MkdirTemp(small, "d")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	z := newZZ(t)
	a := z.dev("Ada", contract.DeviceLaptop)
	s := z.c.device("Srv", contract.DeviceMachine, withClock(z.clk), withRoot(filepath.Join(dir, "Srv")), withBefore(func(d *device) {
		d.stateDir = filepath.Join(dir, "state")
		_ = os.MkdirAll(d.stateDir, 0o700)
	}))
	defer s.stop()
	disk := &zzDisk{}
	disk.left.Store(-1)
	z.devs, z.disk[s] = append(z.devs, s), disk
	st.before(z, a)
	a.write("big/old.bin", strings.Repeat(z.mark(), 9000)) // some 80 KB that a person can delete
	if errs := z.settle(); len(errs) > 0 {
		return []string{"SETUP: " + strings.Join(errs, "; ")}
	}
	st.act(z, a)
	a.write("much/new.bin", strings.Repeat("new-bytes-", 20000))
	ctx := testCtx(t)
	for range 3 {
		if _, err := a.s.Flush(ctx, testNS); err == nil {
			break
		}
	}
	ballast := filepath.Join(dir, "ballast")
	f, err := os.Create(ballast)
	if err != nil {
		t.Fatal(err)
	}
	free, _ := s.s.engine(testNS).fs.freeBytes()
	block := make([]byte, 4096)
	for n := int64(0); n < free-left; n += int64(len(block)) {
		if _, err := f.Write(block); err != nil {
			break
		}
	}
	_ = f.Close()
	for range 2 {
		_, _ = s.s.Apply(ctx, testNS)
		_, _ = s.s.Flush(ctx, testNS)
		z.clk.Advance(3 * gitRetry)
	}
	mine, deleted := "", false
	switch mode {
	case "restart":
		s.restart()
		_, _ = s.s.Apply(ctx, testNS)
	case "server works":
		if err := os.WriteFile(s.abs("server.txt"), []byte("tok-7001-\n"), 0o644); err != nil {
			_ = os.Remove(s.abs("server.txt"))
		}
		if st.repo != "" {
			_, _ = s.tryGit(st.repo, "commit", "-q", "--allow-empty", "-m", "by the server")
			if by, _ := s.tryGit(st.repo, "log", "-1", "--format=%s"); by == "by the server" {
				mine, _ = s.tryGit(st.repo, "rev-parse", "HEAD")
			}
		}
		_, _ = s.s.Flush(ctx, testNS)
	case "server frees room":
		s.remove("big")
		deleted = true
		_, _ = s.s.Flush(ctx, testNS)
		_, _ = s.s.Apply(ctx, testNS)
	}
	_ = os.Remove(ballast)
	z.clk.Advance(61 * time.Minute)
	errs := z.settle()
	if len(errs) > 0 {
		wrong = append(wrong, "NOT AT REST: "+strings.Join(errs, "; "))
	}
	wrong = append(wrong, z.wrong(nil)...)
	if mode != "server works" {
		wrong = append(wrong, zzGitSame(z, a, s)...)
	}
	if deleted {
		for _, d := range z.devs {
			if d.exists("big/old.bin") {
				wrong = append(wrong, "BACK: big/old.bin, deleted on the server to have room, is back on "+d.name)
			}
		}
	}
	if mine != "" {
		for _, d := range z.devs {
			if out, err := d.tryGit(st.repo, "for-each-ref", "--contains", mine); err != nil || out == "" {
				wrong = append(wrong, fmt.Sprintf("LOST: the server's commit is in no branch on %s: %v %s", d.name, err, out))
			}
		}
	}
	return wrong
}

var _ = context.Background
