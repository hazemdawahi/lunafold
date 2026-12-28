//go:build darwin || linux

package sync

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What waits on a server for what a program took out of a project, to a name that the owner has too (contracts/server-projects.md,
// section 5).

// anew writes a file as sed -i, an editor and git do: a new one takes its name.
func (r *usedRig) anew(rel, content string) {
	r.t.Helper()
	r.s.write(rel+".tmp", content)
	r.rename(r.s, rel+".tmp", rel)
}

// waitsAs checks that the router and the Mac have all that they had.
func (r *usedRig) waitsAs(what string, was map[string]string) {
	r.t.Helper()
	for range 2 {
		r.settle()
		r.wantTree(what+": the router", r.c.tree(), was)
		r.wantTree(what+": the Mac", cut(r.a.contents(), nil), was)
	}
}

// sameAfterReview is same for repositories: a file of git that a server wrote and that could run something waits for the owner first.
func (r *usedRig) sameAfterReview() {
	r.t.Helper()
	for _, p := range r.a.toReview() {
		if err := r.a.s.AcceptReview(testCtx(r.t), testNS, p); err != nil {
			r.t.Fatal(err)
		}
	}
	r.settle()
	r.same()
}

// A job takes files out of a project, to a name that the owner has too, and works on there. What it took stays in the project
// everywhere, whatever it does with it, and goes there when the job's folder gets a name of its own.
func TestUsedWhatAJobTookAndWroteAnew(t *testing.T) {
	file := func(r *usedRig) {
		r.s.mkdir("lib")
		r.rename(r.s, "app/a.txt", "lib/a.txt")
	}
	each := func(r *usedRig) {
		r.s.mkdir("lib")
		for _, f := range []string{"a.txt", "b.txt", ".git", "src"} {
			r.rename(r.s, "app/"+f, "lib/"+f)
		}
		r.rmAll(r.s, "app")
	}
	whole := func(r *usedRig) { r.rename(r.s, "app", "lib") }
	for _, c := range []struct {
		name  string
		take  func(r *usedRig)
		then  func(r *usedRig)
		stays []string // in the project once the job's folder has a name of its own
	}{
		{"a file", file, func(r *usedRig) { r.anew("lib/a.txt", "Srv a") }, []string{"app/b.txt", "app/src/c.txt", "app/.git/HEAD"}},
		{"a file, zipped", file, func(r *usedRig) { r.put(r.s, "lib/a.txt.gz"); r.rmAll(r.s, "lib/a.txt") }, []string{"app/b.txt", "app/src/c.txt", "app/.git/HEAD"}},
		{"each file", each, func(r *usedRig) { r.anew("lib/b.txt", "Srv b"); r.anew("lib/.git/HEAD", head+"\n") }, nil},
		{"the whole folder", whole, func(r *usedRig) {
			r.anew("lib/a.txt", "Srv a")
			r.anew("lib/src/c.txt", "Srv c")
			r.rmAll(r.s, "lib/b.txt")
		}, nil},
		{"the whole folder, and into another one of the name", whole, func(r *usedRig) {
			r.rename(r.s, "lib", "old")
			r.s.mkdir("lib")
			for _, f := range r.s.names("old") {
				r.rename(r.s, "old/"+f, "lib/"+f)
			}
			r.rmAll(r.s, "old")
			r.anew("lib/a.txt", "Srv a")
		}, nil},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, restart %v", c.name, restart), func(t *testing.T) {
				r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt", "app/b.txt", "app/src/c.txt", "lib/.git", "lib/his.txt")
				r.use("app")
				r.settle()
				was := r.c.tree()
				c.take(r)
				r.waitsAs("moved", was)
				if restart {
					// Some file systems have another number after a restart of the computer.
					r.s.onEngine(func(_ context.Context, e *engine) error {
						for p, rec := range e.recs {
							rec.Local.Dev += 7
							e.dirtyRecs[p] = true
						}
						return nil
					})
					r.s.restart()
				}
				c.then(r)
				r.waitsAs("written anew", was)
				if restart {
					r.s.restart()
				}
				r.waitsAs("later", was)
				r.apart("lib taken")

				r.rename(r.s, "lib", "mine")
				r.settle()
				r.settle()
				r.apart()
				r.same()
				hub := r.c.tree()
				for p := range was {
					if _, there := hub[p]; there != (!isUnder(p, "app") || slices.Contains(c.stays, p) || c.stays != nil && was[p] == "/") {
						t.Errorf("%s is in the space: %v", p, there)
					}
				}
				if hub["mine/his.txt"] != "" || hub["lib/his.txt"] == "" {
					t.Error("the owner's own lib changed")
				}
			})
		}
	}
}

