package sync

import (
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The list ends for a name that another computer deleted, or renamed: also when this disk never had it.
func TestNotHereInForgetsANameThatIsGone(t *testing.T) {
	bad := map[string]string{"windows": "src/aux.c", "twin": "readme.md", "folder": "con/deep/f.txt", "two forms": "note\u017f.txt"}
	if diskRefuses(t, "ref\u0378.txt") {
		bad["refused"] = "ref\u0378.txt"
	}
	if !diskOpens(t, "a", "A") {
		delete(bad, "twin")
	}
	if !diskOpens(t, "notes.txt", "note\u017f.txt") {
		delete(bad, "two forms")
	}
	for name, p := range bad {
		for _, how := range []string{"deleted", "renamed", "renamed while it was away"} {
			t.Run(name+" "+how, func(t *testing.T) {
				c := newCluster(t)
				c.base.SetCaseInsensitive(testNS, false)
				put := func(p string) { c.commitAs("dev_linux", "Linux", c.fileChange(p, "of "+p, contract.BaseAbsent())) }
				put("README.md")
				put("notes.txt")
				put("con/ok.txt")
				d := c.device("PC", contract.DeviceLaptop, withCaseSensitiveSpace(), onWindowsDisk())
				put(p)
				d.apply()
				before := d.notHere("")
				if len(before) == 0 {
					t.Fatalf("%q is not named", p)
				}
				if how == "renamed while it was away" {
					d.stop()
				}
				c.commitAs("dev_linux", "Linux", contract.Delete(p, contract.BaseVersion(c.mustEntry(p).Version), false))
				if how != "deleted" {
					put("fine.txt")
				}
				if d.stopped {
					d.start()
				}
				d.apply()
				check := func(when string) {
					t.Helper()
					if got := d.notHere(""); slices.ContainsFunc(got, func(s string) bool { return p != "con/deep/f.txt" && len(s) > len(p) && s[:len(p)] == p }) {
						t.Errorf("%s: still named: %q", when, got)
					}
				}
				check("after the change")
				d.rescan()
				d.flush()
				check("after a look at the whole folder")
				d.restart()
				d.rescan()
				check("after a restart")
			})
		}
	}
}

// A twin that this disk has is deleted here, while the other computer swaps the two texts, and swaps them again later.
func TestTwinsThatSwapWhileOneIsDeleted(t *testing.T) {
	if !diskOpens(t, "a", "A") {
		t.Skip("this disk tells the two names apart")
	}
	for _, held := range []string{"Readme.md", "readme.md"} {
		for _, restarts := range []bool{false, true} {
			t.Run(held, func(t *testing.T) {
				c := newCluster(t)
				c.base.SetCaseInsensitive(testNS, false)
				other := map[string]string{"Readme.md": "readme.md", "readme.md": "Readme.md"}[held]
				put := func(p, s string) {
					base := contract.BaseAbsent()
					if e, ok := c.entry(p); ok {
						base = contract.BaseVersion(e.Version)
					}
					c.commitAs("dev_linux", "Linux", c.fileChange(p, s, base))
				}
				swap := func(a, b string) {
					c.commitAs("dev_linux", "Linux", c.fileChange(held, a, contract.BaseVersion(c.mustEntry(held).Version)),
						c.fileChange(other, b, contract.BaseVersion(c.mustEntry(other).Version)))
				}
				put("stays.txt", "s")
				put(held, "1")
				pc := c.device("PC", contract.DeviceLaptop, withCaseSensitiveSpace(), onWindowsDisk())
				mac := c.device("Mac", contract.DeviceLaptop, withCaseSensitiveSpace())
				settle := func() {
					for range 4 {
						for _, d := range []*device{pc, mac} {
							d.rescan()
							d.flush()
							d.apply()
						}
					}
				}
				put(other, "2")
				settle()
				swap("2", "1")
				settle()
				pc.remove(held)
				swap("1", "2")
				settle()
				t.Logf("after the delete here and the swap there: hub %q, PC %q lacks %q, Mac %q lacks %q", c.remotePaths(""), pc.names(""), pc.notHere(""), mac.names(""), mac.notHere(""))
				if restarts {
					pc.restart()
					mac.restart()
				}
				for round := range 3 {
					a, b := "a"+string(rune('0'+round)), "b"+string(rune('0'+round))
					put(held, a)
					put(other, b)
					settle()
					swap(b, a)
					settle()
					if got := c.remotePaths(""); len(got) != 3 {
						t.Fatalf("round %d: the hub has %q", round, got)
					}
					if x, y := c.remoteContent(held), c.remoteContent(other); x != b || y != a {
						t.Fatalf("round %d: %q and %q", round, x, y)
					}
				}
			})
		}
	}
}
