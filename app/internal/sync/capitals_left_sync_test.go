package sync

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A folder gets other capitals on a Mac. On a Linux server the two names are two folders, and the old one stays for what Git ignores in it. So both are
// there. The new one is the one that the hub has, whichever comes first in the alphabet: taken for the second one, it got the name of a conflict copy,
// went up under that, came back under its own, and so on without end (state.md §5.3, D-1573).
func TestCapitalsLeaveTheOldFolderAlone(t *testing.T) {
	needsGit(t)
	pairs := [][2]string{{"Work", "work"}, {"work", "Work"}, {"\u0130\u015f", "i\u015f"}, {"i\u015f", "\u0130\u015f"}}
	places := []struct{ name, above, below string }{{"above", "", "/proj"}, {"repository", "", ""}, {"in a folder", "all/", "/proj"}}
	// What the server has in the old folder. more is a text that nobody else has.
	works := []struct {
		name string
		do   func(box *device, in string) (more string)
	}{
		{"nothing", func(*device, string) string { return "" }},
		{"a build", func(box *device, in string) string { box.write(in+"/build/out.bin", "built\n"); return "" }},
		{"a new file", func(box *device, in string) string { box.write(in+"/new.txt", "new\n"); return "new\n" }},
		{"an edit", func(box *device, in string) string { box.write(in+"/src/deep/a.txt", "edited\n"); return "edited\n" }},
		{"a build and a new file", func(box *device, in string) string {
			box.write(in+"/build/out.bin", "built\n")
			box.write(in+"/new.txt", "new\n")
			return "new\n"
		}},
	}
	for _, pr := range pairs {
		for _, at := range places {
			for _, work := range works {
				for _, how := range []string{"at once", "one by one", "one by one, with a look"} {
					t.Run(fmt.Sprintf("%+q to %+q, %s, %s, %s", pr[0], pr[1], at.name, work.name, how), func(t *testing.T) {
						t.Parallel()
						c := newCluster(t)
						mac, box := c.device("Mac", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
						r := &repo{t: t, c: c, devs: []*device{mac, box}}
						from, to := at.above+pr[0], at.above+pr[1]
						in, now := from+at.below, to+at.below
						mac.write(from+"/notes.txt", "notes\n")
						mac.write(in+"/.gitignore", "build/\n")
						mac.write(in+"/src/deep/a.txt", "one\n")
						mac.gitIn(in, "init", "-q", "-b", "main")
						first := mac.commitIn(in, "one")
						mac.gitIn(in, "branch", "old")
						last := mac.commitIn(in, "two")
						r.settle()
						more := work.do(box, in)
						after := func(fn func(contract.CommitRequest, contract.CommitResult)) {
							mac.st.mu.Lock()
							defer mac.st.mu.Unlock()
							mac.st.onCommitted = fn
						}
						if how != "at once" {
							after(func(contract.CommitRequest, contract.CommitResult) {
								if box.apply(); strings.HasSuffix(how, "look") {
									box.rescan()
								}
							})
						}
						mac.mv(from, to)
						mac.flush()
						after(nil)
						round := func() {
							for _, d := range []*device{box, mac} {
								d.apply()
								d.rescan()
								d.flush()
							}
						}
						for range 5 {
							round()
						}
						head := c.base.Head(testNS)
						round()
						if got := c.base.Head(testNS); got != head {
							t.Errorf("the hub still gets changes: %d, then %d", head, got)
						}
						for _, d := range r.devs {
							if got, err := d.tryGit(now, "log", "--format=%H"); err != nil || got != last+"\n"+first && got != last+"\n"+first+"\n" {
								t.Errorf("%s: the history at %s is %q (%v)", d.name, now, got, err)
							}
							_, deep := d.read(now + "/src/deep/a.txt")
							if notes, _ := d.read(to + "/notes.txt"); !deep || notes != "notes\n" {
								t.Errorf("%s has not all files at %s", d.name, to)
							}
						}
						if strings.Contains(work.name, "build") {
							if textsIn(t, box.root)["built\n"] != 1 {
								t.Error("what Git ignores on the server is gone")
							}
							laterInTheOldFolder(t, c, box, mac, in, from, to)
						}
						if more == "" {
							noConflictCopies(t, c, box)
							noConflictCopies(t, c, mac)
							return
						}
						onMac, named := textsIn(t, mac.root)[more], false
						for _, w := range box.warnings(contract.WarnInvalidName) {
							named = named || w.Details["rule"] == ruleTwin && w.Details["path"] == from && w.Details["existing"] == to
						}
						if textsIn(t, box.root)[more] == 0 || onMac == 0 && !named {
							t.Errorf("%q is on the server %d times, on the Mac %d times, and the server names the folder: %t", more, textsIn(t, box.root)[more], onMac, named)
						}
						t.Logf("SAYS on the Mac %d times, named %t, %d paths in the hub", onMac, named, len(c.remotePaths("")))
					})
				}
			}
		}
	}
}

// The same while a command runs in the folder on the server. Until its end the folder is there twice, and after it what the command made has a name:
// it is on the Mac, or the server says which folder does not sync, or the end of the command says which result stayed there.
func TestCapitalsWhileACommandRuns(t *testing.T) {
	needsGit(t)
	for _, pr := range [][2]string{{"Work", "work"}, {"work", "Work"}, {"i\u015f", "\u0130\u015f"}} {
		for _, at := range []struct{ name, below string }{{"above", "/proj"}, {"repository", ""}} {
			for _, build := range []bool{false, true} {
				t.Run(fmt.Sprintf("%+q to %+q, %s, a build before %t", pr[0], pr[1], at.name, build), func(t *testing.T) {
					t.Parallel()
					c := newCluster(t)
					mac, box := c.device("Mac", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
					r := &repo{t: t, c: c, devs: []*device{mac, box}}
					in, now := pr[0]+at.below, pr[1]+at.below
					mac.write(pr[0]+"/notes.txt", "notes\n")
					mac.write(in+"/.gitignore", "build/\noutputs/\n")
					mac.write(in+"/src/a.txt", "one\n")
					mac.gitIn(in, "init", "-q", "-b", "main")
					last := mac.commitIn(in, "one")
					r.settle()
					if build {
						box.write(in+"/build/out.bin", "built\n")
					}
					cmd := runs(box)
					cmd.begin(in)
					mac.mv(pr[0], pr[1])
					mac.flush()
					round := func() {
						for _, d := range []*device{box, mac} {
							d.apply()
							d.rescan()
							d.flush()
						}
						mac.land()
					}
					round()
					box.write(in+"/src/log.txt", "a line of the command\n")
					box.write(in+"/outputs/model.bin", "the model\n")
					round()
					for name, want := range map[string]string{"/src/a.txt": "one\n", "/src/log.txt": "a line of the command\n"} {
						if got, _ := box.read(in + name); got != want {
							t.Errorf("before the end the command sees %q at %s", got, in+name)
						}
					}
					said := box.results(in + "/outputs")
					cmd.end(in)
					for range 5 {
						if round(); said.Waits { // as the one does who ran the command
							said = box.results(in + "/outputs")
						}
					}
					head := c.base.Head(testNS)
					round()
					if got := c.base.Head(testNS); got != head {
						t.Errorf("the hub still gets changes: %d, then %d", head, got)
					}
					for _, d := range r.devs {
						if got, err := d.tryGit(now, "log", "--format=%H"); err != nil || strings.TrimSpace(got) != last {
							t.Errorf("%s: the history at %s is %q (%v)", d.name, now, got, err)
						}
						if got, _ := d.read(now + "/src/a.txt"); got != "one\n" {
							t.Errorf("%s has %q at %s", d.name, got, now+"/src/a.txt")
						}
					}
					named := false
					for _, w := range box.warnings(contract.WarnInvalidName) {
						named = named || w.Details["rule"] == ruleTwin && w.Details["path"] == pr[0]
					}
					onMac, onBox := textsIn(t, mac.root), textsIn(t, box.root)
					if onBox["a line of the command\n"] == 0 || onMac["a line of the command\n"] == 0 && !named {
						t.Errorf("the line of the command is on the server %d times, on the Mac %d times, and the server names the folder: %t", onBox["a line of the command\n"], onMac["a line of the command\n"], named)
					}
					if onBox["the model\n"] == 0 || onMac["the model\n"] == 0 && !named && len(said.Stays) == 0 {
						t.Errorf("the model is on the server %d times, on the Mac %d times, and nobody says so: %+v", onBox["the model\n"], onMac["the model\n"], said)
					}
					t.Logf("SAYS line %d, model %d, folder named %t, stays %+v, %d paths in the hub", onMac["a line of the command\n"], onMac["the model\n"], named, said.Stays, len(c.remotePaths("")))
				})
			}
		}
	}
}

// laterInTheOldFolder saves a file in the folder that stays on box under the name from, which the hub has as to. Nobody looks at the folders above it
// then. It is named with its folder, and nothing else waits for it.
func laterInTheOldFolder(t *testing.T, c *cluster, box, mac *device, in, from, to string) {
	t.Helper()
	for _, file := range []string{in + "/src/later.txt", in + "/later.txt"} {
		box.write(file, "later\n")
		box.write("z/"+file, "beside it\n")
		box.s.engine(testNS).notify([]string{file, "z/" + file}, false)
		box.flush()
	}
	for range 2 {
		box.flush()
		mac.apply()
	}
	named := false
	for _, w := range box.warnings(contract.WarnInvalidName) {
		named = named || w.Details["rule"] == ruleTwin && w.Details["path"] == from && w.Details["existing"] == to
	}
	if onBox, onMac := textsIn(t, box.root), textsIn(t, mac.root); onBox["later\n"] != 2 || onMac["later\n"] != 2 && !named || onMac["beside it\n"] != 2 {
		t.Errorf("later: %d of 2 on the server, %d on the Mac, the server names the folder: %t, and %d of 2 beside it on the Mac", onBox["later\n"], onMac["later\n"], named, onMac["beside it\n"])
	}
	if got := box.warnings(contract.WarnUnsafePath); len(got) > 0 {
		t.Errorf("the server says more than that: %+v", got)
	}
}
