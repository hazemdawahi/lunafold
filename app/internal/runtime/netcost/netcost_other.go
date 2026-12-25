//go:build !linux && !(darwin && cgo)

package netcost

// follow: this build cannot ask the system.
func follow() bool { return false }
