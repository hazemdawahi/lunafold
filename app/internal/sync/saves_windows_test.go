package sync

import (
	"os"
	"path/filepath"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A program saves a file of 5 MiB ten times a second for two minutes, each time by putting a new one in its place, while the file
// sync works. Where git ignores it, in a folder and beside its script, the file sync opens it not once, neither to read it nor to see
// what it is. So no save fails for Lunafold's sake. The test says how many Windows refused, for the other files and for one in a folder
// without Lunafold too: a PC refuses one now and then by itself, 1 of 1,200 once in some 100,000 saves.
func TestWindowsSavesBesideTheFileSync(t *testing.T) {
	var opened gosync.Map // how often the file sync opened a file, by its name
	count := func(name string) {
		n, _ := opened.LoadOrStore(name, new(atomic.Int64))
		n.(*atomic.Int64).Add(1)
	}
	read, look := openEntry, openToStat
	openEntry = func(d dirHandle, name, rel string) (*os.File, localStat, error) {
		count(baseOf(rel))
		return read(d, name, rel)
	}
	openToStat = func(d dirHandle, name string) (localStat, error) {
		count(name[strings.LastIndexByte(name, '\\')+1:])
		return look(d, name)
	}
	t.Cleanup(func() { openEntry, openToStat = read, look })
	job := &commands{}
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop, onWindowsDisk(), func(cfg *deviceConfig) { cfg.watcher, cfg.data = true, job },
		withFiles(map[string]string{".gitignore": "runs/\n*.pt*\n", "app/train.py": "x", "other/train.py": "x"}))
	job.runs.Store(true)
	places := []struct{ what, file string }{
		{"where git ignores, while a command runs", filepath.Join(d.root, "app/runs/first.pt")},
		{"where git ignores, without a command", filepath.Join(d.root, "other/runs/last.pt")},
		{"beside its script, where git ignores the file alone", filepath.Join(d.root, "other/best.pt")},
		{"where git does not ignore, while a command runs", filepath.Join(d.root, "app/out/table.csv")},
		{"where git does not ignore, without a command", filepath.Join(d.root, "other/out/list.csv")},
		{"in a folder without Lunafold", filepath.Join(t.TempDir(), "alone.csv")},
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
	opens := func(file string) (n int64) { // the file, and the new one that takes its place
		for _, name := range []string{filepath.Base(file), filepath.Base(file) + ".tmp"} {
			if one, ok := opened.Load(name); ok {
				n += one.(*atomic.Int64).Load()
			}
		}
		return n
	}
	for i, p := range places {
		t.Logf("STATUS %s: %d of %d saves were refused, and Lunafold opened the file %d times", p.what, refused[i], all[i], opens(p.file))
	}
	for i, p := range places[:3] {
		if n := opens(p.file); n > 0 {
			t.Errorf("%s: Lunafold opened the file %d times, and %d saves were refused: a training would have died", p.what, n, refused[i])
		}
	}
	if opens(places[4].file) == 0 {
		t.Error("nothing was counted for a file that goes up")
	}
}
