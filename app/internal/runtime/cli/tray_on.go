//go:build lunafold_tray

package cli

import (
	"context"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/tray"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
)

// hasTray: the supervisor of a PC and the daemon of a Mac start the tray only where it is built in.
const hasTray = true

// runTray is `lunafold tray`, which has the icon brought back. With IconUntilEOF, as the background program starts it, it is the
// icon itself, and must run on the main goroutine.
func runTray(ctx context.Context, e *Env, args []string) error {
	switch {
	case len(args) == 0:
		return e.bringIcon(ctx)
	case len(args) != 1 || args[0] != daemon.IconUntilEOF:
		return usageError{"unexpected arguments"}
	}
	go endAtEOF(e.Stdin)
	end, there := e.holdIcon()
	if there {
		e.printf("Lunafold's icon is there already.\n")
		return exitStatus(daemon.ExitAlreadyRunning) // nobody quit this one: it is tried again
	}
	defer end()
	if home, err := os.UserHomeDir(); err == nil {
		yes.RemoveOldPages(home)
	}
	tray.OpenPage, tray.Others = e.openAtIcon, e.iconSays
	return tray.Run(ctx, e.client(), e.clicks(ctx))
}
