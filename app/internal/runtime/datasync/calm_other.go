//go:build darwin && !cgo

package datasync

// calm does nothing in a program without cgo: macOS takes a thread's disk policy only through its C library.
func calm() (back func()) { return func() {} }
