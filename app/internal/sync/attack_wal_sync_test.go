package sync

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A database whose rows went out of its -wal into the database itself, as when its last program ends: the new rows must reach the router.
func TestAttackTheWalGoes(t *testing.T) {
	for _, large := range []bool{false, true} { // large: it waits by itself, as a database of dataMinBytes or more
		for _, fake := range []bool{false, true} {
			for _, shm := range []bool{false, true} {
				for _, restart := range []bool{false, true} {
					for _, other := range []string{"", "Beta has a version of its own", "Beta wrote it before"} {
						t.Run(fmt.Sprintf("large %v, fake clock %v, shm stays %v, restart %v, %s", large, fake, shm, restart, other), func(t *testing.T) {
							if large {
								tiny(t, int64(2*dbPageMin), 1<<40)
							}
							c := newCluster(t)
							clk := fakes.NewClock(time.Now())
							var o []deviceOption
							if fake {
								o = append(o, withClock(clk))
							}
							a := c.device("Alpha", contract.DeviceLaptop, append(o, withFiles(map[string]string{"p/main.py": "print()", "p/app.db": dbText("0")}))...)
							a.flush()
							b := c.device("Beta", contract.DeviceLaptop, o...)
							b.apply()
							if other == "Beta wrote it before" {
								b.putDB("p/app.db", "7", "more 7")
								b.flush()
								a.apply()
							} else {
								a.putDB("p/app.db", "8", "more 8")
								a.flush()
							}
							if other == "Beta has a version of its own" {
								b.putDB("p/app.db", "5", "")
							}
							if restart {
								a.restart()
							}
							a.putDB("p/app.db", "9", "")
							if !shm {
								_ = os.Remove(a.abs("p/app.db-shm"))
							}
							for end := time.Now().Add(12 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
								clk.Advance(2 * time.Second)
								for _, d := range []*device{a, b} {
									_, _ = d.s.Flush(testCtx(t), testNS)
									_, _ = d.s.Apply(testCtx(t), testNS)
								}
								if c.remoteContent("p/app.db") == dbText("9") {
									return
								}
							}
							e := a.s.engine(testNS)
							t.Errorf("the rows 9 do not go up: status %+v\nsays %q\ndbs %+v\nrecord %+v\nof the -wal %+v", a.s.Status()[0], a.sayings(), e.dbs, e.recs["p/app.db"], e.recs["p/app.db-wal"])
						})
					}
				}
			}
		}
	}
}
