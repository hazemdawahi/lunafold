//go:build darwin || linux

package sync

import (
	"os"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Use says yes only after it found the project on the disk (contracts/server-projects.md, section 3). Each test takes files
// away from the server, or keeps them from coming.

// stuck checks that Use says why the project cannot come before somebody does something on the server.
func (r *usedRig) stuck(folder, path, message string) {
	r.t.Helper()
	if err := r.useFails(folder, contract.CodeInvalidState); err.Retryable || err.Message != message || err.Details["path"] != path {
		r.t.Fatalf("Use(%q): %+v, want %q", folder, err, message)
	}
}

// A job moved its project, or a part of it, into a folder whose name the router has too. For the next job the files come again, and
// what was moved stays where it is.
func TestUseAfterAMoveOntoATakenName(t *testing.T) {
	for _, c := range []struct {
		name string
		move func(r *usedRig)
	}{
		{"all of it", func(r *usedRig) { r.rename(r.s, "app", "lib") }},
		{"one file", func(r *usedRig) { r.s.mkdir("lib"); r.rename(r.s, "app/a.txt", "lib/a.txt") }},
		{"all of it, and its folder is made again", func(r *usedRig) { r.rename(r.s, "app", "lib"); r.s.mkdir("app") }},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(c.name+map[bool]string{true: ", then a restart"}[restart], func(t *testing.T) {
				r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt", "app/b.txt", "lib/.git", "lib/l.txt")
				r.use("app")
				r.settle()
				hub := r.c.tree()
				c.move(r)
				if restart {
					r.s.restart()
				}
				r.settle()
				r.ready("app")
				r.s.mustRead("lib/a.txt", "Mac app/a.txt")
				r.settle()
				r.same()
				r.apart("lib taken")
				r.wantTree("the router", r.c.tree(), hub)
			})
		}
	}
}

// What a job deletes is its work, and the next job starts without it. When it took the project itself away, the next one waits until
// the router knows, and then there is no such folder.
func TestUseAfterADelete(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt", "app/b.txt", "web/.git", "web/w.txt", "docs/one/d.txt", "docs/two/d.txt")
	r.use("app")
	r.use("web")
	r.use("docs")
	r.settle()
	r.s.remove("app/a.txt")
	r.use("app")
	r.settle()
	r.c.noEntry("app/a.txt")
	for _, c := range []struct {
		p    string
		take func()
	}{
		{"web", func() { r.rename(r.s, "web", "shop") }},
		{"docs/one", func() { r.rmAll(r.s, "docs/one") }},
	} {
		r.s.onCommit(func(contract.CommitRequest) error { return contract.NewError(contract.CodeUnavailable, "no line") })
		c.take()
		if err := r.useFails(c.p, contract.CodeUnavailable); !err.Retryable || err.Message != c.p+" is not on Srv any more: a program moved or deleted it there." {
			t.Fatalf("%+v", err)
		}
		r.s.onCommit(nil)
		r.settle()
		r.same()
		r.useFails(c.p, contract.CodeNotFound)
	}
	for _, p := range []string{"app", "docs", "shop"} {
		r.ready(p)
	}
	r.wantList("app", "docs", "shop")
}

// The project lies on a drive that is not connected: no job starts in the empty folder, and nothing is deleted. What comes meanwhile is
// written where the drive was, so it comes again once the drive is back.
func TestUseWithoutItsDrive(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/web/.git", "work/web/w.txt")
	v := newInsideDrive(r.s, "work", true)
	r.use("work/api")
	r.settle()
	v.now(func(*engine) { v.swap() })
	for _, file := range []string{"work/api/late.txt", "work/api/new/late.txt"} {
		r.stuck("work/api", "work/api", "work/api lies on a disk that is not connected to Srv. Connect it there, then start again.")
		r.put(r.a, file)
		r.settle()
		if !r.s.exists(file) {
			t.Fatalf("%s did not come", file)
		}
	}
	hub := r.c.tree()
	r.stuck("work/api", "work/api", "work/api lies on a disk that is not connected to Srv. Connect it there, then start again.")
	v.now(func(*engine) { v.swap() })
	r.ready("work/api")
	r.settle()
	r.same()
	r.wantTree("the router", r.c.tree(), hub)
}

