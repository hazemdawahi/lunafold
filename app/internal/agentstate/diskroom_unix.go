//go:build unix

package agentstate

import "golang.org/x/sys/unix"

// diskRoom is the free and the whole space of the disk of dir (a variable so that tests can shrink it).
var diskRoom = func(dir string) (free, whole int64, err error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		return 0, 0, err
	}
	return int64(fs.Bavail) * int64(fs.Bsize), int64(fs.Blocks) * int64(fs.Bsize), nil
}
