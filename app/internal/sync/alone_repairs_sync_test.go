package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// What two hostile reviews found in the way of a file that waits alone (alone.go).

// A database that waits by itself for its size goes up when its program ends: the rows go into the database and its -wal away, in one
// commit, whatever another computer did with it before.
func TestALargeDatabaseWhoseProgramEnds(t *testing.T) {
	for _, large := range []bool{true, false} {
		for _, restart := range []bool{false, true} {
			for _, other := range []string{"nobody else", "Beta changed it too", "Beta wrote the version before"} {
				t.Run(fmt.Sprintf("large %v, restart %v, %s", large, restart, other), func(t *testing.T) {
					if large {
						tiny(t, 2*dbPageMin, 1<<40)
					}
					c, clk := newCluster(t), fakes.NewClock(time.Now())
					a := c.device("Alpha", contract.DeviceLaptop, withClock(clk), withFiles(map[string]string{"p/main.py": "print()", "p/app.db": dbText("0")}))
					a.flush()
					b := c.device("Beta", contract.DeviceLaptop, withClock(clk))
					b.apply()
					if other == "Beta wrote the version before" {
						b.putDB("p/app.db", "7", "more 7")
						b.flush()
						a.apply()
					} else {
						a.putDB("p/app.db", "8", "more 8")
						a.flush()
					}
					if other == "Beta changed it too" {
						b.putDB("p/app.db", "5", "")
					}
					if restart {
						a.restart()
					}
					a.putDB("p/app.db", "9", "")
					for end := time.Now().Add(15 * time.Second); c.remoteContent("p/app.db") != dbText("9"); time.Sleep(20 * time.Millisecond) {
						if time.Now().After(end) {
							t.Fatalf("the new rows do not go up: %+v, it says %+v", a.s.Status()[0], a.s.Warnings())
						}
						clk.Advance(2 * time.Second)
						for _, d := range []*device{a, b} {
							_, _ = d.s.Flush(testCtx(t), testNS)
							_, _ = d.s.Apply(testCtx(t), testNS)
						}
					}
					if _, there := c.entry("p/app.db-wal"); there {
						t.Fatal("the router has the new rows with the -wal of before")
					}
				})
			}
		}
	}
}

// A renamed file that changes each time that it is about to go up stays on the other machines at its old place until it is up. A large
// one is named after gitLockMaxWaitMs, and no longer once it is up.
func TestAFileThatNeverStandsStill(t *testing.T) {
	for _, large := range []bool{true, false} {
		t.Run(fmt.Sprintf("large %v", large), func(t *testing.T) {
			if large {
				tiny(t, gb, 100*gb)
			}
			r, _ := newFullRig(t, 100*gb, func(d *device) {
				aProject(d)
				d.write("p1/logs/run.log", text("the log", 3*gb))
			})
			r.until("all", 100*time.Millisecond, 20*time.Second, r.allUp)
			var tries atomic.Int64
			r.d.hook(func(st *testStorage) {
				st.onMissing = func() {
					tries.Add(1)
					r.d.write("p1/run-1.log", text("the log", 3*gb)+fmt.Sprintf("line %d", tries.Load()))
				}
			})
			r.renamed("p1/logs/run.log", "p1/run-1.log", 100)
			if err := os.Remove(r.d.abs("p1/logs")); err != nil {
				t.Fatal(err)
			}
			r.e.notify([]string{"p1/logs"}, false)
			ends := r.clk.Now().Add(12 * time.Minute)
			r.until("its name", time.Second, 13*time.Minute, func() bool {
				if _, there := r.c.entry("p1/logs/run.log"); !there {
					t.Fatalf("after %d tries the other machines have the log under no name", tries.Load())
				}
				return len(r.d.stays()) == 1 || !large && r.clk.Now().After(ends)
			})
			if tries.Load() < 10 {
				t.Fatalf("it was tried %d times", tries.Load())
			}
			if w := r.d.stays()["p1/run-1.log"]; large && w.Details["rule"] != ruleNotWhole {
				t.Fatalf("it is named %+v", r.d.stays())
			}
			r.d.hook(func(st *testStorage) { st.onMissing = nil })
			r.until("the end", time.Second, time.Minute, func() bool { return r.d.up("p1/run-1.log") && r.allUp() && len(r.d.stays()) == 0 })
			r.c.noEntry("p1/logs/run.log")
			r.c.noEntry("p1/logs")
		})
	}
}

