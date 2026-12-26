package main

import (
	"os"
	"syscall"
)

// raw has the console give each key at once and as VT text, as the real claude does.
func raw() {
	const vtInput, vtOutput, processedOutput = 0x200, 0x4, 0x1
	set := syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleMode")
	_, _, _ = set.Call(os.Stdin.Fd(), vtInput)
	_, _, _ = set.Call(os.Stdout.Fd(), vtOutput|processedOutput)
}
