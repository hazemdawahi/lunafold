//go:build !windows

package sync

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// replaceFile puts fresh in the place of doc and keeps what was there as old, as the Mac does it for its programs: the two change
// their names with each other in one step, so that doc is there all the time.
func replaceFile(doc, fresh, old string) error {
	if err := exchange(fresh, doc); err != nil {
		return err
	}
	return os.Rename(fresh, old)
}

// freeOn is the free room of the disk that dir is on.
func freeOn(t *testing.T, dir string) uint64 {
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		t.Fatal(err)
	}
	return fs.Bavail * uint64(fs.Bsize)
}
