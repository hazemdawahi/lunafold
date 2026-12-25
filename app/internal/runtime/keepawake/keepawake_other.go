//go:build !darwin && !linux

package keepawake

import (
	"context"
	"errors"
)

func onMains(context.Context) bool { return true }

func lock() (release func(), over <-chan struct{}, err error) {
	return nil, nil, errors.New("not here")
}
