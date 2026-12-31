package sync

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// textsOf are the files of a device by path, with the name in their first bytes.
func (d *device) textsOf() map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(d.root, func(p string, en os.DirEntry, err error) error {
		if err != nil || !en.Type().IsRegular() {
			return nil
		}
		b, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(d.root, p)
		s := string(b)
		out[filepath.ToSlash(rel)] = fmt.Sprintf("%.24s…%d", s, len(s))
		return nil
	})
	return out
}

func (d *device) holds(text string) string {
	want := fmt.Sprintf("%.24s…%d", text, len(text))
	for p, s := range d.textsOf() {
		if s == want {
			return p
		}
	}
	return ""
}

func (d *device) sayings() (out []string) {
	for _, w := range d.report().Warnings {
		out = append(out, fmt.Sprint(w.Code, " ", w.Details))
	}
	return out
}

// A file grew over the limit on Alpha, or was new and over it. Then the other computer does something to that place, or to what is around it.
func TestAttackOverTheLimitAndAnother(t *testing.T) {
	for _, new := range []bool{false, true} {
		for name, does := range map[string]func(b *device){
			"edits it":                func(b *device) { b.write("p/d/log.txt", "an edit on Beta") },
			"deletes it":              func(b *device) { b.remove("p/d/log.txt") },
			"deletes the folder":      func(b *device) { b.remove("p/d") },
			"makes it a folder":       func(b *device) { b.remove("p/d/log.txt"); b.write("p/d/log.txt/in.txt", "in the folder") },
			"moves the folder":        func(b *device) { _ = os.Rename(b.abs("p/d"), b.abs("p/e")) },
			"moves it":                func(b *device) { _ = os.Rename(b.abs("p/d/log.txt"), b.abs("p/d/log-2.txt")) },
			"makes the folder a file": func(b *device) { b.remove("p/d"); b.write("p/d", "a file") },
			"deletes the project":     func(b *device) { b.remove("p") },
		} {
			for _, restart := range []bool{false, true} {
				t.Run(fmt.Sprint(name, ", new ", new, ", restart ", restart), func(t *testing.T) {
					tiny(t, 2*gb, 4*gb)
					c := newCluster(t)
					a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"p/d/other.txt": "other", "p/main.py": "print()", "z/keep.txt": "keep"}))
					if !new {
						a.write("p/d/log.txt", "the first version")
					}
					a.flush()
					b := c.device("Beta", contract.DeviceLaptop)
					b.apply()
					large := text("grown on Alpha", 5*gb)
					a.write("p/d/log.txt", large)
					a.rescan()
					does(b)
					b.flush()
					if restart {
						a.restart()
					}
					a.apply()
					a.rescan()
					a.apply()
					at := a.holds(large)
					t.Logf("the large text is at %q\nAlpha %v\nBeta %v\nAlpha says %q", at, a.textsOf(), b.textsOf(), a.sayings())
					if at == "" {
						t.Fatalf("LOST: the large text is on no disk")
					}
					if got := a.stays()[at]; got.Details["rule"] != "maxFileBytes" {
						t.Errorf("SILENT: %s is only here and nobody says so: %+v", at, a.stays())
					}
					// Beta must not think of itself as whole while its own text is overruled: both have the same of all else.
					b.apply()
					for p, s := range b.textsOf() {
						if h := a.textsOf()[p]; h != s && p != at {
							t.Errorf("Beta has %s as %s, Alpha as %q", p, s, h)
						}
					}
				})
			}
		}
	}
}

// What the person of the computer does with a file over the limit.
func TestAttackOverTheLimitAndItsPerson(t *testing.T) {
	large := text("grown on Alpha", 5*gb)
	for name, does := range map[string]func(a *device){
		"renames it":              func(a *device) { _ = os.Rename(a.abs("p/d/log.txt"), a.abs("p/d/log-2.txt")) },
		"renames it over another": func(a *device) { _ = os.Rename(a.abs("p/d/log.txt"), a.abs("p/d/other.txt")) },
		"moves another over it":   func(a *device) { _ = os.Rename(a.abs("p/d/other.txt"), a.abs("p/d/log.txt")) },
		"copies it":               func(a *device) { a.write("p/d/copy.txt", large) },
		"deletes it":              func(a *device) { a.remove("p/d/log.txt") },
		"makes it a folder":       func(a *device) { a.remove("p/d/log.txt"); a.write("p/d/log.txt/in.txt", "in the folder") },
		"moves it into a new project": func(a *device) {
			a.write("q/.git/HEAD", "ref: refs/heads/main\n")
			a.write("q/x.txt", "x")
			_ = os.Rename(a.abs("p/d/log.txt"), a.abs("q/log.txt"))
		},
		"moves the folder":             func(a *device) { _ = os.Rename(a.abs("p/d"), a.abs("p/e")) },
		"moves the folder and cuts it": func(a *device) { _ = os.Rename(a.abs("p/d"), a.abs("p/e")); a.write("p/e/log.txt", "cut to its end") },
	} {
		for _, new := range []bool{false, true} {
			t.Run(fmt.Sprint(name, ", new ", new), func(t *testing.T) {
				tiny(t, 2*gb, 4*gb)
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"p/d/other.txt": "other", "p/main.py": "print()"}))
				if !new {
					a.write("p/d/log.txt", "the first version")
				}
				a.flush()
				b := c.device("Beta", contract.DeviceLaptop)
				b.apply()
				a.write("p/d/log.txt", large)
				a.rescan()
				before := b.textsOf()
				does(a)
				a.rescan()
				a.flush()
				b.apply()
				b.flush()
				a.apply()
				t.Logf("Alpha %v\nBeta had %v\nBeta has %v\nAlpha says %q", a.textsOf(), before, b.textsOf(), a.sayings())
				for p, s := range a.textsOf() {
					if strings.HasSuffix(s, fmt.Sprint("…", len(large))) {
						if got := a.stays()[p]; got.Details["rule"] != "maxFileBytes" {
							t.Errorf("SILENT: %s is only on Alpha: %+v", p, a.stays())
						}
						continue
					}
					if b.textsOf()[p] != s {
						t.Errorf("Beta has %s as %q, Alpha as %s", p, b.textsOf()[p], s)
					}
				}
				for p := range b.textsOf() {
					if _, ok := a.textsOf()[p]; !ok {
						t.Errorf("Beta still has %s, Alpha has not", p)
					}
				}
				for p := range a.stays() {
					if _, ok := a.textsOf()[p]; !ok {
						t.Errorf("Alpha names %s, which is not there", p)
					}
				}
			})
		}
	}
}

