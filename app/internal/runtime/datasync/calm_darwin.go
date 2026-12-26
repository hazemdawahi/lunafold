//go:build darwin && cgo

package datasync

/*
#include <sys/resource.h>
*/
import "C"

import "runtime"

// calm lets the disk serve every other program first while the goroutine reads, until back is called. The processor stays as it is:
// a thread that hardly gets any would hold up the whole program.
func calm() (back func()) {
	runtime.LockOSThread()
	was := C.getiopolicy_np(C.IOPOL_TYPE_DISK, C.IOPOL_SCOPE_THREAD)
	if was < 0 {
		return runtime.UnlockOSThread
	}
	C.setiopolicy_np(C.IOPOL_TYPE_DISK, C.IOPOL_SCOPE_THREAD, C.IOPOL_UTILITY)
	return func() {
		C.setiopolicy_np(C.IOPOL_TYPE_DISK, C.IOPOL_SCOPE_THREAD, was)
		runtime.UnlockOSThread()
	}
}
