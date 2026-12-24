//go:build lunafold_tray

package cli

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/tray"
)

// hasTray: the Windows supervisor starts the tray only where it is built in.
const hasTray = true

// runTray is `lunafold tray`: the menu bar item (must run on the main goroutine).
func runTray(ctx context.Context, e *Env, args []string) error {
	if len(args) != 0 {
		return usageError{"unexpected arguments"}
	}
	return tray.Run(ctx, e.client())
}
