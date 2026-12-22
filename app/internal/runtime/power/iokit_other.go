//go:build darwin && !cgo

package power

import (
	"log/slog"
	"time"
)

// Start has no power source in a darwin build without cgo; it logs that sleep handling is off.
func Start(_ *Hub, _ time.Duration, log *slog.Logger) (Source, error) {
	if log != nil {
		log.Warn("built without cgo: macOS sleep and wake events are not handled")
	}
	return Source{Name: "none"}, nil
}

// systemIdle is not known without cgo.
func systemIdle() (time.Duration, bool) { return 0, false }
