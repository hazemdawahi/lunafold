package sync

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a server never deletes (contracts/server-projects.md, section 5).

// rm -rf of a folder above two projects of which the server had one: that one goes everywhere, and all else in the folder stays.
func TestUsedRemovesAFolderAbove(t *testing.T) {
	for name, after := range map[string]func(r *usedRig){
		"gone":           func(*usedRig) {},
		"a file instead": func(r *usedRig) { r.put(r.s, "work") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/.lunafoldignore", "work/api/.git", "work/api/a.txt", "work/web/.git", "work/web/w.txt", "work/more/m.txt")
			r.use("work/api")
			r.settle()
			want := r.c.tree()
			maps.DeleteFunc(want, func(p, _ string) bool { return p == "work/api" || isUnder(p, "work/api") })
			r.rmAll(r.s, "work")
			after(r)
			r.settle()
			r.wantTree("the router", r.c.tree(), want)
			r.wantTree("the Mac", cut(r.a.contents(), nil), want)
			if d := r.s.deletes(); slices.ContainsFunc(d, func(p string) bool { return p != "work/api" && !isUnder(p, "work/api") }) {
				t.Fatalf("the server deleted %q", d)
			}
			if name == "gone" {
				r.apart()
				r.use("work/web")
				r.settle()
				r.same()
				r.wantList("work/web")
				if !r.s.exists("work/.gitignore") || !r.s.exists("work/.lunafoldignore") {
					t.Fatal("the rules of the folder did not come back")
				}
				return
			}
			r.apart("work taken")
			r.useFails("work/web", contract.CodeAlreadyExists)
			r.rename(r.s, "work", "work.txt")
			r.use("work/web")
			r.settle()
			r.same()
			r.wantList("work.txt", "work/web")
		})
	}
}

// Of a folder above two projects that are both here, only the one that went goes, and a rule file there comes back.
func TestUsedRuleFileAboveComesBack(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/lib/.git", "work/lib/l.txt", "work/web/w.txt")
	r.use("work/api")
	r.use("work/lib")
	r.settle()
	r.s.remove("work/.gitignore")
	r.s.remove(".gitignore")
	r.rmAll(r.s, "work/api")
	r.settle()
	r.wantList("work/lib")
	r.same()
	for _, p := range []string{".gitignore", "work/.gitignore"} {
		if r.c.mustEntry(p); !r.s.exists(p) {
			t.Errorf("%s did not come back", p)
		}
	}
	r.s.write("work/.gitignore", "*.log\n.venv/\n*.tmp\n") // a change of it goes up as anywhere
	r.settle()
	if got := r.c.remoteContent("work/.gitignore"); !strings.Contains(got, "*.tmp") {
		t.Errorf("the rules are %q", got)
	}
}

// git takes away its notes of the worktrees that it does not see. Those of a worktree that is not on this server stay, those of one
// that went here go.
func TestUsedWorktreesThatAreNotHereStay(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app/a.txt")
	git := func(d *device, dir string, args ...string) { t.Helper(); d.gitIn(dir, args...) }
	git(r.a, "app", "init", "-q", "-b", "main")
	git(r.a, "app", "add", "-A")
	git(r.a, "app", "commit", "-q", "-m", "first")
	for _, w := range []string{"here", "far", "away"} {
		git(r.a, "app", "-c", "worktree.useRelativePaths=true", "worktree", "add", "-q", "-b", w, "../app-"+w)
	}
	if text, _ := r.a.read("app-here/.git"); !strings.HasPrefix(text, "gitdir: ../") {
		t.Skipf("this git has no relative worktrees: %q", text)
	}
	r.a.write("app-far/far.txt", "only in the index")
	git(r.a, "app-far", "add", "-A")
	r.a.flush()
	r.use("app-here")
	r.settle()
	r.wantList("app", "app-here")
	before := r.c.tree()

	git(r.s, "app", "worktree", "prune", "--expire=now")
	git(r.s, "app", "gc", "-q", "--prune=now")
	if r.s.exists("app/.git/worktrees/app-far") || !r.s.exists("app/.git/worktrees/app-here") {
		t.Fatal("git did not take the notes away")
	}
	r.settle()
	r.settle()
	hub := r.c.tree()
	for p := range before {
		if _, there := hub[p]; !there && strings.Contains(p, "/worktrees/") {
			t.Errorf("%s went", p)
		}
	}
	for _, w := range []string{"here", "far", "away"} {
		git(r.a, "app-"+w, "status", "--short")
		git(r.a, "app", "fsck", "--connectivity-only")
	}
	if out := r.a.gitIn("app-far", "status", "--short"); out != "A  far.txt" {
		t.Errorf("the worktree far says %q", out)
	}
	git(r.s, "app-here", "log", "-1")
	if !r.s.exists("app/.git/worktrees/app-far/HEAD") {
		t.Error("the notes did not come back to the server")
	}

	git(r.s, "app", "worktree", "remove", "--force", "../app-here") // a delete as any other
	r.settle()
	r.c.noEntry("app/.git/worktrees/app-here")
	r.c.noEntry("app-here")
	r.wantList("app")
	r.a.gitIn("app-far", "status", "--short")
}

