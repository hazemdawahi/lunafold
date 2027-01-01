package sync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// zzSeeds reads "4x200,5000-5149x4".
func zzSeeds() (out []int64) {
	for _, part := range strings.Split(os.Getenv("ZZ_STORIES"), ",") {
		var a, b int64
		n := 1
		if c, err := fmt.Sscanf(part, "%d-%dx%d", &a, &b, &n); c < 2 || err != nil {
			fmt.Sscanf(part, "%dx%d", &a, &n)
			b = a
		}
		for range n {
			for s := a; s <= b; s++ {
				out = append(out, s)
			}
		}
	}
	return out
}

var errZZ = errors.New("the hub is away")

// zzHub: the hook before the second try, and a hub that is away for some calls after it.
type zzHub struct {
	secondTry
	commits int // so many calls fail after the hook ran
}

func (s *zzHub) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	ran := s.before == nil
	if ran && s.commits > 0 {
		s.commits--
		return contract.CommitResult{}, errZZ
	}
	return s.secondTry.Commit(ctx, ns, req)
}

type zzWorld struct {
	c       *cluster
	a, b, g *device
	hub     *zzHub
	old     *fakes.Storage
	want    map[string]string // text -> what it is
}

func (w *zzWorld) over(rows, more string) {
	delete(w.want, dbText(rows))
	delete(w.want, walText(rows, more))
}

