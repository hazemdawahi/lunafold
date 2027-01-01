//go:build !windows

package sync

import (
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

func hubBack(c *cluster, was *fakes.Storage, all ...*device) {
	c.base.GoBack(was)
	for _, d := range all {
		wel, _ := d.router.Welcome()
		wel.ServerTime++
		d.router.SetWelcome(wel)
	}
}

func textsBelow(d *device, dir string) (out []string) {
	for _, n := range d.names(dir) {
		if text, ok := d.read(path.Join(dir, n)); ok && !strings.HasPrefix(n, tmpPrefix) {
			out = append(out, text)
		}
	}
	slices.Sort(out)
	return out
}

// A: a person deletes a project whose result the hub has in an older text.
func TestZZAProjectGoes(t *testing.T) {
	for _, older := range []string{"", "old"} {
		t.Run("older "+older, func(t *testing.T) {
			c, box, mac := resultHome(t)
			mac.write("other/x.txt", "x")
			mac.flush()
			if older != "" {
				box.write("p/outputs/d/a.bin", older)
				box.sent("p/outputs")
				mac.land()
			}
			was := c.base.Copy()
			box.write("p/outputs/d/a.bin", "a")
			box.sent("p/outputs")
			mac.land()
			hubBack(c, was, box, mac)
			for range 3 {
				mac.rescan()
				mac.flush()
				mac.land()
			}
			box.stop()
			mac.remove("p")
			for range 4 {
				mac.rescan()
				mac.flush()
				mac.land()
			}
			if got := c.remotePaths("p"); len(got) != 0 {
				t.Errorf("the hub still has %v", got)
			}
			if mac.exists("p") {
				t.Errorf("the project is back: %v", mac.names("p"))
			}
			air := c.device("Air", contract.DeviceLaptop)
			air.land()
			if air.exists("p") {
				t.Errorf("another computer gets %v", air.names("p"))
			}
		})
	}
}

// B: the folder of a removed server is gone at the hub before the next try.
func TestZZFolderGoneBeforeTheNextTry(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	mac, box, next := c.device("MacBook", contract.DeviceLaptop), c.device("gpu-box", contract.DeviceMachine), c.device("new-box", contract.DeviceMachine)
	mac.write("p/.gitignore", ignoresResults)
	mac.write("p/train.py", "print()")
	mac.flush()
	box.land()
	next.land()
	next.stop()
	mac.stop()
	was := c.base.Copy()
	box.write("p/outputs/d/a.bin", "of the old one")
	box.sent("p/outputs")
	box.stop()
	c.signs.takeOff(mac.id, box.id)
	next.start()
	next.s.ListsChanged()
	next.apply()
	next.write("p/outputs/d/b.bin", "of the new one")
	said := next.results("p/outputs")
	t.Logf("first try: %+v, on top %v", said, next.s.engine(testNS).onTop)
	hubBack(c, was, next)
	for i := range 6 {
		next.rescan()
		next.flush()
		next.apply()
		said = next.results("p/outputs")
		t.Logf("try %d: %+v, on top %v", i, said, next.s.engine(testNS).onTop)
	}
	if said.Waits || said.Files != 1 {
		t.Errorf("it says %+v", said)
	}
}

// D: the folder takes no rename in the middle of a landing, and a moment later it does again, in the same run.
func TestZZTwoRenamesFail(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root")
	}
	sees := trace(t)
	_, box, mac := resultHome(t)
	db, rest := "p/outputs/study.db", walText("mine", "mine too")
	mac.write(db, dbText("mine"))
	mac.write(db+"-wal", rest)
	box.putDB(db, "20", "")
	box.sent("p/outputs")
	box.stop()
	mac.apply()
	done := false
	look := func(op, p string) {
		if op == "rename" && !done && strings.Contains(p, "study") && strings.HasSuffix(p, ".db") && p != db {
			done = true
			_ = os.Chmod(mac.abs("p/outputs"), 0o555)
		}
	}
	sees.Store(&look)
	mac.land()
	sees.Store(nil)
	t.Logf("cut %v: %q", done, mac.names("p/outputs"))
	_ = os.Chmod(mac.abs("p/outputs"), 0o755)
	mac.land()
	t.Logf("same run: %q", mac.names("p/outputs"))
	mac.restart()
	mac.land()
	t.Logf("after a restart: %q", mac.names("p/outputs"))
	copies := slices.DeleteFunc(mac.conflictCopies("p/outputs", "study"), func(n string) bool { return !strings.HasSuffix(n, ".db") })
	for _, n := range copies {
		if text, _ := mac.read("p/outputs/" + n); text == dbText("mine") {
			if got, _ := mac.read("p/outputs/" + n + "-wal"); got != rest {
				t.Errorf("the rows beside %s are elsewhere: %q", n, mac.names("p/outputs"))
			}
			return
		}
	}
	t.Errorf("no copy: %q", mac.names("p/outputs"))
}

