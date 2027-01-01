package tools

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var unbiased = windows.NewLazySystemDLL("kernel32.dll").NewProc("QueryUnbiasedInterruptTime")

// Awake is how long this computer has been awake since it was started. Go's own clock goes on while Windows sleeps, and this one does
// not (https://learn.microsoft.com/windows/win32/api/realtimeapiset/nf-realtimeapiset-queryunbiasedinterrupttime).
func Awake() time.Duration {
	var t uint64 // in steps of 100 ns
	_, _, _ = unbiased.Call(uintptr(unsafe.Pointer(&t)))
	return time.Duration(t) * 100
}
