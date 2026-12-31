package sync

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// BenchmarkScan100k measures a full rescan of a synced space of 100,000 files in 400 directories
// when nothing changed: the cost of every fullRescanIntervalS round (walk, lstat, compare with the
// records, pull). The first sync of the tree (scan, hash, upload, commit) is reported once as
// initial-s.
//
//	go test -run '^$' -bench Scan100k -benchtime 5x ./internal/sync/
func BenchmarkScan100k(b *testing.B) {
	const dirs, perDir = 400, 250
	c := newCluster(b)
	d := c.device("Bench", contract.DeviceLaptop)
	for i := 0; i < dirs; i++ {
		dir := filepath.Join(d.root, fmt.Sprintf("d%03d", i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			b.Fatal(err)
		}
		for j := 0; j < perDir; j++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.txt", j)), []byte(fmt.Sprintf("file %d/%d\n", i, j)), 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}
	start := time.Now()
	d.flush()
	initial := time.Since(start)
	if n := len(c.remotePaths("")); n != dirs*perDir+dirs {
		b.Fatalf("%d remote entries after the first sync", n)
	}
	sent := len(d.st.requests())
	b.ReportAllocs()
	for b.Loop() {
		d.rescan()
	}
	if n := len(d.st.requests()); n != sent {
		b.Fatalf("an unchanged tree sent %d commits", n-sent)
	}
	b.ReportMetric(initial.Seconds(), "initial-s")
	b.ReportMetric(float64(dirs*perDir), "files")
}
