package sync

import (
	"fmt"
	"maps"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A command that another computer started keeps the files of a project here. The old laptop saves its last work there, and then this very
// computer takes the old laptop off the list. Its last work was sent long before, so it lands once the command has ended.
func TestMeetACommandAndTheWriterLeaves(t *testing.T) {
	for _, how := range []string{"", "a restart", "changed here too", "no command"} {
		t.Run(how, func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := fakes.NewClock(time.Now())
			a := c.device("Alpha", contract.DeviceLaptop, withClock(clk), withFiles(map[string]string{"p/a.txt": "one", "p/b.txt": "two", "p/c.txt": "three"}))
			a.flush()
			old := c.device("Old", contract.DeviceLaptop)
			old.apply()
			cmd := runs(a)
			if how != "no command" {
				cmd.begin("p")
			}
			if how == "no command" {
				a.stop()
			}
			old.write("p/a.txt", "the last work of the old laptop")
			old.write("p/new.txt", "new on the old laptop")
			old.flush()
			old.puts("z.txt", "one more record of the feed")
			old.puts("z2.txt", "and one more")
			old.stop()
			if how == "no command" {
				a.start()
			} else {
				a.apply()
			}
			if how == "changed here too" {
				a.write("p/a.txt", "of the command here")
				a.flush()
			}
			if how == "a restart" {
				a.restart()
				a.apply()
			}
			if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
				t.Fatal(err)
			}
			c.signs.takeOff(a.id, old.id)
			a.s.ListsChanged()
			for range 5 {
				a.flush()
				a.apply()
				time.Sleep(200 * time.Millisecond)
			}
			c.tells("before the end", []string{"p/a.txt", "p/new.txt"}, a)
			cmd.end("p")
			for range 6 {
				a.flush()
				a.apply()
				time.Sleep(200 * time.Millisecond)
				clk.Advance(7 * time.Hour)
			}
			c.tells("after the end", []string{"p/a.txt", "p/new.txt"}, a)
			b := c.device("Beta", contract.DeviceLaptop)
			for range 6 {
				rounds(1, a, b)
				time.Sleep(200 * time.Millisecond)
				clk.Advance(7 * time.Hour)
			}
			t.Logf("Beta: main %v", b.gitIn("proj", "for-each-ref"))
			for _, d := range []*device{a, b} {
				texts := textsIn(t, d.abs("p"))
				for _, want := range []string{"the last work of the old laptop", "new on the old laptop"} {
					if texts[want] == 0 {
						t.Errorf("%s has %q nowhere in the folder: %v, kept/files %v, line %q", d.name, want, texts, d.keptIn(), d.signedLine(reasonUnknownWriter))
					}
				}
			}
		})
	}
}

// The person begins the repository anew on the Mac while a command commits in it on another machine: both commits stay.
func TestMeetGitAnewWhileACommandCommits(t *testing.T) {
	needsGit(t)
	for _, auth := range []string{"Mac", "Runs"} {
		for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for w := range 3 {
				for _, late := range []bool{false, true} {
					way := anewWays[w]
					name := strings.Join([]string{"authority " + auth, string(kind), way.name}, ", ")
					if late {
						name += ", the commit is not at the hub before"
					}
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						r, a, b, cmd := jobPair(t, kind)
						a.write("proj/a.txt", "one\n")
						a.gitIn("proj", "init", "-q", "-b", "main")
						a.commitIn("proj", "one")
						a.commitIn("proj", "two")
						r.settle()
						r.c.mu.Lock()
						r.c.gitAuth = "dev_" + strings.ToLower(auth)
						r.c.mu.Unlock()
						cmd.begin("proj")
						b.write("proj/result.txt", "a result\n")
						ids := map[string]string{"Runs": b.commitIn("proj", "result")}
						if !late {
							b.flush()
							a.apply()
						}
						way.do(a)
						ids["Mac"] = a.gitIn("proj", "rev-parse", "HEAD")
						a.flush()
						for range 3 {
							b.apply()
							b.flush()
							a.apply()
						}
						if got := b.gitIn("proj", "rev-parse", "main"); got != ids["Runs"] {
							t.Errorf("under the command main went to %s", got)
						}
						ids["Runs later"] = b.commitIn("proj", "one more")
						cmd.end("proj")
						r.settleAll()
						r.keptIn("proj", ids)
						same(t, "", a, b)
					})
				}
			}
		}
	}
}

