//go:build !darwin

package sync

// spelledSo is for the disks of a Mac (name_darwin.go); elsewhere the folders are read (diskName).
func (l *localFS) spelledSo(string) bool { return false }
