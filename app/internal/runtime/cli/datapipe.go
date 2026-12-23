package cli

import (
	"context"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
)

// runDataPipe is `lunafold runner data-pipe` (data.md §6.3), the one command that a laptop's data pipe key may run in the
// container. Lunafold runs it; nobody types it.
func runDataPipe(ctx context.Context, e *Env) error {
	data := e.getenv(runner.EnvData)
	if data == "" {
		data = "/data"
	}
	return datapipe.Relay(ctx, filepath.Join(data, "state"), e.Stdin, e.Stdout)
}
