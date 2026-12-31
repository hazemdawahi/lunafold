package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/testfiles"
)

// The two limits of ordinary files: the size of one file, and the hub's room. What does not go up stays whole where it lies, has
// its name in the status there, and holds nothing else back.

// saysOf are the lines of d's status that name p: a refused file, or a warning.
func (d *device) saysOf(p string) (out []string) {
	st := d.report()
	for _, x := range d.s.Status()[0].Problems {
		if x.Path == p {
			out = append(out, string(x.Code))
		}
	}
	for _, w := range st.Warnings {
		if w.Details["path"] == p {
			b, _ := json.Marshal(w.Details)
			out = append(out, string(w.Code)+" "+string(b))
		}
	}
	return out
}

// beside are the small files that somebody makes together with a big one: in its folder and in others.
func beside(seed int64) map[string][]byte {
	return map[string][]byte{
		fmt.Sprintf("Videos/List of scenes %d.xlsx", seed): testfiles.Make(testfiles.XLSX, seed, 4000),
		fmt.Sprintf("Videos/Cover %d.jpg", seed):           testfiles.Make(testfiles.JPG, seed+1, 6000),
		fmt.Sprintf("Office/Letter März %d.docx", seed):    testfiles.Make(testfiles.DOCX, seed+2, 5000),
		fmt.Sprintf("ميزانية %d.csv", seed):                testfiles.Make(testfiles.CSV, seed+3, 3000),
	}
}

