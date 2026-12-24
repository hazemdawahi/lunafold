//go:build !linux && !darwin

package hardware

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Here only the CPUs are known (Read).
func system(context.Context, Options) contract.Hardware { return contract.Hardware{} }

func disk(string) space { return space{} }
