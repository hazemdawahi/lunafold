package sync

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// What the person does with a file that waits for room, large or small, new or an edit. Then there is room, and both computers have the same.
func TestAttackWaitingAndItsPerson(t *testing.T) {
	for name, does := range map[string]func(t *testing.T, a *device){
		"renames it":              func(_ *testing.T, a *device) { _ = os.Rename(a.abs("p1/d/film.mp4"), a.abs("p1/d/film-2.mp4")) },
		"renames it over another": func(_ *testing.T, a *device) { _ = os.Rename(a.abs("p1/d/film.mp4"), a.abs("p1/d/other.txt")) },
		"moves another over it":   func(_ *testing.T, a *device) { _ = os.Rename(a.abs("p1/d/other.txt"), a.abs("p1/d/film.mp4")) },
		"copies it": func(_ *testing.T, a *device) {
			b, _ := a.read("p1/d/film.mp4")
			a.write("p1/d/copy.mp4", b)
		},
		"deletes it": func(_ *testing.T, a *device) { a.remove("p1/d/film.mp4") },
		"makes it a folder": func(_ *testing.T, a *device) {
			a.remove("p1/d/film.mp4")
			a.write("p1/d/film.mp4/in.txt", "in the folder")
		},
		"makes it a link": func(_ *testing.T, a *device) {
			a.remove("p1/d/film.mp4")
			_ = os.Symlink("other.txt", a.abs("p1/d/film.mp4"))
		},
		"makes its folder a file": func(_ *testing.T, a *device) { a.remove("p1/d"); a.write("p1/d", "a file") },
		"moves it into a new project": func(_ *testing.T, a *device) {
			a.write("q/.git/HEAD", "ref: refs/heads/main\n")
			a.write("q/x.txt", "x")
			_ = os.Rename(a.abs("p1/d/film.mp4"), a.abs("q/film.mp4"))
		},
		"moves the folder":  func(_ *testing.T, a *device) { _ = os.Rename(a.abs("p1/d"), a.abs("p1/e")) },
		"moves the project": func(_ *testing.T, a *device) { _ = os.Rename(a.abs("p1"), a.abs("p2")) },
		"commits it": func(t *testing.T, a *device) {
			for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"commit", "-qm", "the film"}, {"gc", "-q"}} {
				c := exec.Command("git", append([]string{"-c", "user.name=a", "-c", "user.email=a@b"}, args...)...)
				c.Dir = a.abs("p1")
				c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
				if out, err := c.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
			}
		},
		"writes it small": func(_ *testing.T, a *device) { a.write("p1/d/film.mp4", "small now") },
	} {
		for _, size := range []int{gb / 4, 3 * gb} {
			for _, edited := range []bool{false, true} {
				for _, restart := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s, %d bytes, edited %v, restart %v", name, size, edited, restart), func(t *testing.T) {
						tiny(t, gb, 100*gb)
						r, h := newFullRig(t, 50*gb, func(d *device) {
							for f, s := range map[string]string{"HEAD": "ref: refs/heads/main\n", "config": "[core]\n\trepositoryformatversion = 0\n"} {
								d.write("p1/.git/"+f, s)
							}
							_ = os.MkdirAll(d.abs("p1/.git/objects"), 0o755)
							_ = os.MkdirAll(d.abs("p1/.git/refs/heads"), 0o755)
							d.write("p1/d/other.txt", "other")
							d.write("p1/main.py", "print()")
							d.write("z/keep.txt", "keep")
							if edited {
								d.write("p1/d/film.mp4", text("the first version", size))
							}
						})
						r.until("all", 100*time.Millisecond, 20*time.Second, r.allUp)
						b := r.c.device("Beta", contract.DeviceLaptop, withClock(r.clk))
						b.apply()
						h.change(func() { h.budget = h.used + 1000; h.tell() })
						r.edit("p1/d/film.mp4", text("the film", size))
						r.advance(3*time.Second, time.Second)
						if len(r.d.stays()) != 1 {
							t.Fatalf("it does not wait: %v", r.d.sayings())
						}
						does(t, r.d)
						if restart {
							r.d.restart()
							r.e = r.d.s.engine(testNS)
						}
						r.d.rescan()
						r.advance(3*time.Second, time.Second)
						b.apply()
						mine, theirs := r.d.textsOf(), b.textsOf()
						for p, s := range mine {
							if theirs[p] != s && len(r.d.stays()) == 0 {
								t.Errorf("SILENT: %s is %q on Alpha, %q on Beta, and Alpha says %q", p, s, theirs[p], r.d.sayings())
							}
						}
						h.change(func() { h.budget = 1000 * gb; h.tell() })
						r.until("the rest", 10*time.Second, 40*time.Minute, r.allUp)
						b.apply()
						b.flush()
						r.d.apply()
						mine, theirs = r.d.textsOf(), b.textsOf()
						for p, s := range mine {
							if theirs[p] != s && !strings.HasSuffix(p, ".sample") { // git's own examples never sync
								t.Errorf("Alpha has %s as %q, Beta as %q", p, s, theirs[p])
							}
						}
						for p := range theirs {
							if _, has := mine[p]; !has {
								t.Errorf("Beta still has %s", p)
							}
						}
						if len(r.d.stays()) > 0 {
							t.Errorf("Alpha still says %q", r.d.sayings())
						}
					})
				}
			}
		}
	}
}

