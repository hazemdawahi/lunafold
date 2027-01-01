package sync

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A process that dies between writing a temp file and renaming it (power loss mid-download) leaves
// the temp behind; the next process's scan removes it. A temp newer than this syncer is not an
// earlier process's and stays.
func TestScanRemovesTempFilesOfAnEarlierProcess(t *testing.T) {
	c := newCluster(t)
	root, before := t.TempDir(), time.Now().Add(-time.Minute)
	stale := []string{".lunafold-tmp-00000000000000aa", "sub/.lunafold-tmp-00000000000000bb"}
	for _, p := range stale {
		p = filepath.Join(root, p)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte("partial"), 0o644), os.Chtimes(p, before, before)); err != nil {
			t.Fatal(err)
		}
	}
	d := c.device("laptop", contract.DeviceLaptop, withRoot(root), withFiles(map[string]string{"keep.txt": "k"}))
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

// A git command of the person takes a temp file into a commit or a stash while a pull writes it, and writes it out again later. So it is
// newer than this process, and no write of it. It goes with the first look at it after an hour, without a new start.
func TestScanRemovesATempFileThatGitBroughtBack(t *testing.T) {
	c := newCluster(t)
	clk := fakes.NewClock(time.Now())
	d := c.device("laptop", contract.DeviceLaptop, withClock(clk))
	const back = "sub/.lunafold-tmp-00000000000000dd"
	d.write(back, "a whole text")
	clk.Advance(contract.FullRescanIntervalS * time.Second / 2)
	d.rescan()
	if !d.exists(back) {
		t.Fatal("a temp file newer than this syncer was removed after half an hour")
	}
	clk.Advance(contract.FullRescanIntervalS * time.Second)
	d.rescan()
	if d.exists(back) {
		t.Fatal("a temp file that nobody writes any more is still there after an hour and a half")
	}
}
