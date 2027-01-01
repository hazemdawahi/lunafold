package sync

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// One file that cannot go waits alone (state.md §2.5). As in firstcopy_room_sync_test.go a GB is a MB here.

// tiny makes a large file one of large bytes, and the limit of one file most bytes.
func tiny(t *testing.T, large, most int64) {
	wasLarge, wasMost := aloneBytes, maxFileBytes
	aloneBytes, maxFileBytes = large, most
	t.Cleanup(func() { aloneBytes, maxFileBytes = wasLarge, wasMost })
}

// stays are the warnings that name what is only here for its size, by path.
func (d *device) stays() map[string]contract.Warning {
	out := map[string]contract.Warning{}
	for _, w := range d.warnings(contract.WarnInvalidName) {
		out[w.Details["path"].(string)] = w
	}
	return out
}

// namesOnly checks that the only file named is p, with its size, the rule and the limit as a number.
func (d *device) namesOnly(p, rule string, bytes, limit int64) {
	d.t.Helper()
	all := d.stays()
	w, ok := all[p]
	if !ok || len(all) != 1 || w.Details["rule"] != rule || w.Details["bytes"] != bytes || w.Details["limit"] != limit {
		d.t.Fatalf("%s names %+v, want %s: %s, %d bytes, limit %d", d.name, all, p, rule, bytes, limit)
	}
}

func (h *fullHub) stored() (n int64) { h.change(func() { n = h.used }); return n }

// up reports whether the router has p as it is on the disk.
func (d *device) up(p string) bool {
	here, ok := d.read(p)
	_, there := d.c.entry(p)
	return ok && there && d.c.remoteContent(p) == here
}

func (r *retryRig) wantUp(want bool, paths ...string) {
	r.t.Helper()
	for _, p := range paths {
		if got := r.d.up(p); got != want {
			r.t.Fatalf("the router has %s: %v, want %v", p, got, want)
		}
	}
}

// aProject is a repository that the router has whole.
func aProject(d *device) { d.project("p1", gb/8, 1) }

// A film of 5 GB in a project with a room of 3: the edits beside it go on, a delete too, nothing of the film is sent, and the film goes
// by itself once there is room.
func TestALargeFileWithoutRoomWaitsAlone(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 3*gb, aProject)
	budget := int64(3*gb + gb/2)
	if err := r.e.call(r.ctx, func(context.Context) error { r.d.cfg.settings.StorageBudgetBytes = budget; return nil }); err != nil {
		t.Fatal(err)
	}
	r.d.write("p1/film.mp4", text("film", 5*gb))
	r.d.write("p1/a.txt", "an edit beside the film")
	r.e.notify([]string{"p1/film.mp4", "p1/a.txt"}, false)
	r.until("the edit", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.up("p1/a.txt") })
	r.until("the name of the film", 100*time.Millisecond, 5*time.Second, func() bool { return len(r.d.stays()) == 1 })
	r.c.noEntry("p1/film.mp4")
	if h.stored() > gb {
		t.Fatalf("%d bytes are stored: a part of the film went up", h.stored())
	}
	r.d.namesOnly("p1/film.mp4", ruleNoRoom, 5*gb, budget)
	r.d.quiet() // no error, and it holds no start and no handoff
	if st := r.now(); st.PendingUploads != 1 || st.Waiting == nil || st.Waiting.Files != 1 || st.Waiting.Bytes != 5*gb {
		t.Fatalf("a folder with a file that is only here: %+v, waiting %+v", st, st.Waiting)
	}
	if files, _ := r.d.s.Unsent(testNS); len(files) != 1 || files[0].Path != "p1/film.mp4" || !files[0].Held || files[0].Why != contract.JobResultNoRoom {
		t.Fatalf("not sent: %+v", files)
	}

	h.sent()
	r.edit("p1/b.txt", "another one")
	r.until("the next edit", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.up("p1/b.txt") })
	r.d.remove("p1/a.txt")
	r.e.notify([]string{"p1/a.txt"}, false)
	r.until("the delete", 100*time.Millisecond, 5*time.Second, func() bool { _, ok := r.c.entry("p1/a.txt"); return !ok })
	h.sent()
	r.advance(time.Hour, 10*time.Second)
	if all, _ := h.sent(); all < 5 || all > 7 {
		t.Fatalf("%d requests in an hour for one file that waits", all)
	}
	r.d.namesOnly("p1/film.mp4", ruleNoRoom, 5*gb, budget)

	h.change(func() { h.budget = 20 * gb })
	r.until("the film", 10*time.Second, 11*time.Minute, r.allUp)
	r.wantUp(true, "p1/film.mp4")
	if got := r.d.stays(); len(got) != 0 {
		t.Fatalf("it is there, and still named: %+v", got)
	}
}

