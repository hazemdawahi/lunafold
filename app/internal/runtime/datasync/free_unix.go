//go:build !windows

package datasync

import "golang.org/x/sys/unix"

// Free adds up the free bytes of the disks that these folders are on, for Options.Free.
func Free(dirs ...string) (sum int64) {
	for _, dir := range dirs {
		var fs unix.Statfs_t
		if unix.Statfs(dir, &fs) == nil {
			sum += int64(fs.Bavail) * int64(fs.Bsize)
		}
	}
	return sum
}