func TestZZTwoTries(t *testing.T) {
	for name, v := range map[string]struct {
		gWal   string
		gFirst bool             // Gamma wrote its pair before the hub went back, and was off
		mid    func(w *zzWorld) // together with the pair of Gamma
		then   func(w *zzWorld) // after the first round of Alpha
	}{
		"plain":                   {gWal: "6"},
		"Gamma has no -wal":       {},
		"restart after the round": {gWal: "6", then: func(w *zzWorld) { w.a.on(w.c.base) }},
		"away, then a restart":    {gWal: "6", mid: func(w *zzWorld) { w.hub.commits = 1000 }, then: func(w *zzWorld) { w.hub.commits = 0; w.a.on(w.c.base) }},
		"away for some calls":     {gWal: "6", mid: func(w *zzWorld) { w.hub.commits = 1 }},
		"the hub goes back again": {gWal: "6", then: func(w *zzWorld) { w.c.base = w.old.Copy(); w.a.reconnects(w.c.base); w.g.reconnects(w.c.base) }},
		"back again and off":      {gWal: "6", then: func(w *zzWorld) { w.c.base = w.old.Copy(); w.a.on(w.c.base); w.g.reconnects(w.c.base) }},
		"Alpha writes in between": {gWal: "6", mid: func(w *zzWorld) {
			w.a.putDB(shopDB, "7", "8")
			w.want[dbText("7")], w.want[walText("7", "8")] = "Alpha 7", "Alpha 8"
			delete(w.want, dbText("3"))
		}},
		"Alpha gets a -wal": {gWal: "6", mid: func(w *zzWorld) { w.a.write(shopWal, walText("3", "9")); w.want[walText("3", "9")] = "Alpha 9" }},
		"Alpha writes afterwards": {gWal: "6", then: func(w *zzWorld) {
			w.a.putDB(shopDB, "7", "8")
			w.want[dbText("7")], w.want[walText("7", "8")] = "Alpha 7", "Alpha 8"
			w.over("5", "6")
		}},
		"Gamma writes on": {gWal: "6", then: func(w *zzWorld) {
			w.g.putDB(shopDB, "7", "8")
			w.want[dbText("7")], w.want[walText("7", "8")] = "Gamma 7", "Gamma 8"
			w.over("5", "6")
		}},
		"Gamma closes it":          {gWal: "6", then: func(w *zzWorld) { w.g.putDB(shopDB, "56", ""); w.want[dbText("56")] = "Gamma 56"; w.over("5", "6") }},
		"Alpha deletes it between": {gWal: "6", mid: func(w *zzWorld) { w.a.remove(shopWal); w.a.remove(shopDB); delete(w.want, dbText("3")) }},
		"Alpha deletes it after": {gWal: "6", then: func(w *zzWorld) {
			w.a.remove(shopWal)
			w.a.remove(shopDB)
			delete(w.want, dbText("3"))
			delete(w.want, dbText("5"))
			delete(w.want, walText("5", "6"))
		}},
		"Gamma deletes it after": {gWal: "6", then: func(w *zzWorld) {
			w.g.remove(shopWal)
			w.g.remove(shopDB)
			delete(w.want, dbText("5"))
			delete(w.want, walText("5", "6"))
		}},
		"Beta writes too": {gWal: "6", then: func(w *zzWorld) {
			w.b.putDB(shopDB, "11", "12")
			w.want[dbText("11")], w.want[walText("11", "12")] = "Beta 11", "Beta 12"
		}},
	} {
		for _, off := range []bool{false, true} {
			for _, by := range []int{-1, 1} {
				t.Run(fmt.Sprintf("%s, Alpha was off %v, Gamma %d year", name, off, by), func(t *testing.T) {
					c := newCluster(t)
					hub := &zzHub{}
					w := &zzWorld{c: c, hub: hub, want: map[string]string{dbText("3"): "Alpha 3", dbText("5"): "Gamma 5"}}
					if v.gWal != "" {
						w.want[walText("5", v.gWal)] = "Gamma's rows"
					}
					w.a = c.device("Alpha", contract.DeviceLaptop, func(cfg *deviceConfig) {
						cfg.storage = func(_ *device, s contract.Storage) contract.Storage { hub.Storage = s; return hub }
					})
					w.b = c.device("Beta", contract.DeviceLaptop)
					w.g = c.device("Gamma", contract.DeviceLaptop, withClock(skewed{contract.SystemClock, aYear * time.Duration(by)}))
					a, b, g := w.a, w.b, w.g
					w.old = c.base.Copy()
					b.stop()
					g.stop()
					a.putDB(shopDB, "1", "2")
					a.flush()
					if off {
						a.stop()
					}
					a.putDB(shopDB, "3", "")
					g.putDB(shopDB, "5", v.gWal)
					c.base = w.old.Copy()
					came := false
					hub.before = func() {
						g.on(c.base)
						g.flush()
						if came = c.nowAt(shopDB).entry != nil; v.mid != nil {
							v.mid(w)
						}
					}
					if off {
						a.on(c.base)
					} else {
						a.reconnects(c.base)
					}
					_, err := a.s.Flush(testCtx(t), testNS)
					if !came {
						t.Fatal("the pair of Gamma did not come in between", err)
					}
					if v.then != nil {
						v.then(w)
					}
					for range 3 {
						_, _ = a.s.Flush(testCtx(t), testNS)
					}
					b.on(c.base)
					c.round(a, b, g)
					c.round(a, b, g)
					var trees []string
					all := map[string]bool{}
					for _, d := range []*device{a, b, g} {
						tree := map[string]string{}
						for _, p := range append(d.conflictCopies("shop", "app.db"), "app.db", "app.db-wal") {
							for _, q := range []string{p, p + "-wal"} {
								if text, ok := d.read("shop/" + q); ok && text != "" {
									tree[q], all[text] = text, true
								}
							}
						}
						for text := range d.keptTexts() {
							all[text] = true
						}
						trees = append(trees, fmt.Sprint(shortTree(tree)))
						if h := d.halves(); len(h) > 0 {
							t.Errorf("STUCK: %s waits for %v", d.name, h)
						}
						d.noMixture()
					}
					if slices.Sort(trees); len(slices.Compact(trees)) > 1 {
						t.Errorf("DIFFERENT")
					}
					for _, text := range slices.Sorted(maps.Keys(w.want)) {
						if !all[text] {
							t.Errorf("LOST: %s", w.want[text])
						}
					}
					if t.Failed() {
						t.Log(c.hubPair())
						for _, d := range []*device{a, b, g} {
							t.Log(d.dbSays())
						}
					}
				})
			}
		}
	}
}