// What a job took goes from there to a name that is free, and the folder where it lay still stays out: it is a move then, as any other.
func TestUsedWhatAJobTookGetsAPlaceOfItsOwn(t *testing.T) {
	for _, c := range []struct{ name, from, to, anew string }{
		{"a project", "app", "mine", ""}, {"a folder", "app/src", "app/lib", ""}, {"a file", "app/a.txt", "app/b/a.txt", ""},
		{"a file, and there is a new one where it lay", "app/a.txt", "app/b/a.txt", "lib/in"},
		{"a project, into a new folder in its place", "app", "app/old", ""}, {"a folder, into a new one in its place", "app/src", "app/src/old", ""},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, restart %v", c.name, restart), func(t *testing.T) {
				r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt", "app/src/c.txt", "lib/.git", "lib/his.txt")
				r.use("app")
				r.settle()
				was := r.c.tree()
				r.put(r.s, "lib/own.txt")
				r.rename(r.s, c.from, "lib/in")
				r.waitsAs("moved", was)
				if restart {
					r.s.restart()
				}
				if up := parentOf(c.to); up != "" {
					r.s.mkdir(up)
				}
				r.rename(r.s, "lib/in", c.to)
				if c.anew != "" {
					r.s.write(c.anew, "Srv")
				}
				r.settle()
				r.settle()
				r.apart("lib taken")
				r.same()
				hub := r.c.tree()
				for p, had := range was {
					if to := c.to + strings.TrimPrefix(p, c.from); isUnder(p, c.from) && had != "/" && (hub[p] != "" || hub[to] != had) {
						t.Errorf("%s did not move to %s in the space", p, to)
					}
				}
			})
		}
	}
}

// The same inside a drive that is mounted in the linked folder: its files have other numbers than the disk around it.
func TestUsedWhatAJobTookOnAMountedDisk(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/api/b.txt", "work/lib/.git", "work/lib/his.txt")
	v := newInsideDrive(r.s, "work", true)
	r.use("work/api")
	r.settle()
	was := r.c.tree()
	r.rename(r.s, "work/api", "work/lib")
	v.now(func(e *engine) {
		for p, rec := range e.recs {
			if isUnder(p, "work") {
				if !rec.Local.Mounted {
					t.Errorf("%s is not on the drive for the engine", p)
				}
				rec.Local.Dev++
			}
		}
	})
	r.waitsAs("moved", was)
	r.rename(r.s, "work/lib", "work/old")
	for _, f := range []string{".git/HEAD", "a.txt", "b.txt"} {
		r.s.write("work/lib/"+f, "Srv "+f)
	}
	r.rmAll(r.s, "work/old")
	for _, what := range []string{"written anew", "without the drive", "with it again"} {
		r.waitsAs(what, was)
		v.now(func(*engine) { v.swap() })
	}
}

// The next job starts where another one took the project away: all of it is there again, and what the job makes there goes home. What
// was in its place stays beside it, but a repository of its own does not let another one in.
func TestUsedAJobStartsWhereAnotherTookTheProject(t *testing.T) {
	for _, c := range []struct {
		name  string
		place func(r *usedRig)
		moved string // from the place, in the space as well after the start
	}{
		{"nothing there", func(*usedRig) {}, ""},
		{"other files there", func(r *usedRig) { r.put(r.s, "app/a.txt", "app/b.txt", "app/src/c.txt", "app/own.txt") }, "Srv app/own.txt"},
		{"a repository there", func(r *usedRig) { r.put(r.s, "app/.git", "app/own.txt") }, "-"},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, restart %v", c.name, restart), func(t *testing.T) {
				r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt", "app/b.txt", "app/src/c.txt", "lib/.git", "lib/his.txt")
				r.use("app")
				r.settle()
				was := r.c.tree()
				r.rename(r.s, "app", "lib")
				r.waitsAs("moved", was)
				c.place(r)
				r.waitsAs("something in its place", was)
				if restart {
					r.s.restart()
				}
				if c.moved == "-" {
					err := r.useFails("app", contract.CodeAlreadyExists)
					if err.Details["path"] != "app" || err.Details["reason"] != staysTaken || err.Retryable {
						t.Errorf("Use: %+v", err)
					}
					r.waitsAs("after no start", was)
					return
				}
				r.use("app")
				r.s.write("app/src/new.txt", "a result")
				r.settle()
				r.settle()
				r.apart("lib taken")
				hub := r.c.tree()
				for p, text := range was {
					if at, ok := r.s.read(p); isUnder(p, "app") && text != "/" && (!ok || at != hub[p]) {
						t.Errorf("%s: the server has %q, the space %q", p, at, hub[p])
					}
				}
				if hub["app/src/new.txt"] != "a result" || c.moved != "" && hub["app/own.txt"] != c.moved {
					t.Errorf("what is made there does not go home: %q", slices.Sorted(maps.Keys(hub)))
				}
				texts := slices.Collect(maps.Values(hub))
				for _, text := range []string{"Mac app/a.txt", "Mac app/b.txt", "Mac app/src/c.txt"} {
					if !slices.Contains(texts, text) {
						t.Errorf("%q is gone from the space", text)
					}
				}
			})
		}
	}
}

