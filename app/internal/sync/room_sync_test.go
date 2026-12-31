package sync

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// What a server counts against its free room (whole-folder.md §3, D-1666).

func filesOf(d *device, dir string, n, size int) {
	for i := range n {
		d.write(fmt.Sprintf("%s/f%02d.txt", dir, i), strings.Repeat(string(rune('a'+i)), size))
	}
}

// The first copy is cut after six of ten files. Their bytes are gone from the free room by then, and the rest fits.
func TestACutFirstCopyFindsItsRoom(t *testing.T) {
	c := newCluster(t)
	mac := c.device("Mac", contract.DeviceLaptop)
	filesOf(mac, "p", 10, 1000)
	mac.flush()
	var box *device
	onBlob := func(fn func(string) error) {
		box.st.mu.Lock()
		defer box.st.mu.Unlock()
		box.st.onGetBlob = fn
	}
	var got atomic.Int32
	var cut gosync.Once
	old := diskFree
	diskFree = func(l *localFS) (int64, error) { // a server asks right before the first file comes
		if box == nil || l.configured != box.root {
			return 1 << 40, nil
		}
		cut.Do(func() {
			onBlob(func(string) error {
				if got.Add(1) > 6 {
					return contract.NewError(contract.CodeUnavailable, "the line is cut")
				}
				return nil
			})
		})
		free := int64(10000*100/contract.MachineSpaceMaxPercent + 1000)
		_ = filepath.WalkDir(box.root, func(_ string, en fs.DirEntry, err error) error {
			if err == nil && en.Type().IsRegular() {
				if st, err := en.Info(); err == nil {
					free -= st.Size()
				}
			}
			return nil
		})
		return free, nil
	}
	t.Cleanup(func() { diskFree = old })
	c.device("Box", contract.DeviceMachine, withBefore(func(d *device) { box = d }))
	if n := len(box.names("p")); n == 0 || n == 10 {
		t.Fatalf("%d of 10 files came before the cut", n)
	}
	box.stop()
	onBlob(nil)
	box.start()
	if _, err := box.s.Apply(testCtx(t), testNS); err != nil {
		t.Error(err)
	}
	if n := len(box.names("p")); n != 10 {
		t.Errorf("the server has %d of 10 files, with room for all: %+v", n, box.s.Status()[0].LastError)
	}
}

// A big project is private on the Mac and still in the hub: it never comes, so it takes no room.
func TestAPrivateProjectTakesNoRoom(t *testing.T) {
	c := newCluster(t)
	mac := c.device("Mac", contract.DeviceLaptop, withKeeping())
	filesOf(mac, "big", 20, 1000)
	mac.write("p/a.txt", "a")
	mac.flush()
	old := diskFree
	diskFree = func(*localFS) (int64, error) { return 10000, nil }
	t.Cleanup(func() { diskFree = old })
	box := c.device("Box", contract.DeviceMachine, withKeeping(), withBefore(func(d *device) {
		d.entry(keephere.Folder{Path: "big", HubPath: "big", State: contract.KeepKept, By: &keephere.Holder{DeviceID: "dev_mac", Name: "Mac"}})
	}))
	if _, err := box.s.Apply(testCtx(t), testNS); err != nil || !box.exists("p/a.txt") || box.exists("big") {
		t.Errorf("p is here: %v, big is here: %v, %v", box.exists("p/a.txt"), box.exists("big"), err)
	}
}
