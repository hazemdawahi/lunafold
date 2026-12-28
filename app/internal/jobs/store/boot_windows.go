package store

import (
	"errors"
	"time"
)

// BootedAt stays unknown on Windows: with its fast start a shutdown keeps the running system on the disk, and it is not sure
// that the time of its start is then the one of the last power-on. A sign-out ends a job as well. So a job that was cut off
// says no more than that, which is always true.
func BootedAt() (time.Time, error) { return time.Time{}, errors.ErrUnsupported }
