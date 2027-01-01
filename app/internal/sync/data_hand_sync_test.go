//go:build !windows

package sync

import (
	"context"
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

// The looks at the results are over, a large one goes up, and another command writes in the database that goes next.
func TestResultDatabaseWrittenWhileALargeResultGoes(t *testing.T) {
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

// The hub has a database with its -wal, as a killed program left them, and two computers open and close it at the same time. The one
// whose commit comes second keeps its own as a conflict copy. Then it has to be at rest, and a command has to begin in the project.
func TestTwoComputersCloseOneDatabase(t *testing.T) {
	h := newSQLHelper(t, pythons(t)[0])
	defer h.ends()
	c := newCluster(t)
	a := c.device("MacBook", contract.DeviceLaptop)
	b := c.device("Studio", contract.DeviceLaptop)
	db := "p/app.db"
	write := func(d *device, id int, txn, end string) {
		h.ask(map[string]any{"do": "start", "id": id, "path": d.abs(db), "mode": "WAL", "auto": 0})
		h.ask(map[string]any{"do": "write", "id": id, "txn": txn, "of": 5, "size": 300})
		h.ask(map[string]any{"do": end, "id": id})
	}
	a.write("p/main.py", "print()")
	write(a, 1, "r1", "kill")
	a.flush()
	b.apply()
	if _, there := c.entry(walOf(db)); !there || !b.exists(walOf(db)) {
		t.Fatalf("the pair did not come: %q", b.names("p"))
	}
	signed, release, done := make(chan bool), make(chan bool), make(chan error, 1)
	var first, second atomic.Bool
	has := func(req contract.CommitRequest) bool {
		for _, ch := range req.Changes {
			if ch.Path == db {
				return true
			}
		}
		return false
	}
	a.st.onCommit = func(req contract.CommitRequest) error {
		if has(req) && first.CompareAndSwap(false, true) {
			close(signed)
			<-release
		}
		return nil
	}
	b.st.onCommit = func(req contract.CommitRequest) error {
		if has(req) && second.CompareAndSwap(false, true) {
			close(release)
			if err := <-done; err != nil {
				t.Errorf("MacBook: %v", err)
			}
		}
		return nil
	}
	write(a, 2, "r2", "close")
	go func() {
		_, err := a.s.Flush(testCtx(t), testNS)
		done <- err
	}()
	select {
	case <-signed:
	case <-time.After(30 * time.Second):
		t.Fatal("MacBook sends nothing")
	}
	write(b, 3, "r3", "close")
	_, err := b.s.Flush(testCtx(t), testNS)
	t.Logf("Studio sends: %v, and met MacBook's: %v", err, second.Load())
	look := func(when string) {
		var held error
		began, left := false, ""
		for range 8 {
			b.apply()
			e := b.s.engine(testNS)
			_ = e.call(testCtx(t), func(context.Context) error {
				left = ""
				for p := range e.refetch {
					left += " " + p
				}
				return nil
			})
			if _, held = b.s.Hold(testCtx(t), testNS, "p", 0, func() { began = true }); began {
				break
			}
		}
		k, _ := b.s.engine(testNS).stamps.at(walOf(db))
		t.Logf("%s: %q, asks again for:%s, begins %v (%v), K of the -wal %+v, state %s", when, b.names("p"), left, began, held, k, b.s.Status()[0].State)
		if left != "" || !began {
			t.Errorf("%s: no rest: asks for%s, a command begins: %v (%v)", when, left, began, held)
		}
		asked := func() int { b.st.mu.Lock(); defer b.st.mu.Unlock(); return b.st.indexes }
		was := asked()
		time.Sleep(2 * time.Second) // nobody does anything
		if n := asked() - was; n > 5 {
			t.Errorf("%s: at rest it asked the hub %d times in 2 s", when, n)
		}
		for _, x := range lookAt(h, b) {
			t.Logf("%s %s %v", filepath.Base(x.At), x.OK, x.Txns)
		}
	}
	look("after both closed it")
	b.stop()
	b.start()
	look("after a new start")
}
