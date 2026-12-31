package sync

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A git file that a power cut left without text holds nothing to lose. A folder that a scan leaves alone was not looked at.
func TestUnsentAfterAPowerCutAndALostRun(t *testing.T) {
	c := newCluster(t)
	a := c.device("Box", contract.DeviceMachine)
	a.write("repo/.git/HEAD", "ref: refs/heads/main\n")
	a.write("notes.md", "1")
	a.flush()
	a.write("repo/.git/HEAD", "")
	a.write("new/.git/HEAD", "")
	a.flush()
	a.wantUnsent("")

	e := a.s.engine(testNS)
	out := newScanOut(true)
	out.alone = []string{"work"}
	e.mu.Lock()
	e.looked = false
	e.mu.Unlock()
	if e.noteUnsent(out, nil); e.looked {
		t.Error("a scan that left a folder alone counts as a look at everything")
	}
}