// Texts that are renamed and changed on a router without room: the others must not lose the file before the new one can come.
func TestAttackRenamedAndChangedWithoutRoom(t *testing.T) {
	for _, tc := range []struct{ n, size int }{{1, 5000}, {1, 3 * gb}, {40, 100}, {1200, 100}} {
		t.Run(fmt.Sprintf("%d files of %d bytes", tc.n, tc.size), func(t *testing.T) {
			r, h := newFullRig(t, 50*gb, func(d *device) {
				aProject(d)
				for i := range tc.n {
					d.write(fmt.Sprintf("p1/old/%d.txt", i), text(fmt.Sprint("text ", i, " "), tc.size))
				}
			})
			r.until("all", 100*time.Millisecond, 20*time.Second, r.allUp)
			h.change(func() { h.budget = 1; h.tell() })
			for i := range tc.n {
				from, to := r.d.abs(fmt.Sprintf("p1/old/%d.txt", i)), r.d.abs(fmt.Sprintf("p1/new/%d.txt", i))
				_ = os.MkdirAll(filepath.Dir(to), 0o755)
				if err := os.Rename(from, to); err != nil {
					t.Fatal(err)
				}
				f, err := os.OpenFile(to, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = f.WriteString("and a line")
				_ = f.Close()
			}
			_ = r.e.call(r.ctx, func(context.Context) error { r.e.fullDue = true; return nil })
			r.d.rescan()
			r.advance(20*time.Second, time.Second)
			gone, there := 0, 0
			for i := range tc.n {
				_, old := r.c.entry(fmt.Sprintf("p1/old/%d.txt", i))
				_, new := r.c.entry(fmt.Sprintf("p1/new/%d.txt", i))
				if !old && !new {
					gone++
				}
				if old {
					there++
				}
			}
			t.Logf("of %d texts the other machines have %d under the old name and %d not at all; it says %d lines, waiting %+v, error %+v", tc.n, there, gone, len(r.d.sayings()), r.d.waiting(), r.now().LastError)
			if gone > 0 {
				t.Errorf("MISSING on every other machine: %d of %d texts", gone, tc.n)
			}
		})
	}
}

// The same with a file that is large, so that it waits by itself from the start: at a full router, on a used-up day, and with room for all while
// the program is stopped between the two commits. So is a rename without an edit.
func TestAttackALargeOneRenamedAndChanged(t *testing.T) {
	for _, edit := range []bool{true, false} {
		for _, what := range []string{"no room", "room"} {
			t.Run(fmt.Sprint(what, ", edit ", edit), func(t *testing.T) {
				tiny(t, gb, 100*gb)
				r, h := newFullRig(t, 50*gb, func(d *device) {
					aProject(d)
					d.write("p1/old/model.bin", text("the model", 3*gb))
				})
				r.until("all", 100*time.Millisecond, 20*time.Second, r.allUp)
				b := r.c.device("Beta", contract.DeviceLaptop, withClock(r.clk))
				b.apply()
				if what == "no room" {
					h.change(func() { h.budget = 1; h.tell() })
				}
				from, to := r.d.abs("p1/old/model.bin"), r.d.abs("p1/new/model.bin")
				_ = os.MkdirAll(filepath.Dir(to), 0o755)
				if err := os.Rename(from, to); err != nil {
					t.Fatal(err)
				}
				if edit {
					f, err := os.OpenFile(to, os.O_APPEND|os.O_WRONLY, 0)
					if err != nil {
						t.Fatal(err)
					}
					_, _ = f.WriteString("and a line")
					_ = f.Close()
				}
				_ = r.e.call(r.ctx, func(context.Context) error { r.e.fullDue = true; return nil })
				r.d.rescan()
				missing := 0
				for range 40 { // Beta looks after each short step
					r.advance(500*time.Millisecond, 100*time.Millisecond)
					b.apply()
					got := b.textsOf()
					if got["p1/old/model.bin"] == "" && got["p1/new/model.bin"] == "" {
						missing++
					}
				}
				t.Logf("Beta had neither at %d of 40 looks; in the end %v; Beta says %q, Alpha says %q", missing, b.textsOf(), b.sayings(), r.d.sayings())
				if missing > 0 {
					t.Errorf("MISSING on Beta at %d of 40 looks", missing)
				}
			})
		}
	}
}

// A server's flush at the end of a command that wrote more than there is room for (jobs.md §13.9).
func TestAttackTheEndOfACommandWithoutRoom(t *testing.T) {
	for _, small := range []bool{false, true} {
		t.Run(fmt.Sprint("small ", small), func(t *testing.T) {
			tiny(t, gb, 100*gb)
			r, h := newFullRig(t, 3*gb, aProject)
			s := r.c.device("Box", contract.DeviceMachine, withClock(r.clk))
			size := 5 * gb
			if small {
				size = gb / 4
				h.change(func() { h.budget = h.used + 1000; h.tell() })
			}
			s.write("p1/out/model.bin", text("the result", size))
			seq, err := s.s.Flush(contract.WithFlushFolder(testCtx(t), "p1"), testNS)
			files, _, whole := contract.StaysHere(s.s, testNS)
			t.Logf("seq %d, %v; stays %+v, whole %v", seq, err, files, whole)
			if f, ok := files["p1/out/model.bin"]; err == nil && (!ok || f.Held) {
				t.Errorf("the end counts it as one that never goes: %+v", f)
			}
		})
	}
}

// git, for real: a repository whose pack is over the limit here, while the other computer commits.
func TestAttackAPackOverTheLimitAndAnother(t *testing.T) {
	tiny(t, 2*gb, 3*gb)
	git := func(d *device, args ...string) string {
		t.Helper()
		c := exec.Command("git", append([]string{"-c", "user.name=a", "-c", "user.email=a@b", "-c", "gc.auto=0", "-c", "init.defaultBranch=main"}, args...)...)
		c.Dir = d.abs("p")
		c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: git %v: %v %s", d.name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("p/a.txt", "one")
	git(a, "init", "-q")
	git(a, "add", ".")
	git(a, "commit", "-qm", "one")
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop)
	b.apply()
	// Alpha commits something that does not compress, and packs all: the pack is over the limit.
	noise := make([]byte, 5*gb)
	x := uint32(1)
	for i := range noise {
		x = x*1664525 + 1013904223
		noise[i] = byte(x >> 24)
	}
	for i := range 5 {
		if err := os.WriteFile(a.abs(fmt.Sprintf("p/n%d.bin", i)), noise[i*gb:(i+1)*gb], 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(a, "add", ".")
	git(a, "commit", "-qm", "large")
	git(a, "gc", "-q", "--prune=now")
	mine := git(a, "rev-parse", "HEAD")
	a.rescan()
	a.flush()
	b.apply()
	t.Logf("Alpha says %q", a.sayings())
	if got := git(b, "fsck", "--full"); strings.Contains(got, "missing") {
		t.Errorf("Beta's repository is broken: %s", got)
	}
	// Beta commits on top of what it has.
	b.write("p/b.txt", "of Beta")
	git(b, "add", "b.txt")
	git(b, "commit", "-qm", "of Beta")
	theirs := git(b, "rev-parse", "HEAD")
	for range 3 {
		b.rescan()
		b.flush()
		a.rescan()
		a.apply()
		a.flush()
		b.apply()
	}
	for _, d := range []*device{a, b} {
		t.Logf("%s: HEAD %s, refs %s\n%s", d.name, git(d, "rev-parse", "HEAD"), git(d, "for-each-ref"), git(d, "status", "--short"))
		git(d, "fsck", "--full")
	}
	reach := func(d *device, id string) bool {
		return strings.Contains(git(d, "rev-list", "--all"), id)
	}
	if !reach(a, mine) {
		t.Errorf("LOST: Alpha's own commit is on no branch on Alpha")
	}
	if !reach(b, theirs) {
		t.Errorf("LOST: Beta's own commit is on no branch on Beta")
	}
	// Alpha makes smaller packs: now everything goes.
	git(a, "-c", "pack.packSizeLimit=2m", "repack", "-adq")
	for range 4 {
		a.rescan()
		a.flush()
		b.apply()
		b.rescan()
		b.flush()
		a.apply()
	}
	t.Logf("Alpha says %q", a.sayings())
	for _, d := range []*device{a, b} {
		t.Logf("%s: HEAD %s, refs %s", d.name, git(d, "rev-parse", "HEAD"), git(d, "for-each-ref"))
		git(d, "fsck", "--full")
		if !reach(d, mine) || !reach(d, theirs) {
			t.Errorf("%s: has Alpha's commit %v, Beta's %v", d.name, reach(d, mine), reach(d, theirs))
		}
	}
}