var dbWaited atomic.Int64

// Databases and their -wal on two computers while the router is full now and then. No database ever has the -wal of another one, and in the
// end every row that nobody took away is on both, in the database or in a copy of it.
func TestAttackDatabasesWithoutRoom(t *testing.T) {
	first, last := uint64(1), uint64(40)
	if v := os.Getenv("LUNAFOLD_DB_TEST_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &first, &last); err != nil {
			t.Fatal(err)
		}
	}
	tiny(t, int64(2*dbPageMin), 1<<40)
	t.Cleanup(func() { t.Logf("a database waited for room at %d looks", dbWaited.Load()) })
	for seed := first; seed <= last; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { t.Parallel(); dbRoomStory(t, seed) })
	}
}

func dbRoomStory(t *testing.T, seed uint64) {
	rnd := rand.New(rand.NewPCG(seed, 5))
	c := newCluster(t)
	clk := fakes.NewClock(time.Now())
	h := c.full(1<<40, 0, clk)
	h.tell()
	devs := []*device{c.device("Alpha", contract.DeviceLaptop, withClock(clk), withFiles(map[string]string{"p/main.py": "print()", "p/app.db": dbText("0")}))}
	devs[0].flush()
	devs = append(devs, c.device("Beta", contract.DeviceLaptop, withClock(clk)))
	devs[1].apply()
	var log []string
	say := func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) }
	defer func() {
		if t.Failed() {
			_ = os.WriteFile(fmt.Sprintf("/tmp/reddb-%d.txt", seed), []byte(strings.Join(log, "\n")), 0o600)
			t.Log(strings.Join(log, "\n"))
		}
	}()
	names := []string{"p/app.db", "p/app.db", "p/other.db"}
	pair := func(d *device, p string) string {
		x, ok := d.read(p)
		if !ok {
			return ""
		}
		wal, _ := d.read(p + "-wal")
		return rowsOf(x) + "|" + wal
	}
	alive := map[string]bool{pair(devs[0], "p/app.db"): true}
	n := 0
	for range 30 {
		d := devs[rnd.IntN(2)]
		p := names[rnd.IntN(len(names))]
		switch k := rnd.IntN(12); {
		case k < 4:
			n++
			delete(alive, pair(d, p))
			more := ""
			if rnd.IntN(2) == 0 {
				more = fmt.Sprint("more ", n)
			}
			d.putDB(p, fmt.Sprint(n), more)
			alive[pair(d, p)] = true
			say("%s: %s has the rows %d and %q", d.name, p, n, more)
		case k < 5:
			delete(alive, pair(d, p))
			for _, e := range []string{"", "-wal", "-shm"} {
				_ = os.Remove(d.abs(p + e))
			}
			say("%s: deletes %s", d.name, p)
		case k < 7:
			free := []int64{0, 500, int64(3 * dbPageMin), 1 << 30}[rnd.IntN(4)]
			if os.Getenv("ATTACK_ROOMY") == "" {
				h.change(func() { h.budget = h.used + free; h.tell() })
			}
			say("room for %d", free)
		case k < 8:
			clk.Advance([]time.Duration{time.Second, time.Minute, 20 * time.Minute}[rnd.IntN(3)])
			say("time passes")
		case k < 9:
			d.restart()
			say("%s starts again", d.name)
		default:
			_, ferr := d.s.Flush(testCtx(t), testNS)
			_, aerr := d.s.Apply(testCtx(t), testNS)
			say("%s: flush %v, apply %v; says %q", d.name, ferr, aerr, d.sayings())
			for _, x := range d.warnings(contract.WarnInvalidName) {
				if x.Details["rule"] == ruleNoRoom {
					dbWaited.Add(1)
				}
			}
			d.noMixture()
		}
		if t.Failed() {
			return
		}
	}
	h.change(func() { h.budget = 1 << 40; h.tell() })
	say("room for all")
	round := 0
	for rest, deadline := 0, time.Now().Add(20*time.Second); rest < 3; {
		clk.Advance(11 * time.Minute)
		round++
		head, waiting := c.base.Head(testNS), int64(0)
		for _, d := range devs {
			_, ferr := d.s.Flush(testCtx(t), testNS)
			_, aerr := d.s.Apply(testCtx(t), testNS)
			if ferr != nil || aerr != nil {
				waiting++
			}
			st := d.s.Status()[0]
			waiting += st.PendingUploads + st.PendingDownloads
			if round < 7 || round%200 == 0 {
				has := []string{}
				for p := range d.textsOf() {
					if x, _ := d.read(p); strings.HasSuffix(p, ".db") {
						has = append(has, p+"="+rowsOf(x))
					} else if strings.HasSuffix(p, "-wal") {
						has = append(has, fmt.Sprintf("%s=%q", p, x))
					}
				}
				slices.Sort(has)
				say("round %d, head %d: %s: flush %v, apply %v, up %d, down %d, error %v, says %q, has %v", round, c.base.Head(testNS), d.name, ferr, aerr, st.PendingUploads, st.PendingDownloads, st.LastError, d.sayings(), has)
			}
		}
		if rest++; waiting > 0 || c.base.Head(testNS) != head {
			rest = 0
			time.Sleep(20 * time.Millisecond)
		}
		if time.Now().After(deadline) {
			for _, d := range devs {
				e := d.s.engine(testNS)
				_ = e.call(testCtx(t), func(context.Context) error {
					for _, p := range []string{"p/app.db", "p/other.db"} {
						say("DUMP %s %s: waits %+v tried %+v busy %v locked(-) theirsWaits %v noted %v deferred %v recs %+v AND %+v", d.name, p, e.dbs.waits[p], e.dbs.tried[p], e.dbBusy(p), e.theirsWaits(p), e.noted[p], mapped(e.deferred, p), e.recs[p], e.recs[walOf(p)])
						fits, newer, err := e.walBelongs(p)
						say("DUMP walBelongs %v %v %v; fullDue %v dirty %v pending %d now %v", fits, newer, err, e.fullDue, e.dirty, len(e.pending), e.clock().Now())
					}
					return nil
				})
				for i := range 40 { // the same in small steps, as a real clock goes
					clk.Advance(time.Second)
					time.Sleep(20 * time.Millisecond)
					if _, ferr := d.s.Flush(testCtx(t), testNS); d.s.Status()[0].PendingUploads == 0 || i == 39 {
						say("DUMP in steps of a second: %s: after %d: %v up %d", d.name, i, ferr, d.s.Status()[0].PendingUploads)
						break
					}
				}
				d.restart()
				for range 5 {
					clk.Advance(11 * time.Minute)
					_, ferr := d.s.Flush(testCtx(t), testNS)
					_, aerr := d.s.Apply(testCtx(t), testNS)
					say("DUMP after a restart: %s: %v %v up %d", d.name, ferr, aerr, d.s.Status()[0].PendingUploads)
					time.Sleep(50 * time.Millisecond)
				}
			}
			t.Fatalf("they do not come to rest: %+v %+v", devs[0].s.Status()[0], devs[1].s.Status()[0])
		}
	}
	for _, d := range devs {
		d.noMixture()
		has := map[string]bool{}
		_ = filepath.WalkDir(d.root, func(at string, en os.DirEntry, err error) error {
			if err == nil && en.Type().IsRegular() && strings.HasSuffix(at, ".db") {
				rel, _ := filepath.Rel(d.root, at)
				has[pair(d, filepath.ToSlash(rel))] = true
			}
			return nil
		})
		for rows := range alive {
			if !has[rows] {
				t.Errorf("%s lacks the rows %q, it has %v", d.name, rows, has)
			}
		}
	}
	if a, b := devs[0].textsOf(), devs[1].textsOf(); fmt.Sprint(lessShm(a)) != fmt.Sprint(lessShm(b)) {
		t.Errorf("Alpha %v\nBeta %v", lessShm(a), lessShm(b))
	}
}

func lessShm(m map[string]string) map[string]string {
	for p := range m {
		if strings.HasSuffix(p, "-shm") {
			delete(m, p)
		}
	}
	return m
}

func mapped[V any](m map[string]V, p string) bool { _, ok := m[p]; return ok }
