package sync

import (
	"errors"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var replaceFileW = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")

// replaceFile puts fresh in the place of doc and keeps what was there as old: ReplaceFile, which Excel and Word call.
func replaceFile(doc, fresh, old string) error {
	var names [3]*uint16
	for i, p := range []string{doc, fresh, old} {
		name, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return err
		}
		names[i] = name
	}
	const ignoreMergeErrors = 2
	ok, _, err := replaceFileW.Call(uintptr(unsafe.Pointer(names[0])), uintptr(unsafe.Pointer(names[1])), uintptr(unsafe.Pointer(names[2])), ignoreMergeErrors, 0, 0)
	if ok != 0 {
		return nil
	}
	const movedAside = windows.Errno(1177) // ERROR_UNABLE_TO_MOVE_REPLACEMENT_2: the old one is under its other name, and nothing took its place
	if errors.Is(err, movedAside) {
		return tryAgain(func() error { return os.Rename(fresh, doc) })
	}
	return err
}

// freeOn is the free room of the disk that dir is on.
func freeOn(t *testing.T, dir string) (free uint64) {
	name, err := windows.UTF16PtrFromString(dir)
	if err == nil {
		err = windows.GetDiskFreeSpaceEx(name, &free, nil, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return free
}