// The big files of a project are another layer's work, and it asks what waits: nobody may say that one there changed or went.
func TestUsedBigFilesOfWhatAJobTook(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt", "app/data/a.txt", "lib/.git", "lib/his.txt")
	r.use("app")
	r.settle()
	waits := func(want ...string) {
		t.Helper()
		var got []string
		for _, p := range []string{"app/a.pt", "app/data/m.bin", "application/m.bin", "lib/data/m.bin", "m.bin"} {
			if r.s.s.Waits(testNS, p) {
				got = append(got, p)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("these wait: %q, want %q", got, want)
		}
	}
	waits()
	r.s.mkdir("lib")
	r.rename(r.s, "app/data", "lib/data")
	r.settle()
	waits("app/data/m.bin")
	r.s.restart()
	r.anew("lib/data/a.txt", "Srv")
	r.settle()
	waits("app/data/m.bin")
	r.rename(r.s, "lib/data", "app/data")
	r.settle()
	waits()
	r.rmAll(r.s, "lib")
	r.rename(r.s, "app", "lib")
	r.settle()
	r.settle()
	waits("app/a.pt", "app/data/m.bin")
	r.rename(r.s, "lib", "mine")
	r.settle()
	r.settle()
	waits()
}

// The owner works on in a project whose copy a job took away: his changes come, and what they say nothing of still waits.
func TestUsedTheOwnerWorksOnInWhatAJobTook(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt", "app/b.txt", "app/src/c.txt", "app/src/d.txt", "lib/.git", "lib/his.txt")
	r.use("app")
	r.settle()
	r.rename(r.s, "app", "lib")
	r.settle()
	r.anew("lib/b.txt", "Srv b")
	r.anew("lib/src/c.txt", "Srv c")
	r.settle()
	r.a.write("app/a.txt", "changed by the owner")
	r.a.write("app/src/d.txt", "changed by the owner too")
	r.a.write("app/new/n.txt", "new by the owner")
	r.a.flush()
	was := r.c.tree()
	r.waitsAs("the owner's changes", was)
	r.s.mustRead("app/a.txt", "changed by the owner")
	r.s.restart()
	r.waitsAs("after a restart", was)
	r.a.remove("app/b.txt") // and he can delete what waits
	r.a.flush()
	delete(was, "app/b.txt")
	r.waitsAs("the owner's delete", was)
	r.apart("lib taken")
}

// A job moves files to a name that the owner has too while the server looks: each look has passed the new place before a file comes
// there, and comes to the old place after it went.
func TestUsedAMoveInTheMiddleOfALook(t *testing.T) {
	files := []string{"arch/.git", "arch/his.txt", "work/.git", "work/gone.txt", "work/src/s.txt"}
	for i := range 6 {
		files = append(files, fmt.Sprintf("work/f%d.txt", i))
	}
	r := newUsedRig(t, files...)
	r.use("work")
	r.settle()
	r.s.mkdir("arch")
	r.rmAll(r.s, "work/gone.txt")
	r.s.onEngine(func(ctx context.Context, e *engine) error {
		away := filepath.Join(t.TempDir(), "away")
		looks := 0
		for i := range 6 {
			from, to := fmt.Sprintf("work/f%d.txt", i), fmt.Sprintf("arch/f%d.txt", i)
			if i == 5 {
				from, to = "work/src", "arch/src"
			}
			if err := os.Rename(r.s.abs(from), away); err != nil {
				return err
			}
			out, err := e.look(true, nil)
			if err != nil {
				return err
			}
			if err := os.Rename(away, r.s.abs(to)); err != nil {
				return err
			}
			if i == 5 {
				r.s.write("work/src/s.txt", "a new file in the old place")
			}
			again, err := e.beside(ctx, out)
			if err != nil {
				return err
			}
			if looks++; again {
				continue // the second look of a round comes at once
			}
			var deletes []string
			for _, c := range e.diff(out) {
				deletes = append(deletes, string(c.op)+" "+c.path)
			}
			if want := []string{"delete work/gone.txt"}; !slices.Equal(deletes, want) {
				t.Errorf("after look %d it sends %q, want %q", looks, deletes, want)
			}
		}
		if looks != 6 {
			t.Errorf("%d looks", looks)
		}
		if !e.rescanAt.Before(e.clock().Now().Add(2 * time.Hour)) {
			t.Error("no other look is due")
		}
		return nil
	})
	was := r.c.tree()
	delete(was, "work/gone.txt")
	r.waitsAs("moved", was)
	r.apart("arch taken")
}

// The same with a job that moves many files one after another, and a server that looks all the time.
func TestUsedManyMovesWhileTheServerLooks(t *testing.T) {
	const files = 500
	r := newUsedRig(t, "work/.git", "arch/.git", "arch/his.txt")
	for i := range files {
		r.a.write(fmt.Sprintf("work/f%04d.txt", i), fmt.Sprintf("file %d", i))
	}
	r.a.flush()
	r.use("work")
	r.settle()
	was := r.c.tree()
	r.s.mkdir("arch")
	done := make(chan error, 1)
	go func() {
		var err error
		for i := 0; i < files && err == nil; i++ {
			name := fmt.Sprintf("f%04d.txt", i)
			err = os.Rename(r.s.abs("work/"+name), r.s.abs("arch/"+name))
			time.Sleep(time.Millisecond)
		}
		done <- err
	}()
	for busy := true; busy; {
		select {
		case err := <-done:
			if busy = false; err != nil {
				t.Fatal(err)
			}
		default:
		}
		r.s.flush()
	}
	r.waitsAs("moved", was)
	r.apart("arch taken")
}

// mv app app.bak, and a new start in its place, where the owner has an app.bak too. The new one would replace the files of the project
// on every device: it waits, and the warning says for what.
func TestUsedANewStartInTheOldPlace(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app.bak/.git", "app.bak/his.txt")
	for _, repo := range []string{"app", "tool"} {
		r.a.mkdir(repo)
		r.a.gitIn(repo, "init", "-q", "-b", "main", "--template=")
		r.a.commitIn(repo, "work-on-"+repo)
	}
	r.a.flush()
	r.use("app")
	r.use("tool")
	r.settle()
	was := r.c.tree()
	r.rename(r.s, "app", "app.bak")
	r.s.mkdir("app")
	r.s.gitIn("app", "init", "-q", "-b", "main", "--template=")
	r.s.commitIn("app", "a-new-start")
	r.waitsAs("a new start", was)
	r.s.restart()
	r.waitsAs("after a restart", was)
	if w := r.s.warnings(contract.WarnStaysOnServer); len(w) != 1 || w[0].Details["path"] != "app.bak" || w[0].Details["from"] != "app" {
		t.Errorf("the warnings are %v", w)
	}
	if !strings.Contains(r.s.unsent(), "app/a-new-start.txt") {
		t.Errorf("it does not say that the new files stay here: %q", r.s.unsent())
	}
	r.rmAll(r.s, "app")
	r.rename(r.s, "tool", "app") // or another project comes there
	r.waitsAs("another project in its place", was)
	r.s.commitIn("app", "more")
	r.waitsAs("another project works there", was)

	r.rename(r.s, "app.bak", "first") // all of it goes where it is by now
	r.settle()
	r.settle()
	r.apart()
	r.sameAfterReview()
	r.wantList("app", "first")
	for dir, says := range map[string]string{"first": "work-on-app", "app": "more\nwork-on-tool"} {
		if log := r.a.gitIn(dir, "log", "--format=%s"); log != says {
			t.Errorf("git on the Mac in %s says %q, want %q", dir, log, says)
		}
	}
	if len(r.a.names("app.bak")) != 2 {
		t.Error("the owner's own app.bak changed")
	}
}

// A folder inside a project: what a job makes in its place waits, the rest of the project goes on. A single file that it writes anew is an
// edit.
func TestUsedNewResultsInTheOldPlace(t *testing.T) {
	r := newUsedRig(t, "app/.git", "app/a.txt", "app/b.txt", "app/out/x.txt", "app/out/y.txt", "out/.git", "out/his.txt", "lib/.git", "lib/l.txt")
	r.use("app")
	r.settle()
	was := r.c.tree()
	r.rename(r.s, "app/out", "out")
	r.s.mkdir("lib")
	r.rename(r.s, "app/a.txt", "lib/a.txt")
	r.s.write("app/out/x.txt", "a new result")
	r.waitsAs("in its place", was)
	r.s.write("app/out/more/z.txt", "another one")
	r.s.write("app/a.txt", "written anew")
	r.s.write("app/new.txt", "beside it")
	r.settle()
	was["app/a.txt"], was["app/new.txt"] = "written anew", "beside it"
	r.waitsAs("the rest goes on", was)
	r.apart("lib taken", "out taken")
	if got := r.s.unsent(); !strings.Contains(got, "app/out/x.txt") || !strings.Contains(got, "app/out/more/z.txt") {
		t.Errorf("it does not say that the new results stay here: %q", got)
	}
	r.rename(r.s, "out", "first-results")
	r.settle()
	r.settle()
	r.apart("lib taken")
	r.same()
	hub := r.c.tree()
	for p, want := range map[string]string{"first-results/x.txt": "Mac app/out/x.txt", "app/out/x.txt": "a new result", "app/out/more/z.txt": "another one", "app/out/y.txt": ""} {
		if hub[p] != want {
			t.Errorf("%s is %q, want %q", p, hub[p], want)
		}
	}
}

// cp -al and a clone on one disk share the files of a project. A copy of that kind under a name that the owner has too holds nothing back
// in the project's repository.
func TestUsedACopyThatSharesTheFiles(t *testing.T) {
	r := newUsedRig(t, "lib/.git", "lib/his.txt")
	r.a.mkdir("app")
	r.a.gitIn("app", "init", "-q", "-b", "main", "--template=")
	r.a.commitIn("app", "one")
	r.a.commitIn("app", "two")
	r.a.flush()
	r.use("app")
	r.settle()
	for p, text := range r.s.contents() {
		if to := "lib" + strings.TrimPrefix(p, "app"); isUnder(p, "app") && text == "/" {
			r.s.mkdir(to)
		}
	}
	for p, text := range r.s.contents() {
		if to := "lib" + strings.TrimPrefix(p, "app"); isUnder(p, "app") && text != "/" {
			if err := os.Link(r.s.abs(p), r.s.abs(to)); err != nil {
				t.Fatal(err)
			}
		}
	}
	r.settle()
	r.apart("lib taken")
	r.s.commitIn("app", "by-the-job")
	r.s.gitIn("app", "gc", "-q", "--prune=now")
	r.s.commitIn("app", "after-the-gc")
	r.settle()
	r.settle()
	if log := r.a.gitIn("app", "log", "--format=%s"); log != "after-the-gc\nby-the-job\ntwo\none" {
		t.Errorf("git on the Mac says %q", log)
	}
	r.a.gitIn("app", "fsck", "--full")
	r.sameAfterReview()
	r.rmAll(r.s, "app/one.txt") // the copy has its only one here now
	r.settle()
	r.c.mustEntry("app/one.txt")
	r.c.noEntry("lib/one.txt")
}

// Linux gives the number of a deleted file to the next new one, often at once. A new one that stays out is no sign that a program took the
// deleted one there: the delete goes. When the disk does not say when the new one was made, nobody can tell, and it waits. So does that of a
// file which a program took there and wrote on before anybody looked.
func TestUsedANewFileWithTheNumberOfADeletedOne(t *testing.T) {
	for _, c := range []struct {
		name string
		made func() int64 // what the disk says of the new ones; nil: a program took the file and wrote on in it
		goes bool
	}{
		{"made since", func() int64 { return time.Now().UnixNano() }, true},
		{"nobody knows", func() int64 { return 0 }, false},
		{"the same file", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newUsedRig(t, "app/.git", "app/a.txt", "app/b.txt", "app/src/c.txt", "lib/.git", "lib/his.txt")
			r.use("app")
			r.settle()
			was := r.c.tree()
			if c.made == nil {
				r.s.mkdir("lib")
				r.rename(r.s, "app/a.txt", "lib/new.txt")
				f, err := os.OpenFile(r.s.abs("lib/new.txt"), os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = f.WriteString(" and more")
				if err := cmp.Or(err, f.Close()); err != nil {
					t.Fatal(err)
				}
			} else {
				r.rmAll(r.s, "app/a.txt")
				r.rmAll(r.s, "app/src")
				r.put(r.s, "lib/new.txt", "lib/new/d.txt")
				r.s.onEngine(func(_ context.Context, e *engine) error {
					for old, now := range map[string]string{"app/a.txt": "lib/new.txt", "app/src": "lib/new"} {
						st, err := e.lstatPath(now)
						if err != nil {
							return err
						}
						e.recs[old].Local.Ino = st.Ino
					}
					if !c.goes || e.fs.madeAt("lib/new.txt") == 0 { // else the disk says it itself
						e.fs.whenMade = func(dirHandle, string) int64 { return c.made() }
					}
					return nil
				})
			}
			if !c.goes {
				r.waitsAs(c.name, was)
				r.apart("lib taken")
				return
			}
			r.settle()
			r.apart("lib taken")
			maps.DeleteFunc(was, func(p, _ string) bool { return p == "app/a.txt" || inOrAt(p, "app/src") })
			r.wantTree("the router", r.c.tree(), was)
			r.same()
		})
	}
}

// A project, or the folder above it, moves to a bigger disk, and a link stands in its place. The link stays here, and nothing behind it is
// deleted. When the link goes and the folder does not come back, all of it comes from the router again.
func TestUsedALinkInThePlaceOfAProject(t *testing.T) {
	for _, moved := range []string{"work/api", "work"} {
		for _, back := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, back %v", moved, back), func(t *testing.T) {
				r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/api/src/b.txt", "work/web/.git", "work/web/w.txt", "app/.git", "app/x.txt")
				r.use("work/api")
				r.use("app")
				r.settle()
				was := r.c.tree()
				big := filepath.Join(t.TempDir(), "moved")
				time.Sleep(20 * time.Millisecond)
				if err := renameDir(r.s.abs(moved), big); err != nil {
					t.Fatal(err)
				}
				r.s.symlink(moved, big)
				r.waitsAs("a link", was)
				if w := r.s.warnings(contract.WarnUnsafePath); len(w) != 1 || w[0].Details["path"] != moved {
					t.Errorf("the warnings are %v", w)
				}
				r.s.restart()
				r.a.write("app/x.txt", "the rest goes on")
				r.a.flush()
				was["app/x.txt"] = "the rest goes on"
				r.waitsAs("after a restart", was)
				r.s.mustRead("app/x.txt", "the rest goes on")

				r.s.remove(moved)
				if back {
					if err := renameDir(big, r.s.abs(moved)); err != nil {
						t.Fatal(err)
					}
				}
				r.waitsAs("no link any more", was)
				r.s.rescan()
				r.settle()
				r.same()
				if w := r.s.warnings(contract.WarnUnsafePath); len(w) > 0 {
					t.Errorf("the warnings are %v", w)
				}
				r.rmAll(r.s, "work/api/a.txt") // a delete goes again
				r.settle()
				r.c.noEntry("work/api/a.txt")
			})
		}
	}
}