// A result waits here for a command that runs, and the server that made it is taken off the list by this computer. "stays": the control.
func TestMeetAResultAndItsServerLeaves(t *testing.T) {
	for _, how := range []string{"stays", "leaves", "leaves and nothing is busy", "a computer leaves"} {
		t.Run(how, func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			kind := contract.DeviceMachine
			if how == "a computer leaves" {
				kind = contract.DeviceLaptop
			}
			box := c.device("gpu-box", kind)
			busy := how != "leaves and nothing is busy"
			a := c.device("MacBook", contract.DeviceLaptop, withRuns(func(string, string) bool { return busy }))
			a.write("p/.gitignore", ignoresResults)
			a.write("p/outputs/own.txt", "of the Mac")
			a.flush()
			box.apply()
			box.write("p/outputs/r.txt", "a result of the server")
			box.write("p/outputs/own.txt", "the server's")
			box.results("p/outputs")
			a.puts("z.txt", "one more record")
			a.apply()
			paths := []string{"p/outputs/r.txt", "p/outputs/own.txt"}
			c.tells("before", paths, a)
			box.stop()
			if how != "stays" {
				if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
					t.Fatal(err)
				}
				c.signs.takeOff(a.id, box.id)
				a.s.ListsChanged()
			}
			for range 5 {
				a.flush()
				a.apply()
				time.Sleep(100 * time.Millisecond)
			}
			c.tells("with a command", paths, a)
			a.stop()
			busy = false
			a.start()
			for range 4 {
				a.land()
				a.rescan()
				a.flush()
				a.apply()
				time.Sleep(100 * time.Millisecond)
			}
			c.tells("at the end", paths, a)
			texts := textsIn(t, a.abs("p/outputs"))
			a.results("p/outputs")
			c.tells("after the next results of the Mac", paths, a)
			for _, want := range []string{"of the Mac", "a result of the server", "the server's"} {
				if texts[want] == 0 {
					t.Errorf("%q is nowhere in the folder: %v, kept/files %v, %q, %q", want, texts, a.keptIn(), a.signedLine(reasonUnknownWriter), a.names("p/outputs"))
				}
			}
		})
	}
}

// An older version comes back while a newer one of another computer is on its way: no text of the three goes.
func TestMeetAnOlderVersionAndANewerOneElsewhere(t *testing.T) {
	for _, own := range []bool{false, true} {
		c := newCluster(t)
		a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
		a.write("a.txt", "one")
		a.flush()
		a.write("a.txt", "two, longer")
		a.flush()
		b.apply()
		b.write("a.txt", "three of Beta")
		b.flush()
		if own {
			a.write("a.txt", "four, unsent on Alpha")
		}
		v := c.at("a.txt")
		now := c.mustEntry("a.txt")
		kept, same, err := a.past().File(testCtx(t), "a.txt", *v[0].Entry, v[0].Seq, &now)
		t.Logf("kept %q, %v, %v", kept, same, err)
		rounds(3, a, b)
		for _, d := range []*device{a, b} {
			texts := textsIn(t, d.root)
			want := []string{"one", "three of Beta"}
			if own {
				want = append(want, "four, unsent on Alpha")
			}
			for _, x := range want {
				if texts[x] == 0 {
					t.Errorf("%v: %s has %q nowhere in the folder: %v, kept/files %v", own, d.name, x, texts, d.keptIn())
				}
			}
		}
	}
}

// Beta keeps a project for a command when a computer is lost whose last work waits there. The one that comes with the code is slow, or fast.
func TestMeetACommandAndALostComputer(t *testing.T) {
	for _, first := range []string{"Newer", "Beta"} {
		t.Run(first+" first", func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			old.write("p/a.txt", "one")
			old.flush()
			b.apply()
			cmd := runs(b)
			cmd.begin("p")
			old.puts("p/a.txt", "two, the last work")
			old.puts("p/new.txt", "new")
			old.puts("z.txt", "one more record of the feed")
			old.puts("z2.txt", "and one more")
			b.apply()
			old.stop()
			c.signs.byCode("Newer", []string{old.id}, nil)
			b.s.ListsChanged()
			for range 3 {
				b.apply()
				b.flush()
				time.Sleep(100 * time.Millisecond)
			}
			var n *device
			if first == "Newer" {
				n = c.device("Newer", contract.DeviceLaptop)
				rounds(2, n, b)
			}
			c.tells("before the end", []string{"p/a.txt", "p/new.txt"}, b)
			cmd.end("p")
			rounds(3, b)
			c.tells("after the end", []string{"p/a.txt", "p/new.txt"}, b)
			if n == nil {
				n = c.device("Newer", contract.DeviceLaptop)
			}
			for range 5 {
				rounds(1, n, b)
				time.Sleep(200 * time.Millisecond)
			}
			for _, d := range []*device{n, b} {
				texts := textsIn(t, d.abs("p"))
				for _, want := range []string{"two, the last work", "new"} {
					if texts[want] == 0 {
						t.Errorf("%s has %q nowhere in the folder: %v, kept/files %v, line %q", d.name, want, texts, d.keptIn(), d.signedLine(reasonUnknownWriter))
					}
				}
			}
		})
	}
}

