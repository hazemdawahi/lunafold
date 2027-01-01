//go:build !windows

package sync

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func lookAt(h *sqlHelper, d *device) []sqlDB {
	return h.ask(map[string]any{"do": "look", "dirs": []string{d.root}}).DBs
}

// S1: the looks at the results are over, a large one goes up, and another command writes in the database that goes next.
func TestZDataWrittenWhileALargeResultGoes(t *testing.T) {
	for _, how := range []string{"open in a change", "killed in a change", "closed"} {
		t.Run(how, func(t *testing.T) {
			h := newSQLHelper(t, pythons(t)[0])
			defer h.ends()
			_, box, mac := resultHome(t)
			tiny(t, 60<<10, 10<<20)
			db := "p/outputs/study.db"
			box.write("p/outputs/a.bin", strings.Repeat("a", 100<<10))
			h.ask(map[string]any{"do": "start", "id": 1, "path": box.abs(db), "mode": "DELETE", "auto": 0})
			for _, txn := range []string{"r1", "r2", "r3"} {
				h.ask(map[string]any{"do": "write", "id": 1, "txn": txn, "of": 5, "size": 3000})
			}
			h.ask(map[string]any{"do": "close", "id": 1})
			var once atomic.Bool
			box.st.mu.Lock()
			box.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
				if once.CompareAndSwap(false, true) {
					h.ask(map[string]any{"do": "start", "id": 2, "path": box.abs(db), "mode": "DELETE", "auto": 0})
					h.ask(map[string]any{"do": "write", "id": 2, "txn": "r4", "of": 5, "size": 3000})
					switch how {
					case "closed":
						h.ask(map[string]any{"do": "close", "id": 2})
					default:
						t.Logf("begin: %+v", h.ask(map[string]any{"do": "begin", "id": 2, "txn": "r5", "of": 40, "size": 9000}))
						if how == "killed in a change" {
							h.ask(map[string]any{"do": "kill", "id": 2})
						}
					}
				}
				return nil
			}
			box.st.mu.Unlock()
			said := box.results("p/outputs")
			t.Logf("it says %+v", said)
			mac.land()
			for _, x := range lookAt(h, mac) {
				t.Logf("the computer has %+v", x)
				if x.OK != "ok" {
					t.Errorf("the database that came home is broken: %s", x.OK)
				}
				for txn, n := range x.Txns {
					if n[0] != n[1] || txn == "r5" {
						t.Errorf("it has %d of %d rows of %s", n[0], n[1], txn)
					}
				}
			}
		})
	}
}

// S7: a result lands where the person has rows of his own in the database and in its -wal, and Lunafold is killed between the two renames.
func TestZDataKilledBetweenTheRenamesOfAResult(t *testing.T) {
	h := newSQLHelper(t, pythons(t)[0])
	defer h.ends()
	_, box, mac := resultHome(t)
	db := "p/outputs/study.db"
	write := func(d *device, id int, txns ...string) {
		h.ask(map[string]any{"do": "start", "id": id, "path": d.abs(db), "mode": "WAL", "auto": 0})
		for _, txn := range txns {
			h.ask(map[string]any{"do": "write", "id": id, "txn": txn, "of": 5, "size": 300})
		}
	}
	mac.mkdir("p/outputs")
	write(mac, 1, "r1")
	h.ask(map[string]any{"do": "close", "id": 1})
	write(mac, 2, "r2", "r3")
	h.ask(map[string]any{"do": "kill", "id": 2})
	box.mkdir("p/outputs")
	write(box, 3, "r9")
	h.ask(map[string]any{"do": "close", "id": 3})
	box.sent("p/outputs")
	move, replace := moveEntry, replaceEntry
	var dead atomic.Bool
	stops := func(a string) error {
		if a == "study.db-wal" {
			dead.Store(true)
		}
		if dead.Load() {
			return errors.New("the program was killed")
		}
		return nil
	}
	moveEntry = func(x dirHandle, a string, to dirHandle, b string) error {
		if err := stops(a); err != nil {
			return err
		}
		return move(x, a, to, b)
	}
	replaceEntry = func(x dirHandle, a, b string) error {
		if err := stops(a); err != nil {
			return err
		}
		return replace(x, a, b)
	}
	mac.apply()
	e := mac.s.engine(testNS)
	_ = e.call(testCtx(t), func(ctx context.Context) error { e.landAt = time.Time{}; return e.landResults(ctx) })
	t.Logf("killed %v: %q", dead.Load(), mac.names("p/outputs"))
	mac.stop()
	moveEntry, replaceEntry = move, replace
	time.Sleep(1100 * time.Millisecond) // the name of a copy has the second in it
	mac.start()
	mac.land()
	t.Logf("then: %q", mac.names("p/outputs"))
	rows := map[string]bool{}
	for _, x := range lookAt(h, mac) {
		t.Logf("%s %s %v", filepath.Base(x.At), x.OK, x.Txns)
		for txn := range x.Txns {
			rows[txn] = true
		}
	}
	for _, txn := range []string{"r1", "r2", "r3", "r9"} {
		if !rows[txn] {
			t.Errorf("the rows of %s are in no database that opens", txn)
		}
	}
}

// C: the hub goes back to before a result came there, while the machine of the job still has something to send, or has nothing to send any more.
func TestZDataResultsAndAHubThatGoesBack(t *testing.T) {
	for _, how := range []string{"the same results again", "one more file in the folder", "all was sent before"} {
		t.Run(how, func(t *testing.T) {
			c, box, mac := resultHome(t)
			was := c.base.Copy()
			box.write("p/outputs/d/a.bin", "a")
			if said := box.sent("p/outputs"); said.Files != 1 {
				t.Fatalf("%+v", said)
			}
			c.base.GoBack(was)
			for _, d := range []*device{box, mac} {
				wel, _ := d.router.Welcome()
				wel.ServerTime++
				d.router.SetWelcome(wel)
			}
			for range 3 {
				box.rescan()
				box.flush()
				box.apply()
				mac.land()
			}
			if how == "one more file in the folder" {
				box.write("p/outputs/d/b.bin", "b")
			}
			if how != "all was sent before" {
				said := box.sent("p/outputs")
				t.Logf("it says %+v", said)
				if said.Waits {
					t.Errorf("it still waits after 8 tries: %+v", said)
				}
			}
			for range 3 {
				box.rescan()
				mac.land()
			}
			for _, n := range box.names("p/outputs/d") {
				if _, there := c.entry("p/outputs/d/" + n); !there || !mac.exists("p/outputs/d/"+n) {
					t.Errorf("%s: at the hub %v, on the computer %v, which says %+v", n, there, mac.exists("p/outputs/d/"+n), mac.in("p/outputs"))
				}
			}
		})
	}
}
