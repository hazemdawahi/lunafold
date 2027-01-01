package sync

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// oldFill is fillUp as it was: it ends with the first look that says "less than leave".
func oldFill(t *testing.T, dir string, leave uint64) {
	var st unix.Statfs_t
	f, err := os.Create(filepath.Join(dir, "filler"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	block := make([]byte, 64<<10)
	for range (1 << 30) / len(block) {
		if err := unix.Statfs(dir, &st); err != nil {
			t.Fatal(err)
		}
		if st.Bavail*uint64(st.Bsize) < leave {
			break
		}
		if _, err := f.Write(block); err != nil {
			break
		}
	}
	_ = f.Sync()
}

func zzRoom(dir string) int64 {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize) >> 10
}

func TestZZFull(t *testing.T) {
	disk := newMacDisk(t)
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/a.txt": "one", "work/b.txt": "b"}))
	a.flush()
	mine := strings.Repeat("0123456789abcdef", 256<<10)
	m := c.device("Box", contract.DeviceMachine, withBefore(func(d *device) {
		on := filepath.Join(disk.on, "kept")
		if err := errors.Join(os.Mkdir(on, 0o755), os.MkdirAll(d.stateDir, 0o755), os.Symlink(on, filepath.Join(d.stateDir, "kept"))); err != nil {
			t.Fatal(err)
		}
	}))
	m.apply()
	hidden := c.base.Copy()
	a.on(hidden)
	m.write("work/a.txt", mine)
	m.flush()
	for _, s := range []string{"first", "second"} {
		a.write("work/a.txt", s)
		a.flush()
	}
	brings(t, hidden, c.base, "work/a.txt")
	oldFill(t, disk.on, 1<<20)
	filled := zzRoom(disk.on)
	var most, stop atomic.Int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		for stop.Load() == 0 {
			most.Store(max(most.Load(), zzRoom(disk.on)))
			time.Sleep(5 * time.Millisecond)
		}
	}()
	c.commitAs("dev_alpha", "Alpha", c.fileChange("work/b.txt", "b2", contract.BaseAny()))
	_, _ = m.s.Apply(testCtx(t), testNS)
	stop.Store(1)
	<-done
	got, _ := m.read("work/a.txt")
	kept := m.keptIn()[mine]
	word := "waits"
	if got != mine {
		word = "landed"
		if kept == 0 {
			word = "LOST"
		}
	}
	t.Logf("ZZ %s, kept %d; KB of room: after the fill %d, the most while it landed %d, after it %d", word, kept, filled, most.Load(), zzRoom(disk.on))
}
