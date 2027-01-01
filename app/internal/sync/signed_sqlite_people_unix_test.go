//go:build !windows

package sync

import (
	"cmp"
	"context"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
)

// people are two persons with one real database on two computers, and a server with a program that writes in it too.
type people struct {
	*live
	rnd   *rand.Rand
	ds    []*device
	clks  map[string]*fakes.Clock
	wrong map[string]time.Duration
	mu    gosync.Mutex // held while a device stops or starts
	pace  time.Duration
	log   []string
}

func (w *people) say(f string, a ...any) { w.log = append(w.log, fmt.Sprintf(f, a...)) }

// ticks is live.runs for devices that each have a clock of their own and that stop and start.
func (w *people) ticks() {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		last := map[string]os.FileInfo{}
		heads := map[string]int64{}
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			w.mu.Lock()
			for _, d := range w.ds {
				w.clks[d.name].Advance(w.pace)
				if d.stopped {
					continue
				}
				var names []string
				for _, n := range []string{"app.db", "app.db-wal"} {
					st, _ := os.Lstat(d.abs("shop/" + n))
					was := last[d.name+n]
					if (st == nil) != (was == nil) || st != nil && (!os.SameFile(st, was) || st.Size() != was.Size() || !st.ModTime().Equal(was.ModTime())) {
						names = append(names, "shop/"+n)
					}
					last[d.name+n] = st
				}
				if len(names) > 0 {
					d.s.engine(testNS).notify(names, false)
				}
				if now := w.c.base.Head(testNS); now != heads[d.name] {
					heads[d.name] = now
					d.s.OnHead(testNS, now)
				}
			}
			w.mu.Unlock()
		}
	}()
	w.t.Cleanup(func() { close(stop); <-done })
}

func (w *people) restarts(d *device, wrong time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d.stop()
	w.clks[d.name].Advance(wrong - w.wrong[d.name])
	w.wrong[d.name] = wrong
	d.begin()
	_ = d.s.engine(testNS).call(testCtx(w.t), func(context.Context) error { d.s.deps.InUse = inuse.Look(-1, -1); return nil })
}

func (d *device) line(cut bool) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	if d.st.onAsk = nil; cut {
		d.st.onAsk = routerDown
	}
}

// Two people work in one database of a real SQLite, at the same time or not. Programs are closed, stopped and killed, a computer is offline
// or starts with a wrong clock, the hub's storage goes back, and the server is taken off the list. Then each row that SQLite took on a
// computer is in a database that opens, on both computers.
//
//	LUNAFOLD_TEST_SEED=7 LUNAFOLD_TEST_SEEDS=1 go test -run '^TestSignedDBPeople$' ./internal/sync/
func TestSignedDBPeople(t *testing.T) {
	python := pythons(t)[0]
	number := func(name string, or int) int {
		n, _ := strconv.Atoi(os.Getenv(name))
		return cmp.Or(n, or)
	}
	from := number("LUNAFOLD_TEST_SEED", 1)
	for seed := from; seed < from+number("LUNAFOLD_TEST_SEEDS", 4); seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			t.Parallel()
			w := &people{live: &live{t: t, c: newCluster(t), python: python, mode: "WAL"}, rnd: rand.New(rand.NewSource(int64(seed))),
				clks: map[string]*fakes.Clock{}, wrong: map[string]time.Duration{}, pace: time.Second}
			w.c.ownList()
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("what happened:\n  %s", strings.Join(w.log, "\n  "))
				}
			})
			for _, name := range []string{"Alpha", "Beta", "gpu-box"} {
				kind := contract.DeviceLaptop
				if name == "gpu-box" {
					kind = contract.DeviceMachine
				}
				w.clks[name] = fakes.NewClock(time.Now())
				d := w.c.device(name, kind, withClock(w.clks[name]), withFiles(map[string]string{"shop/of-" + name + ".txt": name}))
				d.s.deps.InUse = inuse.Look(-1, -1)
				w.ds = append(w.ds, d)
			}
			w.a, w.b = w.ds[0], w.ds[1]
			w.ticks()
			before := w.app(w.a, "before")
			before.write(30, 0)
			before.ends(nil)
			w.level()
			w.lives()
		})
	}
}

func (w *people) lives() {
	open := map[string]*app{}
	var apps []*app
	var was *fakes.Storage
	n := 0
	ends := func(d *device, sig os.Signal) {
		if p := open[d.name]; p != nil {
			delete(open, d.name)
			p.ends(sig)
			w.say("%s: the program %q ends with %v after %d rows", d.name, p.who, sig, p.wrote())
		}
	}
	for range 14 {
		d := w.ds[w.rnd.Intn(len(w.ds))]
		switch x := w.rnd.Intn(20); {
		case x < 7:
			if open[d.name] == nil {
				n++
				open[d.name] = w.app(d, fmt.Sprint(d.name, " ", n))
				if d.kind == contract.DeviceLaptop {
					apps = append(apps, open[d.name])
				}
				w.say("%s: a program opens the database", d.name)
			}
			rows := 1 + w.rnd.Intn(80)
			w.say("%s: it writes %d rows", d.name, rows)
			open[d.name].write(rows, []float64{0, 0.005, 0.02}[w.rnd.Intn(3)])
		case x < 11:
			ends(d, []os.Signal{nil, nil, os.Interrupt, os.Kill}[w.rnd.Intn(4)])
		case x < 13:
			cut := w.rnd.Intn(2) == 0
			d.line(cut)
			w.say("%s: offline %v", d.name, cut)
		case x < 16:
			by := []time.Duration{0, 0, time.Hour, 365 * 24 * time.Hour, -40 * 24 * time.Hour}[w.rnd.Intn(5)]
			w.restarts(d, by)
			w.say("%s: starts again, its clock is wrong by %v", d.name, by)
		case x < 18:
			if was == nil {
				was = w.c.base.Copy()
				w.say("a copy of the hub is made at %d", was.Head(testNS))
				continue
			}
			w.say("the hub goes back from %d to %d", w.c.base.Head(testNS), was.Head(testNS))
			w.mu.Lock()
			w.c.base.GoBack(was)
			for _, d := range w.ds {
				wel, _ := d.router.Welcome()
				wel.ServerTime++
				d.router.SetWelcome(wel)
			}
			w.mu.Unlock()
			was = nil
		case x < 19 && len(w.ds) == 3:
			box := w.ds[2]
			ends(box, nil)
			w.mu.Lock()
			w.ds = w.ds[:2]
			box.stop()
			w.c.signs.takeOff(w.a.id, box.id)
			w.mu.Unlock()
			for _, d := range w.ds {
				d.s.ListsChanged()
			}
			w.say("Alpha takes the server off the list")
		}
		time.Sleep(time.Duration(w.rnd.Intn(1200)) * time.Millisecond)
	}
	for _, d := range w.ds {
		ends(d, nil)
		d.line(false)
		w.restarts(d, 0)
	}
	w.say("all are closed and online")
	time.Sleep(3 * time.Second)
	w.mu.Lock()
	w.pace = 40 * time.Second // what waits an hour is due in five seconds
	w.mu.Unlock()
	time.Sleep(15 * time.Second)
	if len(apps) == 0 {
		w.level()
		return
	}
	w.level()
	for _, p := range apps {
		if p.wrote() > 0 {
			w.has(p)
		}
	}
	for _, d := range w.ds {
		if halves := d.halves(); len(halves) > 0 {
			w.t.Errorf("%s says that %q wait", d.name, halves)
		}
	}
}
