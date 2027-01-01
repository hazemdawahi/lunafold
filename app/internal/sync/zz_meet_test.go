package sync

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

func TestZZMeet(t *testing.T) {
	needsGit(t)
	say := func(f string, a ...any) { fmt.Fprintf(os.Stderr, "ZZ "+f+"\n", a...) }
	c := newCluster(t)
	c.ownList()
	c.gitAuth = "dev_alpha"
	clk := fakes.NewClock(time.Now())
	a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
	a.write("proj/a.txt", "one\n")
	a.gitIn("proj", "init", "-q", "-b", "main")
	a.commitIn("proj", "one")
	a.flush()
	old := c.device("Old", contract.DeviceLaptop)
	old.apply()
	cmd := runs(a)
	cmd.begin("proj")
	old.write("proj/a.txt", "the last work\n")
	id := old.commitIn("proj", "the last work")
	old.flush()
	old.puts("z.txt", "one more record of the feed")
	old.puts("z2.txt", "and one more")
	old.stop()
	a.apply()
	if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	hub := func(what string) {
		for _, p := range c.remotePaths("proj") {
			if strings.Contains(p, "/hooks/") {
				continue
			}
			en := c.mustEntry(p)
			if en.Kind == contract.EntryDir || en.Signed == nil {
				continue
			}
			_, here := a.read(p)
			if strings.Contains(p, "/objects/") && en.Signed.By == a.id {
				continue
			}
			say("%s: hub %s v%d by %s stamp %d, on Alpha's disk %v", what, p, en.Version, en.Signed.By, en.Signed.Stamp%100000000, here)
		}
	}
	work := func(what string) {
		a.inEngine(func(e *engine) {
			var w againWork
			_, _ = e.stamps.getWork(keyAgain, &w)
			say("%s: walk done %v from +%d s, waiting for the command %d, deferred %d, free %v", what, w.Done, (w.From-e.nowMs())/1000, len(e.stand.still), len(e.deferred), e.stamps.free)
		})
	}
	c.signs.takeOff(a.id, old.id)
	a.s.ListsChanged()
	for range 6 {
		a.flush()
		a.apply()
		time.Sleep(200 * time.Millisecond)
	}
	hub("before the command ends")
	work("before the command ends")
	cmd.end("proj")
	for i := range 8 {
		a.flush()
		a.apply()
		time.Sleep(200 * time.Millisecond)
		work(fmt.Sprint("round ", i))
		clk.Advance(7 * time.Hour)
	}
	hub("after the rounds")
	b := c.device("Beta", contract.DeviceLaptop)
	rounds(2, a, b)
	hub("with Beta")
	b.inEngine(func(e *engine) {
		say("Beta waits in git: %v", e.gitWait)
		for p, it := range e.deferred {
			say("Beta deferred %s %v", p, it.op)
		}
		for p := range e.noted {
			say("Beta noted %s", p)
		}
	})
	refs, _ := b.tryGit("proj", "for-each-ref")
	say("Beta refs %s", refs)
	names, err := b.tryGit("proj", "for-each-ref", "--contains", id, "--format=%(refname)")
	say("Beta has %s on %q (%v)", id[:8], names, err)
	for range 3 {
		rounds(2, a, b)
		time.Sleep(100 * time.Millisecond)
	}
	names, err = b.tryGit("proj", "for-each-ref", "--contains", id, "--format=%(refname)")
	say("later Beta has %s on %q (%v)", id[:8], names, err)
}
