package power

import (
	"context"
	"fmt"
	"log/slog"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                       = windows.NewLazySystemDLL("kernel32.dll")
	procSetProcessInformation      = kernel32.NewProc("SetProcessInformation")
	procGetSystemPowerStatus       = kernel32.NewProc("GetSystemPowerStatus")
	procQueryUnbiasedInterruptTime = kernel32.NewProc("QueryUnbiasedInterruptTime")

	powrprof                   = windows.NewLazySystemDLL("powrprof.dll")
	procCallNtPowerInformation = powrprof.NewProc("CallNtPowerInformation")
	procPowerGetActiveScheme   = powrprof.NewProc("PowerGetActiveScheme")
	procPowerReadACValueIndex  = powrprof.NewProc("PowerReadACValueIndex")
	procPowerReadDCValueIndex  = powrprof.NewProc("PowerReadDCValueIndex")
)

// Start starts the Windows power sources (D-429, D-186): the freeze watch always, and a hidden window
// that hears of sleep, the lid and sign-out. Without the window sessions move by lease expiry
// (handoff.md §4). limit is sleepFlushBudgetMs.
func Start(h *Hub, limit time.Duration, log *slog.Logger) (Source, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	startFreezeWatch(context.Background(), h, log)
	if err := runAtFullSpeed(); err != nil {
		log.Warn("Windows may run the daemon slowly on battery", "error", err.Error())
	}
	standby := modernStandby()
	n := &notices{hub: h, log: log, standby: standby, budget: windowsSleepBudget(limit, standby), lidActs: lidActsNow, told: map[setting]uint32{}}
	if _, err := openWindow(n); err != nil {
		return Source{Name: "none", Fault: "Windows gives no notice before this PC sleeps: " + err.Error()}, fmt.Errorf("power: %w", err)
	}
	log.Info("Windows gives notice of sleep", "modernStandby", standby)
	return Source{Name: "windows", Announces: true, Budget: n.budget}, nil
}

// runAtFullSpeed asks for full speed on battery too. Windows runs a program whose window nobody sees
// on its slow cores there, and a sleep budget lasts 1.5 s.
// https://learn.microsoft.com/en-us/windows/win32/procthread/quality-of-service
func runAtFullSpeed() error {
	const processPowerThrottling, executionSpeed = 4, 1
	state := struct{ Version, Controlled, Throttled uint32 }{1, executionSpeed, 0}
	if ok, _, err := procSetProcessInformation.Call(uintptr(windows.CurrentProcess()), processPowerThrottling,
		uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state)); ok == 0 {
		return err
	}
	return nil
}

// powerCapabilities is SYSTEM_POWER_CAPABILITIES (winnt.h) as far as it is read here. Microsoft's page
// of it lists both sides of the header's #if one after the other and so puts AoAc 5 bytes too far.
type powerCapabilities struct {
	_    [5]uint32
	AoAc byte // Modern Standby (S0 low power idle)
	_    [3]byte
	_    [13]uint32
}

// modernStandby tells whether this PC has Modern Standby. When Windows does not say, it counts as
// classic sleep, whose budget is the shorter one.
func modernStandby() bool {
	const systemPowerCapabilities = 4
	var caps powerCapabilities
	status, _, _ := procCallNtPowerInformation.Call(systemPowerCapabilities, 0, 0, uintptr(unsafe.Pointer(&caps)), unsafe.Sizeof(caps))
	return status == 0 && caps.AoAc != 0
}

// lidActsNow is lidActs for the power scheme and the power this PC has now. When Windows does not
// say, the lid announces nothing: pbtSuspend does when the PC sleeps.
func lidActsNow() bool {
	buttons := windows.GUID{Data1: 0x4f971e89, Data2: 0xeebd, Data3: 0x4455, Data4: [8]byte{0xa8, 0xde, 0x9e, 0x59, 0x04, 0x0e, 0x73, 0x47}}
	lidAction := windows.GUID{Data1: 0x5ca83367, Data2: 0x6e45, Data3: 0x459f, Data4: [8]byte{0xa2, 0x7b, 0x47, 0x6b, 0x1d, 0x01, 0xc9, 0x36}}
	var scheme *windows.GUID
	if failed, _, _ := procPowerGetActiveScheme.Call(0, uintptr(unsafe.Pointer(&scheme))); failed != 0 {
		return false
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(scheme)))
	read := func(proc *windows.LazyProc) (action uint32) {
		if failed, _, _ := proc.Call(0, uintptr(unsafe.Pointer(scheme)), uintptr(unsafe.Pointer(&buttons)),
			uintptr(unsafe.Pointer(&lidAction)), uintptr(unsafe.Pointer(&action))); failed != 0 {
			return 0
		}
		return action
	}
	status := struct { // SYSTEM_POWER_STATUS
		ACLineStatus byte
		_            [3]byte
		_            [2]uint32
	}{ACLineStatus: 255} // unknown
	_, _, _ = procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&status)))
	return lidActs(status.ACLineStatus, read(procPowerReadACValueIndex), read(procPowerReadDCValueIndex))
}

// readClocks reads Windows' counterparts of the freeze watch's clocks: the time awake since the start
// (in steps of 100 ns), the time since the start, and the time of day.
func readClocks() clockReading {
	var awake uint64
	_, _, _ = procQueryUnbiasedInterruptTime.Call(uintptr(unsafe.Pointer(&awake)))
	return clockReading{mono: time.Duration(awake) * 100, boot: windows.DurationSinceBoot(), wall: time.Duration(time.Now().UnixNano())}
}
