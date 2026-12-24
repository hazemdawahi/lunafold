package store

import (
	"errors"
	"time"
)

// BootedAt is not known here: a Windows computer has no jobs yet.
func BootedAt() (time.Time, error) { return time.Time{}, errors.ErrUnsupported }