// ---- The repositories of a server that has some of the worktrees ----

// treeRig: the Mac has the repository app, its worktree app-here, and app-far, where a commit is on no branch and something is staged. The
// server has app and app-here.
func treeRig(t *testing.T, relative bool) *usedRig {
	r := newUsedRig(t, "app/a.txt")
	r.a.gitIn("app", "init", "-q", "-b", "main", "--template=")
	r.a.commitIn("app", "first")
	for _, w := range []string{"here", "far"} {
		r.a.gitIn("app", "-c", fmt.Sprintf("worktree.useRelativePaths=%v", relative), "worktree", "add", "-q", "-b", w, "../app-"+w)
	}
	r.a.gitIn("app-far", "checkout", "-q", "--detach")
	r.a.commitIn("app-far", "on-no-branch")
	r.a.write("app-far/staged.txt", "staged")
	r.a.gitIn("app-far", "add", "-A")
	r.a.flush()
	r.use("app")
	r.use("app-here")
	r.settle()
	r.wantList("app", "app-here")
	return r
}

// farSays is what git on the Mac says in the worktree that the server does not have.
func (r *usedRig) farSays() string {
	r.t.Helper()
	out := ""
	for _, args := range [][]string{{"status", "--short"}, {"diff", "--cached"}, {"log", "--format=%s"}, {"fsck", "--full", "--no-dangling"}} {
		text, err := r.a.tryGit("app-far", args...)
		if out += text + "\n"; err != nil {
			r.t.Errorf("git %v on the Mac: %v\n%s", args, err, text)
		}
	}
	return out
}