// renamed moves a file of the rig's device and adds bytes to it, as a person does who gives it a new name and goes on with it.
func (r *retryRig) renamed(from, to string, more int) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(r.d.abs(to)), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Rename(r.d.abs(from), r.d.abs(to)); err != nil {
		r.t.Fatal(err)
	}
	f, err := os.OpenFile(r.d.abs(to), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		r.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text("more", more)); err != nil {
		r.t.Fatal(err)
	}
	r.e.notify([]string{from, to}, false)
}

// A file that got a new name and other text is on the other machines under one of its names at every moment, with room and without,
// whatever its size and however much was added, also when the folder that it was in is gone.
func TestARenamedAndChangedFileIsAlwaysSomewhere(t *testing.T) {
	for _, tc := range []struct {
		was, more int
		large     bool
	}{{5000, 100, false}, {5000, 6000, false}, {200, 3000, false}, {5_000_000, 100, false}, {5_000_000, 100, true}} {
		for _, room := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d bytes and %d more, large %v, room %v", tc.was, tc.more, tc.large, room), func(t *testing.T) {
				if tc.large {
					tiny(t, gb, 100*gb)
				}
				r, h := newFullRig(t, 50*gb, func(d *device) {
					aProject(d)
					d.write("p1/old/notes.md", text("the notes", tc.was))
				})
				r.until("all", 100*time.Millisecond, 40*time.Second, r.allUp)
				b := r.c.device("Beta", contract.DeviceLaptop, withClock(r.clk))
				b.apply()
				if !room {
					h.change(func() { h.budget = 1; h.tell() })
				}
				r.renamed("p1/old/notes.md", "p1/new/plan.md", tc.more)
				if err := os.Remove(r.d.abs("p1/old")); err != nil {
					t.Fatal(err)
				}
				r.e.notify([]string{"p1/old", "p1/new"}, false)
				look := func() {
					r.advance(500*time.Millisecond, 100*time.Millisecond)
					b.apply()
					if !b.exists("p1/old/notes.md") && !b.exists("p1/new/plan.md") {
						t.Fatalf("Beta has it under no name; Alpha says %+v", r.d.s.Warnings())
					}
				}
				for range 30 {
					look()
				}
				if !room {
					if r.d.exists("p1/old") || len(r.d.stays()) != 1 {
						t.Fatalf("Alpha has the old folder again: %v, or does not name the file: %+v", r.d.exists("p1/old"), r.d.s.Warnings())
					}
					h.change(func() { h.budget = 100 * gb })
				}
				for range 1500 {
					if look(); r.allUp() && r.d.up("p1/new/plan.md") {
						break
					}
				}
				r.wantUp(true, "p1/new/plan.md")
				r.c.noEntry("p1/old/notes.md")
				r.c.noEntry("p1/old")
			})
		}
	}
}

// So it is with more files than one commit holds: the deletes of the last commits belong to files of the first ones.
func TestManyRenamedAndChangedFilesWithoutRoom(t *testing.T) {
	const n = 1300
	r, h := newFullRig(t, 50*gb, func(d *device) {
		aProject(d)
		for i := range 4 * n { // so many that these deletes are no large part of the folder (state.md §9)
			d.write(fmt.Sprintf("p1/rest/%d.txt", i), "x")
		}
		for i := range n {
			d.write(fmt.Sprintf("p1/old/%d.txt", i), text(fmt.Sprint("text ", i, " "), 100))
		}
	})
	r.until("all", 100*time.Millisecond, 2*time.Minute, r.allUp)
	h.change(func() { h.budget = 1; h.tell() })
	for i := range n {
		r.renamed(fmt.Sprintf("p1/old/%d.txt", i), fmt.Sprintf("p1/new/%d.txt", i), 50)
	}
	r.advance(20*time.Second, time.Second)
	if g := r.d.s.Guards(); len(g) != 0 {
		t.Fatalf("the deletes wait for an answer, so this test shows nothing: %+v", g)
	}
	for i := range n {
		_, old := r.c.entry(fmt.Sprintf("p1/old/%d.txt", i))
		_, now := r.c.entry(fmt.Sprintf("p1/new/%d.txt", i))
		if !old && !now {
			t.Fatalf("file %d is on no other machine", i)
		}
	}
}

