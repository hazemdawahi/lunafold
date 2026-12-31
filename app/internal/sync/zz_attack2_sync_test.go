//go:build linux

package sync

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The line goes while the bytes of a new .gitignore are on their way. No disk is full. The person works on without a line.
func TestZZLineGoes(t *testing.T) {
	zzFree(t)
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, file := range []string{".gitignore", ".lunafoldignore", "other.txt"} {
			for _, mode := range []string{"plain", "restart", "only the bytes fail", "full disk", "full disk, restart"} {
				t.Run(fmt.Sprintf("%s/%s/%s", kind, file, mode), func(t *testing.T) {
					z := newZZ(t)
					a, b := z.dev("Ada", contract.DeviceLaptop), z.dev("Bea", kind)
					z.repoAt(a, "app")
					for _, p := range []string{"a.txt", "c.txt", "work/d.txt", "work/deep/e.txt", "keep.txt"} {
						a.write(p, z.mark())
					}
					a.write("app/.git/MERGE_HEAD", a.gitIn("app", "rev-parse", "HEAD")+"\n")
					if errs := z.settle(); len(errs) > 0 {
						t.Fatal(errs)
					}
					a.write(file, "out/\n")
					z.round(a)
					var cut atomic.Bool
					b.st.mu.Lock()
					b.st.onAsk = func() error {
						if cut.Load() {
							return routerDown()
						}
						return nil
					}
					b.st.mu.Unlock()
					full := strings.HasPrefix(mode, "full disk")
					if full {
						z.disk[b].left.Store(0)
					}
					b.onGetBlob(func(string) error {
						if full {
							return nil
						}
						cut.Store(mode != "only the bytes fail")
						return routerDown()
					})
					_, err := b.s.Apply(testCtx(t), testNS)
					if b.exists(file) {
						t.Fatal("it came: this proves nothing")
					}
					t.Logf("the pull ended with %v", err)
					z.round(b)
					// The person deletes, edits, moves; git ends its merge.
					mine := z.mark()
					b.remove("a.txt")
					b.write("c.txt", mine)
					b.mv("work", "job")
					b.remove("app/.git/MERGE_HEAD")
					z.round(b)
					if strings.HasSuffix(mode, "restart") {
						b.restart()
						z.round(b)
					}
					z.clk.Advance(3 * gitRetry)
					z.round(b)
					cut.Store(false)
					b.onGetBlob(nil)
					if errs := z.settle(); len(errs) > 0 {
						t.Errorf("NOT AT REST: %q", errs)
					}
					for _, p := range []string{"a.txt", "work/d.txt", "work/deep/e.txt", "app/.git/MERGE_HEAD"} {
						if _, there := z.c.entry(p); there || a.exists(p) || b.exists(p) {
							t.Errorf("BACK: %s (hub %v, Ada %v, Bea %v)", p, there, a.exists(p), b.exists(p))
						}
					}
					for _, p := range []string{"job/d.txt", "job/deep/e.txt"} {
						if !a.exists(p) || !b.exists(p) {
							t.Errorf("LOST: %s (Ada %v, Bea %v)", p, a.exists(p), b.exists(p))
						}
					}
					if at := z.texts()[strings.TrimSpace(mine)]; fmt.Sprint(at) != "[Ada:c.txt Bea:c.txt]" {
						t.Errorf("EDIT: Bea's text is at %q", at)
					}
				})
			}
		}
	}
}