// ownPacks are the packs in the router that this server made.
func (r *usedRig) ownPacks() (n int) {
	for p := range r.c.tree() {
		if e, _ := r.c.entry(p); strings.HasSuffix(p, ".pack") && cmp.Or(e.BytesFrom, e.DeviceID) == r.s.id {
			n++
		}
	}
	return n
}

// takeNotes has git on the server take its notes of the Mac's worktree away.
func (r *usedRig) takeNotes(app string) {
	r.t.Helper()
	notes := app + "/.git/worktrees/app-far"
	r.s.gitIn(app, "worktree", "prune", "--expire=now")
	if at, _ := r.s.read(notes + "/gitdir"); filepath.IsAbs(at) {
		r.rmAll(r.s, notes) // on a real server the path of the Mac is not there
	}
	if r.s.exists(notes) {
		r.t.Fatal("git did not take the notes away")
	}
}

// git on the server tidies up, again and again, with its notes of the worktree and without. What only that worktree needs stays on every
// device, and the packs that this server makes do not pile up.
func TestUsedGitTidiesUpWithoutAWorktree(t *testing.T) {
	for _, relative := range []bool{true, false} {
		t.Run(fmt.Sprintf("relative %v", relative), func(t *testing.T) {
			r := treeRig(t, relative)
			if text, _ := r.a.read("app-here/.git"); relative && !strings.HasPrefix(text, "gitdir: ../") {
				t.Skipf("this git has no relative worktrees: %q", text)
			}
			want := r.farSays()
			prune := func() { r.takeNotes("app") }
			for i, tidy := range []func(){
				func() {},
				prune,
				func() { prune(); r.s.commitIn("app", "by-a-job") },
				func() {},
				prune,
				func() {},
			} {
				tidy()
				r.s.gitIn("app", "gc", "-q", "--prune=now")
				r.settle()
				r.settle()
				if got := r.farSays(); got != want {
					t.Fatalf("after step %d git on the Mac says\n%s\nand said\n%s", i, got, want)
				}
				if there := r.s.exists("app/.git/worktrees/app-far/HEAD"); there != relative { // a whole path of the Mac leads nowhere here (D-1070)
					t.Fatalf("after step %d the server has the notes: %v", i, there)
				}
				r.s.gitIn("app", "fsck", "--full")
				r.a.gitIn("app", "fsck", "--full")
			}
			if n := r.ownPacks(); n != 1 {
				t.Errorf("the router has %d packs of this server", n)
			}
		})
	}
}