// A system can give the number of a deleted file to the next new one. That is no rename: the delete goes at once and makes room.
func TestADeletedFileWhoseNumberCameBackGoes(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 50*gb, func(d *device) {
		aProject(d)
		d.write("p1/old.bin", text("old", 3*gb))
	})
	r.until("all", 100*time.Millisecond, 40*time.Second, r.allUp)
	h.change(func() { h.budget = 1; h.tell() })
	if err := r.e.call(r.ctx, func(context.Context) error {
		r.e.fs.whenMade = func(dirHandle, string) int64 { return time.Now().Add(time.Hour).UnixNano() }
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.renamed("p1/old.bin", "p1/new.bin", 100)
	r.until("the delete", 100*time.Millisecond, 10*time.Second, func() bool { _, there := r.c.entry("p1/old.bin"); return !there })
	r.until("the name", 100*time.Millisecond, 10*time.Second, func() bool { return len(r.d.stays()) == 1 })
}

// Many small files that had no room go up together once there is some, and a router that has none, or that tells of room and stores
// nothing, is not asked for each of them.
func TestManySmallFilesWithoutRoomGoTogether(t *testing.T) {
	for _, tc := range []struct {
		what string
		n    int
		set  func(h *fullHub)
		hour int // the most requests in an hour of waiting
	}{
		{"no room", 600, func(h *fullHub) { h.budget = h.used + 1000 }, 7},
		{"no room", 3000, func(h *fullHub) { h.budget = h.used + 1000 }, 10},
		{"room that is none", 300, func(h *fullHub) { h.refuses = true }, 60},
		{"room that is none", 3000, func(h *fullHub) { h.refuses = true }, 60},
		{"a router that tells no room", 600, func(h *fullHub) { h.old, h.budget = true, h.used }, 60},
	} {
		t.Run(fmt.Sprintf("%s, %d files", tc.what, tc.n), func(t *testing.T) {
			r, h := newFullRig(t, 3*gb, aProject)
			h.change(func() { tc.set(h); h.tell() })
			for i := range tc.n {
				p := fmt.Sprintf("p1/many/f%05d.txt", i)
				r.d.write(p, text(p, 3000))
			}
			r.e.notify([]string{"p1/many"}, false)
			r.until("the refusal", 100*time.Millisecond, 30*time.Second, r.failed)
			r.advance(5*time.Second, time.Second)
			if got := r.d.stays(); len(got) != contract.SyncProblemsMax {
				t.Fatalf("%d files are named", len(got))
			}
			h.sent()
			r.advance(time.Hour, 10*time.Second)
			var asked []string
			h.change(func() { asked = slices.Clone(h.requests) })
			if all, _ := h.sent(); all > tc.hour || all < 5 {
				t.Fatalf("%d requests in an hour: %v", all, asked[:min(len(asked), 40)])
			}
			if w := r.d.waiting(); w == nil || w.Files != int64(tc.n) || !r.failed() {
				t.Fatalf("after an hour: %+v, an error: %v", w, r.failed())
			}

			h.change(func() { h.old, h.refuses, h.budget = false, false, 100*gb })
			commits := len(r.d.st.requests())
			r.until("all of them", 10*time.Second, 20*time.Minute, func() bool { return r.allUp() && !r.failed() })
			h.change(func() { asked = slices.Clone(h.requests) })
			all, _ := h.sent()
			all += len(r.d.st.requests()) - commits
			if most := 10 + tc.n/100; tc.n == 600 && all > 10 || all > most {
				t.Fatalf("%d requests for %d files: %v", all, tc.n, asked)
			}
		})
	}
}

// Room for a part of them: the smallest go, the others wait on, each with its name.
func TestSomeOfTheWaitingSmallFilesHaveRoom(t *testing.T) {
	r, h := newFullRig(t, 3*gb, aProject)
	h.change(func() { h.budget = h.used + 100; h.tell() })
	for i := range 10 {
		p := fmt.Sprintf("p1/f%d.bin", i)
		r.d.write(p, text(p, (i+1)*10_000))
		r.e.notify([]string{p}, false)
	}
	r.until("the names", 100*time.Millisecond, 10*time.Second, func() bool { return len(r.d.stays()) == 10 })
	h.change(func() { h.budget = h.used + 65_000 }) // 10, 20 and 30 thousand, with what the router counts for each
	r.until("three of them", 10*time.Second, 11*time.Minute, func() bool { return len(r.d.stays()) == 7 })
	r.wantUp(true, "p1/f0.bin", "p1/f1.bin", "p1/f2.bin")
	r.wantUp(false, "p1/f3.bin")
	r.d.remove("p1/f9.bin")
	r.e.notify([]string{"p1/f9.bin"}, false)
	r.until("one less", 100*time.Millisecond, 10*time.Second, func() bool { return len(r.d.stays()) == 6 })
	h.change(func() { h.budget = 100 * gb })
	r.until("the rest", 10*time.Second, 11*time.Minute, func() bool { return r.allUp() && !r.failed() && len(r.d.stays()) == 0 })
}

// An object of git that is over the limit holds the commits of its repository, and it is named, whatever lines a person adds for it. Only
// a line for the whole .git ends that. What git-lfs keeps holds nothing: no commit needs it.
func TestALineForAnObjectOverTheLimit(t *testing.T) {
	const pack, lfs, branch = "p1/.git/objects/pack/pack-1.pack", "p1/.git/lfs/objects/ab/cd/abcd", "p1/.git/refs/heads/main"
	for _, tc := range []struct {
		big, line string
		up        bool // the commits go up
		names     string
	}{
		{pack, pack, false, pack},
		{pack, "*.pack", false, pack},
		{pack, "p1/.git/objects/pack/", false, branch},
		{pack, "p1/.git/objects/", false, branch},
		{pack, "p1/.git/", false, ""},
		{lfs, "", true, lfs},
		{lfs, lfs, true, ""},
	} {
		t.Run(strings.ReplaceAll(tc.big+" "+tc.line, "/", "_"), func(t *testing.T) {
			tiny(t, 2*gb, 4*gb)
			r, _ := newFullRig(t, 100*gb, aProject)
			commit := func(x string) {
				r.d.write("p1/"+objectPath(strings.Repeat(x, 40)), "a commit "+x)
				r.e.notify([]string{"p1/" + objectPath(strings.Repeat(x, 40))}, false)
				r.edit(branch, strings.Repeat(x, 40)+"\n")
				r.advance(time.Minute, time.Second)
			}
			right := func(when string) {
				t.Helper()
				if got := r.d.up(branch); got != tc.up {
					t.Fatalf("%s: the commits are at the router: %v", when, got)
				}
				_, named := r.d.stays()[tc.names]
				if got := r.d.stays(); tc.names != "" && !named || tc.names == "" && len(got) != 0 {
					t.Fatalf("%s: it names %+v, want %q", when, got, tc.names)
				}
				if tc.names == branch && r.d.stays()[branch].Details["rule"] != ruleLeftOut {
					t.Fatalf("%s: it names %+v", when, r.d.stays())
				}
			}
			r.d.write(tc.big, text("big", 5*gb))
			r.e.notify([]string{"p1/.git"}, true)
			r.until("the name", 100*time.Millisecond, 20*time.Second, func() bool { return len(r.d.stays()) == 1 })
			commit("a")
			if tc.line != "" {
				r.edit(".lunafoldignore", tc.line+"\n")
				r.until("the rule", 100*time.Millisecond, 10*time.Second, func() bool { return r.d.up(".lunafoldignore") })
			}
			commit("b")
			right("after the line")
			r.advance(2*time.Hour, 10*time.Second)
			right("two hours later")
			r.d.restart()
			r.e = r.d.s.engine(testNS)
			commit("c")
			right("after a restart")

			// The file goes, and the line too: everything is there.
			r.d.remove(tc.big)
			r.d.remove(".lunafoldignore")
			r.e.notify(nil, true)
			for end := r.clk.Now().Add(2 * time.Minute); !r.d.up(branch) || len(r.d.stays()) != 0; r.advance(time.Second, time.Second) {
				if r.clk.Now().After(end) {
					_, there := r.c.entry(".lunafoldignore")
					here, _ := r.d.read(branch)
					_ = r.e.call(r.ctx, func(context.Context) error {
						r.e.upRules.reset()
						t.Logf("DEBUG rule file at hub %v, here %v; branch here %.5s hub %.5s; rec %+v; rule %+v objects %+v; left %v busy %v pending %v firsts %d lone %v tooLarge %v leftout %v %v refused %+v former %v dirtyAll %v",
							there, r.d.exists(".lunafoldignore"), here, r.c.remoteContent(branch), r.e.recs[branch], r.e.upRules.decide(branch, false), r.e.upRules.decide("p1/.git/objects", true), r.e.left, r.e.busy,
							len(r.e.pending), len(r.e.firsts), r.e.lone, r.e.tooLarge, r.e.meta.LeftOut, r.e.meta.LeftRules, r.e.refused, r.e.former, r.e.dirtyAll)
						return nil
					})
					t.Fatalf("the commits do not go up: %+v, %+v, waiting %q", r.d.s.Status()[0], r.d.s.Warnings(), r.d.s.PendingPaths(testNS))
				}
			}
		})
	}
}

// The way out that the line of a pack names, with a real git: smaller packs, and the commits go up.
func TestGitMakesSmallerPacks(t *testing.T) {
	tiny(t, 100*gb, 3*gb/2)
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop)
	d.write("p1/main.py", "print()")
	d.gitIn("p1", "init", "-q", "-b", "main")
	for i := range 4 {
		d.write(fmt.Sprintf("p1/part%d.bin", i), string(noise(uint64(i), 7*gb/10)))
	}
	d.gitIn("p1", "add", "-A")
	d.gitIn("p1", "commit", "-qm", "large")
	lost := strings.TrimSpace(d.gitIn("p1", "commit-tree", "-p", "HEAD", "-m", "on no branch", "HEAD^{tree}"))
	d.gitIn("p1", "repack", "-adkq")
	d.rescan()
	const branch = "p1/.git/refs/heads/main"
	if named := d.stays(); len(named) != 1 || d.up(branch) {
		t.Fatalf("a pack over the limit: it names %+v, the branch is up: %v", named, d.up(branch))
	}
	d.gitIn("p1", "repack", "-adk", "--max-pack-size=1m") // the smallest that git takes; the words say 4g
	d.gitIn("p1", "cat-file", "-e", lost)                 // -k keeps what no branch has: it may be all that is left of somebody's work
	eventually(t, time.Minute, "the commits", func() bool { d.rescan(); return d.up(branch) && len(d.stays()) == 0 })
	b := c.device("Beta", contract.DeviceLaptop)
	b.apply()
	if out := b.gitIn("p1", "fsck", "--full"); strings.Contains(out, "missing") {
		t.Fatalf("Beta's repository: %s", out)
	}
	if got, want := b.gitIn("p1", "log", "--format=%s"), "large"; got != want {
		t.Fatalf("Beta's log: %q", got)
	}
}