// A drive is mounted over the folder above the project while Lunafold does not run, and a new file comes: it is written there, beside
// nothing else of the project. Without the drive the project is there again, and that file comes again.
func TestUseUnderADrive(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/web/.git", "work/web/w.txt")
	r.use("work/api")
	r.settle()
	v := newInsideDrive(r.s, "work", false)
	r.settle()
	r.s.stop()
	v.swap()
	r.s.onAsk(func() error { return contract.NewError(contract.CodeUnavailable, "no line") }) // no round before the engine knows of the drive
	r.s.start()
	v.now(func(e *engine) { e.volumes = v.list })
	r.s.onAsk(nil)
	r.a.write("work/api/new.txt", "Mac work/api/new.txt")
	r.a.flush()
	hub := r.c.tree()
	for range 2 {
		r.settle()
		r.stuck("work/api", "work/api", "Another disk is mounted over work/api on Srv. Disconnect it there, then start again.")
	}
	v.now(func(*engine) { v.swap() })
	r.settle()
	r.same()
	r.ready("work/api")
	r.wantTree("the router", r.c.tree(), hub)
}

// Contents that cannot be read, ten times over: Use never says yes meanwhile, and the project stays on the list. Then they can.
func TestUseWhileContentsFail(t *testing.T) {
	for _, c := range []struct {
		name string
		bad  func(sha string) bool
	}{
		{"one", func(sha string) bool { return sha == contract.SHA256Hex([]byte("Mac app/b.txt")) }},
		{"all", func(string) bool { return true }},
	} {
		t.Run(c.name, func(t *testing.T) {
			clock := &stormClock{}
			r := newUsedRigWith(t, []deviceOption{withClock(clock)}, ".gitignore", "app/.git", "app/a.txt", "app/b.txt", "app/in/c.txt")
			r.s.onGet(func(sha string) error {
				if c.bad(sha) {
					return contract.NewError(contract.CodeInternal, "the content is cut in the middle")
				}
				return nil
			})
			for i := range 10 {
				if err := r.useFails("app", contract.CodeUnavailable); !err.Retryable {
					t.Fatalf("%+v", err)
				}
				clock.ahead.Add(int64(3 * time.Minute)) // the wait before the next try is over
				if i%2 == 1 {
					r.s.flush()
				}
			}
			r.wantList("app")
			r.s.onGet(nil)
			r.ready("app")
			r.settle()
			r.same()
			if len(r.s.deletes()) > 0 || len(r.s.warnings(contract.WarnUnsafePath)) > 0 {
				t.Fatalf("the server deleted %q and warns of %v", r.s.deletes(), r.s.report().Warnings)
			}
		})
	}
}

// A folder on the server that Lunafold may not write: Use names what cannot come, also after some rounds and a restart, and the project
// stays on the list. Once the folder allows it, the next Use brings the rest.
func TestUseWhereTheServerMayNotWrite(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write anywhere")
	}
	for _, c := range []struct {
		name, dir, path string
		before          func(r *usedRig)
	}{
		{"above the project", "work", "work/api", func(r *usedRig) { r.s.mkdir("work") }},
		{"in the project", "work/api/data", "work/api/data/new.txt", func(r *usedRig) { r.use("work/api"); r.settle() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newUsedRig(t, ".gitignore", "work/api/.git", "work/api/a.txt", "work/api/data/d.txt")
			c.before(r)
			mode := func(m os.FileMode) {
				if err := os.Chmod(r.s.abs(c.dir), m); err != nil {
					t.Fatal(err)
				}
			}
			mode(0o555)
			t.Cleanup(func() { mode(0o755) })
			r.a.write("work/api/data/new.txt", "Mac work/api/data/new.txt")
			r.a.flush()
			r.s.apply()
			for _, then := range []func(){func() {}, r.settle, r.s.restart, r.settle} {
				then()
				r.stuck("work/api", c.path, "Srv cannot write "+c.path+": its folder does not allow it. Change that there, then start again.")
				r.wantList("work/api")
			}
			mode(0o755)
			r.ready("work/api")
			r.settle()
			r.same()
			if got := r.s.deletes(); len(got) > 0 {
				t.Fatalf("the server deleted %q", got)
			}
		})
	}
}

// A program made a folder where a project belongs, in another spelling, with nothing in it that syncs. On a disk that does not tell the
// two apart the project comes into it, and it gets the router's spelling: the look at the disk would take its own for a new name of
// the project, and give it to every device.
func TestUseIntoAFolderOfAnotherSpelling(t *testing.T) {
	if !diskFolds(t) {
		t.Skip("the test's temp folder does not fold names")
	}
	r := newUsedRig(t, ".gitignore", "work/api/.git", "work/api/src/a.txt")
	r.s.write("Work/Api/SRC/run.log", "git ignores this")
	r.settle()
	hub := r.c.tree()
	r.ready("work/api")
	r.settle()
	r.same()
	r.wantTree("the router", r.c.tree(), hub)
	r.s.write("work/api/src/result.txt", "a result")
	r.settle()
	r.same()
	r.a.mustRead("work/api/src/result.txt", "a result")
	if got := r.s.deletes(); len(got) > 0 {
		t.Fatalf("the server deleted %q", got)
	}
	r.apart()
}
