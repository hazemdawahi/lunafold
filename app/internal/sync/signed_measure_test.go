package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What signatures cost a whole space: 200,000 files on a computer that has them, and their first copy on another one. The hub of the
// tests is in the same program, so its time is in each number and what it holds is not. A disk with 2 GB free is needed:
//
//	LUNAFOLD_MEASURE=200000 go test -run TestMeasureASignedSpace -v -timeout 120m ./internal/sync/
func TestMeasureASignedSpace(t *testing.T) {
	n := 400
	if of, err := strconv.Atoi(os.Getenv("LUNAFOLD_MEASURE")); err == nil && of > 1 {
		n = of
	}
	for _, signed := range []bool{true, false} {
		t.Run(map[bool]string{true: "with signatures", false: "without"}[signed], func(t *testing.T) {
			if !signed {
				withoutBook(t, "what the signatures cost")
			}
			c := newCluster(t)
			heap := func() int64 {
				runtime.GC()
				runtime.GC()
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				return int64(m.HeapAlloc)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
			defer cancel()
			level := func(d *device, with func() (int64, error)) {
				t.Helper()
				if _, err := with(); err != nil {
					t.Fatal(d.name, err)
				}
			}
			timed := func(what string, do func()) {
				t.Helper()
				at := time.Now()
				do()
				t.Logf("%-46s %8v", what, time.Since(at).Round(time.Millisecond))
			}
			slow := func(cfg *deviceConfig) {
				cfg.before = func(d *device) {
					for i := range n {
						p := d.abs(fmt.Sprintf("work/project-%02d/src/folder-%03d/component-%06d.test.ts", i%40, i%700, i))
						if i < 40*700 {
							if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
								t.Fatal(err)
							}
						}
						if err := os.WriteFile(p, fmt.Appendf(nil, "text %d\n", i), 0o644); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			var a, b *device
			flush := func() (int64, error) { return a.s.Flush(ctx, testNS) }
			timed("all of it goes up", func() { a = c.device("Alpha", contract.DeviceLaptop, slow); level(a, flush) })
			was := heap()
			a.stop()
			t.Logf("%-46s %5d MB", "what the computer has in memory", (was-heap())>>20)
			timed("a restart, until it is level", func() { a.start(); level(a, flush) })
			timed("a full look at the folder", func() {
				if err := a.s.Rescan(ctx, testNS); err != nil {
					t.Fatal(err)
				}
			})
			timed("one file more", func() { a.write("work/one.txt", "one"); level(a, flush) })
			was = heap()
			timed("a first copy on a new computer", func() {
				b = c.device("Beta", contract.DeviceLaptop)
				level(b, func() (int64, error) { return b.s.Apply(ctx, testNS) })
			})
			t.Logf("%-46s %5d MB", "what that one has in memory", (heap()-was)>>20)
			b.mustRead("work/one.txt", "one")
			b.mustRead("work/project-00/src/folder-000/component-000000.test.ts", "text 0\n")
		})
	}
}
