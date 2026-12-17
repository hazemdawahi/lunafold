package sync

import (
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A process that dies between writing a temp file and renaming it (power loss mid-download) leaves
// the temp behind; the next process's scan removes it. A temp newer than this syncer is not an
// earlier process's and stays.
func TestScanRemovesTempFilesOfAnEarlierProcess(t *testing.T) {
	c := newCluster(t)
	stale := []string{".lunafold-tmp-00000000000000aa", "sub/.lunafold-tmp-00000000000000bb"}
	d := c.device("laptop", contract.DeviceLaptop, withFiles(map[string]string{"keep.txt": "k", stale[0]: "partial", stale[1]: "partial"}))
	for _, p := range stale {
		if d.exists(p) {
			t.Fatalf("%s left by an earlier process is still there after the first scan", p)
		}
	}
	d.mustRead("keep.txt", "k")
	d.write("sub/.lunafold-tmp-00000000000000cc", "in flight")
	d.rescan()
	if !d.exists("sub/.lunafold-tmp-00000000000000cc") {
		t.Fatal("a temp file newer than this syncer was removed")
	}
	d.flush()
	if got := c.remotePaths(""); slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, tmpPrefix) }) || !slices.Contains(got, "keep.txt") {
		t.Fatalf("remote paths %v", got)
	}
}