// zzGits are all .git folders and those of submodules on a device.
func zzGits(d *device) (out []string) {
	_ = filepath.WalkDir(d.root, func(at string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() && de.Name() == "HEAD" {
			if _, err := os.Stat(filepath.Join(filepath.Dir(at), "config")); err == nil {
				p, _ := filepath.Rel(d.root, filepath.Dir(at))
				out = append(out, p)
			}
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// zzWhere says where commit id is on d: as an object, and in a ref.
func zzWhere(d *device, id string) (object, named []string) {
	for _, g := range zzGits(d) {
		if out, err := d.tryGit("", "--git-dir="+d.abs(g), "cat-file", "-t", id); err == nil && strings.HasPrefix(out, "commit") {
			object = append(object, g)
		}
		if out, err := d.tryGit("", "--git-dir="+d.abs(g), "for-each-ref", "--contains", id, "--format=%(refname)"); err == nil && out != "" {
			named = append(named, g+" "+strings.ReplaceAll(out, "\n", ","))
		}
	}
	return object, named
}

// A repository moves on the server while objects of it wait for room: is each commit in a branch somewhere, on both?
func TestZZMovedWhileObjectsWait(t *testing.T) {
	zzFree(t)
	var ran, lost, broken atomic.Int64
	t.Cleanup(func() {
		fmt.Printf("RESULT moved while objects wait: %d played, %d lost a commit, %d with a broken repository\n", ran.Load(), lost.Load(), broken.Load())
	})
	for _, first := range []bool{true, false} { // the whole project is new to the server, or only its last commits
		for _, moves := range []string{"no", "server", "server, and Ada commits", "server, restart"} {
			for _, k := range []int64{0, 1, 2, 4, 7, 11, 16, 22, 30, 40} {
				t.Run(fmt.Sprintf("new=%v/%s/%d", first, moves, k), func(t *testing.T) {
					t.Parallel()
					z := newZZ(t)
					a, s := z.dev("Ada", contract.DeviceLaptop), z.dev("Srv", contract.DeviceMachine)
					a.write("readme.txt", z.mark())
					ids := map[string]string{}
					make := func() {
						z.repoAt(a, "lib")
						z.repoAt(a, "solo")
						a.gitIn("solo", "-c", "protocol.file.allow=always", "submodule", "add", "-q", a.abs("lib"), "vendor/lib")
						a.gitIn("solo", "commit", "-q", "-m", "a submodule")
					}
					if !first {
						make()
					}
					if errs := z.settle(); len(errs) > 0 {
						t.Fatal(errs)
					}
					if first {
						make()
					}
					ids["the project"] = z.commitAt(a, "solo", "one.txt")
					ids["the submodule"] = z.commitAt(a, "solo/vendor/lib", "sub.txt")
					ids["the library"] = z.commitAt(a, "lib", "more.txt")
					for range 2 {
						z.round(a)
					}
					z.disk[s].left.Store(k)
					_, _ = s.s.Apply(testCtx(t), testNS)
					_, _ = s.s.Flush(testCtx(t), testNS)
					if strings.HasPrefix(moves, "server") && s.exists("solo") {
						s.mv("solo", "work")
						z.round(s)
						if strings.Contains(moves, "Ada") {
							ids["the later one"] = z.commitAt(a, "solo", "later.txt")
							z.round(a)
						}
						if strings.Contains(moves, "restart") {
							s.restart()
							z.round(s)
						}
						z.round(s)
					}
					if errs := z.settle(); len(errs) > 0 {
						t.Errorf("NOT AT REST: %q", errs)
					}
					ran.Add(1)
					for what, id := range ids {
						for _, d := range z.devs {
							if object, named := zzWhere(d, id); len(named) == 0 {
								lost.Add(1)
								t.Errorf("LOST: the commit of %s is in no branch on %s, its object is in %q", what, d.name, object)
							}
						}
					}
					bad := []string{}
					for _, d := range z.devs {
						for _, g := range zzGits(d) {
							if out, err := d.tryGit("", "--git-dir="+d.abs(g), "fsck", "--connectivity-only"); err != nil {
								bad = append(bad, fmt.Sprintf("%s:%s %s", d.name, g, strings.ReplaceAll(out, "\n", "; ")))
							}
						}
						for _, w := range d.report().Warnings {
							bad = append(bad, fmt.Sprintf("   %s says %s %v", d.name, w.Code, w.Details))
						}
					}
					if fmt.Sprint(bad) != "[]" && strings.Contains(strings.Join(bad, ""), " missing ") {
						broken.Add(1)
						t.Logf("BROKEN: %s", strings.Join(bad, "\n"))
					}
					for _, x := range z.wrong(func(p string) bool { return strings.Contains(p, "/.git/") }) {
						t.Errorf("DIFFERENT: %s", x)
					}
				})
			}
		}
	}
}