// A new project with one file that has no room: the code of it is there whole, and only the file waits.
func TestANewProjectGoesWithoutItsLargeFile(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 3*gb, func(d *device) {
		d.project("p1", gb, 1)
		d.write("p1/data/film.mp4", text("film", 5*gb))
		d.project("p2", gb, 2)
	})
	r.wantUp(true, "p1/a.txt", "p1/src/b.txt", "p1/.git/HEAD", "p1/.git/refs/heads/main")
	r.d.there([]string{"p2"}, "p2")
	r.c.noEntry("p1/data/film.mp4")
	r.d.namesOnly("p1/data/film.mp4", ruleNoRoom, 5*gb, 0)
	r.d.quiet()

	// After a new start it is the same, and what changes in the project goes up in the usual seconds.
	r.d.restart()
	r.e = r.d.s.engine(testNS)
	r.edit("p1/a.txt", "a new line")
	r.until("the edit", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.up("p1/a.txt") })
	r.d.namesOnly("p1/data/film.mp4", ruleNoRoom, 5*gb, 0)
	h.change(func() { h.budget = 20 * gb })
	r.until("the film", 10*time.Second, 11*time.Minute, r.allUp)
	r.wantUp(true, "p1/data/film.mp4")
}

// On a router that is almost full the small ones of a round go, and so do the deletes: else nobody could make room. What does not fit
// is an error of the folder, and the old place of a text that waits stays.
func TestWhatFitsGoesBesideWhatDoesNot(t *testing.T) {
	r, h := newFullRig(t, 3*gb, func(d *device) {
		aProject(d)
		d.write("p1/old.bin", text("old", 2*gb))
		d.write("p1/notes.md", "the notes of a year")
	})
	h.change(func() { h.budget = h.used + 100_000; h.tell() })
	r.d.write("p1/new.bin", text("new", gb))
	r.d.write("p1/small.txt", text("small", 5000))
	r.d.remove("p1/old.bin")
	r.d.remove("p1/notes.md")
	r.d.write("p1/notes-2.md", "the notes of a year, and a line")
	r.e.notify([]string{"p1"}, false)
	for _, p := range []string{"p1/new.bin", "p1/small.txt", "p1/old.bin", "p1/notes.md", "p1/notes-2.md"} {
		r.e.notify([]string{p}, false)
	}
	r.until("the small one", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.up("p1/small.txt") })
	r.wantUp(true, "p1/notes-2.md")
	r.c.noEntry("p1/old.bin")
	r.c.noEntry("p1/notes.md")
	r.c.noEntry("p1/new.bin")
	r.until("the error", 100*time.Millisecond, 5*time.Second, r.failed)
	if e := r.now().LastError; e.Code != contract.CodeInsufficientStorage {
		t.Fatalf("the error: %+v", e)
	}
	r.d.namesOnly("p1/new.bin", ruleNoRoom, gb, 0)

	// Now nothing fits: the text that moved stays at its old place on the other machines.
	h.change(func() { h.budget = 1; h.tell() })
	r.d.remove("p1/notes-2.md")
	r.d.write("p1/notes-3.md", "the notes of a year, and two lines")
	r.e.notify([]string{"p1/notes-2.md", "p1/notes-3.md"}, false)
	r.d.remove("p1/small.txt")
	r.e.notify([]string{"p1/small.txt"}, false)
	r.until("the delete", 100*time.Millisecond, 5*time.Second, func() bool { _, ok := r.c.entry("p1/small.txt"); return !ok })
	if got := r.c.remoteContent("p1/notes-2.md"); got != "the notes of a year, and a line" {
		t.Fatalf("the notes are only here: %q", got)
	}
	h.change(func() { h.budget = 20 * gb })
	r.until("the rest", 10*time.Second, 11*time.Minute, func() bool { return r.allUp() && !r.failed() })
	r.wantUp(true, "p1/new.bin", "p1/notes-3.md")
	r.c.noEntry("p1/notes-2.md")
}

