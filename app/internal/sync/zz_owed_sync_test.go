package sync

import (
	"context"
	"testing"
	"time"
)

func TestZZOwed(t *testing.T) {
	flows := map[string][]string{
		"watch":       {"watch", "a", "edit", "sleep", "sleep", "sleep", "sleep", "rescan", "sleep", "rescan"},
		"watch-edit":  {"watch", "edit", "a", "sleep", "sleep", "sleep", "sleep", "rescan", "sleep", "rescan"},
		"watch-pause": {"watch", "pause", "edit", "sleep", "a", "sleep", "resume", "sleep", "sleep", "sleep", "sleep", "rescan", "sleep", "rescan"},
	}
	for name, steps := range flows {
		t.Run(name, func(t *testing.T) {
			_, a, b := syncedPair(t, map[string]string{"docs/a.txt": "a\n", "docs/b.txt": "b\n", "x.txt": "x"})
			do := map[string]func(){
				"a":      func() { a.remove("docs"); a.write("docs", "a file now"); a.flush() },
				"edit":   func() { b.write("docs/a.txt", "a\nof Beta\n") },
				"rescan": func() { t.Log(b.s.Rescan(testCtx(t), testNS)) },
				"flush":  func() { _, err := b.s.Flush(testCtx(t), testNS); t.Log(err) },
				"apply":  func() { _, err := b.s.Apply(testCtx(t), testNS); t.Log(err) },
				"pause":  func() { b.s.Pause(testNS, "manual", time.Time{}); _ = b.s.Rescan(testCtx(t), testNS) },
				"resume": func() { b.s.Resume(testNS) },
				"edit2":  func() { b.write("docs/b.txt", "b of Beta\n") },
				"watch": func() {
					b.cfg.watcher, b.cfg.debounce, b.cfg.rescan = true, 20*time.Millisecond, 700*time.Millisecond
					b.restart()
				},
				"sleep": func() { time.Sleep(2 * time.Second) },
			}
			t.Parallel()
			for i, s := range steps {
				do[s]()
				st := b.s.Status()[0]
				t.Logf("%d %s: state %s up %d err %v", i, s, st.State, st.PendingUploads, st.LastError)
				b.onEngine(func(_ context.Context, e *engine) error {
					for _, p := range []string{"docs", "docs/a.txt", "docs/b.txt"} {
						if e.recs[p] != nil {
							t.Logf("   rec %q %v v%d local %v", p, e.recs[p].Kind, e.recs[p].Version, e.recs[p].Local.Kind)
						}
					}
					t.Logf("   pending %d firsts %d urgent %v later %v dirty", len(e.pending), len(e.firsts), e.urgent, e.urgentLater)
					return nil
				})
				e := b.s.engine(testNS)
				e.mu.Lock()
				for p, o := range e.owed {
					t.Logf("   owed %q held %v first %v refused %v; left %v busy %v urgent %v later %v still %v", p, o.held, o.first, o.refused != nil, e.left[p], e.busy[p], e.urgent[p], e.urgentLater[p], e.stand.later[p])
				}
				e.mu.Unlock()
			}
		})
	}
}
