package hoststop

import (
	"os"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Programs are what an agent on this server started to go on by itself. It takes some milliseconds. replies has the begin
// of each reply that runs, by the process of its agent: what the agent began in it belongs to the reply.
func Programs(replies map[int]time.Time) []contract.PowerProgram {
	return programs("/proc", os.Getpid(), replies)
}