// What only a worktree elsewhere names can be in a pack that this server made, and nowhere else: a commit of a job whose branch is gone,
// and what the Mac made itself, once git there dropped its single copies. When git here makes the next pack without it, the old one stays.
func TestUsedAPackThatAWorktreeElsewhereNeeds(t *testing.T) {
	for _, whose := range []string{"a job", "the Mac"} {
		t.Run(whose, func(t *testing.T) {
			r := treeRig(t, false)
			if whose == "a job" {
				r.s.gitIn("app", "checkout", "-q", "-b", "job")
				r.s.commitIn("app", "by-a-job")
				r.s.gitIn("app", "checkout", "-q", "main")
				r.settle()
				r.a.gitIn("app-far", "reset", "-q", "--hard")
				r.a.gitIn("app-far", "checkout", "-q", "--detach", "job")
				r.a.commitIn("app-far", "on-top-of-it")
				r.settle()
			}
			want := r.farSays()
			r.s.gitIn("app", "gc", "-q", "--prune=now")
			r.settle()
			if whose == "a job" {
				r.s.gitIn("app", "branch", "-q", "-D", "job")
			} else {
				r.a.gitIn("app", "prune-packed")
			}
			r.settle()
			r.settle()
			for i := range 3 {
				if i < 2 {
					r.takeNotes("app")
				}
				r.s.gitIn("app", "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
				r.s.gitIn("app", "gc", "-q", "--prune=now")
				r.settle()
				r.settle()
				if got := r.farSays(); got != want {
					t.Fatalf("after round %d git on the Mac says\n%s\nand said\n%s", i, got, want)
				}
			}
			if n := r.ownPacks(); n != 1 { // git saw the notes the last time, and its pack has all of it
				t.Errorf("the router has %d packs of this server", n)
			}
		})
	}
}

// A program moves a repository with a worktree that only the computer has, and tidies up there, again and again. The notes came along
// from the computer, and its objects, loose or in a pack. So they are none of git's own here, whoever sent them last: what only that
// worktree names stays on every device. When the notes have a whole path of the computer, the server never had them (D-1070): then the
// repository stays in its old place as well, for that worktree, and git goes on there.
func TestUsedGitTidiesUpInARepositoryThatMoved(t *testing.T) {
	for _, c := range []struct {
		relative bool
		then     string
	}{
		{true, "at once"}, {false, "at once"}, {false, "after a restart"}, {false, "moved twice"},
		{false, "packed on the Mac before"}, {false, "packed here while the notes are there"},
	} {
		t.Run(fmt.Sprintf("relative %v, %s", c.relative, c.then), func(t *testing.T) {
			r := treeRig(t, c.relative)
			if text, _ := r.a.read("app-here/.git"); c.relative && !strings.HasPrefix(text, "gitdir: ../") {
				t.Skipf("this git has no relative worktrees: %q", text)
			}
			far, says := []string{r.a.gitIn("app-far", "rev-parse", "HEAD"), r.a.gitIn("app-far", "rev-parse", ":staged.txt")}, r.farSays()
			if c.then == "packed on the Mac before" {
				r.a.gitIn("app", "gc", "-q", "--prune=now")
				r.settle()
			}
			at := "store"
			r.rename(r.s, "app", at)
			r.settle()
			switch c.then {
			case "after a restart":
				r.s.restart()
			case "moved twice":
				r.rename(r.s, at, "shop")
				at = "shop"
			case "packed here while the notes are there":
				r.s.gitIn(at, "gc", "-q", "--prune=now")
			}
			r.settle()
			for range 3 {
				r.takeNotes(at)
				r.s.gitIn(at, "gc", "-q", "--prune=now")
				r.settle()
				r.settle()
				if !c.relative {
					if got := r.farSays(); got != says {
						t.Fatalf("git on the Mac says\n%s\nand said\n%s", got, says)
					}
					far = far[:1] // the commit has a name in the new place too (D-1072)
				}
				for _, id := range far {
					for _, d := range []*device{r.a, r.s} {
						if out, err := d.tryGit(at, "cat-file", "-t", id); err != nil {
							t.Fatalf("%s lost what only the worktree names: %v\n%s", d.name, err, out)
						}
					}
				}
				if there := r.s.exists(at + "/.git/worktrees/app-far/HEAD"); there != c.relative {
					t.Fatalf("the server has the notes: %v", there)
				}
			}
		})
	}
}

// A job makes a worktree of its own in a place that no other device has, and removes it: git's notes of it never leave the server
// (D-1070), and nothing of it is left anywhere.
func TestUsedAWorktreeOfAJobGoes(t *testing.T) {
	for _, app := range []string{"app", "store"} { // the second: a program moves the repository meanwhile
		t.Run(app, func(t *testing.T) {
			r := treeRig(t, true)
			far := r.farSays()
			at := filepath.Join(t.TempDir(), "job")
			r.s.gitIn("app", "worktree", "add", "-q", "-b", "job", at)
			r.settle()
			r.c.noEntry("app/.git/worktrees/job/HEAD")
			if app != "app" {
				r.rename(r.s, "app", app)
				r.settle()
				r.c.noEntry(app + "/.git/worktrees/job/HEAD")
				r.s.gitIn(app, "worktree", "repair")
			}
			r.c.mustEntry(app + "/.git/refs/heads/job")
			r.s.gitIn(app, "worktree", "remove", "--force", at)
			r.s.gitIn(app, "branch", "-q", "-D", "job")
			r.settle()
			r.settle()
			r.c.noEntry(app + "/.git/worktrees/job")
			r.c.noEntry(app + "/.git/refs/heads/job")
			if r.s.exists(app+"/.git/worktrees/job") || r.a.exists(app+"/.git/worktrees/job") {
				t.Error("the notes of the worktree came back")
			}
			if app != "app" {
				return // the Mac's worktree lost its repository with the move, as it does when a person moves one
			}
			if got := r.farSays(); got != far {
				t.Errorf("git on the Mac says\n%s\nand said\n%s", got, far)
			}
		})
	}
}

// A submodule has its repository, with the notes of its worktrees, inside the one of its project.
func TestUsedAWorktreeOfASubmodule(t *testing.T) {
	r := newUsedRig(t, "lib/l.txt")
	a, b := r.a, r.c.device("Air", contract.DeviceLaptop, onlyFlushes)
	a.gitIn("lib", "init", "-q", "-b", "main", "--template=")
	a.commitIn("lib", "first")
	a.mkdir("app")
	a.gitIn("app", "init", "-q", "-b", "main", "--template=")
	a.commitIn("app", "first")
	a.gitIn("app", "branch", "worktrees/try") // a branch, and no notes
	a.gitIn("app", "-c", "protocol.file.allow=always", "submodule", "add", "-q", "../lib", "vendor/lib")
	a.gitIn("app", "commit", "-q", "-m", "a submodule")
	a.gitIn("app/vendor/lib", "-c", "worktree.useRelativePaths=true", "worktree", "add", "-q", "--detach", "../../../lib-fix")
	a.commitIn("lib-fix", "on-no-branch")
	a.write("lib-fix/staged.txt", "staged")
	a.gitIn("lib-fix", "add", "-A")
	a.flush()
	b.apply()
	r.use("app")
	r.settle()
	notes := "app/.git/modules/vendor/lib/worktrees/lib-fix"
	for range 2 {
		r.s.gitIn("app/vendor/lib", "worktree", "prune", "--expire=now")
		r.s.gitIn("app/vendor/lib", "gc", "-q", "--prune=now")
		if text, _ := a.read("lib-fix/.git"); r.s.exists(notes) && strings.HasPrefix(text, "gitdir: ../") {
			t.Fatal("git did not take the notes away")
		}
		for range 2 {
			r.settle()
			b.flush()
			b.apply()
		}
		for _, d := range []*device{a, b} {
			if out, err := d.tryGit("lib-fix", "status", "--short"); err != nil || out != "A  staged.txt" {
				t.Errorf("%s: git in the worktree says %q, %v", d.name, out, err)
			}
			d.gitIn("lib-fix", "fsck", "--full")
		}
		r.c.mustEntry(notes + "/HEAD")
	}
	r.s.gitIn("app", "branch", "-q", "-D", "worktrees/try")
	r.settle()
	r.c.noEntry("app/.git/refs/heads/worktrees/try")
}

// git on the server takes the notes of a worktree away while a computer commits in it: one file of them comes, and the rest is there
// again with it.
func TestUsedAComputerCommitsInTheWorktree(t *testing.T) {
	r := treeRig(t, true)
	r.s.gitIn("app", "worktree", "prune", "--expire=now")
	r.a.commitIn("app-far", "on-the-computer")
	r.a.flush()
	r.settle()
	r.settle()
	b := r.c.device("Air", contract.DeviceLaptop, onlyFlushes)
	b.apply()
	r.settle() // the commit has a name of Air's too (D-1072)
	for _, d := range []*device{r.a, b} {
		if log := d.gitIn("app-far", "log", "--format=%s"); !strings.HasPrefix(log, "on-the-computer\non-no-branch\n") {
			t.Errorf("%s: git in the worktree says %q", d.name, log)
		}
	}
	r.same()
}

// A job gives a folder the name of a plain folder of the owner's, where each thing joins on its own. The rule file in it is only here
// then, as a rule file does not join alone: its delete waits, and the owner hears of it.
func TestUsedARuleFileGoesIntoTheOwnersFolder(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/api/.gitignore", "notes/more/n.txt")
	r.a.write("work/api/.gitignore", "out/\n")
	r.a.flush()
	r.use("work/api")
	r.settle()
	was := r.c.tree()
	r.s.mkdir("notes")
	r.rename(r.s, "work/api", "notes/more")
	r.waitsAs("moved", was)
	r.apart("notes/more/.gitignore taken")
	r.anew("notes/more/.gitignore", "out/\nbuild/\n")
	r.waitsAs("written anew", was)
}