// A pack without room holds back what needs it, and nothing else: no branch goes before its objects, and the project is named.
func TestAPackWithoutRoomHoldsItsRepository(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 3*gb, aProject)
	const pack, branch = "p1/.git/objects/pack/pack-1.pack", "p1/.git/refs/heads/main"
	was := r.c.remoteContent(branch)
	r.d.write(pack, text("pack", 5*gb))
	for _, c := range []string{"a", "b"} { // else its branch stays here (afterItsCommit)
		r.d.write("p1/"+objectPath(strings.Repeat(c, 40)), "a commit whose files are in the pack")
	}
	r.d.write(branch, strings.Repeat("a", 40)+"\n")
	r.d.write("p1/a.txt", "the work of that commit")
	r.e.notify([]string{"p1/.git/objects", pack, branch, "p1/a.txt"}, false)
	r.until("the work", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.up("p1/a.txt") })
	r.until("the name", 100*time.Millisecond, 5*time.Second, func() bool { return len(r.d.stays()) == 1 })
	still := func() {
		t.Helper()
		if got := r.c.remoteContent(branch); got != was {
			t.Fatal("the branch went before its objects")
		}
		w := r.d.stays()["p1/.git"]
		if w.Details["project"] != "p1" || w.Details["rule"] != ruleNoRoom {
			t.Fatalf("the project that is not complete elsewhere: %+v", r.d.stays())
		}
	}
	still()
	// The next commit, by the watcher's word of its branch alone.
	r.edit(branch, strings.Repeat("b", 40)+"\n")
	r.edit("p1/a.txt", "more work")
	r.until("more work", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.up("p1/a.txt") })
	still()
	h.change(func() { h.budget = 20 * gb })
	r.until("the repository", 10*time.Second, 11*time.Minute, r.allUp)
	r.wantUp(true, pack, branch)
}

// The same with a pack that is over the limit of one file, which never goes: until git has made smaller ones.
func TestAPackOverTheLimitHoldsItsRepository(t *testing.T) {
	tiny(t, 2*gb, 4*gb)
	r, h := newFullRig(t, 100*gb, aProject)
	const pack, branch = "p1/.git/objects/pack/pack-1.pack", "p1/.git/refs/heads/main"
	was := r.c.remoteContent(branch)
	r.d.write(pack, text("pack", 5*gb))
	for _, c := range []string{"a", "b"} { // else its branch stays here (afterItsCommit)
		r.d.write("p1/"+objectPath(strings.Repeat(c, 40)), "a commit whose files are in the pack")
	}
	r.d.write(branch, strings.Repeat("a", 40)+"\n")
	r.d.write("p1/a.txt", "the work of that commit")
	r.e.notify([]string{"p1/.git/objects", pack, branch, "p1/a.txt"}, false)
	r.until("the work", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.up("p1/a.txt") })
	r.edit(branch, strings.Repeat("b", 40)+"\n")
	r.advance(10*time.Second, time.Second)
	if got := r.c.remoteContent(branch); got != was {
		t.Fatal("the branch went before its objects")
	}
	r.d.namesOnly(pack, "maxFileBytes", 5*gb, 4*gb)
	if w := r.d.stays()[pack]; w.Details["project"] != "p1" {
		t.Fatalf("the project that is not complete elsewhere: %+v", w)
	}
	h.sent()
	r.advance(10*time.Minute, 10*time.Second)
	if all, _ := h.sent(); all != 0 {
		t.Fatalf("%d requests for what never goes", all)
	}
	r.d.remove(pack)
	r.d.write("p1/.git/objects/pack/pack-2.pack", text("two", 2*gb))
	r.e.notify([]string{"p1/.git/objects/pack"}, false)
	r.until("the repository", 100*time.Millisecond, 10*time.Second, func() bool { return r.d.up(branch) })
	r.wantUp(true, "p1/.git/objects/pack/pack-2.pack")
	if got := r.d.stays(); len(got) != 0 {
		t.Fatalf("still named: %+v", got)
	}
}

