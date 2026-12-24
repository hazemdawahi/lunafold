//go:build !darwin && !linux

package cowcopy

import "context"

func (j *job) give(_ context.Context, places []string) ([]Result, error) {
	return skipAll(places, CannotShare), nil
}
