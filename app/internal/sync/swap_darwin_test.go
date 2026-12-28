package sync_test

import "golang.org/x/sys/unix"

// swapNames gives each of two files the other's name in one step, and moveNew gives one a name that nothing has.
func swapNames(a, b string) error {
	return unix.RenameatxNp(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_SWAP)
}

func moveNew(from, to string) error {
	return unix.RenameatxNp(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_EXCL)
}
