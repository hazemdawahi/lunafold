package keepawake

import (
	"context"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGetSystemPowerStatus = kernel32.NewProc("GetSystemPowerStatus")
	procPowerCreateRequest   = kernel32.NewProc("PowerCreateRequest")
	procPowerSetRequest      = kernel32.NewProc("PowerSetRequest")
	procPowerClearRequest    = kernel32.NewProc("PowerClearRequest")
)

// reason stands in `powercfg /requests` beside the program's name.
const reason = "One of your other computers needs this PC now."

// onMains reports whether this PC draws from the wall. One that does not know it has no battery.
func onMains(context.Context) bool { return acLine() != 0 }

// What the system is asked. Variables for the tests; mu guards ask.
var acLine, ask = askLine, askRequest

func askLine() byte {
	var s struct { // SYSTEM_POWER_STATUS
		acLine, _, _, _ byte
		_, _            uint32
	}
	ok, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s)))
	if ok == 0 {
		return 255 // unknown
	}
	return s.acLine
}

func offered() bool { return true }

// request is a power request for the system, which ends with its handle and so with this process at the latest. A thread's
// state (SetThreadExecutionState) would not do: Go moves its work between threads.
// https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-powersetrequest
type request struct {
	h    windows.Handle // 0: over
	over chan struct{}
}

var last *request // of the newest lock; mu guards it and what it points to

func lock() (release func(), over <-chan struct{}, err error) {
	h, err := ask()
	if err != nil {
		return nil, nil, err
	}
	r := &request{h: h, over: make(chan struct{})}
	last = r
	return r.end, r.over, nil
}

// again puts a new request in the place of the last one.
func again() {
	h, err := ask()
	last.end()
	if err != nil {
		close(last.over)
		return
	}
	last.h = h
}

func (r *request) end() {
	if r.h != 0 {
		_, _, _ = procPowerClearRequest.Call(uintptr(r.h), systemRequired)
		_ = windows.CloseHandle(r.h)
		r.h = 0
	}
}

const systemRequired = 1 // PowerRequestSystemRequired

func askRequest() (windows.Handle, error) {
	text, err := windows.UTF16PtrFromString(reason)
	if err != nil {
		return 0, err
	}
	why := struct { // REASON_CONTEXT
		version, flags uint32
		text           *uint16
		_              [2]uintptr
	}{flags: 1, text: text} // POWER_REQUEST_CONTEXT_SIMPLE_STRING
	h, _, err := procPowerCreateRequest.Call(uintptr(unsafe.Pointer(&why)))
	if windows.Handle(h) == windows.InvalidHandle || h == 0 {
		return 0, err
	}
	if ok, _, err := procPowerSetRequest.Call(h, systemRequired); ok == 0 {
		_ = windows.CloseHandle(windows.Handle(h))
		return 0, err
	}
	return windows.Handle(h), nil
}
