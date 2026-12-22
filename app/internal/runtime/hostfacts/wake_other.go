//go:build !linux

package hostfacts

import "github.com/hazemdawahi/lunafold/app/internal/contract"

func wake(string) contract.WakeSetting { return contract.WakeUnknown }
