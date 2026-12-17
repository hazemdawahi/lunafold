//go:build !darwin || !cgo

package power

import (
	"log/slog"
	"runtime"
	"time"
)

// StartIOKit has no power source here: Linux machines have no sleep (machine.md); a darwin build
// without cgo logs that sleep handling is off.
func StartIOKit(_ *Hub, _ time.Duration, log *slog.Logger) error {
	if runtime.GOOS == "darwin" && log != nil {
		log.Warn("built without cgo: macOS sleep and wake events are not handled")
	}
	return nil
}
