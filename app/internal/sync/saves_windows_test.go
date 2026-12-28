package sync

import (
	"os"
	"path/filepath"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A program saves a file of 5 MiB ten times a second for two minutes, each time by putting a new one in its place, while the file
// sync works. Where git ignores it, in a folder and beside its script, Windows refuses no save. In the others the test says how many
// it refused.
func TestWindowsSavesBesideTheFileSync(t *testing.T) {
	job := &commands{}
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop, onWindowsDisk(), func(cfg *deviceConfig) { cfg.watcher, cfg.data = true, job },
		withFiles(map[string]string{".gitignore": "runs/\n*.pt*\n", "app/train.py": "x", "other/train.py": "x"}))
	job.runs.Store(true)
	places := []struct{ what, file string }{
		{"where git ignores, while a command runs", filepath.Join(d.root, "app/runs/last.pt")},
		{"where git ignores, without a command", filepath.Join(d.root, "other/runs/last.pt")},
		{"beside its script, where git ignores the file alone", filepath.Join(d.root, "other/best.pt")},
		{"where git does not ignore, while a command runs", filepath.Join(d.root, "app/out/table.csv")},
		{"where git does not ignore, without a command", filepath.Join(d.root, "other/out/table.csv")},
		{"in a folder without Lunafold", filepath.Join(t.TempDir(), "table.csv")},
	}
	all, refused := make([]int, len(places)), make([]int, len(places))
	var programs gosync.WaitGroup
	for i, p := range places {
		programs.Go(func() {
			b := make([]byte, 5<<20)
			if err := os.MkdirAll(filepath.Dir(p.file), 0o755); err != nil {
				t.Error(err)
				return
			}
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); <-tick.C {
				b[all[i]%len(b)]++
				if err := os.WriteFile(p.file+".tmp", b, 0o644); err != nil {
					t.Errorf("%s: %v", p.what, err)
					return
				}
				if all[i]++; os.Rename(p.file+".tmp", p.file) != nil {
					refused[i]++
				}
			}
		})
	}
	programs.Wait()
	for i, p := range places {
		t.Logf("STATUS %s: %d of %d saves were refused", p.what, refused[i], all[i])
	}
	if refused[0]+refused[1]+refused[2] > 0 && refused[5] == 0 {
		t.Error("a training would have died where git ignores")
	}
}