// Studio keeps a project for a command. The old laptop's last work waits there by its name. Alpha has it, takes the old laptop off the list and
// is shut at once, so Studio signs what the old laptop wrote.
func TestMeetACommandAndTheRemoverSleeps(t *testing.T) {
	for _, how := range []string{"", "no command"} {
		t.Run(how, func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := fakes.NewClock(time.Now())
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"p/a.txt": "one", "p/b.txt": "two"}))
			a.flush()
			old := c.device("Old", contract.DeviceLaptop)
			old.apply()
			s := c.device("Studio", contract.DeviceLaptop, withClock(clk))
			s.apply()
			cmd := runs(s)
			if how == "" {
				cmd.begin("p")
			}
			old.write("p/a.txt", "the last work of the old laptop")
			old.write("p/new.txt", "new on the old laptop")
			old.flush()
			old.puts("z.txt", "one more record of the feed")
			old.puts("z2.txt", "and one more")
			old.stop()
			a.apply()
			s.apply()
			a.mustRead("p/a.txt", "the last work of the old laptop")
			a.stop()
			c.signs.takeOff(a.id, old.id)
			s.s.ListsChanged()
			for range 8 {
				s.apply()
				s.flush()
				clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
				time.Sleep(50 * time.Millisecond)
			}
			c.tells("before the end", []string{"p/a.txt", "p/new.txt"}, s)
			cmd.end("p")
			for range 4 {
				s.apply()
				s.flush()
				clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
				time.Sleep(50 * time.Millisecond)
			}
			c.tells("after the end", []string{"p/a.txt", "p/new.txt"}, s)
			a.start()
			for range 4 {
				rounds(1, a, s)
				clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
				time.Sleep(100 * time.Millisecond)
			}
			for _, d := range []*device{a, s} {
				texts := textsIn(t, d.abs("p"))
				for _, want := range []string{"the last work of the old laptop", "new on the old laptop"} {
					if texts[want] == 0 {
						t.Errorf("%s has %q nowhere in the folder: %v, kept/files %v, line %q", d.name, want, texts, d.keptIn(), d.signedLine(reasonUnknownWriter))
					}
				}
			}
		})
	}
}

// tells writes down what the hub and the devices have at the paths.
func (c *cluster) tells(when string, paths []string, ds ...*device) {
	for _, p := range paths {
		by, text := "nothing", ""
		if en, ok := c.entry(p); ok {
			by = "gone"
			if en.Signed != nil {
				by = en.Signed.By
			}
			text = c.remoteContent(p)
		}
		c.t.Logf("%s: the hub has %s = %q of %s", when, p, text, by)
	}
	for _, d := range ds {
		c.t.Logf("%s: %s has %v, kept/files %v, line %q", when, d.name, textsIn(c.t.(*testing.T), d.root), d.keptIn(), d.signedLine(reasonUnknownWriter))
	}
}

// The same with a repository: the last commit of the old laptop waits by its name for a command on Alpha, which takes the old laptop off.
func TestMeetACommandAndTheLastCommit(t *testing.T) {
	needsGit(t)
	for _, how := range []string{"", "no command"} {
		t.Run(how, func(t *testing.T) {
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
			if how == "" {
				cmd.begin("proj")
			}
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
			c.signs.takeOff(a.id, old.id)
			a.s.ListsChanged()
			for range 6 {
				a.flush()
				a.apply()
				time.Sleep(200 * time.Millisecond)
			}
			cmd.end("proj")
			for range 8 {
				a.flush()
				a.apply()
				time.Sleep(200 * time.Millisecond)
				clk.Advance(7 * time.Hour)
			}
			names, err := a.tryGit("proj", "for-each-ref", "--contains", id, "--format=%(refname)")
			text, _ := a.read("proj/a.txt")
			t.Logf("Alpha: main %s, a.txt %q, the last commit %s is on %q (%v), the hub's main is of %s, kept/files %v", a.gitIn("proj", "rev-parse", "--short=8", "main"), text, id[:8], names, err,
				c.mustEntry("proj/.git/refs/heads/main").Signed.By, a.keptIn())
			if err != nil || names == "" {
				t.Errorf("the last commit of the old laptop is on no branch of Alpha")
			}
			b := c.device("Beta", contract.DeviceLaptop)
			rounds(2, a, b)
			if names, err := b.tryGit("proj", "for-each-ref", "--contains", id, "--format=%(refname)"); err != nil || names == "" {
				t.Errorf("the last commit of the old laptop is on no branch of Beta (%v)", err)
			}
		})
	}
}