// A day whose larger part is used up: the large file waits for the next one, and the edits have what is kept for them.
func TestALargeFileWaitsForTheNextDayAlone(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 10*gb, aProject)
	h.change(func() { h.resetAt = r.clk.Now().Add(2 * time.Hour) })
	r.d.write("p1/film.mp4", text("film", 2*gb))
	r.d.write("p1/a.txt", "an edit beside the film")
	r.e.notify([]string{"p1/film.mp4", "p1/a.txt"}, false)
	r.until("the edit", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.up("p1/a.txt") })
	r.until("the wait", 100*time.Millisecond, 5*time.Second, func() bool { w := r.d.waiting(); return w != nil && w.For == contract.WaitForDay })
	r.d.quiet()
	if files, _ := r.d.s.Unsent(testNS); len(files) != 1 || files[0].Path != "p1/film.mp4" || files[0].Why != contract.JobResultDay {
		t.Fatalf("not sent: %+v", files)
	}
	r.edit("p1/b.txt", "another one")
	r.until("the next edit", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.up("p1/b.txt") })
	r.c.noEntry("p1/film.mp4")
	r.until("the film", 30*time.Second, 2*time.Hour+15*time.Minute, r.allUp)
	r.wantUp(true, "p1/film.mp4")
}

// A file waits for the next day. The day begins, and then an edit has no room: from then on the room is what the person hears of, for
// both, and no longer a day that is over.
func TestWhatWaitedForTheDayWaitsForRoom(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 10*gb, aProject)
	h.change(func() { h.resetAt = r.clk.Now().Add(2 * time.Hour) })
	r.edit("p1/film.mp4", text("film", 2*gb))
	r.until("the wait for the day", 100*time.Millisecond, 5*time.Second, func() bool { w := r.d.waiting(); return w != nil && w.For == contract.WaitForDay })
	h.change(func() { h.resetAt, h.budget = time.Time{}, h.used+gb/4; h.tell() })
	r.edit("p1/set.bin", text("set", gb/2))
	r.until("the wait for room", 100*time.Millisecond, 5*time.Second, func() bool {
		w, named := r.d.waiting(), r.d.stays()
		return w != nil && w.For == contract.WaitForRoom && named["p1/film.mp4"].Details["rule"] == ruleNoRoom && named["p1/set.bin"].Details["rule"] == ruleNoRoom
	})
	h.change(func() { h.budget = 10 * gb; h.tell() })
	r.until("both", time.Second, 3*time.Hour, r.allUp)
	r.wantUp(true, "p1/film.mp4", "p1/set.bin")
}

