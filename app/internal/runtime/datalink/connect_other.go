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

// Works: nor is there a way that could.
func Works(context.Context, Options) bool { return false }
