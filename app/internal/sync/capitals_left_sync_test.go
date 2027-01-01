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
						if strings.Contains(work.name, "build") && textsIn(t, box.root)["built\n"] != 1 {
							t.Error("what Git ignores on the server is gone")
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