// lacks are the paths of want that tree does not have as they are.
func lacks(tree map[string]string, want map[string][]byte) (out []string) {
	for p, data := range want {
		if tree[p] != string(data) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// One new video over maxFileBytes, and one that is on both computers and grows over it.
func TestOrdinaryFileOverTheLimit(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	const wedding, trip = "Videos/Wedding.mp4", "Videos/Trip.mp4"
	short := testfiles.Make(testfiles.MP4, 1, 50_000)
	a.write(trip, string(short))
	a.flush()
	b.apply()

	small := beside(10)
	if err := testfiles.Write(a.root, small); err != nil {
		t.Fatal(err)
	}
	a.write(wedding, string(testfiles.Make(testfiles.MP4, 2, 50_000)))
	for _, p := range []string{wedding, trip} {
		if err := grow(a.abs(p), contract.MaxFileBytes+1); err != nil { // sparse: it takes no room
			t.Fatal(err)
		}
	}
	a.flush()
	b.apply()
	for who, tree := range map[string]map[string]string{"the hub": c.inHub(), "Beta": b.onDisk()} {
		if held := lacks(tree, small); len(held) > 0 {
			t.Errorf("%s does not have %q", who, held)
		}
		if _, there := tree[wedding]; there {
			t.Errorf("%s has a file that is too big", who)
		}
		if tree[trip] != string(short) {
			t.Errorf("%s has %d bytes of the video that grew, and had %d", who, len(tree[trip]), len(short))
		}
	}
	for _, p := range []string{wedding, trip} {
		if says := a.saysOf(p); len(says) != 1 || !strings.Contains(says[0], "maxFileBytes") {
			t.Errorf("Alpha says of %s: %q", p, says)
		}
		if st, err := os.Stat(a.abs(p)); err != nil || st.Size() != contract.MaxFileBytes+1 {
			t.Errorf("%s on Alpha: %v", p, err)
		}
	}

	// Its owner cuts one of them and deletes nothing: it goes up, and its line goes.
	cut := testfiles.Make(testfiles.MP4, 3, 60_000)
	a.write(wedding, string(cut))
	a.flush()
	b.apply()
	b.mustRead(wedding, string(cut))
	if says := a.saysOf(wedding); len(says) > 0 {
		t.Errorf("Alpha still says of it: %q", says)
	}
}

// A video that the hub has no room for, where people have them. Room for the small files is there. What these tests call a GB is
// a MB (firstcopy_room_sync_test.go).
func TestOrdinaryFullRoom(t *testing.T) {
	const video = "Videos/Vacation.mp4"
	for _, where := range []string{"loose in the folder", "beside other files", "in a project", "a new version of one that is there"} {
		t.Run(where, func(t *testing.T) {
			holds(t, func(t testing.TB) {
				p := video
				if where == "loose in the folder" {
					p = "Vacation.mp4"
				}
				old := testfiles.Make(testfiles.MP4, 1, 20_000)
				c := newCluster(t)
				clk := fakes.NewClock(time.Now())
				h := c.full(10*gb+gb/2, gb/2, clk)
				h.tell()
				a := c.device("Alpha", contract.DeviceLaptop, withClock(clk), withBefore(func(d *device) {
					d.write("notes.txt", "the first file")
					if where == "a new version of one that is there" {
						d.write(p, string(old))
					}
				}))
				b := c.device("Beta", contract.DeviceLaptop)
				r := &retryRig{ctx: testCtx(t), c: c, clk: clk, d: a, e: a.s.engine(testNS)}
				turns := func(n int, done func() bool) bool {
					for range n {
						if done() {
							return true
						}
						clk.Advance(5 * time.Second)
						for range 2 { // as retryRig.settle
							if err := r.e.call(r.ctx, func(context.Context) error { return nil }); err != nil {
								t.Fatal(err)
							}
						}
					}
					return done()
				}
				turns(24, func() bool { _, there := c.entry("notes.txt"); return there })
				b.apply()

				small, big := beside(10), testfiles.Make(testfiles.MP4, 2, 22*gb)
				if where == "in a project" {
					a.write("Videos/.git/HEAD", "ref: refs/heads/main\n")
				}
				if err := errors.Join(testfiles.Write(a.root, small), testfiles.Write(a.root, map[string][]byte{p: big})); err != nil {
					t.Fatal(err)
				}
				look := func() {
					paths := []string{"Videos", "Office", p}
					for q := range small {
						paths = append(paths, q)
					}
					r.e.notify(paths, false)
				}
				look()
				turns(24, func() bool { return len(a.saysOf(p)) > 0 })
				// Work goes on: the next files come once the hub has refused the video.
				later := beside(20)
				if err := testfiles.Write(a.root, later); err != nil {
					t.Fatal(err)
				}
				maps.Copy(small, later)
				look()
				turns(120, func() bool { return len(lacks(c.inHub(), small)) == 0 && len(a.saysOf(p)) > 0 }) // ten minutes
				b.apply()
				h.change(func() { t.Logf("%d of %d bytes of the room are used, the video has %d", h.used, h.budget, len(big)) })
				if held := lacks(c.inHub(), small); len(held) > 0 {
					t.Errorf("the video holds back %d of %d small files: %q", len(held), len(small), held)
				} else if held := lacks(b.onDisk(), small); len(held) > 0 {
					t.Errorf("Beta does not have %q", held)
				}
				if says := a.saysOf(p); len(says) != 1 {
					t.Errorf("nothing on Alpha names the video: %q, waiting %+v", says, a.waiting())
				}
				if got, there := b.read(p); there != (where == "a new version of one that is there") || there && got != string(old) {
					t.Errorf("Beta has %d bytes of the video", len(got))
				}
				if got, _ := a.read(p); got != string(big) {
					t.Errorf("Alpha has %d other bytes of its video", len(got))
				}

				// With more room it comes by itself.
				h.change(func() { h.budget = 100 * gb })
				if err := r.e.call(r.ctx, func(context.Context) error { a.cfg.settings.StorageBudgetBytes = 100 * gb; return nil }); err != nil {
					t.Fatal(err)
				}
				small[p] = big
				if !turns(240, func() bool { return len(lacks(c.inHub(), small)) == 0 && len(a.saysOf(p)) == 0 }) {
					t.Errorf("with room again, the hub still lacks %q; Alpha says %q", lacks(c.inHub(), small), a.saysOf(p))
				}
				b.apply()
				if held := lacks(b.onDisk(), small); len(held) > 0 {
					t.Errorf("with room again, Beta does not have %q", held)
				}
			})
		})
	}
}
