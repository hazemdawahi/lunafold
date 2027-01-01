package sync

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A program stands in the folder while another device gives it other capitals, for more than ten minutes. Then it ends.
func TestRulesWHeld(t *testing.T) {
	for _, k := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		for _, after := range []string{qText, "build/\n", ""} {
			for _, in := range []string{"", "/Sub"} {
				for _, both := range []bool{false, true} {
					if both && in == "" {
						continue
					}
					t.Run(fmt.Sprintf("%s after=%q in%s both=%t", k, after, in, both), func(t *testing.T) {
						t.Parallel()
						c := newCluster(t)
						clk := &aheadClock{Clock: contract.SystemClock}
						a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"App" + in + "/.gitignore": qText, "App" + in + "/main.py": "main", "App/z.txt": "z"}))
						a.flush()
						b, box := c.device("Beta", contract.DeviceLaptop, withClock(clk)), c.device("Box", k)
						rounds(2, b, box, a)
						b.write("App"+in+"/private.txt", qPrivate)
						b.rescan()
						b.flush()
						bad := map[string]bool{}
						look := func(when string) {
							_, err1 := b.s.Apply(testCtx(t), testNS)
							err2 := b.s.Rescan(testCtx(t), testNS)
							_, err3 := b.s.Flush(testCtx(t), testNS)
							if err := errors.Join(err1, err2, err3); err != nil {
								t.Logf("%s: %v", when, err)
							}
							for _, p := range c.remotePaths("") {
								if c.mustEntry(p).Kind == contract.EntryFile && c.remoteContent(p) == qPrivate && !bad[p] {
									bad[p] = true
									t.Errorf("LEAK %s the hub has %s", when, p)
								}
							}
						}
						_, stop := helper(t, ownProgram(t), b.abs("App"), nil)
						box.rename("App", "app")
						end := "app" + in
						if both {
							box.rename("app/Sub", "app/sub")
							end = "app/sub"
						}
						if after == "" {
							box.remove(end + "/.gitignore")
						} else {
							box.write(end+"/.gitignore", after)
						}
						box.flush()
						for i := range 4 {
							look(fmt.Sprint("held ", i))
							clk.by.Add(int64(6 * time.Minute))
							b.write(fmt.Sprintf("free%d.txt", i), "free")
						}
						look("held, the last")
						t.Logf("STATE held: spelled %q; asks %q; notes %v; left %d; own %v; hub %q; here %q", b.spelled(end), reviewPaths(b), qNotes(b), qLeft(b), qOwn(b), c.remotePaths(""), b.names("App"+in))
						if _, there := c.entry("free0.txt"); !there {
							t.Errorf("ALL WAIT: free0.txt is not at the hub while a program stands in App")
						}
						stop()
						for i := range 4 {
							clk.by.Add(int64(2 * time.Minute))
							look(fmt.Sprint("free ", i))
						}
						t.Logf("STATE free: spelled %q; asks %q; notes %v; left %d; own %v; hub %q", b.spelled(end), reviewPaths(b), qNotes(b), qLeft(b), qOwn(b), c.remotePaths(""))
						for _, p := range reviewPaths(b) {
							if !strings.HasPrefix(p, end) {
								t.Errorf("NAME Beta is asked about %s", p)
							}
							if err := b.s.AcceptReview(testCtx(t), testNS, p); err != nil {
								t.Errorf("ANSWER %v", err)
							}
						}
						look("after the yes")
						look("after the yes")
						if got := reviewPaths(b); len(got) > 0 {
							t.Errorf("STILL asks %q", got)
						}
						if got, _ := b.read(end + "/private.txt"); got != qPrivate {
							t.Errorf("LOST %q", got)
						}
						if got := b.spelled(end); got != end {
							t.Errorf("SPELL %q", got)
						}
						if got, ok := b.read(end + "/main.py"); !ok || got != "main" {
							t.Errorf("LOST main.py is %q", got)
						}
					})
				}
			}
		}
	}
}
