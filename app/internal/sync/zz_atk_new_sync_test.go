package sync

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A pack over the limit holds its repository. Its person does what the words say: a line in .lunafoldignore.
func TestAtkIgnoredPack(t *testing.T) {
	for _, line := range []string{"p1/.git/objects/pack/pack-1.pack", "p1/.git/objects/pack/"} {
		t.Run(line, func(t *testing.T) {
			tiny(t, 2*gb, 4*gb)
			r, _ := newFullRig(t, 100*gb, aProject)
			const pack, branch = "p1/.git/objects/pack/pack-1.pack", "p1/.git/refs/heads/main"
			r.d.write(pack, text("pack", 5*gb))
			r.d.write(branch, strings.Repeat("a", 40)+"\n")
			r.e.notify([]string{"p1/.git/objects", pack, branch}, false)
			r.until("the name", 100*time.Millisecond, 10*time.Second, func() bool { return len(r.d.stays()) == 1 })
			r.edit(".lunafoldignore", line+"\n")
			r.until("the rule", 100*time.Millisecond, 10*time.Second, func() bool { return r.d.up(".lunafoldignore") })
			r.advance(3*time.Hour, 10*time.Second) // hourly looks are in it
			st := r.now()
			t.Logf("ATK ignored %q: branch up %v, named %d, state %s, pending %d", line, r.d.up(branch), len(r.d.stays()), st.State, st.PendingUploads)
			if !r.d.up(branch) {
				r.edit(branch, strings.Repeat("c", 40)+"\n")
				r.advance(time.Minute, time.Second)
				t.Errorf("the branch is held for a pack that is left out; after one more commit: up %v, named %d, state %s", r.d.up(branch), len(r.d.stays()), r.now().State)
				r.d.restart()
				r.e = r.d.s.engine(testNS)
				r.advance(time.Minute, time.Second)
				t.Logf("ATK after a restart: branch up %v", r.d.up(branch))
			}
		})
	}
}

// More files without room than the warnings hold.
func TestAtkMoreThanTwenty(t *testing.T) {
	tiny(t, gb/4, 100*gb)
	r, h := newFullRig(t, 3*gb, aProject)
	h.change(func() { h.budget = h.used + 1; h.tell() })
	const n = 25
	var all []string
	for i := range n {
		p := fmt.Sprintf("p1/film%02d.mp4", i)
		r.d.write(p, text(p, gb/2))
		all = append(all, p)
	}
	r.e.notify(all, false)
	r.until("the names", 100*time.Millisecond, 20*time.Second, func() bool { return len(r.d.stays()) > 0 })
	r.advance(20*time.Second, time.Second)
	named := r.d.stays()
	var lacks []string
	for _, p := range all {
		if _, ok := named[p]; !ok {
			lacks = append(lacks, p)
		}
	}
	st := r.now()
	t.Logf("ATK %d files without room: %d named, waiting %+v, state %s, problems %v, without a name: %v", n, len(named), st.Waiting, st.State, st.LastError, lacks)
}

// The delete of a file that has nothing to do with the new one waits with it. Then the new one goes too.
func TestAtkDeleteWaits(t *testing.T) {
	r, h := newFullRig(t, 3*gb, func(d *device) {
		aProject(d)
		d.write("p1/old.txt", text("an old list", 400))
	})
	h.change(func() { h.budget = 1; h.tell() })
	there := func() bool { _, ok := r.c.entry("p1/old.txt"); return ok }
	r.d.write("p1/new.txt", text("another thing", 500))
	r.d.remove("p1/old.txt")
	r.e.notify([]string{"p1/new.txt", "p1/old.txt"}, false)
	r.advance(20*time.Second, time.Second)
	st := r.now()
	t.Logf("ATK both: old.txt still at the hub %v, named %v, waiting %+v, pending %d, state %s", there(), len(r.d.stays()), st.Waiting, st.PendingUploads, st.State)
	r.d.remove("p1/new.txt")
	r.e.notify([]string{"p1/new.txt"}, false)
	for s := range 3600 {
		r.advance(time.Second, time.Second)
		if s == 20 {
			st = r.now()
			t.Logf("ATK 20 s after new.txt went: old.txt at the hub %v, named %d, waiting %+v, pending %d, state %s, error %v", there(), len(r.d.stays()), st.Waiting, st.PendingUploads, st.State, st.LastError)
		}
		if !there() {
			t.Logf("ATK the delete went %d s after new.txt was gone", s+1)
			return
		}
	}
	t.Error("the delete did not go within an hour")
}

// A large file on a used-up day: what a start and the end of a command hear of it.
func TestAtkDayHeld(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 100*gb, aProject)
	h.change(func() { h.resetAt = r.clk.Now().Add(5 * time.Hour).Truncate(time.Minute) })
	r.edit("p1/result.bin", text("result", 2*gb))
	r.advance(20*time.Second, time.Second)
	files, _, whole := contract.StaysHere(r.d.s, testNS)
	st := r.now()
	t.Logf("ATK a used-up day: %+v, whole %v, named %d, waiting %+v, state %s", files, whole, len(r.d.stays()), st.Waiting, st.State)
}

// One file waits without room beside a project of many files: what an ordinary change costs then.
func TestAtkChangeBesideOne(t *testing.T) {
	tiny(t, gb, 100*gb)
	n := atkN("LF_ATK_N", 20000)
	r, h := newFullRig(t, 200*gb, func(d *device) {
		for i := range n {
			p := fmt.Sprintf("p1/d%03d/f%05d.txt", i/100, i)
			d.write(p, text(p, 200))
		}
	})
	r.until("the first copy", 100*time.Millisecond, 5*time.Minute, r.allUp)
	h.change(func() { h.budget = h.used + gb; h.tell() })
	r.edit("p1/film.mp4", text("film", 5*gb))
	r.until("the name", 100*time.Millisecond, 20*time.Second, func() bool { return len(r.d.stays()) == 1 })
	h.sent()
	for i := range 3 {
		p := fmt.Sprintf("p1/d%03d/f%05d.txt", i, i*100)
		at, was := time.Now(), len(r.d.st.requests())
		r.edit(p, fmt.Sprintf("changed %d", i))
		r.until("the change", 100*time.Millisecond, 20*time.Second, func() bool { return r.c.remoteContent(p) == fmt.Sprintf("changed %d", i) })
		r.atkCounts(h, "one ordinary change beside a film that waits", at, was)
	}
	at, was := time.Now(), len(r.d.st.requests())
	r.advance(time.Hour, 10*time.Second)
	r.atkCounts(h, "an hour with a film that waits", at, was)
}
