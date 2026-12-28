//go:build !linux && !darwin && !windows

package hardware

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Here only the CPUs are known (Read).
func system(context.Context, Options) contract.Hardware { return contract.Hardware{} }

func (Options) nvidia(context.Context) []contract.HardwareGPU { return nil }

func disk(string) space { return space{} }