// A router that tells no room, or whose room another device took meanwhile, refuses in the middle: the rest of the round still goes.
func TestARefusalInTheMiddleHoldsOneFile(t *testing.T) {
	r, h := newFullRig(t, 3*gb, aProject)
	h.change(func() { h.old, h.budget = true, h.used+100_000; h.tell() })
	r.d.write("p1/new.bin", text("one", 4*gb)+text("two", 4*gb)+text("three", 4*gb)) // three contents
	r.d.write("p1/small.txt", text("small", 500))
	r.d.remove("p1/src/b.txt")
	r.e.notify([]string{"p1/new.bin", "p1/small.txt", "p1/src/b.txt"}, false)
	r.until("the delete", 100*time.Millisecond, 5*time.Second, func() bool { _, ok := r.c.entry("p1/src/b.txt"); return !ok })
	r.until("the error", 100*time.Millisecond, 5*time.Second, r.failed)
	h.sent()
	r.advance(time.Hour, 10*time.Second)
	var asked []string
	h.change(func() { asked = slices.Clone(h.requests) })
	if all, _ := h.sent(); all > 6*4 {
		t.Fatalf("%d requests in an hour on a full router: %v", all, asked)
	}
	h.change(func() { h.old, h.budget = false, 100*gb })
	r.until("the rest", 10*time.Second, 11*time.Minute, func() bool { return r.allUp() && !r.failed() })
	r.wantUp(true, "p1/new.bin", "p1/small.txt")
}

// What becomes of a file while it waits: it grows, it moves, it goes. It is sent as it is then, and its old place goes with it.
func TestALargeFileChangesWhileItWaits(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 5*gb, func(d *device) {
		aProject(d)
		d.write("p1/film.mp4", text("film", 2*gb))
		d.write("p1/other.mp4", text("other", 2*gb))
	})
	r.wantUp(true, "p1/film.mp4", "p1/other.mp4")
	first := r.c.remoteContent("p1/film.mp4")
	r.edit("p1/film.mp4", text("longer", 3*gb))
	r.until("the wait", 100*time.Millisecond, 5*time.Second, func() bool { return len(r.d.stays()) == 1 })
	if r.c.remoteContent("p1/film.mp4") != first {
		t.Fatal("the version from before is gone")
	}
	if files, _ := r.d.s.Unsent(testNS); len(files) != 1 || files[0].Why != contract.JobResultNoRoom || !files[0].Older {
		t.Fatalf("nobody hears that the others have the older film: %+v", files)
	}
	r.edit("p1/film.mp4", text("longest", 4*gb))
	r.until("its new size", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.stays()["p1/film.mp4"].Details["bytes"] == int64(4*gb) })
	r.d.remove("p1/other.mp4") // makes room for nobody here: the stand-in keeps what it has
	r.e.notify([]string{"p1/other.mp4"}, false)
	r.until("the delete", 100*time.Millisecond, 5*time.Second, func() bool { _, ok := r.c.entry("p1/other.mp4"); return !ok })
	if r.c.remoteContent("p1/film.mp4") != first {
		t.Fatal("the version from before is gone")
	}
	h.change(func() { h.budget = 30 * gb })
	r.until("the film", 10*time.Second, 11*time.Minute, r.allUp)
	r.wantUp(true, "p1/film.mp4")

	h.change(func() { h.budget = h.used; h.tell() })
	r.edit("p1/late.mp4", text("late", 3*gb))
	r.until("the wait", 100*time.Millisecond, 5*time.Second, func() bool { return len(r.d.stays()) == 1 })
	r.d.remove("p1/late.mp4")
	r.e.notify([]string{"p1/late.mp4"}, false)
	r.until("its end", 100*time.Millisecond, 5*time.Second, func() bool { return len(r.d.stays()) == 0 && r.allUp() })
}

