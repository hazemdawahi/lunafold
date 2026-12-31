package sync

import (
	"os"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A new project whose small files together do not fit, and one large file of it that does: nobody gets a half project, and nothing goes round in circles.
func TestAttackALargeFileBeforeItsProject(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 3*gb, func(d *device) {
		for _, n := range []string{"a", "b", "c", "d", "e"} {
			d.write("p1/src/"+n+".bin", text("small "+n, gb-10))
		}
		d.write("p1/.git/HEAD", "ref: refs/heads/main\n")
		d.write("p1/film.mp4", text("film", gb+10))
	})
	r.advance(10*time.Second, time.Second)
	t.Logf("the router has %v; waiting %+v, error %+v; says %q", r.c.remotePaths(""), r.d.waiting(), r.now().LastError, r.d.sayings())
	h.sent()
	r.advance(time.Hour, 10*time.Second)
	all, _ := h.sent()
	t.Logf("%d requests in an hour", all)
	if all > 20 {
		t.Errorf("it asks again and again: %d requests in an hour", all)
	}
	h.change(func() { h.budget = 100 * gb })
	r.until("the rest", 10*time.Second, 21*time.Minute, r.allUp)
	r.wantUp(true, "p1/film.mp4", "p1/src/a.bin", "p1/.git/HEAD")
}

// Two computers and a hub without room: the same large file is changed on both, and then there is room.
func TestAttackTwoWaitForTheSamePlace(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 5*gb, func(d *device) { aProject(d); d.write("p1/film.mp4", text("film", 2*gb)) })
	r.until("all", 100*time.Millisecond, 10*time.Second, r.allUp)
	b := r.c.device("Beta", contract.DeviceLaptop, withClock(r.clk))
	b.apply()
	h.change(func() { h.budget = h.used + gb; h.tell() })
	one, two := text("of Alpha", 4*gb), text("of Beta", 3*gb)
	r.edit("p1/film.mp4", one)
	b.write("p1/film.mp4", two)
	b.rescan()
	r.advance(5*time.Second, time.Second)
	// Beta's becomes small and goes, while Alpha's still waits.
	b.write("p1/film.mp4", "short now")
	b.rescan()
	b.flush()
	r.d.apply()
	r.advance(5*time.Second, time.Second)
	t.Logf("Alpha %v\nBeta %v\nAlpha says %q", r.d.textsOf(), b.textsOf(), r.d.sayings())
	if r.d.holds(one) == "" {
		t.Fatal("LOST: Alpha's text is on no disk")
	}
	r.d.restart()
	r.e = r.d.s.engine(testNS)
	h.change(func() { h.budget = 100 * gb })
	r.until("all", 10*time.Second, 21*time.Minute, r.allUp)
	b.apply()
	t.Logf("Alpha %v\nBeta %v", r.d.textsOf(), b.textsOf())
	if b.holds(one) == "" || r.d.holds("short now") == "" {
		t.Error("one of them lacks a text")
	}
}

// A file waits, its folder is deleted by another machine, and the person moves the file on.
func TestAttackTheFolderOfAWaitingFileGoes(t *testing.T) {
	tiny(t, gb, 100*gb)
	r, h := newFullRig(t, 3*gb, func(d *device) { aProject(d); d.write("p1/out/log.txt", "a log") })
	r.until("all", 100*time.Millisecond, 10*time.Second, r.allUp)
	b := r.c.device("Beta", contract.DeviceLaptop, withClock(r.clk))
	b.apply()
	film := text("film", 5*gb)
	r.edit("p1/out/film.mp4", film)
	r.advance(5*time.Second, time.Second)
	b.remove("p1/out")
	b.flush()
	r.d.apply()
	r.advance(5*time.Second, time.Second)
	at := r.d.holds(film)
	t.Logf("Alpha %v, says %q", r.d.textsOf(), r.d.sayings())
	if at == "" || len(r.d.stays()) != 1 {
		t.Fatalf("the film is at %q, named %v", at, r.d.stays())
	}
	_ = os.MkdirAll(r.d.abs("q/.git"), 0o755)
	r.d.write("q/.git/HEAD", "ref: refs/heads/main\n")
	if err := os.Rename(r.d.abs(at), r.d.abs("q/film.mp4")); err != nil {
		t.Fatal(err)
	}
	r.d.rescan()
	r.advance(5*time.Second, time.Second)
	t.Logf("then Alpha %v, says %q, router %v", r.d.textsOf(), r.d.sayings(), r.c.remotePaths(""))
	h.change(func() { h.budget = 100 * gb })
	r.until("all", 10*time.Second, 21*time.Minute, r.allUp)
	r.wantUp(true, "q/film.mp4")
	b.apply()
	if b.holds(film) == "" {
		t.Error("Beta lacks the film")
	}
}
