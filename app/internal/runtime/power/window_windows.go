package power

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                                = windows.NewLazySystemDLL("user32.dll")
	procRegisterClassEx                   = user32.NewProc("RegisterClassExW")
	procCreateWindowEx                    = user32.NewProc("CreateWindowExW")
	procDefWindowProc                     = user32.NewProc("DefWindowProcW")
	procGetMessage                        = user32.NewProc("GetMessageW")
	procDispatchMessage                   = user32.NewProc("DispatchMessageW")
	procRegisterSuspendResumeNotification = user32.NewProc("RegisterSuspendResumeNotification")
	procRegisterPowerSettingNotification  = user32.NewProc("RegisterPowerSettingNotification")
	procShutdownBlockReasonCreate         = user32.NewProc("ShutdownBlockReasonCreate")
	procShutdownBlockReasonDestroy        = user32.NewProc("ShutdownBlockReasonDestroy")
)

// The settings whose value Windows tells the window.
// https://learn.microsoft.com/en-us/windows/win32/power/power-setting-guids
var toldSettings = map[setting]*windows.GUID{
	settingLid:     {Data1: 0xba3e0f4d, Data2: 0xb817, Data3: 0x4094, Data4: [8]byte{0xa2, 0xd1, 0xd5, 0x63, 0x79, 0xe6, 0xa0, 0xf3}},
	settingDisplay: {Data1: 0x2b84c20e, Data2: 0xad23, Data3: 0x4ddf, Data4: [8]byte{0x93, 0xdb, 0x05, 0xff, 0xbd, 0x7e, 0xfc, 0xa5}},
}

// broadcastSetting is POWERBROADCAST_SETTING with the DWORD that each of toldSettings has as its data.
type broadcastSetting struct {
	Setting windows.GUID
	Length  uint32
	Data    uint32
}

// windowClass is WNDCLASSEXW.
type windowClass struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background windows.Handle
	Menu, Name                         *uint16
	SmallIcon                          windows.Handle
}

// windowMessage is MSG.
type windowMessage struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	X, Y           int32
}

// openWindow opens the window that hears Windows' notices for n, on a thread of its own, and returns
// it once they come. It is never shown, but it is a top-level window, since a message-only one gets no
// broadcasts. Without it nothing would tell the daemon of a sign-out: a console program that uses
// user32.dll gets no console event for one.
// https://learn.microsoft.com/en-us/windows/console/setconsolectrlhandler#remarks
func openWindow(n *notices) (window uintptr, err error) {
	opened := make(chan struct{})
	go func() {
		runtime.LockOSThread() // a window's messages go to the thread that made it
		window, err = createWindow(n)
		close(opened)
		if err != nil {
			return // the thread ends, and what was made of the window with it
		}
		var m windowMessage
		for {
			if got, _, err := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(got) <= 0 {
				n.log.Error("no more notices of sleep", "error", err.Error())
				return
			}
			_, _, _ = procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	<-opened
	return window, err
}

func createWindow(n *notices) (uintptr, error) {
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &instance); err != nil {
		return 0, err
	}
	name, err := windows.UTF16PtrFromString(fmt.Sprintf("Lunafold %p", n)) // a class keeps its first procedure
	if err != nil {
		return 0, err
	}
	class := windowClass{Proc: windows.NewCallback(windowProc(n)), Instance: instance, Name: name}
	class.Size = uint32(unsafe.Sizeof(class))
	if ok, _, err := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&class))); ok == 0 {
		return 0, fmt.Errorf("RegisterClassEx: %w", err)
	}
	window, _, err := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, 0, 0, 0, uintptr(instance), 0)
	if window == 0 {
		return 0, fmt.Errorf("CreateWindowEx: %w", err)
	}
	const windowHandle = 0 // DEVICE_NOTIFY_WINDOW_HANDLE
	// With Modern Standby only a window that asked is told of the suspend.
	// https://learn.microsoft.com/en-us/windows/win32/w8cookbook/desktop-activity-moderator
	if ok, _, err := procRegisterSuspendResumeNotification.Call(window, windowHandle); ok == 0 {
		return 0, fmt.Errorf("RegisterSuspendResumeNotification: %w", err)
	}
	for s, guid := range toldSettings {
		if ok, _, err := procRegisterPowerSettingNotification.Call(window, uintptr(unsafe.Pointer(guid)), windowHandle); ok == 0 {
			return 0, fmt.Errorf("RegisterPowerSettingNotification of the %s: %w", s, err)
		}
	}
	return window, nil
}

// windowProc is the procedure of n's window.
func windowProc(n *notices) func(window, msg, wparam, lparam uintptr) uintptr {
	return func(window, msg, wparam, lparam uintptr) uintptr {
		var changed setting
		var value uint32
		switch {
		case msg == wmPowerBroadcast && wparam == pbtSettingChange:
			told := *(**broadcastSetting)(unsafe.Pointer(&lparam)) // lparam is this pointer
			for s, guid := range toldSettings {
				if *guid == told.Setting {
					changed, value = s, told.Data
				}
			}
		case msg == wmQueryEndSession && lparam&endSessionCloseApp == 0:
			// Windows shows it beside a program that holds the sign-out up. One without a visible window
			// is ended after 5 s all the same, which windowsShutdownBudgetMs keeps to.
			// https://learn.microsoft.com/en-us/windows/win32/shutdown/shutdown-changes-for-windows-vista
			if reason, err := windows.UTF16PtrFromString("Lunafold is saving your session"); err == nil {
				_, _, _ = procShutdownBlockReasonCreate.Call(window, uintptr(unsafe.Pointer(reason)))
			}
		}
		if !n.message(msg, wparam, lparam, changed, value) {
			answer, _, _ := procDefWindowProc.Call(window, msg, wparam, lparam)
			return answer
		}
		switch msg {
		case wmEndSession:
			_, _, _ = procShutdownBlockReasonDestroy.Call(window)
			return 0
		case wmClose:
			return 0
		}
		return 1 // TRUE: the message was handled, and the session may end
	}
}
