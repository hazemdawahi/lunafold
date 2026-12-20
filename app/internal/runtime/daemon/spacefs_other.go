//go:build !linux

package daemon

// spaceRefusal refuses no folder on macOS: the mount rule of D-190 is Linux's.
func spaceRefusal(string) string { return "" }
