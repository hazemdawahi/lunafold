package power

import (
	"time"
	"unsafe"
)

var (
	procGetLastInputInfo = user32.NewProc("GetLastInputInfo")
	procGetTickCount     = kernel32.NewProc("GetTickCount")
)

// systemIdle is the time since the keyboard, the mouse or the touch screen of this sign-in was used. Both numbers are
// milliseconds since the start of Windows in 32 bits, so their difference holds when they start again at 0.
// https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-getlastinputinfo
func systemIdle() (time.Duration, bool) {
	var last struct{ size, tick uint32 } // LASTINPUTINFO
	last.size = uint32(unsafe.Sizeof(last))
	if ok, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&last))); ok == 0 {
		return 0, false
	}
	now, _, _ := procGetTickCount.Call()
	return time.Duration(uint32(now)-last.tick) * time.Millisecond, true
}

// terminalIdle: a terminal's keys are the desktop's here, which systemIdle knows.
func terminalIdle(int64) (time.Duration, bool) { return 0, false }
