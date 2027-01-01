package sync

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const leftRules = "keys/\n*.pt\nsub/x.log\n"

// leftHome is a project on a Mac and on a second device, which has files of its own in there that git ignores.
func leftHome(t *testing.T, kind contract.DeviceKind, opts ...deviceOption) (c *cluster, mac, pc *device) {
	c = newCluster(t)
	mac = c.device("Mac", contract.DeviceLaptop)
	pc = c.device("PC", kind, opts...)
	mac.write("p/.gitignore", leftRules)
	mac.write("p/main.py", "print()")
	mac.write("p/sub/lib.py", "lib")
	mac.write("other/x.txt", "x")
	mac.flush()
	pc.apply()
	for p, text := range leftFiles {
		pc.write(p, text)
	}
	pc.rescan()
	pc.flush()
	return c, mac, pc
}

var leftFiles = map[string]string{"p/keys/secret.txt": "a secret of the PC", "p/keys/deep/id": "one more", "p/model.pt": "big data of the PC", "p/sub/x.log": "log"}

// noneLeft checks that the files of leftFiles are on pc as they were, and nowhere else.
func (c *cluster) noneLeft(pc *device) {
	c.t.Helper()
	for p, text := range leftFiles {
		pc.mustRead(p, text)
		if _, ok := c.entry(p); ok {
			c.t.Errorf("%s went up, and nobody asked for it: %v", p, c.remotePaths(""))
		}
	}
}

func eachKind(t *testing.T, fn func(t *testing.T, kind contract.DeviceKind)) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) { fn(t, kind) })
	}
}

// goes renames or deletes the project on the Mac.
func (d *device) goes(what string) {
	d.t.Helper()
	if what == "deleted" {
		d.remove("p")
	} else if err := renameDir(d.abs("p"), d.abs("q")); err != nil {
		d.t.Fatal(err)
	}
	d.flush()
}

// What git ignored in a project stays on its machine when another one renames or deletes the project, also after a restart and an hour.
func TestIgnoredFilesStayWhenTheirProjectGoes(t *testing.T) {
	eachKind(t, func(t *testing.T, kind contract.DeviceKind) {
		for _, what := range []string{"renamed", "deleted"} {
			t.Run(what, func(t *testing.T) {
				clk := &laterClock{Clock: contract.SystemClock}
				c, mac, pc := leftHome(t, kind, withClock(clk))
				mac.goes(what)
				everywhere(pc, mac)
				c.noneLeft(pc)
				pc.restart()
				clk.by.Store(int64(time.Hour))
				pc.write("p/keys/later.txt", "made later")
				everywhere(pc, mac)
				c.noneLeft(pc)
				c.noEntry("p/keys/later.txt")
				c.noEntry("p")
				pc.wantHome("p", contract.HomeFiles{Why: contract.HomeLeft, Count: 3, Files: []string{"p/keys/", "p/model.pt", "p/sub/x.log"}})
			})
		}
	})
}

// A new project gets the old name. Every edit in it goes up, whatever the rules of the old one said, and the old files stay where they are.
func TestIgnoredFilesStayWhereANewProjectComes(t *testing.T) {
	eachKind(t, func(t *testing.T, kind contract.DeviceKind) {
		for name, rules := range map[string]string{"without rules": "", "with other rules": "*.tmp\n", "with the same rules": leftRules} {
			for _, at := range []string{"later", "at once"} {
				t.Run(name+" "+at, func(t *testing.T) {
					clk := &laterClock{Clock: contract.SystemClock}
					c, mac, pc := leftHome(t, kind, withClock(clk))
					mac.goes("renamed")
					if at == "later" {
						everywhere(pc)
						pc.restart()
					}
					mac.write("p/new.py", "new")
					mac.write("p/weights.pt", "of the new project")
					if rules != "" {
						mac.write("p/.gitignore", rules)
					}
					everywhere(mac, pc, mac)
					c.noneLeft(pc)
					pc.write("p/new.py", "edited here")
					pc.write("p/more.pt", "made here")
					everywhere(pc, mac)
					mac.mustRead("p/new.py", "edited here")
					if rules != leftRules {
						mac.mustRead("p/more.pt", "made here")
						pc.write("p/weights.pt", "edited here, too")
						everywhere(pc, mac)
						mac.mustRead("p/weights.pt", "edited here, too")
					}
					clk.by.Store(int64(time.Hour))
					pc.restart()
					everywhere(pc, mac)
					c.noneLeft(pc)
				})
			}
		}
	})
}

