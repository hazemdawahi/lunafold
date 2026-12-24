package daemon

import "golang.org/x/sys/windows"

var procGetSystemMetrics = windows.NewLazySystemDLL("user32.dll").NewProc("GetSystemMetrics")

// sessionEnding tells whether Windows signs the user out or shuts down.
func sessionEnding() bool {
	const smShuttingDown = 0x2000
	ending, _, _ := procGetSystemMetrics.Call(smShuttingDown)
	return ending != 0
}
