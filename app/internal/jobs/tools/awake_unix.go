//go:build !windows

package tools

import "time"

var born = time.Now()

// Awake is how long this computer has been awake since this program began: Go's own clock stands still while a Mac or Linux sleeps.
func Awake() time.Duration { return time.Since(born) }