// The old laptop is taken off the list right after its last work. The new one comes with a copy of the folder from last week, before the
// remover has taken that last work: it was shut at once, or a command keeps the project there.
func TestMeetAnOldLaptopLeavesAndANewOneComes(t *testing.T) {
	for _, how := range []string{"shut", "a command", "stays"} {
		t.Run(how, func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := fakes.NewClock(time.Now())
			a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
			a.write("p/a.txt", "one")
			a.flush()
			old := c.device("Old", contract.DeviceLaptop)
			old.apply()
			cmd := runs(a)
			if how == "a command" {
				cmd.begin("p")
			}
			old.puts("p/a.txt", "the last work of the old laptop")
			old.puts("z.txt", "more")
			old.puts("z2.txt", "and more")
			old.stop()
			if how == "a command" {
				a.apply()
			}
			if how != "stays" {
				if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
					t.Fatal(err)
				}
			}
			if how != "stays" {
				c.signs.takeOff(a.id, old.id)
			}
			if how == "a command" {
				a.s.ListsChanged()
				a.apply()
			} else {
				a.stop()
			}
			n := c.device("New", contract.DeviceLaptop, withClock(clk), withFiles(map[string]string{"p/a.txt": "last week"}))
			for range 2 {
				n.flush()
				n.apply()
				time.Sleep(100 * time.Millisecond)
			}
			c.tells("the new one is there", []string{"p/a.txt"}, n)
			if how == "a command" {
				cmd.end("p")
			} else {
				a.start()
			}
			for range 8 {
				rounds(1, a, n)
				time.Sleep(100 * time.Millisecond)
				clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
			}
			for range 2 {
				clk.Advance(7 * time.Hour)
				rounds(1, a, n)
				time.Sleep(100 * time.Millisecond)
			}
			c.tells("at the end", []string{"p/a.txt"}, a, n)
			for _, d := range []*device{a, n} {
				texts, kept := textsIn(t, d.abs("p")), d.keptIn()
				for _, want := range []string{"the last work of the old laptop", "last week"} {
					if texts[want] == 0 {
						t.Errorf("%s has %q nowhere in the folder: %v, kept/files %v, line %q", d.name, want, texts, kept, d.signedLine(reasonUnknownWriter))
					}
				}
			}
		})
	}
}

// The disk of one computer is full when a new file comes, and when its delete comes after it. Meanwhile the person makes a file of that name.
func TestMeetAFullDiskAndADelete(t *testing.T) {
	for _, own := range []string{"", "before", "between", "after"} {
		for _, flushes := range []bool{false, true} {
			t.Run(fmt.Sprintf("own %s %v", own, flushes), func(t *testing.T) {
				c := newCluster(t)
				c.ownList()
				clk := fakes.NewClock(time.Now())
				a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
				g := c.device("Gamma", contract.DeviceLaptop)
				rounds(1, a, g)
				a.st.onGetBlob = func(string) error { return &os.PathError{Op: "write", Path: "tmp", Err: syscall.ENOSPC} }
				save := func(when string) {
					if own == when {
						a.write("p/a.txt", "own text")
						if flushes {
							_, _ = a.s.Flush(testCtx(t), testNS)
						}
					}
				}
				save("before")
				g.puts("p/a.txt", "of Gamma")
				_, _ = a.s.Apply(testCtx(t), testNS)
				save("between")
				g.remove("p/a.txt")
				g.flush()
				_, _ = a.s.Apply(testCtx(t), testNS)
				save("after")
				a.st.onGetBlob = nil
				for range 6 {
					clk.Advance(7 * time.Hour)
					rounds(1, a, g)
				}
				at, ag := textsIn(t, a.root), textsIn(t, g.root)
				t.Logf("Alpha %v, Gamma %v, the hub %v", at, ag, c.remotePaths("p"))
				if !maps.Equal(at, ag) {
					t.Errorf("Alpha has %v, Gamma %v", at, ag)
				}
				if own != "" && at["own text"] == 0 {
					t.Errorf("the own text is nowhere: %v", at)
				}
			})
		}
	}
}
