//go:build !darwin && !linux

package datalink

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Connect: the data pipe is not built for this system yet.
func Connect(context.Context, Options) (contract.DataReach, error) {
	return contract.DataReach{}, &NoPath{Reason: "system"}
}