// The server moves the folder above its projects: they go with it, and what it never had stays where it was.
func TestUsedTheServerMovesTheFolderAbove(t *testing.T) {
	r := newUsedRig(t, "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/lib/l.txt", "work/web/.git", "work/web/w.txt", "work/loose.txt")
	r.use("work/api")
	r.use("work/lib")
	r.settle()
	r.rename(r.s, "work", "jobs")
	r.settle()
	r.wantList("jobs/api", "jobs/lib")
	r.same()
	want := map[string]string{"work": "/", "work/.gitignore": "*.log\n.venv/\n", "work/web": "/", "work/web/.git": "/", "work/web/.git/HEAD": head,
		"work/web/w.txt": "Mac work/web/w.txt", "work/loose.txt": "Mac work/loose.txt", "jobs": "/", "jobs/.gitignore": "*.log\n.venv/\n", "jobs/api": "/",
		"jobs/api/.git": "/", "jobs/api/.git/HEAD": head, "jobs/api/a.txt": "Mac work/api/a.txt", "jobs/lib": "/", "jobs/lib/l.txt": "Mac work/lib/l.txt"}
	r.wantTree("the router", r.c.tree(), want)
	named := map[string]string{}
	for _, q := range r.s.st.requests() {
		for _, ch := range q.Changes {
			if ch.MovedFrom != "" {
				named[ch.MovedFrom] = ch.Path
			}
		}
	}
	if want := map[string]string{"work/api": "jobs/api", "work/lib": "jobs/lib"}; !maps.Equal(named, want) {
		t.Fatalf("the moves that it named: %q, want %q", named, want)
	}
}

// A rule file above the projects went and cannot come back, as the disk is full: what a job deletes meanwhile is deleted all the same,
// once the rules are there.
func TestUsedDeletesWhileTheRulesAreAwaited(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/api/.git", "work/api/a.txt", "work/api/b.txt", "app/.git", "app/a.txt")
	r.use("work/api")
	r.use("app")
	r.settle()
	free := smallDisk(t, 0)
	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	r.s.remove(".gitignore")
	_, _ = r.s.s.Flush(testCtx(t), testNS)
	if r.s.exists(".gitignore") {
		t.Fatal("the disk is not full")
	}
	r.s.stop()
	r.rmAll(r.s, "work/api")
	r.s.remove("app/a.txt")
	r.s.write("app/no.log", "ignored")
	r.s.cfg.debounce = 20 * time.Millisecond // for as long the rules have to stay the same
	r.s.start()                              // it does not know them any more
	_, _ = r.s.s.Flush(testCtx(t), testNS)
	r.c.noEntry("app/no.log")
	diskFull.Store(false)
	free.Store(1 << 40)
	eventually(t, 20*time.Second, "the rules come back", func() bool {
		_, err := r.s.s.Apply(testCtx(t), testNS)
		return err == nil && r.s.exists(".gitignore")
	})
	eventually(t, 20*time.Second, "the deletes go", func() bool {
		r.s.flush()
		_, api := r.c.entry("work/api")
		_, a := r.c.entry("app/a.txt")
		return !api && !a
	})
	r.settle()
	r.c.noEntry("app/no.log")
	r.c.mustEntry(".gitignore")
	r.wantList("app")
	r.same()
}

// A job moves a file onto a name that the owner has, and the server has looked at the old place alone: it looks at the rest before
// it takes that for a delete.
func TestUsedAMoveThatIsHalfSeen(t *testing.T) {
	r := newUsedRig(t, "app/.git", "app/out/x.txt", "app/old.txt", "taken/.git", "taken/his.txt")
	r.use("app")
	r.settle()
	before := r.c.tree()
	r.rename(r.s, "app/out/x.txt", "taken")
	r.s.onEngine(func(ctx context.Context, e *engine) error {
		return e.scanAndUpload(ctx, false, []string{"app/out"}, stepRescan)
	})
	r.wantTree("the router", r.c.tree(), before)
	r.apart("taken taken")
	r.s.remove("app/old.txt") // a delete goes as ever
	r.s.onEngine(func(ctx context.Context, e *engine) error {
		return e.scanAndUpload(ctx, false, []string{"app/old.txt"}, stepRescan)
	})
	r.c.noEntry("app/old.txt")
	r.c.mustEntry("app/out/x.txt")
}

