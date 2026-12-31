package sync

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

// These run on the code before the change too: they only measure.

func atkN(name string, n int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return v
	}
	return n
}

func (r *retryRig) atkCounts(h *fullHub, what string, since time.Time, commits int) {
	all, _ := h.sent()
	r.t.Logf("ATK %s: %d checks and puts, %d commits, %v", what, all, len(r.d.st.requests())-commits, time.Since(since).Round(time.Millisecond))
}

// Many small new files of a known project have no room, and then there is room for all.
func TestAtkManySmall(t *testing.T) {
	n := atkN("LF_ATK_N", 600)
	r, h := newFullRig(t, 3*gb, func(d *device) { d.project("p1", gb/8, 1) })
	h.change(func() { h.budget = h.used + 1000; h.tell() })
	for i := range n {
		p := fmt.Sprintf("p1/many/f%05d.txt", i)
		r.d.write(p, text(p, 3000))
	}
	h.sent()
	at, was := time.Now(), len(r.d.st.requests())
	r.e.notify([]string{"p1/many"}, false)
	r.until("the refusal", 100*time.Millisecond, 30*time.Second, r.failed)
	r.advance(5*time.Second, time.Second)
	r.atkCounts(h, fmt.Sprintf("%d small files, refused", n), at, was)
	at, was = time.Now(), len(r.d.st.requests())
	r.advance(time.Hour, 10*time.Second)
	r.atkCounts(h, "an hour without room", at, was)
	h.change(func() { h.budget = 100 * gb; h.tell() })
	at, was = time.Now(), len(r.d.st.requests())
	r.until("all of them", 10*time.Second, 20*time.Minute, func() bool { return r.allUp() && !r.failed() })
	r.atkCounts(h, fmt.Sprintf("%d small files, with room", n), at, was)
}

// A project of many files, its first copy and one ordinary change after it.
func TestAtkOneChange(t *testing.T) {
	n := atkN("LF_ATK_N", 20000)
	at := time.Now()
	r, h := newFullRig(t, 1000*gb, func(d *device) {
		for i := range n {
			p := fmt.Sprintf("p1/d%03d/f%05d.txt", i/100, i)
			d.write(p, text(p, 200))
		}
		d.write("p1/.git/HEAD", "ref: refs/heads/main\n")
		at = time.Now()
	})
	r.until("the first copy", 100*time.Millisecond, 5*time.Minute, r.allUp)
	r.atkCounts(h, fmt.Sprintf("the first copy of %d files", n), at, 0)
	for i := range 3 {
		p := fmt.Sprintf("p1/d%03d/f%05d.txt", i, i*100)
		was := len(r.d.st.requests())
		at = time.Now()
		r.edit(p, fmt.Sprintf("changed %d", i))
		r.until("the change", 100*time.Millisecond, 20*time.Second, func() bool { return r.c.remoteContent(p) == fmt.Sprintf("changed %d", i) })
		r.atkCounts(h, "one ordinary change", at, was)
	}
}

// A full hub, and a folder whose files are all written again under other names, with deletes beside them.
func TestAtkManyMoved(t *testing.T) {
	n := atkN("LF_ATK_N", 900)
	r, h := newFullRig(t, 1000*gb, func(d *device) {
		d.project("p1", gb/8, 1)
		for i := range n {
			p := fmt.Sprintf("p1/a/f%05d.txt", i)
			d.write(p, text(p, 1000))
		}
	})
	r.until("the first copy", 100*time.Millisecond, 5*time.Minute, r.allUp)
	h.change(func() { h.budget = h.used + 10; h.tell() })
	for i := range n {
		r.d.remove(fmt.Sprintf("p1/a/f%05d.txt", i))
		p := fmt.Sprintf("p1/b/g%05d.txt", i)
		r.d.write(p, text(p+" changed", 1100))
	}
	h.sent()
	at, was := time.Now(), len(r.d.st.requests())
	r.e.notify([]string{"p1/a", "p1/b"}, false)
	r.until("the refusal", 100*time.Millisecond, time.Minute, r.failed)
	r.atkCounts(h, fmt.Sprintf("%d moved and changed on a full hub", n), at, was)
}
