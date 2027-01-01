package sync

import (
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// An old laptop saves its last work. Alpha reads it, takes the old one off and is shut before the files land, so only the hub has them. Then a
// new computer comes, which never heard of the old one. What the old one wrote is never gone from every folder without a copy (state.md §18.8).
func TestAComputerThatComesLaterKeepsWhatAnOldOneWrote(t *testing.T) {
	const last, own = "the last work of the old laptop", "of the new computer"
	wait := (contract.SignAgainWaitMs/1000 + 1) * time.Second
	for _, how := range []string{"it brings an older file", "it makes the file later", "it makes the file after a restart", "nobody left"} {
		t.Run(how, func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := fakes.NewClock(time.Now())
			a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
			a.write("p/a.txt", "one")
			a.flush()
			old := c.device("Old", contract.DeviceLaptop)
			old.apply()
			old.puts("p/a.txt", last)
			old.puts("p/new.txt", last+", too")
			old.puts("z.txt", "more")
			old.stop()
			if how != "nobody left" {
				if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
					t.Fatal(err)
				}
				c.signs.takeOff(a.id, old.id)
			}
			a.stop()

			files := map[string]string{}
			if how == "it brings an older file" || how == "nobody left" {
				files["p/a.txt"] = own
			}
			n := c.device("New", contract.DeviceLaptop, withClock(clk), withFiles(files))
			for range 3 { // more than one wait: the walk of the new one is over
				rounds(2, n)
				clk.Advance(wait)
			}
			if how == "it makes the file after a restart" {
				n.restart()
			}
			if len(files) == 0 {
				n.write("p/a.txt", own)
				n.write("p/new.txt", own+", too")
			}
			for range 4 {
				rounds(2, n)
				time.Sleep(50 * time.Millisecond)
				clk.Advance(wait)
			}
			if got := c.remoteContent("p/a.txt"); how != "nobody left" && got != own {
				t.Errorf("the hub has %q, not the file of the new computer", got)
			}
			texts, kept := textsIn(t, n.root), n.keptIn()
			if texts[last]+kept[last] == 0 || texts[own] == 0 {
				t.Errorf("the new one has %v, and in kept/files %v", texts, kept)
			}
			if len(files) == 0 && texts[last+", too"]+kept[last+", too"] == 0 {
				t.Errorf("the other file of the old one is nowhere: %v, kept/files %v", texts, kept)
			}

			a.start()
			for range 4 {
				rounds(1, a, n)
				time.Sleep(50 * time.Millisecond)
				clk.Advance(wait)
			}
			rounds(3, a, n)
			same(t, "once both are on", a, n)
		})
	}
}

// What nobody of the list signed and nobody touches is left alone: the walk does not begin again and again for it.
func TestTheWalkForWhoLeftEnds(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	clk := fakes.NewClock(time.Now())
	a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
	old := c.device("Old", contract.DeviceLaptop)
	old.puts("p/a.txt", "of the old laptop")
	old.stop()
	a.stop()
	c.signs.takeOff(a.id, old.id)
	n := c.device("New", contract.DeviceLaptop, withClock(clk))
	for range 3 {
		rounds(2, n)
		clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
	}
	before := n.st.indexCalls()
	for range 5 {
		n.puts("p/b.txt", time.Duration(clk.Now().UnixNano()).String())
		rounds(1, n)
		clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
	}
	if got := n.st.indexCalls() - before; got > 1 { // an hour can pass in between: one whole look at the folder
		t.Errorf("the index was asked for %d times more", got)
	}
}