// The new project has a folder with the name of one that git ignored, and a file with the name of one. What was in the folder here stays
// back, and of the two files both texts stay.
func TestAnEntryComesToAFileThatStaysBack(t *testing.T) {
	eachKind(t, func(t *testing.T, kind contract.DeviceKind) {
		c, mac, pc := leftHome(t, kind)
		mac.goes("deleted")
		everywhere(pc)
		mac.write("p/keys/readme.md", "of the new project")
		mac.write("p/model.pt", "the new model")
		everywhere(mac, pc, mac)
		pc.mustRead("p/keys/readme.md", "of the new project")
		pc.mustRead("p/keys/secret.txt", "a secret of the PC")
		pc.mustRead("p/keys/deep/id", "one more")
		c.noEntry("p/keys/secret.txt")
		c.noEntry("p/keys/deep")
		pc.mustRead("p/model.pt", "the new model")
		if _, text := c.conflictCopy("p/model.pt", "PC"); text != "big data of the PC" {
			t.Errorf("the copy says %q", text)
		}
		pc.write("p/keys/readme.md", "edited here")
		everywhere(pc, mac)
		mac.mustRead("p/keys/readme.md", "edited here")
	})
}

// Something is made in the old folder on the machine itself. It goes up as any file does, and what git ignored stays.
func TestIgnoredFilesStayWhenAFileIsMadeBesideThem(t *testing.T) {
	for _, made := range []string{"log.txt", ".gitignore"} {
		for _, off := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, while it was off: %v", made, off), func(t *testing.T) {
				clk := &laterClock{Clock: contract.SystemClock}
				c, mac, pc := leftHome(t, contract.DeviceLaptop, withClock(clk))
				mac.goes("renamed")
				everywhere(pc)
				if off {
					pc.stop()
				}
				pc.write("p/"+made, "*.tmp\n")
				if off {
					pc.start()
				}
				everywhere(pc, mac)
				mac.mustRead("p/"+made, "*.tmp\n")
				pc.write("p/other.pt", "of the new project")
				clk.by.Store(int64(time.Hour))
				everywhere(pc, mac)
				mac.mustRead("p/other.pt", "of the new project")
				c.noneLeft(pc)
			})
		}
	}
}

// The delete of a big project goes up in several changes, and the Mac sleeps in the middle.
func TestIgnoredFilesStayWhenADeleteIsCut(t *testing.T) {
	eachKind(t, func(t *testing.T, kind contract.DeviceKind) {
		clk := &laterClock{Clock: contract.SystemClock}
		c, mac, pc := leftHome(t, kind, withClock(clk))
		mac.stop()
		drop := func(paths ...string) {
			var changes []contract.Change
			for _, p := range paths {
				changes = append(changes, contract.Delete(p, contract.BaseVersion(c.mustEntry(p).Version), false))
			}
			c.commitAs(mac.id, mac.name, changes...)
		}
		later := func() {
			t.Helper()
			everywhere(pc)
			clk.by.Add(int64(time.Hour))
			pc.restart()
			everywhere(pc)
			c.noneLeft(pc)
		}
		drop("p/sub/lib.py", "p/sub", "p/main.py")
		later()
		drop("p/.gitignore")
		later()
		drop("p")
		later()
	})
}

// So the rule files of a folder go after all other files in it.
func TestRuleFilesGoLast(t *testing.T) {
	c := newCluster(t)
	mac := c.device("Mac", contract.DeviceLaptop)
	mac.write("other/x.txt", "x")
	for _, p := range []string{"p/.gitignore", "p/.lunafoldignore", "p/a.txt", "p/z.txt", "p/sub/.gitignore", "p/sub/z.txt", "p/.git/HEAD", "p/.git/objects/aa/bbbb", "p/.git/refs/heads/main"} {
		mac.write(p, "ref: refs/heads/main\n")
	}
	mac.flush()
	in, n := map[string]int{}, 0 // in which commit each path goes
	mac.st.onCommit = func(req contract.CommitRequest) error {
		n++
		for _, ch := range req.Changes {
			in[ch.Path] = n
		}
		return nil
	}
	mac.remove("p")
	mac.flush()
	for p, i := range in {
		if dir := parentOf(p); in[dir+"/.gitignore"] > 0 && in[dir+"/.gitignore"] < i || isUnder(p, "p") && in["p/.gitignore"] > 0 && in["p/.gitignore"] < i {
			t.Errorf("%s goes after the rule file of its folder: %v", p, in)
		}
	}
	var list []change // and in one commit they are the last ones, so that no cut leaves a file behind them
	for _, p := range []string{"p/.gitignore", "p/a.txt", "p/sub/.gitignore", "p", "p/sub/z.txt", "p/z.txt", "p/sub"} {
		list = append(list, change{path: p, op: contract.OpDelete})
	}
	sortChanges(list)
	var order []string
	for _, c := range list {
		order = append(order, c.path)
	}
	if want := []string{"p/sub/z.txt", "p/sub/.gitignore", "p/a.txt", "p/sub", "p/z.txt", "p/.gitignore", "p"}; !slices.Equal(order, want) {
		t.Errorf("the order of the deletes is %q, want %q", order, want)
	}
}