// F, G: after the hub lost a result: a restart, a newer one, and what a person wrote over it here.
func TestZZLostThenMore(t *testing.T) {
	for _, tc := range []struct {
		name          string
		restart, mine bool
		next          string
		want          []string
	}{
		{"a newer one", false, false, "newer", []string{"newer"}},
		{"a restart and a newer one", true, false, "newer", []string{"newer"}},
		{"the same again", true, false, "", []string{"a"}},
		{"changed here, the same again", false, true, "", []string{"a", "mine"}},
		{"changed here, a restart, the same again", true, true, "", []string{"a", "mine"}},
		{"changed here, a newer one", true, true, "newer", []string{"mine", "newer"}},
	} {
		for _, older := range []string{"", "old"} {
			t.Run(tc.name+" over "+older, func(t *testing.T) {
				c, box, mac := resultHome(t)
				if older != "" {
					box.write("p/outputs/d/a.bin", older)
					box.sent("p/outputs")
					mac.land()
				}
				was := c.base.Copy()
				box.write("p/outputs/d/a.bin", "a")
				box.sent("p/outputs")
				mac.land()
				hubBack(c, was, box, mac)
				for range 3 {
					box.rescan()
					box.flush()
					box.apply()
					mac.rescan()
					mac.land()
				}
				if tc.restart {
					box.restart()
					mac.restart()
					mac.land()
				}
				if m := mac.in("p/outputs"); m.Count != 0 || m.Here != 1 {
					t.Errorf("the computer says %+v", m)
				}
				if tc.mine {
					mac.write("p/outputs/d/a.bin", "mine")
				}
				if tc.next != "" {
					box.write("p/outputs/d/a.bin", tc.next)
				}
				if said := box.sent("p/outputs"); said.Waits || said.Files != 1 {
					t.Errorf("the server says %+v", said)
				}
				for range 3 {
					mac.rescan()
					mac.land()
				}
				if got := textsBelow(mac, "p/outputs/d"); !slices.Equal(got, tc.want) {
					t.Errorf("the computer has %q in %q, want %q", got, mac.names("p/outputs/d"), tc.want)
				}
			})
		}
	}
}

// J: two servers wrote one result, the first went on from the text of the second, and was taken off before anybody had its text.
func TestZZServerThatLeftHadANewerResult(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	clk := fakes.NewClock(time.Now())
	mac, box, next := c.device("MacBook", contract.DeviceLaptop, withClock(clk)), c.device("gpu-box", contract.DeviceMachine, withClock(clk)), c.device("new-box", contract.DeviceMachine, withClock(clk))
	mac.write("p/.gitignore", ignoresResults)
	mac.write("p/train.py", "print()")
	mac.flush()
	box.land()
	next.land()
	next.write("p/outputs/a.bin", "first")
	next.sent("p/outputs")
	box.land()
	mac.land()
	next.stop()
	mac.stop()
	box.write("p/outputs/a.bin", "second")
	if said := box.sent("p/outputs"); said.Files != 1 {
		t.Fatalf("%+v", said)
	}
	box.stop()
	c.signs.takeOff(mac.id, box.id)
	next.start()
	next.s.ListsChanged()
	next.apply()
	said := next.sent("p/outputs")
	t.Logf("without a computer the server says %+v; the hub has %q", said, c.remoteContent("p/outputs/a.bin"))
	if got := c.remoteContent("p/outputs/a.bin"); got != "second" {
		t.Errorf("the text that nobody else has was replaced at the hub by %q", got)
	}
	mac.start()
	for range 12 {
		mac.rescan()
		mac.flush()
		mac.land()
		next.rescan()
		next.land()
		said = next.sent("p/outputs")
		clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
		time.Sleep(50 * time.Millisecond)
	}
	t.Logf("then: %+v, mac %q, server %q", said, textsBelow(mac, "p/outputs"), textsBelow(next, "p/outputs"))
	if said.Waits {
		t.Errorf("it waits without an end: %+v", said)
	}
	if !slices.Contains(textsBelow(mac, "p/outputs"), "second") && !slices.Contains(textsBelow(next, "p/outputs"), "second") {
		t.Errorf("the second text is nowhere")
	}
}
