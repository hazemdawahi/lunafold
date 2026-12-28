//go:build !darwin && !linux && !windows

package keepawake

import (
	"context"
	"errors"
)

func onMains(context.Context) bool { return true }

func offered() bool { return false }

func lock() (release func(), over <-chan struct{}, err error) {
	return nil, nil, errors.New("not here")
}

func again() {}