// A server's flush and its next command do not end for a file that has no room: it is named, and the rest is there.
func TestAFlushOfAServerWithoutRoomForOneFile(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 3*gb, aProject)
	s := r.c.device("Box", contract.DeviceMachine, withClock(r.clk))
	s.write("p1/out/model.bin", text("model", 5*gb))
	s.write("p1/out/log.txt", "epoch 1")
	s.flush()
	if !s.up("p1/out/log.txt") || h.stored() > gb {
		t.Fatalf("the log is there: %v, %d bytes stored", s.up("p1/out/log.txt"), h.stored())
	}
	s.flush()
	r.until("the name", 100*time.Millisecond, 5*time.Second, func() bool {
		return s.s.engine(testNS).call(r.ctx, func(context.Context) error { return nil }) == nil && len(s.stays()) == 1
	})
	files, _, whole := contract.StaysHere(s.s, testNS)
	if f := files["p1/out/model.bin"]; !f.Held || !whole || len(files) != 1 {
		t.Fatalf("what stays here: %+v, all looked at: %v", files, whole)
	}
	r.d.apply()
	if !r.d.exists("p1/out/log.txt") || r.d.exists("p1/out/model.bin") {
		t.Fatal("the other machine lacks the log, or has a file that nobody sent")
	}
}

// What a command on a server wrote has a reason also when it is small, or a new repository: a flush that fails names it (jobs.md §13.9).
func TestWhatAFlushThatFailsLeavesHasAReason(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*fullHub, *fakes.Clock)
		write  string
		why    contract.JobResultWhy
	}{
		"an edit on a used-up day":       {func(h *fullHub, clk *fakes.Clock) { h.resetAt, h.dayNow = clk.Now().Add(2*time.Hour), true }, "p1/a.txt", contract.JobResultDay},
		"an edit, and the hub is full":   {func(h *fullHub, _ *fakes.Clock) { h.budget = h.used; h.tell() }, "p1/a.txt", contract.JobResultNoRoom},
		"a new project without any room": {func(h *fullHub, _ *fakes.Clock) { h.budget = h.used; h.tell() }, "new/a.txt", contract.JobResultNoRoom},
	} {
		t.Run(name, func(t *testing.T) {
			r, h := newFullRig(t, 3*gb, aProject)
			s := r.c.device("Box", contract.DeviceMachine, withClock(r.clk))
			s.flush()
			h.change(func() { c.change(h, r.clk) })
			if strings.HasPrefix(c.write, "new/") {
				s.write("new/.git/HEAD", "ref: refs/heads/main\n")
			}
			s.write(c.write, text("small", 4096))
			if _, err := s.s.Flush(r.ctx, testNS); !contract.IsNoRoom(err) {
				t.Fatalf("the flush says %v", err)
			}
			files, _, _ := contract.StaysHere(s.s, testNS)
			if f := files[c.write]; f.Why != c.why || f.Older {
				t.Fatalf("what stays here: %+v", files)
			}
		})
	}
}

// A file grows over the limit of one file, and what its person does next is done to the version that the router has: made small again it
// is the next version, with no copy beside it, and deleted it goes everywhere.
func TestAFileOverTheLimitComesBackUnderIt(t *testing.T) {
	tiny(t, 2*gb, 4*gb)
	r, _ := newFullRig(t, 100*gb, aProject)
	for _, p := range []string{"p1/log.txt", "p1/old.txt"} {
		r.edit(p, "the first version")
		r.until(p, 100*time.Millisecond, 5*time.Second, func() bool { return r.d.up(p) })
		r.edit(p, text(p, 5*gb))
		r.advance(2*time.Second, time.Second)
		r.d.namesOnly(p, "maxFileBytes", 5*gb, 4*gb)
		if p == "p1/log.txt" {
			r.edit(p, "cut to its end")
		} else {
			r.d.remove(p)
			r.e.notify([]string{p}, false)
		}
		r.until(p+" after that", 100*time.Millisecond, 5*time.Second, func() bool { return len(r.d.stays()) == 0 })
	}
	r.advance(5*time.Second, time.Second)
	r.wantUp(true, "p1/log.txt")
	r.d.mustRead("p1/log.txt", "cut to its end")
	for _, p := range r.c.remotePaths("p1") {
		if p == "p1/old.txt" || strings.Contains(p, "conflict") {
			t.Errorf("the router has %s", p)
		}
	}
}
