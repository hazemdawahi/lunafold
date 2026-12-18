//go:build darwin

package sync

import (
	"context"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A mount whose pathconf hangs (a network volume whose server is gone) does not block the round
// that finds it: it counts as folding while it does not answer, and its answer is kept once given.
func TestMountFoldDoesNotBlock(t *testing.T) {
	release := make(chan struct{})
	asked := 0
	askMount = func(string) (bool, bool) { asked++; <-release; return false, true }
	t.Cleanup(func() { askMount = volumeFolds })
	key := mountKey{on: "/Volumes/gone", fsid: unix.Fsid{Val: [2]int32{-7, int32(time.Now().UnixNano())}}}
	t.Cleanup(func() { mountFolds.Delete(key) })
	got := make(chan bool, 1)
	go func() { got <- mountFold(key) }()
	select {
	case f := <-got:
		if !f {
			t.Fatal("a mount that has not answered counts as not folding")
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("mountFold waited on the mount's pathconf")
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for mountFold(key) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if mountFold(key) {
		t.Fatal("the mount's answer (does not fold) was not kept")
	}
	if asked != 1 {
		t.Fatalf("the mount was asked %d times, want once", asked)
	}
}

// A volume mounted in a folder the rules ignore (node_modules) is not asked whether it folds.
func TestCheckVolumesSkipsIgnored(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	e := l.s.engine(testNS)
	var ignored, sub, nested bool
	if err := e.call(testCtx(t), func(context.Context) error {
		asked := map[string]bool{}
		e.volumes = func(string) []volume {
			return []volume{
				{dir: "node_modules/disk", kind: "hfs", probe: func() bool { asked["node_modules/disk"] = true; return true }},
				{dir: "sub", kind: "apfs", probe: func() bool { asked["sub"] = true; return false }},
			}
		}
		e.checkVolumes()
		ignored, sub, nested = asked["node_modules/disk"], asked["sub"], e.nestedFold
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if nested {
		t.Error("a volume in an ignored folder widened the fold")
	}
	if ignored || !sub {
		t.Fatalf("asked the ignored volume %v and sub %v, want only sub", ignored, sub)
	}
}
