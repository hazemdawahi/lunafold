package agentstate

import "golang.org/x/sys/windows"

// diskRoom is the free and the whole space of the disk of dir (a variable so that tests can shrink it).
var diskRoom = func(dir string) (free, whole int64, err error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, err
	}
	var mine, all uint64
	if err := windows.GetDiskFreeSpaceEx(p, &mine, &all, nil); err != nil {
		return 0, 0, err
	}
	return int64(mine), int64(all), nil
}
