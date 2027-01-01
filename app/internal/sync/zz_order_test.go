package sync

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The story of TestSignedInWaitsWhenNothingCanBeKept on any disk: kept/files cannot be made at all. Where is the server's text afterwards?
func TestZZOrder(t *testing.T) {
	mine := strings.Repeat("0123456789abcdef", 256<<10)
	for _, waits := range []bool{false, true} {
		tally := map[string]int{}
		for range 150 {
			t.Run("play", func(t *testing.T) {
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/a.txt": "one", "work/b.txt": "b"}))
				a.flush()
				m := c.device("Box", contract.DeviceMachine, withBefore(func(d *device) {
					if err := errors.Join(os.MkdirAll(d.stateDir, 0o755), os.WriteFile(filepath.Join(d.stateDir, "kept"), []byte("no folder"), 0o644)); err != nil {
						t.Fatal(err)
					}
				}))
				m.apply()
				hidden := c.base.Copy()
				a.on(hidden)
				m.write("work/a.txt", mine)
				m.flush()
				k := m.knows("work/a.txt")
				if waits {
					time.Sleep(time.Until(time.UnixMilli(k.Stamp + 1)))
				}
				for _, s := range []string{"first", "second"} {
					a.write("work/a.txt", s)
					a.flush()
				}
				order := "first is above the server's"
				if it := said(t, hidden, "work/a.txt"); it.Entry.Signed.Before < k.Stamp {
					order = "first is below the server's"
				}
				brings(t, hidden, c.base, "work/a.txt")
				c.commitAs("dev_alpha", "Alpha", c.fileChange("work/b.txt", "b2", contract.BaseAny()))
				_, _ = m.s.Apply(testCtx(t), testNS)
				where := "NOWHERE"
				if got, _ := m.read("work/a.txt"); got == mine {
					where = "in its place"
				} else if textsIn(t, m.abs("work"))[mine] == 1 {
					where = "beside, as a copy"
				}
				tally[order+": the text is "+where]++
			})
		}
		for what, n := range tally {
			t.Logf("ZZ waits %v: %3d times %s", waits, n, what)
		}
	}
}
