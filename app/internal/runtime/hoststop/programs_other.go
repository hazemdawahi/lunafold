//go:build !linux

package hoststop

import (
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Programs is for a server, which runs Linux.
func Programs(map[int]time.Time) []contract.PowerProgram { return nil }
