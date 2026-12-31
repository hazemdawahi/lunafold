package sync

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestZZOwed(t *testing.T) {
	for _, watch := range []bool{false, true} {
		t.Run(fmt.Sprint(watch), func(t *testing.T) { zzOwed(t, watch) })
	}
}

func zzOwed(t *testing.T, watch bool) {
	_, a, b := syncedPair(t, map[string]string{"docs/a.txt": "0\n", "docs/b.txt": "0\n"})
	if watch {
		b.cfg.watcher, b.cfg.debounce = true, 20*time.Millisecond
		b.restart()
	}
	theirs := func() {
		a.remove("docs")
		a.write("docs", "a file now\n")
		a.flush()
	}
	b.st.mu.Lock()
	b.st.onCommit = func(contract.CommitRequest) error {
		if f := theirs; f != nil {
			theirs = nil
			f()
		}
		return nil
	}
	b.st.mu.Unlock()
	b.write("docs/a.txt", "of b\n")
	say := func(when string) {
		t.Helper()
		st := b.s.Status()[0]
		t.Logf("%s: state %s up %d err %v", when, st.State, st.PendingUploads, st.LastError)
		b.onEngine(func(_ context.Context, e *engine) error {
			for p, r := range e.recs {
				t.Logf("   rec %q %v v%d local %v", p, r.Kind, r.Version, r.Local.Kind)
			}
			e.mu.Lock()
			defer e.mu.Unlock()
			for p, o := range e.owed {
				t.Logf("   owed %q held %v first %v refused %v; left %v busy %v urgent %v later %v still %v firsts %d pending %d unread %v", p, o.held, o.first, o.refused != nil, e.left[p], e.busy[p], e.urgent[p], e.urgentLater[p], e.stand.later[p], len(e.firsts), len(e.pending), e.unreadOwed)
			}
			return nil
		})
	}
	if !watch {
		b.flush()
	}
	say("flushed")
	for range 4 {
		time.Sleep(3 * time.Second)
		say("3 s later")
	}
	b.rescan()
	say("a full look")
	time.Sleep(3 * time.Second)
	say("3 s later")
	b.rescan()
	say("a full look")
}