// The rule file that is awaited is above the new place: what a job moves there, and on from there onto a name that the owner has, is
// not deleted while nobody can tell where it went.
func TestUsedAMoveWhileOtherRulesAreAwaited(t *testing.T) {
	for _, swap := range []bool{false, true} {
		t.Run(fmt.Sprint("something in its place ", swap), func(t *testing.T) {
			r := newUsedRig(t, "work/.gitignore", "work/lib/.git", "work/lib/his.txt", "play/deep/tool/x.txt", "play/deep/y.txt")
			r.use("play/deep")
			r.settle()
			r.s.stop()
			r.s.cfg.debounce = 100 * time.Millisecond // for as long the rules have to stay the same
			r.s.start()
			free := smallDisk(t, 0)
			diskFull.Store(true)
			t.Cleanup(func() { diskFull.Store(false) })
			r.s.mkdir("work")
			r.rename(r.s, "play/deep", "work/runs")
			r.rename(r.s, "work/runs/tool", "work/lib")
			if swap {
				r.s.write("play/deep", "a file")
			}
			_, _ = r.s.s.Flush(testCtx(t), testNS)
			if r.s.exists("work/.gitignore") {
				t.Fatal("the disk is not full")
			}
			_ = r.s.s.Use(testCtx(t), testNS, "play") // it looks around, and does not know the rules in work
			diskFull.Store(false)
			free.Store(1 << 40)
			eventually(t, 20*time.Second, "the rest settles", func() bool {
				_, err := r.s.s.Apply(testCtx(t), testNS)
				r.s.flush()
				_, runs := r.c.entry("work/runs/y.txt")
				return err == nil && runs && r.s.exists("work/.gitignore")
			})
			r.settle()
			r.apart("work/lib taken")
			r.c.mustEntry("play/deep/tool/x.txt")
			r.c.mustEntry("work/lib/his.txt")
			r.c.noEntry("work/lib/x.txt")
		})
	}
}

// A computer deletes the rule file that a server still waits for. For a while the old rules count, so what a job moves onto a taken
// name is not seen, and is not deleted either.
func TestUsedAMoveWhileARuleFileGoes(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app/.git", "app/his.txt", "play/deep/x.txt", "play/deep/y.txt")
	r.use("play/deep")
	r.settle()
	smallDisk(t, 0)
	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	r.s.remove(".gitignore")
	_, _ = r.s.s.Flush(testCtx(t), testNS)
	r.c.mustEntry(".gitignore")
	r.s.restart() // it does not know them any more
	_, _ = r.s.s.Flush(testCtx(t), testNS)
	r.rename(r.s, "play/deep/x.txt", "app")
	r.a.remove(".gitignore")
	r.a.flush()
	r.c.noEntry(".gitignore")
	for range 2 {
		_, _ = r.s.s.Apply(testCtx(t), testNS)
		_, _ = r.s.s.Flush(testCtx(t), testNS)
	}
	r.c.mustEntry("play/deep/x.txt")
	r.s.restart()
	_, _ = r.s.s.Flush(testCtx(t), testNS)
	r.apart("app taken")
	r.c.mustEntry("play/deep/x.txt")
	r.c.mustEntry("app/his.txt")
}

// A delete waits for what stays out, and a job makes a folder of that name in another spelling: it waits too, and stops nothing.
func TestUsedAnotherSpellingInThePlaceOfWhatStaysOut(t *testing.T) {
	r := newUsedRig(t, "work/api/.git", "work/api/ext/x.txt", "work/api/a.txt", "solo/lib/.git", "solo/lib/his.txt", "tool/t.txt")
	r.use("work/api")
	r.use("tool")
	r.settle()
	r.s.mkdir("solo")
	r.rename(r.s, "work/api/ext", "solo/lib")
	r.settle()
	r.apart("solo/lib taken")
	r.put(r.s, "work/api/Ext/new.txt", "tool/more.txt")
	r.settle()
	r.c.mustEntry("work/api/ext/x.txt")
	r.c.mustEntry("tool/more.txt")
	r.c.noEntry("work/api/Ext/new.txt")
	r.rename(r.s, "solo/lib", "solo/mine")
	r.settle()
	r.s.rescan()
	r.settle()
	r.apart()
	r.c.mustEntry("solo/mine/x.txt")
	r.c.mustEntry("work/api/Ext/new.txt")
	r.c.noEntry("work/api/ext/x.txt")
	r.same()
}

// The delete of a folder waits for what stays out, and a job moves something else into its place. That waits there, and is not deleted
// where it was.
func TestUsedAMoveIntoAPlaceWhoseDeleteWaits(t *testing.T) {
	r := newUsedRig(t, "work/api/.git", "work/api/x.txt", "lib/.git", "lib/his.txt", "notes/a.txt", "notes/in/b.txt")
	r.use("work/api")
	r.use("notes")
	r.settle()
	r.rename(r.s, "work/api", "lib")
	r.rename(r.s, "notes/a.txt", "work/api")
	r.rename(r.s, "notes/in", "notes/a.txt") // and on, into the place of what waits now
	r.settle()
	r.apart("lib taken")
	for _, p := range []string{"work/api/x.txt", "notes/a.txt", "notes/in/b.txt", "lib/his.txt"} {
		r.c.mustEntry(p)
	}
	r.rename(r.s, "lib", "mine")
	r.settle()
	r.s.rescan()
	r.settle()
	r.apart()
	for _, p := range []string{"mine/x.txt", "work/api", "notes/a.txt/b.txt", "lib/his.txt"} {
		r.c.mustEntry(p)
	}
	for _, p := range []string{"work/api/x.txt", "notes/in/b.txt"} {
		r.c.noEntry(p)
	}
	r.same()
}
