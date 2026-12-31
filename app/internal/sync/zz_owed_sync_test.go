package sync

import (
	"context"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestZZOwed(t *testing.T) {
	_, a, b := syncedPair(t, map[string]string{"docs/a.txt": "a\n", "docs/b.txt": "b\n", "x.txt": "x"})
	say := func(when string) {
		t.Helper()
		st := b.s.Status()[0]
		t.Logf("%s: state %s up %d err %v", when, st.State, st.PendingUploads, st.LastError)
		b.onEngine(func(_ context.Context, e *engine) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			for p, o := range e.owed {
				t.Logf("   owed %q held %v first %v refused %+v; rec %+v; left %v busy %v urgent %v later %v still %v", p, o.held, o.first, o.refused, e.recs[p], e.left[p], e.busy[p], e.urgent[p], e.urgentLater[p], e.stand.later[p])
			}
			for _, c := range e.pending {
				t.Logf("   pending %+v", c)
			}
			for k, w := range e.firsts {
				t.Logf("   first %+v %+v", k, w)
			}
			for p, r := range e.recs {
				t.Logf("   rec %q %+v", p, *r)
			}
			return nil
		})
	}
	a.remove("docs")
	a.write("docs", "a file now")
	a.flush()
	b.write("docs/a.txt", "a\nof Beta\n")
	b.flush()
	say("flushed")
	b.rescan()
	say("looked")
	b.apply()
	say("applied")
	b.rescan()
	say("a full look")
	b.flush()
	say("flushed again")
	_ = contract.OpPut
}
