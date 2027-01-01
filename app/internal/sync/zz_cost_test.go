package sync

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What one look costs.
func TestAttackCost(t *testing.T) {
	needsGit(t)
	c := newCluster(t)
	c.ownList()
	d := c.device("Alpha", contract.DeviceLaptop)
	gone := c.device("Old", contract.DeviceLaptop)
	gone.stop()
	d.write("proj/a.txt", "one\n")
	d.gitIn("proj", "init", "-q", "-b", "main")
	d.commitIn("proj", "one")
	d.flush()
	c.signs.takeOff(d.id, gone.id)
	d.signsNow(t)
	d.inEngine(func(e *engine) {
		out := newScanOut(true)
		for i := range 200_000 {
			p := fmt.Sprintf("src/%d/file-%d.txt", i%500, i)
			if i%4 == 0 {
				p = fmt.Sprintf("proj/.git/objects/%02x/%038x", i%256, i)
			}
			st := localStat{Kind: kindFile, Ino: uint64(i + 1), Size: 9}
			r := &record{Local: st}
			r.Version, r.Kind, r.Writer = int64(i+1), contract.EntryFile, e.deviceID()
			e.recs[p] = r
			out.items[p] = &localItem{path: p, name: p, st: st}
		}
		took := func(what string) {
			for range 3 {
				at := time.Now()
				e.objectsOfWhoLeft(out)
				t.Logf("COST %s: %v", what, time.Since(at).Round(100*time.Microsecond))
			}
		}
		took("200,000 records, a machine was removed here, nothing to do")
		if err := e.stamps.setWork(keyAgain, nil); err != nil {
			t.Error(err)
		}
		took("200,000 records, nobody ever left, nothing of git goes")
		at := time.Now()
		e.usedAgain(out)
		t.Logf("COST usedAgain beside it: %v", time.Since(at).Round(100*time.Microsecond))
		out.items["proj/.git/refs/heads/main"] = &localItem{path: "proj/.git/refs/heads/main", st: localStat{Kind: kindFile, Ino: 999_999_999}}
		took("200,000 records, nobody ever left, a branch goes")
		clear(out.items)
		for p := range e.recs {
			delete(e.recs, p)
		}
		const many = 30_000
		for i := range many {
			p := fmt.Sprintf("proj/.git/objects/%02x/%038x", i%256, i)
			if i < 256 {
				_ = os.MkdirAll(d.abs(p[:len("proj/.git/objects/00")]), 0o755)
			}
			if err := os.WriteFile(d.abs(p), fmt.Appendf(nil, "an object of some bytes %0300d", i), 0o444); err != nil {
				t.Error(err)
				return
			}
			r := &record{Local: localStat{Kind: kindFile, Ino: uint64(i + 1), Size: 300}}
			r.Version, r.Kind, r.Writer = int64(i+1), contract.EntryFile, "dev_gone"
			e.recs[p] = r
		}
		out.items["proj/.git/refs/heads/main"] = &localItem{path: "proj/.git/refs/heads/main", st: localStat{Kind: kindFile, Ino: 999_999_999}}
		at = time.Now()
		e.objectsOfWhoLeft(out)
		t.Logf("COST 30,000 loose objects of the one that left: %v, items %d", time.Since(at).Round(time.Millisecond), len(out.items))
		clear(e.recs)
		clear(e.onTop)
		p := "proj/.git/objects/pack/pack-" + strings.Repeat("a", 40) + ".pack"
		_ = os.MkdirAll(d.abs("proj/.git/objects/pack"), 0o755)
		f, err := os.Create(d.abs(p))
		if err == nil {
			err = f.Truncate(1 << 30)
			_ = f.Close()
		}
		if err != nil {
			t.Error(err)
			return
		}
		r := &record{Local: localStat{Kind: kindFile, Ino: 7, Size: 1 << 30}}
		r.Version, r.Kind, r.Writer = 7, contract.EntryFile, "dev_gone"
		e.recs[p] = r
		at = time.Now()
		e.objectsOfWhoLeft(out)
		t.Logf("COST one pack of 1 GB: %v, items %d", time.Since(at).Round(time.Millisecond), len(out.items))
		_ = os.Remove(d.abs(p))
		clear(e.recs)
		clear(out.items)
	})
}
