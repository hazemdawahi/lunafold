package disk

import (
	"os"
	"testing"
)

// volume is a folder on another file system than the tests' own: the one that every Linux has in its memory.
func volume(t *testing.T, _, _ string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/dev/shm", "lunafold-test-")
	if err != nil {
		t.Skipf("no second file system here: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	there, err := lstat(dir)
	must(t, err)
	if here, err := lstat(t.TempDir()); err != nil || here.Dev == there.Dev {
		t.Skipf("the tests' own folder is there too: %v", err)
	}
	return dir
}