// Somebody deletes a rule file alone: what it left out goes up on every machine, as ever.
func TestARuleFileThatIsDeletedAlone(t *testing.T) {
	eachKind(t, func(t *testing.T, kind contract.DeviceKind) {
		clk := &laterClock{Clock: contract.SystemClock}
		c, mac, pc := leftHome(t, kind, withClock(clk))
		mac.remove("p/.gitignore")
		mac.flush()
		everywhere(pc)
		clk.by.Store(int64(time.Hour))
		everywhere(pc, mac)
		for p, text := range leftFiles {
			if c.remoteContent(p) != text {
				t.Errorf("%s is not in the space", p)
			}
		}
	})
}

// A file that stayed back is one like any other once the person deleted it or named it in a rule. A save that takes it away for a moment
// changes nothing.
func TestAFileStopsToStayBack(t *testing.T) {
	clk := &laterClock{Clock: contract.SystemClock}
	c, mac, pc := leftHome(t, contract.DeviceLaptop, withClock(clk))
	mac.goes("renamed")
	everywhere(pc)
	mac.write("p/new.py", "new")
	everywhere(mac, pc)
	c.noneLeft(pc)

	pc.remove("p/model.pt")
	everywhere(pc)
	pc.write("p/model.pt", "big data of the PC") // the save goes on
	everywhere(pc)
	c.noneLeft(pc)

	pc.remove("p/model.pt")
	everywhere(pc)
	clk.by.Add(int64(time.Hour))
	everywhere(pc)
	pc.write("p/model.pt", "another one")
	mac.write("p/.gitignore", "keys/\n")
	everywhere(pc, mac, pc)
	mac.mustRead("p/model.pt", "another one")
	pc.wantHome("p", contract.HomeFiles{Why: contract.HomeLeft, Count: 1, Files: []string{"p/sub/x.log"}},
		contract.HomeFiles{Why: contract.HomeIgnored, Count: 1, Files: []string{"p/keys/"}})
	mac.write("p/.gitignore", "")
	everywhere(mac, pc)
	clk.by.Add(int64(time.Hour))
	everywhere(pc, mac)
	mac.mustRead("p/keys/secret.txt", "a secret of the PC")
	c.noEntry("p/sub/x.log")
}

// A command runs in the project while another machine renames it. The result that was named comes home, and what git ignores beside it stays.
func TestAResultInAProjectThatWasRenamed(t *testing.T) {
	c, box, mac := resultHome(t)
	jobs := runs(box)
	jobs.begin("p")
	if err := os.Rename(mac.abs("p"), mac.abs("q")); err != nil {
		t.Fatal(err)
	}
	mac.flush()
	box.apply()
	box.mustRead("p/train.py", "print()")
	box.write("p/outputs/m.pt", "model")
	box.write("p/outputs/not-named.bin", "nobody asked for it")
	box.write("p/log.txt", "log")
	box.results("p/outputs/m.pt")
	jobs.end("p")
	everywhere(box, mac)
	box.results("p/outputs/m.pt")
	mac.land()
	box.restart()
	everywhere(box, mac)
	mac.land()
	mac.mustRead("p/outputs/m.pt", "model")
	mac.mustRead("p/log.txt", "log")
	box.mustRead("p/outputs/not-named.bin", "nobody asked for it")
	if all := c.remotePaths(""); slices.ContainsFunc(all, func(p string) bool { return strings.Contains(p, "not-named") }) {
		t.Errorf("a file that nobody named went up: %q", all)
	}
}