// A device says which large file comes to it now, and nothing once that is here.
func TestTheLargeFileThatComesNow(t *testing.T) {
	tiny(t, 2*gb, 100*gb)
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.write("p2/film.mp4", text("film", 20*gb))
	a.write("p2/clip.mp4", text("clip", 3*gb))
	a.write("p1/a.txt", "one")
	a.rescan()
	a.flush()
	begun, let := make(chan struct{}, 100), make(chan struct{})
	b.hook(func(st *testStorage) {
		st.onGetBlob = func(string) error { begun <- struct{}{}; <-let; return nil }
	})
	done := make(chan error, 1)
	go func() { _, err := b.s.Apply(testCtx(t), testNS); done <- err }()
	eventually(t, 20*time.Second, "the film", func() bool { f := b.s.ComesNow(testNS); return f != nil && f.Path == "p2/film.mp4" })
	if f := b.s.ComesNow(testNS); f.Bytes != 20*gb {
		t.Fatalf("it says %+v", f)
	}
	if f := b.s.ComesNow("spc_other"); f != nil {
		t.Fatalf("another folder has %+v", f)
	}
	close(let)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if f := b.s.ComesNow(testNS); f != nil || !b.exists("p2/film.mp4") {
		t.Fatalf("it is here, and %+v still comes", f)
	}
}

// What can wait never gets the last part of the router's own storage, so its limit is said without that part.
func TestTheLimitThatIsSaid(t *testing.T) {
	r, _ := newFullRig(t, 3*gb, aProject)
	if err := r.e.call(r.ctx, func(context.Context) error {
		r.e.lone["large.bin"], r.e.lone["small.txt"] = false, true
		for budget, want := range map[int64][2]int64{
			contract.DoRoomBytes:        {contract.DoRoomBytes - contract.DoRoomReserveBytes, contract.DoRoomBytes},
			contract.StorageBudgetBytes: {contract.StorageBudgetBytes, contract.StorageBudgetBytes},
			0:                           {0, 0},
		} {
			r.d.cfg.settings.StorageBudgetBytes = budget
			if got := [2]int64{r.e.mostFor("large.bin"), r.e.mostFor("small.txt")}; got != want {
				t.Errorf("of %d a large and a small file can have %d, want %d", budget, got, want)
			}
		}
		clear(r.e.lone)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
