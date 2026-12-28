package datasync

import "golang.org/x/sys/windows"

// Free adds up the free bytes of the disks that these folders are on, for Options.Free.
func Free(dirs ...string) (sum int64) {
	for _, dir := range dirs {
		var free uint64
		if p, err := windows.UTF16PtrFromString(dir); err == nil && windows.GetDiskFreeSpaceEx(p, &free, nil, nil) == nil {
			sum += int64(free)
		}
	}
	return sum
}
